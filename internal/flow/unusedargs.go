package flow

import (
	"go/ast"
	"go/token"

	"golang.org/x/tools/go/ssa"
)

// UnusedArgs lists the argument positions of fn that its body never reads, in
// the catalog numbering: for a method 0 is the receiver and the parameters
// count from 1; for a function the first parameter is 0. A variadic parameter
// is one argument. It reads only the syntax of the declaration, so the package
// of fn needs no SSA build; a generic instance carries the syntax of its
// generic function. ok is false when fn has no declaration with a body to read
// (a wrapper, a closure, a function in assembly).
//
// "Never reads" is decided by name: an argument is unused when it has no name,
// its name is _, or no identifier in the body has its name, except an
// identifier that is the whole right side of an assignment to the blank
// identifier (_ = p). Any other identifier with that name counts as a read,
// also a field name, a shadowing declaration or a use in a closure, so the
// answer can only be "used" too often, never "unused" when the body reads it.
func UnusedArgs(fn *ssa.Function) (args []uint32, ok bool) {
	fd, isDecl := fn.Syntax().(*ast.FuncDecl)
	if !isDecl || fd.Body == nil || fd.Type == nil {
		return nil, false
	}
	var names []string
	if fd.Recv != nil {
		if len(fd.Recv.List) != 1 {
			return nil, false
		}
		names = append(names, fieldNames(fd.Recv.List[0])...)
	}
	if fd.Type.Params != nil {
		for _, f := range fd.Type.Params.List {
			names = append(names, fieldNames(f)...)
		}
	}
	want := fn.Signature.Params().Len()
	if fn.Signature.Recv() != nil {
		want++
	}
	if len(names) != want {
		return nil, false // the syntax is not the declaration of this signature
	}
	read := readNames(fd.Body)
	for i, n := range names {
		if n == "" || n == "_" || !read[n] {
			args = append(args, uint32(i))
		}
	}
	return args, true
}

// fieldNames gives one name for each argument that the field declares: "" for
// an unnamed parameter.
func fieldNames(f *ast.Field) []string {
	if len(f.Names) == 0 {
		return []string{""}
	}
	out := make([]string, len(f.Names))
	for i, id := range f.Names {
		out[i] = id.Name
	}
	return out
}

// readNames is the set of identifier names in body, without the identifiers
// that are the whole right side of an assignment to the blank identifier.
func readNames(body *ast.BlockStmt) map[string]bool {
	discarded := map[*ast.Ident]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || as.Tok != token.ASSIGN || len(as.Lhs) != len(as.Rhs) {
			return true
		}
		for i, l := range as.Lhs {
			if lid, ok := l.(*ast.Ident); ok && lid.Name == "_" {
				if rid, ok := ast.Unparen(as.Rhs[i]).(*ast.Ident); ok {
					discarded[rid] = true
				}
			}
		}
		return true
	})
	read := map[string]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && !discarded[id] {
			read[id.Name] = true
		}
		return true
	})
	return read
}
