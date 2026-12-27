package special

import (
	"go/types"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/types/typeutil"
)

// This file says which objects of the program code outside it, a library or
// reflection, can change.
//
// What such code does with an object is not known, so the question is only
// which objects it can get. It can name, make and keep objects of each type
// that is not declared in the program, so nothing is known about an object of
// such a type once its pointer goes to a place that is not followed. It cannot
// name a type of the program. It gets objects of such a type only as interface
// values, through reflection, or as a type argument of its own generic code:
//
//   - the program gives it an interface value or a function, with all that
//     this leads to,
//   - the program puts an interface value in a place that is not followed, and
//     the interface type is one that other code can have: any, error, or one
//     that another package declares,
//   - the program uses a generic function or type of a library with the type.
//     The instance for this type is code like that of the program: it is read
//     when its body is there.
//
// Three things are left out. A function that writes a log record or an encoded
// form of an interface value only reads it. So does a function that
// Program.Reads names. And reflection does not reach what is behind a field
// without an exported name.

// does is what a function without a record does with the arguments of a call.
type does uint8

const (
	writes does = iota // it can change them and keep them
	keeps              // it can keep them, and does not look into them
	reads              // it reads the argument when this is an interface value
	looks              // it only reads what the argument leads to, see Program.Reads
	nobody             // no function outside the program can be the one that runs
)

// moving are the packages whose generic functions and types only keep, move or
// compare the values that they get.
var moving = map[string]bool{
	"cmp": true, "errors": true, "iter": true, "maps": true, "slices": true, "sync": true, "sync/atomic": true, "unique": true, "weak": true,
}

// logging are the packages that write log records.
var logging = map[string]bool{
	"log": true, "log/slog": true, "go.uber.org/zap": true, "go.uber.org/zap/zapcore": true,
}

// recording are the names of functions that write a log record. They read the
// values of their variadic parameter.
var recording = regexp.MustCompile(`^(Print|Trace|Debug|Info|Notice|Warn|Warning|Error|Critical|Fatal|Panic|Log)` +
	`(f|ln|w|c|S|KV|Ctx|Context|Depth|Fields|Attrs)*$`)

// encoding are the names of functions that read one interface value: they give
// or write an encoded form of it, or its size, or a copy.
var encoding = regexp.MustCompile(`^(Marshal[A-Za-z]*|Encode|Size|Clone)$`)

// showing are the methods that a function which reads a value calls on it.
var showing = regexp.MustCompile(`^(String|GoString|Error|Format|LogValue|Marshal[A-Za-z]*|Encode[A-Za-z]*|GobEncode)$`)

// asked are the methods that a function which only reads an object calls on it.
var asked = regexp.MustCompile(`^(String|GoString|Error|Format|LogValue|Marshal[A-Za-z]*|Encode[A-Za-z]*|GobEncode|Value|Validate[A-Za-z]*|Is(Zero|Empty|Valid))$`)

// reading are the methods of a message that only read it.
var reading = regexp.MustCompile(`^(String|GoString|Marshal(VT|JSON|Text|Binary)?|Size(VT)?|ProtoMessage|Descriptor)$`)

// outside is what a call does with its argument number i when it runs a
// function that has no record.
func (p *finder) outside(cc *ssa.CallCommon, i int) does {
	f := cc.StaticCallee()
	if f == nil && p.hidden(cc.Signature()) || f != nil && p.isOwn(f) && len(f.Blocks) > 0 {
		return nobody
	}
	var obj types.Object = cc.Method
	if f != nil {
		obj = f.Object()
	}
	if obj == nil || !cc.IsInvoke() && f == nil {
		return writes
	}
	name, pkg := obj.Name(), ""
	if obj.Pkg() != nil {
		pkg = obj.Pkg().Path()
	}
	if o, ok := obj.(*types.Func); ok && (f != nil && p.Reads[pkg] || p.Reads[o.Origin().FullName()]) {
		return looks
	}
	if f != nil && f.Origin() != nil && moving[pkg] {
		return keeps
	}
	sig := cc.Signature()
	if isReceiver(cc, 0) {
		i--
	}
	values := 0 // the parameters that are interface values
	for j := 0; j < sig.Params().Len(); j++ {
		if t := sig.Params().At(j).Type(); types.IsInterface(t) && !isContext(t) {
			values++
		}
	}
	switch {
	case pkg == "fmt" && (strings.Contains(name, "rint") || strings.HasPrefix(name, "Append") || name == "Errorf"),
		pkg == "errors" && name != "As" && name != "Join", pkg == "sort", logging[pkg],
		recording.MatchString(name) && sig.Variadic() && i >= sig.Params().Len()-1,
		encoding.MatchString(name) && values == 1,
		(name == "Equal" || name == "DeepEqual") && sig.Results().Len() == 1:
		return reads
	}
	return writes
}

func isContext(t types.Type) bool {
	n, ok := types.Unalias(t).(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == "context" && n.Obj().Name() == "Context"
}

// useOutside is what a function without a record does with the pointer v,
// which is the argument number i of the call cc. With box, v is an interface
// value that holds the pointer.
func (p *finder) useOutside(cc *ssa.CallCommon, i int, v ssa.Value, box types.Type) useKind {
	if _, ok := cc.Value.(*ssa.Builtin); ok {
		return p.useAside(v, box)
	}
	switch d := p.outside(cc, i); {
	case d == nobody || d == keeps:
		return p.useAside(v, box)
	case d == looks:
		return useRead
	case isReceiver(cc, i) && p.onlyReads(cc.StaticCallee()):
		return useNone
	case d == reads && box != nil && !(wraps(cc) && canBeError(box)):
		return useShown
	}
	return useGiven
}

// useAside is what happens to the pointer v in a place that is not followed.
// Code outside the program can take an interface value from there when it can
// name the interface type.
func (p *finder) useAside(v ssa.Value, box types.Type) useKind {
	if box != nil && !p.closed(v.Type()) {
		return useGiven
	}
	return useLeft
}

// onlyReads: the function is a method of a message that only reads it.
func (p *finder) onlyReads(f *ssa.Function) bool {
	if f == nil || f.Signature.Recv() == nil {
		return false
	}
	_, get := p.getter(f)
	return get || isMessage(pointee(f.Signature.Recv().Type())) && reading.MatchString(f.Name())
}

// wraps: the call is one of fmt.Errorf. The error that it makes keeps the
// errors that it gets.
func wraps(cc *ssa.CallCommon) bool {
	f := cc.StaticCallee()
	return f != nil && f.Name() == "Errorf"
}

var errorType = types.Universe.Lookup("error").Type().Underlying().(*types.Interface)

func canBeError(t types.Type) bool { return types.IsInterface(t) || types.Implements(t, errorType) }

// isReceiver: the argument number i of a call is the receiver of the method
// that runs.
func isReceiver(cc *ssa.CallCommon, i int) bool {
	f := cc.StaticCallee()
	if f == nil || i != 0 {
		return false
	}
	m, ok := f.Object().(*types.Func)
	return ok && m.Type().(*types.Signature).Recv() != nil
}

// isOwn: the function is a part of the program.
func (p *finder) isOwn(f *ssa.Function) bool {
	if f.Origin() != nil {
		f = f.Origin()
	}
	for f.Parent() != nil {
		f = f.Parent()
	}
	if f.Pkg != nil {
		return p.own[f.Pkg.Pkg]
	}
	o := f.Object()
	return o != nil && p.own[o.Pkg()]
}

// closed: the type is declared in the program or in a passive package, and no
// other code outside the program can name it.
func (p *finder) closed(t types.Type) bool {
	n, ok := types.Unalias(t).(*types.Named)
	return ok && p.ours(n.Obj().Pkg()) && !p.shared[n.Obj().Pkg()]
}

// ours: the package is one of the program, or a passive one.
func (p *finder) ours(q *types.Package) bool { return p.own[q] || p.Passive[q] }

// hidden: the type names a closed type. No function outside the program has a
// signature with such a type, except an instance whose body is not there.
func (p *finder) hidden(t types.Type) bool {
	if p.closed(t) && p.instances.At(t) == nil {
		return true
	}
	return slices.ContainsFunc(named(t), p.hidden)
}

// named are the types that the text of a type names next to the type itself.
func named(t types.Type) (out []types.Type) {
	tuple := func(x *types.Tuple) {
		for i := 0; i < x.Len(); i++ {
			out = append(out, x.At(i).Type())
		}
	}
	switch x := types.Unalias(t).(type) {
	case *types.Named:
		for i := 0; i < x.TypeArgs().Len(); i++ {
			out = append(out, x.TypeArgs().At(i))
		}
	case *types.Pointer:
		out = append(out, x.Elem())
	case *types.Slice:
		out = append(out, x.Elem())
	case *types.Array:
		out = append(out, x.Elem())
	case *types.Chan:
		out = append(out, x.Elem())
	case *types.Map:
		out = append(out, x.Key(), x.Elem())
	case *types.Struct:
		for i := 0; i < x.NumFields(); i++ {
			out = append(out, x.Field(i).Type())
		}
	case *types.Interface:
		for i := 0; i < x.NumMethods(); i++ {
			out = append(out, x.Method(i).Type())
		}
	case *types.Signature:
		tuple(x.Params())
		tuple(x.Results())
	}
	return out
}

// findShared fills shared: the packages of the program and the passive ones
// that another package imports, and those that these import.
func (p *finder) findShared() {
	var share func(q *types.Package)
	share = func(q *types.Package) {
		if p.ours(q) && !p.shared[q] {
			p.shared[q] = true
			for _, r := range q.Imports() {
				share(r)
			}
		}
	}
	seen := map[*types.Package]bool{}
	var walk func(q *types.Package)
	walk = func(q *types.Package) {
		if seen[q] {
			return
		}
		seen[q] = true
		for _, r := range q.Imports() {
			if !p.ours(q) {
				share(r)
			}
			walk(r)
		}
	}
	for q := range p.own {
		walk(q)
	}
}

// shownParts are the parts of an object of the type t that a function which
// only reads the object can change: a part of a type from outside the program
// with a method that such a function calls through a pointer. A message is only
// read by its methods.
func (p *finder) shownParts(t types.Type) []path {
	if known, ok := p.parts[t]; ok {
		return known
	}
	var out []path
	var walk func(t types.Type, at path)
	walk = func(t types.Type, at path) {
		if n, ok := types.Unalias(t).(*types.Named); ok && !p.closed(n) {
			for i := 0; i < n.NumMethods(); i++ {
				_, ptr := n.Method(i).Type().(*types.Signature).Recv().Type().(*types.Pointer)
				if ptr && showing.MatchString(n.Method(i).Name()) && !isMessage(n) {
					out = append(out, at)
					return
				}
			}
		}
		if st, ok := t.Underlying().(*types.Struct); ok && at.n < maxDepth {
			for i := 0; i < st.NumFields(); i++ {
				walk(st.Field(i).Type(), at.then(i))
			}
		}
	}
	walk(t, path{})
	p.parts[t] = out
	return out
}

// left are the types of the objects that the program puts, as values of one
// closed interface type, in a place that is not followed, and the interface
// types that such a value gets later.
type left struct {
	types, to list
}

// list is a set of types in the order in which they came.
type list struct {
	types []types.Type
	has   typeutil.Map
}

// add reports whether the type is new.
func (l *list) add(t types.Type) bool {
	if l.has.At(t) != nil {
		return false
	}
	l.has.Set(t, true)
	l.types = append(l.types, t)
	return true
}

func (p *finder) leftAs(as types.Type) *left {
	l, _ := p.stored.At(as).(*left)
	if l == nil {
		l = &left{}
		p.stored.Set(as, l)
	}
	return l
}

// leaveAs notes that a value of the type t goes, as an interface value of the
// closed type as, to a place that is not followed.
func (p *finder) leaveAs(as, t types.Type) {
	l := p.leftAs(as)
	if !l.types.add(t) {
		return
	}
	if p.given.At(as) != nil {
		p.giveType(t)
	}
	for _, to := range l.to.types {
		p.leaveIn(to, t)
	}
}

func (p *finder) leaveIn(to, t types.Type) {
	if l := p.leftAs(to); l.types.has.At(t) == nil && types.Implements(t, to.Underlying().(*types.Interface)) {
		p.leaveAs(to, t)
	}
}

// changeInterface notes that the program makes a value of the interface type
// to from a value of the interface type from.
func (p *finder) changeInterface(from, to types.Type) {
	if l := p.leftAs(from); !types.Identical(from, to) && l.to.add(to) {
		for _, t := range l.types.types {
			p.leaveIn(to, t)
		}
	}
}

// give notes that code outside the program gets the value v.
func (p *finder) give(v ssa.Value) { p.giveOnce(v, map[ssa.Value]bool{}) }

func (p *finder) giveOnce(v ssa.Value, seen map[ssa.Value]bool) {
	if seen[v] {
		return
	}
	seen[v] = true
	switch x := v.(type) {
	case *ssa.MakeInterface:
		return // what an interface value holds is noted where it is made
	case *ssa.ChangeInterface:
		p.giveOnce(x.X, seen)
		return
	case *ssa.Phi:
		for _, e := range x.Edges {
			p.giveOnce(e, seen)
		}
		return
	}
	if made(v) {
		// the maker of the object knows this; the objects behind it are others
		p.giveType(pointee(v.Type()))
	} else {
		p.giveType(v.Type())
	}
}

// giveType notes that code outside the program gets values of the type t, and
// with them each object that they lead to.
func (p *finder) giveType(t types.Type) {
	if p.given.At(t) != nil {
		return
	}
	p.given.Set(t, true)
	switch u := t.Underlying().(type) {
	case *types.Pointer:
		p.changesOf(u.Elem()).all = true
		p.giveType(u.Elem())
	case *types.Slice:
		p.giveType(u.Elem())
	case *types.Array:
		p.giveType(u.Elem())
	case *types.Chan:
		p.giveType(u.Elem())
	case *types.Map:
		p.giveType(u.Key())
		p.giveType(u.Elem())
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if f := u.Field(i); f.Exported() || f.Embedded() || !p.own[f.Pkg()] {
				p.giveType(f.Type())
			}
		}
	case *types.Signature:
		p.giveSignature(u)
	case *types.Interface:
		for _, x := range p.leftAs(t).types.types {
			p.giveType(x)
		}
	}
	for _, m := range p.methods(t) {
		p.add(m.fn)
		if m.sel.Obj().Exported() {
			p.giveSignature(m.sel.Type().(*types.Signature))
		}
	}
}

// giveSignature notes that code outside the program calls a function of the
// program: it gets the results, and all that the program puts behind the
// arguments. A message is made for the call, and the caller only reads what it
// gets back in one.
func (p *finder) giveSignature(s *types.Signature) {
	for i := 0; i < s.Results().Len(); i++ {
		if t := s.Results().At(i).Type(); !isMessagePointer(t) {
			p.giveType(t)
		}
	}
	for i := 0; i < s.Params().Len(); i++ {
		if t := s.Params().At(i).Type(); !types.IsInterface(t) && !isMessagePointer(t) {
			p.giveType(t)
		}
	}
}

func isMessagePointer(t types.Type) bool {
	ptr, ok := t.Underlying().(*types.Pointer)
	return ok && isMessage(ptr.Elem())
}

type method struct {
	sel *types.Selection
	fn  *ssa.Function
}

// methods are the methods of a type and of the pointer to it, when the type
// can have methods of the program: it is declared there, or it is a struct
// without a name.
func (p *finder) methods(t types.Type) (out []method) {
	t = types.Unalias(pointee(t))
	switch x := t.(type) {
	case *types.Named:
		if types.IsInterface(x) || !p.own[x.Obj().Pkg()] || open(x) || x.TypeParams().Len() != x.TypeArgs().Len() {
			return nil
		}
	case *types.Struct:
	default:
		return nil
	}
	set := p.prog.MethodSets.MethodSet(types.NewPointer(t))
	for i := 0; i < set.Len(); i++ {
		if fn := p.prog.MethodValue(set.At(i)); fn != nil {
			out = append(out, method{set.At(i), fn})
		}
	}
	return out
}

// readable: the function can be followed. It has a record, or it is an
// instance of a generic function of a library and its body is there.
func (p *finder) readable(f *ssa.Function) bool {
	return p.has[f] || len(f.Blocks) > 0 && f.Origin() != nil && f.Origin().Pkg != nil && !moving[f.Origin().Pkg.Pkg.Path()]
}

// findInstances finds the instances of the generic functions and types of
// libraries. Their functions run like functions of the program. When a body is
// not there, the library gets the type arguments, and instances then holds
// these types and all types that they name.
func (p *finder) findInstances() {
	var note func(t types.Type)
	note = func(t types.Type) {
		if p.instances.At(t) == nil {
			p.instances.Set(t, true)
			for _, x := range named(t) {
				note(x)
			}
		}
	}
	todo := append([]*ssa.Function{}, p.Funcs...)
	known := make(map[*ssa.Function]bool, len(todo))
	for _, fn := range todo {
		known[fn] = true
	}
	// instance notes the type arguments of functions of the package q
	instance := func(q *types.Package, args []types.Type, fns []*ssa.Function) {
		if q == nil || p.own[q] || moving[q.Path()] || slices.ContainsFunc(args, open) {
			return
		}
		for _, fn := range fns {
			if fn == nil || len(fn.Blocks) == 0 {
				for _, a := range args {
					note(a)
					p.giveType(types.NewPointer(a))
				}
				return
			}
			if !known[fn] {
				known[fn] = true
				todo = append(todo, fn)
			}
		}
	}
	seen := map[types.Type]bool{}
	var see func(t types.Type)
	see = func(t types.Type) {
		if seen[t] {
			return
		}
		seen[t] = true
		names := named(t)
		if n, ok := types.Unalias(t).(*types.Named); ok {
			if len(names) > 0 && !types.IsInterface(n) && !p.own[n.Obj().Pkg()] && !slices.ContainsFunc(names, open) {
				var fns []*ssa.Function
				set := p.prog.MethodSets.MethodSet(types.NewPointer(n))
				for i := 0; i < set.Len(); i++ {
					fns = append(fns, p.prog.MethodValue(set.At(i)))
				}
				instance(n.Obj().Pkg(), names, fns)
			}
			if p.own[n.Obj().Pkg()] {
				see(n.Underlying())
			}
		}
		for _, x := range names {
			see(x)
		}
	}
	var operands []*ssa.Value
	for i := 0; i < len(todo); i++ {
		see(todo[i].Signature)
		for _, b := range todo[i].Blocks {
			for _, in := range b.Instrs {
				operands = in.Operands(operands[:0])
				for _, op := range operands {
					if *op == nil {
						continue
					}
					see((*op).Type())
					if f, ok := (*op).(*ssa.Function); ok && f.Origin() != nil && f.Origin().Pkg != nil {
						instance(f.Origin().Pkg.Pkg, f.TypeArgs(), []*ssa.Function{f})
					}
				}
			}
		}
	}
	for _, fn := range todo[len(p.Funcs):] {
		p.add(fn)
	}
}
