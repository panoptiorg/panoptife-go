package special

import (
	"go/types"
	"slices"
	"strings"

	"golang.org/x/tools/go/ssa"
)

// This file finds, for each type, which objects of the type can change at a
// place that is not known. It counts for an object whose pointer goes to a
// field, a map, a channel or a result: another function can take it from there.

// changes are the parts of the objects of one type that something in the
// program, or code outside it, writes after the object was made.
type changes struct {
	all    bool
	fields map[int]bool
}

func (c *changes) add(d *changes) (more bool) {
	if d.all && !c.all {
		c.all, more = true, true
	}
	for i := range d.fields {
		if !c.fields[i] {
			c.fields[i], more = true, true
		}
	}
	return more
}

func (p *finder) changesOf(t types.Type) *changes {
	c, _ := p.changed.At(t).(*changes)
	if c == nil {
		c = &changes{fields: map[int]bool{}}
		p.changed.Set(t, c)
	}
	return c
}

// keeps: no write at an unknown place changes the field i of an object of the
// type t.
func (p *finder) keeps(t types.Type, i int) bool {
	if !p.closed(t) {
		return false
	}
	if c, _ := p.changed.At(t).(*changes); c != nil && (c.all || c.fields[i]) {
		return false
	}
	return !slices.ContainsFunc(p.shownParts(t), func(at path) bool { return at.fields[0] == i })
}

// unchanged is the content v of an object of the type t without the parts that
// a write at an unknown place can change.
func (p *finder) unchanged(v *value, t types.Type) *value {
	st, ok := t.Underlying().(*types.Struct)
	if !ok || v.kind != structKind {
		if c, _ := p.changed.At(t).(*changes); c == nil && p.closed(t) {
			return v
		}
		return unknown
	}
	for i := 0; i < st.NumFields(); i++ {
		if !p.keeps(t, i) {
			v = v.withField(i, unknown)
		}
	}
	return v
}

// add notes that the program can run fn.
func (p *finder) add(fn *ssa.Function) {
	if fn == nil || p.live[fn] || len(fn.Blocks) == 0 {
		return
	}
	if !p.isOwn(fn) && !p.readable(fn) && (fn.Synthetic == "" || fn.Origin() != nil) {
		return
	}
	p.live[fn] = true
	p.todo = append(p.todo, fn)
}

// findChanges fills changed. It reads each function that the program can run:
// a method of a generated message that nothing calls (Reset) is not one.
func (p *finder) findChanges() {
	p.findShared()
	p.findInstances()
	for _, fn := range p.Funcs {
		if p.Generated == nil || !p.Generated(fn) {
			p.add(fn)
		}
	}
	for q := range p.own {
		if pkg := p.prog.Package(q); pkg != nil {
			p.add(pkg.Func("init")) // the values of the package variables
		}
	}
	for len(p.todo) > 0 {
		fn := p.todo[len(p.todo)-1]
		p.todo = p.todo[:len(p.todo)-1]
		for _, b := range fn.Blocks {
			for _, in := range b.Instrs {
				if ci, ok := in.(ssa.CallInstruction); ok {
					targets, _ := p.Targets(fn, ci)
					for _, t := range targets {
						p.add(t)
					}
				}
				for _, op := range in.Operands(nil) {
					if f, ok := (*op).(*ssa.Function); ok {
						p.add(f)
					}
				}
				p.noteChange(in)
			}
		}
	}
	p.findInvokedOfMessages()
	// two struct types with the same fields can be two names of one object
	for _, x := range p.sameObjects {
		if !p.closed(x[0]) || !p.closed(x[1]) {
			p.changesOf(x[0]).all = true
		}
	}
	for more := true; more; {
		more = false
		for _, x := range p.sameObjects {
			a, b := p.changesOf(x[0]), p.changesOf(x[1])
			more = a.add(b) || b.add(a) || more
		}
	}
}

func (p *finder) noteChange(in ssa.Instruction) {
	switch x := in.(type) {
	case *ssa.Store:
		switch x.Addr.(type) {
		case *ssa.FieldAddr, *ssa.Alloc, *ssa.FreeVar, *ssa.Global, *ssa.IndexAddr:
			// A field is noted at its FieldAddr. A variable is followed from
			// the function that makes it. No other place has known content.
		default:
			p.changesOf(pointee(x.Addr.Type())).all = true
		}
	case *ssa.FieldAddr:
		if !made(x.X) && p.canWrite(x) {
			p.markField(x)
		}
	case *ssa.MakeInterface:
		p.noteInterface(x)
		if p.isBoxed.Set(x.X.Type(), true) == nil {
			p.boxed = append(p.boxed, x.X.Type())
		}
	case *ssa.MapUpdate:
		if tb := p.tableOf(x.Map.Type()); tb != nil {
			tb.writes = append(tb.writes, write{x.Parent(), x, x.Key, x.Value})
		}
	case *ssa.ChangeInterface:
		p.noteValue(x, x.X.Type())
	case *ssa.TypeAssert:
		if types.IsInterface(x.AssertedType) {
			for _, r := range resultsOf(x, x.CommaOk, 0) {
				p.noteValue(r, x.X.Type())
			}
		}
	case *ssa.ChangeType:
		if types.IsInterface(x.Type()) {
			p.noteValue(x, x.X.Type())
		}
		a, ok1 := x.X.Type().Underlying().(*types.Pointer)
		b, ok2 := x.Type().Underlying().(*types.Pointer)
		if ok1 && ok2 && !types.Identical(a.Elem(), b.Elem()) {
			p.sameObjects = append(p.sameObjects, [2]types.Type{a.Elem(), b.Elem()})
		}
	case *ssa.Convert:
		if _, ok := x.X.Type().Underlying().(*types.Pointer); ok { // to unsafe.Pointer
			p.giveType(x.X.Type())
		}
	case ssa.CallInstruction:
		p.noteCall(x)
	}
}

// noteInterface notes where an object goes that becomes an interface value.
func (p *finder) noteInterface(x *ssa.MakeInterface) {
	t := x.X.Type()
	methods := p.methods(t)
	if !holdsPointer(t) && len(methods) == 0 {
		return
	}
	for _, m := range methods {
		// a call through the interface can run a method without a record
		if f := p.prog.FuncValue(m.sel.Obj().(*types.Func)); f == nil || !p.has[f] {
			p.add(m.fn)
		}
	}
	o := p.follow(x, pointee(t), t)
	if o.given {
		p.give(x.X)
	}
	for _, as := range o.leftAs {
		p.leaveAs(as, t)
	}
}

// noteValue notes where a value goes that had the interface type from before.
func (p *finder) noteValue(v ssa.Value, from types.Type) {
	o := p.follow(v, from, from)
	if o.given {
		p.giveType(from)
	}
	for _, as := range o.leftAs {
		p.changeInterface(from, as)
	}
}

// noteCall notes what a function without a record can get from the arguments
// of a call.
func (p *finder) noteCall(x ssa.CallInstruction) {
	cc := x.Common()
	if cc.IsInvoke() {
		p.invoked[cc.Method.Name()] = append(p.invoked[cc.Method.Name()], cc.Value.Type())
	} else if f := cc.StaticCallee(); f != nil {
		p.noteMessageCall(x, f)
	}
	if b, ok := cc.Value.(*ssa.Builtin); ok {
		if isUnsafe(b) {
			p.giveType(cc.Args[0].Type())
		}
		return
	}
	if p.runsHere(x) {
		return
	}
	for i, a := range cc.Args {
		var box types.Type
		if types.IsInterface(a.Type()) {
			box = a.Type()
		}
		if p.useOutside(cc, i, a, box) == useGiven {
			p.give(a)
		}
	}
}

// The code of a passive package changes an object only when the program calls
// it: a message has methods that fill it or make it empty. noteMessageCall
// notes a call of such a method where the maker of the object does not see it.
func (p *finder) noteMessageCall(x ssa.CallInstruction, f *ssa.Function) {
	m, ok := f.Object().(*types.Func)
	if !ok || f.Signature.Recv() == nil || !p.Passive[m.Pkg()] {
		return
	}
	t := pointee(f.Signature.Recv().Type())
	// the captured variable of a method value holds the pointer itself
	if isMessage(t) && !readsMessage(m) && (!made(x.Common().Args[0]) || x.Parent().Synthetic != "") {
		p.changesOf(t).all = true
	}
}

// findInvokedOfMessages notes the messages of passive packages that a call
// through an interface can change.
func (p *finder) findInvokedOfMessages() {
	for _, t := range p.boxed {
		n, ok := types.Unalias(pointee(t)).(*types.Named)
		if !ok || !p.Passive[n.Obj().Pkg()] || !isMessage(n) {
			continue
		}
		for i := 0; i < n.NumMethods(); i++ {
			if m := n.Method(i); !readsMessage(m) && slices.ContainsFunc(p.invoked[m.Name()], func(as types.Type) bool {
				iface, ok := as.Underlying().(*types.Interface)
				return ok && types.Implements(t, iface)
			}) {
				p.changesOf(n).all = true
				break
			}
		}
	}
}

// readsMessage: the method of a message only reads it.
func readsMessage(m *types.Func) bool {
	s := m.Type().(*types.Signature)
	return reading.MatchString(m.Name()) || strings.HasPrefix(m.Name(), "Get") && s.Params().Len() == 0 && s.Results().Len() == 1
}

// isUnsafe: the builtin is a function of the package unsafe. It gives another
// pointer to its first argument.
func isUnsafe(b *ssa.Builtin) bool {
	switch b.Name() {
	case "Add", "Slice", "SliceData", "String", "StringData":
		return true
	}
	return false
}

// made: the pointer is to a variable that this function, or the function
// around it, makes. Its maker knows each write.
func made(ptr ssa.Value) bool {
	switch x := ptr.(type) {
	case *ssa.Alloc, *ssa.FreeVar:
		return true
	case *ssa.FieldAddr:
		return made(x.X)
	}
	return false
}

// canWrite: something can write the field behind the address x.
func (p *finder) canWrite(x *ssa.FieldAddr) bool {
	for _, in := range *x.Referrers() {
		switch in.(type) {
		case *ssa.UnOp, *ssa.DebugRef, *ssa.FieldAddr, *ssa.IndexAddr:
			// a field of this field is noted on its own
		default:
			return p.follow(x, pointee(x.Type()), nil).changed
		}
	}
	return false
}

// markField notes that a field, and each struct that holds it by value, can
// change.
func (p *finder) markField(x *ssa.FieldAddr) {
	for x != nil {
		p.changesOf(pointee(x.X.Type())).fields[x.Field] = true
		x, _ = x.X.(*ssa.FieldAddr)
	}
}

// holdsPointer: a value of the type can lead to an object.
func holdsPointer(t types.Type) bool {
	switch u := t.Underlying().(type) {
	case *types.Basic:
		return false
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if holdsPointer(u.Field(i).Type()) {
				return true
			}
		}
		return false
	case *types.Array:
		return holdsPointer(u.Elem())
	}
	return true
}
