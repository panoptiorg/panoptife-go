package flowir

import (
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

const panicsSrc = `package fx

func show(any)
func cond() bool

func Data(x string)  { panic("bad " + x) }
func Constant(string) { panic("bad") }
func Calls(x string) { Data(x) }
func ByValue(f func(string), x string) { f(x) }
func OtherValue(f func(string) int, x string) { f(x) }

func Stops(x string) {
	n := 0
	defer func() { n++; show(recover()) }()
	Data(x)
}

func StopsHere(x string) (err any) {
	defer keep(&err)
	Data(x)
	return nil
}

func keep(err *any) { *err = recover() }

func Late(x string) {
	Data(x)
	defer keep(new(any))
}

func Maybe(x string) {
	defer func() {
		if cond() {
			show(recover())
		}
	}()
	Data(x)
}

func Two(x string) {
	defer func() { show(recover()) }()
	defer keep(new(any))
	Data(x)
}

func Again(x string) {
	defer func() { panic(recover()) }()
	Data(x)
}

func Goroutine(x string) { go Data(x) }

func Must(x string, err error) string {
	if err != nil {
		panic(err)
	}
	return x
}

func UsesMust(x string) string { return Must(x, nil) }
`

func loadPanics(t *testing.T) *fixture {
	x := load(t, panicsSrc)
	var fns []*ssa.Function
	for f := range ssautil.AllFunctions(x.ld.Prog) {
		if f.Package() != nil && f.Package().Pkg.Path() == "example.com/fx" {
			fns = append(fns, f)
		}
	}
	x.pkg.Panics = FindPanics(fns, func(_ *ssa.Function, ci ssa.CallInstruction) []*ssa.Function {
		return []*ssa.Function{ci.Common().StaticCallee()}
	})
	return x
}

func TestWhichFunctionsEndWithAPanic(t *testing.T) {
	x := loadPanics(t)
	var got []string
	for f := range x.pkg.Panics.ends {
		got = append(got, strings.TrimPrefix(f.String(), "example.com/fx."))
	}
	slices.Sort(got)
	want := []string{"Again", "Again$1", "ByValue", "Calls", "Data", "Late", "Maybe", "Must", "UsesMust"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// panicNodes gives the nodes of a function that hold a panic: the result of
// the function after its declared ones, and the pending panic that it reads.
func (v *view) panicNodes(declared, params uint32) (out, pending uint32) {
	out, pending = none, none
	for i, n := range v.f.Nodes {
		switch {
		case n.Kind == fpb.NodeKind_NODE_RETURN && n.Index == declared:
			out = uint32(i)
		case n.Kind == fpb.NodeKind_NODE_PARAM && n.Index == params:
			pending = uint32(i)
		}
	}
	return out, pending
}

func TestPanicIsOneMoreResult(t *testing.T) {
	x := loadPanics(t)
	data := x.fn("example.com/fx.Data")
	out, _ := data.panicNodes(0, 1)
	if out == none || !data.flowsTo(data.param(0), out, map[uint32]bool{}) {
		t.Errorf("the panic does not leave the function\n%s", Text(data.p))
	}
	calls := x.fn("example.com/fx.Calls")
	out, _ = calls.panicNodes(0, 1)
	if s := calls.f.Sites[0]; len(s.Results) != 1 || !calls.flowsTo(s.Results[0], out, map[uint32]bool{}) {
		t.Errorf("the panic of the callee does not leave the function\n%s", Text(calls.p))
	}
	// the declared result is still the value of the call
	uses := x.fn("example.com/fx.UsesMust")
	results := uses.f.Sites[0].Results
	value, _ := uses.panicNodes(0, 9)
	out, _ = uses.panicNodes(1, 9)
	if len(results) != 2 || !uses.reads(value, results[0]) || !uses.reads(out, results[1]) || uses.reads(value, results[1]) {
		t.Errorf("the results of the call are mixed\n%s", Text(uses.p))
	}
	for _, name := range []string{"Constant", "OtherValue", "Goroutine"} {
		f := x.fn("example.com/fx." + name)
		if out, _ := f.panicNodes(0, 9); out != none {
			t.Errorf("%s has a result for a panic\n%s", name, Text(f.p))
		}
	}
}

// The pending panic is one more captured variable of a literal, and one more
// parameter of a function without captured variables.
func TestRecoverGetsThePanic(t *testing.T) {
	x := loadPanics(t)
	stops := x.fn("example.com/fx.Stops")
	if out, _ := stops.panicNodes(0, 1); out != none {
		t.Errorf("the panic leaves a function that stops it\n%s", Text(stops.p))
	}
	var captured []uint32
	for _, s := range stops.f.Steps {
		if c, ok := s.Content.GetC().(*fpb.Content_Capture); ok {
			captured = append(captured, c.Capture)
			if c.Capture == 1 && !stops.flowsTo(stops.f.Sites[1].Results[0], s.From, map[uint32]bool{}) {
				t.Errorf("the literal does not get the panic\n%s", Text(stops.p))
			}
		}
	}
	if !slices.Equal(captured, []uint32{0, 1}) {
		t.Errorf("captured variables %v, want the counter and the panic\n%s", captured, Text(stops.p))
	}
	here := x.fn("example.com/fx.StopsHere")
	if args := here.f.Sites[0].Args; len(args) != 2 || !here.flowsTo(here.f.Sites[1].Results[0], args[1], map[uint32]bool{}) {
		t.Errorf("the deferred function does not get the panic\n%s", Text(here.p))
	}
	keep := x.fn("example.com/fx.keep")
	if _, pending := keep.panicNodes(9, 1); pending == none {
		t.Errorf("the deferred function has no parameter for the panic\n%s", Text(keep.p))
	}
}

func TestWhichDeferGetsThePanic(t *testing.T) {
	x := loadPanics(t)
	late := x.fn("example.com/fx.Late")
	if out, _ := late.panicNodes(0, 1); out == none {
		t.Errorf("a panic before the defer statement does not leave the function\n%s", Text(late.p))
	}
	if maybe, _ := x.fn("example.com/fx.Maybe").panicNodes(0, 1); maybe == none {
		t.Error("a deferred function that does not always call recover stops each panic")
	}
	// the last deferred function runs first and stops the panic
	two := x.fn("example.com/fx.Two")
	panicked := two.f.Sites[len(two.f.Sites)-1].Results[0]
	for _, s := range two.f.Steps {
		if _, ok := s.Content.GetC().(*fpb.Content_Capture); ok && two.flowsTo(panicked, s.From, map[uint32]bool{}) {
			t.Errorf("the first deferred function gets the panic\n%s", Text(two.p))
		}
	}
	if args := two.f.Sites[1].Args; !two.flowsTo(panicked, args[len(args)-1], map[uint32]bool{}) {
		t.Errorf("the last deferred function does not get the panic\n%s", Text(two.p))
	}
	// a deferred function that panics itself
	again := x.fn("example.com/fx.Again")
	out, _ := again.panicNodes(0, 1)
	if s := again.f.Sites[0]; len(s.Results) != 1 || !again.flowsTo(s.Results[0], out, map[uint32]bool{}) {
		t.Errorf("the panic of the deferred function does not leave the function\n%s", Text(again.p))
	}
}
