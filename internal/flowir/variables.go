package flowir

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/ssa"
)

// Reads of a variable that the SSA form keeps in memory.
//
// For a plain local variable the SSA form has no variable: each read names the
// one write that it sees, or the phi of several. Two kinds of variables stay in
// memory: a variable that a function literal captures, and a named result of a
// function with a deferred call. A read of such a variable is a load from a
// cell, and the graph has no order of the writes on a cell, so the read would
// see each write of the function, also one that a later write has replaced.
//
// Here the reads of such a variable get the form that the reads of a plain
// variable have. A read that sees one write reads the value of that write; where
// paths with different writes meet, a join node takes the place of the phi. A
// read that can see the write of another function reads the cell.
//
// The cell holds the writes that another function can see: the value that the
// variable has when a function literal takes its address, and each write after
// that. A write that is replaced before that point stays in its function. A
// function literal that is only deferred sees the value that the variable has
// when the function ends. What it sees when a panic ends the function earlier is
// left out, unless a deferred call can stop the panic (see recover.go).
//
// The SSA form reads a variable before the calls that stand after it in the same
// statement. A compiled program reads it after them: in
//
//	return out, tx(func() error { out = load(); return nil })
//
// the caller gets what the function literal wrote. So such a read sees what the
// variable holds after the last call.
//
// A variable is tracked when its family is complete (see captured.go). When it
// is captured, it must also hold no reference: a function literal can write
// through a pointer, a slice or a map without a write of the variable. An error
// is an interface value, but nobody writes into an error through it.

// varAct is what an instruction does to a variable.
type varAct uint8

const (
	varRead  varAct = iota
	varBegin        // the variable is made: it holds its zero value
	varWrite
	varOpen    // from here on another function can read it
	varOutside // another function can write it here
	varLast    // a function literal that reads it runs when the function ends
	varEnd     // the function ends: such a function literal runs
)

type varStep struct {
	act   varAct
	read  *ssa.UnOp       // varRead
	write int             // varWrite: the index in writes
	by    ssa.Instruction // varOutside: what runs the other function
}

type verKind uint8

const (
	verNone  verKind = iota // no path from the declaration comes here
	verCell                 // what the cell holds: a write of another function can be the last one
	verZero                 // the zero value
	verWrite                // the value of the write at
	verJoin                 // the values that meet at the start of block at
)

// version is what a read of the variable sees.
type version struct {
	kind verKind
	at   int
}

type varState struct {
	ver  version
	open bool // another function can read the variable
	last bool // a deferred function literal reads it at the end
}

type variable struct {
	elem   types.Type
	cell   uint32
	outer  bool // declared by a function above
	writes []*ssa.Store
	index  map[*ssa.Store]int
	steps  [][]varStep     // by block
	isNil  map[[2]int]bool // edges (block, successor number) that the variable takes only as nil
	in     []varState      // by block
	out    []varState      // by block
	joined map[int]bool    // blocks where different versions meet
	join   map[int]uint32  // the node of a join, made for its first read
	todo   []int           // joins whose incoming values are not stated yet
	shown  map[int]bool    // writes that another function can see
	// outside: another function can write it at some point
	outside bool
}

type versionRead struct {
	v   *variable
	ver version
}

// tracked is the variable at the address cell, nil when its reads stay loads.
func (b *fb) tracked(cell ssa.Value, order []*ssa.BasicBlock) *variable {
	elem := elemOf(cell.Type())
	if elem == nil {
		return nil
	}
	switch elem.Underlying().(type) {
	case *types.Struct, *types.Array:
		return nil // a write of one part keeps the other parts
	}
	f := b.p.familyOf(cell)
	if f == nil || !f.complete {
		return nil
	}
	if len(f.members) > 1 && sharedContent(elem) && !types.Identical(elem, errorType) {
		return nil
	}
	m := f.members[b.fn]
	v := &variable{
		elem:   elem,
		outer:  m.up != nil,
		index:  map[*ssa.Store]int{},
		steps:  make([][]varStep, len(b.fn.Blocks)),
		isNil:  map[[2]int]bool{},
		in:     make([]varState, len(b.fn.Blocks)),
		out:    make([]varState, len(b.fn.Blocks)),
		joined: map[int]bool{},
		join:   map[int]uint32{},
		shown:  map[int]bool{},
	}
	// where a function literal takes the address, and where one that writes the
	// variable can run
	at := map[ssa.Instruction]varAct{}
	anyTime, atEnd := f.writtenOutside(m), false
	for _, lit := range m.below {
		at[lit.made] = varOpen
		if onlyDeferred(lit.made) && !b.canRecover() {
			at[lit.made] = varLast
		}
		writes, free := lit.writesBelow()
		if free {
			anyTime = true
		} else if writes {
			for _, r := range *lit.made.Referrers() {
				switch r.(type) {
				case *ssa.Call:
					at[r] = varOutside
				case *ssa.Defer:
					atEnd = true
				}
			}
		}
	}
	// after a recovered panic the function returns what its results hold then:
	// the value at the panic, at any point after a defer statement
	afterPanic := false
	for _, r := range *cell.Referrers() {
		if u, ok := r.(*ssa.UnOp); ok && u.Block() == b.fn.Recover && !b.dead[u.Block()] {
			afterPanic = true
		}
	}
	for _, blk := range order {
		var steps []varStep
		outside := func(by ssa.Instruction) {
			steps = append(steps, varStep{act: varOutside, by: by})
			v.outside = true
		}
		for _, in := range blk.Instrs {
			if a, ok := at[in]; ok {
				if a == varOutside {
					outside(in)
				} else {
					steps = append(steps, varStep{act: a})
				}
				continue
			}
			switch x := in.(type) {
			case *ssa.Alloc:
				if ssa.Value(x) == cell {
					steps = append(steps, varStep{act: varBegin})
				}
			case *ssa.Store:
				if x.Addr == cell {
					v.index[x] = len(v.writes)
					steps = append(steps, varStep{act: varWrite, write: len(v.writes)})
					v.writes = append(v.writes, x)
				}
			case *ssa.UnOp:
				if x.X == cell {
					steps = append(steps, varStep{act: varRead, read: x})
				} else if x.Op == token.ARROW && anyTime {
					outside(x)
				}
			case *ssa.Defer:
				if afterPanic {
					steps = append(steps, varStep{act: varOpen})
				}
			case *ssa.MakeClosure:
				// the body of a range loop over a function can defer a call here
				if lit := x.Fn.(*ssa.Function); afterPanic && len(deferred(lit)) > 0 {
					steps = append(steps, varStep{act: varOpen})
				}
			case *ssa.RunDefers:
				steps = append(steps, varStep{act: varEnd})
				if anyTime || atEnd {
					outside(x)
				}
			case *ssa.Panic:
				steps = append(steps, varStep{act: varEnd})
			case *ssa.Call:
				if _, builtin := x.Call.Value.(*ssa.Builtin); anyTime && !builtin {
					outside(x)
				}
			case *ssa.Go, *ssa.Send, *ssa.Select:
				if anyTime {
					outside(in)
				}
			}
		}
		v.steps[blk.Index] = steps
		v.nilEdge(blk, cell)
	}
	return v
}

// nilEdge notes the edge out of blk on which the variable is nil: the block
// ends with a comparison of its value with nil.
func (v *variable) nilEdge(blk *ssa.BasicBlock, cell ssa.Value) {
	if len(blk.Succs) != 2 || blk.Succs[0] == blk.Succs[1] {
		return
	}
	iff, ok := blk.Instrs[len(blk.Instrs)-1].(*ssa.If)
	if !ok {
		return
	}
	cmp, ok := iff.Cond.(*ssa.BinOp)
	if !ok || cmp.Op != token.EQL && cmp.Op != token.NEQ {
		return
	}
	x := cmp.X
	if isNilConst(x) {
		x = cmp.Y
	} else if !isNilConst(cmp.Y) {
		return
	}
	// the last thing that the block does to the variable is the read that it
	// compares, or another read
	steps := v.steps[blk.Index]
	for i := len(steps) - 1; i >= 0 && steps[i].act == varRead; i-- {
		if ssa.Value(steps[i].read) == x {
			if cmp.Op == token.EQL {
				v.isNil[[2]int{blk.Index, 0}] = true
			} else {
				v.isNil[[2]int{blk.Index, 1}] = true
			}
			return
		}
	}
}

// prepareVariables finds, for each read of a tracked variable, what it sees.
func (b *fb) prepareVariables(order []*ssa.BasicBlock) {
	var cells []ssa.Value
	for _, fv := range b.fn.FreeVars {
		cells = append(cells, fv)
	}
	for _, blk := range order {
		for _, in := range blk.Instrs {
			if al, ok := in.(*ssa.Alloc); ok {
				cells = append(cells, al)
			}
		}
	}
	for _, c := range cells {
		v := b.tracked(c, order)
		if v == nil {
			continue
		}
		v.cell = b.val(c)
		v.solve(b, order)
		beside := map[ast.Stmt][]*ssa.UnOp{} // the reads up to here, by statement
		for _, blk := range order {
			s := v.in[blk.Index]
			for _, st := range v.steps[blk.Index] {
				switch st.act {
				case varRead:
					if s.ver.kind > verCell {
						b.varReads[st.read] = versionRead{v, s.ver}
						if v.outside {
							at := b.statement(st.read.Pos())
							beside[at] = append(beside[at], st.read)
						}
					}
				case varWrite:
					if s.open {
						v.shown[st.write] = true
					}
				case varOpen:
					v.show(b, s.ver)
				case varEnd:
					if s.last {
						v.show(b, s.ver)
					}
				case varOutside:
					if s.open {
						v.show(b, s.ver)
						if at := b.statement(st.by.Pos()); at != nil {
							for _, r := range beside[at] {
								if usedAfter(r, st.by) {
									delete(b.varReads, r) // it reads the cell
								}
							}
						}
					}
				}
				s = v.next(s, st)
			}
		}
		b.vars[c] = v
		b.varOrder = append(b.varOrder, v)
	}
}

// onlyDeferred: the function literal mc runs only when the function that makes
// it ends.
func onlyDeferred(mc *ssa.MakeClosure) bool {
	for _, r := range *mc.Referrers() {
		switch x := r.(type) {
		case *ssa.DebugRef:
		case *ssa.Defer:
			if x.Call.Value != ssa.Value(mc) || x.DeferStack != nil {
				return false
			}
		default:
			return false
		}
	}
	return runInStep(mc)
}

// usedAfter reports whether the value of the read r is used after a call of the
// same statement. An argument of the call itself is read before it. An element
// of a composite literal is read after the calls in the other elements.
func usedAfter(r *ssa.UnOp, call ssa.Instruction) bool {
	later := func(u ssa.Instruction) bool {
		switch u.(type) {
		case *ssa.Store, *ssa.MapUpdate:
			return true
		}
		if u.Block() != call.Block() {
			return u.Block() != r.Block() || call.Block() == r.Block()
		}
		for _, in := range u.Block().Instrs {
			switch in {
			case u:
				return false
			case call:
				return true
			}
		}
		return false
	}
	for _, u := range *r.Referrers() {
		if _, debug := u.(*ssa.DebugRef); !debug && later(u) {
			return true
		}
	}
	return false
}

// next is the state after a step.
func (v *variable) next(s varState, st varStep) varState {
	switch st.act {
	case varBegin:
		return varState{ver: version{kind: verZero}}
	case varWrite:
		s.ver = version{verWrite, st.write}
	case varOpen:
		s.open = true
	case varLast:
		s.last = true
	case varEnd:
		s.open = s.open || s.last
	case varOutside:
		if s.open {
			s.ver = version{kind: verCell}
		}
	}
	return s
}

// from calls f with the version that each edge into blk brings.
func (v *variable) from(b *fb, blk *ssa.BasicBlock, f func(p *ssa.BasicBlock, s varState)) {
	for _, p := range blk.Preds {
		s := v.out[p.Index]
		if s.ver.kind == verNone || !b.edgeRuns(p, blk) {
			continue
		}
		for i, succ := range p.Succs {
			if succ == blk && v.isNil[[2]int{p.Index, i}] {
				s.ver = version{kind: verZero}
			}
		}
		f(p, s)
	}
}

// solve finds the state at the start and at the end of each block.
func (v *variable) solve(b *fb, order []*ssa.BasicBlock) {
	for changed := true; changed; {
		changed = false
		for _, blk := range order {
			var in varState
			if blk.Index == 0 && v.outer {
				in = varState{ver: version{kind: verCell}, open: true}
			}
			join := v.joined[blk.Index]
			v.from(b, blk, func(_ *ssa.BasicBlock, s varState) {
				in.open, in.last = in.open || s.open, in.last || s.last
				if in.ver.kind == verNone {
					in.ver = s.ver
				} else if in.ver != s.ver {
					join = true
				}
			})
			if join {
				v.joined[blk.Index] = true
				in.ver = version{verJoin, blk.Index}
			}
			out := in
			for _, st := range v.steps[blk.Index] {
				out = v.next(out, st)
			}
			if in != v.in[blk.Index] || out != v.out[blk.Index] {
				v.in[blk.Index], v.out[blk.Index] = in, out
				changed = true
			}
		}
	}
}

// show notes the writes that ver stands for as visible to other functions.
func (v *variable) show(b *fb, ver version) {
	seen := map[int]bool{}
	var walk func(version)
	walk = func(ver version) {
		switch ver.kind {
		case verWrite:
			v.shown[ver.at] = true
		case verJoin:
			if !seen[ver.at] {
				seen[ver.at] = true
				v.from(b, b.fn.Blocks[ver.at], func(_ *ssa.BasicBlock, s varState) { walk(s.ver) })
			}
		}
	}
	walk(ver)
}

// seen is the value that v holds: the written value when v reads a tracked
// variable and sees one write, v itself in all other cases.
func (b *fb) seen(v ssa.Value) ssa.Value {
	for {
		r, ok := b.varReads[v]
		if !ok || r.ver.kind != verWrite {
			return v
		}
		v = r.v.writes[r.ver.at].Val
	}
}

// versionNode is the node that a read of the version reads.
func (b *fb) versionNode(r versionRead) uint32 {
	switch r.ver.kind {
	case verWrite:
		return b.val(r.v.writes[r.ver.at].Val)
	case verJoin:
		n, ok := r.v.join[r.ver.at]
		if !ok {
			n = b.local(r.v.elem, token.NoPos)
			r.v.join[r.ver.at] = n
			r.v.todo = append(r.v.todo, r.ver.at)
		}
		return n
	}
	return b.val(zeroConst(r.v.elem))
}

// finishVariables states the values that come into each join that is read.
func (b *fb) finishVariables() {
	for _, v := range b.varOrder {
		for len(v.todo) > 0 {
			at := v.todo[0]
			v.todo = v.todo[1:]
			n := v.join[at]
			v.from(b, b.fn.Blocks[at], func(p *ssa.BasicBlock, s varState) {
				ver := s.ver
				switch {
				case ver == version{verJoin, at}:
				case ver.kind == verCell:
					b.load(v.cell, n, cDeref())
				case ver.kind == verWrite:
					b.move(b.use(v.writes[ver.at].Val, p), n, v.elem, v.elem)
				default:
					b.move(b.versionNode(versionRead{v, ver}), n, v.elem, v.elem)
				}
			})
		}
	}
}

// zeroConst is the zero value of t, where t is not a struct or an array.
func zeroConst(t types.Type) *ssa.Const {
	if basic, ok := t.Underlying().(*types.Basic); ok {
		switch info := basic.Info(); {
		case info&types.IsBoolean != 0:
			return ssa.NewConst(constant.MakeBool(false), t)
		case info&types.IsNumeric != 0:
			return ssa.NewConst(constant.MakeInt64(0), t)
		case info&types.IsString != 0:
			return ssa.NewConst(constant.MakeString(""), t)
		}
	}
	return ssa.NewConst(nil, t)
}
