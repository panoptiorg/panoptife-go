package flow

import (
	"strings"
	"testing"

	"golang.org/x/tools/go/ssa/ssautil"

	"github.com/panoptiorg/panoptife-go/internal/loader"
)

// TestFieldNamesStable: the key struct and the value struct of a map both
// hold the field Rate of a parameter's element at field 0, read twice, so
// the sink's path-variant [0] is reached through Rate and through
// AverageInterestRate from the same source. The path is the
// identity; the name it reports must not depend on the order in which the
// sources are walked, so every build gives the same names.
func TestFieldNamesStable(t *testing.T) {
	ld, err := loader.Load("testdata/mappaths", "./...", false, true, false, nil)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	var names []string
	for i := 0; i < 40; i++ {
		var got []string
		for f := range ssautil.AllFunctions(ld.Prog) {
			if f.String() != "example.com/mappaths.Agg" || f.Blocks == nil {
				continue
			}
			res := Build(f, nil, Opts{FieldPaths: true, ClosureFlow: true, ContainerWrites: true, LibraryWriteback: true, SurfaceReads: true})
			for _, v := range res.Flow.Vertices {
				if len(v.FieldPath) > 0 && strings.HasPrefix(v.Type, "[]map[") {
					got = append(got, strings.Join(v.FieldNames, "."))
				}
			}
		}
		if len(got) == 0 {
			t.Fatal("no path-variant of the sink argument")
		}
		if names == nil {
			names = got
			continue
		}
		if strings.Join(got, " ") != strings.Join(names, " ") {
			t.Fatalf("build %d gives names %q, build 0 gave %q", i, got, names)
		}
	}
	// among the fields that one source reaches a path through, the
	// smallest name names its variant
	if want := "AverageInterestRate Type ProductType"; strings.Join(names, " ") != want {
		t.Errorf("names %q, want %q", names, want)
	}
}
