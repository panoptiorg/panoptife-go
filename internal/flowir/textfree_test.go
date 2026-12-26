package flowir

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"sort"
	"testing"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

const textFreeSrc = `package tf

import "unsafe"

type Word uint
type nat []Word
type BigInt struct {
	neg bool
	abs nat
}
type Decimal struct {
	value *BigInt
	exp   int32
}
type Date struct{ year, month, day int }

type Location struct {
	name string
	zone []int
}
type Time struct {
	wall uint64
	ext  int64
	loc  *Location
}

type UUID [16]byte

type Enum int32

type Node struct {
	val  int
	next *Node
	kids []Node
}

type Name string
type WithName struct {
	id int
	Name
}

type Box[T any] struct{ v T }

type Iface interface{ M() }

var (
	vDecimal  Decimal
	vDate     Date
	vTime     Time
	vUUID     UUID
	vEnum     Enum
	vNode     Node
	vWithName WithName
	vInts     []int64
	vRunes    []rune
	vInt32s   []int32
	vBytes    []byte
	vMapS     map[string]int
	vMapI     map[int64]bool
	vChan     chan float64
	vFunc     func() int
	vUnsafe   unsafe.Pointer
	vUintptr  uintptr
	vErr      error
	vAny      any
	vIface    Iface
	vBoxInt   Box[int]
	vBoxStr   Box[string]
	vStr      string
	vBool     bool
	vPtrDec   *Decimal
	vArrInts  [4]int
)

func generic[T any](x T) T { return x }
`

// textFreeVars type-checks textFreeSrc and gives the type of each package var.
func textFreeVars(t *testing.T) (map[string]types.Type, *types.Package) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "tf.go", textFreeSrc, 0)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := (&types.Config{Importer: importer.Default()}).Check("tf", fset, []*ast.File{f}, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]types.Type{}
	for _, n := range pkg.Scope().Names() {
		if v, ok := pkg.Scope().Lookup(n).(*types.Var); ok {
			out[n] = v.Type()
		}
	}
	return out, pkg
}

func TestTextFreeTypes(t *testing.T) {
	vars, pkg := textFreeVars(t)
	want := map[string]bool{
		"vDecimal":  true,  // {*big.Int-like; int32}, the big int is a bool and a []uint
		"vDate":     true,  // ints
		"vTime":     false, // *Location holds a name string
		"vUUID":     false, // a byte array holds text
		"vEnum":     true,  // a protobuf enum is a named int32
		"vNode":     true,  // recursive, ints only: the walk ends
		"vWithName": false, // an embedded string field
		"vInts":     true,
		"vRunes":    false, // []rune converts to a string
		"vInt32s":   true,
		"vBytes":    false,
		"vMapS":     false,
		"vMapI":     true,
		"vChan":     true,
		"vFunc":     false,
		"vUnsafe":   false,
		"vUintptr":  true,
		"vErr":      false,
		"vAny":      false,
		"vIface":    false,
		"vBoxInt":   true, // a generic instance: its type argument is walked
		"vBoxStr":   false,
		"vStr":      false,
		"vBool":     true,
		"vPtrDec":   true,
		"vArrInts":  true,
	}
	for name, w := range want {
		typ, ok := vars[name]
		if !ok {
			t.Fatalf("no var %s", name)
		}
		if got := textFree(typ); got != w {
			t.Errorf("textFree(%s %s) = %v, want %v", name, typ, got, w)
		}
	}
	// an uninstantiated type parameter is not text-free: its argument is not known
	sig := pkg.Scope().Lookup("generic").Type().(*types.Signature)
	if textFree(sig.Params().At(0).Type()) {
		t.Error("textFree(T) = true for an uninstantiated type parameter")
	}
}

func TestTextFreeTypesFact(t *testing.T) {
	x := load(t, `package fx

type Amount struct {
	units int64
	nanos int32
}

type Note struct{ text string }

func F(a Amount, n Note, k int) (Amount, Note) { _ = k; return a, n }
`)
	x.pkg.TextFree = true
	x.fn("example.com/fx.F")
	p := x.pkg.Proto()
	if !hasFact(x.pkg, fpb.FactKind_FACT_TEXT_FREE_TYPES) {
		t.Fatal("the manifest must list FACT_TEXT_FREE_TYPES")
	}
	if !sort.SliceIsSorted(p.TextFreeTypes, func(a, b int) bool { return p.TextFreeTypes[a] < p.TextFreeTypes[b] }) {
		t.Errorf("text_free_types not sorted: %v", p.TextFreeTypes)
	}
	free := map[string]bool{}
	for i, idx := range p.TextFreeTypes {
		if i > 0 && p.TextFreeTypes[i-1] == idx {
			t.Errorf("duplicate index %d", idx)
		}
		free[p.Types[idx]] = true
	}
	has := func(s string) bool {
		for _, ts := range p.Types {
			if ts == s {
				return true
			}
		}
		return false
	}
	for _, s := range []string{"example.com/fx.Amount", "int"} {
		if !has(s) {
			t.Fatalf("type %q not in the type table %q", s, p.Types)
		}
		if !free[s] {
			t.Errorf("%s must be text-free; list %v of %q", s, p.TextFreeTypes, p.Types)
		}
	}
	if free["example.com/fx.Note"] || free[""] {
		t.Errorf("Note and the empty entry must not be text-free; list %v of %q", p.TextFreeTypes, p.Types)
	}
}

func TestTextFreeTypesFactEmpty(t *testing.T) {
	x := load(t, `package fx

func F(s string) string { return s }
`)
	x.pkg.TextFree = true
	x.fn("example.com/fx.F")
	p := x.pkg.Proto()
	if !hasFact(x.pkg, fpb.FactKind_FACT_TEXT_FREE_TYPES) {
		t.Fatal("the fact is stated also when no type is text-free")
	}
	for _, idx := range p.TextFreeTypes {
		t.Errorf("unexpected text-free type %q", p.Types[idx])
	}
}

// Without TextFree the file states neither the fact nor the list: an engine
// that does not know FACT_TEXT_FREE_TYPES refuses a file that names it.
func TestTextFreeTypesOff(t *testing.T) {
	x := load(t, `package fx

func F(n int) int { return n }
`)
	x.fn("example.com/fx.F")
	p := x.pkg.Proto()
	if hasFact(x.pkg, fpb.FactKind_FACT_TEXT_FREE_TYPES) || len(p.TextFreeTypes) != 0 {
		t.Errorf("fact or list written without TextFree: %v", p.TextFreeTypes)
	}
}

// One character of a text is a text. A number that is made of a byte, and an
// int32, are numbers.
func TestCharacters(t *testing.T) {
	src := `package fx

type Color uint8

func F(s string, c Color, n int32) (rune, byte, Color, int32, []rune) {
	var out []rune
	for _, r := range s {
		out = append(out, r)
	}
	return out[0], s[0], c, n, out
}
`
	for _, on := range []bool{false, true} {
		x := load(t, src)
		x.pkg.TextFree, x.pkg.Characters = true, on
		f := x.fn("example.com/fx.F")
		p := x.pkg.Proto()
		free := map[string]bool{}
		for _, i := range p.TextFreeTypes {
			free[p.Types[i]] = true
		}
		character := fpb.TypeClass_TYPE_NUMBER
		if on {
			character = fpb.TypeClass_TYPE_STRING
		}
		want := []fpb.TypeClass{character, character, fpb.TypeClass_TYPE_NUMBER, fpb.TypeClass_TYPE_NUMBER, fpb.TypeClass_TYPE_COLLECTION}
		for _, n := range f.f.Nodes {
			if n.Kind == fpb.NodeKind_NODE_RETURN && n.TypeClass != want[n.Index] {
				t.Errorf("characters %v: result %d has the class %v, want %v", on, n.Index, n.TypeClass, want[n.Index])
			}
		}
		for _, name := range []string{"rune", "byte", "*[1]rune"} {
			if free[name] == on {
				t.Errorf("characters %v: %s can hold no text: %v", on, name, free[name])
			}
		}
		if !free["int32"] || free["[]rune"] {
			t.Errorf("characters %v: types without text: %v", on, free)
		}
	}
}

// min and max return one of their arguments: steps, not a call of a function
// that nobody knows.
func TestMinMax(t *testing.T) {
	x := load(t, `package fx

func F(a, b, c string, n, m int) (string, int) { return min(a, b, c), max(n, m) }
`)
	f := x.fn("example.com/fx.F")
	if len(f.f.Sites) != 0 {
		t.Errorf("min and max are %d call sites", len(f.f.Sites))
	}
	for id, n := range f.f.Nodes {
		if n.Kind != fpb.NodeKind_NODE_RETURN {
			continue
		}
		for i := uint32(0); i < 5; i++ {
			if got, want := f.reads(uint32(id), f.param(i)), (n.Index == 0) == (i < 3); got != want {
				t.Errorf("result %d is a copy of argument %d: %v, want %v", n.Index, i, got, want)
			}
		}
	}
}
