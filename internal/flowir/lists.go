package flowir

import (
	"go/constant"
	"go/types"
	"slices"

	"golang.org/x/tools/go/ssa"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// The lists that a call gets (FACT_CHECKS). In
//
//	validation.Validate(id, validation.Required, is.UUID)
//
// the last argument is a list with exactly these two rules, so the value has
// passed both of them. A list that depends on a branch, that another part of
// the code can write, or that comes from outside of the function is not
// stated.

// list is what is sure of a slice: it begins with these values.
type list struct {
	values []ssa.Value
	more   bool // other values can follow
}

// maxList is the size of the longest list that is stated.
const maxList = 256

// stateLists states the lists between the arguments of the call.
func (b *fb) stateLists(ci ssa.CallInstruction, args []ssa.Value, s *fpb.Site) {
	if !b.p.StepOrder || !b.p.Checks {
		return
	}
	for i, a := range args {
		if _, ok := a.Type().Underlying().(*types.Slice); !ok {
			continue
		}
		l, ok := listOf(a, 0)
		if values, fixed := b.p.fixedListOf(a); fixed {
			l = list{values: values}
		} else if !ok || len(l.values) == 0 || !b.staysSame(a, ci) {
			continue
		}
		out := &fpb.ListArg{Arg: uint32(i), More: l.more}
		for _, v := range l.values {
			out.Values = append(out.Values, b.val(b.seen(v)))
		}
		if !slices.Contains(out.Values, none) {
			s.Lists = append(s.Lists, out)
		}
	}
}

// listOf reads the values of the slice v from the code that makes it.
func listOf(v ssa.Value, depth int) (list, bool) {
	switch x := v.(type) {
	case *ssa.Const: // nil
		return list{}, true
	case *ssa.MakeSlice:
		return list{}, isZero(x.Len)
	case *ssa.Slice:
		return literal(x)
	case *ssa.Call:
		if !isAppend(x) || depth > maxList {
			return list{}, false
		}
		l, ok := listOf(x.Call.Args[0], depth+1)
		if !ok || l.more {
			return l, ok
		}
		// append copies the values of its second argument
		added, ok := listOf(x.Call.Args[1], depth+1)
		values := append(slices.Clone(l.values), added.values...)
		return list{values, added.more || !ok}, len(values) <= maxList
	case *ssa.Phi:
		// what the slice begins with on each way
		var all *list
		for _, e := range x.Edges {
			if e == v || depth > 8 {
				return list{}, false
			}
			l, ok := listOf(e, depth+1)
			if !ok {
				return list{}, false
			}
			if all == nil {
				all = &l
				continue
			}
			n := 0
			for n < len(l.values) && n < len(all.values) && l.values[n] == all.values[n] {
				n++
			}
			all.more = all.more || l.more || n < len(l.values) || n < len(all.values)
			all.values = all.values[:n]
		}
		return *all, true
	}
	return list{}, false
}

// literal reads the slice of a new array: []T{a, b}, or the last arguments of
// a variadic call. Each element gets one value, before the slice is made.
func literal(x *ssa.Slice) (list, bool) {
	arr, ok := x.X.(*ssa.Alloc)
	if !ok || x.Low != nil || x.Max != nil {
		return list{}, false
	}
	size := arr.Type().Underlying().(*types.Pointer).Elem().Underlying().(*types.Array).Len()
	if x.High != nil {
		return list{}, isZero(x.High) && len(*arr.Referrers()) == 1
	}
	if size > maxList {
		return list{}, false
	}
	values := make([]ssa.Value, size)
	for _, r := range *arr.Referrers() {
		switch r := r.(type) {
		case *ssa.DebugRef:
		case *ssa.Slice:
			if r != x {
				return list{}, false
			}
		case *ssa.IndexAddr:
			c, ok := r.Index.(*ssa.Const)
			if !ok {
				return list{}, false
			}
			i, exact := constant.Int64Val(constant.ToInt(c.Value))
			for _, rr := range *r.Referrers() {
				switch rr := rr.(type) {
				case *ssa.DebugRef:
				case *ssa.UnOp:
				case *ssa.Store:
					if !exact || rr.Addr != r || values[i] != nil || !runsBefore(rr, x) {
						return list{}, false
					}
					values[i] = rr.Val
				default:
					return list{}, false
				}
			}
		default:
			return list{}, false
		}
	}
	return list{values: values}, !slices.Contains(values, nil)
}

// staysSame: nothing writes into the list v before the call ci, which gets it,
// and nothing keeps it that can do it at another time.
func (b *fb) staysSame(v ssa.Value, ci ssa.CallInstruction) bool {
	if isNew(v, ci) {
		return true
	}
	names := []ssa.Value{v} // the slices that can share the array
	add := func(x ssa.Value) {
		if !slices.Contains(names, x) {
			names = append(names, x)
		}
	}
	for i := 0; i < len(names); i++ {
		name := names[i]
		switch x := name.(type) {
		case *ssa.Phi:
			for _, e := range x.Edges {
				add(e)
			}
		case *ssa.Call:
			if isAppend(x) {
				add(x.Call.Args[0])
			}
		}
		if name.Referrers() == nil {
			continue
		}
		appends := 0
		for _, r := range *name.Referrers() {
			switch r := r.(type) {
			case *ssa.DebugRef:
			case *ssa.Phi:
				add(r)
			case *ssa.IndexAddr:
				if !onlyRead(r) {
					return false
				}
			case *ssa.Call:
				if !isAppend(r) {
					if !b.onlyReads(r, name) {
						return false
					}
					continue
				}
				if r.Call.Args[0] == name {
					// two appends to one slice can write the same element
					if appends++; appends > 1 {
						return false
					}
					add(r)
				}
			default:
				return false
			}
		}
	}
	return true
}

// isNew: the list v is made just for the call ci, each time that it runs.
func isNew(v ssa.Value, ci ssa.CallInstruction) bool {
	x, ok := v.(*ssa.Slice)
	if !ok {
		return false
	}
	for _, r := range *x.Referrers() {
		if _, ok := r.(*ssa.DebugRef); !ok && r != ci.(ssa.Instruction) {
			return false
		}
	}
	arr, ok := x.X.(*ssa.Alloc)
	return ok && arr.Block() == ci.Block() && x.Block() == ci.Block()
}

// onlyReads: the call reads the values of the list and writes none. A library
// function with a last parameter ...T does so.
func (b *fb) onlyReads(c *ssa.Call, v ssa.Value) bool {
	if bi, ok := c.Call.Value.(*ssa.Builtin); ok {
		return bi.Name() == "len" || bi.Name() == "cap" || bi.Name() == "copy" && c.Call.Args[0] != v
	}
	f := c.Call.StaticCallee()
	last := len(c.Call.Args) - 1
	return f != nil && b.p.HasRecord != nil && !b.p.HasRecord(f) &&
		f.Signature.Variadic() && slices.Index(c.Call.Args, v) == last
}

// onlyRead: the element at the address is read, and nothing keeps the address.
func onlyRead(x *ssa.IndexAddr) bool {
	for _, r := range *x.Referrers() {
		switch r.(type) {
		case *ssa.UnOp, *ssa.DebugRef:
		default:
			return false
		}
	}
	return true
}

func isAppend(c *ssa.Call) bool {
	bi, ok := c.Call.Value.(*ssa.Builtin)
	return ok && bi.Name() == "append" && len(c.Call.Args) == 2
}

func isZero(v ssa.Value) bool {
	c, ok := v.(*ssa.Const)
	return ok && c.Value != nil && constant.Sign(c.Value) == 0
}

// runsBefore: on each way to the instruction y the instruction x has run.
func runsBefore(x, y ssa.Instruction) bool {
	if x.Block() != y.Block() {
		return x.Block().Dominates(y.Block())
	}
	is := x.Block().Instrs
	return slices.Index(is, x) < slices.Index(is, y)
}
