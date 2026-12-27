package flowir

import (
	"go/token"
	"go/types"

	"golang.org/x/tools/go/ssa"
)

// Fixed lists. A package variable that holds a list of constants, and that no
// code can write, always holds these constants:
//
//	var columns = []string{"id", "name"}
//
// So slices.Contains(columns, x) says as much about x as a call with the list
// itself, and x == c says that x is one of them when c is an element.
//
// The list is fixed when all of these hold:
//   - the variable has one store, of a literal with constants only;
//   - every other use of the variable reads the list, and every use of the
//     list reads an element, takes its length, or gives it to a function that
//     only reads it (see onlyReadList).
//
// The variable is looked for in the same functions as a map (see constKeys).

type fixedList struct {
	values []ssa.Value
	known  bool
}

// fixedListOf gives the constants of the list v, when v is a read of a package
// variable with a fixed list.
func (p *Package) fixedListOf(v ssa.Value) ([]ssa.Value, bool) {
	u, ok := v.(*ssa.UnOp)
	if !ok || u.Op != token.MUL {
		return nil, false
	}
	g, ok := u.X.(*ssa.Global)
	if !ok {
		return nil, false
	}
	if _, ok := u.Type().Underlying().(*types.Slice); !ok {
		return nil, false
	}
	l, done := p.fixedLists[g]
	if !done {
		l = &fixedList{}
		l.known = eachUse(g, p.packageFuncs, func(in ssa.Instruction) bool { return l.use(in, g) }) && l.values != nil
		p.fixedLists[g] = l
	}
	return l.values, l.known
}

// elementOfFixed gives the constants that v can be, when v is an element of a
// fixed list.
func (p *Package) elementOfFixed(v ssa.Value) []*ssa.Const {
	u, ok := v.(*ssa.UnOp)
	if !ok || u.Op != token.MUL {
		return nil
	}
	at, ok := u.X.(*ssa.IndexAddr)
	if !ok {
		return nil
	}
	values, ok := p.fixedListOf(at.X)
	if !ok {
		return nil
	}
	out := make([]*ssa.Const, len(values))
	for i, c := range values {
		out[i] = c.(*ssa.Const)
	}
	return out
}

// use: the instruction in names the variable g; it is the one store of the
// literal, or it reads the list.
func (l *fixedList) use(in ssa.Instruction, g *ssa.Global) bool {
	switch x := in.(type) {
	case *ssa.DebugRef:
		return true
	case *ssa.UnOp:
		return x.Op == token.MUL && onlyReadList(x, map[ssa.Value]bool{})
	case *ssa.Store:
		s, ok := x.Val.(*ssa.Slice)
		if !ok || x.Addr != g || l.values != nil {
			return false
		}
		for _, r := range *s.Referrers() {
			if _, ok := r.(*ssa.DebugRef); !ok && r != in {
				return false
			}
		}
		lit, ok := literal(s)
		if !ok || len(lit.values) == 0 {
			return false
		}
		for _, v := range lit.values {
			if c, ok := v.(*ssa.Const); !ok || c.Value == nil {
				return false
			}
		}
		l.values = lit.values
		return true
	}
	return false
}

// onlyReadList: every use of the list v reads it.
func onlyReadList(v ssa.Value, seen map[ssa.Value]bool) bool {
	if seen[v] {
		return true
	}
	seen[v] = true
	if v.Referrers() == nil {
		return false
	}
	for _, r := range *v.Referrers() {
		switch r := r.(type) {
		case *ssa.DebugRef:
		case *ssa.IndexAddr:
			if r.X != v || !onlyRead(r) {
				return false
			}
		case *ssa.MakeInterface:
			if !onlyFor(r, makesText) {
				return false
			}
		case *ssa.Call:
			if !readByCall(r, v, seen) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// listReaders are functions of the standard library that read a list and keep
// no part of it.
var listReaders = map[string]bool{
	"slices.BinarySearch": true, "slices.Clone": true, "slices.Contains": true, "slices.ContainsFunc": true,
	"slices.Equal": true, "slices.Index": true, "slices.IndexFunc": true, "slices.Max": true, "slices.Min": true,
	"sort.SearchStrings": true, "strings.Join": true,
}

// readByCall: the call gets the list v and only reads it.
func readByCall(c *ssa.Call, v ssa.Value, seen map[ssa.Value]bool) bool {
	if bi, ok := c.Call.Value.(*ssa.Builtin); ok {
		switch bi.Name() {
		case "len", "cap":
			return true
		case "copy", "append":
			// the second argument is copied
			return c.Call.Args[0] != v
		}
		return false
	}
	f := c.Call.StaticCallee()
	if f == nil {
		return false
	}
	if o := f.Origin(); o != nil {
		f = o
	}
	if f.Pkg != nil && listReaders[f.Pkg.Pkg.Path()+"."+f.Name()] && f.Signature.Recv() == nil {
		return true
	}
	if f.Blocks == nil || len(c.Call.Args) != len(f.Params) {
		return false
	}
	for i, a := range c.Call.Args {
		if a == v && !onlyReadList(f.Params[i], seen) {
			return false
		}
	}
	return true
}

// textPackages have functions that make a text of a value and do not write it.
var textPackages = map[string]bool{"errors": true, "fmt": true, "log": true, "log/slog": true}

// onlyFor: the interface value x is only an argument of calls that ok accepts.
func onlyFor(x *ssa.MakeInterface, ok func(*ssa.Call) bool) bool {
	for _, r := range *x.Referrers() {
		switch r := r.(type) {
		case *ssa.DebugRef:
		case *ssa.Call:
			if !ok(r) {
				return false
			}
		case *ssa.Store:
			// an element of a variadic argument
			at, isElem := r.Addr.(*ssa.IndexAddr)
			if !isElem || r.Val != x {
				return false
			}
			arr, isNew := at.X.(*ssa.Alloc)
			if !isNew {
				return false
			}
			for _, use := range *arr.Referrers() {
				switch use := use.(type) {
				case *ssa.DebugRef, *ssa.IndexAddr:
				case *ssa.Slice:
					for _, to := range *use.Referrers() {
						if c, isCall := to.(*ssa.Call); !isCall || !ok(c) {
							return false
						}
					}
				default:
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

// makesText: the call makes a text of its arguments, and writes none of them.
func makesText(c *ssa.Call) bool {
	f := c.Call.StaticCallee()
	return f != nil && f.Pkg != nil && textPackages[f.Pkg.Pkg.Path()]
}
