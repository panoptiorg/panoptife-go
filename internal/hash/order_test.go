package hash

import (
	"math/rand"
	"sort"
	"testing"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

// TestFuncLessTotal: FuncLess is a strict order on the functions of a
// program, two functions that tie on it have the same printed body, and a
// sort with it gives one sequence whatever the input order.
func TestFuncLessTotal(t *testing.T) {
	var fns []*ssa.Function
	for _, dir := range []string{"testdata/order", "testdata/instances"} {
		cfg := &packages.Config{Dir: dir, Mode: packages.LoadAllSyntax}
		pkgs, err := packages.Load(cfg, "./...")
		if err != nil {
			t.Fatalf("load %s: %v", dir, err)
		}
		prog, _ := ssautil.AllPackages(pkgs, ssa.InstantiateGenerics)
		prog.Build()
		for fn := range ssautil.AllFunctions(prog) {
			fns = append(fns, fn)
		}
	}
	// pairs with other FQNs are ordered by the FQN alone
	byFQN := map[string][]*ssa.Function{}
	for _, fn := range fns {
		byFQN[FQN(fn)] = append(byFQN[FQN(fn)], fn)
	}
	sameFQN := 0
	for _, group := range byFQN {
		for i, a := range group {
			for _, b := range group[i+1:] {
				ab, ba := FuncLess(a, b), FuncLess(b, a)
				if ab && ba {
					t.Fatalf("%s and %s: each is less than the other", a, b)
				}
				if !ab && !ba && bodyText(a) != bodyText(b) {
					t.Errorf("%s and %s tie with different bodies", a, b)
				}
				sameFQN++
			}
		}
	}
	if sameFQN == 0 {
		t.Fatal("no two functions share an FQN: the test checks nothing")
	}
	key := func(s []*ssa.Function) []string {
		out := make([]string, len(s))
		for i, fn := range s {
			out[i] = FQN(fn) + "\x00" + position(fn) + "\x00" + bodyText(fn)
		}
		return out
	}
	var want []string
	r := rand.New(rand.NewSource(1))
	for n := 0; n < 20; n++ {
		s := append([]*ssa.Function(nil), fns...)
		r.Shuffle(len(s), func(i, j int) { s[i], s[j] = s[j], s[i] })
		sort.Slice(s, func(i, j int) bool { return FuncLess(s[i], s[j]) })
		got := key(s)
		if want == nil {
			want = got
			continue
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("shuffle %d: position %d is %q, was %q", n, i, got[i], want[i])
			}
		}
	}
	t.Logf("%d functions, %d pairs share an FQN", len(fns), sameFQN)
}
