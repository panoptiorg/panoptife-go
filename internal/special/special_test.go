package special

import (
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"sort"
	"strings"
	"testing"

	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

// methodsOf are the methods of the package that find has read, by name.
var methodsOf map[string][]*ssa.Function

// sizeOfCopies is Program.Size of the next find.
var sizeOfCopies = 1000

// withKeys is Program.Keys of the next find.
var withKeys = false

// objectsOf is Program.Objects of the next find.
var objectsOf func(ssa.CallInstruction) []ssa.Value

// find builds one package from source and runs Find on its functions. A call
// goes to its static callee or, for an interface call, to every method of the
// package with that name.
func find(t *testing.T, src string, limit int) (map[string]*ssa.Function, []*Copy, []*Copy, Stats) {
	t.Helper()
	return findWith(t, src, "", limit)
}

// messages is the importer of the package msg, which stands for generated
// message code, and of the standard library.
type messages struct{ msg *types.Package }

func (m messages) Import(path string) (*types.Package, error) {
	if path == "msg" && m.msg != nil {
		return m.msg, nil
	}
	return importer.Default().Import(path)
}

// findWith is find with the passive package msg, which src can import.
func findWith(t *testing.T, src, msg string, limit int) (map[string]*ssa.Function, []*Copy, []*Copy, Stats) {
	t.Helper()
	fset := token.NewFileSet()
	var from messages
	head, passive := "package p\n", map[*types.Package]bool{}
	if msg != "" {
		f, err := parser.ParseFile(fset, "msg.go", "package msg\n"+msg, 0)
		if err != nil {
			t.Fatal(err)
		}
		if from.msg, err = (&types.Config{Importer: importer.Default()}).Check("msg", fset, []*ast.File{f}, nil); err != nil {
			t.Fatal(err)
		}
		head, passive[from.msg] = "package p\nimport \"msg\"\n", true
	}
	f, err := parser.ParseFile(fset, "p.go", head+src, 0)
	if err != nil {
		t.Fatal(err)
	}
	pkg, _, err := ssautil.BuildPackage(&types.Config{Importer: from}, fset, types.NewPackage("p", "p"), []*ast.File{f}, ssa.InstantiateGenerics)
	if err != nil {
		t.Fatal(err)
	}
	var fns []*ssa.Function
	byName := map[string]*ssa.Function{}
	for fn := range ssautil.AllFunctions(pkg.Prog) {
		if fn.Pkg == pkg && len(fn.Blocks) > 0 && fn.Synthetic == "" {
			fns = append(fns, fn)
			byName[fn.Name()] = fn
		}
	}
	sort.Slice(fns, func(i, j int) bool { return fns[i].Pos() < fns[j].Pos() })
	own := map[*ssa.Function]bool{}
	for _, fn := range fns {
		own[fn] = true
	}
	methodsOf = map[string][]*ssa.Function{}
	for _, fn := range fns {
		if fn.Signature.Recv() != nil {
			methodsOf[fn.Name()] = append(methodsOf[fn.Name()], fn)
		}
	}
	targets := func(_ *ssa.Function, ci ssa.CallInstruction) (out []*ssa.Function, all bool) {
		cc := ci.Common()
		if cc.Method != nil && cc.Method.Name() == "many" {
			return []*ssa.Function{nil}, false // the list of the targets is cut
		}
		if cc.IsInvoke() {
			return append(out, methodsOf[cc.Method.Name()]...), true
		}
		if fn := cc.StaticCallee(); fn != nil {
			if !own[fn] {
				return []*ssa.Function{nil}, false
			}
			return []*ssa.Function{fn}, true
		}
		for _, fn := range fns { // a function value
			if fn.Signature.Recv() == nil && fn.Parent() == nil && types.Identical(fn.Signature, cc.Signature()) {
				out = append(out, fn)
			}
		}
		return out, false
	}
	all, copies, stats := Find(Program{Funcs: fns, Targets: targets, Size: sizeOfCopies, PerFunction: limit, Total: 1000, Keys: withKeys, Objects: objectsOf, Reads: map[string]bool{"p.check": true}, Passive: passive})
	return byName, all, copies, stats
}

// lost lists the texts that the calls `log("text")` of a copy never print.
func lost(c *Copy) string {
	reached := map[*ssa.BasicBlock]bool{}
	var walk func(*ssa.BasicBlock)
	walk = func(b *ssa.BasicBlock) {
		if reached[b] {
			return
		}
		reached[b] = true
		if t := c.Taken[b]; t != nil {
			walk(t)
			return
		}
		for _, s := range b.Succs {
			walk(s)
		}
	}
	walk(c.Fn.Blocks[0])
	var out []string
	for _, b := range c.Fn.Blocks {
		for _, in := range b.Instrs {
			if ci, ok := in.(ssa.CallInstruction); ok && !reached[b] {
				if fn := ci.Common().StaticCallee(); fn != nil && fn.Name() == "log" {
					out = append(out, strings.Trim(ci.Common().Args[0].(*ssa.Const).Value.ExactString(), `"`))
				}
			}
		}
	}
	return strings.Join(out, " ")
}

// callOf is the copy that the only call of `to` in the record c goes to.
func callOf(t *testing.T, c *Copy, to string) *Copy {
	t.Helper()
	for _, b := range c.Fn.Blocks {
		for _, in := range b.Instrs {
			ci, ok := in.(ssa.CallInstruction)
			if !ok {
				continue
			}
			for _, x := range c.Calls[ci] {
				if x != nil && x.Fn.Name() == to {
					return x
				}
			}
		}
	}
	return nil
}

const common = `import ("container/list"; "context"; "errors"; "fmt"; "net/url"; "sync/atomic"; "unsafe")
var _ list.List; var _ context.Context; var _ = errors.New; var _ = fmt.Sprint; var _ url.URL; var _ atomic.Int32; var _ unsafe.Pointer
func log(text string, v any)
func input() string
func decode(data []byte, to any) // code outside the program: it can write the object
func Print(to ...any)            // code outside the program: its name says that it writes a log record
func check(v any, rules ...any) error // code outside the program: Program.Reads names it
type Msg struct { A, B bool; In *Inner; Any any; name string }
type Inner struct { C bool }
type box struct { p *Msg; b *bool; list []*Msg }
func message(v string, m *Msg) { if m.A { log("a", v) }; if m.name != "" { log("name", v) } }
type opts struct { a, b bool; in *inner }
type inner struct { c bool }
func (o *opts) isB() bool { if o == nil { return false }; return o.b }
func flag(v string, on bool) { if on { log("on", v) } else { log("off", v) } }
func object(v string, o *opts) { if o.a { log("a", v) }; if o.isB() { log("b", v) } }
`

func TestCopies(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		// callee and lost: the function that caller calls, and what its copy
		// never prints; "-" = the call goes to the record for all callers
		callee, lost string
	}{
		{"constant", `func caller() { flag(input(), false) }`, "flag", "on"},
		{"other constant", `func caller() { flag(input(), true) }`, "flag", "off"},
		{"value of a call", `func caller() { flag(input(), input() == "x") }`, "flag", "-"},
		{"two values", `func caller(n int) { on := false; if n > 1 { on = true }; flag(input(), on) }`, "flag", "-"},
		{"set in a loop", `func caller(n int) { on := false; for i := 0; i < n; i++ { flag(input(), on); on = true } }`, "flag", "-"},
		{"same value on two ways", `func caller(n int) { on := false; if n > 1 { on = false; log("x", n) }; flag(input(), on) }`, "flag", "on"},
		{"unset fields", `func caller() { object(input(), &opts{}) }`, "object", "a b"},
		{"one field", `func caller() { object(input(), &opts{b: true}) }`, "object", "a"},
		{"field set later", `func caller() { o := &opts{}; o.a = true; object(input(), o) }`, "object", "b"},
		{"field from a parameter", `func caller(x bool) { object(input(), &opts{a: x}) }`, "object", "b"},
		{"field set after the call", `func caller() { o := &opts{}; go object(input(), o); o.a = true }`, "object", "b"},
		{"field set in one branch", `func caller(x bool) { o := &opts{}; if x { o.a = true }; object(input(), o) }`, "object", "b"},
		{"object of one of two branches", `func caller(x bool) { o := &opts{a: true}; if x { o = &opts{} }; object(input(), o) }`, "object", "b"},
		{"field that a function sets", `func set(o *opts) { o.a = true }
			func caller() { o := &opts{}; set(o); object(input(), o) }`, "object", "b"},
		{"field that a literal sets", `func caller() { o := &opts{}; func() { o.a = true }(); object(input(), o) }`, "object", "b"},
		{"address of a field", `func set(p *bool) { *p = true }
			func caller() { o := &opts{}; set(&o.a); object(input(), o) }`, "object", "b"},
		{"decoded object", `func caller(d []byte) { m := &Msg{}; decode(d, m); message(input(), m) }`, "message", "-"},
		{"object that is only read", `func caller() { m := &Msg{}; Print(m); message(input(), m) }`, "message", "a name"},
		{"object that a function checks", `func caller() { m := &Msg{}; check(m, 1, "x"); message(input(), m) }`, "message", "a name"},
		{"field that a function checks", `func caller() { o := &opts{}; check(&o.a, 1); object(input(), o) }`, "object", "a b"},
		{"object checked by a helper", `func test(o *opts) error { return check(o, &o.a) }
			func caller() { o := &opts{b: true}; test(o); object(input(), o) }`, "object", "a"},
		{"object with a method that a check calls", `func (o *opts) Validate() error { o.a = true; return nil }
			func caller() { o := &opts{}; check(o); object(input(), o) }`, "object", "b"},
		{"object behind a decoded field", `func caller(d []byte) { o := &opts{}; decode(d, &o.a); object(input(), o) }`, "object", "b"},
		{"stored object, field checked elsewhere", `var all []*opts
			func other(o *opts) { check(&o.a) }
			func caller() { o := &opts{}; all = append(all, o); object(input(), o) }`, "object", "a b"},
		{"object that a rule of a table gives back", `type rule func(o *opts) *opts
			var rules = map[string]rule{"b": setB, "both": twice}
			func setB(o *opts) *opts { o.b = true; return o }
			func twice(o *opts) *opts { o = setB(o); return o }
			func confirm(o *opts, names []string) *opts { for _, n := range names { if r, ok := rules[n]; ok { o = r(o) } }; return o }
			func caller(names []string) { o := &opts{}; o = confirm(o, names); object(input(), o) }`, "object", "a"},
		{"another object that a rule gives", `type rule func(o *opts) *opts
			var rules = map[string]rule{"b": setB, "other": other}
			func setB(o *opts) *opts { o.b = true; return o }
			func other(o *opts) *opts { return &opts{a: true} }
			func caller(name string) { o := rules[name](&opts{}); object(input(), o) }`, "object", "-"},
		{"object given to an unknown function", `type rule func(o any) *opts
			func caller(r rule) { o := r(&opts{}); object(input(), o) }`, "object", "-"},
		{"stored object, field decoded elsewhere", `var all []*opts
			func other(d []byte, o *opts) { decode(d, &o.a) }
			func caller() { o := &opts{}; all = append(all, o); object(input(), o) }`, "object", "b"},
		{"decoded object with an embedded one", `type base struct { On bool; off bool }
			type outer struct { base; *Inner }
			func embedded(v string, x *outer) { if x.On { log("on", v) }; if x.off { log("off", v) }; if x.Inner == nil { log("nil", v) } }
			func caller(d []byte) { x := &outer{Inner: &Inner{}}; decode(d, x); embedded(input(), x) }`, "embedded", "-"},
		{"object inside a decoded one", `func deep(v string, i *Inner) { if i.C { log("c", v) } }
			func caller(d []byte) { i := &Inner{}; m := &Msg{In: i}; decode(d, m); deep(input(), i) }`, "deep", "-"},
		{"object in an interface field of a decoded one", `func caller(d []byte) { m := &Msg{}; decode(d, &Msg{Any: m}); message(input(), m) }`, "message", "-"},
		{"object decoded by a helper", `func read(d []byte, to any) { decode(d, to) }
			func caller(d []byte) { m := &Msg{}; read(d, m); message(input(), m) }`, "message", "-"},
		{"object decoded after a conversion", `type plain Msg
			func caller(d []byte) { m := &Msg{}; decode(d, (*plain)(m)); message(input(), m) }`, "message", "-"},
		{"object decoded through a kept conversion", `type plain Msg
			var kept *plain
			func fill() { kept.A = true }
			func caller() { m := &Msg{}; kept = (*plain)(m); fill(); message(input(), m) }`, "message", "name"},
		{"object kept as an interface value that is decoded later", `var kept any
			func later(d []byte) { decode(d, kept) }
			func caller() { m := &Msg{}; kept = m; message(input(), m) }`, "message", "-"},
		{"object kept as an interface value that nobody decodes", `type namer interface{ named() string }
			func (m *Msg) named() string { return m.name }
			var kept namer
			var other any
			func later(d []byte) { decode(d, other); Print(kept) }
			func caller() { m := &Msg{}; kept = m; message(input(), m) }`, "message", "a name"},
		{"object kept as an interface value that is decoded as another one", `type namer interface{ named() string }
			func (m *Msg) named() string { return m.name }
			var kept namer
			func later(d []byte) { var x any = kept; decode(d, x) }
			func caller() { m := &Msg{}; kept = m; message(input(), m) }`, "message", "-"},
		{"object that a function of the program gives to a decoder", `func give() any { return shown }
			var shown *Msg
			func run(f func() any)
			func other() { run(give) }
			func caller() { m := &Msg{}; shown = m; message(input(), m) }`, "message", "-"},
		{"object that a callback stores in memory of a library", `func bind(f func(to **Msg))
			func caller() { m := &Msg{}; bind(func(to **Msg) { *to = m }); message(input(), m) }`, "message", "-"},
		{"object with a text method of a library", `func caller() { u := &url.URL{}; o := &opts{}; Print(u); if u.Host == "" { o.a = true }; object(input(), o) }`, "object", "b"},
		{"variable that an atomic write changes", `func number(v string, n int32) { if n > 3 { log("big", v) } }
			func caller() { var n int32; atomic.StoreInt32(&n, 5); number(input(), n) }`, "number", "-"},
		{"variable that is only loaded", `func number(v string, n int32) { if n > 3 { log("big", v) } }
			func show(n *int32) { atomic.LoadInt32(n) }
			func caller() { var n int32; number(input(), n) }`, "number", "big"},
		{"object in a context", `type key struct{}
			func caller(c context.Context) { m := &Msg{}; c = context.WithValue(c, key{}, m); log("c", c); message(input(), m) }`, "message", "-"},
		{"object in a context that is decoded there", `type key struct{}
			func caller(d []byte, c context.Context) { m := &Msg{}; c = context.WithValue(c, key{}, m); decode(d, c.Value(key{})); message(input(), m) }`, "message", "-"},
		{"object behind an error", `type failure struct { temporary bool }
			func (f *failure) Error() string { return "" }
			func tell(v string, f *failure) { if f.temporary { log("temporary", v) } }
			func caller(d []byte) { f := &failure{}; err := fmt.Errorf("x: %w", f); decode(d, errors.Unwrap(err)); tell(input(), f) }`, "tell", "-"},
		{"object printed in an error", `func caller() { m := &Msg{}; log("e", fmt.Errorf("x: %v", m)); message(input(), m) }`, "message", "a name"},
		{"variable that errors.As sets", `type failure struct { temporary bool }
			func (f failure) Error() string { return "" }
			func tell(v string, f failure) { if f.temporary { log("temporary", v) } }
			func caller(err error) { var f failure; errors.As(err, &f); tell(input(), f) }`, "tell", "-"},
		{"variable behind unsafe.Slice", `func caller() { on := false; unsafe.Slice(&on, 1)[0] = true; flag(input(), on) }`, "flag", "-"},
		{"object in a slot of a library type", `func number(v string, s *int) { if *s > 3 { log("big", v) } }
			func caller(l *list.List) { n := 0; l.PushBack(&n); decode(nil, l.Front().Value); number(input(), &n) }`, "number", "-"},
		{"object of a type that another function decodes", `func other(d []byte) { m := &Msg{}; decode(d, m); Print(m) }
			func caller() { message(input(), &Msg{}) }`, "message", "a name"},
		{"object that a function returns after a write", `func named(m *Msg) *Msg { m.name = input(); return m }
			func caller() { m := named(&Msg{}); m.A = true; message(input(), m) }`, "message", "-"},
		{"object that a called function writes through its result", `func same(m *Msg) *Msg { return m }
			func caller() { m := &Msg{}; same(m).A = true; message(input(), m) }`, "message", "name"},
		{"object in a list that goes away", `func caller(d []byte) { m := &Msg{}; list := append([]*Msg{}, m); decode(d, list); message(input(), m) }`, "message", "-"},
		{"variable whose address a struct holds", `func set(b box) { *b.b = true }
			func caller() { on := false; set(box{b: &on}); flag(input(), on) }`, "flag", "-"},
		{"variable whose address only a reader gets", `func show(b *bool) { Print(*b) }
			func caller() { on := false; show(&on); flag(input(), on) }`, "flag", "on"},
		{"method that another type has", `type setter interface { set() }
			func (o *opts) set() { o.a = true }
			func (i *inner) set() {}
			func caller() { i := &inner{}; setter(i).set(); deep(input(), i) }
			func deep(v string, i *inner) { if i.c { log("c", v) } }`, "deep", "c"},
		{"method of an embedded object", `type outer struct { opts; on bool }
			type setter interface { set() }
			func (o *opts) set() { o.a = true }
			func caller() { x := &outer{}; setter(x).set(); object(input(), &x.opts) }`, "object", "b"},
		{"receivers of an interface call", `type sayer interface { say(v string) }
			type byValue struct { on bool }
			func (b byValue) say(v string) { if b.on { log("on", v) } }
			func through(s sayer, v string) { s.say(v) }
			func caller() { through(&byValue{}, input()) }`, "through>say", "on"},
		{"receiver in an embedded pointer", `type sayer interface { say(v string) }
			type base struct { on bool }
			func (b *base) say(v string) { if b.on { log("on", v) } }
			type outer struct { x int; *base }
			func through(s sayer, v string) { s.say(v) }
			func caller() { through(&outer{base: &base{}}, input()) }`, "through>say", "on"},
		{"receiver in an embedded struct", `type sayer interface { say(v string) }
			type base struct { on bool }
			func (b *base) say(v string) { if b.on { log("on", v) } }
			type outer struct { x int; base }
			func through(s sayer, v string) { s.say(v) }
			func caller() { through(&outer{}, input()) }`, "through>say", "on"},
		{"list that the caller does not give", `func each(v string, list []*Msg) { for _, m := range list { log("each", m) }; log("v", v) }
			func caller() { each(input(), nil) }`, "each", "each"},
		{"settings that the caller does not give", `func with(v string, set ...func(*opts)) { o := &opts{}; for _, f := range set { f(o) }; if o.a { log("a", v) } }
			func on(o *opts) { o.a = true }
			func other() { with(input(), on) }
			func caller() { with(input()) }`, "with", "a"},
		{"map that the caller does not give", `func pairs(v string, m map[string]bool) { if m["x"] { log("x", v) } }
			func caller() { pairs(input(), nil) }`, "pairs", "x"},
		{"bits of a number", `func bits(v string, n int) { if n&4 != 0 { log("four", v) } }
			func caller() { bits(input(), 1|2) }`, "bits", "four"},
		{"part of an object by value", `type outer struct { opts; in opts }
			func parts(v string, x outer) { if x.isB() { log("b", v) }; if x.in.a { log("in", v) } }
			func caller() { parts(input(), outer{opts: opts{a: true}}) }`, "parts", "b in"},
		{"object from a global", `var shared = &opts{}
			func caller() { object(input(), shared) }`, "object", "-"},
		{"whole object written", `func reset(o *opts, x opts) { *o = x }
			func caller(x opts) { o := &opts{}; reset(o, x); object(input(), o) }`, "object", "-"},
		{"object by value", `func value(v string, o opts) { if o.a { log("a", v) } }
			func caller() { value(input(), opts{b: true}) }`, "value", "a"},
		{"nil object", `func maybe(v string, o *opts) { if o.isB() { log("b", v) } }
			func caller() { maybe(input(), nil) }`, "maybe", "b"},
		{"made by a function", `func make1(a bool) *opts { return &opts{a: a} }
			func caller() { object(input(), make1(false)) }`, "object", "a b"},
		{"type that fits", `type texter interface{ text() string }
			type msg struct{ s string }
			func (m *msg) text() string { return m.s }
			func show(v any) { if t, ok := v.(texter); ok { log("text", t.text()) } else { log("other", v) } }
			func caller() { show(&msg{input()}) }`, "show", "other"},
		{"type that does not fit", `type texter interface{ text() string }
			func show(v any) { if t, ok := v.(texter); ok { log("text", t.text()) } else { log("other", v) } }
			func caller() { show(input()) }`, "show", "text"},
		{"type of a parameter", `func show(v any) { if s, ok := v.(string); ok { log("string", s) } else { log("other", v) } }
			func caller(x any) { show(x) }`, "show", "-"},
		{"type switch", `func show(v any) { switch x := v.(type) { case nil: log("nil", x); case string: log("string", x); case error: log("error", x) } }
			func caller() { show(input()) }`, "show", "nil error"},
		{"nil interface", `func show(v any) { if v == nil { log("nil", v) } else { log("set", v) } }
			func caller() { show(nil) }`, "show", "set"},
		{"nil pointer in an interface", `func show(v any) { if v == nil { log("nil", v) } else { log("set", v) } }
			func caller() { var o *opts; show(o) }`, "show", "nil"},
		{"nil function", `func tell(v string, f func(string)) { if f != nil { log("told", v); f(v) } else { log("nobody", v) } }
			func caller() { tell(input(), nil) }`, "tell", "told"},
		{"function", `func tell(v string, f func(string)) { if f != nil { log("told", v); f(v) } else { log("nobody", v) } }
			func caller() { tell(input(), func(string) {}) }`, "tell", "nobody"},
		{"mode", `func mode(v string, m int) { switch m { case 1: log("one", v); case 2: log("two", v) } }
			func caller() { mode(input(), 2) }`, "mode", "one"},
		{"word", `func word(v, m string) { if m == "debug" { log("debug", v) } }
			func caller() { word(input(), "in" + "fo") }`, "word", "debug"},
		{"number of extra arguments", `func extra(v string, more ...string) { if len(more) > 0 { log("more", v) } }
			func caller() { extra(input()) }`, "extra", "more"},
		{"some extra arguments", `func extra(v string, more ...string) { if len(more) > 0 { log("more", v) } }
			func caller() { extra(input(), "x") }`, "extra", "-"},
		{"through a function", `func via(v string, on bool) { flag(v, on) }
			func caller() { via(input(), false) }`, "via", ""},
		{"nothing to switch off", `func plain(v string, on bool) { log("plain", v); if on { on = false } }
			func caller() { plain(input(), false) }`, "plain", "-"},
		{"deferred", `func caller() { defer flag(input(), false) }`, "flag", "on"},
		{"changed after the call", `func caller() { o := &opts{}; object(input(), o); o.a = true }`, "object", "a b"},
		{"changed before the next round", `func caller(n int) { o := &opts{}; for i := 0; i < n; i++ { object(input(), o); o.a = true } }`, "object", "b"},
		{"new object in each round", `func caller(n int) { for i := 0; i < n; i++ { o := &opts{}; object(input(), o); o.a = true } }`, "object", "a b"},
		{"written in one branch", `func caller(x bool) { o := &opts{}; if x { o.a = true }; object(input(), o) }`, "object", "b"},
		{"written again", `func caller() { o := &opts{a: true}; o.a = false; object(input(), o) }`, "object", "a b"},
		{"written as a whole", `func caller() { o := &opts{a: true}; *o = opts{b: true}; object(input(), o) }`, "object", "a"},
		{"written after the read", `func work(v string, o *opts) { if o.a { log("a", v) }; o.a = true; if o.a { log("set", v) } else { log("not set", v) } }
			func caller() { work(input(), &opts{}) }`, "work", "a not set"},
		{"written in a loop after the read", `func work(v string, o *opts) { for _, c := range v { if o.a { log("a", c) }; o.a = true }; if o.b { log("b", v) } }
			func caller() { work(input(), &opts{}) }`, "work", "b"},
		{"set by the function itself", `func work(v string, o *opts) { o.a = false; if o.a { log("a", v) } }
			func caller() { work(input(), &opts{a: true}) }`, "work", "a"},
		{"changed by a call before the read", `func set(o *opts) { o.a = true }
			func work(v string, o *opts) { set(o); if o.a { log("a", v) }; if o.b { log("b", v) } }
			func caller() { work(input(), &opts{}) }`, "work", "b"},
		{"changed by a call after the read", `func set(o *opts) { o.a = true }
			func work(v string, o *opts) { if o.a { log("a", v) }; set(o) }
			func caller() { work(input(), &opts{}) }`, "work", "a"},
		{"changed after a call in the function", `func work(v string, o *opts) { object(v, o); o.a = true }
			func caller() { work(input(), &opts{}) }`, "work>object", "a b"},
		{"changed later by a literal", `func work(v string, o *opts) { object(v, o); func() { o.a = true }() }
			func caller() { work(input(), &opts{}) }`, "work>object", "a b"},
		{"changed before by a literal", `func work(v string, o *opts) { func() { o.a = true }(); object(v, o) }
			func caller() { work(input(), &opts{}) }`, "work>object", "b"},
		{"changed at the end", `func work(v string, o *opts) { defer func() { o.a = true }(); if o.a { log("a", v) }; if o.b { log("b", v) } }
			func caller() { work(input(), &opts{}) }`, "work", "b"},
		{"stored after the read", `var keep *opts
			func other() { keep.a = true }
			func work(v string, o *opts) { if o.a { log("a", v) }; keep = o; other() }
			func caller() { work(input(), &opts{}) }`, "work", "a"},
		{"stored before the read", `var keep *opts
			func other() { keep.a = true }
			func work(v string, o *opts) { keep = o; other(); if o.a { log("a", v) }; if o.b { log("b", v) } }
			func caller() { work(input(), &opts{}) }`, "work", "b"},
		{"stored by the caller", `var keep *opts
			func other() { keep.a = true }
			func work(v string, o *opts) { other(); if o.a { log("a", v) } }
			func caller() { o := &opts{}; keep = o; o.a = false; work(input(), o) }`, "work", "-"},
		{"two names for one object", `func two(v string, x, y *opts) { y.a = true; if x.a { log("a", v) } }
			func caller() { o := &opts{}; two(input(), o, o) }`, "two", "-"},
		{"name through another object", `type pair struct { o *opts }
			func two(v string, x *opts, y *pair) { y.o.a = true; if x.a { log("a", v) } }
			func caller() { o := &opts{}; two(input(), o, &pair{o}) }`, "two", "-"},
		{"part of the object as another argument", `type outer struct { opts; x int }
			func two(v string, x *outer, y *opts) { y.a = true; if x.a { log("a", v) } }
			func caller() { o := &outer{}; two(input(), o, &o.opts) }`, "two", "-"},
		{"callback that changes the object", `func run(v string, o *opts, f func()) { f(); if o.a { log("a", v) } }
			func caller() { o := &opts{}; run(input(), o, func() { o.a = true }) }`, "run", "-"},
		{"callback that the function sets again", `func run(v string, o *opts, f func()) { o.a = false; f(); if o.a { log("a", v) } }
			func caller() { o := &opts{}; run(input(), o, func() { o.a = true }) }`, "run", "-"},
		{"function that runs next to the caller", `func caller() { o := &opts{}; go object(input(), o); o.a = true }`, "object", "b"},
		{"literal that runs next to the caller", `func caller() { o := &opts{}; go func() { o.a = true }(); object(input(), o) }`, "object", "b"},
		{"function that runs at the end", `func caller() { o := &opts{}; defer object(input(), o); o.a = true }`, "object", "b"},
		{"getter of a changed object", `func work(v string, o *opts) { if o.isB() { log("b", v) }; o.b = true }
			func caller() { work(input(), &opts{}) }`, "work", "b"},
		{"object in an interface value that a function for many types reads", `type kind int32
			func number[T ~int32](v any) int32 { return int32(v.(T)) }
			func get(o *opts) any { return o }
			func caller() { o := &opts{b: true}; _ = number[kind](get(o)); object(input(), o) }`, "object", "a"},
		{"object that a function for many types takes out of an interface value", `type ref *opts
			func open[T ~*opts](v any) *opts { return (*opts)(v.(T)) }
			func caller() { o := &opts{}; open[ref](ref(o)).a = true; object(input(), o) }`, "object", "b"},
		{"object that such a function gives another name", `type other opts
			func open[T ~*opts](v any) *other { return (*other)(v.(T)) }
			func caller() { o := &opts{}; open[*opts](o).a = true; object(input(), o) }`, "object", "b"},
		{"method of a type parameter", `func (o *opts) set() { o.a = true }
			func work[P interface{ *opts; set() }](o *opts) { P(o).set() }
			func caller() { o := &opts{}; work[*opts](o); object(input(), o) }`, "object", "b"},
		{"method of a type parameter that is called at the end", `func (o *opts) set() { o.a = true }
			type holder struct { o opts }
			func work[P interface{ *opts; set() }](h *holder) { defer P(&h.o).set() }
			func caller() { h := &holder{}; work[*opts](h); object(input(), &h.o) }`, "object", "b"},
		{"function value that gets a value of a type parameter", `func with[T any](v T, f func(T)) { f(v) }
			func set(o *opts) { o.a = true }
			func caller() { o := &opts{}; with(o, set); object(input(), o) }`, "object", "b"},
		{"function value that gets a value of another type", `var last int
			func with[T any](v any, f func(T)) { if x, ok := v.(T); ok { f(x) } }
			func keep(n int) { last = n }
			func get(o *opts) any { return o }
			func caller() { o := &opts{b: true}; with(get(o), keep); object(input(), o) }`, "object", "a"},
		{"after a recover", `func show(v string, o *opts) { if o.a { log("a", v) } }
			func work(v string, o *opts) { defer func() { if recover() != nil { show(v, o) } }(); o.a = true; panic(v) }
			func caller() { work(input(), &opts{}) }`, "work", "-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, all, _, _ := find(t, common+tc.src, 64)
			var c *Copy
			for _, x := range all {
				if x.Fn.Name() == "caller" {
					c = x
				}
			}
			// "f>g": the copy of g that the copy of f calls
			got := "-"
			for _, name := range strings.Split(tc.callee, ">") {
				if c != nil {
					c = callOf(t, c, name)
				}
			}
			if c != nil {
				got = lost(c)
			}
			if got != tc.lost {
				t.Errorf("the copy of %s never prints %q, want %q", tc.callee, got, tc.lost)
			}
		})
	}
}

// A copy goes on through a function that only passes the argument on, and
// through functions that call each other.
func TestCopiesThroughCalls(t *testing.T) {
	_, all, copies, _ := find(t, common+`
func a(v string, on bool) { if on { log("on", v) }; b(v, on) }
func b(v string, on bool) { if len(v) > 3 { a(v[1:], on) } }
func caller() { a(input(), false) }
func other() { b(input(), true) }
func third(x bool) { a(input(), x) }`, 64)
	at := map[string]*Copy{}
	for _, c := range all {
		at[c.Fn.Name()] = c
	}
	off := callOf(t, at["caller"], "a")
	if off == nil || lost(off) != "on" {
		t.Fatalf("caller goes to %v", off)
	}
	if back := callOf(t, callOf(t, off, "b"), "a"); back != off {
		t.Errorf("the copy of b does not come back to the same copy of a")
	}
	// nothing is switched off when on is true: no copy
	if x := callOf(t, at["other"], "b"); x != nil {
		t.Errorf("other goes to a copy that leaves out %q", lost(x))
	}
	if x := callOf(t, at["third"], "a"); x != nil {
		t.Errorf("third goes to a copy")
	}
	if len(copies) != 2 {
		t.Errorf("%d copies, want one of a and one of b", len(copies))
	}
}

// Calls that switch off the same code share one copy.
// only lists the receiver types of the methods that the interface calls of a
// copy run, where one method is known.
func only(c *Copy) string {
	var out []string
	for _, ci := range callsOf(c.Fn) {
		if fn := c.Only[ci]; fn != nil {
			out = append(out, types.TypeString(fn.Signature.Recv().Type(), func(*types.Package) string { return "" }))
		}
	}
	return strings.Join(out, " ")
}

const shapes = `
type job interface { run(v string); kind() int }
type first struct{ n int }
type second struct{ on bool }
type third struct{ first }
type both struct{ job }
var jobs = []job{&first{}, second{}, &third{}}
func (x *first) run(v string) { log("first", v) }
func (x *first) kind() int { return 1 }
func (x second) run(v string) { if x.on { log("second", v) } }
func (x second) kind() int { return 2 }
func start(v string, j job) { j.run(v) }
func deep(v string, j job) { start(v, j) }
func later(v string, j job) { func() { j.run(v) }() }
func byKind(v string, j job) { if j.kind() == 1 { log("one", v) } else { log("other", v) } }
type wide interface { many(v string) }
func (x *first) many(v string) { log("first", v) }
func (x second) many(v string) { if x.on { log("second", v) } }
func startWide(v string, w wide) { w.many(v) }
func laterWide(v string, w wide) { func() { w.many(v) }() }
type holder struct { j job }
func (h *holder) start(v string) { h.j.run(v) }
`

func TestMethodOfAnArgument(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		// callee and only: the function that caller calls ("f>g": the copy of
		// g that the copy of f calls), and the types whose methods its copy
		// runs; "-" = the call goes to the record for all callers
		callee, only string
	}{
		{"pointer", `func caller() { start(input(), &first{}) }`, "start", "*first"},
		{"value", `func caller() { start(input(), second{}) }`, "start", "second"},
		{"pointer to a type with a method on the value", `func caller() { start(input(), &second{}) }`, "start", "second"},
		{"method of an embedded type", `func caller() { start(input(), &third{}) }`, "start", "*first"},
		{"embedded interface", `func caller(j job) { start(input(), both{j}) }`, "start", "-"},
		{"argument of the caller", `func caller(j job) { start(input(), j) }`, "start", "-"},
		{"one of two types", `func caller(x bool) { var j job = &first{}; if x { j = second{} }; start(input(), j) }`, "start", "-"},
		{"one type or nil", `func caller(x bool) { var j job; if x { j = &first{} }; start(input(), j) }`, "start", "*first"},
		{"through a helper", `func caller() { deep(input(), &first{}) }`, "deep>start", "*first"},
		{"field of an object", `func caller() { h := &holder{&first{}}; h.start(input()) }`, "start", "*first"},
		{"field that somebody can change", `var all []*holder
			func other(j job) { all[0].j = j }
			func caller() { h := &holder{&first{}}; all = append(all, h); h.start(input()) }`, "start", "-"},
		{"known here", `func caller() { var j job = &first{}; j.run(input()) }`, "", "*first"},
		{"target that is not listed", `func caller() { startWide(input(), &first{}) }`, "startWide", "*first"},
		{"copy of a target that is not listed", `func caller() { startWide(input(), second{}) }`, "startWide>many", ""},
		{"method of an embedded type that is not listed", `func caller() { startWide(input(), &third{}) }`, "startWide", "*first"},
		{"type that is not known, target not listed", `func caller(w wide) { startWide(input(), w) }`, "startWide", "-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, all, _, _ := find(t, common+shapes+tc.src, 64)
			var c *Copy
			for _, x := range all {
				if x.Fn.Name() == "caller" {
					c = x
				}
			}
			for _, name := range strings.Split(tc.callee, ">") {
				if c != nil && name != "" {
					c = callOf(t, c, name)
				}
			}
			got := "-"
			if c != nil {
				got = only(c)
			}
			if got != tc.only {
				t.Errorf("the copy of %s runs %q, want %q", tc.callee, got, tc.only)
			}
		})
	}
}

func TestResultOfAMethod(t *testing.T) {
	for _, tc := range []struct{ name, src, lost string }{
		{"one type", `func caller() { byKind(input(), &first{}) }`, "other"},
		{"another type", `func caller() { byKind(input(), second{}) }`, "one"},
		{"a type or nil", `func caller(x bool) { var j job; if x { j = second{} }; byKind(input(), j) }`, "one"},
		{"not known", `func caller(j job) { byKind(input(), j) }`, "-"},
		{"nil test", `func test(v string, j job) { if j == nil { log("nil", v) } else { log("set", v) } }
			func caller(x bool) { var j job; if x { j = second{} }; test(input(), j) }`, "-"},
		{"type test", `func test(v string, j job) { if _, ok := j.(*first); ok { log("first", v) } else { log("rest", v) } }
			func caller(x bool) { var j job; if x { j = second{} }; test(input(), j) }`, "first"},
		{"type test of a type or nil", `func test(v string, j job) { if _, ok := j.(second); ok { log("second", v) } else { log("rest", v) } }
			func caller(x bool) { var j job; if x { j = second{} }; test(input(), j) }`, "-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, all, _, _ := find(t, common+shapes+tc.src, 64)
			got := "-"
			for _, x := range all {
				if x.Fn.Name() != "caller" {
					continue
				}
				for _, name := range []string{"byKind", "test"} {
					if c := callOf(t, x, name); c != nil {
						got = lost(c)
					}
				}
			}
			if got != tc.lost {
				t.Errorf("the copy never prints %q, want %q", got, tc.lost)
			}
		})
	}
}

const tables = `
type kind int
const ( one kind = iota + 1; two; three )
type worker interface { do(v string); name() kind }
type a struct{ n int }
type b struct{ n int }
type c struct{ k kind }
func (x *a) do(v string) { log("a", v) }
func (x *a) name() kind { return one }
func (x b) do(v string) { log("b", v) }
func (x b) name() kind { return two }
func (x *c) do(v string) { log("c", v) }
func (x *c) name() kind { return x.k }
type set map[kind]worker
type service struct { all set }
func (s *service) find(k kind) (worker, error) { w, ok := s.all[k]; if !ok { return nil, errors.New("x") }; return w, nil }
func (s *service) work(v string, k kind) { w, err := s.find(k); if err != nil { return }; w.do(v) }
`

func TestTables(t *testing.T) {
	for _, tc := range []struct{ name, src, only string }{
		{"own key", `func make1(ws []worker) set { m := set{}; for _, w := range ws { m[w.name()] = w }; return m }
			func start() *service { return &service{make1([]worker{&a{}, b{}})} }
			func caller(s *service) { s.work(input(), two) }`, "b"},
		{"own key of a known type", `func start(s *service) { x := &a{}; s.all[x.name()] = x; y := b{}; s.all[y.name()] = y }
			func caller(s *service) { s.work(input(), one) }`, "*a"},
		{"constant keys", `func start() *service { return &service{set{one: &a{}, two: b{}}} }
			func caller(s *service) { s.work(input(), one) }`, "*a"},
		{"package variable", `var all = map[kind]worker{one: &a{}, two: b{}}
			func start() *service { return &service{all} }
			func caller(s *service) { s.work(input(), two) }`, "b"},
		{"function that adds one", `func (s *service) add(k kind, w worker) { s.all[k] = w }
			func start(s *service) { s.add(one, &a{}); s.add(two, b{}) }
			func caller(s *service) { s.work(input(), one) }`, "*a"},
		{"function that adds one, used as a value", `func (s *service) add(k kind, w worker) { s.all[k] = w }
			func each(f func(s *service, k kind, w worker))
			func start(s *service) { s.add(one, &a{}); s.add(two, b{}); each((*service).add) }
			func caller(s *service) { s.work(input(), one) }`, "-"},
		{"two objects under a key", `func start() *service { return &service{set{one: &a{}, two: b{}}} }
			func more(s *service) { s.all[one] = &c{} }
			func caller(s *service) { s.work(input(), one) }`, "-"},
		{"key in a field", `func make1(ws []worker) set { m := set{}; for _, w := range ws { m[w.name()] = w }; return m }
			func start() *service { return &service{make1([]worker{&a{}, b{}, &c{two}})} }
			func caller(s *service) { s.work(input(), one) }`, "-"},
		{"unknown key", `func start(k kind) *service { return &service{set{one: &a{}, k: b{}}} }
			func caller(s *service) { s.work(input(), one) }`, "-"},
		{"key that the map does not have", `func start() *service { return &service{set{one: &a{}, two: b{}}} }
			func caller(s *service) { s.work(input(), three) }`, "-"},
		{"key of the caller", `func start() *service { return &service{set{one: &a{}, two: b{}}} }
			func caller(s *service, k kind) { s.work(input(), k) }`, "-"},
		{"another object under the key of one", `func start(x, y worker) *service { return &service{set{one: &a{}, two: b{}, x.name(): y}} }
			func caller(s *service) { s.work(input(), one) }`, "-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, all, _, _ := find(t, common+tables+tc.src, 64)
			got := "-"
			for _, x := range all {
				if x.Fn.Name() == "caller" {
					if c := callOf(t, x, "work"); c != nil {
						got = only(c)
					}
				}
			}
			if got != tc.only {
				t.Errorf("the copy of work runs %q, want %q", got, tc.only)
			}
		})
	}
}

// The code of a package of messages changes an object only when the program
// calls a method that does so.
func TestMessages(t *testing.T) {
	const msg = `
type Req struct { Kind int; Opt *Opt; Text string }
type Opt struct { Mask, Raw bool }
func (*Req) ProtoMessage() {}
func (r *Req) GetKind() int { return r.Kind }
func (r *Req) GetOpt() *Opt { return r.Opt }
func (r *Req) Reset() { *r = Req{} }
func (r *Req) String() string { return r.Text }
func (*Opt) ProtoMessage() {}
func (o *Opt) GetMask() bool { return o.Mask }
func (o *Opt) Reset() { *o = Opt{} }`
	const common = `
func log(text string, v any)
func input() string
func send(x any)
func work(v string, r *msg.Req) { if r.Kind == 1 { log("one", v) }; if r.Kind == 2 { log("two", v) } }
func masked(v string, r *msg.Req) { if r.Opt.Mask { log("mask", v) } else { log("plain", v) } }
type server struct{}
func start() { send(&server{}) }
`
	for _, tc := range []struct{ name, src, callee, want string }{
		{"new message", `func caller() { work(input(), &msg.Req{Kind: 1}) }`, "work", "two"},
		{"result of a handler", `func (s *server) Handle(in *msg.Req) (*msg.Req, error) { r := &msg.Req{Kind: 1}; work(input(), r); return r, nil }`, "Handle>work", "two"},
		{"message of the caller", `func (s *server) Handle(in *msg.Req) (*msg.Req, error) { work(input(), in); return in, nil }`, "Handle>work", "-"},
		{"made empty after the call", `func caller() { r := &msg.Req{Kind: 1}; work(input(), r); r.Reset() }`, "work", "two"},
		{"made empty before the call", `func caller() { r := &msg.Req{Kind: 1}; r.Reset(); work(input(), r) }`, "work", "-"},
		{"made empty by the function", `func empty(v string, r *msg.Req) { r.Reset(); if r.Kind == 1 { log("one", v) }; if r.Kind == 2 { log("two", v) } }
			func caller() { empty(input(), &msg.Req{Kind: 1}) }`, "empty", "-"},
		{"made empty through an interface", `type resetter interface { Reset() }
			type holder struct { m resetter }
			func (h *holder) clear() { h.m.Reset() }
			func caller() { r := &msg.Req{Kind: 1}; h := &holder{r}; h.clear(); work(input(), r) }`, "work", "-"},
		{"made empty through a method value", `func caller() { r := &msg.Req{Kind: 1}; f := r.Reset; f(); work(input(), r) }`, "work", "-"},
		{"text of a message", `func caller() { r := &msg.Req{Kind: 1}; log(r.String(), ""); work(input(), r) }`, "work", "two"},
		{"message in a message", `func caller() { masked(input(), &msg.Req{Opt: &msg.Opt{Mask: true}}) }`, "masked", "plain"},
		{"message in a message, given on", `func options(v string, o *msg.Opt) { masked(v, &msg.Req{Opt: o}) }
			func caller() { options(input(), &msg.Opt{Mask: true}) }`, "options>masked", "plain"},
		{"inner message changed in between", `func options(v string, o *msg.Opt) { r := &msg.Req{Opt: o}; o.Mask = false; masked(v, r) }
			func caller() { options(input(), &msg.Opt{Mask: true}) }`, "options>masked", "-"},
		{"inner message changed by another function", `func change(r *msg.Req) { r.Opt.Mask = false }
			func options(v string, o *msg.Opt) { r := &msg.Req{Opt: o}; change(r); masked(v, r) }
			func caller() { options(input(), &msg.Opt{Mask: true}) }`, "options>masked", "-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, all, _, _ := findWith(t, common+tc.src, msg, 64)
			path := strings.Split("caller>"+tc.callee, ">")
			if path[1] == "Handle" {
				path = path[1:]
			}
			got := "-"
			for _, x := range all {
				if x.Fn.Name() != path[0] {
					continue
				}
				for _, name := range path[1:] {
					if x != nil {
						x = callOf(t, x, name)
					}
				}
				if x != nil {
					got = lost(x)
				}
			}
			if got != tc.want {
				t.Errorf("the copy of %s never prints %q, want %q", tc.callee, got, tc.want)
			}
		})
	}
}

func TestCopiesAreShared(t *testing.T) {
	_, _, copies, stats := find(t, common+`
func mode(v string, m int) { if m == 7 { log("seven", v) } }
func c1() { mode(input(), 1) }
func c2() { mode(input(), 2) }
func c3() { mode(input(), 3) }`, 64)
	if len(copies) != 1 || stats.Copies != 1 || stats.Calls != 3 || stats.Limited != 0 {
		t.Errorf("%d copies, stats %+v", len(copies), stats)
	}
}

// A function with more kinds of callers than the limit has one record when its
// copies are big. The functions that differ only by the copies of it that they
// called have one record too.
func TestLimit(t *testing.T) {
	var src strings.Builder
	src.WriteString("func mode(v string, m int) { switch m {\n")
	for i := range 6 {
		fmt.Fprintf(&src, "case %d: log(\"m%d\", v)\n", i, i)
	}
	src.WriteString("} }\nfunc via(v string, m int) { mode(v, m) }\n")
	for i := range 6 {
		fmt.Fprintf(&src, "func c%d() { via(input(), %d) }\n", i, i)
	}
	src.WriteString("func flag2(v string, on bool) { if on { log(\"on\", v) } }\nfunc d() { flag2(input(), false) }\n")
	defer func(n int) { sizeOfCopies = n }(sizeOfCopies)
	all6 := map[string]int{"mode": 6, "via": 6, "flag2": 1}
	for _, c := range []struct {
		name    string
		limit   int
		size    int
		copies  map[string]int
		limited int // the calls that go to the general record
	}{
		{"small copies", 4, 1000, all6, 0},
		{"big copies", 4, 100, map[string]int{"flag2": 1}, 6},
		{"mode alone is small enough, but not with via", 4, 200, map[string]int{"flag2": 1}, 6},
		{"few copies", 6, 1000, all6, 0},
	} {
		sizeOfCopies = c.size
		_, all, copies, stats := find(t, common+src.String(), c.limit)
		of := map[string]int{}
		for _, c := range copies {
			of[c.Fn.Name()]++
		}
		if !maps.Equal(of, c.copies) || stats.Limited != c.limited {
			t.Fatalf("%s: copies %v, stats %+v", c.name, of, stats)
		}
		with := 0
		for _, c := range all {
			if strings.HasPrefix(c.Fn.Name(), "c") && callOf(t, c, "via") != nil {
				with++
			}
		}
		if with != c.copies["via"] {
			t.Errorf("%s: %d callers go to a copy, want %d", c.name, with, c.copies["via"])
		}
	}
}

// The same program gives the same copies.
func TestSameOutput(t *testing.T) {
	src := common + `
func via(v string, o *opts) { object(v, o); flag(v, o.a) }
func c1() { via(input(), &opts{a: true}) }
func c2() { via(input(), &opts{b: true}) }
func c3() { via(input(), &opts{}) }`
	text := func() string {
		_, _, copies, _ := find(t, src, 64)
		var sb strings.Builder
		for _, c := range copies {
			fmt.Fprintln(&sb, c.Fn.Name(), c.ID, lost(c))
		}
		return sb.String()
	}
	first := text()
	for range 5 {
		if again := text(); again != first {
			t.Fatalf("first\n%s\nthen\n%s", first, again)
		}
	}
}
