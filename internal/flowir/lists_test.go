package flowir

import (
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/ssa"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

const listsSource = `package fx

func get(xs ...string)
func change(xs []string)

func Values(a, b string) { get(a, b) }

func Words() { get("x", "y") }

func None() { get() }

func OfCaller(xs []string) { get(xs...) }

func Variable(a, b string) {
	xs := []string{a, b}
	get(xs...)
	get(xs...)
}

func Longer(a, b string, more bool) {
	xs := []string{a}
	xs = append(xs, b)
	if more {
		xs = append(xs, "x")
	}
	get(xs...)
}

func Either(a, b string, more bool) {
	xs := []string{a, b}
	if more {
		xs = []string{a}
	}
	get(xs...)
}

func Others(a, b string, more bool) {
	xs := []string{a}
	if more {
		xs = []string{b}
	}
	get(xs...)
}

func Loop(a string, n int) {
	xs := []string{a}
	for i := 0; i < n; i++ {
		xs = append(xs, "x")
	}
	get(xs...)
}

func Unknown(a string, more []string) { get(append([]string{a}, more...)...) }

func Changed(a, b string) {
	xs := []string{a, b}
	xs[1] = a
	get(xs...)
}

func Part(a, b string) {
	xs := []string{a, b}
	get(xs[1:]...)
}

func ByCall(a string) {
	xs := []string{a}
	change(xs)
	get(xs...)
}

func ByFunction(a string) {
	xs := []string{a}
	f := func() { xs[0] = "" }
	f()
	get(xs...)
}

func Memory(a, b string) {
	xs := append(make([]string, 0, 4), a)
	ys := append(xs, b)
	_ = append(xs, a)
	get(ys...)
}

func EachTime(as []string) {
	for _, a := range as {
		get("x", a)
	}
}
`

// lists are the statements of the lists in the function: the parameters, the
// constants, and "+" when other values can follow.
func (v *view) lists() []string {
	var out []string
	for _, s := range v.f.Sites {
		for _, l := range s.Lists {
			var all []string
			for _, n := range l.Values {
				switch n := v.f.Nodes[n]; n.Kind {
				case fpb.NodeKind_NODE_PARAM:
					all = append(all, "ab"[n.Index:n.Index+1])
				case fpb.NodeKind_NODE_CONST:
					all = append(all, v.p.Consts[n.ConstText])
				default:
					all = append(all, "value")
				}
			}
			if l.More {
				all = append(all, "+")
			}
			out = append(out, strings.Join(all, " "))
		}
	}
	return out
}

func TestLists(t *testing.T) {
	x := load(t, listsSource)
	x.pkg.StepOrder, x.pkg.Checks = true, true
	x.pkg.HasRecord = func(fn *ssa.Function) bool { return fn.Blocks != nil || fn.Name() == "change" }
	for name, want := range map[string][]string{
		"Values":     {"a b"},
		"Words":      {"x y"},
		"None":       nil,
		"OfCaller":   nil,
		"Variable":   {"a b", "a b"},
		"Longer":     {"a b +"},
		"Either":     {"a +"},
		"Others":     nil,
		"Loop":       nil,
		"Unknown":    {"a +"},
		"Changed":    nil,
		"Part":       nil,
		"ByCall":     nil,
		"ByFunction": nil,
		"Memory":     nil,
		"EachTime":   {"x value"},
	} {
		if got := x.fn("example.com/fx." + name).lists(); !slices.Equal(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", name, got, want)
		}
	}
}
