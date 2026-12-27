package special

import (
	"go/types"
	"slices"

	"golang.org/x/tools/go/ssa"
)

// This file finds the records for all callers that no call needs. When each
// call of a function goes to a copy of it, the record for all callers holds
// code that no caller switches on:
//
//	func load(full bool) { v := "-"; if full { v = secret() }; log(v) }
//	load(false)
//
// Such a record stays in the facts, because a function of another repository
// can call it, but it says that only its copies are called here.

// markUncalled sets OnlyCopies.
func (p *finder) markUncalled(all, copies []*Copy) {
	general := make(map[*ssa.Function]*Copy, len(all))
	for _, c := range all {
		general[c.Fn] = c
	}
	copied := map[*ssa.Function]bool{}
	for _, c := range copies {
		copied[c.Fn] = true
	}
	// a function literal runs only where its maker runs
	can := func(fn *ssa.Function) bool {
		for fn.Parent() != nil {
			fn = fn.Parent()
		}
		return copied[fn] && (p.Generated == nil || !p.Generated(fn)) && !p.calledFromOutside(fn)
	}
	needed := map[*ssa.Function]bool{}
	var todo []*Copy
	need := func(fn *ssa.Function) {
		if fn != nil && !needed[fn] {
			needed[fn] = true
			c := general[fn]
			if c == nil {
				c = &Copy{Fn: fn} // a wrapper without a record
			}
			todo = append(todo, c)
		}
	}
	for _, c := range all {
		if !can(c.Fn) {
			need(c.Fn)
		}
	}
	for fn := range p.live {
		if general[fn] == nil {
			need(fn) // it gives the package variables their values
		}
	}
	todo = append(todo, copies...)
	for len(todo) > 0 {
		c := todo[0]
		todo = todo[1:]
		p.runsOf(c, need)
	}
	for _, c := range all {
		c.OnlyCopies = !needed[c.Fn]
	}
}

// runsOf calls need for each function whose record for all callers the copy c
// calls or holds as a value.
func (p *finder) runsOf(c *Copy, need func(*ssa.Function)) {
	for b := range c.runs() {
		for _, in := range b.Instrs {
			ci, isCall := in.(ssa.CallInstruction)
			if isCall {
				ts, _ := p.Targets(c.Fn, ci)
				if one := c.Only[ci]; one != nil {
					ts = []*ssa.Function{one}
				} else if cc := ci.Common(); cc.IsInvoke() && (len(ts) == 0 || slices.Contains(ts, nil)) {
					ts = append(p.implementers(cc.Method), ts...)
				} else if len(ts) == 0 {
					ts = append(ts, cc.StaticCallee())
				}
				for i, t := range ts {
					if own := c.Calls[ci]; len(own) != len(ts) || own[i] == nil {
						need(t)
					}
				}
			}
			mc, isClosure := in.(*ssa.MakeClosure)
			if isClosure && c.Closures[mc] != nil {
				continue
			}
			for i, op := range in.Operands(nil) {
				if g, ok := (*op).(*ssa.Function); ok && !(isCall && i == 0 && !ci.Common().IsInvoke()) {
					need(g)
				}
			}
		}
	}
}

// runs are the blocks that the copy does not switch off.
func (c *Copy) runs() map[*ssa.BasicBlock]bool {
	seen := map[*ssa.BasicBlock]bool{}
	var walk func(*ssa.BasicBlock)
	walk = func(b *ssa.BasicBlock) {
		if b == nil || seen[b] {
			return
		}
		seen[b] = true
		if t := c.Taken[b]; t != nil {
			walk(t)
			return
		}
		for _, s := range b.Succs {
			walk(s)
		}
	}
	if len(c.Fn.Blocks) > 0 {
		walk(c.Fn.Blocks[0])
	}
	walk(c.Fn.Recover)
	return seen
}

// calledFromOutside reports whether a library can call the method fn: a library
// of the program declares an interface with this method.
func (p *finder) calledFromOutside(fn *ssa.Function) bool {
	if fn.Signature.Recv() == nil {
		return false
	}
	if p.libraryMethods == nil {
		p.libraryMethods = map[string][]*types.Signature{}
		add := func(t types.Type) {
			i, ok := t.Underlying().(*types.Interface)
			if !ok {
				return
			}
			n, _ := types.Unalias(t).(*types.Named)
			for m := range i.Methods() {
				s := m.Signature()
				if n != nil && n.TypeParams().Len() > 0 {
					s = nil // the parameters can have each type
				}
				p.libraryMethods[m.Name()] = append(p.libraryMethods[m.Name()], s)
			}
		}
		add(types.Universe.Lookup("error").Type())
		seen := map[*types.Package]bool{}
		var visit func(q *types.Package)
		visit = func(q *types.Package) {
			if seen[q] {
				return
			}
			seen[q] = true
			for _, name := range q.Scope().Names() {
				if o, ok := q.Scope().Lookup(name).(*types.TypeName); ok && !p.own[q] {
					add(o.Type())
				}
			}
			for _, i := range q.Imports() {
				visit(i)
			}
		}
		for q := range p.own {
			visit(q)
		}
	}
	return slices.ContainsFunc(p.libraryMethods[fn.Name()], func(s *types.Signature) bool {
		return s == nil || types.Identical(s, fn.Signature)
	})
}
