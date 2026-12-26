package special

import (
	"go/constant"
	"go/token"
	"go/types"
	"sort"
	"strconv"
	"strings"
)

type kind uint8

const (
	unknownKind kind = iota // it can be anything
	constKind               // the constant c
	nilKind                 // nil
	setKind                 // not nil; nothing more is known
	structKind              // a struct: the fields in fields, every other field is zero
	refKind                 // a pointer to a variable or a struct that holds x
	boxKind                 // an interface value of the dynamic type t that holds x
)

// value is what is known about a value. A nil *value is a value that no
// execution has made yet.
type value struct {
	kind   kind
	c      constant.Value
	t      types.Type // structKind: the type of the struct; boxKind: the dynamic type
	fields map[int]*value
	x      *value
	orNil  bool // refKind, boxKind: this value or nil
	// now is what a pointer that a call gives to a function leads to when the
	// function starts; no other code has the object then. x is what stays
	// true at any later time. nil: only x is known.
	now *value
}

var (
	unknown = &value{kind: unknownKind}
	isNil   = &value{kind: nilKind}
	isSet   = &value{kind: setKind}
)

func constOf(c constant.Value) *value { return &value{kind: constKind, c: c} }
func boolOf(b bool) *value            { return constOf(constant.MakeBool(b)) }

// notNil: the value is surely not nil.
func (v *value) notNil() bool {
	return v.kind == setKind || !v.orNil && v.holds()
}

// holds: the value is a pointer or an interface value whose content is known.
func (v *value) holds() bool { return v.kind == refKind || v.kind == boxKind }

// asBool is the truth value of a constant bool.
func (v *value) asBool() (b, ok bool) {
	if v == nil || v.kind != constKind || v.c.Kind() != constant.Bool {
		return false, false
	}
	return constant.BoolVal(v.c), true
}

// zero is the zero value of a type.
func zero(t types.Type) *value {
	if t == nil {
		return unknown
	}
	if _, ok := t.(*types.TypeParam); ok {
		return unknown
	}
	switch u := t.Underlying().(type) {
	case *types.Basic:
		switch i := u.Info(); {
		case i&types.IsBoolean != 0:
			return boolOf(false)
		case i&types.IsString != 0:
			return constOf(constant.MakeString(""))
		case i&types.IsNumeric != 0:
			return constOf(constant.MakeInt64(0))
		case u.Kind() == types.UntypedNil || u.Kind() == types.UnsafePointer:
			return isNil
		}
	case *types.Pointer, *types.Slice, *types.Map, *types.Chan, *types.Signature, *types.Interface:
		return isNil
	case *types.Struct:
		return &value{kind: structKind, t: t}
	}
	return unknown
}

// field is what is known about field i of a struct.
func (v *value) field(i int) *value {
	if v == nil || v.kind != structKind {
		return unknown
	}
	if f, ok := v.fields[i]; ok {
		return f
	}
	st, ok := v.t.Underlying().(*types.Struct)
	if !ok || i >= st.NumFields() {
		return unknown
	}
	return zero(st.Field(i).Type())
}

// behind is what a pointer points to, and v itself for another value.
func (v *value) behind() *value {
	if v != nil && v.kind == refKind {
		return v.x
	}
	return v
}

// withField is the struct v with another value in field i.
func (v *value) withField(i int, x *value) *value {
	if v == nil || v.kind != structKind {
		return unknown
	}
	out := &value{kind: structKind, t: v.t, fields: make(map[int]*value, len(v.fields)+1)}
	for k, f := range v.fields {
		out.fields[k] = f
	}
	out.fields[i] = x
	return out
}

// maxDepth is how deep a value is known: an object in an object in an object.
const maxDepth = 4

// join is what is known about a value that is a or b.
func join(a, b *value) *value { return joinAt(a, b, 0) }

func joinAt(a, b *value, depth int) *value {
	switch {
	case a == nil:
		return b
	case b == nil || a == b:
		return a
	case a.kind == unknownKind || b.kind == unknownKind || depth > maxDepth:
		return unknown
	case a.kind == b.kind:
		switch a.kind {
		case nilKind, setKind:
			return a
		case constKind:
			if a.c.Kind() == b.c.Kind() && constant.Compare(a.c, token.EQL, b.c) {
				return a
			}
			return unknown
		case refKind:
			return &value{kind: refKind, x: joinAt(a.x, b.x, depth+1), orNil: a.orNil || b.orNil}
		case boxKind:
			if types.Identical(a.t, b.t) {
				return &value{kind: boxKind, t: a.t, x: joinAt(a.x, b.x, depth+1), orNil: a.orNil || b.orNil}
			}
			if a.orNil || b.orNil {
				return unknown
			}
			return isSet
		case structKind:
			if !types.Identical(a.t, b.t) {
				return unknown
			}
			out := &value{kind: structKind, t: a.t, fields: map[int]*value{}}
			for i := range a.fields {
				out.fields[i] = joinAt(a.field(i), b.field(i), depth+1)
			}
			for i := range b.fields {
				if _, ok := a.fields[i]; !ok {
					out.fields[i] = joinAt(a.field(i), b.field(i), depth+1)
				}
			}
			return out
		}
	case a.notNil() && b.notNil():
		return isSet
	case a.kind == nilKind && b.holds():
		return b.orNilToo()
	case b.kind == nilKind && a.holds():
		return a.orNilToo()
	}
	return unknown
}

func (v *value) orNilToo() *value {
	out := *v
	out.orNil = true
	return &out
}

// maxText is how long a constant text is known.
const maxText = 200

// cut is v without what is more than depth objects away and without long
// texts, so that a function that calls itself with more and more facts comes
// to an end.
func (v *value) cut(depth int) *value {
	switch {
	case v == nil:
	case v.kind == constKind && v.c.Kind() == constant.String && len(constant.StringVal(v.c)) > maxText:
		return unknown
	case v.holds() && depth == 0 && !v.notNil():
		return unknown
	case v.holds() && depth == 0:
		return isSet
	case v.holds():
		out := *v
		out.x, out.now = v.x.cut(depth-1), v.now.cut(depth-1)
		return &out
	case v.kind == structKind && len(v.fields) > 0:
		out := &value{kind: structKind, t: v.t, fields: make(map[int]*value, len(v.fields))}
		for i, f := range v.fields {
			out.fields[i] = f.cut(depth)
		}
		return out
	}
	return v
}

// text writes v so that two values have one text only when the same is known
// about them.
func (v *value) text(sb *strings.Builder, typeText func(types.Type) string) {
	if v == nil {
		sb.WriteByte('_')
		return
	}
	if v.orNil {
		sb.WriteByte('~')
	}
	switch v.kind {
	case unknownKind:
		sb.WriteByte('?')
	case constKind:
		sb.WriteString(strconv.Itoa(int(v.c.Kind())))
		sb.WriteByte(':')
		sb.WriteString(strconv.Quote(v.c.ExactString()))
	case nilKind:
		sb.WriteString("nil")
	case setKind:
		sb.WriteByte('!')
	case refKind:
		sb.WriteByte('&')
		if v.now != nil {
			sb.WriteByte('(')
			v.now.text(sb, typeText)
			sb.WriteByte(')')
		}
		v.x.text(sb, typeText)
	case boxKind:
		sb.WriteByte('<')
		sb.WriteString(typeText(v.t))
		sb.WriteByte('>')
		v.x.text(sb, typeText)
	case structKind:
		sb.WriteString(typeText(v.t))
		sb.WriteByte('{')
		idx := make([]int, 0, len(v.fields))
		for i := range v.fields {
			idx = append(idx, i)
		}
		sort.Ints(idx)
		for _, i := range idx {
			sb.WriteString(strconv.Itoa(i))
			sb.WriteByte('=')
			v.fields[i].text(sb, typeText)
			sb.WriteByte(',')
		}
		sb.WriteByte('}')
	}
}

// equal reports whether the same is known about a and b.
func equal(a, b *value) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil || a.kind != b.kind || a.orNil != b.orNil {
		return false
	}
	switch a.kind {
	case constKind:
		return a.c.Kind() == b.c.Kind() && constant.Compare(a.c, token.EQL, b.c)
	case refKind:
		return equal(a.x, b.x)
	case boxKind:
		return types.Identical(a.t, b.t) && equal(a.x, b.x)
	case structKind:
		if !types.Identical(a.t, b.t) {
			return false
		}
		for i := range a.fields {
			if !equal(a.field(i), b.field(i)) {
				return false
			}
		}
		for i := range b.fields {
			if !equal(a.field(i), b.field(i)) {
				return false
			}
		}
	}
	return true
}

// compare decides x op y, or gives unknown.
func compare(op token.Token, x, y *value) *value {
	if x == nil || y == nil {
		return nil
	}
	if x.kind == constKind && y.kind == constKind {
		return comparedConsts(op, x.c, y.c)
	}
	if op != token.EQL && op != token.NEQ {
		return unknown
	}
	same := false
	switch {
	case x.kind == nilKind && y.kind == nilKind:
		same = true
	case x.kind == nilKind && y.notNil(), x.notNil() && y.kind == nilKind:
	default:
		return unknown
	}
	return boolOf(same == (op == token.EQL))
}

func comparedConsts(op token.Token, x, y constant.Value) *value {
	number := func(c constant.Value) bool {
		return c.Kind() == constant.Int || c.Kind() == constant.Float
	}
	if x.Kind() != y.Kind() && !(number(x) && number(y)) {
		return unknown
	}
	switch op {
	case token.EQL, token.NEQ:
	case token.LSS, token.LEQ, token.GTR, token.GEQ:
		if x.Kind() == constant.Bool || x.Kind() == constant.Complex {
			return unknown
		}
	default:
		return unknown
	}
	return boolOf(constant.Compare(x, op, y))
}
