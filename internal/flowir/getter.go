package flowir

import (
	"fmt"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/ssa"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// FieldRead is the value that a field getter returns: field Index of the
// struct the receiver points to. With Pointer the field holds a pointer, and
// the getter returns the value behind it. With a Wrapper the field holds an
// interface with a value of this type, a pointer to a struct, and the getter
// returns field Inner of that struct.
type FieldRead struct {
	Index   int
	Pointer bool
	Wrapper types.Type
	Inner   int
}

// AddFieldGetter writes the Flow IR of a field getter without an SSA body:
// the receiver, the load of the value, and its return. The caller has proven
// that fn only returns this value, or a zero value (a value that carries
// nothing). So the package of fn needs no build.
func (p *Package) AddFieldGetter(fn *ssa.Function, info FuncInfo, f FieldRead) (reason string) {
	ff := p.newFunction(info)
	defer func() {
		if r := recover(); r != nil {
			reason = fmt.Sprintf("builder panic: %v", r)
		}
		p.put(ff, info, reason)
	}()
	sig := fn.Signature
	if sig.Recv() == nil || sig.Results().Len() != 1 {
		return "no field getter"
	}
	b := newFB(p, fn, ff, nil, nil)
	b.info = info
	recv, result := sig.Recv().Type(), sig.Results().At(0).Type()
	r := b.newNode(fpb.NodeKind_NODE_RECEIVER, recv, token.NoPos)
	v := b.local(result, token.NoPos)
	switch {
	case f.Wrapper != nil:
		held := structOf(recv).Field(f.Index).Type()
		h, w := b.local(held, token.NoPos), b.local(f.Wrapper, token.NoPos)
		b.load(r, h, b.fieldContent(recv, f.Index))
		b.otherValue(func() { b.move(h, w, held, f.Wrapper) })
		b.load(w, v, b.fieldContent(f.Wrapper, f.Inner))
	case f.Pointer:
		q := b.local(types.NewPointer(result), token.NoPos)
		b.load(r, q, b.fieldContent(recv, f.Index))
		b.load(q, v, cDeref())
	default:
		b.load(r, v, b.fieldContent(recv, f.Index))
	}
	b.copyStep(v, b.retNode(0))
	ff.Body = fpb.BodyState_BODY_ANALYSED
	return ""
}

// AddMessageString writes the Flow IR of the String method of a generated
// message without an SSA body: each exported field of the struct the receiver
// points to is loaded and derives the returned text. A field keeps the type of
// its value, so a number field gives a number, and a message, list or map field
// gives its whole value. The caller has proven that fn is the generated method,
// which renders the fields as text.
func (p *Package) AddMessageString(fn *ssa.Function, info FuncInfo) (reason string) {
	ff := p.newFunction(info)
	defer func() {
		if r := recover(); r != nil {
			reason = fmt.Sprintf("builder panic: %v", r)
		}
		p.put(ff, info, reason)
	}()
	sig := fn.Signature
	if sig.Recv() == nil || sig.Results().Len() != 1 {
		return "no String method"
	}
	recv := sig.Recv().Type()
	ptr, ok := recv.Underlying().(*types.Pointer)
	if !ok {
		return "no message receiver"
	}
	st, ok := ptr.Elem().Underlying().(*types.Struct)
	if !ok {
		return "no message receiver"
	}
	b := newFB(p, fn, ff, nil, nil)
	b.info = info
	r := b.newNode(fpb.NodeKind_NODE_RECEIVER, recv, token.NoPos)
	ret := b.retNode(0)
	for i := 0; i < st.NumFields(); i++ {
		f := st.Field(i)
		if !f.Exported() {
			continue
		}
		v := b.local(f.Type(), token.NoPos)
		b.load(r, v, b.fieldContent(recv, i))
		b.derive(v, ret, fpb.DeriveHow_DERIVE_OTHER)
	}
	ff.Body = fpb.BodyState_BODY_ANALYSED
	return ""
}

// AddEnumNumber writes the Flow IR of the methods Number and Enum of a
// generated enum without an SSA body: the receiver is returned by value, or,
// with pointer, in a new variable that the result points to. The caller has
// proven that fn is the generated method.
func (p *Package) AddEnumNumber(fn *ssa.Function, info FuncInfo, pointer bool) (reason string) {
	ff := p.newFunction(info)
	defer func() {
		if r := recover(); r != nil {
			reason = fmt.Sprintf("builder panic: %v", r)
		}
		p.put(ff, info, reason)
	}()
	sig := fn.Signature
	if sig.Recv() == nil || sig.Results().Len() != 1 {
		return "no enum method"
	}
	b := newFB(p, fn, ff, nil, nil)
	b.info = info
	r := b.newNode(fpb.NodeKind_NODE_RECEIVER, sig.Recv().Type(), token.NoPos)
	if pointer {
		v := b.local(sig.Results().At(0).Type(), token.NoPos)
		b.store(r, v, cDeref())
		r = v
	}
	b.copyStep(r, b.retNode(0))
	ff.Body = fpb.BodyState_BODY_ANALYSED
	return ""
}

// AddEnumString writes the Flow IR of the String method of a generated enum
// without an SSA body: the receiver is returned by value. The text is the name
// of the number, so it carries the number and no other text. The result is a
// name from the closed set of the enum's values: the copy to the result goes
// through a node of the enum's own type, so the fact that reaches the string
// result carries the text-free mark of that type, like the value it came from.
func (p *Package) AddEnumString(fn *ssa.Function, info FuncInfo) (reason string) {
	ff := p.newFunction(info)
	defer func() {
		if r := recover(); r != nil {
			reason = fmt.Sprintf("builder panic: %v", r)
		}
		p.put(ff, info, reason)
	}()
	sig := fn.Signature
	if sig.Recv() == nil || sig.Results().Len() != 1 {
		return "no String method"
	}
	b := newFB(p, fn, ff, nil, nil)
	b.info = info
	r := b.newNode(fpb.NodeKind_NODE_RECEIVER, sig.Recv().Type(), token.NoPos)
	mid := b.newNode(fpb.NodeKind_NODE_LOCAL, sig.Recv().Type(), token.NoPos)
	b.copyStep(r, mid)
	b.copyStep(mid, b.retNode(0))
	ff.Body = fpb.BodyState_BODY_ANALYSED
	return ""
}
