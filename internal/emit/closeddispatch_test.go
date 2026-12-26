package emit

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/panoptiorg/panoptife-go/internal/flowir"
	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// ifaceSites spells each interface call in package pkg as "<function>:
// <callee> closed=<bool> targets=<n> standin=<bool>", sorted; standin says that
// a target has no iid and is named as the interface method.
func ifaceSites(t *testing.T, fir map[string]*fpb.FlowPackage, pkg string) []string {
	t.Helper()
	p := fir[pkg]
	if p == nil {
		t.Fatalf("no Flow IR file for %s", pkg)
	}
	var out []string
	for _, f := range p.Functions {
		sym := p.Strings[f.Symbol]
		for _, s := range f.Sites {
			if s.Dispatch != fpb.Dispatch_DISPATCH_INTERFACE {
				continue
			}
			callee := p.Strings[s.Callee]
			standin := false
			for _, ti := range s.Targets {
				c := p.Callees[ti]
				if c.Iid == "" && p.Strings[c.Symbol] == callee {
					standin = true
				}
			}
			out = append(out, fmt.Sprintf("%s: %s closed=%v targets=%d standin=%v",
				sym[strings.LastIndex(sym, ".")+1:], callee[strings.LastIndex(callee, ".")+1:], s.Closed, len(s.Targets), standin))
		}
	}
	sort.Strings(out)
	return out
}

// With --closed-dispatch an interface call whose targets are every function
// it can reach in the program of the main packages lists them without the
// stand-in entry, and a call that no type of the program implements lists
// none (Empty: the only implementation is in a package that no main
// imports). Opened (a type that dependency code makes), Generic (a generic
// type has the method), Embedded (a method of an embedded interface value)
// and Unseen (a type of the program that VTA does not see at the call) stay
// open.
func TestClosedDispatch(t *testing.T) {
	cgf, fir := runFlowIR(t, Options{RepoDir: "../../fixtures/closedispatch/app", ClosedDispatch: true})
	got := ifaceSites(t, fir, "example.com/cdapp/lib")
	want := []string{
		"Closed: Exec closed=true targets=1 standin=false",
		"Embedded: Show closed=false targets=1 standin=true",
		"Empty: BuildWhere closed=true targets=0 standin=false",
		"Generic: List closed=false targets=2 standin=true",
		"Opened: Query closed=false targets=2 standin=true",
		"Unseen: Name closed=false targets=1 standin=true",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("interface sites:\n got  %q\n want %q", got, want)
	}
	if !hasFact(fir["example.com/cdapp/lib"], fpb.FactKind_FACT_CLOSED_DISPATCH) {
		t.Error("the lib file does not state FACT_CLOSED_DISPATCH")
	}
	// the CGF keeps the stand-in: it does not change with the Flow IR
	for _, f := range cgf["example.com/cdapp/lib"].GetFunctions() {
		for _, cs := range f.GetFlow().GetCallsites() {
			name := cs.CalleeFqn[strings.LastIndex(cs.CalleeFqn, ".")+1:]
			switch {
			case strings.HasSuffix(f.Fqn, ".Empty") && name == "BuildWhere" && len(cs.CalleeIids) != 1:
				t.Errorf("CGF Empty: %d callee iids, want the stand-in only", len(cs.CalleeIids))
			case strings.HasSuffix(f.Fqn, ".Closed") && name == "Exec" && len(cs.CalleeIids) != 2:
				t.Errorf("CGF Closed: %d callee iids, want the target and the stand-in", len(cs.CalleeIids))
			}
		}
	}
}

// Without the option, and in a program that is not whole (no main package,
// one that loads plugins, or one whose runtime is not loaded), every interface
// call keeps the stand-in.
func TestClosedDispatchOpen(t *testing.T) {
	for _, c := range []struct {
		name, dir, pkg string
		on             bool
	}{
		{"off", "../../fixtures/closedispatch/app", "example.com/cdapp/lib", false},
		{"no main", "../../fixtures/closedispatch/nomain", "example.com/cdnomain/lib", true},
		{"plugin", "../../fixtures/closedispatch/plug", "example.com/cdplug", true},
		{"runtime not loaded", "../../fixtures/closedispatch/bare", "example.com/cdbare", true},
	} {
		_, fir := runFlowIR(t, Options{RepoDir: c.dir, ClosedDispatch: c.on})
		for _, line := range ifaceSites(t, fir, c.pkg) {
			if strings.Contains(line, "closed=true") || !strings.Contains(line, "standin=true") {
				t.Errorf("%s: %s", c.name, line)
			}
		}
		for path, p := range fir {
			if hasFact(p, fpb.FactKind_FACT_CLOSED_DISPATCH) {
				t.Errorf("%s: %s states FACT_CLOSED_DISPATCH", c.name, path)
			}
		}
	}
}

// A cgstore snapshot has the targets of the CGF only, so a run with the Flow IR
// does not replay it: the second run builds the call graph again and gives the
// same files and closed sites as the first.
func TestClosedDispatchWithStore(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := filepath.Join(t.TempDir(), "cd")
	if err := os.CopyFS(root, os.DirFS("../../fixtures/closedispatch")); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "."},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "fixture"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	o := Options{RepoDir: filepath.Join(root, "app"), CgStoreDir: t.TempDir(), ClosedDispatch: true}
	type run struct {
		cgf map[string][]byte
		fir map[string][]byte
		log string
	}
	once := func() run {
		o.OutDir, o.FlowIRDir = t.TempDir(), t.TempDir()
		pkgs, log := runCGF(t, o)
		r := run{cgf: map[string][]byte{}, fir: map[string][]byte{}, log: log}
		for path, cp := range pkgs {
			r.cgf[path], _ = proto.MarshalOptions{Deterministic: true}.Marshal(cp)
		}
		files, _ := filepath.Glob(filepath.Join(o.FlowIRDir, "*.pb"))
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			r.fir[filepath.Base(f)] = b
		}
		return r
	}
	live := once()
	if !strings.Contains(live.log, "dispatch[vta]") {
		t.Fatalf("first run should build the graph live:\n%s", live.log)
	}
	again := once()
	if !strings.Contains(again.log, "dispatch[vta]") {
		t.Fatalf("a run with the Flow IR must not replay the snapshot:\n%s", again.log)
	}
	if l := line(t, again.log, "closed-dispatch:"); !strings.Contains(l, "closed=1 (stand-in left out)") || !strings.Contains(l, "closed=1 (no entry)") {
		t.Errorf("closed census of the second run %q", l)
	}
	for _, m := range []struct {
		name string
		a, b map[string][]byte
	}{{"CGF", live.cgf, again.cgf}, {"Flow IR", live.fir, again.fir}} {
		if len(m.a) == 0 || len(m.a) != len(m.b) {
			t.Fatalf("%s file count %d vs %d", m.name, len(m.a), len(m.b))
		}
		for k, x := range m.a {
			if !bytes.Equal(x, m.b[k]) {
				t.Errorf("%s %s: the second run differs from the first", m.name, k)
			}
		}
	}
}

// closedRun runs the frontend with ClosedDispatch on dir (scope "" = all) and
// gives its interface sites in pkg ("" = none) and its closed-dispatch
// census line.
func closedRun(t *testing.T, dir, scope, pkg string, offTags, buildTags []string) ([]string, string) {
	t.Helper()
	o := Options{RepoDir: dir, Scope: scope, ClosedDispatch: true, ClosedDispatchOffTags: offTags, ClosedDispatchBuildTags: buildTags, FlowIRDir: t.TempDir()}
	_, log := runCGF(t, o)
	files, _ := filepath.Glob(filepath.Join(o.FlowIRDir, "*.pb"))
	fir := map[string]*fpb.FlowPackage{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		p, err := flowir.Read(b)
		if err != nil {
			t.Fatal(err)
		}
		fir[p.Package] = p
	}
	// every census line: the counts or the reason, then the lists
	census := line(t, log, "closed-dispatch:")
	for _, l := range strings.Split(log, "\n") {
		if strings.HasPrefix(l, "closed-dispatch:") && l != census {
			census += "\n" + l
		}
	}
	if pkg == "" {
		return nil, census
	}
	return ifaceSites(t, fir, pkg), census
}

// Calls that the targets do not cover keep the stand-in: calls in generic
// bodies (their interface is not one type), an interface value read from
// another one's memory through unsafe, and methods promoted from an embedded
// field (a wrapper runs). A program whose build leaves out a file with types
// by a custom tag closes nothing. Main packages out of scope are looked at:
// cmd/b brings in extra, whose Put keeps Sink.Put open.
func TestClosedDispatchKeptOpen(t *testing.T) {
	for _, c := range []struct{ name, dir, scope, pkg, census string }{
		// the instance Gen[int] calls a plain interface that no type
		// implements: it is closed; the generic bodies are not
		{"generic bodies", "../../fixtures/closedispatch/gen", "", "example.com/cdgen", "closed=0 (stand-in left out), sites with no implementation closed=1"},
		{"unsafe and promoted", "../../fixtures/closedispatch/unsafe/app", "", "example.com/cduapp", "closed=0 (stand-in left out), sites with no implementation closed=0"},
		{"unsafe forms", "../../fixtures/closedispatch/unsafe2", "", "example.com/cdunsafe2", "closed=0 (stand-in left out), sites with no implementation closed=0"},
		{"reflect.NewAt", "../../fixtures/closedispatch/newat", "", "example.com/cdnewat", "the program calls reflect.NewAt in example.com/cdnewat"},
		// a dependency's NewAt over a type it names keeps that interface
		// open; its NewAt with a run-time type closes Getter (no entry)
		{"dependency reflect.NewAt", "../../fixtures/closedispatch/newatdep/app", "", "example.com/cdnaapp", "closed=0 (stand-in left out), sites with no implementation closed=1"},
		// prod.go (tag prod) declares a Put method: Sink.Put stays open
		{"custom build tag", "../../fixtures/closedispatch/tags", "", "example.com/cdtags/lib", "closed=0 (stand-in left out), sites with no implementation closed=0"},
		{"main out of scope", "../../fixtures/closedispatch/scope", "./cmd/a,./lib", "example.com/cdscope/lib", "closed=0 (stand-in left out), sites with no implementation closed=0"},
	} {
		sites, census := closedRun(t, c.dir, c.scope, c.pkg, nil, nil)
		if !strings.Contains(census, c.census) {
			t.Errorf("%s: census %q, want %q", c.name, census, c.census)
		}
		if len(sites) == 0 {
			t.Errorf("%s: no interface site", c.name)
		}
		for _, s := range sites {
			if strings.Contains(s, "closed=true") && s != "Gen[int]: Get closed=true targets=0 standin=false" && s != "G: Get closed=true targets=0 standin=false" {
				t.Errorf("%s: %s", c.name, s)
			}
		}
	}
	// the whole scope of the same repository loads every main package
	if _, census := closedRun(t, "../../fixtures/closedispatch/scope", "", "example.com/cdscope/lib", nil, nil); strings.Contains(census, "no site is closed") {
		t.Errorf("scope ./...: %s", census)
	}
}

// Code that a build of the repository can have but the load does not: a
// file left out by a tag that imports a package the program does not have,
// or that has a struct type with an embedded field; a main package that only
// a tag or cgo files make; a module root above the repository directory; a
// go.work; another module of the same tree that uses this one. A left-out
// file that only declares methods keeps the interfaces that those methods
// can satisfy open, in a dependency too.
func TestClosedDispatchOtherBuilds(t *testing.T) {
	const prodImport = "//go:build prod\n\npackage main\n\nimport _ \"example.com/cdscope/extra\"\n"
	for _, c := range []struct {
		name, sub, scope string
		files            map[string]string
		census           string
	}{
		{"tagged file with only an import", "", "./cmd/a,./lib", map[string]string{
			"cmd/b/main.go": "", // removed
			"cmd/a/prod.go": prodImport,
		}, "cmd/a/prod.go by a tag"},
		{"go:build decides over +build", "", "./cmd/a,./lib", map[string]string{
			"cmd/b/main.go": "",
			"cmd/a/prod.go": "//go:build prod\n// +build ignore\n\npackage main\n\nimport _ \"example.com/cdscope/extra\"\n",
		}, "cmd/a/prod.go by a tag"},
		{"cgo off", "", "./cmd/a,./lib", map[string]string{
			"cmd/b/main.go": "",
			"cmd/a/pure.go": "//go:build !cgo\n\npackage main\n\nimport _ \"example.com/cdscope/extra\"\n",
		}, "cmd/a/pure.go by a tag"},
		{"main only with a tag", "", "./cmd/a,./lib", map[string]string{
			"cmd/b/main.go": "//go:build prod\n\npackage main\n\nimport (\n\t\"example.com/cdscope/lib\"\n\t_ \"example.com/cdscope/extra\"\n)\n\nfunc main() { lib.Run(\"b\") }\n",
		}, "cmd/b/main.go by a tag"},
		{"main with only cgo files", "", "./cmd/a,./lib", map[string]string{
			"cmd/b/main.go": "package main\n\n// int one(void) { return 1; }\nimport \"C\"\n\nimport (\n\t\"example.com/cdscope/lib\"\n\t_ \"example.com/cdscope/extra\"\n)\n\nfunc main() { _ = C.one(); lib.Run(\"b\") }\n",
		}, "closed=0 (stand-in left out), sites with no implementation closed=0"},
		{"repository directory below the module root", "cmd/a", "", nil, "closed=0 (stand-in left out), sites with no implementation closed=0"},
		{"go.work", "", "", map[string]string{"../go.work": "go 1.25\n\nuse ./scope\n"}, "a go.work outside the repository's module roots"},
		// a workspace at the module root with a module that does not use
		// this one: the build is the load
		{"go.work at the module root", "", "", map[string]string{
			"go.work":      "go 1.25\n\nuse (\n\t.\n\t./tool // helper\n)\n",
			"tool/go.mod":  "module example.com/tool\n\ngo 1.25\n",
			"tool/tool.go": "package tool\n\nimport \"fmt\"\n\nfunc Hi() { fmt.Println(\"hi\") }\n",
		}, "closed=0 (stand-in left out), sites with no implementation closed=0"},
		// tool imports lib with no require line: its binaries use this code
		{"go.work module that imports this one", "", "", map[string]string{
			"go.work":      "go 1.25\n\nuse (\n\t.\n\t./tool\n)\n",
			"tool/go.mod":  "module example.com/tool\n\ngo 1.25\n",
			"tool/main.go": "package main\n\nimport \"example.com/cdscope/lib\"\n\nfunc main() { lib.Run(\"t\") }\n",
		}, "imports example.com/cdscope/lib"},
		{"go.work module outside its directory", "", "", map[string]string{
			"go.work":         "go 1.25\n\nuse (\n\t.\n\t../tool\n)\n",
			"../tool/go.mod":  "module example.com/tool\n\ngo 1.25\n",
			"../tool/tool.go": "package tool\n",
		}, "uses a module outside its directory"},
		// a nested use-module whose path starts with this module's path
		// imports its own packages: they are not this module's, and the
		// module adds no main package
		{"go.work module nested under this module's path", "", "", map[string]string{
			"go.work":       "go 1.25\n\nuse (\n\t.\n\t./pkg/v2\n)\n",
			"pkg/v2/go.mod": "module example.com/cdscope/pkg/v2\n\ngo 1.25\n",
			"pkg/v2/a/a.go": "package a\n\nimport \"example.com/cdscope/pkg/v2/b\"\n\nvar N = b.N\n",
			"pkg/v2/b/b.go": "package b\n\nvar N = 1\n",
		}, "closed=0 (stand-in left out), sites with no implementation closed=0"},
		// the same module importing the outer one is a user of this code
		{"go.work module nested under this module's path that imports it", "", "", map[string]string{
			"go.work":       "go 1.25\n\nuse (\n\t.\n\t./pkg/v2\n)\n",
			"pkg/v2/go.mod": "module example.com/cdscope/pkg/v2\n\ngo 1.25\n",
			"pkg/v2/a/a.go": "package a\n\nimport _ \"example.com/cdscope/lib\"\n",
		}, "imports example.com/cdscope/lib"},
		// a main of a nested module that imports none of the repository's
		// modules is another program: left out, and named
		{"nested module main that imports none of this module", "", "", map[string]string{
			"tools/gen/go.mod":  "module example.com/gen\n\ngo 1.22\n",
			"tools/gen/main.go": "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"gen example.com/cdscope/lib\") }\n",
		}, "main packages of nested modules left out, as they import none of the repository's modules (1): tools/gen"},
		// the same when its path starts with this module's path and it
		// imports its own package: that package is its own, not this
		// module's (the longest module path owns it)
		{"nested module main under this module's path", "", "", map[string]string{
			"tools/gen/go.mod":     "module example.com/cdscope/tools/gen\n\ngo 1.25.6\n\nrequire github.com/x/y v1.0.0\n",
			"tools/gen/main.go":    "package main\n\nimport \"example.com/cdscope/tools/gen/parse\"\n\nfunc main() { parse.Run() }\n",
			"tools/gen/parse/p.go": "package parse\n\nfunc Run() {}\n",
		}, "main packages of nested modules left out, as they import none of the repository's modules (1): tools/gen"},
		// a go.work joins modules with no require line: in the nested
		// module, or in a directory between the root and it, it brings
		// in ext, which calls this module's lib with gen's T
		{"nested module main with its own go.work", "", "", map[string]string{
			"ext/go.mod":        "module example.com/ext\n\ngo 1.22\n",
			"ext/ext.go":        "package ext\n\nimport \"example.com/cdscope/lib\"\n\nfunc Run(k lib.Sink) { lib.Reg = k; lib.Run(\"x\") }\n",
			"tools/gen/go.mod":  "module example.com/gen\n\ngo 1.22\n",
			"tools/gen/go.work": "go 1.22\n\nuse (\n\t.\n\t../../ext\n\t../..\n)\n",
			"tools/gen/main.go": "package main\n\nimport \"example.com/ext\"\n\ntype T struct{}\n\nfunc (T) Put(string) {}\n\nfunc main() { ext.Run(T{}) }\n",
		}, "the main package in "},
		{"nested module main under a go.work between", "", "", map[string]string{
			"ext/go.mod":        "module example.com/ext\n\ngo 1.22\n",
			"ext/ext.go":        "package ext\n\nimport \"example.com/cdscope/lib\"\n\nfunc Run(k lib.Sink) { lib.Reg = k; lib.Run(\"x\") }\n",
			"tools/go.work":     "go 1.22\n\nuse (\n\t./gen\n\t../ext\n\t..\n)\n",
			"tools/gen/go.mod":  "module example.com/gen\n\ngo 1.22\n",
			"tools/gen/main.go": "package main\n\nimport \"example.com/ext\"\n\ntype T struct{}\n\nfunc (T) Put(string) {}\n\nfunc main() { ext.Run(T{}) }\n",
		}, "the main package in "},
		// one that imports this module refuses
		{"nested module main that imports this module", "", "", map[string]string{
			"tools/gen/go.mod":  "module example.com/gen\n\ngo 1.22\n\nrequire example.com/cdscope v0.0.0\n\nreplace example.com/cdscope => ../..\n",
			"tools/gen/main.go": "package main\n\nimport \"example.com/cdscope/lib\"\n\ntype T struct{}\n\nfunc (T) Put(string) {}\n\nfunc main() { lib.Reg = T{}; lib.Run(\"g\") }\n",
		}, "the main package in "},
		// a go.mod before go 1.17 does not list the modules it reaches
		// through others: one of them can import this module
		{"nested module main with an old go.mod", "", "", map[string]string{
			"tools/gen/go.mod":  "module example.com/gen\n\ngo 1.16\n",
			"tools/gen/main.go": "package main\n\nfunc main() {}\n",
		}, "the main package in "},
		// a local replace can put this module's code under another path
		{"nested module main with a local replace", "", "", map[string]string{
			"tools/gen/go.mod":  "module example.com/gen\n\ngo 1.22\n\nrequire example.com/other v0.0.0\n\nreplace example.com/other => ../../lib\n",
			"tools/gen/main.go": "package main\n\nfunc main() {}\n",
		}, "the main package in "},
		// the go command takes an absolute use path as it is ($TOP is the
		// test's directory above the repository)
		{"go.work module outside its directory by an absolute path", "", "", map[string]string{
			"go.work":         "go 1.25\n\nuse (\n\t.\n\t$TOP/tool\n)\n",
			"../tool/go.mod":  "module example.com/tool\n\ngo 1.25\n",
			"../tool/main.go": "package main\n\nimport \"example.com/cdscope/lib\"\n\nfunc main() { lib.Run(\"t\") }\n",
		}, "uses a module outside its directory ("},
		// the binaries are never built with prod: its file does not count,
		// and Run's call (no implementation in the program) is closed
		{"off tag", "", "./cmd/a,./lib", map[string]string{
			"cmd/b/main.go": "",
			"cmd/a/prod.go": prodImport,
		}, "closed=0 (stand-in left out), sites with no implementation closed=1"},
		{"sibling module that uses this one", "", "", map[string]string{
			"../.git/HEAD":    "ref: refs/heads/main\n",
			"../other/go.mod": "module example.com/other\n\ngo 1.25\n\nrequire example.com/cdscope v0.0.0\n\nreplace example.com/cdscope => ../scope\n",
		}, "the module "},
		// wrap promotes Put from Sink: no reason to close nothing
		{"tagged file with an embedded field", "", "", map[string]string{
			"lib/emb.go": "//go:build prod\n\npackage lib\n\ntype wrap struct{ *Sink }\n",
		}, "closed=0 (stand-in left out), sites with no implementation closed=0"},
		// Other comes from the dot import: resolved there, its Put opens Sink
		{"tagged file with a dot import", "", "", map[string]string{
			"lib/emb.go":     "//go:build prod\n\npackage lib\n\nimport . \"example.com/cdscope/extra\"\n\ntype wrap struct{ Other }\n",
			"extra/other.go": "package extra\n\ntype Other struct{}\n",
		}, "closed=0 (stand-in left out), sites with no implementation closed=0"},
		// extra.Gone exists only in extra's own prod file: not resolved
		{"tagged file that embeds a type of another tagged file", "", "", map[string]string{
			"lib/emb.go":         "//go:build prod\n\npackage lib\n\nimport \"example.com/cdscope/extra\"\n\ntype wrap struct{ extra.Gone }\n",
			"extra/gone_prod.go": "//go:build prod\n\npackage extra\n\ntype Gone struct{}\n\nfunc (Gone) Put(string) {}\n",
		}, "embeds a type that is not resolved"},
		// a tagged method of p.Q reaches x.T, which embeds p.Q and has Flush
		{"tagged method promoted into another package", "", "", map[string]string{
			"cmd/b/main.go": "",
			"lib/lib.go":    "package lib\n\nimport \"fmt\"\n\ntype Sink interface {\n\tPut(s string)\n\tFlush()\n}\n\nvar Reg Sink\n\nfunc Run(s string) {\n\tif Reg != nil {\n\t\tReg.Put(s)\n\t}\n\tfmt.Println(s)\n}\n",
			"cmd/a/main.go": "package main\n\nimport (\n\t\"example.com/cdscope/lib\"\n\t_ \"example.com/cdscope/x\"\n)\n\nfunc main() { lib.Run(\"a\") }\n",
			"p/q.go":        "package p\n\ntype Q struct{ N int }\n",
			"p/q_prod.go":   "//go:build prod\n\npackage p\n\nimport \"fmt\"\n\nfunc (Q) Put(s string) { fmt.Println(s) }\n",
			"x/x.go":        "package x\n\nimport (\n\t\"example.com/cdscope/lib\"\n\t\"example.com/cdscope/p\"\n)\n\ntype T struct{ p.Q }\n\nfunc (T) Flush() {}\n\nfunc init() {\n\tvar v any = T{}\n\tif s, ok := v.(lib.Sink); ok {\n\t\tlib.Reg = s\n\t}\n}\n",
		}, "closed=0 (stand-in left out), sites with no implementation closed=0"},
		// the same through an alias receiver
		{"tagged method on an alias promoted into another package", "", "", map[string]string{
			"cmd/b/main.go": "",
			"lib/lib.go":    "package lib\n\nimport \"fmt\"\n\ntype Sink interface {\n\tPut(s string)\n\tFlush()\n}\n\nvar Reg Sink\n\nfunc Run(s string) {\n\tif Reg != nil {\n\t\tReg.Put(s)\n\t}\n\tfmt.Println(s)\n}\n",
			"cmd/a/main.go": "package main\n\nimport (\n\t\"example.com/cdscope/lib\"\n\t_ \"example.com/cdscope/x\"\n)\n\nfunc main() { lib.Run(\"a\") }\n",
			"p/q.go":        "package p\n\ntype Q struct{ N int }\n\ntype A = Q\n",
			"p/q_prod.go":   "//go:build prod\n\npackage p\n\nimport \"fmt\"\n\nfunc (A) Put(s string) { fmt.Println(s) }\n",
			"x/x.go":        "package x\n\nimport (\n\t\"example.com/cdscope/lib\"\n\t\"example.com/cdscope/p\"\n)\n\ntype T struct{ p.Q }\n\nfunc (T) Flush() {}\n\nfunc init() {\n\tvar v any = T{}\n\tif s, ok := v.(lib.Sink); ok {\n\t\tlib.Reg = s\n\t}\n}\n",
		}, "closed=0 (stand-in left out), sites with no implementation closed=0"},
		// the embedding type is itself in a tagged file of another package
		{"tagged method promoted into a tagged type", "", "", map[string]string{
			"cmd/b/main.go": "",
			"lib/lib.go":    "package lib\n\nimport \"fmt\"\n\ntype Sink interface {\n\tPut(s string)\n\tFlush()\n}\n\nvar Reg Sink\n\nfunc Run(s string) {\n\tif Reg != nil {\n\t\tReg.Put(s)\n\t}\n\tfmt.Println(s)\n}\n",
			"cmd/a/main.go": "package main\n\nimport (\n\t\"example.com/cdscope/lib\"\n\t_ \"example.com/cdscope/x\"\n)\n\nfunc main() { lib.Run(\"a\") }\n",
			"p/q.go":        "package p\n\ntype Q struct{ N int }\n",
			"p/q_prod.go":   "//go:build prod\n\npackage p\n\nimport \"fmt\"\n\nfunc (Q) Put(s string) { fmt.Println(s) }\n",
			"x/x.go":        "package x\n\nimport (\n\t_ \"example.com/cdscope/lib\"\n\t_ \"example.com/cdscope/p\"\n)\n",
			"x/x_prod.go":   "//go:build prod\n\npackage x\n\nimport (\n\t\"example.com/cdscope/lib\"\n\t\"example.com/cdscope/p\"\n)\n\ntype T2 struct{ p.Q }\n\nfunc (T2) Flush() {}\n\nfunc init() {\n\tvar v any = T2{}\n\tif s, ok := v.(lib.Sink); ok {\n\t\tlib.Reg = s\n\t}\n}\n",
		}, "closed=0 (stand-in left out), sites with no implementation closed=0"},
		{"nested module in a directory named with _", "", "", map[string]string{
			".git/HEAD":     "ref: refs/heads/main\n",
			"_tools/go.mod": "module example.com/tools\n\ngo 1.25\n\nrequire example.com/cdscope v0.0.0\n\nreplace example.com/cdscope => ../\n",
		}, "the module "},
		// dev.go (!prod) gives B a Put that makes T1's Put ambiguous; a prod
		// build drops it, and A's Put is promoted to T1
		{"dropped method unmasks a promoted one", "", "", map[string]string{
			"cmd/b/main.go": "",
			"lib/lib.go":    "package lib\n\nimport \"fmt\"\n\ntype Sink interface {\n\tPut(s string)\n\tFlush()\n}\n\nvar Reg Sink\n\nfunc Run(s string) {\n\tif Reg != nil {\n\t\tReg.Put(s)\n\t}\n\tfmt.Println(s)\n}\n",
			"cmd/a/main.go": "package main\n\nimport (\n\t\"example.com/cdscope/lib\"\n\t_ \"example.com/cdscope/p\"\n)\n\nfunc main() { lib.Run(\"a\") }\n",
			"p/p.go":        "package p\n\nimport (\n\t\"fmt\"\n\n\t\"example.com/cdscope/lib\"\n)\n\ntype A struct{}\n\nfunc (A) Put(s string) { fmt.Println(s) }\n\ntype B struct{}\n\ntype T1 struct {\n\tA\n\tB\n}\n\nfunc (T1) Flush() {}\n\nfunc init() {\n\tvar v any = T1{}\n\tif s, ok := v.(lib.Sink); ok {\n\t\tlib.Reg = s\n\t}\n}\n",
			"p/dev.go":      "//go:build !prod\n\npackage p\n\nfunc (B) Put(s string) {}\n",
		}, "closed=0 (stand-in left out), sites with no implementation closed=0"},
		// the go command builds _cmd/b when its path is given
		{"main package in a directory named with _", "", "./cmd/a,./lib", map[string]string{
			"cmd/b/main.go":  "",
			"_cmd/b/main.go": "package main\n\nimport (\n\t\"example.com/cdscope/lib\"\n\t_ \"example.com/cdscope/extra\"\n)\n\nfunc main() { lib.Run(\"b\") }\n",
		}, "closed=0 (stand-in left out), sites with no implementation closed=0"},
		// a prod build names another package's backend as Backend; Wrapper
		// embeds it
		{"tag swaps a type through an alias", "", "", map[string]string{
			"cmd/b/main.go":  "",
			"lib/lib.go":     "package lib\n\nimport \"fmt\"\n\ntype Sink interface {\n\tPut(s string)\n\tFlush()\n}\n\nvar Reg Sink\n\nfunc Run(s string) {\n\tif Reg != nil {\n\t\tReg.Put(s)\n\t}\n\tfmt.Println(s)\n}\n",
			"cmd/a/main.go":  "package main\n\nimport (\n\t\"example.com/cdscope/lib\"\n\t_ \"example.com/cdscope/x\"\n)\n\nfunc main() { lib.Run(\"a\") }\n",
			"store/store.go": "package store\n\nimport \"fmt\"\n\ntype Disk struct{}\n\nfunc (Disk) Put(s string) { fmt.Println(s) }\n",
			"x/x.go":         "package x\n\nimport (\n\t\"example.com/cdscope/lib\"\n\t_ \"example.com/cdscope/store\"\n)\n\ntype memBackend struct{}\n\ntype Wrapper struct{ Backend }\n\nfunc (Wrapper) Flush() {}\n\nfunc init() {\n\tvar v any = Wrapper{}\n\tif s, ok := v.(lib.Sink); ok {\n\t\tlib.Reg = s\n\t}\n}\n",
			"x/dev.go":       "//go:build !prod\n\npackage x\n\ntype Backend = memBackend\n",
			"x/prod.go":      "//go:build prod\n\npackage x\n\nimport \"example.com/cdscope/store\"\n\ntype Backend = store.Disk\n",
		}, "closed=0 (stand-in left out), sites with no implementation closed=0"},
		// a prod build redefines store.Backend2; x.W2 embeds it
		{"tag swaps a struct embedded in another package", "", "", map[string]string{
			"cmd/b/main.go":  "",
			"lib/lib.go":     "package lib\n\nimport \"fmt\"\n\ntype Sink interface {\n\tPut(s string)\n\tFlush()\n}\n\nvar Reg Sink\n\nfunc Run(s string) {\n\tif Reg != nil {\n\t\tReg.Put(s)\n\t}\n\tfmt.Println(s)\n}\n",
			"cmd/a/main.go":  "package main\n\nimport (\n\t\"example.com/cdscope/lib\"\n\t_ \"example.com/cdscope/x\"\n)\n\nfunc main() { lib.Run(\"a\") }\n",
			"store/store.go": "package store\n\nimport \"fmt\"\n\ntype memBackend struct{}\n\ntype diskBackend struct{}\n\nfunc (diskBackend) Put(s string) { fmt.Println(s) }\n",
			"store/dev.go":   "//go:build !prod\n\npackage store\n\ntype Backend2 struct{ memBackend }\n",
			"store/prod.go":  "//go:build prod\n\npackage store\n\ntype Backend2 struct{ diskBackend }\n",
			"x/x.go":         "package x\n\nimport (\n\t\"example.com/cdscope/lib\"\n\t\"example.com/cdscope/store\"\n)\n\ntype W2 struct{ store.Backend2 }\n\nfunc (W2) Flush() {}\n\nfunc init() {\n\tvar v any = W2{}\n\tif s, ok := v.(lib.Sink); ok {\n\t\tlib.Reg = s\n\t}\n}\n",
		}, "closed=0 (stand-in left out), sites with no implementation closed=0"},
		// a prod build takes Dump away from api.Base, so impl.T implements
		// lib.Sink there; the call is on Sink's own method
		{"tag changes an embedded interface", "", "", map[string]string{
			"cmd/b/main.go": "",
			"lib/lib.go":    "package lib\n\nimport (\n\t\"fmt\"\n\n\t\"example.com/cdscope/api\"\n)\n\ntype Sink interface {\n\tapi.Base\n\tFlush(s string)\n}\n\nvar Reg Sink\n\nfunc Run(s string) {\n\tif Reg != nil {\n\t\tReg.Flush(s)\n\t}\n\tfmt.Println(s)\n}\n",
			"api/dev.go":    "//go:build !prod\n\npackage api\n\ntype Base interface {\n\tPut(s string)\n\tDump() string\n}\n",
			"api/prod.go":   "//go:build prod\n\npackage api\n\ntype Base interface{ Put(s string) }\n",
			"impl/impl.go":  "package impl\n\nimport (\n\t\"fmt\"\n\n\t\"example.com/cdscope/lib\"\n)\n\ntype T struct{}\n\nfunc (T) Put(s string) {}\n\nfunc (T) Flush(s string) { fmt.Println(s) }\n\nfunc init() {\n\tvar v any = T{}\n\tif s, ok := v.(lib.Sink); ok {\n\t\tlib.Reg = s\n\t}\n}\n",
			"cmd/a/main.go": "package main\n\nimport (\n\t\"example.com/cdscope/lib\"\n\t_ \"example.com/cdscope/impl\"\n)\n\nfunc main() { lib.Run(\"a\") }\n",
		}, "closed=0 (stand-in left out), sites with no implementation closed=0"},
		// api.Arg is string in a prod build: impl.T implements lib.Sink there
		{"tag changes a type in an interface's signature", "", "./cmd/a,./lib,./impl,./api", map[string]string{
			"cmd/b/main.go": "",
			"cmd/a/main.go": "package main\n\nimport (\n\t\"example.com/cdscope/lib\"\n\t_ \"example.com/cdscope/impl\"\n)\n\nfunc main() { lib.Run(\"a\") }\n",
			"api/dev.go":    "//go:build !prod\n\npackage api\n\ntype Arg = int\n",
			"api/prod.go":   "//go:build prod\n\npackage api\n\ntype Arg = string\n",
			"api/api.go":    "package api\n",
			"lib/lib.go":    "package lib\n\nimport (\n\t\"fmt\"\n\n\t\"example.com/cdscope/api\"\n)\n\ntype Sink interface{ Put(x api.Arg) }\n\nvar Reg Sink\n\nfunc Run(s string) {\n\tif Reg != nil {\n\t\tvar a api.Arg\n\t\tReg.Put(a)\n\t}\n\tfmt.Println(s)\n}\n",
			"impl/impl.go":  "package impl\n\nimport (\n\t\"fmt\"\n\n\t\"example.com/cdscope/lib\"\n)\n\ntype T struct{}\n\nfunc (T) Put(s string) { fmt.Println(s) }\n\nfunc init() {\n\tvar v any = T{}\n\tif s, ok := v.(lib.Sink); ok {\n\t\tlib.Reg = s\n\t}\n}\n",
		}, "closed=0 (stand-in left out), sites with no implementation closed=0"},
		// the same from the other side: impl.T.Put takes api.Arg
		{"tag changes a type in a method's signature", "", "./cmd/a,./lib,./impl,./api", map[string]string{
			"cmd/b/main.go": "",
			"cmd/a/main.go": "package main\n\nimport (\n\t\"example.com/cdscope/lib\"\n\t_ \"example.com/cdscope/impl\"\n)\n\nfunc main() { lib.Run(\"a\") }\n",
			"api/dev.go":    "//go:build !prod\n\npackage api\n\ntype Arg = int\n",
			"api/prod.go":   "//go:build prod\n\npackage api\n\ntype Arg = string\n",
			"api/api.go":    "package api\n",
			"impl/impl.go":  "package impl\n\nimport (\n\t\"fmt\"\n\n\t\"example.com/cdscope/api\"\n\t\"example.com/cdscope/lib\"\n)\n\ntype T struct{}\n\nfunc (T) Put(x api.Arg) { fmt.Println(x) }\n\nfunc init() {\n\tvar v any = T{}\n\tif s, ok := v.(lib.Sink); ok {\n\t\tlib.Reg = s\n\t}\n}\n",
		}, "closed=0 (stand-in left out), sites with no implementation closed=0"},
		{".git in the module root", "", "", map[string]string{".git/HEAD": "ref: refs/heads/main\n"}, "closed=0 (stand-in left out), sites with no implementation closed=0"},
		{"sibling module in a directory named with _", "", "", map[string]string{
			"../.git/HEAD":     "ref: refs/heads/main\n",
			"../_other/go.mod": "module example.com/other\n\ngo 1.25\n\nrequire example.com/cdscope v0.0.0\n\nreplace example.com/cdscope => ../scope\n",
		}, "the module "},
		{"dependency tagged file with a method", "", "", map[string]string{
			"go.mod":        "module example.com/cdscope\n\ngo 1.25\n\nrequire example.com/cdsdep v0.0.0\n\nreplace example.com/cdsdep => ../dep\n",
			"lib/lib.go":    "package lib\n\nimport \"example.com/cdsdep\"\n\ntype Sink interface{ Put(s string) }\n\nvar Reg Sink\n\nfunc Run(s string) {\n\tif Reg != nil {\n\t\tReg.Put(s)\n\t}\n\tdep.Note(s)\n}\n",
			"../dep/go.mod": "module example.com/cdsdep\n\ngo 1.25\n", "../dep/dep.go": "package dep\n\nimport \"fmt\"\n\nfunc Note(s string) { fmt.Println(s) }\n",
			"../dep/prod.go": "//go:build prod\n\npackage dep\n\nimport \"fmt\"\n\ntype sink struct{}\n\nfunc (sink) Put(s string) { fmt.Println(s) }\n",
		}, "closed=0 (stand-in left out), sites with no implementation closed=0"},
		{"dependency tagged file with an import the program has not", "", "", map[string]string{
			"go.mod":        "module example.com/cdscope\n\ngo 1.25\n\nrequire example.com/cdsdep v0.0.0\n\nreplace example.com/cdsdep => ../dep\n",
			"lib/lib.go":    "package lib\n\nimport \"example.com/cdsdep\"\n\ntype Sink interface{ Put(s string) }\n\nvar Reg Sink\n\nfunc Run(s string) {\n\tif Reg != nil {\n\t\tReg.Put(s)\n\t}\n\tdep.Note(s)\n}\n",
			"../dep/go.mod": "module example.com/cdsdep\n\ngo 1.25\n", "../dep/dep.go": "package dep\n\nimport \"fmt\"\n\nfunc Note(s string) { fmt.Println(s) }\n",
			"../dep/prod.go": "//go:build prod\n\npackage dep\n\nimport _ \"example.com/cdscope/extra\"\n",
			"cmd/b/main.go":  "",
		}, "dep/prod.go by a tag, and it imports example.com/cdscope/extra"},
		// no file of the repository uses prod, and the operator names no
		// build tag: prod is taken as off, and its import does not count
		{"tag that only a dependency uses", "", "", map[string]string{
			"go.mod":        "module example.com/cdscope\n\ngo 1.25\n\nrequire example.com/cdsdep v0.0.0\n\nreplace example.com/cdsdep => ../dep\n",
			"lib/lib.go":    "package lib\n\nimport \"example.com/cdsdep\"\n\ntype Sink interface{ Put(s string) }\n\nvar Reg Sink\n\nfunc Run(s string) {\n\tif Reg != nil {\n\t\tReg.Put(s)\n\t}\n\tdep.Note(s)\n}\n",
			"../dep/go.mod": "module example.com/cdsdep\n\ngo 1.25\n", "../dep/dep.go": "package dep\n\nimport \"fmt\"\n\nfunc Note(s string) { fmt.Println(s) }\n",
			"../dep/prod.go": "//go:build prod\n\npackage dep\n\nimport _ \"example.com/cdscope/extra\"\n",
			"cmd/b/main.go":  "",
		}, "closed=0 (stand-in left out), sites with no implementation closed=0"},
	} {
		top := t.TempDir()
		root := filepath.Join(top, "scope")
		if err := os.CopyFS(root, os.DirFS("../../fixtures/closedispatch/scope")); err != nil {
			t.Fatal(err)
		}
		for name, src := range c.files {
			path := filepath.Join(root, name)
			src = strings.ReplaceAll(src, "$TOP", top)
			if src == "" {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("GOWORK", "")
		pkg := "example.com/cdscope/lib"
		if c.sub != "" {
			pkg = "" // lib is out of scope: only the census tells
		}
		var off, build []string
		switch {
		case c.name == "off tag":
			off = []string{"prod"}
		case strings.HasPrefix(c.name, "dependency tagged file with"):
			build = []string{"prod"} // the binaries can be built with prod
		}
		sites, census := closedRun(t, filepath.Join(root, c.sub), c.scope, pkg, off, build)
		if !strings.Contains(census, c.census) {
			t.Errorf("%s: census %q, want %q", c.name, census, c.census)
		}
		for _, s := range sites {
			if strings.Contains(s, "closed=true") != (c.name == "off tag") {
				t.Errorf("%s: %s", c.name, s)
			}
		}
	}
}
