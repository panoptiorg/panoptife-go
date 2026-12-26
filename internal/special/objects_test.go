package special

import (
	"go/types"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/ssa"
)

// typesOf lists the known types of the objects of a copy.
func typesOf(c *Copy) string {
	var out []string
	for _, t := range c.Types {
		out = append(out, strings.ReplaceAll(types.TypeString(t, nil), "p.", ""))
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// The callers that give the same type of writer share a copy of the helper. In
// it the type is known.
func TestCopiesForTheTypeOfAnObject(t *testing.T) {
	const src = `
type writer interface{ Write([]byte) (int, error) }
type own struct{}
func (*own) Write(p []byte) (int, error) { return 0, nil }
type other struct{ to writer }
func (o other) Write(p []byte) (int, error) { return 0, nil }
func print(w writer, text string) // code outside the program: it calls w.Write
func helper(w writer, text string) { print(w, text) }
func outer(w writer) { helper(w, "outer") }
func maybe(w writer) { if w == nil { w = other{} }; print(w, "") }
func one() { helper(&own{}, input()) }
func two() { helper(&own{}, input()) }
func three() { helper(other{}, input()) }
func four(w writer) { helper(w, input()) }
func five() { outer(&own{}) }
func six() { maybe(nil) }`
	objectsOf = func(ci ssa.CallInstruction) []ssa.Value {
		if f := ci.Common().StaticCallee(); f != nil && f.Name() == "print" {
			return ci.Common().Args[:1]
		}
		return nil
	}
	defer func() { objectsOf = nil }()
	_, _, copies, _ := find(t, common+src, 64)
	var got []string
	for _, c := range copies {
		got = append(got, c.Fn.Name()+"("+typesOf(c)+")")
	}
	slices.Sort(got)
	want := []string{"helper(*own)", "helper(other)", "maybe(other)", "outer()"}
	if !slices.Equal(got, want) {
		t.Errorf("the copies %q, want %q", got, want)
	}
	objectsOf = nil
	if _, _, copies, _ = find(t, common+src, 64); len(copies) != 1 || copies[0].Fn.Name() != "maybe" {
		t.Errorf("without the objects: %d copies, want only the one of maybe", len(copies))
	}
}
