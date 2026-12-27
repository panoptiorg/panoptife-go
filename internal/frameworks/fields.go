package frameworks

import (
	"go/types"

	"golang.org/x/tools/go/ssa"
)

// Fields are the texts of the fields that the program sets to one text only,
// as the address in &Client{base: "http://orders:8080"}.
type Fields struct{ texts map[fieldKey]Str }

type fieldKey struct {
	of    *types.TypeName
	index int
}

// mostCallers bounds the calls of a function whose parameter goes into a field.
const mostCallers = 8

// BuildFields reads the stores in fns.
func BuildFields(fns []*ssa.Function) *Fields {
	callers := map[*ssa.Function][]*ssa.CallCommon{}
	for _, fn := range fns {
		eachInstruction(fn, func(in ssa.Instruction) {
			if ci, ok := in.(ssa.CallInstruction); ok {
				if f := ci.Common().StaticCallee(); f != nil && len(callers[f]) <= mostCallers {
					callers[f] = append(callers[f], ci.Common())
				}
			}
		})
	}
	out := &Fields{texts: map[fieldKey]Str{}}
	other := map[fieldKey]bool{}
	for _, fn := range fns {
		e := Eval{Param: func(p *ssa.Parameter) (Str, bool) { return fromCallers(callers[fn], fn, p) }}
		eachInstruction(fn, func(in ssa.Instruction) {
			st, ok := in.(*ssa.Store)
			if !ok || !isString(st.Val.Type()) {
				return
			}
			at, ok := st.Addr.(*ssa.FieldAddr)
			if !ok {
				return
			}
			key, ok := keyOf(at.X.Type(), at.Field)
			if !ok || other[key] {
				return
			}
			text := e.Of(st.Val)
			if have, ok := out.texts[key]; ok && !sameText(have, text) {
				other[key] = true
				delete(out.texts, key)
				return
			}
			out.texts[key] = text
		})
	}
	return out
}

// fromCallers is the text that all calls of fn give for the parameter.
func fromCallers(calls []*ssa.CallCommon, fn *ssa.Function, p *ssa.Parameter) (Str, bool) {
	if len(calls) == 0 || len(calls) > mostCallers {
		return Str{}, false
	}
	var out Str
	for n, c := range calls {
		for i, x := range fn.Params {
			if x != p || i >= len(c.Args) {
				continue
			}
			text := Eval{}.Of(c.Args[i])
			if n > 0 && !sameText(text, out) {
				return Str{}, false
			}
			out = text
		}
	}
	return out, true
}

// sameText: the texts are equal, and what is not known in them has the same name.
func sameText(a, b Str) bool { return a.Equal(b) && a.name() == b.name() }

func eachInstruction(fn *ssa.Function, do func(ssa.Instruction)) {
	for _, blk := range fn.Blocks {
		for _, in := range blk.Instrs {
			do(in)
		}
	}
}

func keyOf(t types.Type, index int) (fieldKey, bool) {
	if p, ok := t.Underlying().(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return fieldKey{}, false
	}
	return fieldKey{n.Obj(), index}, true
}

// Of is the text of a field of the struct t. False: the program does not say it.
func (f *Fields) Of(t types.Type, index int) (Str, bool) {
	if f == nil {
		return Str{}, false
	}
	key, ok := keyOf(t, index)
	if !ok {
		return Str{}, false
	}
	text, ok := f.texts[key]
	return text, ok && (text.HasLiteral() || text.name() != "")
}
