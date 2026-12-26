package flow

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// The syntax proof accepts the getters protoc-gen-go writes and refuses any
// other body of the same name and shape.
func TestGetterSyntaxReturnsField(t *testing.T) {
	src := `package p
func (x *M) GetA() int32 { if x != nil { return x.A }; return 0 }
func (x *M) GetB() string { if x != nil { return x.B }; return "" }
func (x *M) GetC() E { if x != nil { return x.C }; return E_ZERO }
func (x *M) GetD() []byte { if x != nil { return x.D }; return nil }
func (x *M) GetE() int32 { return x.E }
func (x *M) GetF() int32 { if x != nil { return x.F + 1 }; return 0 }
func (x *M) GetG() int32 { if x != nil { return x.Other }; return 0 }
func (x *M) GetH() int32 { if x != nil { return x.H }; return x.Other }
func (x *M) GetI() int32 { if x != nil { return x.I }; return zero() }
func (x *M) GetJ() int32 { if x == nil { return x.J }; return 0 }
func (x *M) GetK() int32 { log(); return x.K }
func (x *M) GetL() int32 { if x != nil { return x.L } else { return 0 } }
`
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"GetA": true, "GetB": true, "GetC": true, "GetD": true, "GetE": true,
		"GetF": false, // more than the field read
		"GetG": false, // another field
		"GetH": false, // the zero branch reads the receiver
		"GetI": false, // the zero branch calls
		"GetJ": false, // not the nil check
		"GetK": false, // a call before the return
		"GetL": false, // an else branch
	}
	for _, d := range f.Decls {
		fd := d.(*ast.FuncDecl)
		name := fd.Name.Name
		if got := getterSyntaxReturnsField(fd, name[3:], false); got != want[name] {
			t.Errorf("%s: %v, want %v", name, got, want[name])
		}
	}
}

// The getter of an optional field tests the receiver and the field, and
// returns the value behind the pointer. The getter of a oneof member asserts
// the wrapper type.
func TestGetterSyntaxOptionalAndMember(t *testing.T) {
	src := `package p
func (x *M) GetA() string { if x != nil && x.A != nil { return *x.A }; return "" }
func (x *M) GetB() E { if x != nil && x.B != nil { return *x.B }; return E_ZERO }
func (x *M) GetC() string { if x != nil { return *x.C }; return "" }
func (x *M) GetD() string { if x != nil && x.Other != nil { return *x.D }; return "" }
func (x *M) GetE() string { if x != nil && x.E != nil { return *x.Other }; return "" }
func (x *M) GetF() string { if x != nil || x.F != nil { return *x.F }; return "" }
func (x *M) GetG() string { if x != nil && x.G != nil { return *x.G }; return *x.Other }
func (x *M) GetH() string { if x != nil && x.H != nil { return x.H }; return "" }
func (x *M) GetM() string { if x, ok := x.GetK().(*M_M); ok { return x.M }; return "" }
func (x *M) GetN() string { if x != nil { if x, ok := x.K.(*M_N_); ok { return x.N } }; return "" }
func (x *M) GetO() string { if x, ok := x.GetK().(*M_O); ok { return x.Other }; return "" }
func (x *M) GetP() string { if x, ok := x.GetK().(*M_P); ok { log(); return x.P }; return "" }
func (x *M) GetQ() string { if x, ok := x.GetK().(*M_Q); !ok { return x.Q }; return "" }
func (x *M) GetR() string { if x, ok := x.Find("r").(*M_R); ok { return x.R }; return "" }
func (x *M) GetS() string { if x != nil { if x, ok := x.K.(*M_S); ok { return x.S } }; return x.Other }
func (x *M) GetT() string { if y != nil { if x, ok := x.K.(*M_T); ok { return x.T } }; return "" }
`
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	optional := map[string]bool{"GetA": true, "GetB": true}
	member := map[string]string{"GetM": "K M_M", "GetN": "K M_N_"}
	for _, d := range f.Decls {
		fd := d.(*ast.FuncDecl)
		name := fd.Name.Name
		if got := getterSyntaxReturnsField(fd, name[3:], true); got != optional[name] {
			t.Errorf("%s: optional %v, want %v", name, got, optional[name])
		}
		got := ""
		if field, wrapper, ok := memberSyntax(fd, name[3:]); ok {
			got = field + " " + wrapper
		}
		if got != member[name] {
			t.Errorf("%s: member %q, want %q", name, got, member[name])
		}
	}
}

// The methods Number and Enum of an enum: the number, and a pointer to a new
// variable with the number.
func TestPbEnumSyntax(t *testing.T) {
	src := `package p
func (x E) Number() N { return protoreflect.EnumNumber(x) }
func (x E) Number() N { return protoreflect.EnumNumber(y) }
func (x E) Number() N { return protoreflect.EnumNumber(x) + 1 }
func (x E) Enum() *E { p := new(E); *p = x; return p }
func (x E) Enum() *E { p := new(E); *p = y; return p }
func (x E) Enum() *E { p := new(F); *p = x; return p }
func (x E) Enum() *E { p := new(E); *q = x; return p }
func (x E) Enum() *E { p := new(E); *p = x; return q }
func (x E) Enum() *E { p := new(E); return p }
`
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i, d := range f.Decls {
		fd := d.(*ast.FuncDecl)
		if got := numberSyntax(fd); got != (i == 0) {
			t.Errorf("declaration %d: number %v", i, got)
		}
		if got := newCopySyntax(fd, "E"); got != (i == 3) {
			t.Errorf("declaration %d: copy %v", i, got)
		}
	}
}

// The String proof accepts only the bodies protoc-gen-go writes for a message
// and for an enum.
func TestPbStringSyntax(t *testing.T) {
	src := `package p
func (x *M) String() string { return protoimpl.X.MessageStringOf(x) }
func (x E) String() string { return protoimpl.X.EnumStringOf(x.Descriptor(), protoreflect.EnumNumber(x)) }
func (x *M) String() string { return protoimpl.X.MessageStringOf(y) }
func (x *M) String() string { return fmt.Sprint(x) }
func (x *M) String() string { log(); return protoimpl.X.MessageStringOf(x) }
func (x E) String() string { return protoimpl.X.EnumStringOf(y.Descriptor(), protoreflect.EnumNumber(x)) }
func (x E) String() string { return protoimpl.X.EnumStringOf(x.Descriptor(), protoreflect.EnumNumber(1)) }
func (x E) String() string { return other.X.EnumStringOf(x.Descriptor(), protoreflect.EnumNumber(x)) }
`
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		kind PbString
		want bool
	}{
		{PbStringMessage, true},
		{PbStringEnum, true},
		{PbStringMessage, false}, // another value rendered
		{PbStringMessage, false}, // other code
		{PbStringMessage, false}, // a call before the return
		{PbStringEnum, false},    // another descriptor
		{PbStringEnum, false},    // another number
		{PbStringEnum, false},    // not protoimpl
	}
	for i, d := range f.Decls {
		if got := pbStringSyntax(d.(*ast.FuncDecl), cases[i].kind); got != cases[i].want {
			t.Errorf("declaration %d: %v, want %v", i+1, got, cases[i].want)
		}
	}
	if pbStringSyntax(f.Decls[0].(*ast.FuncDecl), PbStringEnum) || pbStringSyntax(f.Decls[1].(*ast.FuncDecl), PbStringMessage) {
		t.Error("a message String must not pass as an enum String, nor the reverse")
	}
}
