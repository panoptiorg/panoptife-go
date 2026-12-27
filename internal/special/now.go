package special

import (
	"go/token"
	"slices"

	"golang.org/x/tools/go/ssa"
)

// This file finds what an object holds when one instruction runs.
//
// content (eval.go) says what stays true from an instruction on, so each later
// change of a field takes away what is known about it. That is the right
// question for an object that other code can have. But an object that only this
// function has, or that only this function got from its caller, holds at an
// instruction just what the function did on the way to it:
//
//	req := &request{kind: open}
//	s.create(req) // a function deep in create sets req.kind to closed
//
//	func (s *service) create(req *request) {
//		r := s.runners[req.kind] // here it is open
//		r.run(req)
//	}
//
// So the content is found by a walk back from the instruction to the place
// where the object was made or, for an argument, to the start of the function.
// The caller says what the object holds there, and that no other code has it.
// Other code can have the object from the moment when its pointer goes to a
// place that is not followed. From then on only a field that nothing in the
// program changes is known.

type eventKind uint8

const (
	isMade  eventKind = iota // the function makes the object; it holds the zero value
	isWrote                  // the function writes the part
	isHit                    // the instruction can write the part
	isLoose                  // from here on the part can change at any time
	isLeft                   // from here on other code can have the object
)

// event is an instruction that changes what is known about an object.
type event struct {
	pos   int // the place in the block
	kind  eventKind
	part  *part
	store *ssa.Store // isWrote
}

// eventsOf are the events of an object by block, in the order of the code.
func (p *finder) eventsOf(o *object) map[*ssa.BasicBlock][]event {
	if o.events != nil {
		return o.events
	}
	o.events = map[*ssa.BasicBlock][]event{}
	add := func(at ssa.Instruction, e event) {
		e.pos = p.placeOf(at)
		o.events[at.Block()] = append(o.events[at.Block()], e)
	}
	if a, ok := o.root.(*ssa.Alloc); ok {
		add(a, event{kind: isMade})
	}
	var each func(n *part)
	each = func(n *part) {
		for _, s := range n.stores {
			add(s, event{kind: isWrote, part: n, store: s})
		}
		for _, in := range n.hit {
			add(in, event{kind: isHit, part: n})
		}
		for _, in := range n.loose {
			add(in, event{kind: isLoose, part: n})
		}
		for _, i := range n.order {
			each(n.fields[i])
		}
	}
	each(&o.part)
	for _, in := range o.left {
		add(in, event{kind: isLeft})
	}
	for _, l := range o.events {
		slices.SortStableFunc(l, func(a, b event) int { return a.pos - b.pos })
	}
	return o.events
}

// back walks from the instruction use back over the events of an object that
// can run before it. visit says whether the walk ends at the event on this way.
// start: a way comes from the start of the function. odd: a way comes from a
// place that is not known.
func (r *run) back(o *object, use ssa.Instruction, visit func(event) bool) (start, odd bool) {
	events := r.p.eventsOf(o)
	seen := map[*ssa.BasicBlock]bool{}
	var todo []*ssa.BasicBlock
	block := func(b *ssa.BasicBlock, before int) {
		l := events[b]
		for i := len(l) - 1; i >= 0; i-- {
			if (before < 0 || l[i].pos < before) && visit(l[i]) {
				return
			}
		}
		switch {
		case b == r.fn.Blocks[0]:
			start = true
		case len(b.Preds) == 0:
			odd = true // the code after a recover
		}
		for _, q := range b.Preds {
			if !seen[q] && r.edgeRuns(q, b) {
				seen[q] = true
				todo = append(todo, q)
			}
		}
	}
	block(use.Block(), r.p.placeOf(use))
	for len(todo) > 0 {
		b := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		block(b, -1)
	}
	return start, odd
}

// owner is the variable or the parameter whose object the address or the
// pointer v leads to, with the numbers of the fields on the way. nil: it is
// not known.
func (r *run) owner(v ssa.Value) (root ssa.Value, fields []int) {
	for {
		switch x := v.(type) {
		case *ssa.Alloc:
			slices.Reverse(fields)
			return x, fields
		case *ssa.Parameter:
			if r.start(x) == nil {
				return nil, nil
			}
			slices.Reverse(fields)
			return x, fields
		case *ssa.FieldAddr:
			fields = append(fields, x.Field)
			v = x.X
		case *ssa.UnOp:
			// a variable that gets the pointer once, as a parameter does that a
			// function literal captures
			a, ok := x.X.(*ssa.Alloc)
			if !ok || x.Op != token.MUL {
				return nil, nil
			}
			s := r.p.onlyStore(a)
			if s == nil || !r.p.before(s, x) {
				return nil, nil
			}
			v = s.Val
		default:
			return nil, nil
		}
	}
}

// onlyStore is the store to the variable a when nothing else writes it.
func (p *finder) onlyStore(a *ssa.Alloc) *ssa.Store {
	s, ok := p.stores[a]
	if !ok {
		if o := p.objectOf(a); len(o.stores) == 1 && len(o.lost) == 0 && len(o.left) == 0 && len(o.order) == 0 {
			s = o.stores[0]
		}
		p.stores[a] = s
	}
	return s
}

// start is what the caller says about the content of the object behind the
// parameter q when the function starts, or nil when other code can have it.
func (r *run) start(q *ssa.Parameter) *value {
	for i, x := range r.fn.Params {
		if x == q && i < len(r.starts) {
			return r.starts[i]
		}
	}
	return nil
}

// apart: when the instruction use runs, no other code can have the object.
// Else shared says that other code can have it, and open holds the parts that
// can change at any time.
func (r *run) apart(o *object, use ssa.Instruction) (shared bool, open map[*part]bool) {
	if !r.anyRuns(o.left) && !r.anyRuns(o.anyLoose) {
		return false, nil
	}
	_, odd := r.back(o, use, func(e event) bool {
		switch e.kind {
		case isMade:
			return true
		case isLeft:
			shared = true
		case isLoose:
			if open == nil {
				open = map[*part]bool{}
			}
			open[e.part] = true
		}
		return false
	})
	return shared || odd, open
}

// now is what is known about the content of the object of root, or of the field
// of it that the numbers lead to, when the instruction use runs. root is a
// variable of this function or a parameter with a start.
func (r *run) now(root ssa.Value, fields []int, use ssa.Instruction) *value {
	if r.inside >= maxDepth || r.reads >= maxReads {
		return unknown // an object can hold itself
	}
	r.inside++
	defer func() { r.inside-- }()
	o := r.p.objectOf(root)
	if o.lostTrack {
		return unknown
	}
	shared, open := r.apart(o, use)
	if shared && len(fields) > 0 && !r.p.keeps(o.t, fields[0]) {
		return unknown
	}
	n := &o.part
	for len(fields) > 0 && n.fields[fields[0]] != nil {
		n, fields = n.fields[fields[0]], fields[1:]
	}
	var v *value
	if len(fields) > 0 {
		v = r.partNow(o, n, open, use)
	} else {
		v = r.allNow(o, n, open, use)
		if n == &o.part && shared && v != nil {
			return r.p.unchanged(v, o.t)
		}
	}
	for _, i := range fields {
		if v == nil {
			return nil
		}
		v = v.field(i)
	}
	return v
}

// allNow is what is known about the part n with all its fields.
func (r *run) allNow(o *object, n *part, open map[*part]bool, use ssa.Instruction) *value {
	v := r.partNow(o, n, open, use)
	if v == nil || len(n.order) == 0 {
		return v
	}
	if v.kind != structKind {
		v = anyStruct(n.t)
	}
	out := &value{kind: structKind, t: v.t, fields: copied(v.fields)}
	for _, i := range n.order {
		f := r.allNow(o, n.fields[i], open, use)
		if f == nil {
			return nil
		}
		out.fields[i] = f
	}
	return out
}

// partNow is what is known about the part n without the writes to a field of
// it alone.
func (r *run) partNow(o *object, n *part, open map[*part]bool, use ssa.Instruction) *value {
	for x := n; x != nil; x = x.of {
		if open[x] {
			return unknown
		}
	}
	r.reads++
	var v *value
	// inner is the content of the part n when x is the content of the part
	// from, which is around it
	inner := func(x *value, from *part) *value {
		var way []int
		for q := n; q != from; q = q.of {
			way = append(way, q.index)
		}
		for i := len(way) - 1; i >= 0 && x != nil; i-- {
			x = x.field(way[i])
		}
		return x
	}
	start, odd := r.back(o, use, func(e event) bool {
		if e.kind == isMade {
			v = join(v, inner(zero(o.t), &o.part))
			return true
		}
		if e.kind == isLeft || !n.isIn(e.part) {
			return false
		}
		if e.kind == isWrote {
			v = join(v, inner(r.of(e.store.Val, e.store), e.part))
		} else {
			v = unknown
		}
		return true
	})
	if odd {
		return unknown
	}
	if start {
		if q, ok := o.root.(*ssa.Parameter); ok {
			v = join(v, inner(r.start(q), &o.part))
		} else {
			v = unknown
		}
	}
	return v
}

// isIn: n is the part p or lies in it.
func (n *part) isIn(p *part) bool {
	for ; n != nil; n = n.of {
		if n == p {
			return true
		}
	}
	return false
}

// argument is what is known about the value v that the instruction at gives to
// a function. A call runs the function at once, so for the pointer to an
// object that no other code has it also says what the object holds now.
func (r *run) argument(v ssa.Value, at ssa.Instruction) *value {
	x := r.of(v, at)
	if _, ok := at.(*ssa.Call); !ok || x == nil || x.kind != refKind {
		return x
	}
	root, fields := r.owner(v)
	if root == nil {
		return x
	}
	o := r.p.objectOf(root)
	if o.lostTrack || o.twice[at] {
		return x
	}
	if shared, open := r.apart(o, at); shared || len(open) > 0 {
		return x
	}
	now := r.now(root, fields, at)
	if now == nil {
		return nil
	}
	if now == unknown || equal(now, x.x) {
		return x
	}
	out := *x
	out.now = now
	return &out
}
