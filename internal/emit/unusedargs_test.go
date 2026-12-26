package emit

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

const unusedDepFixture = "../../fixtures/unuseddep/app"

// With --unused-args the Flow IR file of a dependency package states, for each
// function that in-scope code calls statically or reaches through dispatch,
// the arguments that its body never reads, in the catalog numbering (method:
// 0 = receiver). An argument read anywhere (a test, a closure, a call, a
// shadowing name) is not listed; a function that reads all its arguments gets
// no entry. Each symbol is the one the in-scope call sites name.
func TestUnusedArgs(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: unusedDepFixture, UnusedArgs: true})
	lib := fir["example.com/unuseddep/lib"]
	if lib == nil {
		t.Fatal("no Flow IR file for the dependency package")
	}
	if !hasFact(lib, fpb.FactKind_FACT_UNUSED_ARGS) {
		t.Error("the dependency file does not state FACT_UNUSED_ARGS")
	}
	if len(lib.Functions) != 0 {
		t.Errorf("the dependency file has %d function records; want none", len(lib.Functions))
	}
	got := map[string]string{}
	var order []string
	for _, u := range lib.UnusedArgs {
		got[lib.Strings[u.Symbol]] = fmt.Sprint(u.Args)
		order = append(order, lib.Strings[u.Symbol])
	}
	if !sort.StringsAreSorted(order) {
		t.Errorf("unused_args not sorted by symbol: %v", order)
	}
	want := map[string]string{
		"(example.com/unuseddep/lib.errDatabase).Getx": "[1 2 3]",
		"(*example.com/unuseddep/lib.Pool).Getx":       "[1 2]",
		"example.com/unuseddep/lib.Discard":            "[0 1]",
		"(example.com/unuseddep/lib.Unnamed).M":        "[0 1 2]",
		"example.com/unuseddep/lib.Ignore[string]":     "[0]",
		"example.com/unuseddep/lib.Ignore[int]":        "[0]",
		"example.com/unuseddep/lib.Hook":               "[0]",
	}
	for sym, args := range want {
		if got[sym] != args {
			t.Errorf("%s: unused args %q, want %q", sym, got[sym], args)
		}
	}
	for sym := range got {
		if _, ok := want[sym]; !ok {
			t.Errorf("%s: unexpected entry %s", sym, got[sym])
		}
	}
	app := fir["example.com/unuseddep/app"]
	if app == nil {
		t.Fatal("no Flow IR file for the app")
	}
	named := map[string]bool{}
	for _, c := range app.Callees {
		named[app.Strings[c.Symbol]] = true
		if c.Iid != "" && got[app.Strings[c.Symbol]] != "" {
			t.Errorf("%s has a record and an unused-args entry", app.Strings[c.Symbol])
		}
	}
	for sym := range got {
		if !named[sym] {
			t.Errorf("%s: no call site of the app names this symbol", sym)
		}
	}
	if app.UnusedArgs != nil || hasFact(app, fpb.FactKind_FACT_UNUSED_ARGS) {
		t.Error("the in-scope file states unused args")
	}
}

// Without --unused-args nothing changes: the same CGF and Flow IR bytes as a
// run without the pass, and no file for a dependency package that only the
// pass would write.
func TestUnusedArgsOffUnchanged(t *testing.T) {
	off := flowIRBytes(t, Options{RepoDir: unusedDepFixture})
	on := flowIRBytes(t, Options{RepoDir: unusedDepFixture, UnusedArgs: true})
	if _, ok := off["fir/example.com_unuseddep_lib.pb"]; ok {
		t.Error("a dependency file without the option")
	}
	for name, b := range off {
		if !bytes.Equal(b, on[name]) {
			t.Errorf("%s differs between the option off and on", name)
		}
	}
	if len(on) != len(off)+1 {
		t.Errorf("files: off %d, on %d; want one more file (the dependency package)", len(off), len(on))
	}
}

func hasFact(p *fpb.FlowPackage, k fpb.FactKind) bool {
	for _, f := range p.GetManifest().GetFacts() {
		if f == k {
			return true
		}
	}
	return false
}

// flowIRBytes runs the extraction and gives every file it writes (CGF and
// Flow IR) by name.
func flowIRBytes(t *testing.T, o Options) map[string][]byte {
	t.Helper()
	o.FlowIRDir = t.TempDir()
	o.OutDir = t.TempDir()
	runCGF(t, o)
	out := map[string][]byte{}
	for label, dir := range map[string]string{"fir": o.FlowIRDir, "cgf": o.OutDir} {
		files, _ := filepath.Glob(filepath.Join(dir, "*"))
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			out[label+"/"+filepath.Base(f)] = b
		}
	}
	return out
}
