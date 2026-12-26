package special

import (
	"go/constant"
	"go/token"
	"go/types"
	"slices"
	"strings"

	"golang.org/x/tools/go/ssa"
)

// maxRounds is how often the blocks of a function are read again. A function
// that is not at rest then has no decided condition.
const maxRounds = 24

// maxReads is how often one reading of a function looks into objects. After
// that nothing is known about an object.
const maxReads = 200000

// run is one reading of a function for one set of arguments: which blocks run,
// and what is known about each value.
type run struct {
	p       *finder
	fn      *ssa.Function
	params  []*value // the parameters, then the captured variables
	starts  []*value // see start
	depth   int      // how many calls are open whose results are computed
	env     map[ssa.Value]*value
	reached map[*ssa.BasicBlock]bool
	edges   map[edge]bool
	rets    []*value
	change  bool
	failed  bool
	inside  int                                   // how many objects are open whose content is read
	reads   int                                   // how often the content of an object was read
	only    map[ssa.CallInstruction]*ssa.Function // see Copy.Only
	keys    map[ssa.Value]*ssa.Const              // see Copy.Keys; only in a reading for all callers
	types   map[ssa.Value]types.Type              // see Copy.Types; only in a reading for all callers
}

type edge struct {
	from *ssa.BasicBlock
	succ int // index in from.Succs
}

// eval reads fn with the given knowledge about its parameters and captured
// variables. A nil params says nothing about any of them.
func (p *finder) eval(fn *ssa.Function, params []*value, depth int) *run {
	r := &run{p: p, fn: fn, params: params, depth: depth}
	for i, v := range params {
		if v != nil && v.now != nil {
			if r.starts == nil {
				r.params, r.starts = slices.Clone(params), make([]*value, len(params))
			}
			later := *v
			later.now = nil
			r.params[i], r.starts[i] = &later, v.now
		}
	}
	r.clear()
	r.reached[fn.Blocks[0]] = true
	if fn.Recover != nil {
		r.reached[fn.Recover] = true
	}
	for round := 0; ; round++ {
		if round == maxRounds {
			r.failed = true
			return r
		}
		r.change = false
		for _, b := range p.inOrder(fn) {
			if r.reached[b] {
				r.block(b)
			}
		}
		if !r.change {
			if depth == 0 {
				r.findOnly()
			}
			return r
		}
	}
}

// findOnly fills only.
func (r *run) findOnly() {
	for _, b := range r.fn.Blocks {
		if !r.reached[b] {
			continue
		}
		for _, in := range b.Instrs {
			ci, ok := in.(ssa.CallInstruction)
			if !ok || !ci.Common().IsInvoke() {
				continue
			}
			if t := r.target(ci); t != nil {
				if ts, _ := r.p.Targets(r.fn, ci); len(ts) == 1 && ts[0] == t {
					continue
				}
				if r.only == nil {
					r.only = map[ssa.CallInstruction]*ssa.Function{}
				}
				r.only[ci] = t
			}
		}
	}
}

// target is the one function that a call through an interface runs, or nil
// when the type of the object is not known, or its method has no record.
func (r *run) target(ci ssa.CallInstruction) (one *ssa.Function) {
	m := ci.Common().Method
	v := r.of(ci.Common().Value, ci)
	if v == nil || v.kind != boxKind || open(v.t) {
		return nil
	}
	near := 0
	ts, _ := r.p.Targets(r.fn, ci)
	for _, t := range ts {
		if t == nil || len(t.Params) == 0 {
			continue
		}
		// a wrapper that the type itself has runs before the method of a type
		// that it embeds
		if fields, is := promoted(v.t, m, t); is && (one == nil || len(fields) < near) {
			one, near = t, len(fields)
		}
	}
	if one == nil {
		// the list of the targets is cut, or it does not have this type
		if f, ok := lookupMethod(v.t, m); ok {
			if t := r.p.prog.FuncValue(f); t != nil && r.p.has[t] {
				one = t
			}
		}
	}
	return one
}

// lookupMethod is the method that a call of m runs for an object of the type t.
func lookupMethod(t types.Type, m *types.Func) (*types.Func, bool) {
	obj, _, _ := types.LookupFieldOrMethod(t, false, m.Pkg(), m.Name())
	f, ok := obj.(*types.Func)
	return f, ok
}

// inOrder gives the blocks of fn so that each block comes after the blocks
// before it, except in loops. The number of rounds then depends only on the
// loops.
func (p *finder) inOrder(fn *ssa.Function) []*ssa.BasicBlock {
	if out, ok := p.order[fn]; ok {
		return out
	}
	var out []*ssa.BasicBlock
	type visit struct {
		b    *ssa.BasicBlock
		next int
	}
	seen := make([]bool, len(fn.Blocks))
	walk := func(from *ssa.BasicBlock) {
		if from == nil || seen[from.Index] {
			return
		}
		seen[from.Index] = true
		for path := []visit{{from, 0}}; len(path) > 0; {
			v := &path[len(path)-1]
			if v.next == len(v.b.Succs) {
				out = append(out, v.b)
				path = path[:len(path)-1]
				continue
			}
			// the last successor first: the body of a loop then comes before
			// the code after the loop
			s := v.b.Succs[len(v.b.Succs)-1-v.next]
			v.next++
			if !seen[s.Index] {
				seen[s.Index] = true
				path = append(path, visit{s, 0})
			}
		}
	}
	walk(fn.Recover)
	walk(fn.Blocks[0])
	slices.Reverse(out)
	p.order[fn] = out
	return out
}

func (r *run) clear() {
	r.env = map[ssa.Value]*value{}
	r.reached = map[*ssa.BasicBlock]bool{}
	r.edges = map[edge]bool{}
}

func (r *run) block(b *ssa.BasicBlock) {
	for _, in := range b.Instrs {
		switch x := in.(type) {
		case *ssa.If:
			c := r.of(x.Cond, x)
			if c == nil {
				continue // the condition has no value yet
			}
			if yes, ok := c.asBool(); ok {
				if yes {
					r.run(b, 0)
				} else {
					r.run(b, 1)
				}
				continue
			}
			r.run(b, 0)
			r.run(b, 1)
		case *ssa.Jump:
			r.run(b, 0)
		case *ssa.Return:
			if r.rets == nil {
				r.rets = make([]*value, len(x.Results))
			}
			for i, v := range x.Results {
				r.rets[i] = join(r.rets[i], r.of(v, x))
			}
		case ssa.Value:
			old := r.env[x]
			v := join(old, r.compute(x, in))
			if v != old && !equal(v, old) {
				r.env[x] = v
				r.change = true
			}
		}
	}
}

func (r *run) run(b *ssa.BasicBlock, succ int) {
	e := edge{b, succ}
	if r.edges[e] {
		return
	}
	r.edges[e] = true
	r.reached[b.Succs[succ]] = true
	r.change = true
}

// of is what is known about v at the instruction use.
func (r *run) of(v ssa.Value, use ssa.Instruction) *value {
	switch x := v.(type) {
	case *ssa.Const:
		if x.Value == nil {
			return zero(x.Type())
		}
		return constOf(x.Value)
	case *ssa.Function, *ssa.Global, *ssa.Builtin:
		return isSet
	case *ssa.Parameter:
		for i, q := range r.fn.Params {
			if q == x {
				return r.param(i)
			}
		}
		return unknown
	case *ssa.FreeVar:
		for i, q := range r.fn.FreeVars {
			if q == x {
				return r.param(len(r.fn.Params) + i)
			}
		}
		return unknown
	case *ssa.Alloc:
		if r.env[x] == nil && !r.reached[x.Block()] {
			return nil
		}
		return &value{kind: refKind, x: r.content(x, nil, use)}
	case *ssa.FieldAddr:
		if r.env[x] == nil && !r.reached[x.Block()] {
			return nil
		}
		return &value{kind: refKind, x: r.lasting(x, use)}
	case *ssa.MakeInterface:
		inner := r.of(x.X, use)
		if inner == nil {
			return nil
		}
		return &value{kind: boxKind, t: x.X.Type(), x: inner}
	}
	return r.env[v]
}

func (r *run) param(i int) *value {
	if i < len(r.params) && r.params[i] != nil {
		return r.params[i]
	}
	return unknown
}

func (r *run) compute(v ssa.Value, in ssa.Instruction) *value {
	switch x := v.(type) {
	case *ssa.Phi:
		var out *value
		for i, e := range x.Edges {
			if r.edgeRuns(x.Block().Preds[i], x.Block()) {
				out = join(out, r.of(e, x.Block().Preds[i].Instrs[len(x.Block().Preds[i].Instrs)-1]))
			}
		}
		return out
	case *ssa.BinOp:
		a, b := r.of(x.X, in), r.of(x.Y, in)
		switch x.Op {
		case token.EQL, token.NEQ, token.LSS, token.LEQ, token.GTR, token.GEQ:
			return compare(x.Op, a, b)
		}
		if a == nil || b == nil {
			return nil
		}
		return computed(x.Op, a, b, x.Type())
	case *ssa.UnOp:
		switch x.Op {
		case token.MUL:
			return r.load(x.X, in)
		case token.NOT:
			a := r.of(x.X, in)
			if a == nil {
				return nil
			}
			if b, ok := a.asBool(); ok {
				return boolOf(!b)
			}
		}
		return unknown
	case *ssa.Alloc, *ssa.MakeClosure, *ssa.MakeMap, *ssa.MakeChan, *ssa.MakeSlice, *ssa.FieldAddr, *ssa.IndexAddr:
		return isSet
	case *ssa.Range:
		return r.of(x.X, in)
	case *ssa.Next:
		return r.of(x.Iter, in)
	case *ssa.Lookup:
		if !x.CommaOk {
			v, _ := r.lookup(x, in)
			return v
		}
	case *ssa.MakeInterface:
		return r.of(x, in)
	case *ssa.ChangeType:
		return retyped(r.of(x.X, in), x.Type())
	case *ssa.ChangeInterface:
		return r.of(x.X, in)
	case *ssa.Convert:
		return converted(r.of(x.X, in), x.X.Type(), x.Type())
	case *ssa.Field:
		s := r.of(x.X, in)
		if s == nil {
			return nil
		}
		return s.field(x.Field)
	case *ssa.TypeAssert:
		if !x.CommaOk {
			res, _ := asserted(r.of(x.X, in), x.AssertedType)
			return res
		}
	case *ssa.Extract:
		return r.extract(x, in)
	case *ssa.Call:
		// the results of a call that gives more than one are read through Extract
		if res := r.results(x); len(res) == 1 {
			return res[0]
		}
	}
	return unknown
}

func (r *run) edgeRuns(pred, b *ssa.BasicBlock) bool {
	for i, s := range pred.Succs {
		if s == b && r.edges[edge{pred, i}] {
			return true
		}
	}
	return false
}

func (r *run) extract(x *ssa.Extract, in ssa.Instruction) *value {
	switch t := x.Tuple.(type) {
	case *ssa.TypeAssert:
		v, ok := asserted(r.of(t.X, in), t.AssertedType)
		if x.Index == 0 {
			return v
		}
		return ok
	case *ssa.Lookup:
		v, ok := r.lookup(t, in)
		if x.Index == 0 {
			return v
		}
		return ok
	case *ssa.Next:
		m := r.of(t.Iter, in)
		if m == nil {
			return nil
		}
		if x.Index == 0 && m.kind == nilKind {
			return boolOf(false) // no element
		}
	case *ssa.Call:
		if res := r.results(t); x.Index < len(res) {
			return res[x.Index]
		}
	}
	return unknown
}

// lookup is the outcome of m[k]: the value and the ok.
func (r *run) lookup(x *ssa.Lookup, in ssa.Instruction) (res, ok *value) {
	m := r.of(x.X, in)
	switch {
	case m == nil:
		return nil, nil
	case m.kind == nilKind:
		return zero(x.X.Type().Underlying().(*types.Map).Elem()), boolOf(false)
	}
	if r.p.tableOf(x.X.Type()) != nil {
		switch k := r.of(x.Index, in); {
		case k == nil:
			return nil, nil
		case k.kind == constKind:
			return r.p.under(x.X.Type(), k.c), unknown
		}
	}
	return unknown, unknown
}

// asserted is the outcome of v.(t): the value and the ok.
func asserted(v *value, t types.Type) (res, ok *value) {
	switch {
	case v == nil:
		return nil, nil
	case v.kind == nilKind:
		return zero(t), boolOf(false)
	case v.kind != boxKind || open(v.t) || open(t):
		return unknown, unknown
	}
	ok = boolOf(true)
	if v.orNil {
		ok = unknown
	}
	if iface, is := t.Underlying().(*types.Interface); is {
		if types.Implements(v.t, iface) {
			return v, ok
		}
		return isNil, boolOf(false)
	}
	if types.Identical(v.t, t) {
		if v.orNil {
			return join(v.x, zero(t)), ok
		}
		return v.x, ok
	}
	return zero(t), boolOf(false)
}

// open: the type is or holds a type parameter, so it stands for many types.
func open(t types.Type) bool {
	switch x := t.(type) {
	case *types.TypeParam:
		return true
	case *types.Pointer:
		return open(x.Elem())
	case *types.Slice:
		return open(x.Elem())
	case *types.Named:
		for i := 0; i < x.TypeArgs().Len(); i++ {
			if open(x.TypeArgs().At(i)) {
				return true
			}
		}
	}
	return false
}

func converted(v *value, from, to types.Type) *value {
	if v == nil {
		return nil
	}
	f, ok1 := from.Underlying().(*types.Basic)
	t, ok2 := to.Underlying().(*types.Basic)
	if v.kind != constKind || !ok1 || !ok2 {
		return unknown
	}
	switch {
	case f.Info()&types.IsString != 0 && t.Info()&types.IsString != 0, f.Info()&types.IsBoolean != 0 && t.Info()&types.IsBoolean != 0:
		return v
	case f.Info()&types.IsInteger != 0 && t.Info()&types.IsInteger != 0 && small(v.c):
		return v
	}
	return unknown
}

// small: the number has the same value in each integer type.
func small(c constant.Value) bool {
	n, ok := constant.Int64Val(constant.ToInt(c))
	return ok && n >= 0 && n < 128
}

// computed is a op b for two constants of the type t.
func computed(op token.Token, a, b *value, t types.Type) *value {
	basic, ok := t.Underlying().(*types.Basic)
	if !ok || a.kind != constKind || b.kind != constKind || a.c.Kind() != b.c.Kind() {
		return unknown
	}
	switch op {
	case token.ADD:
		if a.c.Kind() == constant.String {
			return constOf(constant.BinaryOp(a.c, op, b.c))
		}
	case token.SUB, token.MUL, token.AND, token.OR, token.AND_NOT:
	default:
		return unknown
	}
	if basic.Info()&types.IsInteger == 0 || a.c.Kind() != constant.Int {
		return unknown
	}
	c := constant.BinaryOp(a.c, op, b.c)
	switch op {
	case token.AND, token.OR, token.AND_NOT:
		// the result has no more bits than the operands
		if constant.Sign(a.c) >= 0 && constant.Sign(b.c) >= 0 {
			return constOf(c)
		}
	default:
		if small(c) {
			return constOf(c)
		}
	}
	return unknown
}

// retyped is v after a conversion to a type with the same fields.
func retyped(v *value, t types.Type) *value {
	switch {
	case v == nil:
	case v.kind == structKind:
		return &value{kind: structKind, t: t, fields: v.fields}
	case v.kind == refKind && v.x != nil && v.x.kind == structKind:
		return &value{kind: refKind, x: retyped(v.x, pointee(t)), orNil: v.orNil}
	}
	return v
}

// load is what is known about the content of an address when the instruction
// use runs.
func (r *run) load(addr ssa.Value, use ssa.Instruction) *value {
	if root, fields := r.owner(addr); root != nil {
		return r.now(root, fields, use)
	}
	return r.lasting(addr, use)
}

// lasting is what is known about the content of an address from the
// instruction use on: content leaves out each part that something can change
// later.
func (r *run) lasting(addr ssa.Value, use ssa.Instruction) *value {
	switch x := addr.(type) {
	case *ssa.Alloc:
		return r.content(x, nil, use)
	case *ssa.FieldAddr:
		if a, fields := fieldOf(x); a != nil {
			return r.content(a, fields, use)
		}
		s := r.lasting(x.X, use)
		if s == nil {
			return nil
		}
		return s.field(x.Field)
	case *ssa.IndexAddr, *ssa.Global:
		return unknown
	}
	a := r.of(addr, use)
	if a == nil {
		return nil
	}
	if a.kind != refKind {
		return unknown
	}
	return a.x
}

// fieldOf is the variable of this function that the address is a field of, and
// the numbers of the fields on the way to it.
func fieldOf(x *ssa.FieldAddr) (a *ssa.Alloc, fields []int) {
	for {
		fields = append(fields, x.Field)
		switch y := x.X.(type) {
		case *ssa.Alloc:
			slices.Reverse(fields)
			return y, fields
		case *ssa.FieldAddr:
			x = y
		default:
			return nil, nil
		}
	}
}

// content is what is known about a variable of this function, or about the
// field of it that the numbers lead to, at the instruction use and after it.
func (r *run) content(a *ssa.Alloc, fields []int, use ssa.Instruction) *value {
	if r.inside >= maxDepth || r.reads >= maxReads {
		return unknown // an object can hold itself
	}
	r.inside++
	defer func() { r.inside-- }()
	o := r.p.objectOf(a)
	left := r.anyRuns(o.left)
	if left && len(fields) > 0 && !r.p.keeps(o.t, fields[0]) {
		return unknown
	}
	n, base, outer := &o.part, zero(o.t), false
	for len(fields) > 0 && n.fields[fields[0]] != nil {
		v := r.stored(n, base, use, outer)
		if v == nil || v == unknown {
			return v
		}
		outer = outer || len(n.stores) > 0
		n, base, fields = n.fields[fields[0]], v.field(fields[0]), fields[1:]
	}
	v := r.partOf(n, base, use, outer)
	if len(fields) == 0 && n == &o.part && left && v != nil {
		return r.p.unchanged(v, o.t)
	}
	for _, i := range fields {
		if v == nil {
			return nil
		}
		v = v.field(i)
	}
	return v
}

// stored is what is known about a part of an object without the stores to its
// fields: the value of each store that can run, and the value base from before
// when no store surely comes before use. outer: a store to an object around
// the part can come later.
func (r *run) stored(n *part, base *value, use ssa.Instruction, outer bool) *value {
	r.reads += 1 + len(n.stores)
	if r.anyRuns(n.lost) {
		return unknown
	}
	var v *value
	covered := false
	for _, s := range n.stores {
		if r.reached[s.Block()] {
			v = join(v, r.of(s.Val, s))
			covered = covered || !outer && r.p.before(s, use)
		}
	}
	if !covered {
		v = join(v, base)
	}
	return v
}

// partOf is what is known about a part of an object with all its fields.
func (r *run) partOf(n *part, base *value, use ssa.Instruction, outer bool) *value {
	v := r.stored(n, base, use, outer)
	if v == nil || len(n.order) == 0 || r.anyRuns(n.lost) {
		return v
	}
	if v.kind != structKind {
		v = anyStruct(n.t)
	}
	out := &value{kind: structKind, t: v.t, fields: copied(v.fields)}
	for _, i := range n.order {
		f := r.partOf(n.fields[i], v.field(i), use, outer || len(n.stores) > 0)
		if f == nil {
			return nil
		}
		out.fields[i] = f
	}
	return out
}

func (r *run) anyRuns(ins []ssa.Instruction) bool {
	for _, in := range ins {
		if in == nil || r.reached[in.Block()] {
			return true
		}
	}
	return false
}

// anyStruct is a struct with fields that are not known.
func anyStruct(t types.Type) *value {
	v := &value{kind: structKind, t: t, fields: map[int]*value{}}
	for i := 0; i < t.Underlying().(*types.Struct).NumFields(); i++ {
		v.fields[i] = unknown
	}
	return v
}

func copied(m map[int]*value) map[int]*value {
	out := make(map[int]*value, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// before: on each way to b, a has run.
func (p *finder) before(a, b ssa.Instruction) bool {
	x, y := a.Block(), b.Block()
	if x != y {
		return x != nil && y != nil && x.Dominates(y)
	}
	return p.placeOf(a) < p.placeOf(b)
}

// placeOf is the place of an instruction in its block.
func (p *finder) placeOf(in ssa.Instruction) int {
	b := in.Block()
	pos := p.places[b]
	if pos == nil {
		pos = make(map[ssa.Instruction]int, len(b.Instrs))
		for i, x := range b.Instrs {
			pos[x] = i
		}
		p.places[b] = pos
	}
	return pos[in]
}

// results is what is known about the results of a call, or nil.
func (r *run) results(c *ssa.Call) []*value {
	cc := &c.Call
	if b, ok := cc.Value.(*ssa.Builtin); ok {
		if b.Name() == nilCheck {
			return []*value{r.of(cc.Args[0], c)}
		}
		if (b.Name() == "len" || b.Name() == "cap") && len(cc.Args) == 1 {
			a := r.of(cc.Args[0], c)
			switch {
			case a == nil:
				return []*value{nil}
			case a.kind == nilKind:
				return []*value{constOf(constant.MakeInt64(0))}
			case a.kind == constKind && a.c.Kind() == constant.String:
				return []*value{constOf(constant.MakeInt64(int64(len(constant.StringVal(a.c)))))}
			}
		}
		return nil
	}
	fn := cc.StaticCallee()
	given := cc.Args
	if cc.IsInvoke() {
		if r.of(cc.Value, c) == nil {
			return make([]*value, cc.Signature().Results().Len()) // not computed yet
		}
		if t := r.target(c); t != nil {
			fn, given = t, append([]ssa.Value{cc.Value}, cc.Args...)
		}
	}
	if fn == nil {
		return r.resultsOfAny(c)
	}
	arg := func(i int) *value {
		if x, ok := r.receiver(c, fn, i); ok {
			return x
		}
		return r.argument(given[i], c)
	}
	if f, ok := r.p.getter(fn); ok && len(given) == 1 && !r.p.computes(fn) {
		a := arg(0)
		switch {
		case a == nil:
			return []*value{nil}
		case isSlice(fn.Signature.Results().At(0).Type()):
			return nil // a message can have a default text
		case a.kind == nilKind:
			return []*value{zero(fn.Signature.Results().At(0).Type())}
		case a.kind == refKind && !a.orNil && a.now != nil:
			return []*value{a.now.field(f)}
		case a.kind == refKind && !a.orNil && a.x != nil && a.x.kind == structKind:
			return []*value{a.x.field(f)}
		}
		return nil
	}
	if !r.p.computes(fn) || r.depth >= maxDepth {
		return nil
	}
	args := make([]*value, len(fn.Params)+len(fn.FreeVars))
	for i := range fn.Params {
		if i < len(given) {
			if args[i] = arg(i).cut(maxDepth); args[i] == nil {
				return make([]*value, fn.Signature.Results().Len()) // not computed yet
			}
		}
	}
	q := r.p.quick(fn, args, r.depth+1)
	if q.failed {
		return nil
	}
	return q.rets
}

// maxTargets is how many functions a call of a function value can run when its
// results are computed.
const maxTargets = 4

// resultsOfAny is what is known about the results of a call that runs one of a
// few functions of the program.
func (r *run) resultsOfAny(c *ssa.Call) []*value {
	cc := &c.Call
	targets, all := r.p.Targets(r.fn, c)
	if cc.IsInvoke() || len(targets) == 0 || len(targets) > maxTargets || !all && !r.p.hidden(cc.Signature()) || r.depth >= maxDepth {
		return nil
	}
	out := make([]*value, cc.Signature().Results().Len())
	args := make([]*value, len(cc.Args))
	for i, a := range cc.Args {
		if args[i] = r.argument(a, c); args[i] == nil {
			return out // not computed yet
		}
		args[i] = args[i].cut(maxDepth)
	}
	for _, fn := range targets {
		if fn == nil || !r.p.computes(fn) || len(fn.Params) != len(args) {
			return nil
		}
		// nothing is said about the captured variables of a function literal
		q := r.p.quick(fn, append(slices.Clip(slices.Clone(args)), make([]*value, len(fn.FreeVars))...), r.depth+1)
		if q.failed || len(q.rets) != len(out) {
			return nil
		}
		for i := range out {
			out[i] = join(out[i], q.rets[i])
		}
	}
	return out
}

func isSlice(t types.Type) bool {
	_, ok := t.Underlying().(*types.Slice)
	return ok
}

// getter: the generated getter of a protobuf field. It gives the field, and
// the zero value for a nil message. Its body need not be in the program.
func getter(fn *ssa.Function) (field int, ok bool) {
	name, is := strings.CutPrefix(fn.Name(), "Get")
	recv := fn.Signature.Recv()
	if !is || recv == nil || fn.Signature.Params().Len() != 0 || fn.Signature.Results().Len() != 1 {
		return 0, false
	}
	ptr, is := recv.Type().Underlying().(*types.Pointer)
	if !is {
		return 0, false
	}
	st, is := ptr.Elem().Underlying().(*types.Struct)
	if !is {
		return 0, false
	}
	field = -1
	for i := 0; i < st.NumFields(); i++ {
		if f := st.Field(i); f.Name() == name && types.Identical(f.Type(), fn.Signature.Results().At(0).Type()) {
			field = i
		}
	}
	return field, field >= 0 && isMessage(ptr.Elem())
}

// isMessage: the type is a generated protobuf message.
func isMessage(t types.Type) bool {
	n, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return false
	}
	for i := 0; i < n.NumMethods(); i++ {
		if n.Method(i).Name() == "ProtoMessage" {
			return true
		}
	}
	return false
}
