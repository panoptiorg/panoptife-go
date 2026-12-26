package flow

import (
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/ssa"
)

// PbField is the value that a generated getter reads from its message.
type PbField struct {
	Index   int        // the field of the message
	Pointer bool       // an optional field: it holds a pointer, and the getter gives the value behind it
	Wrapper types.Type // the member of a oneof: the field holds one of the wrapper types, and the value is in this one (a pointer to a struct); else nil
	Inner   int        // the field of the wrapper
}

// readsField proves the getter of a plain or an optional field: result is the
// type of field i of st, or the type that the field points to.
func readsField(sc *ssa.Function, st *types.Struct, i int, result types.Type) (PbField, string) {
	f := PbField{Index: i}
	if ft := st.Field(i).Type(); !types.Identical(ft, result) {
		p, ok := ft.(*types.Pointer)
		if !ok || !types.Identical(p.Elem(), result) {
			return PbField{}, "shape"
		}
		f.Pointer = true
	}
	if len(sc.Blocks) != 0 && !f.Pointer {
		if !getterReturnsField(sc, i) {
			return PbField{}, "body"
		}
		return f, ""
	}
	fd, ok := sc.Syntax().(*ast.FuncDecl)
	switch {
	case !ok || fd.Body == nil:
		return PbField{}, "no source"
	case !getterSyntaxReturnsField(fd, st.Field(i).Name(), f.Pointer):
		return PbField{}, "body"
	}
	return f, ""
}

// readsMember proves the getter of a member F of a oneof K. The message has
// the field K, and one of the types it can hold is a wrapper struct with the
// field F. The code is one of the two generated forms, and then the return of
// a zero value:
//
//	if x, ok := x.GetK().(*M_F); ok { return x.F }
//	if x != nil { if x, ok := x.K.(*M_F); ok { return x.F } }
func readsMember(sc *ssa.Function, st *types.Struct, pkg *types.Package, member string, result types.Type) (PbField, string) {
	fd, ok := sc.Syntax().(*ast.FuncDecl)
	if !ok || fd.Body == nil || pkg == nil {
		return PbField{}, "shape"
	}
	field, wrapper, ok := memberSyntax(fd, member)
	if !ok {
		return PbField{}, "shape"
	}
	i := fieldNamed(st, field)
	if i < 0 || !types.IsInterface(st.Field(i).Type()) {
		return PbField{}, "shape"
	}
	tn, ok := pkg.Scope().Lookup(wrapper).(*types.TypeName)
	if !ok {
		return PbField{}, "shape"
	}
	w, ok := tn.Type().Underlying().(*types.Struct)
	if !ok {
		return PbField{}, "shape"
	}
	inner := fieldNamed(w, member)
	if inner < 0 || !types.Identical(w.Field(inner).Type(), result) {
		return PbField{}, "shape"
	}
	return PbField{Index: i, Wrapper: types.NewPointer(tn.Type()), Inner: inner}, ""
}

func fieldNamed(st *types.Struct, name string) int {
	for i := 0; i < st.NumFields(); i++ {
		if st.Field(i).Name() == name {
			return i
		}
	}
	return -1
}

// memberSyntax reads the declaration of the getter of a oneof member: the
// field of the message that holds the oneof, and the name of the wrapper type.
func memberSyntax(fd *ast.FuncDecl, member string) (field, wrapper string, ok bool) {
	recv := receiverName(fd)
	list := fd.Body.List
	if recv == "" || len(list) != 2 || !returnsZero(list[1], recv) {
		return "", "", false
	}
	ifs, isIf := list[0].(*ast.IfStmt)
	if !isIf || ifs.Else != nil {
		return "", "", false
	}
	guarded := ifs.Init == nil
	if guarded {
		if !notNil(ifs.Cond, func(e ast.Expr) bool { return isIdent(e, recv) }) || len(ifs.Body.List) != 1 {
			return "", "", false
		}
		if ifs, isIf = ifs.Body.List[0].(*ast.IfStmt); !isIf || ifs.Else != nil {
			return "", "", false
		}
	}
	as, isAssign := ifs.Init.(*ast.AssignStmt)
	if !isAssign || as.Tok != token.DEFINE || len(as.Lhs) != 2 || len(as.Rhs) != 1 || len(ifs.Body.List) != 1 {
		return "", "", false
	}
	v, okV := as.Lhs[0].(*ast.Ident)
	found, okF := as.Lhs[1].(*ast.Ident)
	ta, okT := as.Rhs[0].(*ast.TypeAssertExpr)
	if !okV || !okF || !okT || !isIdent(ifs.Cond, found.Name) {
		return "", "", false
	}
	star, okS := ta.Type.(*ast.StarExpr)
	if !okS {
		return "", "", false
	}
	w, okW := star.X.(*ast.Ident)
	ret, okR := ifs.Body.List[0].(*ast.ReturnStmt)
	if !okW || !okR || len(ret.Results) != 1 {
		return "", "", false
	}
	if _, is := isSel(ret.Results[0], v.Name, member); !is {
		return "", "", false
	}
	from := ta.X
	if call, isCall := from.(*ast.CallExpr); isCall {
		sel, isS := call.Fun.(*ast.SelectorExpr)
		if guarded || !isS || len(call.Args) != 0 || !isIdent(sel.X, recv) || len(sel.Sel.Name) <= 3 || sel.Sel.Name[:3] != "Get" {
			return "", "", false
		}
		return sel.Sel.Name[3:], w.Name, true
	}
	sel, isS := from.(*ast.SelectorExpr)
	if !guarded || !isS || !isIdent(sel.X, recv) {
		return "", "", false
	}
	return sel.Sel.Name, w.Name, true
}

func isIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}

// isSel reports whether e is `<x>.<sel>`; an empty x is any expression.
func isSel(e ast.Expr, x, sel string) (*ast.SelectorExpr, bool) {
	s, ok := e.(*ast.SelectorExpr)
	return s, ok && s.Sel.Name == sel && (x == "" || isIdent(s.X, x))
}

func receiverName(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) != 1 || len(fd.Recv.List[0].Names) != 1 {
		return ""
	}
	return fd.Recv.List[0].Names[0].Name
}

// notNil reports whether e is `<v> != nil`, where is accepts v.
func notNil(e ast.Expr, is func(ast.Expr) bool) bool {
	c, ok := e.(*ast.BinaryExpr)
	return ok && c.Op == token.NEQ && is(c.X) && isIdent(c.Y, "nil")
}

// returnsZero reports whether st returns one value that names neither the
// receiver nor a call.
func returnsZero(st ast.Stmt, recv string) bool {
	r, ok := st.(*ast.ReturnStmt)
	if !ok || len(r.Results) != 1 {
		return false
	}
	clean := true
	ast.Inspect(r.Results[0], func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.Ident:
			if v.Name == recv {
				clean = false
			}
		case *ast.CallExpr:
			clean = false
		}
		return clean
	})
	return clean
}

// PbEnum is the kind of a generated enum method that hands on the number of
// its receiver.
type PbEnum int

const (
	PbEnumNone    PbEnum = iota
	PbEnumNumber         // (E).Number: the number
	PbEnumPointer        // (E).Enum: a pointer to a new variable with the number
)

// GeneratedPbEnum proves, by structure alone, that sc is the method Number or
// Enum that protoc-gen-go writes for an enum (generatedPbEnum): `return
// protoreflect.EnumNumber(x)`, or `p := new(E); *p = x; return p`.
func GeneratedPbEnum(sc *ssa.Function) PbEnum {
	if sc == nil || sc.Name() != "Number" && sc.Name() != "Enum" || sc.Signature.Recv() == nil ||
		sc.Signature.Params().Len() != 0 || sc.Signature.Results().Len() != 1 {
		return PbEnumNone
	}
	named, ok := types.Unalias(sc.Signature.Recv().Type()).(*types.Named)
	if !ok || !generatedPbEnum(named) {
		return PbEnumNone
	}
	fd, ok := sc.Syntax().(*ast.FuncDecl)
	if !ok || fd.Body == nil {
		return PbEnumNone
	}
	if sc.Name() == "Number" {
		if numberSyntax(fd) {
			return PbEnumNumber
		}
		return PbEnumNone
	}
	p, ok := sc.Signature.Results().At(0).Type().(*types.Pointer)
	if ok && types.Identical(p.Elem(), named) && newCopySyntax(fd, named.Obj().Name()) {
		return PbEnumPointer
	}
	return PbEnumNone
}

func numberSyntax(fd *ast.FuncDecl) bool {
	if len(fd.Body.List) != 1 {
		return false
	}
	r, ok := fd.Body.List[0].(*ast.ReturnStmt)
	return ok && len(r.Results) == 1 && isEnumNumber(r.Results[0], receiverName(fd))
}

// isEnumNumber reports whether e is `protoreflect.EnumNumber(<v>)`.
func isEnumNumber(e ast.Expr, v string) bool {
	n, ok := e.(*ast.CallExpr)
	if !ok || v == "" || len(n.Args) != 1 || !isIdent(n.Args[0], v) {
		return false
	}
	_, ok = isSel(n.Fun, "protoreflect", "EnumNumber")
	return ok
}

// newCopySyntax reports whether the body is `p := new(<enum>); *p = <receiver>; return p`.
func newCopySyntax(fd *ast.FuncDecl, enum string) bool {
	if len(fd.Body.List) != 3 {
		return false
	}
	def, okD := fd.Body.List[0].(*ast.AssignStmt)
	set, okS := fd.Body.List[1].(*ast.AssignStmt)
	ret, okR := fd.Body.List[2].(*ast.ReturnStmt)
	if !okD || !okS || !okR || def.Tok != token.DEFINE || set.Tok != token.ASSIGN ||
		len(def.Lhs) != 1 || len(def.Rhs) != 1 || len(set.Lhs) != 1 || len(set.Rhs) != 1 || len(ret.Results) != 1 {
		return false
	}
	p, okP := def.Lhs[0].(*ast.Ident)
	made, okM := def.Rhs[0].(*ast.CallExpr)
	star, okT := set.Lhs[0].(*ast.StarExpr)
	recv := receiverName(fd)
	return okP && okM && okT && recv != "" && isIdent(made.Fun, "new") && len(made.Args) == 1 && isIdent(made.Args[0], enum) &&
		isIdent(star.X, p.Name) && isIdent(set.Rhs[0], recv) && isIdent(ret.Results[0], p.Name)
}
