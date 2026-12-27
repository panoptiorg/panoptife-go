package flowir

import (
	"fmt"
	"testing"

	"github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// Entries are sorted by symbol; a symbol given twice keeps the positions both
// lists name, in either order, and loses its entry when none is left.
func TestAddUnusedArgs(t *testing.T) {
	for _, order := range [][]int{{0, 1, 2, 3, 4}, {4, 3, 2, 1, 0}} {
		calls := []struct {
			sym  string
			args []uint32
		}{
			{"b.F", []uint32{2, 0, 1}},
			{"a.G", []uint32{1}},
			{"b.F", []uint32{1, 2}},
			{"c.H", []uint32{0}},
			{"c.H", []uint32{1}},
		}
		p := NewPackage("dep", "test")
		p.AddUnusedArgs("z.Empty", nil)
		for _, i := range order {
			p.AddUnusedArgs(calls[i].sym, calls[i].args)
		}
		var got []string
		for _, u := range p.Proto().UnusedArgs {
			got = append(got, fmt.Sprint(p.Proto().Strings[u.Symbol], u.Args))
		}
		if fmt.Sprint(got) != "[a.G[1] b.F[1 2]]" {
			t.Errorf("order %v: %v", order, got)
		}
		if !hasFactKind(p.Proto().Manifest, flowirpb.FactKind_FACT_UNUSED_ARGS) {
			t.Errorf("order %v: no FACT_UNUSED_ARGS", order)
		}
	}
	if hasFactKind(NewPackage("dep", "test").Proto().Manifest, flowirpb.FactKind_FACT_UNUSED_ARGS) {
		t.Error("FACT_UNUSED_ARGS without an entry")
	}
}
