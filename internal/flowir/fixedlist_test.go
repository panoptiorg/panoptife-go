package flowir

import (
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/ssa"
)

const fixedListSource = `package fx

import (
	"fmt"
	"strings"
)

var words = []string{"x", "y"}

func sink(s string) {}

func get(xs []string, s string) bool { return len(xs) > 0 }

func Use(s string) { get(words, s) }

func Loop(s string) {
	for _, w := range words {
		if w == s {
			sink(s)
		}
	}
}

func LoopNot(s string) {
	for i := range words {
		if s != words[i] {
			continue
		}
		sink(s)
	}
}

func LoopOther(s string) {
	for _, w := range words {
		if w != s {
			sink(s)
		}
	}
}

func Texts() error {
	return fmt.Errorf("not one of %v: %s", words, strings.Join(words, ", "))
}
`

// Use gives the variable to a function, and each program of the table adds one
// more use of the variable.
func TestFixedList(t *testing.T) {
	for _, c := range []struct {
		name, code string
		fixed      bool
	}{
		{"only read", "", true},
		{"element", "func E() string { return words[1] }", true},
		{"given to a reader", "func has(xs []string) string { return xs[0] }\nfunc G() { has(words) }", true},
		{"copied", "func C() []string { return append([]string{}, words...) }", true},
		{"appended", "func A(s string) { words = append(words, s) }", false},
		{"element written", "func W(s string) { words[0] = s }", false},
		{"set again", "func S() { words = []string{\"z\"} }", false},
		{"address", "func P() *[]string { return &words }", false},
		{"element address", "func Q() *string { return &words[0] }", false},
		{"a part", "func T() []string { return words[1:] }", false},
		{"returned", "func R() []string { return words }", false},
		{"stored", "var other []string\nfunc O() { other = words }", false},
		{"given to a writer", "func set(xs []string, s string) { xs[0] = s }\nfunc G(s string) { set(words, s) }", false},
		{"in an unknown call", "func V(f func([]string)) { f(words) }", false},
		{"in an interface", "func I() any { return words }", false},
	} {
		x := load(t, fixedListSource+c.code+"\n")
		x.pkg.StepOrder, x.pkg.Checks = true, true
		x.pkg.HasRecord = func(fn *ssa.Function) bool { return fn.Blocks != nil }
		var want []string
		if c.fixed {
			want = []string{"x y"}
		}
		if got := x.fn("example.com/fx.Use").lists(); !slices.Equal(got, want) {
			t.Errorf("%s: lists %q, want %q", c.name, got, want)
		}
		if _, got := x.sinkArgs("example.com/fx.Loop"); !sameBools(got, []bool{c.fixed}) {
			t.Errorf("%s: the loop has a test: %v, want %v", c.name, got, c.fixed)
		}
	}
	// one value is no constant
	x := load(t, strings.Replace(fixedListSource, `"x", "y"}`, `"x", strings.ToLower("Y")}`, 1))
	if _, got := x.sinkArgs("example.com/fx.Loop"); !sameBools(got, []bool{false}) {
		t.Errorf("a value that is no constant: %v", got)
	}
	// another package outside of the build can write an exported variable
	x = load(t, strings.ReplaceAll(fixedListSource, "words", "Words"))
	if _, got := x.sinkArgs("example.com/fx.Loop"); !sameBools(got, []bool{false}) {
		t.Errorf("an exported variable: %v", got)
	}
	// both ways to write the comparison, and the wrong side of it
	x = load(t, fixedListSource)
	for name, want := range map[string]bool{"LoopNot": true, "LoopOther": false} {
		if v, got := x.sinkArgs("example.com/fx." + name); !sameBools(got, []bool{want}) {
			t.Errorf("%s: %v, want %v\n%s", name, got, want, Text(v.p))
		}
	}
}

func TestLookupOfBool(t *testing.T) {
	x := load(t, `package fx

var allowed = map[string]bool{"a": true, "b": false}
var grown = map[string]bool{}

func sink(s string) {}

func Return(s string) {
	if !allowed[s] {
		return
	}
	sink(s)
}

func Other(s string) {
	if allowed[s] {
		return
	}
	sink(s)
}

func Grown(s string) {
	if grown[s] {
		sink(s)
	}
}

func Add(s string) { grown[s] = true }
`)
	for name, want := range map[string]bool{"Return": true, "Other": false, "Grown": false} {
		if v, got := x.sinkArgs("example.com/fx." + name); !sameBools(got, []bool{want}) {
			t.Errorf("%s: %v, want %v\n%s", name, got, want, Text(v.p))
		}
	}
}
