package flowir

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"

	"github.com/panoptiorg/panoptife-go/internal/flow"
	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
	"github.com/panoptiorg/panoptife-go/internal/loader"
)

// sinkArgs builds the function and reports, for each call of sink in source
// order, whether its argument is a copy guarded by a passing constant test.
func (x *fixture) sinkArgs(name string) (*view, []bool) {
	x.t.Helper()
	for f := range ssautil.AllFunctions(x.ld.Prog) {
		if f.String() != name || f.Blocks == nil {
			continue
		}
		res := flow.Build(f, nil, flow.Opts{FieldPaths: true, ClosureFlow: true})
		if why := x.pkg.AddFunction(f, FuncInfo{IID: iidOf(f)}, res.Sites, iidOf); why != "" {
			x.t.Fatalf("%s: %s", name, why)
		}
		v := &view{t: x.t, p: x.pkg.pb, f: x.pkg.pb.Functions[len(x.pkg.pb.Functions)-1]}
		var calls []ssa.CallInstruction
		for _, blk := range f.Blocks {
			for _, in := range blk.Instrs {
				if ci, ok := in.(ssa.CallInstruction); ok {
					if c := ci.Common().StaticCallee(); c != nil && c.Name() == "sink" {
						calls = append(calls, ci)
					}
				}
			}
		}
		sort.Slice(calls, func(i, j int) bool { return calls[i].Pos() < calls[j].Pos() })
		var out []bool
		for _, ci := range calls {
			cgf, ok := res.Sites[ci]
			if !ok {
				x.t.Fatalf("%s: a sink call has no CGF site", name)
			}
			for _, s := range v.f.Sites {
				if s.CgfSite == cgf && len(s.Args) > 0 {
					out = append(out, v.testGuarded(s.Args[0]))
				}
			}
		}
		return v, out
	}
	x.t.Fatalf("function %q not found", name)
	return nil, nil
}

func (v *view) testGuarded(n uint32) bool {
	for _, s := range v.f.Steps {
		if s.To != n || s.Op != fpb.Op_OP_COPY || s.Guard == nil || s.Guard.Test == 0 {
			continue
		}
		t := v.f.Tests[s.Guard.Test-1]
		pass := (s.Guard.Outcome == fpb.Outcome_OUTCOME_TRUE) != t.Negated
		if pass && (t.Kind == fpb.ConstTestKind_CONST_TEST_EQUALS || t.Kind == fpb.ConstTestKind_CONST_TEST_MAP_KEYS) {
			return true
		}
	}
	return false
}

// constTexts are the constants of each test of the function.
func (v *view) constTexts() [][]string {
	var out [][]string
	for _, t := range v.f.Tests {
		var cs []string
		for _, c := range t.Consts {
			n := v.f.Nodes[c]
			if n.Kind != fpb.NodeKind_NODE_CONST {
				v.t.Fatalf("test constant %d is a %s node", c, n.Kind)
			}
			cs = append(cs, v.p.Consts[n.ConstText])
		}
		out = append(out, cs)
	}
	return out
}

func sameBools(a, b []bool) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestConstTestShapes(t *testing.T) {
	x := load(t, `package fx

type Req struct{ X, Y string }

func sink(s string) {}
func other()         {}

func Chain(x string) {
	if x != "a" && x != "b" {
		return
	}
	sink(x)
}

func Untested(x string) { sink(x) }

func Switch(x string) {
	switch x {
	case "a", "b":
		sink(x)
	default:
		sink(x)
	}
}

func Join(x string) {
	if x == "a" {
		other()
	}
	sink(x)
}

func Reload(req *Req) {
	if req.X == "a" {
		sink(req.X)
	}
}

func ReloadAfterCall(req *Req) {
	if req.X == "a" {
		other()
		sink(req.X)
	}
}

func ReloadOtherField(req *Req) {
	if req.X == "a" {
		sink(req.Y)
	}
}

func ValueField(req Req) {
	if req.X == "a" || req.X == "b" {
		other()
		sink(req.X)
	}
}

func ValueFieldWritten(req Req, y string) {
	if req.X == "a" {
		req.X = y
		sink(req.X)
	}
}

func Loop(xs []string) {
	for _, x := range xs {
		if x == "a" {
			sink(x)
		}
		sink(x)
	}
}
`)
	cases := []struct {
		fn     string
		guards []bool
		consts string
	}{
		{"Chain", []bool{true}, "[[a b]]"},
		{"Untested", []bool{false}, "[]"},
		{"Switch", []bool{true, false}, "[[a b]]"},
		{"Join", []bool{false}, ""},
		{"Reload", []bool{true}, "[[a]]"},
		{"ReloadAfterCall", []bool{false}, ""},
		{"ReloadOtherField", []bool{false}, ""},
		{"ValueField", []bool{true}, "[[a b]]"},
		{"ValueFieldWritten", []bool{false}, ""},
		{"Loop", []bool{true, false}, "[[a]]"},
	}
	for _, c := range cases {
		v, got := x.sinkArgs("example.com/fx." + c.fn)
		if !sameBools(got, c.guards) {
			t.Errorf("%s: guarded sink args = %v, want %v\n%s", c.fn, got, c.guards, Text(v.p))
		}
		if c.consts != "" {
			if got := strings.ReplaceAll(strings.ReplaceAll(fmtConsts(v.constTexts()), "\"", ""), ",", ""); got != c.consts {
				t.Errorf("%s: test constants = %s, want %s", c.fn, got, c.consts)
			}
		}
	}
	if !hasFact(x.pkg, fpb.FactKind_FACT_CONST_TESTS) {
		t.Error("the manifest must list FACT_CONST_TESTS once a test is stated")
	}
}

func fmtConsts(cs [][]string) string {
	var sb strings.Builder
	sb.WriteString("[")
	for i, c := range cs {
		if i > 0 {
			sb.WriteString(" ")
		}
		sb.WriteString("[" + strings.Join(c, " ") + "]")
	}
	sb.WriteString("]")
	return sb.String()
}

func TestConstTestNoTestNoFact(t *testing.T) {
	x := load(t, `package fx

func sink(s string) {}

func F(x string) { sink(x) }
`)
	x.fn("example.com/fx.F")
	if hasFact(x.pkg, fpb.FactKind_FACT_CONST_TESTS) {
		t.Error("FACT_CONST_TESTS without a test")
	}
}

func TestConstKeyMapMembership(t *testing.T) {
	const head = `package fx

type Req struct{ X, Y string }

func sink(s string) {}

var bits = map[string]int{"b": 2, "a": 1}

func init() { bits["c"] = 3 }

func Member(req *Req) {
	if _, ok := bits[req.X]; !ok {
		return
	}
	sink(req.X)
}

func MemberBody(x string) {
	if v, ok := bits[x]; ok {
		_ = v
		sink(x)
	}
	sink(x)
}

func Local(x string) {
	m := map[string]bool{"p": true, "q": true}
	if _, ok := m[x]; ok {
		sink(x)
	}
}

func LocalWritten(x, y string) {
	m := map[string]bool{"p": true}
	m[y] = true
	if _, ok := m[x]; ok {
		sink(x)
	}
}

func LocalPassed(x string) {
	m := map[string]bool{"p": true}
	use(m)
	if _, ok := m[x]; ok {
		sink(x)
	}
}

func use(m map[string]bool) {}

func Read() int { return len(bits) + bits["a"] }
`
	x := load(t, head)
	cases := []struct {
		fn     string
		guards []bool
		consts string
	}{
		{"Member", []bool{true}, "[[a b c]]"},
		{"MemberBody", []bool{true, false}, "[[a b c]]"},
		{"Local", []bool{true}, "[[p q]]"},
		{"LocalWritten", []bool{false}, "[]"},
		{"LocalPassed", []bool{false}, "[]"},
	}
	for _, c := range cases {
		v, got := x.sinkArgs("example.com/fx." + c.fn)
		if !sameBools(got, c.guards) {
			t.Errorf("%s: guarded sink args = %v, want %v\n%s", c.fn, got, c.guards, Text(v.p))
		}
		if got := strings.ReplaceAll(fmtConsts(v.constTexts()), "\"", ""); got != c.consts {
			t.Errorf("%s: test constants = %s, want %s", c.fn, got, c.consts)
		}
	}

	// an exported package variable of a package that any package outside
	// the build can import: no test
	exported := strings.ReplaceAll(strings.ReplaceAll(head, "bits[", "Bits["), "var bits", "var Bits")
	exported = strings.ReplaceAll(exported, "len(bits)", "len(Bits)")
	if v, got := load(t, exported).sinkArgs("example.com/fx.Member"); !sameBools(got, []bool{false}) {
		t.Errorf("exported: guarded sink args = %v, want [false]\n%s", got, Text(v.p))
	}

	// the same package variable with a non-constant key written anywhere,
	// or given to a call, or its address taken: no test
	for name, extra := range map[string]string{
		"written": "func W(k string) { bits[k] = 9 }\n",
		"passed":  "func P() { useBits(bits) }\nfunc useBits(m map[string]int) {}\n",
		"address": "func A() *map[string]int { return &bits }\n",
		"stored":  "var other map[string]int\nfunc S() { other = bits }\n",
		"swapped": "func N(m map[string]int) { bits = m }\n",
	} {
		y := load(t, head+extra)
		v, got := y.sinkArgs("example.com/fx.Member")
		if !sameBools(got, []bool{false}) {
			t.Errorf("%s: guarded sink args = %v, want [false]\n%s", name, got, Text(v.p))
		}
	}
}

func TestFieldMapKeys(t *testing.T) {
	const head = `package fx

import (
	"fmt"
	"strconv"
)

type Req struct{ X, Y string }

func sink(s string) {}

const bitA, bitB = 1, 2

// keys made from constants through standard formatting calls
type checker struct {
	bits map[string]int
	name string
}

func newChecker() *checker {
	bits := map[string]int{}
	bits[strconv.FormatInt(int64(bitA), 10)] = 1
	bits[fmt.Sprintf("k%d", bitB)] = 2
	return &checker{bits: bits, name: "c"}
}

func (c *checker) Check(req *Req) {
	if _, ok := c.bits[req.X]; !ok {
		return
	}
	sink(req.X)
}

// keys written as constants
type lit struct{ m map[string]int }

func newLit() *lit { return &lit{m: map[string]int{"b": 1, "a": 2}} }

func (l lit) Check(x string) {
	if _, ok := l.m[x]; ok {
		sink(x)
	}
}

func Use(req *Req) {
	newChecker().Check(req)
	newLit().Check(req.Y)
}
`
	type want struct {
		guards []bool
		consts string
		kind   fpb.ConstTestKind
	}
	run := func(src string, mapKeyTests bool, fn string, w want) {
		t.Helper()
		x := load(t, src)
		x.pkg.MapKeyTests = mapKeyTests
		v, got := x.sinkArgs(fn)
		if !sameBools(got, w.guards) {
			t.Errorf("%s (map key tests %v): guarded sink args = %v, want %v\n%s", fn, mapKeyTests, got, w.guards, Text(v.p))
			return
		}
		if w.consts == "" {
			return
		}
		if got := fmtConsts(v.constTexts()); got != w.consts {
			t.Errorf("%s (map key tests %v): test constants = %s, want %s", fn, mapKeyTests, got, w.consts)
		}
		if len(v.f.Tests) == 1 && v.f.Tests[0].Kind != w.kind {
			t.Errorf("%s (map key tests %v): test kind = %s, want %s", fn, mapKeyTests, v.f.Tests[0].Kind, w.kind)
		}
	}
	derived := "(*example.com/fx.checker).Check"
	run(head, true, derived, want{[]bool{true}, "[[]]", fpb.ConstTestKind_CONST_TEST_MAP_KEYS})
	run(head, false, derived, want{[]bool{false}, "[]", 0})
	run(head, false, "(example.com/fx.lit).Check", want{[]bool{true}, "[[a b]]", fpb.ConstTestKind_CONST_TEST_EQUALS})

	// one way out of the key rule, or of the field, each: no test
	for name, extra := range map[string]string{
		"param key":   "func (c *checker) Add(k string) { c.bits[k] = 3 }\n",
		"loaded key":  "func (c *checker) Add() { c.bits[c.name] = 3 }\n",
		"other call":  "func key() string { return \"z\" }\nfunc (c *checker) Add() { c.bits[key()] = 3 }\n",
		"map leaves":  "func (c *checker) Map() map[string]int { return c.bits }\n",
		"map swapped": "func (c *checker) Set(m map[string]int) { c.bits = m }\n",
		"converted":   "type other struct {\n\tbits map[string]int\n\tname string\n}\nfunc conv(c checker) other { return other(c) }\n",
		"twin conv":   "type twin checker\nfunc NewTwin(m map[string]int) *checker { return (*checker)(&twin{bits: m}) }\n",
		"stringer":    "type kind int\nvar cur string\nfunc (kind) String() string { return cur }\nfunc (c *checker) Add() { c.bits[fmt.Sprint(kind(1))] = 3 }\n",
	} {
		t.Run(name, func(t *testing.T) { run(head+extra, true, derived, want{[]bool{false}, "[]", 0}) })
	}

	// an exported struct type: a twin type of the package converts to it in
	// any other package
	twinExported := strings.ReplaceAll(head, "checker", "Checker") + "type twin Checker\nfunc NewTwin(m map[string]int) *twin { return &twin{bits: m} }\n"
	run(twinExported, true, "(*example.com/fx.Checker).Check", want{[]bool{false}, "[]", 0})
	// the same twin of an unexported struct type, never converted here: it is
	// the same place (code elsewhere can move a value between twins without a
	// conversion that this package shows), so no test
	twinLocal := head + "type twin checker\nfunc newTwin(m map[string]int) *twin { return &twin{bits: m} }\n"
	run(twinLocal, true, derived, want{[]bool{false}, "[]", 0})

	// an exported field can be written by other packages and by reflection
	exported := strings.ReplaceAll(strings.ReplaceAll(head, "bits map", "Bits map"), "c.bits", "c.Bits")
	exported = strings.ReplaceAll(exported, "checker{bits:", "checker{Bits:")
	run(exported, true, derived, want{[]bool{false}, "[]", 0})
}

// One new map stored into the map fields of several struct types, with keys
// added after the stores: with MapFieldGroups the fields share one key set.
func TestMapFieldGroups(t *testing.T) {
	const head = `package fx

import "strconv"

type Req struct{ X string }

func sink(s string) {}

const bitA, bitB int16 = 10, 11

type confirmA struct {
	bits map[string]int16
	name string
}

type confirmB struct{ bits map[string]int16 }

func (c *confirmA) Check(req *Req) {
	if _, ok := c.bits[req.X]; !ok {
		return
	}
	sink(req.X)
}

func (c *confirmB) Check(req *Req) {
	if _, ok := c.bits[req.X]; ok {
		sink(req.X)
	}
}

func Build() (*confirmA, *confirmB) {
	bits := make(map[string]int16)
	a := confirmA{bits: bits, name: "a"}
	b := confirmB{bits: bits}
	idA := strconv.FormatInt(int64(bitA), 10)
	bits[idA] = bitA
	bits[strconv.FormatInt(int64(bitB), 10)] = bitB
	return &a, &b
}

func Use(req *Req) {
	a, b := Build()
	a.Check(req)
	b.Check(req)
}
`
	run := func(src string, groups bool, fn string, want bool) {
		t.Helper()
		x := load(t, src)
		x.pkg.MapKeyTests = true
		x.pkg.MapFieldGroups = groups
		v, got := x.sinkArgs(fn)
		if !sameBools(got, []bool{want}) {
			t.Errorf("%s (groups %v): guarded sink args = %v, want [%v]\n%s", fn, groups, got, want, Text(v.p))
			return
		}
		if want && (len(v.f.Tests) != 1 || v.f.Tests[0].Kind != fpb.ConstTestKind_CONST_TEST_MAP_KEYS) {
			t.Errorf("%s (groups %v): tests = %v, want one CONST_TEST_MAP_KEYS", fn, groups, v.f.Tests)
		}
	}
	a, b := "(*example.com/fx.confirmA).Check", "(*example.com/fx.confirmB).Check"
	run(head, true, a, true)
	run(head, true, b, true)
	run(head, false, a, false) // one map in two fields: not known alone

	// a way out through any field or alias of the group: no test on either field
	for name, extra := range map[string]string{
		"param key other field":  "func (c *confirmB) Add(k string) { c.bits[k] = 1 }\n",
		"map leaves other field": "func (c *confirmB) Map() map[string]int16 { return c.bits }\n",
		"other field swapped":    "func (c *confirmB) Set(m map[string]int16) { c.bits = m }\n",
		"stored in global":       "var all map[string]int16\nfunc Keep() { _, b := Build(); all = b.bits }\n",
		"exported field joins":   "type Pub struct{ Bits map[string]int16 }\nfunc Build2() (*confirmA, *Pub) {\n\tm := make(map[string]int16)\n\treturn &confirmA{bits: m}, &Pub{Bits: m}\n}\n",
		"third field bad key":    "type confirmC struct{ bits map[string]int16 }\nfunc Build3(k string) (*confirmB, *confirmC) {\n\tm := make(map[string]int16)\n\tc := &confirmC{bits: m}\n\tc.bits[k] = 1\n\treturn &confirmB{bits: m}, c\n}\n",
		"map to a call":          "func use(m map[string]int16) {}\nfunc Build4() *confirmB {\n\tm := make(map[string]int16)\n\tuse(m)\n\treturn &confirmB{bits: m}\n}\n",
		"twin of a member":       "type twinB confirmB\nfunc Build5(k string) *twinB {\n\tm := make(map[string]int16)\n\tm[k] = 1\n\treturn &twinB{bits: m}\n}\nfunc Build6() (*confirmA, *twinB) {\n\tm := make(map[string]int16)\n\treturn &confirmA{bits: m}, &twinB{bits: m}\n}\n",
	} {
		t.Run(name, func(t *testing.T) {
			run(head+extra, true, a, false)
			run(head+extra, true, b, false)
		})
	}
}

// A twin type shares the field objects of the struct it is made from, and
// its field is the same place: a map stored through the twin is in the set.
func TestMapFieldTwinCache(t *testing.T) {
	const src = `package fx

type Req struct{ X string }

func sink(s string) {}

type checker struct{ bits map[string]int }

type twin checker

func newChecker() *checker { return &checker{bits: map[string]int{"a": 1}} }

func newTwin(m map[string]int) *twin { return &twin{bits: m} }

func (c *checker) Check(req *Req) {
	if _, ok := c.bits[req.X]; ok {
		sink(req.X)
	}
}

func (w *twin) Check(req *Req) {
	if _, ok := w.bits[req.X]; ok {
		sink(req.X)
	}
}

func Use(req *Req, m map[string]int) {
	newChecker().Check(req)
	newTwin(m).Check(req)
}
`
	for _, groups := range []bool{false, true} {
		x := load(t, src)
		x.pkg.MapKeyTests = true
		x.pkg.MapFieldGroups = groups
		// the checker first: its field is the same place as the twin's
		if v, got := x.sinkArgs("(*example.com/fx.checker).Check"); !sameBools(got, []bool{false}) {
			t.Errorf("groups %v: checker guarded sink args = %v, want [false]\n%s", groups, got, Text(v.p))
		}
		if v, got := x.sinkArgs("(*example.com/fx.twin).Check"); !sameBools(got, []bool{false}) {
			t.Errorf("groups %v: twin guarded sink args = %v, want [false]\n%s", groups, got, Text(v.p))
		}
	}
}

// loadTwo loads a module example.com/fx with package fx (the code checked)
// and package q (code outside it).
func loadTwo(t *testing.T, fx, q string) *fixture {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"go.mod": "module example.com/fx\n\ngo 1.22\n",
		"fx.go":  fx,
		"q/q.go": q,
	} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ld, err := loader.Load(dir, "./...", false, true, false, nil)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	return &fixture{t: t, ld: ld, pkg: NewPackage("example.com/fx", "test")}
}

// Code in another package moves a value between types with the same
// struct: through an exported twin, an unnamed struct value, an exported
// alias of a pointer type, or a generic conversion. The field of every such
// type is one place.
func TestMapFieldTwinClass(t *testing.T) {
	const fx = `package fx

type Req struct{ X string }

func sink(s string) {}

type Box struct{ bits map[string]int }

type box Box

func NewBox() box { return box{bits: map[string]int{"a": 1}} }

func (b *Box) Add(k string) { b.bits[k] = 1 }

func (b box) Check(req *Req) {
	if _, ok := b.bits[req.X]; ok {
		sink(req.X)
	}
}

type A struct{ bits map[string]int }

type b A

type G struct {
	bits map[string]int
	pad  int
}

func Mk() (*b, *G) {
	m := map[string]int{"x": 1}
	return &b{bits: m}, &G{bits: m}
}

func (a *A) Add(k string) { a.bits[k] = 1 }

func (g *G) Check(req *Req) {
	if _, ok := g.bits[req.X]; ok {
		sink(req.X)
	}
}

type b1 struct{ bits map[string]int }

func NewB1() b1 { return b1{bits: map[string]int{"a": 1}} }

func NewRaw(k string) struct{ bits map[string]int } {
	return struct{ bits map[string]int }{bits: map[string]int{k: 1}}
}

func Check1(b b1, req *Req) {
	if _, ok := b.bits[req.X]; ok {
		sink(req.X)
	}
}

type c1 struct{ bits map[string]int }

type c2 struct{ bits map[string]int }

type PC = *c1

func NewC1() *c1 { return &c1{bits: map[string]int{"a": 1}} }

func NewC2() *c2 { return &c2{bits: map[string]int{}} }

func (c *c2) Add(k string) { c.bits[k] = 1 }

func (c *c1) Check(req *Req) {
	if _, ok := c.bits[req.X]; ok {
		sink(req.X)
	}
}

type d1 struct{ bits map[string]int }

type d2 struct{ bits map[string]int }

type shape interface{ ~struct{ bits map[string]int } }

func Conv[S, D shape](s S, _ D) D { return D(s) }

func NewD1() d1 { return d1{bits: map[string]int{"a": 1}} }

func NewD2() d2 { return d2{bits: map[string]int{}} }

func (d d2) Add(k string) { d.bits[k] = 1 }

func (d d1) Check(req *Req) {
	if _, ok := d.bits[req.X]; ok {
		sink(req.X)
	}
}

func Use(req *Req) {
	NewBox().Check(req)
	_, g := Mk()
	g.Check(req)
	Check1(NewB1(), req)
	NewC1().Check(req)
	NewD1().Check(req)
}
`
	const q = `package q

import "example.com/fx"

func Q(k string, req *fx.Req) {
	b := fx.NewBox()
	a := fx.Box(b)
	a.Add(k)
	b.Check(req)
	bp, g := fx.Mk()
	a2 := fx.A(*bp)
	a2.Add(k)
	g.Check(req)
	fx.Check1(fx.NewRaw(k), req)
	p2 := fx.NewC2()
	p2.Add(k)
	fx.PC(p2).Check(req)
	x := fx.NewD2()
	x.Add(k)
	fx.Conv(x, fx.NewD1()).Check(req)
}
`
	for _, groups := range []bool{false, true} {
		for _, order := range [][]string{
			{"(example.com/fx.box).Check", "(*example.com/fx.G).Check", "example.com/fx.Check1", "(*example.com/fx.c1).Check", "(example.com/fx.d1).Check"},
			{"(example.com/fx.d1).Check", "(*example.com/fx.c1).Check", "example.com/fx.Check1", "(*example.com/fx.G).Check", "(example.com/fx.box).Check"},
		} {
			x := loadTwo(t, fx, q)
			x.pkg.MapKeyTests = true
			x.pkg.MapFieldGroups = groups
			for _, fn := range order {
				if v, got := x.sinkArgs(fn); !sameBools(got, []bool{false}) {
					t.Errorf("groups %v, %s: guarded sink args = %v, want [false]\n%s", groups, fn, got, Text(v.p))
				}
			}
		}
	}
}

// Two more ways in, each alone in its package: a composite literal of a
// type parameter whose constraint allows the struct (instantiated only
// outside the package), and a conversion through unsafe.Pointer.
func TestMapFieldTypeParamAndUnsafe(t *testing.T) {
	const head = `package fx

type Req struct{ X string }

func sink(s string) {}

type e1 struct{ bits map[string]int }

func NewE1() e1 { return e1{bits: map[string]int{"a": 1}} }

func (e e1) Check(req *Req) {
	if _, ok := e.bits[req.X]; ok {
		sink(req.X)
	}
}

func Use(req *Req) { NewE1().Check(req) }
`
	const generic = "func Make[A ~struct{ bits map[string]int }](_ A, m map[string]int) A { return A{bits: m} }\n"
	const tagged = `type E1 = e1

func NewTagged(k string) struct {
	bits map[string]int ` + "`t:\"x\"`" + `
} {
	return struct {
		bits map[string]int ` + "`t:\"x\"`" + `
	}{bits: map[string]int{k: 1}}
}
`
	const unsafeSlice = `type Pub struct{ Bits map[string]int }

type pair struct {
	a Pub
	b e1
}

func Bad(k string) e1 {
	var p pair
	s := unsafe.Slice(&p.a, 2)
	s[1].Bits = map[string]int{k: 1}
	return p.b
}
`
	const unsafeConv = `type Pub struct{ Bits map[string]int }

type outer1 struct{ p Pub }

type outer2 struct{ u e1 }

func NewU(k string) e1 {
	o := &outer1{p: Pub{Bits: map[string]int{k: 1}}}
	return (*outer2)(unsafe.Pointer(o)).u
}
`
	for name, c := range map[string]struct{ fx, q string }{
		"type parameter literal": {head + generic, "fx.Make(fx.NewE1(), map[string]int{k: 1}).Check(req)"},
		"unsafe conversion":      {strings.Replace(head, "type Req", "import \"unsafe\"\n\ntype Req", 1) + unsafeConv, "fx.NewU(k).Check(req)"},
		"unsafe slice":           {strings.Replace(head, "type Req", "import \"unsafe\"\n\ntype Req", 1) + unsafeSlice, "fx.Bad(k).Check(req)"},
		"tags ignored":           {head + tagged, "fx.E1(fx.NewTagged(k)).Check(req)"},
		"assembly body":          {head + "func put(e *e1, m map[string]int)\n\nfunc NewA(k string) e1 {\n\tvar e e1\n\tput(&e, map[string]int{k: 1})\n\treturn e\n}\n", "fx.NewA(k).Check(req)"},
	} {
		q := "package q\n\nimport \"example.com/fx\"\n\nfunc Q(k string, req *fx.Req) {\n\t" + c.q + "\n}\n"
		for _, groups := range []bool{false, true} {
			x := loadTwo(t, c.fx, q)
			x.pkg.MapKeyTests = true
			x.pkg.MapFieldGroups = groups
			if v, got := x.sinkArgs("(example.com/fx.e1).Check"); !sameBools(got, []bool{false}) {
				t.Errorf("%s, groups %v: guarded sink args = %v, want [false]\n%s", name, groups, got, Text(v.p))
			}
		}
	}
	// the same package with neither: the test is stated
	x := loadTwo(t, head, "package q\n")
	x.pkg.MapKeyTests = true
	if v, got := x.sinkArgs("(example.com/fx.e1).Check"); !sameBools(got, []bool{true}) {
		t.Errorf("plain: guarded sink args = %v, want [true]\n%s", got, Text(v.p))
	}
}

// A field type written as an alias does not split the struct class: the
// answer does not depend on which field is asked about first.
func TestMapFieldAliasOrder(t *testing.T) {
	const src = `package fx

type Req struct{ X string }

func sink(s string) {}

type M = map[string]int

type a struct{ bits M }

type b struct{ bits map[string]int }

type G struct {
	bits map[string]int
	pad  int
}

func Mk() (*b, *G) {
	m := map[string]int{"x": 1}
	return &b{bits: m}, &G{bits: m}
}

func (v *a) Add() { v.bits["z"] = 1 }

func (v *a) Check(req *Req) {
	if _, ok := v.bits[req.X]; ok {
		sink(req.X)
	}
}

func (v *G) Check(req *Req) {
	if _, ok := v.bits[req.X]; ok {
		sink(req.X)
	}
}

func Use(req *Req) {
	x, g := Mk()
	g.Check(req)
	(&a{}).Check(req)
	_ = x
}
`
	fns := []string{"(*example.com/fx.a).Check", "(*example.com/fx.G).Check"}
	for _, order := range [][]int{{0, 1}, {1, 0}} {
		x := load(t, src)
		x.pkg.MapKeyTests = true
		x.pkg.MapFieldGroups = true
		for _, i := range order {
			if v, got := x.sinkArgs(fns[i]); !sameBools(got, []bool{true}) {
				t.Errorf("order %v, %s: guarded sink args = %v, want [true]\n%s", order, fns[i], got, Text(v.p))
			}
		}
	}
}
