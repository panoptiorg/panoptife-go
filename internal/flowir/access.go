package flowir

import (
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/ssa"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// Access facts on LOAD and STORE steps with a field content: the type that
// declares the field (decl_types), and the source position of the field name
// at the access (line, col).
//
// The declaring type is the owner type of the field identity: the struct type
// the field is selected from. SSA makes a promoted field explicit, one field
// selection per struct (o.X with X promoted from Inner is o.Inner, then
// Inner.X), so each step names the struct that declares its own field. For
// an instance of a generic struct type (pool.Pool[string]) the generic type
// itself (pool.Pool, without type arguments) is a second entry: a catalog row
// names the generic type once for all its instances.

// accessAt is the position of the field name that instruction in selects,
// when in reads or writes a field: a load or store through a field address,
// or a field read of a struct value.
func (b *fb) accessAt(in ssa.Instruction) token.Pos {
	switch x := in.(type) {
	case *ssa.UnOp:
		if fa, ok := x.X.(*ssa.FieldAddr); ok && x.Op == token.MUL {
			return b.fieldPos(fa)
		}
	case *ssa.Store:
		if fa, ok := x.Addr.(*ssa.FieldAddr); ok {
			return b.fieldPos(fa)
		}
	case *ssa.Field:
		return b.fieldPos(x)
	}
	return token.NoPos
}

// fieldPos is the position of the field name of field address or field read
// v. A selection x.f gives the position of f. In a composite literal S{f: e}
// SSA gives the colon: the key before it is the name. A selection that SSA
// adds for a promoted field (o.X, with X in an embedded Inner, reads o.Inner
// first) and an element of S{e} have no field name in the source: no
// position. A function without source keeps the position SSA gives.
func (b *fb) fieldPos(v ssa.Value) token.Pos {
	pos := v.Pos()
	if !pos.IsValid() || b.fn.Syntax() == nil {
		return pos
	}
	var name string
	switch x := v.(type) {
	case *ssa.FieldAddr:
		name = fieldName(x.X.Type(), x.Field)
	case *ssa.Field:
		name = fieldName(x.X.Type(), x.Field)
	}
	src := b.sourceNames()
	if k, ok := src.keys[pos]; ok {
		pos = k
	}
	if src.names[pos] != name || name == "" {
		return token.NoPos
	}
	return pos
}

func fieldName(t types.Type, i int) string {
	if p, ok := t.Underlying().(*types.Pointer); ok {
		t = p.Elem()
	}
	st, ok := t.Underlying().(*types.Struct)
	if !ok || i < 0 || i >= st.NumFields() {
		return ""
	}
	return st.Field(i).Name()
}

// sourceText holds the field names written in the function's source: the
// selector of each x.f and the key of each key: value element, by position,
// and the colon of each key: value element mapped to its key.
type sourceText struct {
	names map[token.Pos]string
	keys  map[token.Pos]token.Pos
}

func (b *fb) sourceNames() *sourceText {
	if b.src != nil {
		return b.src
	}
	b.src = &sourceText{names: map[token.Pos]string{}, keys: map[token.Pos]token.Pos{}}
	ast.Inspect(b.fn.Syntax(), func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			b.src.names[x.Sel.Pos()] = x.Sel.Name
		case *ast.KeyValueExpr:
			if id, ok := x.Key.(*ast.Ident); ok {
				b.src.names[id.Pos()] = id.Name
				b.src.keys[x.Colon] = id.Pos()
			}
		}
		return true
	})
	return b.src
}

// withAccess runs f with the access position set to the field name of v.
func (b *fb) withAccess(v ssa.Value, f func()) {
	saved := b.at
	b.at = b.fieldPos(v)
	f()
	b.at = saved
}

// genericOf is the type table entry of the generic type that type entry t
// instantiates, named without type arguments; 0 when t is no instance.
func (b *fb) genericOf(t uint32) uint32 {
	named, ok := types.Unalias(b.p.typeOf[t]).(*types.Named)
	if !ok || named.TypeArgs().Len() == 0 || named.Obj().Pkg() == nil {
		return 0
	}
	i := b.p.typ(named.Obj().Pkg().Path() + "." + named.Obj().Name())
	if _, ok := b.p.typeOf[i]; !ok {
		if _, ok := b.p.originOf[i]; !ok {
			b.p.originOf[i] = named.Origin()
		}
	}
	return i
}

// access puts the access facts on a LOAD or STORE step with a field content.
func (b *fb) access(s *fpb.Step) {
	fc, ok := s.Content.GetC().(*fpb.Content_Field)
	if !ok {
		return
	}
	if int(fc.Field) < len(b.p.pb.Fields) {
		if owner := b.p.pb.Fields[fc.Field].OwnerType; owner != 0 {
			s.DeclTypes = []uint32{owner}
			if g := b.genericOf(owner); g != 0 && g != owner {
				s.DeclTypes = append(s.DeclTypes, g)
			}
		}
	}
	if b.at.IsValid() && b.fn.Prog != nil {
		p := b.fn.Prog.Fset.Position(b.at)
		s.Line, s.Col = uint32(p.Line), uint32(p.Column)
	}
}
