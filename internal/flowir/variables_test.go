package flowir

import (
	"strings"
	"testing"

	"golang.org/x/tools/go/ssa/ssautil"

	"github.com/panoptiorg/panoptife-go/internal/flow"
	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// The functions of each package below give a value to show, and the test asks
// which of their sources can come there. A source is a call of a function
// whose name starts with src.
const variablesHeader = `package fx

import "errors"

type ctx struct{}
type tx struct{}

func (*tx) Rollback() error { return nil }
func (*tx) Commit() error   { return nil }

func srcA() error           { return errors.New("a") }
func srcB() error           { return errors.New("b") }
func srcC() error           { return errors.New("c") }
func srcText() string       { return "t" }
func srcMore() string       { return "u" }
func srcMap() map[string]string
func pair() (string, error)
func show(any)
func done()
func later(func())
func do(func() error) error
func cond() bool

`

// calls is a function with the name of the function that each site calls.
type calls struct {
	*view
	callee map[uint32]string // by CGF site
}

func (x *fixture) calls(name string) *calls {
	x.t.Helper()
	c := &calls{callee: map[uint32]string{}}
	for f := range ssautil.AllFunctions(x.ld.Prog) {
		if f.String() == "example.com/fx."+name && f.Blocks != nil {
			for in, site := range flow.Build(f, nil, flow.Opts{FieldPaths: true, ClosureFlow: true}).Sites {
				if to := in.Common().StaticCallee(); to != nil {
					c.callee[site] = to.Name()
				}
			}
		}
	}
	c.view = x.fn("example.com/fx." + name)
	return c
}

// sources lists the calls of a source whose result reaches a node for which
// at holds, in the order of the source text.
func (c *calls) sources(at func(n uint32) bool) string {
	var out []string
	for _, s := range c.f.Sites {
		name := c.callee[s.CgfSite]
		if !strings.HasPrefix(name, "src") {
			continue
		}
		for n := range c.f.Nodes {
			if at(uint32(n)) && c.flowsTo(s.Results[0], uint32(n), map[uint32]bool{}) {
				out = append(out, name)
				break
			}
		}
	}
	return strings.Join(out, " ")
}

// shown lists the sources that come to an argument of show.
func (c *calls) shown() string {
	args := map[uint32]bool{}
	for _, s := range c.f.Sites {
		if c.callee[s.CgfSite] == "show" {
			args[s.Args[0]] = true
		}
	}
	return c.sources(func(n uint32) bool { return args[n] })
}

// inCells lists the sources whose result is stored to a cell.
func (c *calls) inCells() string {
	from := map[uint32]bool{}
	for _, s := range c.steps(fpb.Op_OP_STORE, "deref") {
		from[s.From] = true
	}
	return c.sources(func(n uint32) bool { return from[n] })
}

// checkShown compares what comes to show with the wanted sources, and gives
// the functions for more checks: a function goes into a package once.
func checkShown(t *testing.T, x *fixture, want map[string]string) map[string]*calls {
	t.Helper()
	out := map[string]*calls{}
	for name, w := range want {
		c := x.calls(name)
		if got := c.shown(); got != w {
			t.Errorf("%s: %q comes to show, want %q\n%s", name, got, w, c.text())
		}
		out[name] = c
	}
	return out
}

func (c *calls) text() string {
	return Text(&fpb.FlowPackage{Strings: c.p.Strings, Types: c.p.Types, Fields: c.p.Fields, Consts: c.p.Consts,
		Callees: c.p.Callees, Functions: []*fpb.FlowFunction{c.f}})
}

// A read of a variable that a function literal captures sees the last write on
// its path, also in another block and after a call.
func TestReadOfCapturedVariableSeesItsWrite(t *testing.T) {
	x := load(t, variablesHeader+`
func OtherBlock() error {
	err := srcA()
	if err != nil {
		return err
	}
	defer func() { _ = err }()
	err = srcB()
	if err != nil {
		show(err)
	}
	return nil
}

func AfterCall() error {
	err := srcA()
	defer func() { _ = err }()
	done()
	err = srcB()
	done()
	show(err)
	return nil
}

func Join(c bool) {
	err := srcA()
	defer func() { _ = err }()
	if c {
		err = srcB()
	} else {
		err = srcC()
	}
	done()
	show(err)
}

func KeepsOnOnePath(c bool) {
	err := srcA()
	defer func() { _ = err }()
	if c {
		err = srcB()
	}
	show(err)
}

func Loop(n int) {
	err := srcA()
	defer func() { _ = err }()
	for i := 0; i < n; i++ {
		show(err)
		err = srcB()
	}
	err = srcC()
}

func Text(c bool) {
	s := srcText()
	defer func() { _ = s }()
	s = srcMore()
	done()
	show(s)
}

func Unset() {
	var err error
	defer func() { _ = err }()
	show(err)
	err = srcA()
	_ = err
}
`)
	checkShown(t, x, map[string]string{
		"OtherBlock":     "srcB",
		"AfterCall":      "srcB",
		"Join":           "srcB srcC",
		"KeepsOnOnePath": "srcA srcB",
		"Loop":           "srcA srcB",
		"Text":           "srcMore",
		"Unset":          "",
	})
}

// A function literal that writes the variable first reads its own write, and
// it sees only the values that the variable can have after the capture.
func TestFunctionLiteralSeesTheValuesAfterTheCapture(t *testing.T) {
	x := load(t, variablesHeader+`
func WritesFirst(t *tx) error {
	err := srcA()
	if err != nil {
		return err
	}
	defer func() {
		if err = srcB(); err != nil {
			show(err)
		}
	}()
	return nil
}

func Before(c bool) {
	err := srcA()
	err = srcB()
	defer func() { show(err) }()
	err = srcC()
}

func NilAtCapture() error {
	err := srcA()
	if err != nil {
		return err
	}
	defer func() { show(err) }()
	return nil
}

func NotNilAtCapture() error {
	err := srcA()
	if err == nil {
		return nil
	}
	defer func() { show(err) }()
	return nil
}
`)
	// in the literal: its own write only
	checkShown(t, x, map[string]string{"WritesFirst$1": "srcB"})
	// in the function: the cell that the deferred literal reads holds the write
	// that is current when the function ends
	for name, want := range map[string]string{
		"WritesFirst": "", "Before": "srcC", "NilAtCapture": "", "NotNilAtCapture": "srcA",
	} {
		v := x.calls(name)
		if got := v.inCells(); got != want {
			t.Errorf("%s: the cell holds %q, want %q\n%s", name, got, want, v.text())
		}
	}
}

// A call that can run a function literal that writes the variable ends the
// order: the read after it sees the cell, with the writes of both functions.
func TestWriteOfAFunctionLiteralEndsTheOrder(t *testing.T) {
	x := load(t, variablesHeader+`
// the literal goes to another function, which can run it now or later
func Handed() {
	err := srcA()
	later(func() { err = nil })
	show(err)
}

func HandedThenCall() {
	var err error
	later(func() { err = nil })
	err = srcA()
	done()
	show(err)
}

// a write after the call hides both
func HandedThenWrite() {
	err := srcA()
	_ = do(func() error { err = nil; return nil })
	err = srcB()
	show(err)
}

// the literal runs in this call and at no other time
func Direct() {
	err := srcA()
	func() { err = nil }()
	err = srcB()
	done()
	show(err)
}

func DirectRead() {
	err := srcA()
	func() { err = nil }()
	show(err)
}

// a deferred literal runs when the function ends
func Deferred() {
	err := srcA()
	defer func() { err = nil }()
	err = srcB()
	done()
	show(err)
}

// a literal inside a literal
func Nested() {
	err := srcA()
	func() {
		later(func() { err = nil })
	}()
	err = srcB()
	done()
	show(err)
}

func Goroutine(c chan int) {
	var err error
	go func() { err = nil; c <- 1 }()
	err = srcA()
	<-c
	show(err)
}
`)
	for _, w := range []struct {
		name, shown string
		cell        bool // the read is a load of the cell
	}{
		{"Handed", "srcA", true},
		{"HandedThenCall", "srcA", true},
		{"HandedThenWrite", "srcB", false},
		{"Direct", "srcB", false},
		{"DirectRead", "srcA", true},
		{"Deferred", "srcB", false},
		{"Nested", "srcA srcB", true},
		{"Goroutine", "srcA", true},
	} {
		v := x.calls(w.name)
		if got := len(v.steps(fpb.Op_OP_LOAD, "deref")) > 0; got != w.cell {
			t.Errorf("%s: loads the cell = %v, want %v\n%s", w.name, got, w.cell, v.text())
		}
		if got := v.shown(); got != w.shown {
			t.Errorf("%s: %q comes to show, want %q\n%s", w.name, got, w.shown, v.text())
		}
	}
}

// A named result of a function with a deferred call stays in memory too.
func TestNamedResultWithDeferIsAPlainVariable(t *testing.T) {
	x := load(t, variablesHeader+`
func Named(t *tx) (n int, err error) {
	defer t.Rollback()
	if err = srcA(); err != nil {
		return 0, err
	}
	if err = srcB(); err != nil {
		show(err)
		return 0, err
	}
	return 1, t.Commit()
}

type closer interface{ Close() }

// no known function that the deferred call can run stops a panic
func NamedUnknown(c closer) (err error) {
	defer c.Close()
	if err = srcA(); err != nil {
		return err
	}
	err = srcB()
	return nil
}

func NamedStop() (err error) {
	defer func() { _ = recover() }()
	if err = srcA(); err != nil {
		return err
	}
	err = srcB()
	return nil
}

func NamedStopByDefer() (err error) {
	defer func() { defer recover() }()
	if err = srcA(); err != nil {
		return err
	}
	err = srcB()
	return nil
}


func NamedMap(t *tx) (m map[string]string, err error) {
	defer t.Rollback()
	m = srcMap()
	m["k"] = srcText()
	done()
	show(m["k"])
	m = nil
	return m, nil
}

func NamedPointer(t *tx) (p *struct{ s string }, err error) {
	defer t.Rollback()
	p = &struct{ s string }{}
	p.s = srcText()
	q := p
	done()
	show(q.s)
	return p, nil
}
`)
	fns := checkShown(t, x, map[string]string{"Named": "srcB", "NamedMap": "srcMap srcText", "NamedPointer": "srcText"})
	// the return after a recovered panic gives the value at the panic
	for name, want := range map[string]string{
		"Named": "", "NamedUnknown": "", "NamedStop": "srcA srcB", "NamedStopByDefer": "srcA srcB",
	} {
		v := fns[name]
		if v == nil {
			v = x.calls(name)
		}
		if got := v.inCells(); got != want {
			t.Errorf("%s: the cell holds %q, want %q\n%s", name, got, want, v.text())
		}
	}
}

// The objects that different return statements give are different objects.
func TestReturnedObjectsStayApart(t *testing.T) {
	x := load(t, variablesHeader+`
type row struct{ name string }

func Two(c bool) *row {
	a := &row{name: srcText()}
	if c {
		return a
	}
	b := &row{name: srcMore()}
	show(b.name)
	return b
}

func One(c bool) *row {
	a := &row{name: srcText()}
	if c {
		return nil
	}
	return a
}
`)
	fns := checkShown(t, x, map[string]string{"Two": "srcMore", "One": ""})
	if n := len(fns["Two"].f.Same); n != 0 {
		t.Errorf("Two: %d pairs of nodes are one object, want none\n%s", n, fns["Two"].text())
	}
	if n := len(fns["One"].f.Same); n != 1 {
		t.Errorf("One: %d pairs of nodes are one object, want the object and the result\n%s", n, fns["One"].text())
	}
}

// The branch of a validator call is found through the variable.
func TestGuardThroughANamedResult(t *testing.T) {
	x := load(t, variablesHeader+`
func check(string) error

func Checked(t *tx, id string) (err error) {
	defer t.Rollback()
	if err = check(id); err != nil {
		return err
	}
	show(id)
	return nil
}
`)
	v := x.calls("Checked")
	for _, s := range v.f.Steps {
		if s.Guard != nil && s.From == v.param(1) && s.Guard.Outcome == fpb.Outcome_OUTCOME_NIL {
			return
		}
	}
	t.Errorf("no guarded copy of the checked argument\n%s", v.text())
}

// A variable whose address goes anywhere else, and a captured variable that
// holds a reference, keep their loads.
func TestVariableThatOthersCanReachStaysACell(t *testing.T) {
	x := load(t, variablesHeader+`
func fill(*string)

func Passed() {
	s := srcText()
	fill(&s)
	show(s)
}

func CapturedMap() {
	m := srcMap()
	later(func() { m["k"] = "v" })
	done()
	show(m)
}
`)
	for name, v := range checkShown(t, x, map[string]string{"Passed": "srcText", "CapturedMap": "srcMap"}) {
		if len(v.steps(fpb.Op_OP_LOAD, "deref")) == 0 {
			t.Errorf("%s: no load of the cell\n%s", name, v.text())
		}
	}
}

// A compiled program reads a variable after the calls that stand beside it in
// one statement: it sees what a function literal wrote during such a call.
func TestReadBesideACall(t *testing.T) {
	x := load(t, variablesHeader+`
type reply struct { s string; err error }
func both(string, error) string
func with(string, func()) string
func first() string

func Return() (string, error) {
	out := srcText()
	return out, do(func() error { out = srcMore(); return nil })
}

func Argument() {
	out := srcText()
	show(both(out, do(func() error { out = srcMore(); return nil })))
}

func Assign() {
	out := srcText()
	a, err := out, do(func() error { out = srcMore(); return nil })
	_ = err
	show(a)
}

func Literal() {
	out := srcText()
	show(reply{out, do(func() error { out = srcMore(); return nil })})
}

// the call gets the value as an argument
func ItsArgument() {
	out := srcText()
	show(with(out, func() { out = srcMore() }))
}

// the call stands in the next statement
func Next() {
	out := srcText()
	a := out
	_ = do(func() error { out = srcMore(); return nil })
	show(a)
}

// no call after the read can write the variable
func CallFirst() {
	out := srcText()
	show(first() + out)
	_ = do(func() error { out = srcMore(); return nil })
}

// the call stands in a statement inside the statement of the read
func Inside() {
	out := srcText()
	if a := out; a != "" {
		_ = do(func() error { out = srcMore(); return nil })
		show(a)
	}
}
`)
	for name, want := range map[string]bool{
		"Return": true, "Argument": true, "Assign": true, "Literal": true,
		"ItsArgument": false, "Next": false, "CallFirst": false, "Inside": false,
	} {
		v := x.calls(name)
		got := false
		for _, s := range v.steps(fpb.Op_OP_LOAD, "deref") {
			got = got || v.p.Types[v.f.Nodes[s.From].Type] == "*string"
		}
		if got != want {
			t.Errorf("%s: reads the cell: %v, want %v\n%s", name, got, want, v.text())
		}
	}
}
