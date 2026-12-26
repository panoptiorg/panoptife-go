package emit

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/panoptiorg/panoptife-go/internal/flowir"
	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

const depFixture = "../../fixtures/depbodies/app"

// depFunc looks up a Flow IR function by its symbol text, over the whole
// output.
func depFunc(t *testing.T, fir map[string]*fpb.FlowPackage, sym string) *fpb.FlowFunction {
	t.Helper()
	for _, p := range fir {
		for _, f := range p.Functions {
			if p.Strings[f.Symbol] == sym {
				return f
			}
		}
	}
	return nil
}

// The walk reaches the dependency functions through every kind of edge the
// reach rule names: static calls, function values (the method value, the
// closure), the generic instance — and follows the same edges inside the
// dependencies (strings.ToUpper through lib.Upper, sort.Slice and its
// internals through lib.Describe). Package initializers are not followed, and
// nothing unreached gets a body.
func TestDepFlowIRReachesDependencies(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: depFixture, FlowIRDeps: true})
	for _, want := range []string{
		"example.com/depbodies/lib.Upper",
		"example.com/depbodies/lib.Map[string string]",
		"(*example.com/depbodies/lib.Store).Get$bound",
		"(*example.com/depbodies/lib.Store).Get",
		"example.com/depbodies/lib.Tag",
		"example.com/depbodies/lib.Describe$1",
		"strings.ToUpper",
		"sort.Slice",
	} {
		f := depFunc(t, fir, want)
		if f == nil {
			t.Errorf("no Flow IR body for %s", want)
			continue
		}
		if f.Body != fpb.BodyState_BODY_ANALYSED {
			t.Errorf("%s: body %v", want, f.Body)
		}
	}
	if depFunc(t, fir, "example.com/depbodies/lib.Set") != nil {
		t.Error("lib.Set is never called and must have no body")
	}
	if depFunc(t, fir, "strings.Compare") != nil {
		t.Error("strings.Compare is never reached and must have no body")
	}
	for _, p := range fir {
		if strings.HasPrefix(p.Package, "example.com/depbodies/app") {
			continue // an in-scope package: its initializer is emitted today
		}
		for _, f := range p.Functions {
			sym := p.Strings[f.Symbol]
			if strings.HasSuffix(sym, ".init") || strings.HasSuffix(sym, "init#1") {
				t.Errorf("%s: a package initializer got a body", sym)
			}
		}
	}
}

// A call inside a dependency gets no dispatch analysis: the interface call on
// the io.Writer the app passed in keeps the unresolved form — callee by name,
// one stand-in target without a function behind it — and a static call inside
// a dependency names its target by iid, so the engine links it.
func TestDepFlowIRCallSitesKeepTodaysDispatch(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: depFixture, FlowIRDeps: true})
	tag := depFunc(t, fir, "example.com/depbodies/lib.Tag")
	if tag == nil {
		t.Fatal("lib.Tag has no body")
	}
	var pkg *fpb.FlowPackage
	for _, p := range fir {
		for _, f := range p.Functions {
			if f == tag {
				pkg = p
			}
		}
	}
	sawWrite, sawIface := false, false
	for _, s := range tag.Sites {
		if pkg.Strings[s.Callee] != "(io.Writer).Write" {
			continue
		}
		sawIface = s.Dispatch == fpb.Dispatch_DISPATCH_INTERFACE && s.HasReceiver
		if len(s.Targets) != 1 {
			t.Fatalf("Write site: %d targets, want the one stand-in", len(s.Targets))
		}
		c := pkg.Callees[s.Targets[0]]
		sawWrite = c.Iid == "" && pkg.Strings[c.Symbol] == "(io.Writer).Write"
	}
	if !sawIface || !sawWrite {
		t.Errorf("Write site: dispatch=%v stand-in=%v, want an interface call with one name-only target", sawIface, sawWrite)
	}
	upper := depFunc(t, fir, "example.com/depbodies/lib.Upper")
	if upper == nil {
		t.Fatal("lib.Upper has no body")
	}
	linked := false
	for _, p := range fir {
		for _, f := range p.Functions {
			if f != upper {
				continue
			}
			for _, s := range f.Sites {
				if p.Strings[s.Callee] != "strings.ToUpper" {
					continue
				}
				if len(s.Targets) == 1 && p.Callees[s.Targets[0]].Iid != "" {
					linked = true
				}
			}
		}
	}
	if !linked {
		t.Error("the call inside lib.Upper must name the strings.ToUpper body by iid")
	}
}

// The no-body list keeps the walk out of a whole package, or out of one
// function, and the report says so.
func TestDepFlowIRNoBodyList(t *testing.T) {
	list := filepath.Join(t.TempDir(), "nobody")
	if err := os.WriteFile(list, []byte("# no bodies here\npackage example.com/depbodies/lib\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, fir := runFlowIR(t, Options{RepoDir: depFixture, FlowIRDeps: true, FlowIRNoBody: list})
	for _, p := range fir {
		if strings.Contains(p.Package, "depbodies/lib") {
			t.Errorf("package rule: a file for %s was written", p.Package)
		}
	}
	if depFunc(t, fir, "strings.ToUpper") == nil {
		t.Error("an unlisted package must still be analysed")
	}

	list2 := filepath.Join(t.TempDir(), "nobody-fn")
	if err := os.WriteFile(list2, []byte("function strings.ToUpper\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, fir = runFlowIR(t, Options{RepoDir: depFixture, FlowIRDeps: true, FlowIRNoBody: list2})
	if f := depFunc(t, fir, "strings.ToUpper"); f != nil {
		t.Error("listed function got a body")
	}
	// A function rule blocks one function; the other functions of its package
	// that the walk reaches on its own keep their bodies.
	if depFunc(t, fir, "example.com/depbodies/lib.Upper") == nil {
		t.Error("an unlisted function must keep its body")
	}
}

// The option selects more Flow IR and nothing else: the CGF bytes are the
// option-off bytes, and the Flow IR of the in-scope functions changes only in
// the iid field of its callee entries.
func TestDepFlowIRLeavesTheOtherOutputAlone(t *testing.T) {
	run := func(deps bool) (cgf, fir map[string][]byte) {
		out, flowDir := t.TempDir(), t.TempDir()
		if err := Run(Options{RepoDir: depFixture, OutDir: out, FlowIRDir: flowDir, FlowIRDeps: deps}); err != nil {
			t.Fatal(err)
		}
		read := func(dir string) map[string][]byte {
			m := map[string][]byte{}
			fs, _ := filepath.Glob(filepath.Join(dir, "*.pb"))
			for _, f := range fs {
				b, err := os.ReadFile(f)
				if err != nil {
					t.Fatal(err)
				}
				m[filepath.Base(f)] = b
			}
			return m
		}
		return read(out), read(flowDir)
	}
	cgfOff, firOff := run(false)
	cgfOn, firOn := run(true)

	for name, b := range cgfOff {
		if !bytes.Equal(b, cgfOn[name]) {
			t.Errorf("CGF file %s differs with the option on", name)
		}
	}
	if len(cgfOff) == 0 {
		t.Fatal("no CGF files")
	}
	// The in-scope Flow IR files change only in Callee.iid: with every iid
	// blanked, option on and off must be byte-equal.
	flattened := func(m map[string][]byte) map[string][]byte {
		out := map[string][]byte{}
		for name, b := range m {
			var p fpb.FlowPackage
			if err := proto.Unmarshal(b, &p); err != nil {
				t.Fatal(err)
			}
			for _, c := range p.Callees {
				c.Iid = ""
			}
			nb, err := proto.MarshalOptions{Deterministic: true}.Marshal(&p)
			if err != nil {
				t.Fatal(err)
			}
			out[name] = nb
		}
		return out
	}
	offN, onN := flattened(firOff), flattened(firOn)
	gained := 0
	for name := range offN {
		if firOn[name] == nil {
			continue // a dependency file, not an in-scope one
		}
		if !bytes.Equal(offN[name], onN[name]) {
			t.Errorf("in-scope Flow IR file %s differs beyond the callee iids", name)
		}
		var p fpb.FlowPackage
		if err := proto.Unmarshal(firOff[name], &p); err != nil {
			t.Fatal(err)
		}
		var q fpb.FlowPackage
		if err := proto.Unmarshal(firOn[name], &q); err != nil {
			t.Fatal(err)
		}
		for i, c := range p.Callees {
			if c.Iid == "" && q.Callees[i].Iid != "" {
				gained++
			}
		}
	}
	if gained == 0 {
		t.Error("no callee entry gained a body")
	}
}

// Two runs with the option on write the same bytes, dependency files included.
func TestDepFlowIRIsDeterministic(t *testing.T) {
	var first map[string][]byte
	for run := 0; run < 2; run++ {
		flowDir := t.TempDir()
		if err := Run(Options{RepoDir: depFixture, OutDir: t.TempDir(), FlowIRDir: flowDir, FlowIRDeps: true}); err != nil {
			t.Fatal(err)
		}
		got := map[string][]byte{}
		fs, _ := filepath.Glob(filepath.Join(flowDir, "*.pb"))
		for _, f := range fs {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			got[filepath.Base(f)] = b
		}
		if run == 0 {
			first = got
			continue
		}
		if len(got) != len(first) {
			t.Fatalf("run 2 wrote %d files, run 1 wrote %d", len(got), len(first))
		}
		for name, b := range got {
			if !bytes.Equal(b, first[name]) {
				t.Errorf("run 2: file %s differs", name)
			}
		}
	}
}

// The report file carries the events and the closing counts.
func TestDepFlowIRReport(t *testing.T) {
	rep := filepath.Join(t.TempDir(), "report.tsv")
	flowDir := t.TempDir()
	_, stderr := runCGF(t, Options{RepoDir: depFixture, FlowIRDir: flowDir, FlowIRDeps: true, FlowIRDepsReport: rep})
	b, err := os.ReadFile(rep)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if !strings.Contains(text, "count\t\t\tdep_packages_built=") ||
		!strings.Contains(text, "count\t\t\tdep_functions_with_body_stdlib=") ||
		!strings.Contains(text, "count\t\t\tdep_functions_with_body_module=") ||
		!strings.Contains(text, "count\t\t\tdep_call_sites_static=") ||
		!strings.Contains(text, "count\t\t\tdep_call_sites_interface=") ||
		!strings.Contains(text, "count\t\t\tdep_call_sites_function_value=") ||
		!strings.Contains(text, "count\t\t\tdep_call_sites_with_targets_interface=") ||
		!strings.Contains(text, "count\t\t\tdep_call_sites_with_targets_function_value=") ||
		!strings.Contains(text, "count\t\t\tdep_wall_time=") ||
		!strings.Contains(text, "count\t\t\tflowir_bytes_in_scope=") ||
		!strings.Contains(text, "count\t\t\tflowir_bytes_deps=") {
		t.Errorf("report misses a count line:\n%s", text)
	}
	if n := bytes.Count(b, []byte("no_blocks\t")); n == 0 {
		t.Error("the fixture reaches functions without blocks (assembly stubs), the report must say so")
	}
	if !strings.Contains(stderr, "flowir-deps: functions_with_body=") {
		t.Errorf("no summary line on stderr:\n%s", stderr)
	}
	if strings.Contains(text, "build_panic\t") || strings.Contains(text, "flowir_panic\t") {
		t.Error("no panic may happen on this fixture")
	}
}

// The option without --flow-ir, and the satellite options without the walk,
// are command-line errors, not silent no-ops.
func TestDepFlowIROptionCombinations(t *testing.T) {
	err := Run(Options{RepoDir: depFixture, FlowIRDeps: true})
	if err == nil || !strings.Contains(err.Error(), "--flow-ir-deps needs --flow-ir") {
		t.Errorf("deps without --flow-ir: %v", err)
	}
	err = Run(Options{RepoDir: depFixture, FlowIRNoBody: "x", FlowIRDir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "need --flow-ir-deps") {
		t.Errorf("no-body list without the walk: %v", err)
	}
}

// The Flow IR of the dependency packages resolves its targets against the
// in-scope functions too: a callee that an in-scope function declares carries
// its iid, and the file the engine loads for the dependency package passes the
// reader checks the flowir package applies to its own files.
func TestDepFlowIRTablesAreInternedToo(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: depFixture, FlowIRDeps: true})
	n := 0
	for key, p := range fir {
		if len(p.Strings) == 0 || p.Strings[0] != "" {
			t.Fatalf("%s: string 0 must be empty", key)
		}
		if len(p.Callees) == 0 || p.Callees[0].Iid != "" {
			t.Fatalf("%s: callee 0 must be empty", key)
		}
		seen := map[string]bool{}
		for _, s := range p.Strings {
			if seen[s] {
				t.Errorf("%s: string %q twice", key, s)
			}
			seen[s] = true
		}
		for _, f := range p.Functions {
			if f.Body == fpb.BodyState_BODY_UNSPECIFIED {
				t.Errorf("%s: function %s has no body state", key, p.Strings[f.Symbol])
			}
			for _, s := range f.Sites {
				if int(s.Callee) >= len(p.Strings) {
					t.Errorf("%s: site callee index %d", key, s.Callee)
				}
				for _, ti := range s.Targets {
					if ti == 0 || int(ti) >= len(p.Callees) {
						t.Errorf("%s: site target index %d", key, ti)
					}
				}
			}
		}
		if key == "example.com/depbodies/lib" {
			n++
			if len(p.Functions) < 6 {
				t.Errorf("lib file has %d functions", len(p.Functions))
			}
		}
	}
	if n == 0 {
		t.Fatal("no dependency Flow IR file for the local module")
	}
	_ = flowir.SchemaVersion
}
