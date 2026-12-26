package emit

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	pb "github.com/panoptiorg/panoptife-go/internal/cgfpb"
	"github.com/panoptiorg/panoptife-go/internal/flowir"
	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// runFlowIR runs the extraction with the Flow IR output on, and returns the
// CGF and the Flow IR by package path.
func runFlowIR(t *testing.T, o Options) (map[string]*pb.CgfPackage, map[string]*fpb.FlowPackage) {
	t.Helper()
	o.FlowIRDir = t.TempDir()
	cgf, _ := runCGF(t, o)
	files, _ := filepath.Glob(filepath.Join(o.FlowIRDir, "*.pb"))
	out := map[string]*fpb.FlowPackage{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		p, err := flowir.Read(b)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		out[p.Package] = p
	}
	return cgf, out
}

// symbol is the full name that a function has in the string table of its
// package.
func symbol(fir map[string]*fpb.FlowPackage, f *fpb.FlowFunction) string {
	for _, p := range fir {
		for _, g := range p.Functions {
			if g == f {
				return p.Strings[f.Symbol]
			}
		}
	}
	return ""
}

func flowFileOf(fir map[string]*fpb.FlowPackage, f *fpb.FlowFunction) string {
	for _, p := range fir {
		for _, g := range p.Functions {
			if g == f {
				return p.Strings[f.File]
			}
		}
	}
	return ""
}

func flowFuncs(fir map[string]*fpb.FlowPackage) map[string]*fpb.FlowFunction {
	out := map[string]*fpb.FlowFunction{}
	for _, p := range fir {
		for _, f := range p.Functions {
			out[f.Iid] = f
		}
	}
	return out
}

// Each Flow IR function names itself as its CGF function record does.
func TestFlowIRFunctionIdentityIsTheCGFRecord(t *testing.T) {
	cgf, fir := runFlowIR(t, Options{RepoDir: "../../fixtures/dispatch"})
	funcs := flowFuncs(fir)
	n := 0
	for _, cp := range cgf {
		for _, f := range cp.Functions {
			ff := funcs[flowir.IID(f.Id.Iid)]
			if ff == nil {
				t.Errorf("%s: no Flow IR function", f.Fqn)
				continue
			}
			n++
			if got := symbol(fir, ff); got != f.Fqn {
				t.Errorf("symbol %q, CGF %q", got, f.Fqn)
			}
			if f.Span != nil && (flowFileOf(fir, ff) != f.Span.File || ff.Line != uint32(f.Span.Line)) {
				t.Errorf("%s: %s:%d, CGF %s:%d", f.Fqn, flowFileOf(fir, ff), ff.Line, f.Span.File, f.Span.Line)
			}
		}
	}
	if n == 0 {
		t.Fatal("no function compared")
	}
}

// Each Flow IR site names its callee and lists its targets as the CGF call
// site does; a target without a function record in any package has no iid.
func TestFlowIRCallTargetsAreTheCGFCallSite(t *testing.T) {
	cgf, fir := runFlowIR(t, Options{RepoDir: "../../fixtures/dispatch"})
	funcs := flowFuncs(fir)
	sites, viaInterface, withReceiver, unresolved := 0, 0, 0, 0
	pkgOf := map[*fpb.FlowFunction]*fpb.FlowPackage{}
	for _, p := range fir {
		for _, f := range p.Functions {
			pkgOf[f] = p
		}
	}
	for _, cp := range cgf {
		for _, f := range cp.Functions {
			ff := funcs[flowir.IID(f.Id.Iid)]
			if ff == nil || f.Flow == nil {
				continue
			}
			fp := pkgOf[ff]
			for _, s := range ff.Sites {
				cs := f.Flow.Callsites[s.CgfSite]
				sites++
				if got := fp.Strings[s.Callee]; s.Dispatch != fpb.Dispatch_DISPATCH_FUNC_VALUE && got != cs.CalleeFqn {
					t.Errorf("%s site %d: callee %q, CGF %q", f.Fqn, s.CgfSite, got, cs.CalleeFqn)
				}
				if len(s.Targets) != len(cs.CalleeIids) {
					t.Errorf("%s site %d: %d targets, CGF lists %d", f.Fqn, s.CgfSite, len(s.Targets), len(cs.CalleeIids))
					continue
				}
				for j, ti := range s.Targets {
					tg := fp.Callees[ti]
					id := flowir.IID(cs.CalleeIids[j])
					want := id
					if funcs[id] == nil {
						want = ""
						unresolved++
					}
					if tg.Iid != want {
						t.Errorf("%s site %d target %d: iid %q, want %q", f.Fqn, s.CgfSite, j, tg.Iid, want)
					}
					if tg.Symbol == 0 || fp.Strings[tg.Symbol] == "" {
						t.Errorf("%s site %d target %d: no symbol", f.Fqn, s.CgfSite, j)
					}
					if s.Dispatch == fpb.Dispatch_DISPATCH_INTERFACE && tg.ReceiverType != 0 {
						withReceiver++
					}
				}
				if s.Dispatch == fpb.Dispatch_DISPATCH_INTERFACE {
					viaInterface++
				}
			}
		}
	}
	if sites == 0 || viaInterface == 0 || withReceiver == 0 || unresolved == 0 {
		t.Errorf("the fixture must show sites=%d interface=%d receivers=%d unresolved=%d", sites, viaInterface, withReceiver, unresolved)
	}
}

// Two proto packages with one package name, one service and one method name
// give one contract name. The CGF lists one handler under it. The Flow IR names
// the entry of both handlers.
func TestFlowIREntryOfSameNamedHandlers(t *testing.T) {
	var first string
	for run := 0; run < 8; run++ {
		_, fir := runFlowIR(t, Options{RepoDir: "testdata/nameclash"})
		var got []string
		for _, p := range fir {
			for _, f := range p.Functions {
				for _, e := range f.Endpoints {
					got = append(got, p.Strings[f.Symbol]+" "+p.Strings[e.Kind]+" "+p.Strings[e.Contract][:8]+" "+fmtParams(e.Params))
				}
			}
		}
		sort.Strings(got)
		text := strings.Join(got, "\n")
		if len(got) != 2 || strings.Count(text, " grpc ") != 2 || strings.Count(text, " [1]") != 2 {
			t.Fatalf("run %d: want one grpc entry on parameter 1 for each of the two handlers, have:\n%s", run, text)
		}
		if run == 0 {
			first = text
		} else if text != first {
			t.Fatalf("run %d differs:\n%s\n--- first:\n%s", run, text, first)
		}
	}
	for _, want := range []string{"example.com/nameclash/one.server).Handle", "example.com/nameclash/two.server).Handle"} {
		if !strings.Contains(first, want) {
			t.Errorf("no entry for %s in:\n%s", want, first)
		}
	}
}

// The Flow IR takes a gRPC handler's request parameters from the SIGNATURE
// of the handler method that contracts.ExtractAll found: every parameter
// (receiver excluded) that is a pointer to a named struct — context.Context
// and the generated stream objects are interfaces and never match. Unary
// (ctx, *Req) gives [1], server-stream (*Req, stream) gives [0], client
// and bidirectional streams (stream) give []. A handler with no request
// parameter keeps its endpoint with an empty list. The package path of the
// request type plays no part here: the CGF source_params keep that rule, so
// the same handlers carry no source_params at all.
func TestFlowIRGrpcEntryParamsComeFromTheHandlerSignature(t *testing.T) {
	cgf, fir := runFlowIR(t, Options{RepoDir: "testdata/nopbpath"})
	want := map[string][]uint32{
		"GetOrder":     {1},
		"WatchOrders":  {0},
		"UploadOrders": {},
	}
	got := map[string][]uint32{}
	for _, p := range fir {
		for _, f := range p.Functions {
			sym := p.Strings[f.Symbol]
			for m := range want {
				// only the impl struct's handlers, not the Unimplemented
				// methods that share the names
				if !strings.HasSuffix(sym, ".server)."+m) {
					continue
				}
				n := 0
				for _, e := range f.Endpoints {
					if p.Strings[e.Kind] != "grpc" || p.Strings[e.Contract] == "" {
						t.Errorf("%s: entry %+v", sym, e)
						continue
					}
					got[m] = e.Params
					n++
				}
				if n != 1 {
					t.Errorf("%s: %d grpc endpoints, want 1", sym, n)
				}
			}
		}
	}
	for m, w := range want {
		e, ok := got[m]
		if !ok {
			t.Errorf("%s: no grpc endpoint in the Flow IR", m)
			continue
		}
		if fmtParams(e) != fmtParams(w) {
			t.Errorf("%s: entry params %v, want %v", m, e, w)
		}
	}
	// The two rules are apart: the CGF source_params keep the package-path
	// rule, and these request types live in a path with no pb/api segment.
	for _, cp := range cgf {
		for _, f := range cp.Functions {
			for m := range want {
				if strings.HasSuffix(f.Fqn, "."+m) && len(f.SourceParams) != 0 {
					t.Errorf("%s: CGF source_params %v, want none", f.Fqn, f.SourceParams)
				}
			}
		}
	}
}

func fmtParams(p []uint32) string { return fmt.Sprint(p) }

// Every CGF source parameter of a function appears in the parameters of a
// Flow IR endpoint of the same function. The Flow IR may keep more than the
// CGF does: a gRPC handler's endpoint list is read from the handler signature
// and may be longer than its CGF source_params (which keep the package-path
// rule), and an entry with no request parameter is kept with an empty list.
// On this http-only fixture the http entries list exactly the CGF
// source_params.
func TestFlowIREntriesAreTheCGFSourceParams(t *testing.T) {
	cgf, fir := runFlowIR(t, Options{RepoDir: "../../fixtures/httpapi", HTTPSeedRequest: true})
	funcs := flowFuncs(fir)
	strs := map[*fpb.FlowFunction][]string{}
	for _, p := range fir {
		for _, f := range p.Functions {
			strs[f] = p.Strings
		}
	}
	entries := 0
	for _, cp := range cgf {
		for _, f := range cp.Functions {
			ff := funcs[flowir.IID(f.Id.Iid)]
			// a handler on two routes has two entries, with one parameter list
			set := map[uint32]bool{}
			httpSet := map[uint32]bool{}
			for _, e := range ff.Endpoints {
				isHTTP := strs[ff][e.Kind] == "http" && strs[ff][e.Contract] != ""
				if !isHTTP {
					t.Errorf("%s: entry %+v", f.Fqn, e)
				}
				for _, p := range e.Params {
					set[p] = true
					if isHTTP {
						httpSet[p] = true
					}
				}
				entries++
			}
			// http entries carry exactly the CGF source_params; a grpc entry
			// may carry more (see TestFlowIRGrpcEntryParamsComeFromTheHandlerSignature)
			if len(f.SourceParams) != len(httpSet) {
				t.Errorf("%s: http entry params %v, CGF source_params %v", f.Fqn, httpSet, f.SourceParams)
			}
			for _, p := range f.SourceParams {
				if !set[p] {
					t.Errorf("%s: CGF source parameter %d has no entry", f.Fqn, p)
				}
			}
		}
	}
	if entries == 0 {
		t.Error("the fixture has handlers with source parameters")
	}
}

// A function iid appears once in the Flow IR, also where the compiler made
// several functions with one name (a bound method wrapper for each method
// value).
func TestFlowIRFunctionIIDAppearsOnce(t *testing.T) {
	cgf, fir := runFlowIR(t, Options{RepoDir: "testdata/boundtwice"})
	cgfCount := 0
	for _, cp := range cgf {
		for _, f := range cp.Functions {
			if strings.HasSuffix(f.Fqn, "Info$bound") {
				cgfCount++
			}
		}
	}
	if cgfCount < 2 {
		t.Skipf("the compiler made %d bound wrappers; the case needs two", cgfCount)
	}
	seen := map[string]int{}
	for _, p := range fir {
		for _, f := range p.Functions {
			seen[f.Iid]++
		}
	}
	for iid, n := range seen {
		if n != 1 {
			t.Errorf("function %s appears %d times", iid, n)
		}
	}
}

// The string table and the callee table hold each entry once, start with the
// empty entry, and every index in the file points into them.
func TestFlowIRTablesAreInterned(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: "../../fixtures/dispatch"})
	callees := 0
	for key, p := range fir {
		if len(p.Strings) == 0 || p.Strings[0] != "" {
			t.Fatalf("%s: string 0 must be empty", key)
		}
		seen := map[string]bool{}
		for i, s := range p.Strings {
			if seen[s] {
				t.Errorf("%s: string %q appears twice (again at %d)", key, s, i)
			}
			seen[s] = true
		}
		if len(p.Callees) == 0 || p.Callees[0].Iid != "" || p.Callees[0].Symbol != 0 || p.Callees[0].ReceiverType != 0 {
			t.Fatalf("%s: callee 0 must be empty", key)
		}
		type k struct {
			iid  string
			s, r uint32
		}
		cs := map[k]bool{}
		for i, c := range p.Callees[1:] {
			if cs[k{c.Iid, c.Symbol, c.ReceiverType}] {
				t.Errorf("%s: callee %d is a duplicate", key, i+1)
			}
			cs[k{c.Iid, c.Symbol, c.ReceiverType}] = true
			if c.Symbol == 0 || int(c.Symbol) >= len(p.Strings) || int(c.ReceiverType) >= len(p.Types) {
				t.Errorf("%s: callee %d has a bad index: %v", key, i+1, c)
			}
		}
		callees += len(p.Callees) - 1
		for _, f := range p.Functions {
			if int(f.Symbol) >= len(p.Strings) || int(f.File) >= len(p.Strings) {
				t.Errorf("%s: function %s has a bad name index", key, f.Iid)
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
	}
	if callees == 0 {
		t.Error("the fixture has call targets")
	}
}

// Every callee that is a method has its concrete receiver type, without the
// pointer star: for a static call and for each candidate of an interface call.
func TestFlowIRMethodCalleesHaveTheirReceiverType(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: "../../fixtures/dispatch"})
	static, iface := 0, 0
	for key, p := range fir {
		for _, f := range p.Functions {
			for _, s := range f.Sites {
				for _, ti := range s.Targets {
					c := p.Callees[ti]
					name := p.Strings[c.Symbol]
					isMethod := strings.HasPrefix(name, "(")
					if !isMethod && c.ReceiverType != 0 {
						t.Errorf("%s: %s is a plain function with receiver %s", key, name, p.Types[c.ReceiverType])
					}
					if isMethod && c.Iid == "" {
						continue // the stand-in entry for code that is not here has no type
					}
					if !isMethod || p.Strings[s.Callee] != name && s.Dispatch != fpb.Dispatch_DISPATCH_INTERFACE {
						continue
					}
					if c.ReceiverType == 0 {
						t.Errorf("%s: method %s has no receiver type", key, name)
						continue
					}
					if strings.HasPrefix(p.Types[c.ReceiverType], "*") {
						t.Errorf("%s: receiver %q of %s has a star", key, p.Types[c.ReceiverType], name)
					}
					if s.Dispatch == fpb.Dispatch_DISPATCH_INTERFACE {
						iface++
					} else {
						static++
					}
				}
			}
		}
	}
	if static == 0 || iface == 0 {
		t.Errorf("the fixture must show static method calls (%d) and interface candidates (%d)", static, iface)
	}
}

// Two runs write the same bytes: the tables have a fixed order.
func TestFlowIRTableOrderIsDeterministic(t *testing.T) {
	var first map[string][]byte
	for run := 0; run < 3; run++ {
		_, fir := runFlowIR(t, Options{RepoDir: "../../fixtures/dispatch"})
		got := map[string][]byte{}
		for k, p := range fir {
			b, err := proto.MarshalOptions{Deterministic: true}.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			got[k] = b
		}
		if run == 0 {
			first = got
			continue
		}
		for k, b := range got {
			if !bytes.Equal(b, first[k]) {
				t.Errorf("run %d: package %s differs", run, k)
			}
		}
	}
}

// The implements relation names interfaces of the standard library and of
// dependencies only: an interface of the analysed module is answered by the
// call graph, not by this fact.
func TestFlowIRImplementsIsForInterfacesOutsideTheScope(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: "../../fixtures/dispatch"})
	n := 0
	for key, p := range fir {
		for _, im := range p.Implements {
			n++
			iface := p.Strings[im.Iface]
			if strings.HasPrefix(iface, "example.com/") || strings.HasPrefix(iface, "dispatch") {
				t.Errorf("%s: %s is declared in the analysed module", key, iface)
			}
			if im.Type == 0 || int(im.Type) >= len(p.Types) {
				t.Errorf("%s: type index %d", key, im.Type)
			}
		}
	}
	if n == 0 {
		t.Error("the fixture has types that implement an interface of the standard library")
	}
}
