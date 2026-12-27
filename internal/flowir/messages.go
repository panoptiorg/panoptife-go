package flowir

import (
	"go/types"
	"reflect"
	"strings"

	"golang.org/x/tools/go/ssa"
)

// The program can send a message without a word about its fields: a method
// passes its own request on, or JSON is decoded into the request of a call.
// The generated code with the fields is often in another module, and then it
// is not in the facts. So a package states the fields of each message that its
// gRPC methods, and its calls of other services, take or give.

// messageDepth is how many messages deep the fields are stated.
const messageDepth = 3

// messages states the fields of the messages in a signature.
func (p *Package) messages(fn *ssa.Function, sig *types.Signature) {
	for _, list := range []*types.Tuple{sig.Params(), sig.Results()} {
		for i := range list.Len() {
			p.message(fn, list.At(i).Type(), messageDepth)
		}
	}
}

// message states the fields of t when it is a generated message, a pointer to
// one or a list of them. Another type states nothing.
func (p *Package) message(fn *ssa.Function, t types.Type, depth int) {
	message, st := messageOf(t)
	if message == nil || depth == 0 {
		return
	}
	owner := p.typeEntry(fn, message)
	if p.messageDepths[owner] >= depth {
		return
	}
	p.messageDepths[owner] = depth
	for i := range st.NumFields() {
		f, tag := st.Field(i), reflect.StructTag(st.Tag(i))
		if tag.Get("protobuf_oneof") != "" {
			p.field(owner, f.Name(), "")
			for _, c := range cases(message, f) {
				p.message(fn, c, depth)
			}
		} else if tag.Get("protobuf") != "" {
			def := p.pb.Fields[p.field(owner, f.Name(), wireName(f, st.Tag(i)))]
			def.Type = p.typeEntry(fn, f.Type())
			p.message(fn, f.Type(), depth-1)
		}
	}
}

// messageOf is the generated message behind pointers and lists.
func messageOf(t types.Type) (*types.Named, *types.Struct) {
	for {
		switch u := types.Unalias(t).(type) {
		case *types.Pointer:
			t = u.Elem()
		case *types.Slice:
			t = u.Elem()
		case *types.Named:
			st, ok := u.Underlying().(*types.Struct)
			if !ok || u.Obj().Pkg() == nil {
				return nil, nil
			}
			for i := range st.NumFields() {
				if strings.Contains(st.Tag(i), "protobuf") {
					return u, st
				}
			}
			return nil, nil
		default:
			return nil, nil
		}
	}
}

// cases are the types that the oneof field f of a message can hold. The
// generated code has one for each field of the group, `<Message>_<Field>`.
func cases(message *types.Named, f *types.Var) []types.Type {
	group, ok := f.Type().Underlying().(*types.Interface)
	if !ok {
		return nil
	}
	var out []types.Type
	scope := message.Obj().Pkg().Scope()
	for _, name := range scope.Names() {
		if !strings.HasPrefix(name, message.Obj().Name()+"_") {
			continue
		}
		if o, ok := scope.Lookup(name).(*types.TypeName); ok && types.Implements(types.NewPointer(o.Type()), group) {
			out = append(out, o.Type())
		}
	}
	return out
}
