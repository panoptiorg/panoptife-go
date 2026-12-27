package flowir

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"

	"github.com/panoptiorg/panoptife-go/internal/flow"
	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
	"github.com/panoptiorg/panoptife-go/internal/loader"
)

// fixture loads one Go file as the package example.com/fx.
type fixture struct {
	t   *testing.T
	ld  *loader.Loaded
	pkg *Package
}

func load(t *testing.T, src string) *fixture {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/fx\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fx.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	ld, err := loader.Load(dir, "./...", false, true, false, nil)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	return &fixture{t: t, ld: ld, pkg: NewPackage("example.com/fx", "test")}
}

func iidOf(fn *ssa.Function) []byte { return []byte(fn.String()) }

// fn returns the Flow IR of the function with this exact name.
func (x *fixture) fn(name string) *view {
	x.t.Helper()
	for f := range ssautil.AllFunctions(x.ld.Prog) {
		if f.String() != name || f.Blocks == nil {
			continue
		}
		res := flow.Build(f, nil, flow.Opts{FieldPaths: true, ClosureFlow: true})
		if why := x.pkg.AddFunction(f, FuncInfo{IID: iidOf(f)}, res.Sites, iidOf); why != "" {
			x.t.Fatalf("%s: %s", name, why)
		}
		ff := x.pkg.pb.Functions[len(x.pkg.pb.Functions)-1]
		return &view{t: x.t, p: x.pkg.pb, f: ff}
	}
	x.t.Fatalf("function %q not found", name)
	return nil
}

type view struct {
	t *testing.T
	p *fpb.FlowPackage
	f *fpb.FlowFunction
}

func (v *view) str(i uint32) string { return v.p.Strings[i] }

func (v *view) typeStr(n uint32) string { return v.p.Types[v.f.Nodes[n].Type] }

func (v *view) content(c *fpb.Content) string {
	switch x := c.GetC().(type) {
	case *fpb.Content_Field:
		f := v.p.Fields[x.Field]
		return v.p.Types[f.OwnerType][strings.LastIndex(v.p.Types[f.OwnerType], ".")+1:] + "." + f.Name
	case *fpb.Content_Element:
		return "element"
	case *fpb.Content_MapValue:
		return "map_value"
	case *fpb.Content_MapValueAt:
		return "map_value_at:" + v.p.Consts[x.MapValueAt]
	case *fpb.Content_MapKey:
		return "map_key"
	case *fpb.Content_Deref:
		return "deref"
	case *fpb.Content_Capture:
		return "capture"
	}
	return ""
}

// steps are the steps of one op whose content is named (any content when "").
func (v *view) steps(op fpb.Op, content string) []*fpb.Step {
	var out []*fpb.Step
	for _, s := range v.f.Steps {
		if s.Op == op && (content == "" || v.content(s.Content) == content) {
			out = append(out, s)
		}
	}
	return out
}

func (v *view) one(op fpb.Op, content string) *fpb.Step {
	v.t.Helper()
	s := v.steps(op, content)
	if len(s) != 1 {
		v.t.Fatalf("want one %s %q step, have %d\n%s", op, content, len(s), Text(v.p))
	}
	return s[0]
}

func (v *view) param(i uint32) uint32 {
	for id, n := range v.f.Nodes {
		if n.Kind == fpb.NodeKind_NODE_PARAM && n.Index == i {
			return uint32(id)
		}
	}
	v.t.Fatalf("no param %d", i)
	return 0
}

// reads reports whether node n is node from or a plain copy of it.
func (v *view) reads(n, from uint32) bool {
	if n == from {
		return true
	}
	for _, s := range v.f.Steps {
		if s.Op == fpb.Op_OP_COPY && s.To == n && s.Guard == nil && s.Clear == nil && v.reads(s.From, from) {
			return true
		}
	}
	return false
}

func TestTypesAndResultComponents(t *testing.T) {
	x := load(t, `package fx

import "context"

func two() (string, error) { return "", nil }
func use(string)           {}
func chk(error)            {}

type T struct{ f string }

func F() {
	v, err := two()
	use(v)
	chk(err)
}

func G(ctx context.Context, b []byte, m map[string]int, p *T, n int, ok bool, f func(), i any, e error, s string, ps *string) {}
`)
	f := x.fn("example.com/fx.F")
	if len(f.f.Sites) != 3 {
		t.Fatalf("want 3 sites, have %d", len(f.f.Sites))
	}
	two := f.f.Sites[0]
	if len(two.Results) != 2 {
		t.Fatalf("two() must have two result nodes, has %d", len(two.Results))
	}
	for j, want := range []struct {
		class fpb.TypeClass
		typ   string
	}{{fpb.TypeClass_TYPE_STRING, "string"}, {fpb.TypeClass_TYPE_ERROR, "error"}} {
		n := f.f.Nodes[two.Results[j]]
		if n.Kind != fpb.NodeKind_NODE_RESULT || n.Index != uint32(j) || n.Site != 0 {
			t.Errorf("result %d: node %+v", j, n)
		}
		if n.TypeClass != want.class || f.typeStr(two.Results[j]) != want.typ {
			t.Errorf("result %d: class %v type %q, want %v %q", j, n.TypeClass, f.typeStr(two.Results[j]), want.class, want.typ)
		}
	}
	// each argument reads the result node of its own component
	if f.f.Sites[1].Args[0] != two.Results[0] || f.f.Sites[2].Args[0] != two.Results[1] {
		t.Errorf("use(v) and chk(err) must read result 0 and result 1: %v %v, results %v", f.f.Sites[1].Args, f.f.Sites[2].Args, two.Results)
	}

	g := x.fn("example.com/fx.G")
	want := []fpb.TypeClass{
		fpb.TypeClass_TYPE_CONTEXT, fpb.TypeClass_TYPE_BYTES, fpb.TypeClass_TYPE_MAP, fpb.TypeClass_TYPE_STRUCT_POINTER,
		fpb.TypeClass_TYPE_NUMBER, fpb.TypeClass_TYPE_BOOL, fpb.TypeClass_TYPE_FUNCTION, fpb.TypeClass_TYPE_INTERFACE,
		fpb.TypeClass_TYPE_ERROR, fpb.TypeClass_TYPE_STRING, fpb.TypeClass_TYPE_POINTER,
	}
	for i, w := range want {
		if got := g.f.Nodes[g.param(uint32(i))].TypeClass; got != w {
			t.Errorf("param %d: class %v, want %v", i, got, w)
		}
	}
}

func TestStoreLoadWithFieldContent(t *testing.T) {
	x := load(t, `package fx

type T struct{ f, g string }

func F(p *T, v string) string {
	p.f = v
	return p.g
}
`)
	f := x.fn("example.com/fx.F")
	st := f.one(fpb.Op_OP_STORE, "T.f")
	ld := f.one(fpb.Op_OP_LOAD, "T.g")
	if st.To != f.param(0) || ld.From != f.param(0) {
		t.Errorf("store goes to %d and load comes from %d, both must be the object p (node %d)", st.To, ld.From, f.param(0))
	}
	if st.From != f.param(1) {
		t.Errorf("stored value is node %d, want v (node %d)", st.From, f.param(1))
	}
	if st.Clear != nil || len(f.steps(fpb.Op_OP_COPY, "")) > 1 {
		t.Errorf("a write through a parameter is a weak update")
	}
	if len(v2(f, fpb.NodeKind_NODE_RETURN)) != 1 {
		t.Errorf("want one return node")
	}
}

func v2(f *view, k fpb.NodeKind) []uint32 {
	var out []uint32
	for i, n := range f.f.Nodes {
		if n.Kind == k {
			out = append(out, uint32(i))
		}
	}
	return out
}

// p := &s; q := p; q.f = v; use(p.f): both pointers are the one object, so
// the load reads what the store wrote.
// A struct with two names is one struct: the type of a variable and the owner of
// a field have the name of the declaration.
func TestATypeAliasIsTheTypeItself(t *testing.T) {
	x := load(t, `package fx

type T struct{ A string }
type Alias = T
type Handle = *Alias

func Read(v *Alias) string  { return v.A }
func Make(s string) Alias   { return T{A: s} }
func Write(h Handle, s string) { h.A = s }
`)
	read, write := x.fn("example.com/fx.Read"), x.fn("example.com/fx.Write")
	for name, got := range map[string]string{
		"the parameter behind a pointer": read.typeStr(read.param(0)),
		"the alias of a pointer":         write.typeStr(write.param(0)),
	} {
		if got != "*example.com/fx.T" {
			t.Errorf("%s has the type %q", name, got)
		}
	}
	var owners []string
	for _, f := range x.pkg.pb.Fields {
		owners = append(owners, x.pkg.pb.Types[f.OwnerType]+"."+f.Name)
	}
	if want := []string{"example.com/fx.T.A"}; !slices.Equal(owners, want) {
		t.Errorf("the fields %q, want %q", owners, want)
	}
}

func TestAliasChainIsOneObject(t *testing.T) {
	x := load(t, `package fx

type T struct{ f string }

func F(v string) string {
	var s T
	p := &s
	q := p
	q.f = v
	return p.f
}
`)
	f := x.fn("example.com/fx.F")
	st := f.one(fpb.Op_OP_STORE, "T.f")
	ld := f.one(fpb.Op_OP_LOAD, "T.f")
	if st.To != ld.From {
		t.Fatalf("the load reads node %d, the store wrote node %d\n%s", ld.From, st.To, Text(f.p))
	}
	if st.From != f.param(0) {
		t.Errorf("the stored value is not v")
	}
}

// A pointer that is chosen at a join is the same object as each candidate.
func TestSameForPointerCopies(t *testing.T) {
	x := load(t, `package fx

type T struct{ f string }

func F(a, b *T, c bool, v string) string {
	p := a
	if c {
		p = b
	}
	p.f = v
	return a.f
}
`)
	f := x.fn("example.com/fx.F")
	a, b := f.param(0), f.param(1)
	var phi uint32
	found := false
	for _, s := range f.f.Steps {
		if s.Op == fpb.Op_OP_COPY && s.From == a {
			phi, found = s.To, true
		}
	}
	if !found {
		t.Fatalf("no copy from a\n%s", Text(f.p))
	}
	has := func(x, y uint32) bool {
		for _, s := range f.f.Same {
			if (s.A == x && s.B == y) || (s.A == y && s.B == x) {
				return true
			}
		}
		return false
	}
	if !has(a, phi) || !has(b, phi) {
		t.Errorf("a, b and the joined pointer must be one object: %v", f.f.Same)
	}
	if st := f.one(fpb.Op_OP_STORE, "T.f"); st.To != phi {
		t.Errorf("the write goes to the joined pointer")
	}
}

func TestStrongUpdateClearsTheOldValue(t *testing.T) {
	x := load(t, `package fx

type T struct{ f string }

func F(v, w string) string {
	var c T
	c.f = v
	c.f = w
	return c.f
}
`)
	f := x.fn("example.com/fx.F")
	stores := f.steps(fpb.Op_OP_STORE, "T.f")
	if len(stores) != 2 {
		t.Fatalf("want 2 stores, have %d", len(stores))
	}
	if stores[0].To == stores[1].To {
		t.Fatalf("a strong update writes a new object node each time")
	}
	var clears []*fpb.Step
	for _, s := range f.f.Steps {
		if s.Clear != nil {
			clears = append(clears, s)
		}
	}
	if len(clears) != 2 {
		t.Fatalf("want 2 copies with a clear, have %d", len(clears))
	}
	// second copy: old object (first store's target) into the second target
	if clears[1].From != stores[0].To || clears[1].To != stores[1].To || f.content(clears[1].Clear) != "T.f" {
		t.Errorf("second clear copy: %+v, stores %+v %+v", clears[1], stores[0], stores[1])
	}
	if ld := f.one(fpb.Op_OP_LOAD, "T.f"); ld.From != stores[1].To {
		t.Errorf("the load must read the last object node %d, reads %d", stores[1].To, ld.From)
	}
}

func TestWeakUpdateWhenAnotherPointerExists(t *testing.T) {
	x := load(t, `package fx

type T struct{ f string }

func keep(*T) {}

func F(v, w string) string {
	c := &T{}
	keep(c)
	c.f = v
	c.f = w
	return c.f
}
`)
	f := x.fn("example.com/fx.F")
	stores := f.steps(fpb.Op_OP_STORE, "T.f")
	if len(stores) != 2 || stores[0].To != stores[1].To {
		t.Fatalf("both writes must go to the one object: %+v", stores)
	}
	for _, s := range f.f.Steps {
		if s.Clear != nil {
			t.Errorf("no clear on a weak update: %+v", s)
		}
	}
	if ld := f.one(fpb.Op_OP_LOAD, "T.f"); ld.From != stores[0].To {
		t.Errorf("the load reads the same object")
	}
}

func guardOf(t *testing.T, f *view, outcome fpb.Outcome) *fpb.Step {
	t.Helper()
	var out *fpb.Step
	for _, s := range f.f.Steps {
		if s.Guard != nil && s.Guard.Outcome == outcome {
			if out != nil {
				t.Fatalf("two guard steps with outcome %v", outcome)
			}
			out = s
		}
	}
	if out == nil {
		t.Fatalf("no guard step with outcome %v\n%s", outcome, Text(f.p))
	}
	return out
}

func TestGuardForBoolValidator(t *testing.T) {
	x := load(t, `package fx

func Valid(s string) bool { return s != "" }
func sink(string)         {}

func F(x string) {
	if Valid(x) {
		sink(x)
	}
}

func G(x string) {
	if !Valid(x) {
		return
	}
	sink(x)
}
`)
	f := x.fn("example.com/fx.F")
	g := guardOf(t, f, fpb.Outcome_OUTCOME_TRUE)
	if g.From != f.param(0) || g.Guard.Site != 0 || g.Guard.Result != 0 || g.Guard.Arg != 0 {
		t.Errorf("guard %+v from %d", g.Guard, g.From)
	}
	if got := f.f.Sites[1].Args[0]; got != g.To {
		t.Errorf("sink reads node %d, want the guarded copy %d", got, g.To)
	}
	// the check call itself reads the plain value
	if got := f.f.Sites[0].Args[0]; got != f.param(0) {
		t.Errorf("Valid reads node %d, want x", got)
	}

	h := x.fn("example.com/fx.G")
	hg := guardOf(t, h, fpb.Outcome_OUTCOME_TRUE)
	if h.f.Sites[1].Args[0] != hg.To {
		t.Errorf("after `if !Valid(x) { return }` the sink must read the TRUE-guarded copy")
	}
}

func TestGuardForErrorValidator(t *testing.T) {
	x := load(t, `package fx

func Check(s string) error { return nil }
func sink(string)          {}

func F(x string) {
	if err := Check(x); err != nil {
		return
	}
	sink(x)
}

func G(x string) {
	if err := Check(x); err != nil {
		sink(x)
	}
}

func H(x string) {
	if Check(x) == nil {
		sink(x)
	}
}
`)
	for _, c := range []struct {
		fn  string
		out fpb.Outcome
	}{
		{"F", fpb.Outcome_OUTCOME_NIL},
		{"G", fpb.Outcome_OUTCOME_NOT_NIL},
		{"H", fpb.Outcome_OUTCOME_NIL},
	} {
		f := x.fn("example.com/fx." + c.fn)
		g := guardOf(t, f, c.out)
		if g.Guard.Site != 0 || g.Guard.Result != 0 || g.Guard.Arg != 0 || g.From != f.param(0) {
			t.Errorf("%s: guard %+v", c.fn, g.Guard)
		}
		if f.f.Sites[1].Args[0] != g.To {
			t.Errorf("%s: sink must read the guarded copy", c.fn)
		}
	}
}

// The value after a check is the same value. A write through a reference
// after the check goes to the object that the value had before.
func TestGuardedReferenceIsTheSameObject(t *testing.T) {
	x := load(t, `package fx

type Store interface{ Put(string) }

func CheckStore(s Store) error           { return nil }
func CheckMap(m map[string]string) error { return nil }
func CheckSlice(l []string) error        { return nil }
func CheckText(s string) error           { return nil }

func Interface(s Store, v string) {
	if err := CheckStore(s); err != nil {
		return
	}
	s.Put(v)
}

func Map(m map[string]string, v string) {
	if err := CheckMap(m); err != nil {
		return
	}
	m["a"] = v
}

func Slice(l []string, v string) {
	if err := CheckSlice(l); err != nil {
		return
	}
	l[0] = v
}

func Text(s string) string {
	if err := CheckText(s); err != nil {
		return ""
	}
	return s
}
`)
	for _, c := range []struct {
		fn   string
		same bool
	}{{"Interface", true}, {"Map", true}, {"Slice", true}, {"Text", false}} {
		f := x.fn("example.com/fx." + c.fn)
		var copies, same int
		for _, s := range f.f.Steps {
			if s.Op != fpb.Op_OP_COPY || s.Guard == nil || s.Guard.Outcome != fpb.Outcome_OUTCOME_NIL {
				continue
			}
			copies++
			if sameObject(f, s.From, s.To) {
				same++
			}
		}
		if copies == 0 || (same > 0) != c.same {
			t.Errorf("%s: %d guarded copies, %d are the object of the original; want same = %v\n%s", c.fn, copies, same, c.same, Text(f.p))
		}
	}
}

// Valid(x.Name) then a later read of x.Name, with no write between, reads the
// validated value.
func TestGuardOnFieldArgument(t *testing.T) {
	x := load(t, `package fx

type R struct{ Name string }

func Valid(s string) bool { return s != "" }
func sink(string)         {}

func F(x *R) {
	if Valid(x.Name) {
		sink(x.Name)
	}
}

func G(x *R, v string) {
	if Valid(x.Name) {
		x.Name = v
		sink(x.Name)
	}
}
`)
	f := x.fn("example.com/fx.F")
	g := guardOf(t, f, fpb.Outcome_OUTCOME_TRUE)
	if !f.reads(f.f.Sites[1].Args[0], g.To) {
		t.Errorf("sink(x.Name) must read the guarded copy of the validated field value\n%s", Text(f.p))
	}
	if len(f.steps(fpb.Op_OP_LOAD, "R.Name")) != 1 {
		t.Errorf("the second read of x.Name is the guarded value, not a new load")
	}

	// a write to the field in between ends the sharing
	h := x.fn("example.com/fx.G")
	for _, s := range h.f.Steps {
		if s.Guard != nil && h.reads(h.f.Sites[1].Args[0], s.To) {
			t.Errorf("after a write to x.Name the sink must not read the guarded copy")
		}
	}
}

func TestConstantMapKeys(t *testing.T) {
	x := load(t, `package fx

func F(v, k string) (string, string) {
	m := map[string]string{}
	m["a"] = v
	m[k] = v
	return m["a"], m[k]
}

func R(m map[string]int) (s string, n int) {
	for k, v := range m {
		s += k
		n += v
	}
	return
}
`)
	f := x.fn("example.com/fx.F")
	at := f.steps(fpb.Op_OP_STORE, "map_value_at:a")
	if len(at) != 1 {
		t.Fatalf("want a store under the constant key, have %d", len(at))
	}
	if len(f.steps(fpb.Op_OP_LOAD, "map_value_at:a")) != 1 {
		t.Errorf("want a load under the constant key")
	}
	if len(f.steps(fpb.Op_OP_STORE, "map_value")) != 1 || len(f.steps(fpb.Op_OP_LOAD, "map_value")) != 1 {
		t.Errorf("a key that is not constant uses map_value")
	}
	if len(f.steps(fpb.Op_OP_STORE, "map_key")) != 2 {
		t.Errorf("each write stores its key as map_key")
	}
	r := x.fn("example.com/fx.R")
	if len(r.steps(fpb.Op_OP_LOAD, "map_key")) != 1 || len(r.steps(fpb.Op_OP_LOAD, "map_value")) != 1 {
		t.Errorf("range over a map loads the key and the value\n%s", Text(r.p))
	}
}

func TestRangeOverSliceLoadsElement(t *testing.T) {
	x := load(t, `package fx

func F(s []string) (string, int) {
	var last string
	var idx int
	for i, v := range s {
		last, idx = v, i
	}
	return last, idx
}
`)
	f := x.fn("example.com/fx.F")
	if len(f.steps(fpb.Op_OP_LOAD, "element")) != 1 {
		t.Errorf("want one element load\n%s", Text(f.p))
	}
}

func TestClosureCaptureAndCallThroughValue(t *testing.T) {
	x := load(t, `package fx

func F(s string) string {
	f := func(a string) string { return a + s }
	return f("x")
}
`)
	f := x.fn("example.com/fx.F")
	var ref uint32 = ^uint32(0)
	for i, n := range f.f.Nodes {
		if n.Kind == fpb.NodeKind_NODE_FUNC_REF {
			ref = uint32(i)
			if n.Func != IID(iidOf(x.funcNamed("example.com/fx.F$1"))) {
				t.Errorf("func ref names %q", n.Func)
			}
		}
	}
	if ref == ^uint32(0) {
		t.Fatalf("no function reference\n%s", Text(f.p))
	}
	st := f.one(fpb.Op_OP_STORE, "capture")
	if st.To != ref || st.Content.GetCapture() != 0 {
		t.Errorf("capture 0 must be stored into the closure node: %+v", st)
	}
	call := f.f.Sites[0]
	if call.Dispatch != fpb.Dispatch_DISPATCH_FUNC_VALUE || call.FuncValue != ref {
		t.Errorf("the call goes through the value: %+v", call)
	}
	c := x.fn("example.com/fx.F$1")
	// declared parameter first, then the captured variable
	if c.f.Nodes[c.param(0)].Kind != fpb.NodeKind_NODE_PARAM || c.param(1) <= c.param(0) {
		t.Errorf("params of the closure: %v", c.f.Nodes)
	}
	if c.typeStr(c.param(1)) != "*string" {
		t.Errorf("captured variable: %q", c.typeStr(c.param(1)))
	}
}

func (x *fixture) funcNamed(name string) *ssa.Function {
	for f := range ssautil.AllFunctions(x.ld.Prog) {
		if f.String() == name {
			return f
		}
	}
	x.t.Fatalf("no function %s", name)
	return nil
}

func TestBoundMethodValueIsClosureOverReceiver(t *testing.T) {
	x := load(t, `package fx

type T struct{ s string }

func (t *T) M() string { return t.s }

func F(t *T) string {
	f := t.M
	return f()
}
`)
	f := x.fn("example.com/fx.F")
	st := f.one(fpb.Op_OP_STORE, "capture")
	if f.f.Nodes[st.To].Kind != fpb.NodeKind_NODE_FUNC_REF || st.From != f.param(0) {
		t.Errorf("the receiver is captured by the bound value: %+v", st)
	}
	if f.f.Sites[0].Dispatch != fpb.Dispatch_DISPATCH_FUNC_VALUE {
		t.Errorf("call through a value")
	}
}

func TestGlobalVariable(t *testing.T) {
	x := load(t, `package fx

var G string

func F() string {
	G = "x"
	return G
}
`)
	f := x.fn("example.com/fx.F")
	var g uint32 = ^uint32(0)
	for i, n := range f.f.Nodes {
		if n.Kind == fpb.NodeKind_NODE_GLOBAL {
			g = uint32(i)
			if n.Symbol != "example.com/fx.G" {
				t.Errorf("symbol %q", n.Symbol)
			}
		}
	}
	if g == ^uint32(0) {
		t.Fatalf("no global node")
	}
	if st := f.one(fpb.Op_OP_STORE, "deref"); st.To != g {
		t.Errorf("the write goes to the global")
	}
	if ld := f.one(fpb.Op_OP_LOAD, "deref"); ld.From != g {
		t.Errorf("the read comes from the global")
	}
	var c *fpb.Node
	for _, n := range f.f.Nodes {
		if n.Kind == fpb.NodeKind_NODE_CONST {
			c = n
		}
	}
	if c == nil || f.p.Consts[c.ConstText] != "x" {
		t.Errorf("the constant node holds its text")
	}
}

func TestOperatorsAndBuiltins(t *testing.T) {
	x := load(t, `package fx

func F(s string, b []byte, n int, xs []string, ys []string) (string, []byte, int, bool, int, []string) {
	c := s + "x"
	bs := []byte(s)
	back := string(b)
	l := len(s)
	eq := s == c
	sum := n + 1
	xs = append(xs, s)
	copy(ys, xs)
	_ = back
	return c, bs, l, eq, sum, xs
}
`)
	f := x.fn("example.com/fx.F")
	has := map[fpb.DeriveHow]int{}
	for _, s := range f.steps(fpb.Op_OP_DERIVE, "") {
		has[s.How]++
	}
	for _, h := range []fpb.DeriveHow{fpb.DeriveHow_DERIVE_CONCAT, fpb.DeriveHow_DERIVE_CONVERT, fpb.DeriveHow_DERIVE_LEN, fpb.DeriveHow_DERIVE_COMPARE, fpb.DeriveHow_DERIVE_ARITH} {
		if has[h] == 0 {
			t.Errorf("no %v step", h)
		}
	}
	// append(xs, s): a copy of xs and an element store of s; copy(ys, xs): element load and store
	if len(f.steps(fpb.Op_OP_STORE, "element")) < 2 || len(f.steps(fpb.Op_OP_LOAD, "element")) < 1 {
		t.Errorf("append and copy state element steps\n%s", Text(f.p))
	}
	if len(f.f.Sites) != 0 {
		t.Errorf("len, append and copy are steps, not sites: %d sites", len(f.f.Sites))
	}
}

func TestFunctionWithoutBodyIsNone(t *testing.T) {
	x := load(t, `package fx

func ext(s string) string

func F() string { return ext("a") }
`)
	var fn *ssa.Function
	for f := range ssautil.AllFunctions(x.ld.Prog) {
		if f.String() == "example.com/fx.ext" {
			fn = f
		}
	}
	if fn == nil {
		t.Skip("function without body not built")
	}
	why := x.pkg.AddFunction(fn, FuncInfo{IID: []byte("ext")}, nil, iidOf)
	last := x.pkg.pb.Functions[len(x.pkg.pb.Functions)-1]
	if why == "" || last.Body != fpb.BodyState_BODY_NONE || len(last.Nodes) != 0 {
		t.Errorf("a function without a body is BODY_NONE with no nodes: %q %+v", why, last)
	}
}

func TestDeterministic(t *testing.T) {
	src := `package fx

type T struct{ f string }

func Valid(s string) bool { return s != "" }

func F(a, b *T, c bool, v string) string {
	var s T
	s.f = v
	p := a
	if c {
		p = b
	}
	if Valid(v) {
		p.f = v
	}
	m := map[string]string{"k": v}
	return s.f + a.f + m["k"]
}
`
	var first []byte
	for i := 0; i < 3; i++ {
		x := load(t, src)
		x.fn("example.com/fx.F")
		b, err := x.pkg.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		if first == nil {
			first = b
		} else if !bytes.Equal(first, b) {
			t.Fatalf("run %d differs", i)
		}
	}
}

func TestConstantThatIsNotUTF8StillMarshals(t *testing.T) {
	x := load(t, "package fx\n\nfunc F() string { return \"\\xff\\x00\" }\n")
	f := x.fn("example.com/fx.F")
	if _, err := x.pkg.Marshal(); err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, n := range f.f.Nodes {
		if n.Kind == fpb.NodeKind_NODE_CONST && f.p.Consts[n.ConstText] != `"\xff\x00"` {
			t.Errorf("const text %q", f.p.Consts[n.ConstText])
		}
	}
}
