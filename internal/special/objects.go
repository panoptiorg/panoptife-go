package special

import (
	"go/types"

	"golang.org/x/tools/go/ssa"
)

// This file finds the types of the objects whose methods a library calls:
// fmt.Fprintf(w, ...) calls w.Write. A helper that gets w from its callers has
// one record for all writers. In a copy for the callers that give the same type
// of writer, the method is known.

// objectsOf gives the interface values of fn whose methods a library calls, in
// the order of the code.
func (p *finder) objectsOf(fn *ssa.Function) []keyUse {
	if p.Objects == nil {
		return nil
	}
	uses, ok := p.objectUses[fn]
	if ok {
		return uses
	}
	for _, ci := range callsOf(fn) {
		for _, v := range p.Objects(ci) {
			uses = append(uses, keyUse{ci, v})
		}
	}
	p.objectUses[fn] = uses
	return uses
}

// knownTypes gives the objects of the function that have one type in this
// reading.
func (r *run) knownTypes() map[ssa.Value]types.Type {
	out := map[ssa.Value]types.Type{}
	other := map[ssa.Value]bool{}
	for _, u := range r.p.objectsOf(r.fn) {
		if !r.reached[u.at.Block()] {
			continue
		}
		v := r.of(u.key, u.at)
		if v == nil || v.kind != boxKind || open(v.t) || out[u.key] != nil && !types.Identical(out[u.key], v.t) {
			other[u.key] = true
			continue
		}
		out[u.key] = v.t
	}
	for v := range other {
		delete(out, v)
	}
	return out
}
