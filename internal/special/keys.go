package special

import (
	"go/types"

	"golang.org/x/tools/go/ssa"
)

// This file finds the constant keys of maps. A helper that reads a map or a
// header under a key that its caller names (cache.Get("user")) has one record
// for all keys: what one caller puts under "user" then comes out for the
// caller that asks for "order". In a copy for the callers that give the same
// key, the key is this constant.

// keysOf gives the values that fn uses as a key and that are no constants
// themselves, in the order of the code.
func (p *finder) keysOf(fn *ssa.Function) []keyUse {
	if !p.Keys {
		return nil
	}
	uses, ok := p.keyUses[fn]
	if ok {
		return uses
	}
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			for _, v := range keysIn(in) {
				if _, is := v.(*ssa.Const); !is {
					uses = append(uses, keyUse{in, v})
				}
			}
		}
	}
	p.keyUses[fn] = uses
	return uses
}

// keyUse is a value that the instruction at uses as a key.
type keyUse struct {
	at  ssa.Instruction
	key ssa.Value
}

// keysIn gives the values that the instruction uses as the key of a map, or
// gives to a parameter that has the name of a key: context.WithValue,
// http.Header.Get. A copy of the function for a constant argument is right for
// each call, so the name only tells where a copy is worth its size.
func keysIn(in ssa.Instruction) (out []ssa.Value) {
	switch x := in.(type) {
	case *ssa.Lookup:
		if _, ok := x.X.Type().Underlying().(*types.Map); ok {
			out = append(out, x.Index)
		}
	case *ssa.MapUpdate:
		out = append(out, x.Key)
	case ssa.CallInstruction:
		cc := x.Common()
		sig, args := cc.Signature(), cc.Args
		if !cc.IsInvoke() && sig.Recv() != nil && len(args) > 0 {
			args = args[1:]
		}
		for i := 0; i < min(sig.Params().Len(), len(args)); i++ {
			if name := sig.Params().At(i).Name(); name == "key" || name == "k" {
				out = append(out, args[i])
			}
		}
	}
	return out
}

// constKey is the constant that the key v has in this reading, or nil.
func (r *run) constKey(u keyUse) *ssa.Const {
	t, x := u.key.Type(), r.of(u.key, u.at)
	for x != nil && x.kind == boxKind && !x.orNil {
		t, x = x.t, x.x
	}
	switch {
	case x == nil:
		return nil
	case x.kind == constKind:
		return ssa.NewConst(x.c, t)
	case x.kind == structKind && len(x.fields) == 0:
		if n, ok := types.Unalias(t).(*types.Named); ok && !open(n) {
			return ssa.NewConst(nil, t) // key{}
		}
	}
	return nil
}

// constKeys gives the keys of the function that are one constant in this
// reading.
func (r *run) constKeys() map[ssa.Value]*ssa.Const {
	out := map[ssa.Value]*ssa.Const{}
	other := map[ssa.Value]bool{}
	for _, u := range r.p.keysOf(r.fn) {
		if !r.reached[u.at.Block()] {
			continue
		}
		c := r.constKey(u)
		if old := out[u.key]; c == nil || old != nil && old.String() != c.String() {
			other[u.key] = true
			continue
		}
		out[u.key] = c
	}
	for v := range other {
		delete(out, v)
	}
	return out
}
