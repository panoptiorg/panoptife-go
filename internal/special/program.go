package special

import (
	"go/token"
	"go/types"
	"slices"
	"strconv"

	"golang.org/x/tools/go/ssa"
)

// This file has the facts about the whole program that one reading of a
// function needs: the text of a type, and which parameters of a function can
// decide a condition.

// nilCheck is a builtin of package ssa: it gives back its first argument, the
// receiver of a method of a value that is called through a pointer.
const nilCheck = "ssa:wrapnilchk"

func pointee(t types.Type) types.Type {
	if p, ok := t.Underlying().(*types.Pointer); ok {
		return p.Elem()
	}
	return t
}

// typeText is a text for the type: two types that are not identical never have
// the same one. A package can declare a type of one name in many functions.
func (p *finder) typeText(t types.Type) string {
	if s, ok := p.names[t]; ok {
		return s
	}
	s := types.TypeString(t, nil)
	same := p.sameName[s]
	i := slices.IndexFunc(same, func(x types.Type) bool { return types.Identical(x, t) })
	if i < 0 {
		i = len(same)
		p.sameName[s] = append(same, t)
	}
	if i > 0 {
		s += "#" + strconv.Itoa(i)
	}
	p.names[t] = s
	return s
}

// computes: the results of the function are computed for the arguments of a
// call. Only small functions of the program are.
func (p *finder) computes(fn *ssa.Function) bool {
	if !p.has[fn] || len(fn.Blocks) > 16 || fn.Signature.Results().Len() == 0 {
		return false
	}
	n := 0
	for _, b := range fn.Blocks {
		n += len(b.Instrs)
	}
	return n <= 120
}

// argument is an argument of a call: its value depends on the parameters in
// bits of the function in.
type argument struct {
	in   *ssa.Function
	bits uint64
}

type param struct {
	fn *ssa.Function
	i  int
}

// findDeciding fills deciding: for each function the parameters and captured
// variables (as bits, the captured variables after the parameters) that can
// decide a condition, which method a call through an interface runs, or the key
// of a map, in it or in a function that it calls.
func (p *finder) findDeciding() {
	uses := map[param][]argument{}
	var todo []param
	add := func(fn *ssa.Function, bits uint64) {
		fresh := bits &^ p.deciding[fn]
		if fresh == 0 {
			return
		}
		p.deciding[fn] |= fresh
		for i := 0; i < 64; i++ {
			if fresh&(1<<i) != 0 {
				todo = append(todo, param{fn, i})
			}
		}
	}
	for _, fn := range p.Funcs {
		bits := p.dependencies(fn)
		var conds uint64
		for _, u := range p.keysOf(fn) {
			conds |= bits[u.key]
		}
		for _, u := range p.objectsOf(fn) {
			conds |= bits[u.key]
		}
		for _, b := range fn.Blocks {
			for _, in := range b.Instrs {
				switch x := in.(type) {
				case *ssa.If:
					conds |= bits[x.Cond]
				case *ssa.MakeClosure:
					f := x.Fn.(*ssa.Function)
					for i, v := range x.Bindings {
						if n := bits[v]; n != 0 {
							uses[param{f, len(f.Params) + i}] = append(uses[param{f, len(f.Params) + i}], argument{fn, n})
						}
					}
				}
				ci, ok := in.(ssa.CallInstruction)
				if !ok {
					continue
				}
				targets := p.choices(fn, ci)
				if cc := ci.Common(); cc.IsInvoke() && len(targets) > 1 {
					conds |= bits[cc.Value]
				}
				for _, t := range targets {
					if t == nil {
						continue
					}
					for i, v := range arguments(ci, t) {
						if v != nil && bits[v] != 0 {
							uses[param{t, i}] = append(uses[param{t, i}], argument{fn, bits[v]})
						}
					}
				}
			}
		}
		add(fn, conds)
	}
	for len(todo) > 0 {
		x := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for _, u := range uses[x] {
			add(u.in, u.bits)
		}
	}
}

// arguments are the values that the parameters of the target t get at a call;
// nil when the call does not fit the target.
func arguments(ci ssa.CallInstruction, t *ssa.Function) []ssa.Value {
	cc := ci.Common()
	args := cc.Args
	if cc.IsInvoke() {
		args = append([]ssa.Value{cc.Value}, cc.Args...)
	}
	if len(args) != len(t.Params) {
		return nil
	}
	if mc, ok := cc.Value.(*ssa.MakeClosure); ok && mc.Fn == t {
		args = append(append([]ssa.Value{}, args...), mc.Bindings...)
	}
	return args
}

// dependencies gives, for each value of fn, the parameters and captured
// variables that it is made from.
func (p *finder) dependencies(fn *ssa.Function) map[ssa.Value]uint64 {
	bits := map[ssa.Value]uint64{}
	for i, v := range fn.Params {
		if i < 64 {
			bits[v] = 1 << i
		}
	}
	for i, v := range fn.FreeVars {
		if j := len(fn.Params) + i; j < 64 {
			bits[v] = 1 << j
		}
	}
	for change := true; change; {
		change = false
		set := func(v ssa.Value, n uint64) {
			if n&^bits[v] != 0 {
				bits[v] |= n
				change = true
			}
		}
		for _, b := range fn.Blocks {
			for _, in := range b.Instrs {
				switch x := in.(type) {
				case *ssa.Store:
					set(root(x.Addr), bits[x.Val])
				case *ssa.UnOp:
					if x.Op == token.MUL {
						set(x, bits[root(x.X)])
					} else {
						set(x, bits[x.X])
					}
				case *ssa.BinOp:
					set(x, bits[x.X]|bits[x.Y])
				case *ssa.Phi:
					for _, e := range x.Edges {
						set(x, bits[e])
					}
				case *ssa.FieldAddr:
					set(x, bits[x.X])
				case *ssa.Field:
					set(x, bits[x.X])
				case *ssa.Extract:
					set(x, bits[x.Tuple])
				case *ssa.TypeAssert:
					set(x, bits[x.X])
				case *ssa.Lookup:
					set(x, bits[x.X])
					if p.tableOf(x.X.Type()) != nil {
						set(x, bits[x.Index])
					}
				case *ssa.Range:
					set(x, bits[x.X])
				case *ssa.Next:
					set(x, bits[x.Iter])
				case *ssa.MakeInterface:
					set(x, bits[x.X])
				case *ssa.ChangeInterface:
					set(x, bits[x.X])
				case *ssa.ChangeType:
					set(x, bits[x.X])
				case *ssa.Convert:
					set(x, bits[x.X])
				case *ssa.Call:
					var n uint64
					for _, a := range x.Call.Args {
						n |= bits[a]
					}
					if x.Call.IsInvoke() {
						n |= bits[x.Call.Value]
					}
					if n != 0 && p.hasResults(fn, x) {
						set(x, n)
					}
				}
			}
		}
	}
	return bits
}

// choices are the targets of a call. When the list of a call through an
// interface is cut, or lacks a target, the methods of the program that have
// the name and the signature follow after it.
func (p *finder) choices(fn *ssa.Function, ci ssa.CallInstruction) []*ssa.Function {
	ts, _ := p.Targets(fn, ci)
	cc := ci.Common()
	if !cc.IsInvoke() || len(ts) > 0 && !slices.Contains(ts, nil) || showing.MatchString(cc.Method.Name()) {
		return ts
	}
	return append(slices.Clip(ts), p.implementers(cc.Method)...)
}

// implementers are the methods with a record that have the name and the
// signature of m.
func (p *finder) implementers(m *types.Func) (out []*ssa.Function) {
	if p.methodsOf == nil {
		p.methodsOf = map[string][]*ssa.Function{}
		for _, fn := range p.Funcs {
			if p.has[fn] && fn.Signature.Recv() != nil {
				p.methodsOf[fn.Name()] = append(p.methodsOf[fn.Name()], fn)
			}
		}
	}
	s := m.Type().(*types.Signature)
	for _, fn := range p.methodsOf[m.Name()] {
		if types.Identical(s, fn.Signature) { // without the receivers
			out = append(out, fn)
		}
	}
	return out
}

// hasResults: something can be known about the results of a call in fn.
func (p *finder) hasResults(fn *ssa.Function, c *ssa.Call) bool {
	if b, ok := c.Call.Value.(*ssa.Builtin); ok {
		return b.Name() == "len" || b.Name() == "cap" || b.Name() == nilCheck
	}
	targets := []*ssa.Function{c.Call.StaticCallee()}
	if c.Call.IsInvoke() {
		targets = p.choices(fn, c)
	}
	for _, t := range targets {
		if t == nil {
			continue
		}
		if _, ok := p.getter(t); ok || p.computes(t) {
			return true
		}
	}
	return false
}

// root is the variable or the pointer that an address starts from.
func root(addr ssa.Value) ssa.Value {
	for {
		switch x := addr.(type) {
		case *ssa.FieldAddr:
			addr = x.X
		case *ssa.IndexAddr:
			addr = x.X
		default:
			return addr
		}
	}
}
