package emit

import (
	"fmt"
	"go/parser"
	"go/token"
	"go/types"
	"sort"
	"strings"
	"testing"

	pb "github.com/panoptiorg/panoptife-go/internal/cgfpb"
	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
	"github.com/panoptiorg/panoptife-go/internal/loader"
	"github.com/panoptiorg/panoptife-go/internal/pkgclass"
	"golang.org/x/tools/go/ssa"
)

// remoteSites lists, for each function of package app, its call sites as
// "line=remote" or "line=local", sorted. (A remote site is named by its
// contract, so a stream open and a Recv on that stream have the same callee
// name; the line tells them apart.)
func remoteSites(t *testing.T, fir map[string]*fpb.FlowPackage) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, p := range fir {
		if !strings.HasSuffix(p.Package, "/app") && !strings.HasSuffix(p.Package, "/cmd/mm") {
			continue
		}
		for _, f := range p.Functions {
			sym := p.Strings[f.Symbol]
			fn := sym[strings.LastIndex(sym, ".")+1:]
			for _, s := range f.Sites {
				out[fn] = append(out[fn], fmt.Sprintf("%d=%s", s.Line, map[bool]string{true: "remote", false: "local"}[s.Remote]))
			}
			sort.Strings(out[fn])
		}
	}
	return out
}

// TestRemoteSites: a remote call whose interface the whole program
// implements only with generated client stubs is a remote site: a call on a
// generated client, on a local interface that only the stub implements, and
// a client call that opens a stream, a stub that runs program code (a
// message pool) which gets no data of the request. A remote call that code
// of the program can serve is not: a local interface that a local type
// implements too, a client that a hand-written wrapper implements, a
// hand-written client in an "api" package, a stub that gives the request to
// program code, a client with a mock in its package; nor is a call on a
// local type, or Recv and CloseSend on the stream object. Every in-scope
// file states the fact.
func TestRemoteSites(t *testing.T) {
	cgf, fir := runFlowIR(t, Options{RepoDir: "testdata/remotesites", Scope: "./...", ClosedDispatch: true, RemoteSites: true})
	want := map[string][]string{
		"Direct":   {"17=remote"},                         // cli.Search, only the stub implements SearchClient
		"Narrowed": {"28=remote"},                         // w.Watch, only the stub implements watcher
		"Shared":   {"39=local"},                          // s.Search, Plain implements searcher too
		"Local":    {"51=local"},                          // p.Search on a local type
		"Stream":   {"58=remote", "62=local", "63=local"}, // cli.Watch, st.CloseSend, st.Recv
		"Wrapped":  {"79=local"},                          // cli.Lookup: Retry implements LookupClient
		"Mapped":   {"89=local"},                          // m.Map: Mapper implements api.MapperClient
		"Pooled":   {"12=remote"},                         // cli.Get: the stub's pool code gets no request data
		"Hooked":   {"19=local"},                          // cli.Put: the stub gives the request to pool.Note
		"Mocked":   {"26=remote"},                         // cli.Ask: the mock in pb is used by no other file
		// pb/bad_grpc.pb.go: a stub that lets data of the request reach its
		// results or code of the program
		"BadEcho":    {"13=local"},
		"BadCopy":    {"18=local"},
		"BadStatus":  {"23=local"},
		"BadBuf":     {"28=local"},
		"BadSelect":  {"33=local"},
		"BadPanic":   {"38=local"},
		"BadClosure": {"43=local"},
		"BadMap":     {"48=local"},
		"BadGlobal":  {"53=local"},
		"BadHook":    {"58=local"},
		"BadKeep":    {"63=local"},
		"BadSend":    {"68=local"},
		"BadAlias":   {"73=local"},
		"BadLast":    {"78=local"},
		"Old":        {"33=remote"}, // cli.Old: a gogo stub that calls the concrete connection
		"Modern":     {"39=remote"}, // cli.Get: the current protoc-gen-go-grpc stub shape
		"Opened":     {"45=local"},  // cli.Open: the opened stream keeps the context
		// app/mocks.go: a mock in the client's package that the program can
		// or cannot reach
		"UsedMock":     {"18=local"},
		"InitMock":     {"24=local"},
		"VarMock":      {"30=local"},
		"ExportMock":   {"36=local"},
		"BlankMock":    {"42=remote"},
		"AsmMock":      {"48=local"},
		"LinkMock":     {"54=local"},
		"TagMock":      {"60=local"},
		"CallVarMock":  {"14=local"},
		"PushMock":     {"20=local"},
		"DirTagMock":   {"26=local"},
		"FactoryMock":  {"15=local", "15=local"}, // the client call; the call that gives the client
		"LinkPushMock": {"25=local", "25=local"}, // the client call; the call that gives the client
		"TagOnlyMock":  {"32=local"},
		"AsmRefMock":   {"14=local"},
		"AsmTagMock":   {"21=local"},
		"NlMock":       {"19=local", "21=local"},             // the hook call; the client call
		"EscMock":      {"31=local", "31=local"},             // the client call; the call that gives the client
		"MainMock":     {"16=local", "17=local", "20=local"}, // the constructor; the hook call; the client call
	}
	got := remoteSites(t, fir)
	for fn, w := range want {
		if strings.Join(got[fn], " ") != strings.Join(w, " ") {
			t.Errorf("%s: sites %q, want %q", fn, got[fn], w)
		}
	}
	// The sites that stay local here are remote calls in the CGF: the new
	// rule, not the call kind, keeps them local. The Recv site is a stream
	// port.
	remoteIn := map[string]int{}
	recvPort := false
	for _, p := range cgf {
		for _, f := range p.Functions {
			name := f.Fqn[strings.LastIndex(f.Fqn, ".")+1:]
			for _, cs := range f.GetFlow().GetCallsites() {
				if cs.Kind != pb.CallSite_INVOKES_REMOTE {
					continue
				}
				remoteIn[name]++
				if cs.StreamOp == pb.CallSite_STREAM_OP_RECV {
					recvPort = true
				}
			}
		}
	}
	for _, fn := range []string{"Shared", "Wrapped", "Mapped", "Hooked", "BadEcho", "BadCopy", "BadStatus", "BadBuf", "BadSelect", "BadPanic", "BadClosure", "BadMap", "BadGlobal", "BadHook", "BadKeep", "BadSend", "BadAlias", "BadLast", "Opened", "UsedMock", "InitMock", "VarMock", "ExportMock", "AsmMock", "LinkMock", "TagMock", "CallVarMock", "PushMock", "DirTagMock", "FactoryMock", "LinkPushMock", "TagOnlyMock", "AsmRefMock", "AsmTagMock", "NlMock", "EscMock", "MainMock"} {
		if remoteIn[fn] == 0 {
			t.Errorf("%s: no INVOKES_REMOTE site in the CGF: the fixture does not test the rule", fn)
		}
	}
	if !recvPort {
		t.Errorf("no INVOKES_REMOTE Recv port in the CGF: the fixture does not test the stream rule")
	}
	if len(fir) == 0 {
		t.Fatal("no Flow IR file")
	}
	for name, p := range fir {
		if !hasFact(p, fpb.FactKind_FACT_REMOTE_SITES) {
			t.Errorf("%s: no FACT_REMOTE_SITES", name)
		}
	}
}

// TestRemoteSitesDispatch: an interface call that is no remote call in the
// CGF (its local interface matches more than one generated client
// interface) is a remote site when every method it can run is a generated
// client stub that calls the client connection, or a method of a type the
// program cannot make (a mock that no other file uses). It is not when a
// hand-written type implements the interface too, when a generic type can
// implement it (the methods are not known), when the stub is the Recv of a
// stream object or a message getter, or when its only target is a stub
// that no binary holds.
func TestRemoteSitesDispatch(t *testing.T) {
	cgf, fir := runFlowIR(t, Options{RepoDir: "testdata/remotesites", Scope: "./...", ClosedDispatch: true, RemoteSites: true})
	want := map[string][]string{
		"Twin":       {"18=remote"},  // f.Fetch: the stubs of two services
		"Single":     {"30=remote"},  // l.Look: one stub, and a mock no file uses
		"Mixed":      {"40=local"},   // m.Mix: LocalMix implements mixer too
		"Generic":    {"59=local"},   // g.Gen: GenAny[T] can implement gener
		"StreamRecv": {"76=local"},   // r.Recv: the stream object's Recv
		"Peeked":     {"89=local"},   // p.Peek: the stub is in no binary
		"Named":      {"100=local"},  // n.GetName: a message getter
		"Asked":      {"111=remote"}, // a.Ask: gogo-fork stubs that hold gg.ClientConn
	}
	got := remoteSites(t, fir)
	for fn, w := range want {
		if strings.Join(got[fn], " ") != strings.Join(w, " ") {
			t.Errorf("%s: sites %q, want %q", fn, got[fn], w)
		}
	}
	// None of these is a remote call in the CGF: each is an interface call
	// with targets.
	for _, p := range cgf {
		for _, f := range p.Functions {
			name := f.Fqn[strings.LastIndex(f.Fqn, ".")+1:]
			if _, ok := want[name]; !ok || !strings.Contains(f.Fqn, "/app.") {
				continue
			}
			for _, cs := range f.GetFlow().GetCallsites() {
				if cs.Kind != pb.CallSite_VIRTUAL || len(cs.CalleeIids) == 0 {
					t.Errorf("%s: site %d is %v with %d targets, want an interface call with targets", name, cs.Id, cs.Kind, len(cs.CalleeIids))
				}
			}
		}
	}
}

// TestOnlyLiveStubsNone: a call that runs no method in a binary is no
// remote call, even when each method counts as a stub. In Peeked the only
// type with the method is in a package that no main package imports, so
// the Universe gives no method: NotOnlyStubs has no reason to refuse, and
// OnlyLiveStubs refuses because no stub is left.
func TestOnlyLiveStubsNone(t *testing.T) {
	ld, err := loader.Load("testdata/remotesites", "./...", false, true, false, pkgclass.MockPaths{}, loader.FindUniverse(nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if ld.Universe == nil {
		t.Fatalf("no universe: %s", ld.UniverseWhy)
	}
	var fn *ssa.Function
	for _, p := range ld.Prog.AllPackages() {
		if p.Pkg.Path() == "example.com/remotesites/app" {
			fn = p.Func("Peeked")
		}
	}
	if fn == nil {
		t.Fatal("no function app.Peeked")
	}
	var cc *ssa.CallCommon
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if c, ok := in.(ssa.CallInstruction); ok && c.Common().IsInvoke() {
				cc = c.Common()
			}
		}
	}
	if cc == nil {
		t.Fatal("no interface call in app.Peeked")
	}
	every := func(*types.Func) string { return "" }
	if why, _ := ld.Universe.NotOnlyStubs(cc, fn, funcPkg(fn), every); why != "" {
		t.Fatalf("NotOnlyStubs: %q, want \"\" (the test needs a call that runs no method)", why)
	}
	if why, _ := ld.Universe.OnlyLiveStubs(cc, fn, funcPkg(fn), every); why == "" {
		t.Error("OnlyLiveStubs: \"\" for a call that runs no method")
	}
}

// TestClientCallGetterBuildsNothing: a message getter is refused as a
// client stub before its body is read, so the check builds no generated
// package outside the scope (pb/ms holds only a message).
func TestClientCallGetterBuildsNothing(t *testing.T) {
	ld, err := loader.Load("testdata/remotesites", "./api,./app,./cmd/mm,./cmd/server,./pool", false, true, false, pkgclass.MockPaths{}, loader.FindUniverse(nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	var getter *types.Func
	for _, p := range ld.Prog.AllPackages() {
		if p.Pkg.Path() != "example.com/remotesites/pb/ms" {
			continue
		}
		if tn, ok := p.Pkg.Scope().Lookup("Item").(*types.TypeName); ok {
			m, _, _ := types.LookupFieldOrMethod(types.NewPointer(tn.Type()), false, p.Pkg, "GetName")
			getter, _ = m.(*types.Func)
		}
	}
	if getter == nil {
		t.Fatal("no method (*ms.Item).GetName")
	}
	call := clientCall(ld, ld.Universe, grpcStub(ld, ld.Universe))
	if why := call(getter); why == "" {
		t.Error("the getter is taken as a client stub")
	}
	if n, _ := ld.StubBuilds(); n != 0 {
		t.Errorf("%d stub packages built for a getter, want 0", n)
	}
}

// TestRemoteSitesInProcess: the same clients, connected to a channel that
// the program implements itself: the generated stubs' Invoke can run that
// channel, so no call on a client is a remote site.
func TestRemoteSitesInProcess(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: "testdata/remoteinproc", Scope: "./...", ClosedDispatch: true, RemoteSites: true})
	got := remoteSites(t, fir)
	if len(got["Direct"]) == 0 {
		t.Fatal("no site in Direct")
	}
	for fn, sites := range got {
		for _, s := range sites {
			if strings.HasSuffix(s, "=remote") {
				t.Errorf("%s: %s, but the program implements the client connection", fn, s)
			}
		}
	}
}

// TestRemoteSitesStubsOutOfScope: a scope that leaves the generated
// packages out (no package under pb/) gives the same sites. The stub
// bodies are read from their own build, not from the scope's.
func TestRemoteSitesStubsOutOfScope(t *testing.T) {
	_, all := runFlowIR(t, Options{RepoDir: "testdata/remotesites", Scope: "./...", ClosedDispatch: true, RemoteSites: true})
	_, part := runFlowIR(t, Options{RepoDir: "testdata/remotesites", Scope: "./api,./app,./cmd/mm,./cmd/server,./pool", ClosedDispatch: true, RemoteSites: true})
	want, got := remoteSites(t, all), remoteSites(t, part)
	if len(got) == 0 {
		t.Fatal("no site with the generated packages out of scope")
	}
	nRemote := 0
	for fn, w := range want {
		if strings.Join(got[fn], " ") != strings.Join(w, " ") {
			t.Errorf("%s: sites %q with the generated packages out of scope, %q with them in", fn, got[fn], w)
		}
		for _, s := range w {
			if strings.HasSuffix(s, "=remote") {
				nRemote++
			}
		}
	}
	if nRemote == 0 {
		t.Error("no remote site: the test checks nothing")
	}
}

// TestRemoteSitesOff: without the option no site is remote and no file
// states the fact.
func TestRemoteSitesOff(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: "testdata/remotesites", Scope: "./...", ClosedDispatch: true})
	for fn, sites := range remoteSites(t, fir) {
		for _, s := range sites {
			if strings.HasSuffix(s, "=remote") {
				t.Errorf("%s: %s with the option off", fn, s)
			}
		}
	}
	for name, p := range fir {
		if hasFact(p, fpb.FactKind_FACT_REMOTE_SITES) {
			t.Errorf("%s: FACT_REMOTE_SITES with the option off", name)
		}
	}
}

func TestRemoteSitesNeedsClosedDispatch(t *testing.T) {
	err := Run(Options{RepoDir: "testdata/remotesites", Scope: "./...", OutDir: t.TempDir(), FlowIRDir: t.TempDir(), RemoteSites: true})
	if err == nil || !strings.Contains(err.Error(), "--remote-sites needs --closed-dispatch") {
		t.Errorf("error %v, want the --closed-dispatch error", err)
	}
}

// TestGrpcStubHeader: only the exact names of the gRPC stub generators
// count; another protoc-gen-go-* plugin does not.
func TestGrpcStubHeader(t *testing.T) {
	for head, want := range map[string]bool{
		"// Code generated by protoc-gen-go-grpc. DO NOT EDIT.":      true,
		"// Code generated by protoc-gen-go. DO NOT EDIT.":           true,
		"// Code generated by protoc-gen-gogo. DO NOT EDIT.":         true,
		"// Code generated by protoc-gen-go-grpc-mock. DO NOT EDIT.": false,
		"// Code generated by protoc-gen-go-http. DO NOT EDIT.":      false,
		"// Code generated by protoc-gen-gofoo. DO NOT EDIT.":        false,
		"// Code generated by MockGen. DO NOT EDIT.":                 false,
		"// protoc-gen-go-grpc wrote this by hand":                   false,
	} {
		f, err := parser.ParseFile(token.NewFileSet(), "x.go", head+"\n\npackage x\n", parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		if got := pkgclass.GrpcStubHeader(f); got != want {
			t.Errorf("%q: %v, want %v", head, got, want)
		}
	}
}
