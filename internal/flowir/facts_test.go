package flowir

import (
	"go/types"
	"strings"
	"testing"

	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"

	"github.com/panoptiorg/panoptife-go/internal/flow"
	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// fnWith is fixture.fn with the caller-given identity and call facts.
func (x *fixture) fnWith(name string, info FuncInfo) *view {
	x.t.Helper()
	for f := range ssautil.AllFunctions(x.ld.Prog) {
		if f.String() != name || f.Blocks == nil {
			continue
		}
		res := flow.Build(f, nil, flow.Opts{FieldPaths: true, ClosureFlow: true})
		if info.IID == nil {
			info.IID = iidOf(f)
		}
		if why := x.pkg.AddFunction(f, info, res.Sites, iidOf); why != "" {
			x.t.Fatalf("%s: %s", name, why)
		}
		x.pkg.Resolve(x.pkg)
		ff := x.pkg.pb.Functions[len(x.pkg.pb.Functions)-1]
		return &view{t: x.t, p: x.pkg.pb, f: ff}
	}
	x.t.Fatalf("function %q not found", name)
	return nil
}

func TestFunctionIdentity(t *testing.T) {
	x := load(t, `package fx

func F() {}
`)
	f := x.fnWith("example.com/fx.F", FuncInfo{Symbol: "example.com/fx.F", File: "fx.go", Line: 3})
	if f.str(f.f.Symbol) != "example.com/fx.F" || f.str(f.f.File) != "fx.go" || f.f.Line != 3 {
		t.Errorf("identity = %q %q %d", f.str(f.f.Symbol), f.str(f.f.File), f.f.Line)
	}
	if !hasFact(x.pkg, fpb.FactKind_FACT_FUNCTIONS) {
		t.Error("the manifest must list FACT_FUNCTIONS")
	}
}

func hasFact(p *Package, k fpb.FactKind) bool {
	for _, f := range p.pb.Manifest.Facts {
		if f == k {
			return true
		}
	}
	return false
}

// storesInto are the STORE steps with content deref whose target is node n.
func (v *view) storesInto(n uint32) []*fpb.Step {
	var out []*fpb.Step
	for _, s := range v.steps(fpb.Op_OP_STORE, "deref") {
		if s.To == n {
			out = append(out, s)
		}
	}
	return out
}

// noStoreClear fails when a STORE step of f has a clear: a store cannot apply
// it, because the stores of one cell have no order.
func noStoreClear(t *testing.T, name string, f *view) {
	t.Helper()
	for _, s := range f.f.Steps {
		if s.Op == fpb.Op_OP_STORE && s.Clear != nil {
			t.Errorf("%s: a STORE must not carry a clear: %+v", name, s)
		}
	}
}

// A write of a whole pointee with no read of it after it in the same block is
// a weak update: a STORE without clear, and no version.
func TestWholePointeeWriteWithoutALaterReadIsWeak(t *testing.T) {
	x := load(t, `package fx

func Param(p *string, v string) { *p = v }

func Captured(v string) string {
	x := "old"
	set := func(s string) { x = s }
	set(v)
	return x
}
`)
	var p *view
	for _, name := range []string{"example.com/fx.Param", "example.com/fx.Captured$1", "example.com/fx.Captured"} {
		f := x.fn(name)
		if p == nil {
			p = f
		}
		noStoreClear(t, name, f)
		for _, s := range f.f.Steps {
			if s.Op == fpb.Op_OP_COPY && s.Clear != nil {
				t.Errorf("%s: no read follows the write, so there is no version: %+v", name, s)
			}
		}
	}
	if st := p.one(fpb.Op_OP_STORE, "deref"); st.To != p.param(0) {
		t.Errorf("the write must go to the cell itself, node %d: %+v\n%s", p.param(0), st, Text(p.p))
	}
}

// FALSE twin: the cell is overwritten and then read in one function. The read
// sees a new version of the cell, which holds the last value and none of the
// old data.
func TestOverwriteThenReadSeesOnlyTheNewValue(t *testing.T) {
	x := load(t, `package fx

func Over(p *string, v string) string {
	*p = v
	*p = "c"
	return *p
}
`)
	f := x.fn("example.com/fx.Over")
	noStoreClear(t, "Over", f)
	ld := f.one(fpb.Op_OP_LOAD, "deref")
	ver := ld.From
	if ver == f.param(0) {
		t.Fatalf("the read must see a version of the cell, not the cell\n%s", Text(f.p))
	}
	var cp *fpb.Step
	for _, s := range f.f.Steps {
		if s.Op == fpb.Op_OP_COPY && s.To == ver {
			cp = s
		}
	}
	if cp == nil || cp.From != f.param(0) || cp.Clear == nil || f.content(cp.Clear) != "deref" {
		t.Fatalf("the version must be a copy of the cell that clears deref: %+v\n%s", cp, Text(f.p))
	}
	in := f.storesInto(ver)
	if len(in) != 1 || f.f.Nodes[in[0].From].Kind != fpb.NodeKind_NODE_CONST {
		t.Errorf("the version holds the last value only: %+v\n%s", in, Text(f.p))
	}
	// the cell itself gets both writes: other holders of it see them
	if got := len(f.storesInto(f.param(0))); got != 2 {
		t.Errorf("the cell gets %d writes, want 2", got)
	}
}

// TRUE twin: a call sits between the write and the read, and it can write the
// cell, so the read sees the cell and no version.
func TestCallBetweenWriteAndReadKeepsTheOldData(t *testing.T) {
	x := load(t, `package fx

func other()

func Call(p *string, v string) string {
	*p = v
	other()
	return *p
}
`)
	f := x.fn("example.com/fx.Call")
	noStoreClear(t, "Call", f)
	if ld := f.one(fpb.Op_OP_LOAD, "deref"); ld.From != f.param(0) {
		t.Errorf("the read must see the cell itself: %+v\n%s", ld, Text(f.p))
	}
	for _, s := range f.f.Steps {
		if s.Op == fpb.Op_OP_COPY && s.Clear != nil {
			t.Errorf("no version may clear: %+v", s)
		}
	}
}

// A store through another pointer can write the cell too (the two pointers can
// be equal), and so can a store of a field. A read in another block follows
// the branch and cannot be ordered after the write.
func TestWhatEndsTheOrderOfAWrite(t *testing.T) {
	x := load(t, `package fx

type T struct{ f string }

func Alias(p, q *string, v string) string {
	*p = v
	*q = "c"
	return *p
}

func Field(p *string, t *T, v string) string {
	*p = v
	t.f = "c"
	return *p
}

func Branch(p *string, c bool, v string) string {
	*p = v
	if c {
		return *p
	}
	return ""
}
`)
	for _, name := range []string{"Alias", "Field", "Branch"} {
		f := x.fn("example.com/fx." + name)
		noStoreClear(t, name, f)
		if ld := f.one(fpb.Op_OP_LOAD, "deref"); ld.From != f.param(0) {
			t.Errorf("%s: the read must see the cell itself: %+v\n%s", name, ld, Text(f.p))
		}
	}
}

func TestPartWriteDoesNotClear(t *testing.T) {
	x := load(t, `package fx

type T struct{ f, g string }

var global string

func Field(p *T, v string)         { p.f = v }
func Elem(p *[]string, v string)   { (*p)[0] = v }
func Whole(p *T, q T)              { *p = q }
func Package(v string)             { global = v }
func Either(a, b *string, c bool, v string) string {
	p := a
	if c {
		p = b
	}
	*p = v
	return *p
}
`)
	for _, name := range []string{"Field", "Elem", "Whole", "Either", "Package"} {
		f := x.fn("example.com/fx." + name)
		for _, s := range f.f.Steps {
			if s.Clear != nil {
				t.Errorf("%s: a write of a part, or through a pointer that names more than one cell, must not clear: %+v", name, s)
			}
		}
	}
}

func TestPromotedMethodWritesBackToTheEmbeddedField(t *testing.T) {
	x := load(t, `package fx

type base struct{ name string }

func (b *base) Set(s string) { b.name = s }
func (b *base) Get() string  { return b.name }

type outer struct {
	base
	title string
}

func F(v string) string {
	o := &outer{title: "t"}
	o.Set(v)
	return o.Get()
}
`)
	f := x.fn("example.com/fx.F")
	set, get := f.f.Sites[0], f.f.Sites[1]
	recv := set.Args[0]
	if get.Args[0] != recv {
		t.Errorf("Set and Get must get the one embedded object: nodes %d and %d", recv, get.Args[0])
	}
	var loadTo, storeFrom *fpb.Step
	for _, s := range f.f.Steps {
		switch {
		case s.Op == fpb.Op_OP_LOAD && s.To == recv && f.content(s.Content) == "outer.base":
			loadTo = s
		case s.Op == fpb.Op_OP_STORE && s.From == recv && f.content(s.Content) == "outer.base":
			storeFrom = s
		}
	}
	if loadTo == nil || storeFrom == nil {
		t.Fatalf("the embedded object must be loaded from the outer object and stored back to it\n%s", Text(f.p))
	}
	if loadTo.From != storeFrom.To {
		t.Errorf("load from %d, store back to %d: one outer object", loadTo.From, storeFrom.To)
	}
}

func TestAddressOfFieldWritesBackToThatField(t *testing.T) {
	x := load(t, `package fx

type T struct{ f, g string }

func put(p *string, v string) { *p = v }

func F(v string) T {
	var o T
	put(&o.f, v)
	return o
}
`)
	f := x.fn("example.com/fx.F")
	cell := f.f.Sites[0].Args[0]
	var read, write *fpb.Step
	for _, s := range f.f.Steps {
		switch {
		case s.Op == fpb.Op_OP_STORE && s.To == cell && f.content(s.Content) == "deref":
			read = s
		case s.Op == fpb.Op_OP_LOAD && s.From == cell && f.content(s.Content) == "deref":
			write = s
		}
	}
	if read == nil || write == nil {
		t.Fatalf("the address is a cell that holds the field and gives it back\n%s", Text(f.p))
	}
	for _, s := range f.f.Steps {
		if s.Op == fpb.Op_OP_STORE && f.content(s.Content) == "T.g" {
			t.Errorf("a write through &o.f must not reach o.g: %+v", s)
		}
	}
	back := 0
	for _, s := range f.f.Steps {
		if s.Op == fpb.Op_OP_STORE && f.content(s.Content) == "T.f" && s.From == write.To {
			back++
		}
	}
	if back != 1 {
		t.Errorf("want one store back to T.f of the value read from the cell, have %d\n%s", back, Text(f.p))
	}
}

// The loop asks for the address before the block that takes it is read, and so
// does the end of an if with an else.
func TestAddressTakenInALaterBlock(t *testing.T) {
	x := load(t, `package fx

type T struct {
	n int
	f string
}

type Two struct{ a, b T }

func Best(items []T) string {
	var best *T
	for i := range items {
		if best == nil || items[i].n > best.n {
			best = &items[i]
		}
	}
	return best.f
}

func Either(x *Two, first bool) string {
	var p *T
	if first {
		p = &x.a
	} else {
		p = &x.b
	}
	return p.f
}
`)
	for name, want := range map[string]int{"Best": 1, "Either": 2} {
		f := x.fn("example.com/fx." + name)
		// the reads of f that get their object from the parameter
		seen := map[uint32]bool{0: true}
		objects := map[string]bool{}
		for again := true; again; {
			again = false
			for _, s := range f.f.Steps {
				if seen[s.From] && !seen[s.To] {
					seen[s.To], again = true, true
				}
			}
		}
		for _, s := range f.f.Steps {
			if c := f.content(s.Content); s.Op == fpb.Op_OP_LOAD && s.From == 0 && c != "T.f" {
				objects[c] = true
			}
		}
		result := false
		for n := range seen {
			result = result || f.f.Nodes[n].Kind == fpb.NodeKind_NODE_RETURN
		}
		if !result || len(objects) != want {
			t.Errorf("%s: result %v, objects %v\n%s", name, result, objects, Text(f.p))
		}
	}
}

func TestStructValueAndStructPointerAreTwoClasses(t *testing.T) {
	x := load(t, `package fx

type T struct{ f string }

func Copy(p *T) T {
	v := *p
	q := p
	_ = q
	return v
}

func Ptr(p *T) *T { return p }
`)
	c := x.fn("example.com/fx.Copy")
	if got := c.f.Nodes[c.param(0)].TypeClass; got != fpb.TypeClass_TYPE_STRUCT_POINTER {
		t.Errorf("a pointer to a struct: class %v", got)
	}
	var copyOf *fpb.Step
	for _, s := range c.f.Steps {
		if s.Op == fpb.Op_OP_COPY && s.From == c.param(0) {
			copyOf = s
		}
	}
	if copyOf == nil {
		t.Fatalf("the value copy of a struct is a COPY step from the pointer\n%s", Text(c.p))
	}
	if got := c.f.Nodes[copyOf.To].TypeClass; got != fpb.TypeClass_TYPE_STRUCT {
		t.Errorf("a struct value: class %v", got)
	}
	if len(c.f.Same) != 0 {
		t.Errorf("q := p is one node, and no pointer copy needs a Same: %+v", c.f.Same)
	}
	// a pointer copy through a phi or a conversion keeps the one object
	p := x.fn("example.com/fx.Ptr")
	if got := p.f.Nodes[p.param(0)].TypeClass; got != fpb.TypeClass_TYPE_STRUCT_POINTER {
		t.Errorf("a pointer to a struct as a parameter: class %v", got)
	}
	if !hasFact(x.pkg, fpb.FactKind_FACT_STRUCT_POINTERS) {
		t.Error("the manifest must list FACT_STRUCT_POINTERS")
	}
}

func TestFunctionWithEqualContentIsEmittedOnce(t *testing.T) {
	x := load(t, `package fx

func F(s string) string { return s }
func G(s string) string { return s + "x" }
`)
	x.fn("example.com/fx.F")
	x.fn("example.com/fx.F")
	if len(x.pkg.pb.Functions) != 1 {
		t.Fatalf("the same iid and the same content must appear once, have %d functions", len(x.pkg.pb.Functions))
	}
	if x.pkg.Duplicates != 1 || x.pkg.Conflicts != 0 {
		t.Errorf("duplicates %d conflicts %d, want 1 and 0", x.pkg.Duplicates, x.pkg.Conflicts)
	}
	// another body under the same iid: the first one stays, and it is counted
	gfn := f2(x, "example.com/fx.G")
	res := flow.Build(gfn, nil, flow.Opts{FieldPaths: true})
	x.pkg.AddFunction(gfn, FuncInfo{IID: iidOf(f2(x, "example.com/fx.F")), Symbol: "example.com/fx.G"}, res.Sites, iidOf)
	if len(x.pkg.pb.Functions) != 1 || x.pkg.Conflicts != 1 {
		t.Errorf("functions %d conflicts %d, want 1 and 1", len(x.pkg.pb.Functions), x.pkg.Conflicts)
	}
	if got := strings.Join(x.pkg.ConflictSymbols, ","); got != "example.com/fx.G" {
		t.Errorf("conflict symbols %q, want the dropped function example.com/fx.G", got)
	}
}

func f2(x *fixture, name string) *ssa.Function {
	for fn := range ssautil.AllFunctions(x.ld.Prog) {
		if fn.String() == name {
			return fn
		}
	}
	x.t.Fatalf("no %s", name)
	return nil
}

func TestBlockThatCannotRunGivesNoSteps(t *testing.T) {
	x := load(t, `package fx

const off = false
const on = true

func cfg() bool { return true }
func use(string) {}

func Off(v string) string {
	r := ""
	if off {
		use(v)
		r = v
	}
	return r
}

func On(v string) string {
	r := "a"
	if on {
		r = v
	} else {
		use(v)
	}
	return r
}

func Config(v string) string {
	r := "a"
	if cfg() {
		use(v)
		r = v
	}
	return r
}
`)
	off := x.fn("example.com/fx.Off")
	if len(off.f.Sites) != 0 {
		t.Errorf("Off: the call in the dead block gives no site: %d sites", len(off.f.Sites))
	}
	for _, s := range off.f.Steps {
		if s.From == off.param(0) {
			t.Errorf("Off: nothing reads v: %+v", s)
		}
	}
	on := x.fn("example.com/fx.On")
	if len(on.f.Sites) != 0 {
		t.Errorf("On: the else branch cannot run, so it gives no site: %d sites", len(on.f.Sites))
	}
	reads := 0
	for _, s := range on.f.Steps {
		if s.From == on.param(0) {
			reads++
		}
	}
	for _, s := range on.f.Steps {
		if s.To != on.param(0) && s.Op == fpb.Op_OP_COPY && on.f.Nodes[s.From].Kind == fpb.NodeKind_NODE_CONST {
			t.Errorf("On: the constant that the untaken edge brings must not reach the result: %+v", s)
		}
	}
	if reads == 0 {
		t.Errorf("On: v is read in the live branch")
	}
	cfg := x.fn("example.com/fx.Config")
	if len(cfg.f.Sites) != 2 {
		t.Errorf("Config: a condition from a call is not a constant: want 2 sites, have %d", len(cfg.f.Sites))
	}
	if x.pkg.DeadBlocks != 2 {
		t.Errorf("dead blocks counted: %d, want 2", x.pkg.DeadBlocks)
	}
}

// scopeOutside gives the named interfaces of every loaded package except the
// fixture package.
func (x *fixture) outsideInterfaces() []*types.Named {
	var out []*types.Named
	for _, sp := range x.ld.Prog.AllPackages() {
		if sp.Pkg == nil || sp.Pkg.Path() == "example.com/fx" {
			continue
		}
		sc := sp.Pkg.Scope()
		for _, name := range sc.Names() {
			if tn, ok := sc.Lookup(name).(*types.TypeName); ok && !tn.IsAlias() {
				if n, ok := tn.Type().(*types.Named); ok {
					if _, ok := n.Underlying().(*types.Interface); ok {
						out = append(out, n)
					}
				}
			}
		}
	}
	return out
}

func (x *fixture) implements() map[string]bool {
	got := map[string]bool{}
	for _, im := range x.pkg.pb.Implements {
		got[x.pkg.pb.Types[im.Type]+" "+x.pkg.pb.Strings[im.Iface]] = true
	}
	return got
}

func TestImplementsOfTypesTheFunctionUses(t *testing.T) {
	x := load(t, `package fx

import "fmt"

type T struct{ s string }

func (t *T) String() string { return t.s }

type Plain struct{ s string }

type local interface{ String() string }

var _ fmt.Stringer = (*T)(nil)

func F(t *T, p *Plain, l local) string { return t.s + p.s + l.String() }
`)
	x.fnWith("example.com/fx.F", FuncInfo{})
	x.pkg.AddImplements(x.outsideInterfaces())
	got := x.implements()
	if !got["example.com/fx.T fmt.Stringer"] {
		t.Errorf("T must implement fmt.Stringer through *T, have %v", got)
	}
	for k := range got {
		if strings.HasPrefix(k, "example.com/fx.Plain ") {
			t.Errorf("Plain has no methods but has %q", k)
		}
		if strings.HasSuffix(k, " fx.local") || strings.HasSuffix(k, "example.com/fx.local") {
			t.Errorf("an interface of the analysed package is not part of the relation: %q", k)
		}
		if strings.HasSuffix(k, " any") || strings.HasSuffix(k, " interface{}") {
			t.Errorf("the empty interface is not part of the relation: %q", k)
		}
	}
}

func TestImplementsOfAMethodReceiverType(t *testing.T) {
	x := load(t, `package fx

import "io"

var _ io.Closer = R{}

type R struct{}

func (R) Close() error { return nil }

type closer interface{ Close() error }

func F(c closer) { c.Close() }
`)
	rt := x.ld.InitPkgs[0].Pkg.Scope().Lookup("R").Type()
	// no node has type R; only a call has it as the receiver of a candidate
	info := FuncInfo{Calls: map[uint32]SiteCallee{0: {
		Name:    "(example.com/fx.closer).Close",
		Targets: []CallTarget{{IID: []byte("c"), Symbol: "(example.com/fx.R).Close", Recv: rt}},
	}}}
	x.fnWith("example.com/fx.F", info)
	x.pkg.AddImplements(x.outsideInterfaces())
	if got := x.implements(); !got["example.com/fx.R io.Closer"] {
		t.Errorf("R must implement io.Closer, have %v", got)
	}
}

// The sizes of the parts add up to the size of the file.
func TestSizesOfPartsAddUp(t *testing.T) {
	x := load(t, `package fx

type T struct{ s string }

func (t *T) String() string { return t.s }

func F(t *T, p *string) string { *p = t.s; return t.String() + *p }
`)
	x.fn("example.com/fx.F")
	s := Sizes(x.pkg.pb)
	sum := 0
	for k, n := range s {
		if k != "total" {
			sum += n
		}
	}
	if sum != s["total"] || s["nodes"] == 0 || s["steps"] == 0 || s["strings"] == 0 {
		t.Errorf("parts %v do not add up to the total (sum %d)", s, sum)
	}
}
