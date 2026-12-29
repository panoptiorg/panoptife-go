package special

import (
	"go/types"

	"golang.org/x/tools/go/ssa"
)

// This file follows a pointer from the function that makes an object through
// the functions that get the pointer. The result says which parts of the
// object can get another content, and which instruction of the maker is the
// cause.

// useKind is what an instruction does with a pointer.
type useKind uint8

const (
	useNone   useKind = iota // nothing
	useSame                  // value is the same pointer
	useMaybe                 // value can be the same pointer
	useField                 // value points to the field of the object
	useStore                 // the place behind the pointer gets a content
	useWrite                 // the place, or the part of the object at path, can get a content that is not known
	usePassed                // the parameter or captured variable value gets the pointer
	useReturn                // the function gives the pointer back as the result number field
	useGiven                 // code outside the program gets the pointer
	useShown                 // code outside the program gets the pointer and only reads
	useRead                  // so does useRead, and no other code gets the pointer from it
	useLeft                  // the pointer goes to a place that is not followed
)

type use struct {
	kind  useKind
	at    ssa.Instruction
	value ssa.Value
	field int
	// box is the dynamic type when value is an interface that holds the
	// pointer, nil when value is the pointer. It is an interface type when the
	// dynamic type is not known.
	box types.Type
	// path leads from the object to the part whose address a method gets that
	// an embedded field gives to the object. With useWrite it leads to the part
	// that changes.
	path path
	// call is the call that gives the pointer to a function, when the function
	// can give it back.
	call *ssa.Call
}

// path is a place in an object: the numbers of the fields on the way to it. A
// place that is deeper than maxDepth has the path of the part that holds it.
type path struct {
	n      int
	fields [maxDepth]int
}

func (p path) then(field int) path {
	if p.n < maxDepth {
		p.fields[p.n] = field
		p.n++
	}
	return p
}

func (p path) join(q path) path {
	for _, f := range q.fields[:q.n] {
		p = p.then(f)
	}
	return p
}

// uses gives each use of the pointer v; with box, v is an interface value that
// holds the pointer. A read is no use, and neither is a use of the elements of
// an array: nothing is ever known about them.
func (p *finder) uses(v ssa.Value, box types.Type, each func(use)) {
	for _, in := range *v.Referrers() {
		switch x := in.(type) {
		case *ssa.DebugRef, *ssa.UnOp, *ssa.BinOp, *ssa.Lookup, *ssa.IndexAddr, *ssa.Slice:
		case *ssa.Phi:
			each(use{kind: useMaybe, at: in, value: x, box: box})
		case *ssa.ChangeType:
			if to, ok := boxIn(x, box); ok {
				each(use{kind: useSame, at: in, value: x, box: to})
			}
		case *ssa.ChangeInterface:
			each(use{kind: useSame, at: in, value: x, box: box})
		case *ssa.MakeInterface:
			each(use{kind: useSame, at: in, value: x, box: v.Type()})
		case *ssa.TypeAssert:
			if types.IsInterface(box) {
				if types.IsInterface(x.AssertedType) {
					for _, r := range resultsOf(x, x.CommaOk, 0) {
						each(use{kind: useMaybe, at: in, value: r, box: box})
					}
				}
				continue
			}
			if types.IsInterface(x.AssertedType) {
				if !types.Implements(box, x.AssertedType.Underlying().(*types.Interface)) {
					continue
				}
			} else if !types.Identical(box, x.AssertedType) {
				continue
			}
			to := box
			if !types.IsInterface(x.AssertedType) {
				to = nil
			}
			for _, r := range resultsOf(x, x.CommaOk, 0) {
				each(use{kind: useSame, at: in, value: r, box: to})
			}
		case *ssa.FieldAddr:
			each(use{kind: useField, at: in, value: x, field: x.Field})
		case *ssa.Store:
			if x.Addr == v {
				each(use{kind: useStore, at: in})
			}
			if x.Val == v {
				if call := variadic(x); call != nil && !p.runsHere(call) {
					p.outsideUses(call.Common(), len(call.Common().Args)-1, v, box, in, each)
				} else if reads, ok := readsOf(x.Addr); ok {
					for _, r := range reads {
						if r.by != nil {
							each(use{kind: usePassed, at: r.by, value: r.v, box: box})
						} else {
							each(use{kind: useMaybe, at: in, value: r.v, box: box})
						}
					}
				} else {
					each(use{kind: p.useAside(v, box), at: in})
				}
			}
		case *ssa.Convert:
			each(use{kind: useWrite, at: in}) // unsafe.Pointer
		case *ssa.Return:
			for i, r := range x.Results {
				if r == v {
					each(use{kind: useReturn, at: in, field: i})
				}
			}
		case *ssa.MakeClosure:
			fn := x.Fn.(*ssa.Function)
			for i, b := range x.Bindings {
				if b != v {
					continue
				}
				if p.readable(fn) || fn.Parent() != nil && p.readable(fn.Parent()) {
					each(use{kind: usePassed, at: in, value: fn.FreeVars[i], box: box})
				} else {
					each(use{kind: p.useAside(v, box), at: in})
				}
			}
		case ssa.CallInstruction:
			p.callUses(v, box, x, each)
		default:
			each(use{kind: p.useAside(v, box), at: in})
		}
	}
}

// boxIn is the box of the pointer in the value v, which is made from a value
// with the given box. A value of a type parameter is like an interface value:
// its type is not known. But v can have a type that is no interface. Then this
// is like a type assertion to that type: v is the pointer when Go can convert
// the dynamic type to it, and it is not followed (not ok) when Go cannot, or when
// the dynamic type is not known. A pointer without a box is never an interface
// value by itself: such a v belongs to another variant of a generic function.
func boxIn(v ssa.Value, box types.Type) (types.Type, bool) {
	if box == nil {
		return nil, !types.IsInterface(v.Type()) || isTypeParam(v.Type())
	}
	if types.IsInterface(v.Type()) {
		return box, true
	}
	return nil, !types.IsInterface(box) && types.ConvertibleTo(box, v.Type())
}

func isTypeParam(t types.Type) bool {
	_, ok := types.Unalias(t).(*types.TypeParam)
	return ok
}

// read is a value that a variable is read into. by is the instruction of the
// function with the variable that makes the function literal which reads it, or
// nil when the function itself does.
type read struct {
	v  ssa.Value
	by *ssa.MakeClosure
}

// readsOf are the values that a variable of a function is read into, when each
// place is known that can read it: the function and the function literals in it
// that capture the variable. A variable whose address goes to another place is
// not ok.
func readsOf(addr ssa.Value) (reads []read, ok bool) {
	if _, is := addr.(*ssa.Alloc); !is {
		return nil, false
	}
	seen := map[ssa.Value]bool{}
	var look func(addr ssa.Value, by *ssa.MakeClosure) bool
	look = func(addr ssa.Value, by *ssa.MakeClosure) bool {
		if seen[addr] {
			return true
		}
		seen[addr] = true
		for _, in := range *addr.Referrers() {
			switch x := in.(type) {
			case *ssa.DebugRef:
			case *ssa.UnOp:
				reads = append(reads, read{x, by})
			case *ssa.Store:
				if x.Val == addr {
					return false
				}
			case *ssa.MakeClosure:
				outer := by
				if outer == nil {
					outer = x
				}
				for i, b := range x.Bindings {
					if b == addr && !look(x.Fn.(*ssa.Function).FreeVars[i], outer) {
						return false
					}
				}
			default:
				return false
			}
		}
		return true
	}
	ok = look(addr, nil)
	return reads, ok
}

// resultsOf are the values that hold the result number i of an instruction.
func resultsOf(v ssa.Value, tuple bool, i int) []ssa.Value {
	if !tuple {
		return []ssa.Value{v}
	}
	var out []ssa.Value
	for _, in := range *v.Referrers() {
		if x, ok := in.(*ssa.Extract); ok && x.Index == i {
			out = append(out, x)
		}
	}
	return out
}

func (p *finder) callUses(v ssa.Value, box types.Type, x ssa.CallInstruction, each func(use)) {
	cc := x.Common()
	if b, ok := cc.Value.(*ssa.Builtin); ok {
		if b.Name() == nilCheck && cc.Args[0] == v {
			each(use{kind: useSame, at: x, value: x.Value(), box: box})
		} else if isUnsafe(b) {
			each(use{kind: useWrite, at: x})
		}
		return
	}
	call, _ := x.(*ssa.Call)
	targets, all := p.targets(x)
	first := 0
	if cc.IsInvoke() {
		first = 1
	}
	received := false
	self := first == 1 && cc.Value == v
	known := box != nil && !types.IsInterface(box)
	if self && box == nil {
		// v is a value of a type parameter. The method that runs is the one of
		// its type in an instance.
		each(use{kind: useLeft, at: x})
	}
	for _, t := range targets {
		if t == nil || !p.readable(t) || len(cc.Args)+first != len(t.Params) {
			all = false
			continue
		}
		if self && known {
			if fields, ok := promoted(box, cc.Method, t); ok {
				received = true
				if at, ok := partAt(box, fields, t.Params[0].Type()); ok {
					each(use{kind: usePassed, at: x, value: t.Params[0], path: at, call: call})
				}
			}
		}
		for i, a := range cc.Args {
			if a != v {
				continue
			}
			to := t.Params[first+i]
			if types.IsInterface(v.Type()) == types.IsInterface(to.Type()) {
				each(use{kind: usePassed, at: x, value: to, box: box, call: call})
			} else if isTypeParam(v.Type()) || isTypeParam(to.Type()) {
				each(use{kind: useLeft, at: x})
			}
			// Else the call never runs t: the targets can be those of all variants of
			// a generic function whose types have the same name.
		}
	}
	if self && known && !received {
		p.methodUses(box, cc.Method, x, each)
	}
	if all {
		return
	}
	for i, a := range cc.Args {
		if a == v {
			p.outsideUses(cc, i, v, box, x, each)
		}
	}
}

// methodUses gives the use of an object of the dynamic type t by its method m
// when no function with a record is this method.
func (p *finder) methodUses(t types.Type, m *types.Func, at ssa.Instruction, each func(use)) {
	obj, index, _ := types.LookupFieldOrMethod(t, false, m.Pkg(), m.Name())
	f, ok := obj.(*types.Func)
	if !ok || p.own[f.Pkg()] {
		each(use{kind: useLeft, at: at})
		return
	}
	if part, ok := partAt(t, index[:len(index)-1], f.Type().(*types.Signature).Recv().Type()); ok {
		each(use{kind: useWrite, at: at, path: part})
	}
}

// outsideUses gives the uses of the pointer v, the argument number i of the
// call cc, by a function without a record.
func (p *finder) outsideUses(cc *ssa.CallCommon, i int, v ssa.Value, box types.Type, at ssa.Instruction, each func(use)) {
	k := p.useOutside(cc, i, v, box)
	if k == useNone {
		return
	}
	if k == useRead {
		p.readUses(box, at, each)
		return
	}
	each(use{kind: k, at: at})
	if k == useShown && !types.IsInterface(box) {
		for _, part := range p.shownParts(pointee(box)) {
			each(use{kind: useWrite, at: at, path: part})
		}
	}
}

// readUses gives what changes in an object when a function reads it: the parts
// that a method changes which such a function calls. box is the dynamic type of
// the interface value that holds the pointer. Without a box the function names
// the type of the object, so it is a type of the library, with methods of the
// library.
func (p *finder) readUses(box types.Type, at ssa.Instruction, each func(use)) {
	if box == nil {
		return
	}
	if types.IsInterface(box) {
		each(use{kind: useShown, at: at})
		return
	}
	for _, part := range p.shownParts(pointee(box)) {
		each(use{kind: useWrite, at: at, path: part})
	}
	if _, ok := box.Underlying().(*types.Pointer); !ok || isMessage(pointee(box)) {
		return
	}
	for _, m := range p.methods(box) {
		if !asked.MatchString(m.sel.Obj().Name()) || len(m.fn.Params) == 0 {
			continue
		}
		if _, ok := m.sel.Obj().Type().(*types.Signature).Recv().Type().Underlying().(*types.Pointer); !ok {
			continue // it gets a copy
		}
		if p.readable(m.fn) {
			each(use{kind: usePassed, at: at, value: m.fn.Params[0]})
		} else {
			each(use{kind: useShown, at: at})
		}
	}
}

// promoted: a call of the method m on an interface value of the dynamic type t
// runs the method fn. The numbers are the embedded fields on the way from the
// value to the receiver of fn. Not ok: fn is the method of another type.
func promoted(t types.Type, m *types.Func, fn *ssa.Function) (fields []int, ok bool) {
	obj, index, _ := types.LookupFieldOrMethod(t, false, m.Pkg(), m.Name())
	f, isFunc := obj.(*types.Func)
	own, _ := fn.Object().(*types.Func)
	if !isFunc || own == nil || f.Origin() != own.Origin() {
		return nil, false
	}
	holder, receiver := pointee(t), pointee(fn.Params[0].Type())
	for i := 0; ; i++ {
		// a wrapper has the type itself as its receiver
		if types.Identical(holder, receiver) {
			return index[:i], true
		}
		st, isStruct := holder.Underlying().(*types.Struct)
		if !isStruct || i == len(index)-1 {
			return nil, false
		}
		holder = pointee(st.Field(index[i]).Type())
	}
}

// partAt is the part of an object that a method gets as its receiver, when
// fields are the embedded fields on the way from the object to it. Not ok: the
// receiver is another object, or a copy.
func partAt(pointer types.Type, fields []int, receiver types.Type) (at path, ok bool) {
	holder := pointee(pointer)
	for _, i := range fields {
		holder = holder.Underlying().(*types.Struct).Field(i).Type()
		if _, ok := holder.Underlying().(*types.Pointer); ok {
			return at, false
		}
		at = at.then(i)
	}
	_, ok = receiver.Underlying().(*types.Pointer)
	return at, ok
}

// variadic is the call that gets the value of the store as one of its variadic
// arguments, or nil.
func variadic(s *ssa.Store) ssa.CallInstruction {
	el, ok := s.Addr.(*ssa.IndexAddr)
	if !ok {
		return nil
	}
	list, ok := el.X.(*ssa.Alloc)
	if !ok || list.Comment != "varargs" {
		return nil
	}
	for _, in := range *list.Referrers() {
		if sl, ok := in.(*ssa.Slice); ok && len(*sl.Referrers()) == 1 {
			call, _ := (*sl.Referrers())[0].(ssa.CallInstruction)
			return call
		}
	}
	return nil
}

// targets are the functions that a call can run; all: it can run no other one.
func (p *finder) targets(x ssa.CallInstruction) (targets []*ssa.Function, all bool) {
	if f := x.Common().StaticCallee(); f != nil && !p.has[f] && p.readable(f) {
		return []*ssa.Function{f}, true
	}
	return p.Targets(x.Parent(), x)
}

// runsHere: each function that the call can run is one that can be followed.
func (p *finder) runsHere(x ssa.CallInstruction) bool {
	targets, all := p.targets(x)
	for _, t := range targets {
		all = all && t != nil && p.readable(t)
	}
	return all
}

// effect is what the functions that get a pointer can do with the object
// behind it.
type effect struct {
	lost  []path // parts that can get another content while the function runs
	later []path // parts that can get another content at any later time
	given []path // parts that code outside the program gets
	shown bool   // code outside the program reads the object
	left  bool   // the pointer goes to a place that is not followed
	back  []back // the function returns the pointer
	// leftAs are the interface types as which the object is there.
	leftAs []types.Type
}

type back struct {
	result int
	at     path
	box    types.Type
	later  bool
}

type effectKey struct {
	param ssa.Value
	box   string
}

// maxPlaces is how many values of all functions together one pointer is
// followed through.
const maxPlaces = 4096

// effectOf follows the pointer that a parameter or a captured variable of a
// function gets, through all functions that get it from there.
func (p *finder) effectOf(param ssa.Value, box types.Type) *effect {
	k := effectKey{param: param}
	if box != nil {
		k.box = p.typeText(box)
	}
	if e := p.effects[k]; e != nil {
		return e
	}
	e := &effect{}
	p.effects[k] = e
	type place struct {
		v     ssa.Value
		at    path
		box   types.Type
		later bool // the code can also run after the function has returned
	}
	seen := map[place]bool{}
	var todo []place
	add := func(x place) {
		if !seen[x] {
			seen[x] = true
			todo = append(todo, x)
		}
	}
	type entry struct {
		fn   *ssa.Function
		call *ssa.Call
	}
	known := map[entry]bool{}
	calls := map[*ssa.Function][]*ssa.Call{} // the calls that give the pointer to a function
	backs := map[*ssa.Function][]back{}      // where the function returns it
	answer := func(c *ssa.Call, b back) {
		for _, v := range resultsOf(c, c.Call.Signature().Results().Len() > 1, b.result) {
			if box, ok := boxIn(v, b.box); ok {
				add(place{v, b.at, box, b.later})
			}
		}
	}
	captured := map[*ssa.Function]bool{} // it is not known who calls the function
	home := param.Parent()
	add(place{param, path{}, box, false})
	for len(todo) > 0 {
		if len(seen) > maxPlaces {
			*e = effect{later: []path{{}}, given: []path{{}}, left: true}
			return e
		}
		x := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		leave := func() {
			if x.at.n > 0 {
				e.later = append(e.later, x.at)
				return
			}
			e.left = true
			if x.box != nil {
				e.leftAs = append(e.leftAs, x.v.Type())
			}
		}
		p.uses(x.v, x.box, func(u use) {
			switch u.kind {
			case useSame, useMaybe:
				add(place{u.value, x.at, u.box, x.later})
			case useField:
				add(place{u.value, x.at.then(u.field), nil, x.later})
			case useStore:
				if x.later {
					e.later = append(e.later, x.at)
				} else {
					e.lost = append(e.lost, x.at)
				}
			case useWrite:
				e.later = append(e.later, x.at.join(u.path))
			case useGiven:
				e.given = append(e.given, x.at)
			case useShown:
				if x.at.n == 0 {
					e.shown = true
				} else {
					e.later = append(e.later, x.at)
				}
			case useLeft:
				leave()
			case usePassed:
				fn := u.value.Parent()
				if u.call != nil {
					if !known[entry{fn, u.call}] {
						known[entry{fn, u.call}] = true
						calls[fn] = append(calls[fn], u.call)
						for _, b := range backs[fn] {
							answer(u.call, b)
						}
					}
				} else if _, ok := u.at.(*ssa.MakeClosure); ok {
					captured[fn] = true
					if len(backs[fn]) > 0 {
						leave()
					}
				}
				_, atOnce := u.at.(*ssa.Call)
				add(place{u.value, x.at.join(u.path), u.box, x.later || !atOnce})
			case useReturn:
				fn := x.v.Parent()
				b := back{u.field, x.at, x.box, x.later}
				if fn == home {
					e.back = append(e.back, b)
				}
				if captured[fn] {
					leave()
				}
				backs[fn] = append(backs[fn], b)
				for _, c := range calls[fn] {
					answer(c, b)
				}
			}
		})
	}
	return e
}

// part is an object, or a field of it.
type part struct {
	t      types.Type
	depth  int
	of     *part        // the part around it, or nil
	index  int          // its field number there
	stores []*ssa.Store // the stores of the maker to exactly this place
	// lost are the instructions that can write the part with a value that is
	// not known: hit only while they run, loose also at any later time.
	lost, hit, loose []ssa.Instruction
	fields           map[int]*part
	order            []int // the keys of fields, in the order of the code
}

func (n *part) field(i int) *part {
	st, ok := n.t.Underlying().(*types.Struct)
	if !ok || n.depth == maxDepth {
		return n
	}
	x := n.fields[i]
	if x == nil {
		x = &part{t: st.Field(i).Type(), depth: n.depth + 1, of: n, index: i}
		if n.fields == nil {
			n.fields = map[int]*part{}
		}
		n.fields[i] = x
		n.order = append(n.order, i)
	}
	return x
}

func (n *part) at(q path) *part {
	for _, f := range q.fields[:q.n] {
		n = n.field(f)
	}
	return n
}

// object is a variable or a struct that a function makes, with all that can
// change its content.
type object struct {
	part
	root ssa.Value // the pointer that is followed
	// left are the instructions that give the pointer to a place that is not
	// followed. When one of them runs, each write in the program to an object
	// of this type can be a write to this one.
	left []ssa.Instruction
	// leftAs are the interface types as which the object is there.
	leftAs []types.Type
	// given: code outside the program gets the pointer. changed: something can
	// write the object.
	given, changed bool
	// lostTrack: the pointer goes to too many places, so the lists here are
	// not complete.
	lostTrack bool
	// anyLoose are the instructions in loose of each part.
	anyLoose []ssa.Instruction
	// twice are the calls that get the pointer in more than one parameter.
	twice map[ssa.Instruction]bool
	// events are what now needs, see eventsOf.
	events map[*ssa.BasicBlock][]event
}

// objectOf is what can change the variable or the struct that v points to. v
// is the instruction that makes it, or a parameter.
func (p *finder) objectOf(v ssa.Value) *object {
	o := p.objects[v]
	if o == nil {
		o = p.follow(v, pointee(v.Type()), nil)
		p.objects[v] = o
	}
	return o
}

// follow follows the pointer v to an object of the type t. With box, v is an
// interface value that holds the pointer.
func (p *finder) follow(v ssa.Value, t, box types.Type) *object {
	o := &object{part: part{t: t}, root: v, twice: map[ssa.Instruction]bool{}}
	type entry struct {
		at ssa.Instruction
		fn *ssa.Function
	}
	passed := map[entry]ssa.Value{}
	type place struct {
		v    ssa.Value
		part *part
		box  types.Type
		sure bool // v surely points to the part
	}
	seen := map[place]bool{}
	var todo []place
	add := func(x place) {
		if !seen[x] {
			seen[x] = true
			todo = append(todo, x)
		}
	}
	lose := func(n *part, at ssa.Instruction, later bool) {
		o.changed = true
		n.lost = append(n.lost, at)
		if later {
			n.loose = append(n.loose, at)
			o.anyLoose = append(o.anyLoose, at)
		} else {
			n.hit = append(n.hit, at)
		}
	}
	leave := func(n *part, at ssa.Instruction) {
		o.changed = true
		if n == &o.part {
			o.left = append(o.left, at)
		} else {
			lose(n, at, true)
		}
	}
	give := func(n *part, at ssa.Instruction) {
		o.given = true
		lose(n, at, true)
	}
	add(place{v, &o.part, box, true})
	for len(todo) > 0 {
		x := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if len(seen) > maxPlaces {
			give(&o.part, nil)
			o.lostTrack = true
			return o
		}
		p.uses(x.v, x.box, func(u use) {
			switch u.kind {
			case useSame:
				add(place{u.value, x.part, u.box, x.sure})
			case useMaybe:
				add(place{u.value, x.part, u.box, false})
			case useField:
				n := x.part.field(u.field)
				add(place{u.value, n, nil, x.sure && n != x.part})
			case useStore:
				o.changed = true
				if x.sure {
					x.part.stores = append(x.part.stores, u.at.(*ssa.Store))
				} else {
					lose(x.part, u.at, false)
				}
			case useWrite:
				lose(x.part.at(u.path), u.at, true)
			case useGiven:
				give(x.part, u.at)
			case useShown:
				leave(x.part, u.at)
			case useLeft, useReturn:
				if x.box != nil {
					o.leftAs = append(o.leftAs, x.v.Type())
				}
				leave(x.part, u.at)
			case usePassed:
				n := x.part.at(u.path)
				to := entry{u.at, u.value.Parent()}
				if first := passed[to]; first == nil {
					passed[to] = u.value
				} else if first != u.value {
					o.twice[u.at] = true
				}
				_, atOnce := u.at.(*ssa.Call)
				e := p.effectOf(u.value, u.box)
				for _, q := range e.lost {
					lose(n.at(q), u.at, !atOnce)
				}
				for _, q := range e.later {
					lose(n.at(q), u.at, true)
				}
				for _, q := range e.given {
					give(n.at(q), u.at)
				}
				if e.shown || e.left {
					o.leftAs = append(o.leftAs, e.leftAs...)
					leave(n, u.at)
				}
				for _, b := range e.back {
					if _, ok := u.at.(*ssa.MakeClosure); ok {
						// it is not known who calls the function
						if b.box != nil {
							o.leftAs = append(o.leftAs, u.value.Parent().Signature.Results().At(b.result).Type())
						}
						leave(n.at(b.at), u.at)
					}
					if u.call == nil {
						continue
					}
					for _, r := range resultsOf(u.call, u.call.Call.Signature().Results().Len() > 1, b.result) {
						if box, ok := boxIn(r, b.box); ok {
							add(place{r, n.at(b.at), box, false})
						}
					}
				}
			}
		})
	}
	return o
}
