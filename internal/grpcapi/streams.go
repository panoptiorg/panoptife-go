package grpcapi

import (
	"cmp"
	"go/token"
	"go/types"
	"slices"

	"golang.org/x/tools/go/ssa"
)

// Called is the full name of the method of another service that gets data at
// this call, or "". It is a method of a generated client, or a Send into the
// stream that such a method gave.
func (x *Index) Called(cc *ssa.CallCommon) string {
	if !cc.IsInvoke() {
		return ""
	}
	streams := x.Streams(cc.Value.Type())
	if len(streams) == 0 {
		if s := x.clientOf(types.Unalias(cc.Value.Type())); s != nil {
			return x.FullName(s.pkg, s.name, cc.Method.Name())
		}
		return ""
	}
	if name := cc.Method.Name(); name != "Send" && name != "SendMsg" {
		return ""
	}
	for _, st := range streams {
		if st.Server || st.Sends == nil {
			return ""
		}
	}
	o := x.opener(cc.Method.Name())
	if o.value(cc.Value); !o.lost {
		return o.name
	}
	return x.opensAs(cc.Value.Type(), cc.Method.Name(), map[string]bool{})
}

// opensAs is the only method of a service whose stream a value of the type t
// can be, or "". The program calls the method send of the stream.
func (x *Index) opensAs(t types.Type, send string, seen map[string]bool) string {
	key := types.TypeString(t, nil)
	if name, ok := x.opens[key]; ok {
		return name
	}
	if st, ok := StreamOf(t); ok {
		return x.opens[messages(st)]
	}
	if seen[key] {
		return ""
	}
	seen[key] = true
	name := ""
	for _, v := range x.uses.converted[key] {
		o, of := x.opener(send), v.Type()
		if types.IsInterface(of) {
			o.value(v)
		} else if f := embedded(of, send); f != nil {
			of = f.Type()
			o.field(f)
		}
		n := o.name
		if o.lost {
			if n = x.opensAs(of, send, seen); n == "" {
				return ""
			}
		}
		if n != "" && name != "" && n != name {
			return ""
		}
		name = cmp.Or(name, n)
	}
	return name
}

// messages is the key of a stream in opens when only its messages are known.
func messages(s Stream) string {
	key := types.TypeString(s.Sends, nil) + " and back "
	if s.Gives != nil {
		key += types.TypeString(s.Gives, nil)
	}
	return key
}

// Streams are the kinds of stream that a value of the interface type t can be.
// t is the type of a stream, or a smaller interface of the program: one with
// the method Send, for example. Then the kinds are those of the streams that
// the program converts to it.
func (x *Index) Streams(t types.Type) []Stream {
	if st, ok := StreamOf(t); ok {
		return []Stream{st}
	}
	if x == nil || !types.IsInterface(t) {
		return nil
	}
	key := types.TypeString(t, nil)
	if len(x.uses.converted[key]) == 0 {
		return nil
	}
	x.mu.Lock()
	found, known := x.kinds[key]
	x.mu.Unlock()
	if known {
		return found
	}
	have := map[string]bool{}
	x.kindsOf(key, map[string]bool{}, func(st Stream) {
		if k := st.Base.Obj().Name() + " " + messages(st); !have[k] {
			have[k] = true
			found = append(found, st)
		}
	})
	x.mu.Lock()
	x.kinds[key] = found
	x.mu.Unlock()
	return found
}

func (x *Index) kindsOf(key string, seen map[string]bool, add func(Stream)) {
	if seen[key] {
		return
	}
	seen[key] = true
	for _, v := range x.uses.converted[key] {
		of := v.Type()
		for _, method := range dataMethods {
			if f := embedded(of, method); f != nil {
				of = f.Type()
			}
		}
		if st, ok := StreamOf(of); ok {
			add(st)
		} else if types.IsInterface(of) {
			x.kindsOf(types.TypeString(of, nil), seen, add)
		}
	}
}

// Stream says which messages go through a gRPC stream.
type Stream struct {
	// Server: it is the stream of a handler. Else it is the stream of a client.
	Server bool
	// Base is grpc.ServerStream or grpc.ClientStream.
	Base *types.Named
	// Gives is the type of the messages that come in, Sends the type of those
	// that go out: pointers to a message. Nil when there are none.
	Gives, Sends types.Type
}

// StreamOf reads the interface type of a stream: a generated type
// <Service>_<Method>Server or -Client, or a type of the library such as
// grpc.BidiStreamingServer[Req, Resp].
func StreamOf(t types.Type) (Stream, bool) {
	if t == nil || !types.IsInterface(t) {
		return Stream{}, false
	}
	// each stream embeds the stream of the library
	o, _, _ := types.LookupFieldOrMethod(t, false, nil, "RecvMsg")
	m, ok := o.(*types.Func)
	if !ok || m.Signature().Recv() == nil {
		return Stream{}, false
	}
	base := namedOf(m.Signature().Recv().Type())
	if base == nil || base.Obj().Pkg() == nil || base.Obj().Pkg().Path() != Library {
		return Stream{}, false
	}
	st := Stream{Base: base}
	switch base.Obj().Name() {
	case "ServerStream":
		st.Server = true
	case "ClientStream":
	default:
		return Stream{}, false
	}
	message := func(name string) *types.Signature {
		o, _, _ := types.LookupFieldOrMethod(t, false, nil, name)
		if m, ok := o.(*types.Func); ok {
			return m.Signature()
		}
		return nil
	}
	for _, name := range []string{"Recv", "CloseAndRecv"} {
		if sig := message(name); sig != nil && sig.Params().Len() == 0 && sig.Results().Len() == 2 {
			st.Gives = sig.Results().At(0).Type()
		}
	}
	for _, name := range []string{"Send", "SendAndClose"} {
		if sig := message(name); sig != nil && sig.Params().Len() == 1 && sig.Results().Len() == 1 {
			st.Sends = sig.Params().At(0).Type()
		}
	}
	return st, true
}

// dataMethods are the methods of a stream that take a message or give one.
var dataMethods = []string{"Send", "Recv", "SendAndClose", "CloseAndRecv", "SendMsg", "RecvMsg"}

// Wrapper is a type of the program that has a method from a stream in an
// embedded field.
type Wrapper struct {
	Type types.Type
	// Way are the numbers of the fields that lead to the stream.
	Way    []int
	Stream Stream
}

// Wrappers are the types with an embedded stream that a value of the interface
// type t can have, as far as they have the method from this stream.
func (x *Index) Wrappers(t types.Type, method string) []Wrapper {
	if x == nil || !types.IsInterface(t) {
		return nil
	}
	key := types.TypeString(t, nil)
	if len(x.uses.converted[key]) == 0 {
		return nil
	}
	var out []Wrapper
	x.wrappers(key, method, map[string]bool{}, func(w Wrapper) {
		if !slices.ContainsFunc(out, func(o Wrapper) bool { return types.Identical(o.Type, w.Type) }) {
			out = append(out, w)
		}
	})
	return out
}

func (x *Index) wrappers(key, method string, seen map[string]bool, add func(Wrapper)) {
	if seen[key] {
		return
	}
	seen[key] = true
	for _, v := range x.uses.converted[key] {
		of := v.Type()
		if types.IsInterface(of) {
			x.wrappers(types.TypeString(of, nil), method, seen, add)
		} else if way := embeddedWay(of, method); way != nil {
			st, _ := StreamOf(fieldOn(of, way).Type())
			add(Wrapper{of, way, st})
		}
	}
}

// embeddedWay is the way to the embedded stream that gives a type of the
// program the method: the numbers of the fields. It is nil when the type has
// its own method, or gets it from something else.
func embeddedWay(t types.Type, method string) []int {
	if types.IsInterface(t) {
		return nil
	}
	o, way, _ := types.LookupFieldOrMethod(t, true, nil, method)
	if _, ok := o.(*types.Func); !ok || len(way) < 2 {
		return nil
	}
	way = way[:len(way)-1]
	if f := fieldOn(t, way); f == nil || !isStream(f.Type()) {
		return nil
	}
	return way
}

// embedded is the field with the stream that gives the type the method, or nil.
func embedded(t types.Type, method string) *types.Var {
	if way := embeddedWay(t, method); way != nil {
		return fieldOn(t, way)
	}
	return nil
}

func isStream(t types.Type) bool {
	_, ok := StreamOf(t)
	return ok
}

// fieldOn is the last field on a way through structs.
func fieldOn(t types.Type, way []int) *types.Var {
	var f *types.Var
	for _, i := range way {
		if p, ok := t.Underlying().(*types.Pointer); ok {
			t = p.Elem()
		}
		st, ok := t.Underlying().(*types.Struct)
		if !ok {
			return nil
		}
		f = st.Field(i)
		t = f.Type()
	}
	return f
}

// uses is what the functions of the program do with values that can be a
// stream.
type uses struct {
	// calls are the calls that name a function, held the functions that some
	// code uses as a value: they can have more callers. Interface calls can
	// reach the methods whose name is in invoked.
	calls   map[*ssa.Function][]*ssa.CallCommon
	held    map[*ssa.Function]bool
	invoked map[string]bool
	// closures are the places that make a closure of the function.
	closures map[*ssa.Function][]*ssa.MakeClosure
	// stored are the values that the program puts into a field.
	stored map[*types.Var][]ssa.Value
	// converted are the values that the program converts to an interface type
	// that has some methods of a stream.
	converted map[string][]ssa.Value
}

func usesIn(fns []*ssa.Function) *uses {
	u := &uses{
		calls:     map[*ssa.Function][]*ssa.CallCommon{},
		held:      map[*ssa.Function]bool{},
		invoked:   map[string]bool{},
		closures:  map[*ssa.Function][]*ssa.MakeClosure{},
		stored:    map[*types.Var][]ssa.Value{},
		converted: map[string][]ssa.Value{},
	}
	keys := map[types.Type]string{}
	convert := func(v ssa.Value, to types.Type) {
		k, ok := keys[to]
		if !ok {
			if hasDataMethod(to) {
				k = types.TypeString(to, nil)
			}
			keys[to] = k
		}
		if k != "" {
			u.converted[k] = append(u.converted[k], v)
		}
	}
	for _, fn := range fns {
		for _, b := range fn.Blocks {
			for _, in := range b.Instrs {
				var callee ssa.Value
				switch i := in.(type) {
				case ssa.CallInstruction:
					cc := i.Common()
					if cc.IsInvoke() {
						u.invoked[cc.Method.Name()] = true
					} else if f := cc.StaticCallee(); f != nil {
						u.calls[f] = append(u.calls[f], cc)
						callee = cc.Value
					}
				case *ssa.MakeClosure:
					f := i.Fn.(*ssa.Function)
					u.closures[f] = append(u.closures[f], i)
					if !onlyCalled(i) {
						u.held[f] = true
					}
					callee = i.Fn
				case *ssa.Store:
					if f, ok := i.Addr.(*ssa.FieldAddr); ok && types.IsInterface(i.Val.Type()) {
						v := fieldOn(f.X.Type(), []int{f.Field}).Origin()
						u.stored[v] = append(u.stored[v], i.Val)
					}
				case *ssa.ChangeInterface:
					convert(i.X, i.Type())
				case *ssa.MakeInterface:
					convert(i.X, i.Type())
				}
				for _, op := range in.Operands(nil) {
					if f, ok := (*op).(*ssa.Function); ok && *op != callee {
						u.held[f] = true
					}
				}
			}
		}
	}
	return u
}

// onlyCalled: the function that made the closure calls it, and does nothing
// else with it.
func onlyCalled(c *ssa.MakeClosure) bool {
	for _, r := range *c.Referrers() {
		if _, ok := r.(*ssa.DebugRef); ok {
			continue
		}
		ci, ok := r.(ssa.CallInstruction)
		if !ok || ci.Common().Value != ssa.Value(c) {
			return false
		}
		for _, a := range ci.Common().Args {
			if a == ssa.Value(c) {
				return false
			}
		}
	}
	return true
}

func hasDataMethod(t types.Type) bool {
	iface, ok := t.Underlying().(*types.Interface)
	if !ok {
		return false
	}
	for m := range iface.Methods() {
		if slices.Contains(dataMethods, m.Name()) {
			return true
		}
	}
	return false
}

// opener follows a stream back to the calls that open it.
type opener struct {
	x    *Index
	send string // the method of the stream that the program calls
	seen map[ssa.Value]bool
	// name is the method of the service that gave the stream, or "" when no
	// call of a generated client did.
	name string
	// lost: the ways to the stream are not all known, or two methods give it.
	lost bool
}

func (x *Index) opener(send string) *opener {
	return &opener{x: x, send: send, seen: map[ssa.Value]bool{}}
}

// mostValues is how many values an opener looks at.
const mostValues = 1000

// again says if v is still to do.
func (o *opener) again(v ssa.Value) bool {
	if o.lost || o.seen[v] {
		return false
	}
	o.seen[v] = true
	o.lost = len(o.seen) > mostValues
	return !o.lost
}

func (o *opener) value(v ssa.Value) {
	if !o.again(v) {
		return
	}
	switch v := v.(type) {
	case *ssa.Const: // nil
	case *ssa.Phi:
		for _, e := range v.Edges {
			o.value(e)
		}
	case *ssa.ChangeInterface:
		o.value(v.X)
	case *ssa.TypeAssert:
		o.value(v.X)
	case *ssa.MakeInterface:
		// else the type has its own method, which is another call
		if f := embedded(v.X.Type(), o.send); f != nil {
			o.field(f)
		}
	case *ssa.Extract:
		switch t := v.Tuple.(type) {
		case *ssa.Call:
			o.result(&t.Call, v.Index)
		case *ssa.TypeAssert:
			o.value(t.X)
		default:
			o.lost = true
		}
	case *ssa.Call:
		o.result(&v.Call, 0)
	case *ssa.UnOp:
		if v.Op != token.MUL {
			o.lost = true
			return
		}
		o.place(v.X)
	case *ssa.Field:
		o.field(fieldOn(v.X.Type(), []int{v.Field}))
	case *ssa.FreeVar:
		o.bound(v, o.value)
	case *ssa.Parameter:
		o.parameter(v)
	default:
		o.lost = true
	}
}

// place is a variable: all that the program stores there.
func (o *opener) place(at ssa.Value) {
	switch at := at.(type) {
	case *ssa.FieldAddr:
		o.field(fieldOn(at.X.Type(), []int{at.Field}))
	case *ssa.FreeVar:
		if o.again(at) {
			o.bound(at, o.place)
		}
	case *ssa.Alloc:
		if o.again(at) {
			o.stores(at)
		}
	default:
		o.lost = true
	}
}

// stores are the stores into a local variable, also those of the closures that
// use it.
func (o *opener) stores(at ssa.Value) {
	for _, r := range *at.Referrers() {
		switch r := r.(type) {
		case *ssa.Store:
			if r.Val == at {
				o.lost = true // the address goes on
				return
			}
			o.value(r.Val)
		case *ssa.MakeClosure:
			for i, b := range r.Bindings {
				if b == at {
					o.stores(r.Fn.(*ssa.Function).FreeVars[i])
				}
			}
		case *ssa.UnOp, *ssa.DebugRef:
		default:
			o.lost = true
			return
		}
	}
}

// field is a field of a struct type, in any object.
func (o *opener) field(f *types.Var) {
	stored := []ssa.Value(nil)
	if f != nil {
		stored = o.x.uses.stored[f.Origin()]
	}
	if len(stored) == 0 {
		o.lost = true
	}
	for _, v := range stored {
		o.value(v)
	}
}

// bound follows the values that the closures get for a captured variable.
func (o *opener) bound(v *ssa.FreeVar, follow func(ssa.Value)) {
	made := o.x.uses.closures[v.Parent()]
	if len(made) == 0 {
		o.lost = true
	}
	for i, f := range v.Parent().FreeVars {
		if f != v {
			continue
		}
		for _, c := range made {
			follow(c.Bindings[i])
		}
	}
}

// result is what a call gives: the stream of the method, or what a function of
// the program returns.
func (o *opener) result(cc *ssa.CallCommon, index int) {
	if cc.IsInvoke() {
		if len(o.x.Streams(cc.Value.Type())) > 0 {
			o.lost = true
			return
		}
		name := o.x.Called(cc)
		if name == "" || index != 0 || o.name != "" && o.name != name {
			o.lost = true
			return
		}
		o.name = name
		return
	}
	f := cc.StaticCallee()
	if f == nil || len(f.Blocks) == 0 {
		o.lost = true
		return
	}
	for _, b := range f.Blocks {
		if r, ok := b.Instrs[len(b.Instrs)-1].(*ssa.Return); ok && index < len(r.Results) {
			o.value(r.Results[index])
		}
	}
}

// parameter follows a parameter to the callers, when all of them are known.
func (o *opener) parameter(p *ssa.Parameter) {
	f, u := p.Parent(), o.x.uses
	calls := u.calls[f]
	if len(calls) == 0 || u.held[f] || f.Signature.Recv() != nil && u.invoked[f.Name()] {
		o.lost = true
		return
	}
	for i, q := range f.Params {
		if q != p {
			continue
		}
		for _, cc := range calls {
			o.value(cc.Args[i])
		}
	}
}
