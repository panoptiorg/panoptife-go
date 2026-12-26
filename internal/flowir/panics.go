package flowir

import (
	"go/types"
	"slices"

	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/types/typeutil"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// A panic is a second way out of a function. Its value goes up to the first
// function that defers a function which calls recover, and recover gives it
// there. The Flow IR has no step for this way. It is stated with what every
// reader knows:
//
//   - a function that can end with a panic has one more result, after the
//     declared ones: the value of the panic;
//   - a function that calls recover has one more variable: the panic that is
//     pending when it runs. In a function literal with captured variables it is
//     one more captured variable, in every other function one more parameter.
//     The defer statement gives it.
//
// Only a panic with data counts: panic("text") carries nothing.

// Panics knows the functions of a program that can end with a panic that
// carries data.
type Panics struct {
	calls func(*ssa.Function, ssa.CallInstruction) []*ssa.Function
	ends  map[*ssa.Function]bool
	// values has the signature of each of these functions: a call of a
	// function value can run each function with its signature.
	values typeutil.Map
}

// FindPanics finds these functions in fns. calls gives the functions that a
// call can run, as far as they are known.
func FindPanics(fns []*ssa.Function, calls func(*ssa.Function, ssa.CallInstruction) []*ssa.Function) *Panics {
	p := &Panics{calls: calls, ends: map[*ssa.Function]bool{}}
	callers := map[*ssa.Function][]*ssa.Function{} // of a function that a call names
	var byType typeutil.Map                        // the callers of a function value, by its signature
	var work []*ssa.Function
	ends := func(fn *ssa.Function) {
		if !p.ends[fn] {
			p.ends[fn] = true
			work = append(work, fn)
		}
	}
	for _, fn := range fns {
		stops := stoppers(fn)
		for _, blk := range fn.Blocks {
			for _, in := range blk.Instrs {
				if stopped(stops, in) {
					continue
				}
				switch x := in.(type) {
				case *ssa.Panic:
					if hasData(x.X) {
						ends(fn)
					}
				case *ssa.Call, *ssa.Defer:
					ci := x.(ssa.CallInstruction)
					for _, to := range p.calls(fn, ci) {
						if to != nil {
							callers[to] = append(callers[to], fn)
						}
					}
					if sig := valueCall(ci); sig != nil {
						old, _ := byType.At(sig).([]*ssa.Function)
						byType.Set(sig, append(old, fn))
					}
				}
			}
		}
	}
	for len(work) > 0 {
		fn := work[len(work)-1]
		work = work[:len(work)-1]
		for _, c := range callers[fn] {
			ends(c)
		}
		if sig := asValue(fn); p.values.At(sig) == nil {
			p.values.Set(sig, true)
			waiting, _ := byType.At(sig).([]*ssa.Function)
			for _, c := range waiting {
				ends(c)
			}
		}
	}
	return p
}

// Len is the number of functions that can end with a panic that carries data.
func (p *Panics) Len() int { return len(p.ends) }

// canEnd reports whether a call can end with a panic that carries data.
func (p *Panics) canEnd(fn *ssa.Function, ci ssa.CallInstruction) bool {
	if p == nil {
		return false
	}
	if _, ok := ci.(*ssa.Go); ok {
		return false // it ends the program
	}
	if slices.ContainsFunc(p.calls(fn, ci), func(to *ssa.Function) bool { return p.ends[to] }) {
		return true
	}
	sig := valueCall(ci)
	return sig != nil && p.values.At(sig) != nil
}

// valueCall is the signature of the function value that the call runs; nil for
// a call that names its function.
func valueCall(ci ssa.CallInstruction) *types.Signature {
	cc := ci.Common()
	if cc.IsInvoke() || cc.StaticCallee() != nil {
		return nil
	}
	if _, ok := cc.Value.(*ssa.Builtin); ok {
		return nil
	}
	return cc.Signature()
}

// asValue is the signature that fn has as a function value.
func asValue(fn *ssa.Function) *types.Signature {
	s := fn.Signature
	return types.NewSignatureType(nil, nil, nil, s.Params(), s.Results(), s.Variadic())
}

// hasData reports whether the value of a panic is more than a constant.
func hasData(v ssa.Value) bool {
	for {
		switch x := v.(type) {
		case *ssa.MakeInterface:
			v = x.X
		case *ssa.ChangeInterface:
			v = x.X
		case *ssa.Const:
			return false
		default:
			return true
		}
	}
}

// stopper is a defer statement whose function calls recover.
type stopper struct {
	*ssa.Defer
	always bool // each run of the function calls recover
}

// stoppers lists these statements of fn.
func stoppers(fn *ssa.Function) []stopper {
	if fn.Recover == nil {
		return nil
	}
	var out []stopper
	for _, blk := range fn.Blocks {
		for _, in := range blk.Instrs {
			if d, ok := in.(*ssa.Defer); ok && d.DeferStack == nil {
				if f := d.Call.StaticCallee(); f != nil && readsPanic(f) {
					out = append(out, stopper{d, alwaysReadsPanic(f)})
				}
			}
		}
	}
	return out
}

// stopped reports whether a panic at the instruction does not leave the
// function: a stopper always runs before the instruction.
func stopped(stops []stopper, in ssa.Instruction) bool {
	return slices.ContainsFunc(stops, func(s stopper) bool { return s.always && comesFirst(s.Defer, in) })
}

// gets reports whether the stopper s can be the one that gets a panic at the
// instruction. The deferred functions run in the reverse order of their
// statements, and the first one that calls recover stops the panic.
func gets(s stopper, stops []stopper, in ssa.Instruction) bool {
	return reaches(s.Defer, in) && !slices.ContainsFunc(stops, func(later stopper) bool {
		return later.always && comesFirst(s.Defer, later.Defer) && comesFirst(later.Defer, in)
	})
}

// comesFirst reports whether each way to b goes through a.
func comesFirst(a, b ssa.Instruction) bool {
	if a.Block() != b.Block() {
		return a.Block().Dominates(b.Block())
	}
	return isBefore(a, b)
}

func isBefore(a, b ssa.Instruction) bool {
	in := a.Block().Instrs
	return slices.Index(in, a) < slices.Index(in, b)
}

// reaches reports whether b can run after a.
func reaches(a, b ssa.Instruction) bool {
	if a.Block() == b.Block() && isBefore(a, b) {
		return true
	}
	seen := map[*ssa.BasicBlock]bool{}
	next := slices.Clone(a.Block().Succs)
	for len(next) > 0 {
		blk := next[len(next)-1]
		next = next[:len(next)-1]
		if blk == b.Block() {
			return true
		}
		if !seen[blk] {
			seen[blk] = true
			next = append(next, blk.Succs...)
		}
	}
	return false
}

// readsPanic reports whether the body of f calls recover.
func readsPanic(f *ssa.Function) bool { return slices.ContainsFunc(f.Blocks, hasRecover) }

// alwaysReadsPanic reports whether each way through the body of f calls it.
func alwaysReadsPanic(f *ssa.Function) bool {
	seen := map[*ssa.BasicBlock]bool{}
	var leaves func(*ssa.BasicBlock) bool
	leaves = func(blk *ssa.BasicBlock) bool {
		if seen[blk] || hasRecover(blk) {
			return false
		}
		seen[blk] = true
		return len(blk.Succs) == 0 || slices.ContainsFunc(blk.Succs, leaves)
	}
	return len(f.Blocks) > 0 && !leaves(f.Blocks[0])
}

func hasRecover(blk *ssa.BasicBlock) bool {
	return slices.ContainsFunc(blk.Instrs, func(in ssa.Instruction) bool {
		c, ok := in.(*ssa.Call)
		if !ok {
			return false
		}
		bi, ok := c.Call.Value.(*ssa.Builtin)
		return ok && bi.Name() == "recover"
	})
}

var anyType = types.Universe.Lookup("any").Type()

// preparePanics makes the nodes of a function for the values of panics.
func (b *fb) preparePanics(params uint32) {
	b.recovered = none
	if b.p.Panics == nil {
		return
	}
	b.stoppers = stoppers(b.fn)
	b.pending = make([]uint32, len(b.stoppers))
	for i, s := range b.stoppers {
		b.pending[i] = b.local(anyType, s.Pos())
	}
	if readsPanic(b.fn) {
		b.recovered = b.newNode(fpb.NodeKind_NODE_PARAM, anyType, b.fn.Pos())
		b.out.Nodes[b.recovered].Index = params + uint32(len(b.fn.FreeVars))
	}
}

// panics states that the instruction can end with a panic of this value.
func (b *fb) panics(value uint32, in ssa.Instruction) {
	for i, s := range b.stoppers {
		if gets(s, b.stoppers, in) {
			b.copyStep(value, b.pending[i])
		}
	}
	if !stopped(b.stoppers, in) {
		j := b.fn.Signature.Results().Len()
		if _, ok := b.rets[j]; !ok {
			n := b.newNode(fpb.NodeKind_NODE_RETURN, anyType, b.fn.Pos())
			b.out.Nodes[n].Index = uint32(j)
			b.rets[j] = n
		}
		b.copyStep(value, b.rets[j])
	}
}

// panicResult adds the result of a call that holds the value of its panic.
func (b *fb) panicResult(ci ssa.CallInstruction, s *fpb.Site, si uint32) {
	if !b.p.Panics.canEnd(b.fn, ci) {
		return
	}
	declared := ci.Common().Signature().Results()
	for j := len(s.Results); j <= declared.Len(); j++ {
		t := anyType
		if j < declared.Len() {
			t = declared.At(j).Type()
		}
		n := b.newNode(fpb.NodeKind_NODE_RESULT, t, ci.Pos())
		b.out.Nodes[n].Site, b.out.Nodes[n].Index = si, uint32(j)
		s.Results = append(s.Results, n)
	}
	if b.panicOf == nil {
		b.panicOf = map[ssa.CallInstruction]uint32{}
	}
	b.panicOf[ci] = s.Results[declared.Len()]
}

// givePending gives the pending panic to a deferred function without captured
// variables, as one more argument.
func (b *fb) givePending(ci ssa.CallInstruction, s *fpb.Site) {
	if pending := b.pendingAt(ci); pending != none {
		if _, lit := ci.Common().Value.(*ssa.MakeClosure); !lit {
			s.Args = append(s.Args, pending)
		}
	}
}

// pendingAt is the panic that the function of a defer statement gets from
// recover.
func (b *fb) pendingAt(in ssa.Instruction) uint32 {
	i := slices.IndexFunc(b.stoppers, func(s stopper) bool { return ssa.Instruction(s.Defer) == in })
	if i < 0 {
		return none
	}
	return b.pending[i]
}

// capturePending gives it to a function literal, as one more captured variable.
// Each literal that calls recover has this variable, also when no defer
// statement runs it: the number of its variables is one of its facts.
func (b *fb) capturePending(x *ssa.MakeClosure, n uint32) {
	if b.p.Panics == nil || !readsPanic(x.Fn.(*ssa.Function)) {
		return
	}
	value := none
	for _, r := range *x.Referrers() {
		if value == none {
			value = b.pendingAt(r)
		}
	}
	if value == none {
		value = b.local(anyType, x.Pos())
	}
	b.store(value, n, cCapture(uint32(len(x.Bindings))))
}
