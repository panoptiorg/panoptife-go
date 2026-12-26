package emit

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"slices"
	"testing"

	"golang.org/x/tools/go/ssa/ssautil"
)

// A request message brings data only when it has fields of its own.
func TestHandlerRequestParams(t *testing.T) {
	const src = `package p
type state struct{}
type empty struct { state state; sizeCache int32; unknownFields []byte }
type emptyOld struct { XXX_NoUnkeyedLiteral struct{}; XXX_sizecache int32 }
type named struct { state state; Name string; sizeCache int32; unknownFields []byte }
type hidden struct { state state; xxx_hidden_Name *string; sizeCache int32; unknownFields []byte }
type extended struct { state state; sizeCache int32; unknownFields []byte; extensionFields map[int32]any }
type plain struct{}
func Empty(ctx any, r *empty) {}
func EmptyOld(ctx any, r *emptyOld) {}
func Named(ctx any, r *named) {}
func Hidden(ctx any, r *hidden) {}
func Extended(ctx any, r *extended) {}
func Plain(ctx any, r *plain) {}
func Stream(r *named, stream any) {}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	pkg, _, err := ssautil.BuildPackage(&types.Config{}, fset, types.NewPackage("p", ""), []*ast.File{f}, 0)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]uint32{
		"Empty": nil, "EmptyOld": nil,
		"Named": {1}, "Hidden": {1}, "Extended": {1}, "Plain": {1}, "Stream": {0},
	} {
		if got, _ := handlerRequests(pkg.Func(name)); !slices.Equal(got, want) {
			t.Errorf("%s: parameters %v, want %v", name, got, want)
		}
	}
}
