package special

import (
	"go/constant"
	"go/token"
	"go/types"
	"slices"

	"golang.org/x/tools/go/ssa"
)

// This file finds the type of the object that a map holds under a constant
// key.
//
// A program often keeps one object for each kind of work in a map, and takes
// one of them with a constant that the caller gives:
//
//	func (s *service) add(j job)          { s.jobs[j.Kind()] = j }
//	func (s *service) run(k kind, v data) { s.jobs[k].Do(v) }
//
// Code outside the program cannot write into a map whose type names a closed
// type, so such a map holds what the writes of the program put into maps of
// its type. Each write has a constant key, or the object says its key itself.
// So a constant key leaves few types, and when it leaves one, the call through
// the interface runs the method of this type.

// table is what the program writes into the maps of one type.
type table struct {
	writes []write
	held   map[string]*value // by key, see under
}

// write is m[key] = val in the function fn.
type write struct {
	fn       *ssa.Function
	at       ssa.Instruction
	key, val ssa.Value
}

// tableOf is the table of a map type; nil for a type whose maps are not
// followed.
func (p *finder) tableOf(t types.Type) *table {
	m, ok := t.Underlying().(*types.Map)
	if !ok || !p.hidden(m) {
		return nil
	}
	if i, ok := m.Elem().Underlying().(*types.Interface); !ok || i.NumMethods() == 0 {
		return nil
	}
	tb, _ := p.tables.At(m).(*table)
	if tb == nil {
		tb = &table{held: map[string]*value{}}
		p.tables.Set(m, tb)
	}
	return tb
}

// under is what is known about the value under a constant key in a map of the
// type t. The map can also have no such key.
func (p *finder) under(t types.Type, key constant.Value) *value {
	tb := p.tableOf(t)
	if tb == nil {
		return unknown
	}
	k := key.ExactString()
	if v, ok := tb.held[k]; ok {
		return v
	}
	tb.held[k] = unknown // a function that fills the table can also read it
	elem := t.Underlying().(*types.Map).Elem()
	var only types.Type
	for _, w := range tb.writes {
		ts, ok := p.written(w, key, elem, 0)
		if !ok {
			return unknown
		}
		for _, x := range ts {
			if only != nil && !types.Identical(only, x) {
				return unknown
			}
			only = x
		}
	}
	if only != nil {
		tb.held[k] = &value{kind: boxKind, t: only, x: unknown, orNil: true}
	}
	return tb.held[k]
}

// maxCallers is how many calls a write is followed back through.
const maxCallers = 3

// written are the types of the objects that the write w can put under the
// key. Not ok: they are not known.
func (p *finder) written(w write, key constant.Value, elem types.Type, depth int) (ts []types.Type, ok bool) {
	r := p.fills[w.fn]
	if r == nil {
		r = p.eval(w.fn, nil, 1)
		p.fills[w.fn] = r
	}
	if r.failed {
		return nil, false
	}
	if !r.reached[w.at.Block()] {
		return nil, true
	}
	k, v := r.of(w.key, w.at), r.of(w.val, w.at)
	if v == nil || v.kind == nilKind {
		return nil, true
	}
	if k != nil && k.kind == constKind {
		if !constant.Compare(k.c, token.EQL, key) {
			return nil, true
		}
		if v.kind == boxKind {
			return []types.Type{v.t}, true
		}
	} else if m := keyOf(w.key, w.val); m != nil {
		i := elem.Underlying().(*types.Interface)
		can := p.boxed
		if v.kind == boxKind {
			can = []types.Type{v.t}
		} else if !p.ownMethods(i) {
			return nil, false
		}
		for _, t := range can {
			if !types.Implements(t, i) {
				continue
			}
			if c := p.constantResult(t, m); c == nil || constant.Compare(c, token.EQL, key) {
				ts = append(ts, t)
			}
		}
		return ts, true
	} else if v.kind == boxKind && !isParam(w.key) {
		return []types.Type{v.t}, true
	}
	// a function that puts its own arguments into the map
	if !isParam(w.key) && !isParam(w.val) || depth == maxCallers {
		return nil, false
	}
	calls, ok := p.callsTo(w.fn)
	if !ok {
		return nil, false
	}
	for _, c := range calls {
		args := arguments(c.at.(ssa.CallInstruction), w.fn)
		if args == nil {
			return nil, false
		}
		next := write{fn: c.fn, at: c.at, key: w.key, val: w.val}
		for i, q := range w.fn.Params {
			if q == w.key {
				next.key = args[i]
			}
			if q == w.val {
				next.val = args[i]
			}
		}
		more, ok := p.written(next, key, elem, depth+1)
		if !ok {
			return nil, false
		}
		ts = append(ts, more...)
	}
	return ts, true
}

// ownMethods: only a type of the program can have the methods of i.
func (p *finder) ownMethods(i *types.Interface) bool {
	for k := 0; k < i.NumMethods(); k++ {
		if m := i.Method(k); !m.Exported() && p.own[m.Pkg()] || p.hidden(m.Type()) {
			return true
		}
	}
	return false
}

func isParam(v ssa.Value) bool {
	_, ok := v.(*ssa.Parameter)
	return ok
}

// keyOf is the method that gives the key of an object that the program puts
// into a map under its own key: m[x.Kind()] = x.
func keyOf(key, val ssa.Value) *types.Func {
	c, ok := key.(*ssa.Call)
	if !ok {
		return nil
	}
	if c.Call.IsInvoke() {
		if len(c.Call.Args) == 0 && sameValue(c.Call.Value, val) {
			return c.Call.Method
		}
		return nil
	}
	f := c.Call.StaticCallee()
	mi, ok := val.(*ssa.MakeInterface)
	if f == nil || !ok || len(c.Call.Args) != 1 || f.Signature.Recv() == nil || !sameValue(c.Call.Args[0], mi.X) {
		return nil
	}
	m, _ := f.Object().(*types.Func)
	return m
}

// sameValue: a and b are one value, or two reads of a variable that is
// written once.
func sameValue(a, b ssa.Value) bool {
	if a == b {
		return true
	}
	x, ok1 := a.(*ssa.UnOp)
	y, ok2 := b.(*ssa.UnOp)
	if !ok1 || !ok2 || x.Op != token.MUL || y.Op != token.MUL || x.X != y.X {
		return false
	}
	al, ok := x.X.(*ssa.Alloc)
	if !ok {
		return false
	}
	writes := 0
	for _, in := range *al.Referrers() {
		switch in := in.(type) {
		case *ssa.Store:
			if in.Addr != al {
				return false
			}
			writes++
		case *ssa.UnOp, *ssa.DebugRef:
		case *ssa.MakeClosure:
			for i, v := range in.Bindings {
				if v == al && writesVar(in.Fn.(*ssa.Function).FreeVars[i]) {
					return false
				}
			}
		default:
			return false
		}
	}
	return writes == 1
}

// writesVar: the function literal can write the captured variable.
func writesVar(v *ssa.FreeVar) bool {
	for _, in := range *v.Referrers() {
		switch in.(type) {
		case *ssa.UnOp, *ssa.DebugRef:
		default:
			return true
		}
	}
	return false
}

// constantResult is the constant that the method m of each object of the type
// t gives; nil when it is not known.
func (p *finder) constantResult(t types.Type, m *types.Func) constant.Value {
	obj, _, _ := types.LookupFieldOrMethod(t, false, m.Pkg(), m.Name())
	f, ok := obj.(*types.Func)
	if !ok {
		return nil
	}
	fn := p.prog.FuncValue(f)
	if fn == nil || !p.computes(fn) {
		return nil
	}
	args := make([]*value, len(fn.Params))
	for i := range args {
		args[i] = unknown
	}
	r := p.quick(fn, args, 1)
	if r.failed || len(r.rets) != 1 || r.rets[0] == nil || r.rets[0].kind != constKind {
		return nil
	}
	return r.rets[0].c
}

// site is a call in the function fn.
type site struct {
	fn *ssa.Function
	at ssa.Instruction
}

// callsTo are all calls of fn in the program. Not ok: other code can call it
// too, because fn is used as a value, or because nothing here calls it.
func (p *finder) callsTo(fn *ssa.Function) ([]site, bool) {
	if p.calls == nil {
		p.calls, p.asValue = map[*ssa.Function][]site{}, map[*ssa.Function]bool{}
		for f := range p.live {
			for _, b := range f.Blocks {
				for _, in := range b.Instrs {
					ci, isCall := in.(ssa.CallInstruction)
					if isCall {
						ts, _ := p.Targets(f, ci)
						for _, t := range ts {
							if t != nil {
								p.calls[t] = append(p.calls[t], site{f, in})
							}
						}
						if cc := ci.Common(); cc.IsInvoke() && (len(ts) == 0 || slices.Contains(ts, nil)) {
							for _, t := range p.implementers(cc.Method) {
								p.asValue[t] = true
							}
						}
					}
					for i, op := range in.Operands(nil) {
						if g, ok := (*op).(*ssa.Function); ok && !(isCall && i == 0 && !ci.Common().IsInvoke()) {
							p.asValue[g] = true
						}
					}
				}
			}
		}
	}
	return p.calls[fn], len(p.calls[fn]) > 0 && !p.asValue[fn]
}
