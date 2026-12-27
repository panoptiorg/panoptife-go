// Package emit orchestrates the frontend pipeline: load → SSA/VTA → LocalFlow +
// contracts → hash (iid/bid) → write CGF protobuf (one file per package).
package emit

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"go/types"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
	"google.golang.org/protobuf/proto"

	"github.com/panoptiorg/panoptife-go/internal/buildinfo"
	"github.com/panoptiorg/panoptife-go/internal/callgraph"
	pb "github.com/panoptiorg/panoptife-go/internal/cgfpb"
	"github.com/panoptiorg/panoptife-go/internal/cgstore"
	spb "github.com/panoptiorg/panoptife-go/internal/cgstorepb"
	"github.com/panoptiorg/panoptife-go/internal/contracts"
	"github.com/panoptiorg/panoptife-go/internal/flow"
	"github.com/panoptiorg/panoptife-go/internal/flowir"
	"github.com/panoptiorg/panoptife-go/internal/graphql"
	"github.com/panoptiorg/panoptife-go/internal/grpcapi"
	"github.com/panoptiorg/panoptife-go/internal/hash"
	"github.com/panoptiorg/panoptife-go/internal/httproute"
	"github.com/panoptiorg/panoptife-go/internal/loader"
	"github.com/panoptiorg/panoptife-go/internal/pkgclass"
	"github.com/panoptiorg/panoptife-go/internal/relpath"
	"github.com/panoptiorg/panoptife-go/internal/satisfaction"
)

type Options struct {
	RepoDir string
	Scope   string
	OutDir  string
	Mode    string
	Base    string
	Head    string
	Verbose bool
	// IncludeMocks keeps mockgen packages in the analysis. Default (false) drops
	// them entirely — never built, emitted, or fed to VTA.
	IncludeMocks bool
	// AllowMissingScope defeats the requested-vs-loaded guard. Only
	// for a scope entry that legitimately has no Go files; anything else means
	// the output is partial and every count from it is only a lower bound.
	AllowMissingScope bool
	// Dispatch selects virtual-dispatch resolution: "vta" (default), "cha", or
	// "off" (no call graph: function-value calls are opaque; interface calls
	// get no targets but are not marked opaque).
	Dispatch string
	// CgStoreDir enables the call-graph snapshot store: a re-extract
	// at an unchanged commit replays persisted dispatch instead of rebuilding
	// vta/cha. "" or "off" disables. Auto-bypassed (loud) on non-git repos and
	// dirty working trees.
	CgStoreDir string
	// NoFieldPaths disables k=2 field-path emission, restoring the
	// field-insensitive LocalFlow byte-for-byte (escape hatch; default on).
	NoFieldPaths bool
	// NoClosureFlow disables closure free-variable slots + their MakeClosure
	// binding sites, restoring the earlier LocalFlow byte-for-byte. Off
	// must reproduce the old emission exactly, so a comparison of the two
	// attributes every changed chain to the capture edge.
	NoClosureFlow bool
	// NoContainerWrites disables the map-write / channel-send edges
	// (`m[k] = v`, `ch <- v` and select send cases put v into the container),
	// restoring the previous LocalFlow byte-for-byte. Default on: the edges are
	// local to one function, like field paths and closure flow, not a
	// program-wide join like heap slots.
	NoContainerWrites bool
	// NoLibraryWriteback disables the write-back edge at library call sites
	// (flow.Opts.LibraryWriteback), restoring the previous LocalFlow
	// byte-for-byte. Default on: the edge is inert unless a catalog propagator
	// fires on it.
	NoLibraryWriteback bool
	// HeapSlots enables heap-cell in/out vertices, *ssa.Send, the precise
	// *ssa.Select wiring and the `copy` builtin. Default OFF:
	// unlike field paths and closure flow this is a program-wide,
	// object-insensitive join, so it is opt-in.
	HeapSlots bool
	// HeapAllFields widens heap cells from channel-typed fields to all struct
	// fields. Ignored unless HeapSlots.
	HeapAllFields bool
	// HeapIfaceNarrow tags both sides of an interface-typed cell with the
	// concrete type, so the core drops writer->reader pairings the reader's type
	// assertion cannot accept. Ignored unless HeapSlots.
	// Default OFF — emission change, OFF reproduces the previous CGF exactly.
	HeapIfaceNarrow bool
	// NoHeapIfaceIdentity restores the spelling-based HeapIfaceNarrow tags
	// (flow.Opts.HeapIfaceIdentity), which cut alias-typed writers from their
	// readers. Default false, i.e. identity tags.
	NoHeapIfaceIdentity bool
	// HeapIfaceDrop is the blunt "never open an interface-typed cell" filter.
	// It exists only to compare against HeapIfaceNarrow; it loses too much to
	// be a default. Ignored unless HeapSlots.
	HeapIfaceDrop bool
	// ByRefOut enables by-ref param/receiver out-slots + the caller-side arg
	// back-edge. Default OFF: it is an emission change, so OFF
	// must reproduce the previous CGF byte-for-byte, so that a comparison
	// shows only this change.
	ByRefOut bool
	// ErrorResults emits CallSite.error_results so the core's
	// default leaf can refuse to taint an `error`-typed result port. Default OFF:
	// an emission change, so OFF must reproduce the previous CGF byte-for-byte.
	ErrorResults bool
	// PbPaths is the generated-protobuf package heuristic (--pb-paths); the
	// zero value is the historical `pb,api`. One list gates remote-call
	// recognition, stream ports, pb-getter canonicalization AND the gRPC
	// handler request-param sourcing below, so all of them move together.
	PbPaths pkgclass.PbPaths
	// MockPaths is the mockgen directory heuristic (--mock-paths); the zero
	// value is `mock,mocks`. Only the path SEGMENTS are configurable — the
	// `mock_` package prefix, the `_mock.go` / `zzz_` file names and the
	// generator headers are mockgen's own output and stay fixed.
	MockPaths pkgclass.MockPaths
	// RequireContracts turns the "no contracts and no remote calls" warning
	// into exit code 3 (a successful run with an empty result is easy to
	// miss).
	RequireContracts bool
	// ErrorResultsStrict also drops the result-tuple source alias for
	// multi-result calls — the part of the error filter that reaches
	// `x, err := f()` producers. It can lose some true findings.
	ErrorResultsStrict bool
	// NoCanonicalInstanceIDs restores the previous, build-order-dependent
	// names, signatures and iids of generic instances (hash.CanonicalInstances
	// documents the race). Default off, i.e. canonical; off reproduces the old
	// emission byte for byte on any input where the old one was deterministic.
	NoCanonicalInstanceIDs bool
	// NoSurfaceReads disables the `read:` sites at loads of request fields
	// (`r.Body`), restoring the previous emission
	// byte-for-byte. Default on.
	NoSurfaceReads bool
	// NoHTTPRoutes disables router-registration analysis: no
	// Endpoint{HTTP}, HttpRoute or binds_to. Default on; off reproduces the
	// previous CGF byte-for-byte.
	NoHTTPRoutes bool
	// NoHTTPCalls disables the synthetic HttpCall client sites.
	// Default on; off reproduces the previous CGF byte-for-byte.
	NoHTTPCalls bool
	// NoTopicCells disables Kafka topic cells and MESSAGE endpoints.
	// Default on; off reproduces the previous CGF byte-for-byte.
	NoTopicCells bool
	// HTTPSeedRequest also adds the request parameters of each handler of HTTP
	// requests to its source_params — whole-request seeding, which is not a default
	// because it taints every ctx the request hands out. A measurement
	// instrument, default off.
	HTTPSeedRequest bool
	// NoDepImpls turns off the declared-implementations rule: an interface call
	// with no resolved target then keeps no target, as before. Targets that the
	// call graph itself finds in a dependency stay. Default on.
	NoDepImpls bool
	// DepBodies also builds the SSA bodies of dependency packages before the
	// call graph, so it sees flows that run through them. It does not change
	// which functions are emitted. It costs time, roughly double the SSA and
	// call-graph phases, so it is opt-in.
	DepBodies bool
	// FlowIRDir, when set, is the directory for the Flow IR files: one per CGF
	// package file, with the same base name. It selects one more output and
	// changes none of the others.
	FlowIRDir string
	// FlowIRDeps also writes Flow IR for the dependency functions that in-scope
	// code reaches (see package depbodies doc in depbodies.go). Needs FlowIRDir.
	// The CGF output is unchanged; the Flow IR of the in-scope functions changes
	// in one way only: callee entries whose function now has a body carry its
	// iid where they had an empty one.
	FlowIRDeps bool
	// TextFreeTypes states, in each Flow IR file, which of its types have
	// values that can hold no text (FACT_TEXT_FREE_TYPES). Needs FlowIRDir.
	TextFreeTypes bool
	// MapKeyTests states map membership tests on maps whose keys are made
	// from constants but are not all constants (CONST_TEST_MAP_KEYS). Needs
	// FlowIRDir.
	MapKeyTests bool
	// MapFieldGroups proves the key set of a map field together with the
	// other map fields that the same new map is stored into (one key set for
	// the group), so a map that a constructor stores into several structs
	// still has a known key set. Needs FlowIRDir.
	MapFieldGroups bool
	// UnusedArgs states, in the Flow IR file of a dependency package, which
	// arguments the body of a function of it never reads (FACT_UNUSED_ARGS),
	// for the dependency functions that in-scope code calls statically or
	// reaches through dispatch. It reads only syntax: no dependency package is
	// built. Needs FlowIRDir; not with FlowIRDeps, which gives these functions
	// bodies.
	UnusedArgs bool
	// FormatVerbs states, in the Flow IR, that a printf-like call with a
	// constant format prints a variadic element only as its type name (%T) or
	// address (%p): the element is stored through a DERIVE_TYPE_NAME or
	// DERIVE_ADDRESS step (FACT_FORMAT_VERBS). Printf-like functions are found
	// from the loaded syntax (wrappers that pass the format and the arguments
	// on to fmt are found too). Needs FlowIRDir.
	FormatVerbs bool
	// IfaceMethods states, in each Flow IR file, the method set of each
	// interface type of its type table (FACT_IFACE_METHODS). Needs FlowIRDir.
	IfaceMethods bool
	// CallerCopies writes one more record of a function for the callers whose
	// arguments switch off a part of it: a constant, a new object with only
	// some fields set, the type of an interface value (package special). The
	// calls with these arguments have the copy as their target. Needs
	// FlowIRDir.
	CallerCopies bool
	// KeyCopies, with CallerCopies, writes one more record of a function also
	// for the callers that give the same constant as the key of a map.
	KeyCopies bool
	// PanicValues states the way of a value from a panic to the recover that
	// gets it (flowir.Panics). Needs CallerCopies, which writes the functions
	// when all of them are known.
	PanicValues bool
	// LibraryCalls, when not nil, states the calls that library functions make
	// to methods of the program: fmt.Fprintf(w, ...) calls w.Write. Needs
	// FlowIRDir.
	LibraryCalls *flowir.LibraryCalls
	// Interceptors states the gRPC server interceptors of the program as entry
	// points of the kind "grpc-interceptor": each one gets the message of each
	// request. The message that an interceptor gives on to its handler has no
	// data: the handler is an entry point too. Needs FlowIRDir.
	Interceptors bool
	// Reads names the packages and functions of libraries that only read what
	// their arguments lead to (ReadNames), so that CallerCopies knows the
	// content of an object also after such a call.
	Reads map[string]bool
	// ClosedSources lists, on each GraphQL endpoint, the parts of the resolver
	// arguments that can only hold a constant of a gqlgen enum (or the zero
	// value): the generated unmarshalers decode them through the enum's
	// UnmarshalGQL, which rejects every value IsValid does not accept
	// (Endpoint.closed, FACT_CLOSED_SOURCES). The basis is the gqlgen source
	// model: the argument is the request input decoded by the generated
	// unmarshalers. Each part and its proof are written to stderr. Needs
	// FlowIRDir.
	ClosedSources bool
	// StepOrder states when the steps and the calls of a function run: its
	// blocks, and the place of each call between the steps (FACT_ORDER).
	StepOrder bool
	// Checks states what the branches of a function tell: which call had which
	// outcome on each way. It needs StepOrder.
	Checks bool
	// Characters gives a byte and a rune the class of a text: one character of
	// a text is a part of it, and a function can build a text from them.
	Characters bool
	// FunctionValues gives a library function that the program uses as a value
	// (`apply(strings.ToLower, x)`) a small record that calls it, and makes a
	// call of a package variable that always holds one function a call of this
	// function. Needs FlowIRDir; not with FlowIRDeps, which writes the bodies.
	FunctionValues bool
	// RemoteSites marks with Site.remote each call site of the scope that
	// goes to another service and runs no code of this program: a remote call
	// (the CGF kind INVOKES_REMOTE, not a stream Send or Recv) whose interface
	// the whole program implements only with generated gRPC client stubs
	// (loader.Universe.OnlyStubs), and states FACT_REMOTE_SITES on every
	// in-scope Flow IR file. Needs ClosedDispatch (the whole program); when
	// the program is not whole, no site is remote.
	RemoteSites bool
	// Requests states, in the Flow IR, the contracts of HTTP calls and of Kafka
	// calls, and the parts of the requests of both sides.
	Requests bool
	// ClosedDispatch states, at an interface call, that its targets are every
	// function it can reach in the binaries of this repository (the main
	// packages in scope and their import closure): the stand-in entry for
	// the unresolved part is left out, and a call that no type of the
	// program implements lists no target (Site.closed, FACT_CLOSED_DISPATCH).
	// See loader.Universe for when a call is closed. Needs FlowIRDir.
	ClosedDispatch bool
	// ClosedDispatchOffTags are build tags that the binaries of this
	// repository are not built with (for example integration or e2e): a file
	// that only they bring in does not count against ClosedDispatch.
	ClosedDispatchOffTags []string
	// ClosedDispatchBuildTags are custom build tags that the binaries can be
	// built with besides those that the repository's own files use; any
	// other custom tag is taken as off for ClosedDispatch.
	ClosedDispatchBuildTags []string
	// FlowIRHTTPStarts states in the Flow IR that outside callers enter each
	// handler of HTTP requests (httproute.Handlers) through its request
	// parameters. The CGF does not change; HTTPSeedRequest is the option that
	// changes it.
	FlowIRHTTPStarts bool
	// FlowIRNoBody names the list of packages and functions that get no
	// dependency Flow IR body. Needs FlowIRDeps.
	FlowIRNoBody string
	// FlowIRDepsReport names the TSV file the dependency walk writes its events
	// and counts to. Needs FlowIRDeps.
	FlowIRDepsReport string
}

// flowOpts is the single place the CLI's escape-hatch polarity (No*) is
// translated into flow.Opts' positive polarity.
func (o Options) flowOpts() flow.Opts {
	return flow.Opts{
		FieldPaths:         !o.NoFieldPaths,
		ClosureFlow:        !o.NoClosureFlow,
		ContainerWrites:    !o.NoContainerWrites,
		LibraryWriteback:   !o.NoLibraryWriteback,
		HeapSlots:          o.HeapSlots,
		HeapAllFields:      o.HeapSlots && o.HeapAllFields,
		HeapIfaceNarrow:    o.HeapSlots && o.HeapIfaceNarrow,
		HeapIfaceIdentity:  o.HeapSlots && o.HeapIfaceNarrow && !o.NoHeapIfaceIdentity,
		HeapIfaceDrop:      o.HeapSlots && o.HeapIfaceDrop,
		ByRefOut:           o.ByRefOut,
		ErrorResults:       o.ErrorResults,
		ErrorResultsStrict: o.ErrorResults && o.ErrorResultsStrict,
		PbPaths:            o.PbPaths,
		SurfaceReads:       !o.NoSurfaceReads,
		HTTPCalls:          !o.NoHTTPCalls,
		TopicCells:         !o.NoTopicCells,
	}
}

// schemaVersion of proto/cgf.proto (additive-only).
//
//	1 -> 2: GraphqlField.args, GraphqlArg, CallSite.arg_names;
//	       GraphqlField.type_field became SDL-exact ("AuthMutations.login"),
//	       which changes graphql contract iids.
//	2 -> 3: CallSite.target_fqns; dispatch targets in other modules; callee
//	       iids owned by the declaring module.
const schemaVersion = 3

func Run(o Options) error {
	hash.CanonicalInstances = !o.NoCanonicalInstanceIDs
	if o.Mode == "mr" && (o.Base == "" || o.Head == "") {
		return fmt.Errorf("--mode mr requires --base and --head")
	}
	if o.FlowIRDeps && o.FlowIRDir == "" {
		return fmt.Errorf("--flow-ir-deps needs --flow-ir")
	}
	if o.MapFieldGroups && o.FlowIRDir == "" {
		return fmt.Errorf("--map-field-groups needs --flow-ir")
	}
	if o.IfaceMethods && o.FlowIRDir == "" {
		return fmt.Errorf("--iface-methods needs --flow-ir")
	}
	if o.FormatVerbs && o.FlowIRDir == "" {
		return fmt.Errorf("--format-verbs needs --flow-ir")
	}
	if o.FunctionValues && (o.FlowIRDir == "" || o.FlowIRDeps) {
		return fmt.Errorf("--function-values needs --flow-ir, and does not work with --flow-ir-deps")
	}
	if o.CallerCopies && o.FlowIRDir == "" {
		return fmt.Errorf("--caller-copies needs --flow-ir")
	}
	if o.KeyCopies && !o.CallerCopies {
		return fmt.Errorf("--key-copies needs --caller-copies")
	}
	if o.LibraryCalls != nil && o.FlowIRDir == "" {
		return fmt.Errorf("--library-calls needs --flow-ir")
	}
	if o.Interceptors && o.FlowIRDir == "" {
		return fmt.Errorf("--interceptors needs --flow-ir")
	}
	if o.PanicValues && !o.CallerCopies {
		return fmt.Errorf("--panic-values needs --caller-copies")
	}
	if o.ClosedSources && o.FlowIRDir == "" {
		return fmt.Errorf("--closed-sources needs --flow-ir")
	}
	if o.RemoteSites && !o.ClosedDispatch {
		return fmt.Errorf("--remote-sites needs --closed-dispatch")
	}
	if o.ClosedDispatch && o.FlowIRDir == "" {
		return fmt.Errorf("--closed-dispatch needs --flow-ir")
	}
	if o.UnusedArgs && (o.FlowIRDir == "" || o.FlowIRDeps) {
		return fmt.Errorf("--unused-args needs --flow-ir and does not go with --flow-ir-deps")
	}
	if (o.FlowIRNoBody != "" || o.FlowIRDepsReport != "") && !o.FlowIRDeps {
		return fmt.Errorf("--flow-ir-no-body and --flow-ir-deps-report need --flow-ir-deps")
	}
	switch o.Dispatch {
	case "", "off", "vta", "cha":
	default:
		return fmt.Errorf("--dispatch must be off|vta|cha, got %q", o.Dispatch)
	}
	var lopts []loader.Option
	if o.FormatVerbs {
		lopts = append(lopts, loader.FindPrintf())
	}
	if o.ClosedDispatch {
		lopts = append(lopts, loader.FindUniverse(o.ClosedDispatchOffTags, o.ClosedDispatchBuildTags))
	}
	ld, err := loader.Load(o.RepoDir, o.Scope, o.Verbose, !o.IncludeMocks, o.AllowMissingScope, o.MockPaths, lopts...)
	if err != nil {
		return err
	}
	uni := ld.Universe // nil unless ClosedDispatch and the program is whole
	// stub: with RemoteSites, a generated gRPC client stub method (see
	// grpcStub).
	// callStub: a stub that calls the client connection (see clientCall).
	var stub, callStub func(*types.Func) string
	if o.RemoteSites {
		if uni == nil {
			fmt.Fprintf(os.Stderr, "remote-sites: no site is remote: %s\n", ld.UniverseWhy)
		}
		stub = grpcStub(ld, uni)
		callStub = clientCall(ld, uni, stub)
	}
	repo := ld.Module
	if repo == "" {
		repo = filepath.Base(o.RepoDir)
	}
	owner := hash.Owner{Repo: repo, Modules: ld.Modules}
	mode := o.Dispatch
	if mode == "" {
		mode = "vta"
	}

	inScope := inScopeSet(ld.InitPkgs)

	// declaringScopePkg locates the in-scope package owning a Pkg==nil generic
	// instantiation (or a closure nested in one) via its declaring object.
	// Plain reads only — Origin() would Build() packages mid-iteration and
	// perturb which functions have bodies (CGF-byte-visible side effect).
	declaringScopePkg := func(fn *ssa.Function) *ssa.Package {
		for f := fn; f != nil; f = f.Parent() {
			if obj := f.Object(); obj != nil && obj.Pkg() != nil {
				return ld.Prog.Package(obj.Pkg())
			}
		}
		return nil
	}
	// emittable: has a body, belongs to an in-scope package — directly, or for
	// package-less functions (Pkg==nil) via the declaring object's package —
	// and is not in an excluded file. Shared with the dispatch resolver so every
	// resolved target links to an emitted function (no dangling callee iids).
	//
	// Pkg==nil covers two kinds, both wanted:
	//   - generic instantiations (TypeArgs set), real bodies;
	//   - SYNTHETIC WRAPPERS: `$bound` method values, `$thunk` method
	//     expressions, and embedded-promotion wrappers. x/tools' createBound
	//     sets no Pkg and Synthetic != "", so these used to be rejected here and
	//     in the resolver, which made `BatchFn: i.handleEventsBatch` resolve to
	//     ZERO targets — the call site went opaque and the whole callee body was
	//     invisible from it. Method values are common in services.
	// declaringScopePkg keeps this scope-limited: a `(*sync.Mutex).Lock$bound`
	// resolves to `sync`, which is out of scope, so it is still dropped.
	emittable := func(fn *ssa.Function) bool {
		if fn == nil || len(fn.Blocks) == 0 {
			return false
		}
		if fn.Pkg != nil {
			return inScope[fn.Pkg] && !excludedFile(fileOf(fn), ld.IsMockFile)
		}
		if len(fn.TypeArgs()) == 0 && fn.Synthetic == "" {
			return false // package-less, neither an instance nor a wrapper
		}
		sp := declaringScopePkg(fn)
		return sp != nil && inScope[sp] && !excludedFile(fileOf(fn), ld.IsMockFile)
	}
	// Collect emittable functions: user code, has body, not test/mock — now
	// including generic instantiations. droppedGeneric counts the residual gap:
	// in-scope instantiations still skipped (unbuilt body / excluded file).
	droppedGeneric := 0
	var fns []*ssa.Function
	for fn := range ssautil.AllFunctions(ld.Prog) {
		if emittable(fn) {
			fns = append(fns, fn)
			continue
		}
		if len(fn.TypeArgs()) > 0 {
			if sp := declaringScopePkg(fn); sp != nil && inScope[sp] {
				droppedGeneric++
			}
		}
	}
	// ssautil.AllFunctions reaches a method of an unexported type only when the
	// package converts the type to an interface. A package that returns such a
	// type from an exported function never does, and the module that calls it
	// then links to a summary that does not exist. So emit the declared methods
	// of every named type of an in-scope package. FuncValue reads the table of
	// declared functions; MethodValue would create functions and change the
	// output.
	have := make(map[*ssa.Function]bool, len(fns))
	for _, fn := range fns {
		have[fn] = true
	}
	for _, sp := range ld.InitPkgs {
		scope := sp.Pkg.Scope()
		for _, name := range scope.Names() {
			tn, ok := scope.Lookup(name).(*types.TypeName)
			if !ok || tn.IsAlias() {
				continue
			}
			named, ok := tn.Type().(*types.Named)
			if !ok || named.TypeParams().Len() > 0 {
				continue
			}
			for i := 0; i < named.NumMethods(); i++ {
				if fn := ld.Prog.FuncValue(named.Method(i)); fn != nil && !have[fn] && emittable(fn) {
					have[fn] = true
					fns = append(fns, fn)
				}
			}
		}
	}
	sort.Slice(fns, func(i, j int) bool { return hash.FuncLess(fns[i], fns[j]) })

	// Precompute iids for all in-scope functions (needed to embed callee iids).
	iidOf := map[*ssa.Function][]byte{}
	for _, fn := range fns {
		iidOf[fn] = owner.IID(fn)
	}

	// Dispatch: replay a cgstore snapshot when one validates against this
	// commit + function universe; otherwise build the vta/cha graph live (and,
	// with the store enabled, persist what emit consumed after the CGF write).
	// Functions that dependency modules declare: dispatch may name them, and a
	// call to one links to the summary in that module's own CGF.
	ext := callgraph.NewExternals(ld.Prog, owner, ld.DepPackages(), func(fn *ssa.Function) bool {
		return excludedFile(fileOf(fn), ld.IsMockFile)
	}, !o.NoDepImpls)
	if o.FlowIRDir != "" {
		ext.Standard = ld.IsStandard
	}
	// Building dependency bodies can create instances of in-scope generic
	// functions that the collection above never saw. Only functions collected
	// above get an iid, so only they may be targets.
	keep := emittable
	if o.DepBodies {
		known := make(map[*ssa.Function]bool, len(fns))
		for _, fn := range fns {
			known[fn] = true
		}
		keep = func(fn *ssa.Function) bool { return known[fn] && emittable(fn) }
	}
	disp, resolver, store, tCG, dispatchLabel := resolveDispatch(o, ld, repo, mode, iidOf, keep, ext)
	// fdisp answers the functions that tie on hash.FuncLess as one (see
	// tiedDispatcher); disp stays the call graph's own, for its census.
	fdisp := tieDispatch(disp, fns)
	depTiming := ""
	if ld.TDeps > 0 {
		depTiming = fmt.Sprintf(" dep-bodies=%s", ld.TDeps.Round(time.Millisecond))
	}
	fmt.Fprintf(os.Stderr, "pc-fe timing: load=%s ssa-build=%s%s dispatch[%s]=%s (in-scope pkgs=%d, mocks-excluded=%d, procs=%d)\n",
		ld.TLoad.Round(time.Millisecond), ld.TBuild.Round(time.Millisecond), depTiming,
		dispatchLabel, tCG.Round(time.Millisecond), len(ld.InitPkgs), ld.NMocks, runtime.GOMAXPROCS(0))

	// Build Function facts, grouped by package.
	byPkg := map[string]*pb.CgfPackage{}
	getPkg := func(path string) *pb.CgfPackage {
		if p, ok := byPkg[path]; ok {
			return p
		}
		p := &pb.CgfPackage{
			Repo:          repo,
			CommitSha:     ld.CommitSHA,
			PackagePath:   path,
			SchemaVersion: schemaVersion,
			Language:      "go",
		}
		byPkg[path] = p
		return p
	}

	// capturing: live graph built AND the store wants a snapshot of what emit
	// consumed (the cached path never re-persists — bytes would be identical).
	capturing := store != nil && resolver != nil
	type callerCap struct {
		pkg string
		ce  *spb.CallerEdges
	}
	var caps []callerCap
	fnByIID := map[string]*pb.Function{}
	fo := o.flowOpts()
	fo.Paths = relpath.New(o.RepoDir)
	fo.Emittable = emittable
	fo.RemoteClients = flow.BuildRemoteClientIndex(ld.Prog, o.PbPaths)
	fo.VarInits = flow.BuildVarInitIndex(ld.Prog)
	if fo.TopicCells {
		fo.Topics = flow.BuildTopicIndex(ld.Prog, fns)
	}
	nRemoteSites := 0
	var sc siteCensus
	flowPkgs := map[string]*flowir.Package{}
	var flowRecords []flowRecord // with CallerCopies: written after the loop
	flowIID := func(f *ssa.Function) []byte {
		if id, ok := iidOf[f]; ok {
			return id
		}
		return owner.IID(f)
	}
	var entered map[*ssa.Function][][]byte // see writeCallerCopies
	// flowEntry states, in the Flow IR, that outside callers enter fn through
	// the given parameters. It is taken from the contract facts themselves, so
	// it does not depend on which of two same-named contracts the CGF lists.
	flowEntry := func(fn *ssa.Function, kind, contract string, params []uint32, streams ...flowir.StreamParam) {
		if o.FlowIRDir == "" || fn == nil {
			return
		}
		if fp := flowPkgs[hash.PackagePath(fn)]; fp != nil {
			iids := entered[fn]
			if len(iids) == 0 {
				iids = [][]byte{flowIID(fn)}
			}
			for _, iid := range iids {
				fp.AddStreamEndpoint(fn, iid, kind, contract, params, streams)
			}
		}
	}
	var api *grpcapi.Index
	if o.FlowIRDir != "" {
		api = grpcapi.New(ld.Packages(), fns)
	}
	hasRecord := map[*ssa.Function]bool{}
	var recorded func(*ssa.Function) bool
	if o.FunctionValues {
		for _, fn := range fns {
			hasRecord[fn] = true
		}
		recorded = func(fn *ssa.Function) bool { return hasRecord[fn] }
	}
	var senders *flowir.Senders
	if o.FlowIRDir != "" && o.Requests {
		senders = flowir.NewSenders(fns, recorded)
	}
	o.LibraryCalls.SetRecords(fns)
	callTargets := map[ssa.CallInstruction][]*ssa.Function{} // with Interceptors
	for _, fn := range fns {
		f, ce, fnSC, built := buildFunction(owner, ext, fdisp, fn, iidOf, capturing, fo, ld.IsMockFile, uni, stub, callStub)
		if o.FlowIRDir != "" {
			key := hash.PackagePath(fn)
			fp := flowPkgs[key]
			if fp == nil {
				fp = flowir.NewPackage(key, buildinfo.Version("pc-fe"))
				fp.TextFree = o.TextFreeTypes
				fp.MapKeyTests = o.MapKeyTests
				fp.MapFieldGroups = o.MapFieldGroups
				fp.ClosedSources = o.ClosedSources
				fp.RemoteSites = o.RemoteSites
				fp.Requests = o.Requests
				fp.Topics = fo.Topics
				fp.Senders = senders
				fp.StepOrder = o.StepOrder
				fp.Checks = o.Checks
				fp.Characters = o.Characters
				fp.Library = o.LibraryCalls
				fp.API = api
				fp.Interceptors = o.Interceptors
				fp.HasRecord = recorded
				if o.FormatVerbs {
					fp.Printf = ld.Printf
				}
				flowPkgs[key] = fp
			}
			info := flowir.InfoOf(owner, f, built)
			if o.Interceptors {
				for ci, id := range built.Sites {
					for _, t := range info.Calls[id].Targets {
						callTargets[ci] = append(callTargets[ci], t.Fn)
					}
				}
			}
			if o.CallerCopies {
				flowRecords = append(flowRecords, flowRecord{pkg: fp, fn: fn, info: info, sites: built.Sites, generated: f.Generated})
			} else if why := fp.AddFunction(fn, info, built.Sites, flowIID); why != "" {
				fmt.Fprintf(os.Stderr, "flowir: BODY_NONE %s: %s\n", f.Fqn, why)
			}
		}
		if f.Flow != nil {
			for _, cs := range f.Flow.Callsites {
				if cs.Kind == pb.CallSite_INVOKES_REMOTE {
					nRemoteSites++
				}
			}
		}
		sc.add(fnSC)
		pkgPath := hash.PackagePath(fn)
		getPkg(pkgPath).Functions = append(getPkg(pkgPath).Functions, f)
		fnByIID[string(f.Id.Iid)] = f
		if ce != nil {
			caps = append(caps, callerCap{pkgPath, ce})
		}
	}
	if o.CallerCopies {
		entered = writeCallerCopies(ld, flowRecords, flowIID, o)
		flowRecords = nil
	}
	// Boundaries recovered through method-set identity, and the ones
	// still lost — a gRPC-shaped call the detector could not classify is a
	// silently missing boundary, so it is reported, never swallowed.
	if rc := fo.RemoteClients; rc != nil {
		if rc.Linked > 0 {
			fmt.Fprintf(os.Stderr, "remote-clients: %d call site(s) linked to a generated <Svc>Client by method-set identity\n", rc.Linked)
		}
		if n := len(rc.Unclassified); n > 0 {
			sites := 0
			for _, v := range rc.Unclassified {
				sites += v
			}
			fmt.Fprintf(os.Stderr, "remote-warn: %d gRPC-shaped call site(s) on %d receiver type(s) NOT classified as INVOKES_REMOTE (no pb <Svc>Client satisfies the interface): %s\n",
				sites, n, strings.Join(rc.TopUnclassified(5), ", "))
		}
		if n := len(rc.Ambiguous); n > 0 {
			fmt.Fprintf(os.Stderr, "remote-warn: %d receiver type(s) satisfied by MORE THAN ONE pb <Svc>Client — refused, boundary not emitted: %v\n", n, rc.Ambiguous)
		}
	}
	ge, allG, someG := 0, 0, 0
	switch d := disp.(type) {
	case *callgraph.Resolver:
		if d != nil {
			ge, allG, someG = d.GenericEdges, d.SitesAllGeneric, d.SitesSomeGeneric
		}
	case *callgraph.SnapshotResolver:
		ge, allG, someG = d.GenericEdges, d.SitesAllGeneric, d.SitesSomeGeneric
	}
	if droppedGeneric > 0 || ge > 0 {
		fmt.Fprintf(os.Stderr,
			"generics-gap: dropped_instantiations=%d (in-scope origin) dropped_edges=%d sites_all_targets_generic=%d sites_some_targets_generic=%d\n",
			droppedGeneric, ge, allG, someG)
	}
	// opaque census (no --quiet flag exists yet to gate this behind): total
	// call sites, how many are opaque to the core's default leaf, and why —
	// capped fan-out (resolver.TargetsAt's cappedOpaque) vs. genuinely
	// unresolved dynamic dispatch (zero targets, not capped) vs. a resolved
	// target that never got emitted (the "dangling callee iid" warn below).
	// external counts sites with a target in a dependency module (its iid is
	// the one that module's own CGF has); dep-impls counts the interface calls
	// whose targets are the declared implementations in dependencies. A replay
	// from the cgstore does not know the second, so it leaves it out.
	opaqueLine := fmt.Sprintf("opaque: sites=%d opaque=%d capped=%d unresolved=%d dangling=%d external=%d",
		sc.sites, sc.opaque, sc.capped, sc.unresolved, sc.dangling, sc.external)
	if o.ClosedDispatch {
		if uni == nil {
			fmt.Fprintf(os.Stderr, "closed-dispatch: no site is closed: %s\n", ld.UniverseWhy)
		} else {
			fmt.Fprintf(os.Stderr, "closed-dispatch: sites with a dependency target closed=%d (stand-in left out), sites with no implementation closed=%d (no entry)\n", sc.closed, sc.closedEmpty)
			if o.RemoteSites {
				hooks := make([]string, 0, len(ld.GrpcHooks))
				for k, n := range ld.GrpcHooks {
					hooks = append(hooks, fmt.Sprintf("%s=%d", k, n))
				}
				sort.Strings(hooks)
				if len(hooks) == 0 {
					hooks = []string{"none"}
				}
				fmt.Fprintf(os.Stderr, "remote-sites: program code the gRPC library can run in a call (not looked for), uses: %s\n", strings.Join(hooks, " "))
				if n, d := ld.StubBuilds(); n > 0 {
					fmt.Fprintf(os.Stderr, "remote-sites: stub packages built outside the scope: %d (%s)\n", n, d.Round(time.Millisecond))
				}
				keys := make([]string, 0, len(sc.notRemote.count))
				for k := range sc.notRemote.count {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					fmt.Fprintf(os.Stderr, "remote-sites: not remote: %d: %s\n", sc.notRemote.count[k], k)
					for _, e := range sc.notRemote.examples[k] {
						fmt.Fprintf(os.Stderr, "remote-sites:   e.g. %s\n", e)
					}
				}
				fmt.Fprintf(os.Stderr, "remote-sites: other interface calls remote (every method a client stub): %d\n", sc.dispatchRemote)
				keys = keys[:0]
				for k := range sc.dispatchNotRemote.count {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					fmt.Fprintf(os.Stderr, "remote-sites: other interface call with a stub target, not remote: %d: %s\n", sc.dispatchNotRemote.count[k], k)
					for _, e := range sc.dispatchNotRemote.examples[k] {
						fmt.Fprintf(os.Stderr, "remote-sites:   e.g. %s\n", e)
					}
				}
			}
			if len(uni.Outside) > 0 {
				fmt.Fprintf(os.Stderr, "closed-dispatch: main packages outside the scope looked at (%d): %s\n", len(uni.Outside), strings.Join(uni.Outside, ", "))
			}
			if len(uni.Separate) > 0 {
				fmt.Fprintf(os.Stderr, "closed-dispatch: main packages of nested modules left out, as they import none of the repository's modules (%d): %s\n", len(uni.Separate), strings.Join(uni.Separate, ", "))
			}
		}
	}
	if r, ok := disp.(*callgraph.Resolver); ok && r != nil {
		opaqueLine += fmt.Sprintf(" dep-impls=%d", sc.depImpls)
	}
	fmt.Fprintln(os.Stderr, opaqueLine)
	// How many client URLs were recovered, and how many
	// only as a suffix behind an unresolved base — the share the core's suffix
	// match has to absorb.
	if !o.NoHTTPCalls {
		fmt.Fprintf(os.Stderr, "http-calls: %d sites, resolved_path=%d, dynamic_base=%d, unknown_method=%d, eval_budget=%d\n",
			sc.http.Sites, sc.http.ResolvedPath, sc.http.DynamicBase, sc.http.UnknownMethod, sc.http.EvalBudget)
	}

	if o.Interceptors {
		found := serverInterceptors(fns, func(_ *ssa.Function, ci ssa.CallInstruction) []*ssa.Function { return callTargets[ci] })
		for _, fn := range fns {
			if request, ok := found[fn]; ok {
				flowEntry(fn, "grpc-interceptor", "", []uint32{request})
			}
		}
		fmt.Fprintf(os.Stderr, "interceptors: %d function(s) get the message of each gRPC request\n", len(found))
	}

	// gRPC contract facts: GRPCMethod endpoints + handler binds_to.
	nGrpc := 0
	served := map[grpcapi.Handler]bool{}
	grpcEntry := func(fn *ssa.Function, name string) {
		if h := (grpcapi.Handler{Fn: fn, Name: name}); !served[h] {
			served[h] = true
			params, streams := handlerRequests(fn)
			flowEntry(fn, "grpc", name, params, streams...)
		}
	}
	for _, gm := range contracts.ExtractAll(ld.Prog, inScope, owner) {
		if gm.HandlerFn == nil {
			continue
		}
		name := api.FullName(gm.Pkg, gm.Service, gm.Method)
		if name == "" {
			name = flowir.IID(gm.ContractIID)
		}
		grpcEntry(gm.HandlerFn, name)
		if gm.Shadowed {
			continue
		}
		nGrpc++
		pkgPath := hash.PackagePath(gm.HandlerFn)
		cp := getPkg(pkgPath)
		cp.GrpcMethods = append(cp.GrpcMethods, &pb.GrpcMethod{
			Iid:             gm.ContractIID,
			FullName:        gm.FullName,
			HandlerIid:      gm.HandlerIID,
			EndpointIid:     gm.ContractIID,
			ClientStreaming: gm.ClientStreaming,
			ServerStreaming: gm.ServerStreaming,
		})
		cp.Endpoints = append(cp.Endpoints, &pb.Endpoint{
			Iid:            gm.ContractIID,
			Kind:           pb.Endpoint_GRPC,
			UntrustedInput: true,
			Name:           gm.FullName,
		})
		if f := fnByIID[string(gm.HandlerIID)]; f != nil {
			f.BindsTo = append(f.BindsTo, gm.ContractIID)
			// Structural sourcing for gRPC handlers — the
			// request-message params are untrusted input, same as GraphQL
			// resolver args. This is what lets getter canonicalization drop
			// pb-getter callsites without losing the catalog's
			// `Request).Get*` sourcing (those callsites cease to exist).
			f.SourceParams = mergeParams(f.SourceParams, requestParamIdxs(gm.HandlerFn, o.PbPaths))
		}
	}

	// The Flow IR has more entries than the CGF: also the methods of a server
	// that has them from an embedded type, or that embeds no generated type.
	for _, h := range api.Handlers(ld.Prog, inScope, fns) {
		grpcEntry(h.Fn, h.Name)
	}

	// A cheap corollary of the requested-vs-loaded guard. A repo whose closure declares an
	// `Unimplemented<Svc>Server` IS a gRPC server; extracting zero handlers from
	// it means the packages that implement them are not in the analysis, and
	// without this check the run exits 0.
	// A warning, not a failure: we cannot prove the handlers are in THIS scope
	// (a client-only repo legitimately sees the server type through its deps).
	if ld.HasGRPCServer && nGrpc == 0 && len(served) == 0 {
		fmt.Fprintf(os.Stderr,
			"emit-warn: this closure declares an Unimplemented<Svc>Server but 0 gRPC handlers "+
				"were extracted — chains root at endpoints, so a CGF with no entry surface finds "+
				"nothing. Check the scope covers the handler packages\n")
	}

	// GraphQL resolver facts: field endpoints + resolver binds_to + untrusted
	// arg seeding via source_params.
	nGql := 0
	for _, gf := range graphql.Extract(ld.Prog, inScope, owner) {
		nGql++
		pkgPath := hash.PackagePath(gf.ResolverFn)
		cp := getPkg(pkgPath)
		args := make([]*pb.GraphqlArg, 0, len(gf.Args))
		for _, a := range gf.Args {
			args = append(args, &pb.GraphqlArg{Name: a.Name, ParamIdx: a.ParamIdx})
		}
		cp.GraphqlFields = append(cp.GraphqlFields, &pb.GraphqlField{
			Iid:         gf.FieldIID,
			TypeField:   gf.TypeField,
			ResolverIid: gf.ResolverIID,
			EndpointIid: gf.FieldIID,
			Args:        args,
		})
		cp.Endpoints = append(cp.Endpoints, &pb.Endpoint{
			Iid:            gf.FieldIID,
			Kind:           pb.Endpoint_GRAPHQL,
			UntrustedInput: true,
			Name:           gf.TypeField,
		})
		contract := flowir.IID(gf.FieldIID)
		var named []flowir.Argument
		if o.Requests {
			contract = flowir.GraphQLContract(gf.TypeField)
			for _, a := range gf.Args {
				named = append(named, flowir.Argument{Param: a.ParamIdx, Name: a.Name})
			}
		}
		if o.ClosedSources && o.FlowIRDir != "" {
			if fp := flowPkgs[hash.PackagePath(gf.ResolverFn)]; fp != nil {
				var closed []flowir.Closed
				for _, c := range graphql.ClosedArgs(ld.Prog, gf) {
					fc := flowir.Closed{Param: c.Param}
					for _, st := range c.Steps {
						fc.Steps = append(fc.Steps, flowir.ClosedStep{Owner: st.Owner, Field: st.Field, Elem: st.Elem, Deref: st.Deref})
					}
					closed = append(closed, fc)
					fmt.Fprintf(os.Stderr, "closed-source: %s param %d %s: %s (gqlgen source model: input decoded by the generated unmarshalers)\n",
						gf.TypeField, c.Param, c.Key, c.Proof)
				}
				fp.AddClosedEndpoint(gf.ResolverFn, flowIID(gf.ResolverFn), "graphql", contract, gf.ArgParamIdx, closed, named)
			}
		} else {
			flowEntry(gf.ResolverFn, "graphql", contract, gf.ArgParamIdx)
		}
		if f := fnByIID[string(gf.ResolverIID)]; f != nil {
			f.BindsTo = append(f.BindsTo, gf.FieldIID)
			f.SourceParams = mergeParams(f.SourceParams, gf.ArgParamIdx)
		}
	}

	// Kafka: the cells were emitted per function; a
	// push consumer callback (sarama ConsumeClaim) is also an entry point —
	// Endpoint{MESSAGE} + binds_to per topic it is bound to.
	nMsg := 0
	if fo.TopicCells {
		for _, cb := range fo.Topics.Callbacks() {
			f := fnByIID[string(iidOf[cb.Fn])]
			if f == nil {
				continue // bound to a callback outside the emitted set
			}
			cp := getPkg(hash.PackagePath(cb.Fn))
			for _, t := range cb.Topics {
				sym, name := flow.TopicCell(t)
				nMsg++
				if !hasEndpoint(cp, sym) {
					cp.Endpoints = append(cp.Endpoints, &pb.Endpoint{
						Iid:            sym,
						Kind:           pb.Endpoint_MESSAGE,
						UntrustedInput: true,
						Name:           name,
					})
				}
				if !containsIID(f.BindsTo, sym) {
					f.BindsTo = append(f.BindsTo, sym)
				}
			}
		}
		tc := sc.topics
		tc.Consume.Add(fo.Topics.Bind)
		fmt.Fprintf(os.Stderr, "topics: produce=%s consume=%s cells=%d eval_budget=%d\n",
			topicSide(tc.Produce), topicSide(tc.Consume), len(tc.Cells), tc.Produce.EvalBudget+tc.Consume.EvalBudget)
	}

	// HTTP routes: Endpoint{HTTP} + HttpRoute + the
	// handler's binds_to, from router registrations.
	nHTTP, unroutedHandlers := 0, 0
	if !o.NoHTTPRoutes {
		routes, cen := httproute.Extract(ld.Prog, fns, fdisp, emittable)
		routed := map[*ssa.Function]bool{}
		for _, rt := range routes {
			hid, ok := iidOf[rt.Handler]
			if !ok {
				continue // Extract only returns emittable handlers
			}
			nHTTP++
			cp := getPkg(hash.PackagePath(rt.Handler))
			cp.HttpRoutes = append(cp.HttpRoutes, &pb.HttpRoute{
				Iid:           rt.IID,
				Method:        rt.Method,
				Path:          rt.Path,
				Display:       rt.Display,
				HandlerIid:    hid,
				EndpointIid:   rt.IID,
				RequestParams: rt.RequestParams,
				Framework:     rt.Framework,
			})
			// one Endpoint per contract per package: two handlers serving
			// the same method+path (two servers in one repo) share it
			if !hasEndpoint(cp, rt.IID) {
				cp.Endpoints = append(cp.Endpoints, &pb.Endpoint{
					Iid:            rt.IID,
					Kind:           pb.Endpoint_HTTP,
					UntrustedInput: true,
					Name:           rt.Method + " " + rt.Display,
				})
			}
			if f := fnByIID[string(hid)]; f != nil {
				if !containsIID(f.BindsTo, rt.IID) {
					f.BindsTo = append(f.BindsTo, rt.IID)
				}
				// The request object is NOT a source by default in
				// the CGF — it is a context.Context factory.
				if o.HTTPSeedRequest {
					f.SourceParams = mergeParams(f.SourceParams, rt.RequestParams)
				}
				if o.HTTPSeedRequest || o.FlowIRHTTPStarts {
					routed[rt.Handler] = true
					contract := flowir.IID(rt.IID)
					if o.Requests {
						contract = flowir.HTTPContract(rt.Method, rt.Path)
					}
					flowEntry(rt.Handler, "http", contract, rt.RequestParams)
				}
			}
		}
		if o.HTTPSeedRequest || o.FlowIRHTTPStarts {
			for _, fn := range httproute.Handlers(ld.Prog, fns, fdisp) {
				f := fnByIID[string(iidOf[fn])]
				if f == nil || routed[fn] {
					continue
				}
				unroutedHandlers++
				params := httproute.RequestParams(fn)
				if o.HTTPSeedRequest {
					f.SourceParams = mergeParams(f.SourceParams, params)
				}
				flowEntry(fn, "http", flowir.IID(hash.ContractIID("http:handler "+fn.String())), params)
			}
			fmt.Fprintf(os.Stderr, "http-starts: %d handlers, %d of them without a route\n", len(routed)+unroutedHandlers, unroutedHandlers)
		}
		fmt.Fprintf(os.Stderr, "http-routes: %d routes%s handlers_unresolved=%d prefixes_unresolved=%d eval_budget=%d\n",
			cen.Routes, frameworkCounts(cen.ByFramework), cen.HandlersUnresolved, cen.PrefixesUnresolved, cen.EvalBudget)
	}

	// Monoculture guard. Zero contracts AND zero remote
	// call sites means the frontend recognised no boundary of any kind: the
	// CGF has no entry surface and no egress, so every query over it answers
	// "nothing". That is almost never a property of the code — it is an
	// unsupported generator or a pb layout the heuristic does not match.
	// HTTP routes and client sites count as boundaries, and so do the handlers
	// without a route when the output has them as starts.
	//
	// noContracts is checked here (loud hint printed immediately) but the
	// --require-contracts error is returned only AFTER the CGF write loop
	// below: a CI run that hits exit 3 still gets the artifact on disk to
	// diagnose, instead of nothing at all.
	noContracts := nGrpc == 0 && len(served) == 0 && nGql == 0 && nRemoteSites == 0 && nHTTP == 0 && unroutedHandlers == 0 && sc.http.Sites == 0 &&
		nMsg == 0 && len(sc.topics.Cells) == 0
	if noContracts {
		fmt.Fprint(os.Stderr, noContractsHint(o))
	}

	outDir := o.OutDir
	if outDir == "" {
		outDir = filepath.Join(o.RepoDir, "..", "output", "cgf", sanitize(repo))
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}

	nfns := 0
	paths := make([]string, 0, len(byPkg))
	for p := range byPkg {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		cp := byPkg[p]
		nfns += len(cp.Functions)
		blob, err := proto.MarshalOptions{Deterministic: true}.Marshal(cp)
		if err != nil {
			return err
		}
		fpath := filepath.Join(outDir, sanitize(p)+".pb")
		if err := os.WriteFile(fpath, blob, 0o644); err != nil {
			return err
		}
		if o.Verbose {
			fmt.Fprintf(os.Stderr, "wrote %s (%d functions)\n", fpath, len(cp.Functions))
		}
	}

	if o.FlowIRDir != "" {
		// The dependency walk runs after the CGF files are on disk: with
		// --flow-ir-deps the CGF bytes must be the ones the option-off run
		// writes, and building dependency packages must not be able to reach
		// back into them.
		var deps *depFlowIR
		var getters *pbGetterCount
		if o.FlowIRDeps {
			deps, err = buildDepFlowIR(o, ld, owner, fdisp, fns, iidOf, flowIID, fo.Paths)
			if err != nil {
				return err
			}
		} else {
			// the walk above reaches these getters too; without it, only the
			// generated protobuf getters get their dependency body
			var c pbGetterCount
			deps, c = buildPbGetterFlowIR(o, ld, owner, fdisp, fns, flowIID, fo.Paths)
			getters = &c
		}
		if err := writeFlowIR(o.FlowIRDir, ld.Prog, ld.InitPkgs, paths, flowPkgs, byPkg, deps, o.TextFreeTypes, o.MapKeyTests, o.IfaceMethods, o.RemoteSites, o.FunctionValues); err != nil {
			return err
		}
		if getters != nil {
			fmt.Fprintln(os.Stderr, getters.summary())
			if o.UnusedArgs {
				fmt.Fprintln(os.Stderr, getters.unused.summary())
			}
		} else if deps != nil {
			if o.FlowIRDepsReport != "" {
				if err := os.WriteFile(o.FlowIRDepsReport, []byte(deps.report()), 0o644); err != nil {
					return err
				}
			}
			fmt.Fprintln(os.Stderr, deps.summary())
		}
	}

	// The CGF is now on disk — safe to fail the run for CI without leaving the
	// operator with nothing to diagnose.
	if noContracts && o.RequireContracts {
		return ErrNoContracts
	}

	// Persist the dispatch snapshot + satisfaction facts AFTER a successful CGF
	// write (a snapshot must never outlive a failed emit). Best-effort: a write
	// failure costs the next run a rebuild, not correctness.
	if capturing {
		tSat := time.Now()
		shards := map[string]*spb.PkgShard{}
		shard := func(pkg string) *spb.PkgShard {
			if s, ok := shards[pkg]; ok {
				return s
			}
			s := &spb.PkgShard{Pkg: pkg}
			shards[pkg] = s
			return s
		}
		for _, c := range caps {
			shard(c.pkg).Callers = append(shard(c.pkg).Callers, c.ce)
		}
		idx := satisfaction.Build(typesPkgs(ld.InitPkgs))
		for _, r := range idx.Types {
			shard(r.Pkg).Types = append(shard(r.Pkg).Types, &spb.TypeFingerprint{TypeKey: r.Key, Msfp: r.Msfp})
		}
		for _, r := range idx.Ifaces {
			shard(r.Pkg).Ifaces = append(shard(r.Pkg).Ifaces, &spb.IfaceFingerprint{IfaceKey: r.Key, Ifp: r.Ifp})
		}
		for _, p := range idx.Pairs {
			shard(p.Pkg).SatPairs = append(shard(p.Pkg).SatPairs, &spb.SatPair{TypeKey: p.TypeKey, IfaceKey: p.IfaceKey, PointerOnly: p.PointerOnly})
		}
		snap := &cgstore.Snapshot{
			Meta: &spb.Meta{
				SchemaVersion:    cgstore.SchemaVersion,
				Repo:             repo,
				CommitSha:        ld.CommitSHA,
				ParentSha:        loader.GitParent(o.RepoDir),
				Scope:            o.Scope,
				PcfeVersion:      pcfeVersionHex(),
				GoToolchain:      runtime.Version(),
				CgMode:           mode,
				CapN:             callgraph.DefaultFanoutCap,
				ExcludeMocks:     !o.IncludeMocks,
				FieldPaths:       !o.NoFieldPaths,
				ClosureFlow:      !o.NoClosureFlow,
				FnSetHash:        fnSetHash(iidOf),
				CreatedUnix:      time.Now().Unix(),
				DispatchWallMs:   tCG.Milliseconds(),
				GenericEdges:     int32(ge),
				SitesAllGeneric:  int32(allG),
				SitesSomeGeneric: int32(someG),
			},
			Shards: shards,
		}
		if err := store.Write(snap); err != nil {
			fmt.Fprintf(os.Stderr, "cgstore: write failed: %v\n", err)
		} else if o.Verbose {
			fmt.Fprintf(os.Stderr, "cgstore: wrote snapshot commit=%s (shards=%d callers=%d sat_pairs=%d, satisfaction+write=%s)\n",
				short(ld.CommitSHA), len(shards), len(caps), len(idx.Pairs), time.Since(tSat).Round(time.Millisecond))
		}
	}

	if o.Mode == "mr" {
		m, err := buildManifest(o, byPkg)
		if err != nil {
			return err
		}
		// .json, so the core's load_dir (*.pb only) never sees it
		if err := writeManifest(outDir, m); err != nil {
			return err
		}
		fmt.Printf("mr base=%s head=%s changed_files=%d changed_fns=%d\n",
			short(o.Base), short(o.Head), len(m.ChangedFiles), len(m.ChangedFns))
	}
	fmt.Printf("repo=%s commit=%s packages=%d functions=%d out=%s\n",
		repo, short(ld.CommitSHA), len(byPkg), nfns, outDir)
	return nil
}

// writeFlowIR writes one Flow IR file per CGF package file, under the same
// base name, and says on stderr how many bodies were analysed. deps, when not
// nil, holds the Flow IR of the dependency functions (--flow-ir-deps): its
// files go into the same directory, under the dependency package path as base
// name, so the engine loads and links them like the others. The interfaces
// offered to the implements fact stay the option-off set: they are computed
// over the in-scope files only, so that enabling the dependency bodies cannot
// move an Implements row of an in-scope file. textFree states the text-free
// types fact in every file (Options.TextFreeTypes); mapKeyTests is
// Options.MapKeyTests.
func writeFlowIR(dir string, prog *ssa.Program, scope []*ssa.Package, pkgs []string, flowPkgs map[string]*flowir.Package, byPkg map[string]*pb.CgfPackage, deps *depFlowIR, textFree, mapKeyTests, ifaceMethods, remoteSites, functionValues bool) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	analysed, none, dup, conflict, dead := 0, 0, 0, 0, 0
	conflictSyms := map[string]bool{}
	remote := 0
	for _, p := range pkgs {
		if flowPkgs[p] == nil {
			flowPkgs[p] = flowir.NewPackage(p, buildinfo.Version("pc-fe"))
			flowPkgs[p].TextFree = textFree
			flowPkgs[p].MapKeyTests = mapKeyTests
			flowPkgs[p].RemoteSites = remoteSites
		}
	}
	all := make([]*flowir.Package, 0, len(pkgs))
	for _, p := range pkgs {
		all = append(all, flowPkgs[p])
	}
	depPaths := make([]string, 0, len(byPkg))
	if deps != nil {
		for p := range deps.flowPkgs {
			depPaths = append(depPaths, p)
		}
		sort.Strings(depPaths)
		for _, p := range depPaths {
			all = append(all, deps.flowPkgs[p])
		}
	}
	ifaces := outOfScopeInterfaces(prog, scope, pkgs)
	if functionValues {
		values := 0
		for _, fp := range all {
			fp.AddLibraryValues()
			values += fp.LibraryValues
			for _, why := range fp.LibraryFailed {
				fmt.Fprintf(os.Stderr, "flowir: BODY_NONE %s\n", why)
			}
		}
		fmt.Fprintf(os.Stderr, "function-values: %d record(s) for library functions that are used as values\n", values)
	}
	for _, fp := range all {
		fp.Resolve(all...)
		fp.AddImplements(ifaces)
		fp.IfaceMethods = ifaceMethods
	}
	for _, p := range pkgs {
		fp := flowPkgs[p]
		analysed += fp.Analysed
		none += fp.None
		dup += fp.Duplicates
		conflict += fp.Conflicts
		for _, s := range fp.ConflictSymbols {
			conflictSyms[s] = true
		}
		dead += fp.DeadBlocks
		remote += fp.RemoteSiteCount
		blob, err := fp.Marshal()
		if err != nil {
			return err
		}
		if deps != nil {
			deps.inScopeBytes += len(blob)
		}
		if err := os.WriteFile(filepath.Join(dir, sanitize(p)+".pb"), blob, 0o644); err != nil {
			return err
		}
	}
	fmt.Fprintf(os.Stderr, "flowir: functions=%d BODY_ANALYSED=%d BODY_NONE=%d out=%s\n", analysed+none, analysed, none, dir)
	if dead > 0 {
		fmt.Fprintf(os.Stderr, "flowir: dead blocks left out (a constant condition cannot reach them): %d\n", dead)
	}
	if remoteSites {
		fmt.Fprintf(os.Stderr, "flowir: remote sites (Site.remote): %d\n", remote)
	}
	if dup+conflict > 0 {
		fmt.Fprintf(os.Stderr, "flowir: functions with an iid that an earlier function has: %d with equal content, %d with other content (dropped)\n", dup, conflict)
	}
	if len(conflictSyms) > 0 {
		names := make([]string, 0, len(conflictSyms))
		for s := range conflictSyms {
			names = append(names, s)
		}
		sort.Strings(names)
		if len(names) > 3 {
			names = names[:3]
		}
		fmt.Fprintf(os.Stderr, "flowir: iids with more than one content (all but the first dropped): %d, e.g. %s\n", len(conflictSyms), strings.Join(names, ", "))
	}
	if deps != nil {
		for _, p := range depPaths {
			fp := deps.flowPkgs[p]
			if len(fp.Proto().Functions) == 0 && len(fp.Proto().UnusedArgs) == 0 {
				continue // nothing was analysed or stated in it: no file
			}
			blob, err := fp.Marshal()
			if err != nil {
				return err
			}
			deps.depBytes += len(blob)
			if err := os.WriteFile(filepath.Join(dir, sanitize(p)+".pb"), blob, 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

// outOfScopeInterfaces are the named interface types of every package of the
// program that is not one of the analysed packages (the standard library and
// the dependencies), in the order of package path and name. The analysed
// packages are the scope and the packages that get a Flow IR file.
func outOfScopeInterfaces(prog *ssa.Program, scope []*ssa.Package, written []string) []*types.Named {
	skip := make(map[string]bool, len(scope)+len(written))
	for _, p := range written {
		skip[p] = true
	}
	for _, sp := range scope {
		if sp != nil && sp.Pkg != nil {
			skip[sp.Pkg.Path()] = true
		}
	}
	var pkgs []*types.Package
	for _, sp := range prog.AllPackages() {
		if sp.Pkg != nil && !skip[sp.Pkg.Path()] {
			pkgs = append(pkgs, sp.Pkg)
		}
	}
	sort.Slice(pkgs, func(i, j int) bool { return pkgs[i].Path() < pkgs[j].Path() })
	var out []*types.Named
	for _, tp := range pkgs {
		sc := tp.Scope()
		for _, name := range sc.Names() {
			tn, ok := sc.Lookup(name).(*types.TypeName)
			if !ok || tn.IsAlias() {
				continue
			}
			if n, ok := tn.Type().(*types.Named); ok {
				if _, ok := n.Underlying().(*types.Interface); ok {
					out = append(out, n)
				}
			}
		}
	}
	return out
}

// topicSide renders one side of the `topics:` census line.
func topicSide(c flow.TopicSideCensus) string {
	return fmt.Sprintf("%d (resolved %d, from_param %d, from_config %d, other %d)",
		c.Sites, c.Resolved, c.FromParam, c.FromConfig, c.Other)
}

// hasEndpoint reports whether cp already lists the endpoint iid.
func hasEndpoint(cp *pb.CgfPackage, iid []byte) bool {
	for _, e := range cp.Endpoints {
		if bytes.Equal(e.Iid, iid) {
			return true
		}
	}
	return false
}

func containsIID(ids [][]byte, iid []byte) bool {
	for _, id := range ids {
		if bytes.Equal(id, iid) {
			return true
		}
	}
	return false
}

// frameworkCounts renders the census's per-framework route counts, sorted:
// " (chi=6 gin=3)", or "" when there are none.
func frameworkCounts(m map[string]int) string {
	if len(m) == 0 {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", k, m[k]))
	}
	return " (" + strings.Join(parts, " ") + ")"
}

// ErrNoContracts is returned under --require-contracts when the extraction
// recognised no endpoint and no remote call site — no gRPC method, GraphQL
// field, HTTP route, start at an HTTP handler or message consumer, and no
// remote, HTTP client or Kafka topic site. Callers map it to exit 3.
var ErrNoContracts = errors.New("no contracts and no remote call sites extracted")

// noContractsHint is the loud version of the monoculture failure: the run
// "succeeds" with an empty result, and the user has no way to
// tell an unsupported generator from a repo layout the pb heuristic misses.
func noContractsHint(o Options) string {
	var b strings.Builder
	b.WriteString("\n")
	b.WriteString("pc-fe: NO CONTRACTS AND NO REMOTE CALLS were extracted from this repo.\n")
	b.WriteString("  The CGF has no entry surface (gRPC methods, GraphQL fields, HTTP routes,\n")
	b.WriteString("  message consumers) and no egress (client call sites, topic writes), so\n")
	b.WriteString("  every query over it will answer \"nothing\".\n")
	b.WriteString("  Recognised generators and libraries — this frontend supports exactly these:\n")
	b.WriteString("    gRPC    : protoc-gen-go-grpc >= v1 (grpc-go server/client interfaces)\n")
	b.WriteString("    GraphQL : gqlgen v2 (codegen v0.17.x ResolverRoot)\n")
	b.WriteString("    HTTP    : net/http ServeMux, chi v5, gin, echo v4, gorilla/mux routes" + offNote(o.NoHTTPRoutes, "--http-routes") + ";\n")
	b.WriteString("              net/http client calls" + offNote(o.NoHTTPCalls, "--http-calls") + "\n")
	b.WriteString("    Kafka   : segmentio/kafka-go, IBM/sarama, twmb/franz-go with a constant or\n")
	b.WriteString("              os.Getenv topic" + offNote(o.NoTopicCells, "--topic-cells") + "\n")
	b.WriteString("    NOT supported: gogo/protobuf service plugin, connect-go, twirp, drpc,\n")
	b.WriteString("                   OpenAPI generators, fiber, httprouter.\n")
	b.WriteString("  If your generated packages DO use protoc-gen-go-grpc, the package-layout\n")
	b.WriteString("  heuristic is the likely cause: a package counts as generated only when its\n")
	b.WriteString("  import path has one of the --pb-paths segments (currently: " + o.PbPaths.String() + ").\n")
	b.WriteString("  Try e.g. --pb-paths=" + o.PbPaths.String() + ",gen,proto,genproto\n")
	b.WriteString("  Also check --scope covers the packages that implement the handlers.\n")
	b.WriteString("  Use --require-contracts to make this an error (exit 3) in CI.\n")
	return b.String()
}

// offNote marks a supported stack whose detector this run switched off.
func offNote(off bool, flag string) string {
	if off {
		return " (OFF: " + flag + "=false)"
	}
	return ""
}

// siteCensus tallies call-site dispatch outcomes across the whole extraction
// for the "opaque:" stderr line — a census, not a CGF field: it exists so a
// monoculture-shaped precision loss (wide interfaces, dispatch=off, a scope
// gap that leaves targets unemitted) is visible on every run instead of only
// discoverable by re-deriving it from the CGF after the fact.
type siteCensus struct {
	sites      int // total CallSite entries emitted
	opaque     int // CallSite.Opaque == true
	capped     int // opaque because TargetsAt's fan-out cap tripped
	unresolved int // interface, func-value or builtin call with zero targets, uncapped; opaque unless an interface call
	dangling   int // resolved target whose iid was never emitted (scope gap)
	external   int // sites with a target that a dependency module declares
	depImpls   int // interface calls whose targets are the declared implementations in dependencies
	// with ClosedDispatch: interface calls with a dependency target whose
	// targets are every function they reach (no stand-in entry), and
	// interface calls that no type of the program implements (no entry)
	closed, closedEmpty int
	// HTTP-call and topic censuses, carried up from flow.Build
	http   flow.HTTPCallCensus
	topics flow.TopicCensus
	// with RemoteSites: the INVOKES_REMOTE sites that are not remote; the
	// other interface calls that are remote, and those with a stub target
	// that are not
	notRemote         remoteCensus
	dispatchRemote    int
	dispatchNotRemote remoteCensus
}

// remoteCensus counts sites per reason (the text before the first ": ") and
// keeps the first examples of each: the site, the reason in full and where.
type remoteCensus struct {
	count    map[string]int
	examples map[string][]string
}

const remoteExamples = 3

func (r *remoteCensus) add(why, site, where string) {
	key, _, _ := strings.Cut(why, ": ")
	if r.count == nil {
		r.count = map[string]int{}
		r.examples = map[string][]string{}
	}
	r.count[key]++
	if len(r.examples[key]) < remoteExamples {
		r.examples[key] = append(r.examples[key], site+" "+why+where)
	}
}

func (r *remoteCensus) merge(o remoteCensus) {
	if len(o.count) > 0 && r.count == nil {
		r.count = map[string]int{}
		r.examples = map[string][]string{}
	}
	for k, n := range o.count {
		r.count[k] += n
		for _, e := range o.examples[k] {
			if len(r.examples[k]) < remoteExamples {
				r.examples[k] = append(r.examples[k], e)
			}
		}
	}
}

func (s *siteCensus) add(o siteCensus) {
	s.sites += o.sites
	s.opaque += o.opaque
	s.capped += o.capped
	s.unresolved += o.unresolved
	s.dangling += o.dangling
	s.external += o.external
	s.depImpls += o.depImpls
	s.closed += o.closed
	s.closedEmpty += o.closedEmpty
	s.notRemote.merge(o.notRemote)
	s.dispatchRemote += o.dispatchRemote
	s.dispatchNotRemote.merge(o.dispatchNotRemote)
	s.http.Add(o.http)
	s.topics.Add(o.topics)
}

// grpcPath is the import path of the gRPC module's root package; its
// packages are the gRPC library.
const grpcPath = "google.golang.org/grpc"

func inGrpc(p *types.Package) bool {
	return p != nil && (p.Path() == grpcPath || strings.HasPrefix(p.Path(), grpcPath+"/"))
}

// clientCall gives "" when method f is a generated client stub (stub) whose
// body calls the client connection's Invoke or NewStream (see transport): a
// method of a <Svc>Client; else the reason. The methods of a stream object
// (Send, Recv, CloseSend, Header) use a stream that is already open, and do
// not. A method whose receiver holds no client connection or stream (see
// holdsGrpc; a message getter) is refused before its body is read, so its
// generated package is not built for the check.
func clientCall(ld *loader.Loaded, uni *loader.Universe, stub func(*types.Func) string) func(*types.Func) string {
	var known sync.Map
	return func(f *types.Func) string {
		if v, ok := known.Load(f); ok {
			return v.(string)
		}
		why := "its receiver holds no client connection or stream"
		if holdsGrpc(f) {
			why = stub(f)
		}
		if why == "" {
			why = "no call of the client connection's Invoke or NewStream"
			fn := ld.StubBody(f)
		scan:
			for _, blk := range fn.Blocks {
				for _, in := range blk.Instrs {
					if ci, ok := in.(ssa.CallInstruction); ok && transport(ci.Common(), fn, uni) {
						why = ""
						break scan
					}
				}
			}
		}
		known.Store(f, why)
		return why
	}
}

// holdsGrpc: method f has a receiver whose struct type has a field (also
// an embedded one) that can be a client connection or a stream: of a named
// type of the gRPC library, or of a type with an Invoke method (the
// connection interface of a gogo-fork generator, declared in its own
// package), or a pointer to one. A message has no such field: the
// interface of a oneof field has only a marker method.
func holdsGrpc(f *types.Func) bool {
	r := f.Type().(*types.Signature).Recv()
	if r == nil {
		return false
	}
	t := types.Unalias(r.Type())
	if p, ok := t.(*types.Pointer); ok {
		t = types.Unalias(p.Elem())
	}
	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		return false
	}
	for i := 0; i < st.NumFields(); i++ {
		ft := types.Unalias(st.Field(i).Type())
		if p, ok := ft.(*types.Pointer); ok {
			ft = types.Unalias(p.Elem())
		}
		if n, ok := ft.(*types.Named); ok && inGrpc(n.Obj().Pkg()) {
			return true
		}
		for _, x := range []types.Type{ft, types.NewPointer(ft)} {
			if types.NewMethodSet(x).Lookup(nil, "Invoke") != nil {
				return true
			}
		}
	}
	return false
}

// grpcStub gives "" when method f is a generated gRPC client stub whose
// results come from the transport, not from its arguments, and in whose body
// no code of the program gets data of its arguments; else the reason. f is
// declared in a file whose header names a gRPC stub generator
// (Loaded.IsGrpcStubFile), and in its body (see argData for "data of an
// argument"):
//   - no result is data of an argument;
//   - a call that gets data of an argument goes to the gRPC library: a static
//     callee in a package of grpcPath, a builtin, or an interface call (such
//     as ClientConnInterface.Invoke) whose every possible method in the
//     program (Universe.Methods) is in such a package. So a hand-written or
//     in-process implementation of the client connection makes the stub not
//     one. Its memory operands are objects allocated in the body or
//     arguments (see inBody), so it cannot write the data into the receiver
//     or a global; the transport call (see transport) is not limited so;
//   - any other call (a message pool, a switch the client keeps in a field)
//     gets none, nor does a closure;
//   - data of an argument is not stored outside the objects allocated in the
//     body and the arguments, put in a map, sent on a channel (also in a
//     select) or given to panic.
//
// So the program code the stub runs cannot carry the request into the
// response. The answers are kept.
func grpcStub(ld *loader.Loaded, uni *loader.Universe) func(*types.Func) string {
	known := map[*types.Func]string{}
	var mu sync.Mutex
	check := func(f *types.Func) string {
		if !f.Pos().IsValid() || !ld.IsGrpcStubFile(ld.Prog.Fset.Position(f.Pos()).Filename) {
			return "no gRPC stub generator in the file header"
		}
		fn := ld.StubBody(f)
		if fn == nil {
			return "no body"
		}
		tr := func(cc *ssa.CallCommon) bool { return transport(cc, fn, uni) }
		d := argData(fn, tr)
		var ops []*ssa.Value
		for _, blk := range fn.Blocks {
			for _, in := range blk.Instrs {
				switch x := in.(type) {
				case *ssa.Return:
					for _, r := range x.Results {
						if d[r] {
							return "a result is data of an argument"
						}
					}
				case *ssa.Panic:
					if d[x.X] {
						return "data of an argument is given to panic"
					}
				case *ssa.Select:
					for _, st := range x.States {
						if st.Send != nil && d[st.Send] {
							return "data of an argument is sent on a channel"
						}
					}
				case *ssa.MakeClosure:
					for _, b := range x.Bindings {
						if d[b] {
							return "a closure gets data of an argument"
						}
					}
				case *ssa.Store:
					if d[x.Val] && !inBody(x.Addr, fn) {
						return "data of an argument is stored outside the stub"
					}
				case *ssa.MapUpdate:
					if d[x.Key] || d[x.Value] {
						return "data of an argument is put in a map"
					}
				case *ssa.Send:
					if d[x.X] {
						return "data of an argument is sent on a channel"
					}
				}
				ci, ok := in.(ssa.CallInstruction)
				if !ok {
					continue
				}
				gets := false
				for _, op := range in.Operands(ops[:0]) {
					if *op != nil && d[*op] {
						gets = true
						break
					}
				}
				if !gets {
					continue // program code that gets no data of the arguments
				}
				cc := ci.Common()
				if tr(cc) {
					continue
				}
				if why := grpcOnly(cc, fn, uni); why != "" {
					return why
				}
				for _, op := range in.Operands(ops[:0]) {
					if *op != nil && holdsRef((*op).Type()) && !inBody(*op, fn) {
						return "a call that gets data of an argument can write it outside the stub: " + callName(cc)
					}
				}
			}
		}
		return ""
	}
	return func(f *types.Func) string {
		mu.Lock()
		v, ok := known[f]
		mu.Unlock()
		if ok {
			return v
		}
		v = check(f)
		mu.Lock()
		known[f] = v
		mu.Unlock()
		return v
	}
}

// grpcOnly gives "" when the call cc in fn runs only gRPC library code (see
// grpcStub), else the reason.
func grpcOnly(cc *ssa.CallCommon, fn *ssa.Function, uni *loader.Universe) string {
	switch {
	case cc.IsInvoke():
		ms := uni.Methods(cc, fn, funcPkg(fn))
		if ms == nil {
			return "the methods of its transport call are not known: " + cc.Method.FullName()
		}
		for m := range ms {
			if !inGrpc(m.Pkg()) {
				return "its transport call can run code of the program: " + cc.Method.FullName()
			}
		}
		return ""
	case cc.StaticCallee() != nil:
		callee := cc.StaticCallee()
		obj, isFunc := callee.Object().(*types.Func)
		if callee.Parent() != nil || !isFunc || !inGrpc(obj.Pkg()) {
			return "code of the program gets data of an argument: " + callee.String()
		}
		return ""
	default:
		if _, isBuiltin := cc.Value.(*ssa.Builtin); isBuiltin {
			return ""
		}
		return "a function value gets data of an argument"
	}
}

// transport: cc is the client connection's Invoke or NewStream: an
// interface call whose every possible method in the program
// (Universe.Methods) is in the gRPC library, or a static call of
// (*grpc.ClientConn).Invoke or NewStream, grpc.Invoke or grpc.NewClientStream
// (older and gogo stubs). Its results and the reply it fills come from the
// remote server.
func transport(cc *ssa.CallCommon, fn *ssa.Function, uni *loader.Universe) bool {
	if callee := cc.StaticCallee(); callee != nil {
		obj, ok := callee.Object().(*types.Func)
		if !ok || obj.Pkg() == nil || obj.Pkg().Path() != grpcPath {
			return false
		}
		switch obj.FullName() {
		case "(*" + grpcPath + ".ClientConn).Invoke", "(*" + grpcPath + ".ClientConn).NewStream",
			grpcPath + ".Invoke", grpcPath + ".NewClientStream":
			return true
		}
		return false
	}
	if !cc.IsInvoke() || (cc.Method.Name() != "Invoke" && cc.Method.Name() != "NewStream") {
		return false
	}
	ms := uni.Methods(cc, fn, funcPkg(fn))
	if len(ms) == 0 {
		return false
	}
	for m := range ms {
		if !inGrpc(m.Pkg()) {
			return false
		}
	}
	return true
}

// opensStream: the transport call cc opens a stream (NewStream or
// NewClientStream).
func opensStream(cc *ssa.CallCommon) bool {
	if cc.IsInvoke() {
		return cc.Method.Name() == "NewStream"
	}
	if callee := cc.StaticCallee(); callee != nil {
		return callee.Name() == "NewStream" || callee.Name() == "NewClientStream"
	}
	return false
}

// callName names the callee of cc for a reason text.
func callName(cc *ssa.CallCommon) string {
	if cc.IsInvoke() {
		return cc.Method.FullName()
	}
	if callee := cc.StaticCallee(); callee != nil {
		return callee.String()
	}
	return cc.Value.Name()
}

// inBody: the memory that v reaches is an object allocated in fn's body, a
// parameter other than the receiver, a constant or a function: not the
// receiver's memory, a global, or memory that a call gave.
func inBody(v ssa.Value, fn *ssa.Function) bool {
	switch r := valueRoot(v).(type) {
	case *ssa.Alloc, *ssa.Const, *ssa.Function, *ssa.Builtin:
		return true
	case *ssa.Parameter:
		return fn.Signature.Recv() == nil || r != fn.Params[0]
	}
	return false
}

// valueRoot follows v back through field and element addresses, slices,
// conversions and the first operand of append to the value whose memory v
// is part of. It stops at a load, a field or an element of a value: a
// pointer read from memory can point anywhere.
func valueRoot(v ssa.Value) ssa.Value {
	for {
		switch x := v.(type) {
		case *ssa.FieldAddr:
			v = x.X
		case *ssa.IndexAddr:
			v = x.X
		case *ssa.Slice:
			v = x.X
		case *ssa.ChangeType:
			v = x.X
		case *ssa.Convert:
			v = x.X
		case *ssa.MakeInterface:
			v = x.X
		case *ssa.ChangeInterface:
			v = x.X
		case *ssa.TypeAssert:
			v = x.X
		case *ssa.Call:
			if b, ok := x.Call.Value.(*ssa.Builtin); ok && b.Name() == "append" && len(x.Call.Args) > 0 {
				v = x.Call.Args[0]
				continue
			}
			return v
		default:
			return v
		}
	}
}

// argData is the values of fn's body that can hold data of a parameter other
// than the receiver: those parameters, every value computed from one, an
// object allocated in the body (and its address) that one is stored in, and
// the result and every pointer, slice, map, channel, function or interface
// operand of a call that gets one (the callee can write the data there). A
// transport call (tr) adds none, except the stream it opens: its results
// and its reply come from the remote server, but a stream keeps its context.
func argData(fn *ssa.Function, tr func(*ssa.CallCommon) bool) map[ssa.Value]bool {
	d := map[ssa.Value]bool{}
	first := 0
	if fn.Signature.Recv() != nil {
		first = 1
	}
	for _, p := range fn.Params[first:] {
		d[p] = true
	}
	var ops []*ssa.Value
	for changed := true; changed; {
		changed = false
		mark := func(v ssa.Value) {
			if v != nil && !d[v] {
				d[v] = true
				changed = true
			}
		}
		for _, blk := range fn.Blocks {
			for _, in := range blk.Instrs {
				ops = in.Operands(ops[:0])
				hit := false
				for _, op := range ops {
					if *op != nil && d[*op] {
						hit = true
						break
					}
				}
				if !hit {
					continue
				}
				switch x := in.(type) {
				case *ssa.Store:
					if d[x.Val] {
						mark(x.Addr)
						mark(valueRoot(x.Addr))
					}
				case ssa.CallInstruction:
					if tr(x.Common()) {
						// a stream keeps the context it is opened with
						// (its Context method gives it back)
						if v, ok := in.(ssa.Value); ok && opensStream(x.Common()) {
							mark(v)
						}
						continue
					}
					if v, ok := in.(ssa.Value); ok {
						mark(v)
					}
					for _, op := range ops {
						if *op != nil && holdsRef((*op).Type()) {
							mark(*op)
							mark(valueRoot(*op))
						}
					}
				default:
					if v, ok := in.(ssa.Value); ok {
						mark(v)
					}
				}
			}
		}
	}
	return d
}

// holdsRef: a value of type t can give a callee memory to write.
func holdsRef(t types.Type) bool {
	switch t.Underlying().(type) {
	case *types.Pointer, *types.Slice, *types.Map, *types.Chan, *types.Interface, *types.Signature:
		return true
	}
	return false
}

// aroundRemote are the functions of the program that a call of another service
// can reach. A program can have its own type with the methods of the generated
// client, or of a stream: it writes a log line and then calls the client. The
// generated code itself is none.
func aroundRemote(disp flow.Dispatcher, in ssa.CallInstruction, iidOf map[*ssa.Function][]byte) []*ssa.Function {
	generated := in.Common().Method.Pkg()
	targets, _, _ := disp.TargetsAt(in)
	return slices.DeleteFunc(slices.Clone(targets), func(t *ssa.Function) bool {
		return iidOf[t] == nil || hash.PackagePath(t) == generated.Path()
	})
}

// libraryDispatcher is a Dispatcher that also knows the targets in the standard
// library.
type libraryDispatcher interface {
	LibraryTargetsAt(site ssa.CallInstruction) []*ssa.Function
}

func buildFunction(owner hash.Owner, ext *callgraph.Externals, disp flow.Dispatcher, fn *ssa.Function, iidOf map[*ssa.Function][]byte, capture bool, fo flow.Opts, isMock func(string) bool, uni *loader.Universe, stub, callStub func(*types.Func) string) (*pb.Function, *spb.CallerEdges, siteCensus, *flow.Result) {
	res := flow.Build(fn, disp, fo)
	// remote sites: an INVOKES_REMOTE call that is no stream Send or Recv,
	// and whose interface the whole program implements only with generated
	// client stubs. notRemote counts the other INVOKES_REMOTE calls by reason.
	// Also an interface call of another kind (its interface is no
	// <Svc>Client, or more than one <Svc>Client implements it) whose
	// targets hold a stub that calls the client connection (callStub), when
	// every method it can run (Universe, as for closed) is such a stub or
	// one of a type the program cannot make, and one is a stub of a type it
	// can make: a mixed set (a stub and a local implementation) or a call
	// whose methods are not known stays not remote. dispatchNotRemote counts
	// those by reason.
	var notRemote, dispatchNotRemote remoteCensus
	nDispatchRemote := 0
	if stub != nil && uni != nil {
		for in, id := range res.Sites {
			cs := res.Flow.Callsites[id]
			if cs.Kind == pb.CallSite_VIRTUAL && !cs.Opaque && in.Common().IsInvoke() && callStub != nil {
				targets := res.Callees[id].Targets
				anyStub := false
				for _, t := range targets {
					if f, ok := t.Object().(*types.Func); ok && callStub(f) == "" {
						anyStub = true
						break
					}
				}
				if !anyStub {
					continue
				}
				why, m := uni.OnlyLiveStubs(in.Common(), fn, funcPkg(fn), callStub)
				if why == "" {
					if res.Remote == nil {
						res.Remote = map[uint32]bool{}
					}
					res.Remote[id] = true
					nDispatchRemote++
					continue
				}
				site := ""
				if m != nil {
					site = " in " + m.FullName()
				}
				pos := fn.Prog.Fset.Position(in.Pos())
				dispatchNotRemote.add(why, fmt.Sprintf("%s:%d", pos.Filename, pos.Line), site)
				continue
			}
			if cs.Kind != pb.CallSite_INVOKES_REMOTE {
				continue
			}
			why, site := "a stream Send or Recv", ""
			if cs.StreamOp == pb.CallSite_STREAM_OP_NONE {
				var m *types.Func
				why, m = uni.NotOnlyStubs(in.Common(), fn, funcPkg(fn), stub)
				if m != nil {
					why, site = "a method it can run is not a stub, "+why, " in "+m.FullName()
				}
			}
			if why == "" {
				if res.Remote == nil {
					res.Remote = map[uint32]bool{}
				}
				res.Remote[id] = true
				continue
			}
			pos := fn.Prog.Fset.Position(in.Pos())
			notRemote.add(why, fmt.Sprintf("%s:%d", pos.Filename, pos.Line), site)
		}
	}
	// closedAt: the interface call of site id reaches only its targets (see
	// loader.Universe); never for a site whose targets were capped.
	var instrOf map[uint32]ssa.CallInstruction
	closedAt := func(id uint32, cs *pb.CallSite, targets []*ssa.Function) bool {
		if uni == nil || cs.Opaque {
			return false
		}
		if instrOf == nil {
			instrOf = map[uint32]ssa.CallInstruction{}
			for in, i := range res.Sites {
				instrOf[i] = in
			}
		}
		in, ok := instrOf[id]
		if !ok || !in.Common().IsInvoke() {
			return false
		}
		if !uni.Closed(in.Common(), fn, funcPkg(fn), targets) {
			return false
		}
		if res.Closed == nil {
			res.Closed = map[uint32]bool{}
		}
		res.Closed[id] = true
		return true
	}
	if d, ok := disp.(libraryDispatcher); ok {
		for in, id := range res.Sites {
			// a call of a function value needs none: the engine follows the value
			if !in.Common().IsInvoke() {
				continue
			}
			if res.Callees[id].Kind == pb.CallSite_INVOKES_REMOTE {
				if around := aroundRemote(disp, in, iidOf); len(around) > 0 {
					if res.Around == nil {
						res.Around = map[uint32][]*ssa.Function{}
					}
					res.Around[id] = around
				}
				continue
			}
			if lib := d.LibraryTargetsAt(in); len(lib) > 0 {
				if res.Library == nil {
					res.Library = map[uint32][]*ssa.Function{}
				}
				res.Library[id] = lib
			}
		}
	}
	sc := siteCensus{
		sites:      len(res.Flow.Callsites),
		capped:     res.CappedSites,
		unresolved: res.UnresolvedDynamicSites,
		depImpls:   res.DepImplSites,
		http:       res.HTTPCalls,
		topics:     res.Topics,
		notRemote:  notRemote,
		// interface calls of another kind that are remote, and the ones
		// with a stub target that are not
		dispatchRemote:    nDispatchRemote,
		dispatchNotRemote: dispatchNotRemote,
	}

	var ce *spb.CallerEdges
	if capture {
		// NCallInstrs, NOT len(Callsites): the snapshot ordinal key
		// re-enumerates ssa.CallInstructions, and the synthetic closure-binding
		// sites in the tail are not among them. Using the full length here makes
		// NewSnapshotResolver reject every caller that creates a closure — a
		// silent, total loss of dispatch reuse.
		ce = &spb.CallerEdges{CallerIid: iidOf[fn], NCallsites: uint32(res.NCallInstrs)}
	}

	// Resolve callee iids and stamp them on each call site.
	var calleeIIDs [][]byte
	for i, cs := range res.Flow.Callsites {
		callee := res.Callees[i]
		if cs.Opaque {
			sc.opaque++
		}
		var ids [][]byte
		// targetIDs and resolverConf are what the snapshot stores for a site
		// with dispatch targets: the resolver's answer, before any entry is added.
		var targetIDs [][]byte
		resolverConf := cs.DispatchConfidence
		switch {
		case callee.Kind == pb.CallSite_INVOKES_REMOTE && callee.RemoteFullName != "":
			// cross-repo: key by the shared contract identity.
			ids = append(ids, hash.ContractIID(callee.RemoteFullName))
		case callee.Static != nil:
			if id, ok := iidOf[callee.Static]; ok {
				ids = append(ids, id)
			} else {
				ids = append(ids, owner.IID(callee.Static))
			}
		case len(callee.Targets) > 0:
			hasExternal := false
			for _, t := range callee.Targets {
				cs.TargetFqns = append(cs.TargetFqns, hash.FQN(t))
				if id, ok := iidOf[t]; ok {
					ids = append(ids, id)
				} else if ext.Is(t) {
					// A function of a dependency module: no body here, but the
					// module's own CGF holds its summary under this iid.
					hasExternal = true
					ids = append(ids, owner.IID(t))
				} else {
					// Resolver targets outside the emitted set (excluded file,
					// out-of-scope wrapper) produce iids no summary will ever
					// match — the chain silently leafs there. Loud so scope gaps
					// surface.
					fmt.Fprintf(os.Stderr, "emit-warn: dangling callee iid: %s -> %s (target not emitted)\n", hash.FQN(fn), hash.FQN(t))
					sc.dangling++
					ids = append(ids, owner.IID(t))
				}
			}
			// closedAt notes a closed site for the Flow IR, which leaves
			// out the entry added below. The CGF keeps it.
			lib := res.Library[cs.Id]
			if (hasExternal || len(lib) > 0) && closedAt(cs.Id, cs, slices.Concat(callee.Targets, lib)) {
				sc.closed++
			} else if hasExternal {
				sc.external++
			}
			if hasExternal {
				// The targets cannot be all the code that can run here: a
				// type of the standard library, of a mock or of unbuilt code is
				// never among them. Keep the entry that the site has without
				// targets, so the core still applies its default leaf next to
				// the summaries it finds. The snapshot below stores the
				// targets only, and a replay appends this entry again.
				targetIDs, resolverConf = ids, cs.DispatchConfidence
				ids = append(ids[:len(ids):len(ids)], hash.IIDFromParts("", "", callee.FQN, ""))
				cs.TargetFqns = append(cs.TargetFqns, callee.FQN)
				cs.DispatchConfidence = 1 / float32(len(ids))
			}
		default:
			// an interface call that no type of the program implements
			// reaches no function: the Flow IR lists none.
			if callee.Kind == pb.CallSite_VIRTUAL && closedAt(cs.Id, cs, res.Library[cs.Id]) && len(res.Library[cs.Id]) == 0 {
				sc.closedEmpty++
			}
			// external / unresolved: synthesize an iid from the fqn.
			ids = append(ids, hash.IIDFromParts("", "", callee.FQN, ""))
		}
		if targetIDs == nil {
			targetIDs = ids
		}
		cs.CalleeIids = ids
		calleeIIDs = append(calleeIIDs, ids...)

		// Snapshot capture: persist exactly what the resolver decided at this
		// site. Targets → the emitted iid list; capped VIRTUAL invoke → the
		// opaque bit (at invoke sites cs.Opaque ⇔ capped; a capped or starved
		// dynamic-func site replays byte-identically as absent). Static and
		// remote sites replay from SSA/type facts alone — never persisted.
		if ce != nil {
			switch {
			case len(callee.Targets) > 0:
				ce.Sites = append(ce.Sites, &spb.SiteEdge{CallsiteId: cs.Id, CalleeIids: targetIDs, Confidence: resolverConf})
			case cs.Kind == pb.CallSite_VIRTUAL && cs.Opaque:
				ce.Sites = append(ce.Sites, &spb.SiteEdge{CallsiteId: cs.Id, OpaqueByCap: true, Confidence: 1.0})
			}
		}
	}
	if ce != nil && len(ce.Sites) == 0 {
		ce = nil
	}

	// iid + bid. bid = H(structural LocalFlow ⊕ sorted callee iids).
	iid := iidOf[fn]
	bid := hash.BID(canonicalFlow(res.Flow), calleeIIDs)

	file := fileOf(fn)
	return &pb.Function{
		Id:        &pb.Ident{Iid: iid, Bid: bid},
		Fqn:       hash.FQN(fn),
		Package:   hash.PackagePath(fn),
		Origin:    originOf(hash.PackagePath(fn), owner.Repo),
		Generated: generatorOf(file, isMock) != pb.Generator_GEN_NONE,
		Generator: generatorOf(file, isMock),
		HasBody:   true,
		Span:      spanOf(fn, fo.Paths),
		Signature: signatureOf(fn),
		Flow:      res.Flow,
	}, ce, sc, res
}

// resolveDispatch decides between a cgstore snapshot replay and a live vta/cha
// build. Returns the Dispatcher flow consumes, the live resolver (nil on the
// cached path), the opened store (nil when disabled/bypassed/nothing to
// persist), the dispatch wall-clock, and the timing-line label.
func resolveDispatch(o Options, ld *loader.Loaded, repo, mode string, iidOf map[*ssa.Function][]byte, emittable func(*ssa.Function) bool, ext *callgraph.Externals) (flow.Dispatcher, *callgraph.Resolver, *cgstore.Store, time.Duration, string) {
	// Dependency bodies change more than the call graph: a trivial protobuf
	// getter in a dependency is read from its body, which moves call-site
	// ordinals. So they are built before a snapshot is tried too. CHA and "off"
	// do not look at bodies, and building them there only costs time.
	if o.DepBodies && mode == "vta" {
		ld.BuildDeps()
	}
	var store *cgstore.Store
	if o.CgStoreDir != "" && o.CgStoreDir != "off" && mode != "off" {
		switch {
		case ld.CommitSHA == "":
			fmt.Fprintln(os.Stderr, "cgstore: disabled (not a git repo)")
		case loader.GitDirty(o.RepoDir):
			fmt.Fprintln(os.Stderr, "cgstore: disabled (dirty working tree — the commit key would lie)")
		default:
			if cfg, err := storeConfig(o, repo, mode); err != nil {
				fmt.Fprintf(os.Stderr, "cgstore: disabled (%v)\n", err)
			} else {
				store = cgstore.Open(cfg)
			}
		}
	}
	// A snapshot holds the targets that the CGF lists, and not the ones that
	// only the Flow IR has: with the Flow IR, the graph is built again.
	if store != nil && o.FlowIRDir == "" {
		t0 := time.Now()
		snap, reason := store.Probe(ld.CommitSHA)
		if snap != nil {
			if !bytes.Equal(snap.Meta.FnSetHash, fnSetHash(iidOf)) {
				reason = "fn-set hash drift"
			} else {
				byIID := make(map[string]*ssa.Function, len(iidOf))
				for fn, id := range iidOf {
					byIID[string(id)] = fn
				}
				// The snapshot's CallSite.Id ordinals must be re-enumerated with
				// the SAME canonicalization filter the emission uses, or every
				// id shifts. FieldPaths is read off the snapshot; HeapSlots off
				// the current run — Config.Key() covers both, so a snapshot
				// written under a different setting is in a different namespace
				// and can never be probed here.
				skip := flow.CanonicalizedCallFilter(flow.Opts{
					FieldPaths: snap.Meta.FieldPaths,
					HeapSlots:  o.HeapSlots,
					ByRefOut:   o.ByRefOut,
					PbPaths:    o.PbPaths,
				})
				sr, err := callgraph.NewSnapshotResolver(snap.Meta, snap.Shards, byIID, skip, ext)
				if err != nil {
					reason = err.Error()
				} else {
					return sr, nil, store, time.Since(t0), mode + "-cached"
				}
			}
		}
		if reason != "" && reason != "no snapshot" {
			fmt.Fprintf(os.Stderr, "cgstore: %s — rebuilding\n", reason)
		}
	}
	cg, tCG, err := ld.CallGraph(mode)
	resolver := callgraph.NewResolver(cg, callgraph.DefaultFanoutCap, emittable).WithExternals(ext)
	if cg == nil {
		store = nil // off mode or a failed graph build: nothing trustworthy to persist
	}
	if err != nil {
		// Every interface and function-value call is now left without a
		// target, as under --dispatch off. Say so where the label is read.
		fmt.Fprintf(os.Stderr, "dispatch-warn: %v — dispatch is OFF for this run: interface and function-value calls have no targets\n", err)
		return resolver, resolver, store, tCG, mode + "-FAILED"
	}
	return resolver, resolver, store, tCG, mode
}

func storeConfig(o Options, repo, mode string) (cgstore.Config, error) {
	pv := pcfeVersionHex()
	if pv == "" {
		return cgstore.Config{}, fmt.Errorf("cannot hash own binary")
	}
	goSum := ""
	if b, err := os.ReadFile(filepath.Join(o.RepoDir, "go.sum")); err == nil {
		s := sha256.Sum256(b)
		goSum = fmt.Sprintf("%x", s[:])
	}
	return cgstore.Config{
		Root:         o.CgStoreDir,
		Repo:         repo,
		Scope:        o.Scope,
		PcfeVersion:  pv,
		GoToolchain:  runtime.Version(),
		CgMode:       mode,
		CapN:         callgraph.DefaultFanoutCap,
		ExcludeMocks: !o.IncludeMocks,
		FieldPaths:   !o.NoFieldPaths,
		ClosureFlow:  !o.NoClosureFlow,

		ContainerWrites:    !o.NoContainerWrites,
		LibraryWriteback:   !o.NoLibraryWriteback,
		HeapSlots:          o.HeapSlots,
		HeapAllFields:      o.HeapSlots && o.HeapAllFields,
		HeapIfaceNarrow:    o.HeapSlots && o.HeapIfaceNarrow,
		HeapIfaceIdentity:  o.HeapSlots && o.HeapIfaceNarrow && !o.NoHeapIfaceIdentity,
		HeapIfaceDrop:      o.HeapSlots && o.HeapIfaceDrop,
		ByRefOut:           o.ByRefOut,
		ErrorResults:       o.ErrorResults,
		ErrorResultsStrict: o.ErrorResults && o.ErrorResultsStrict,
		PbPaths:            o.PbPaths.String(),
		MockPaths:          o.MockPaths.String(),
		SurfaceReads:       !o.NoSurfaceReads,
		CanonicalInstances: !o.NoCanonicalInstanceIDs,
		HTTPRoutes:         !o.NoHTTPRoutes,
		HTTPCalls:          !o.NoHTTPCalls,
		TopicCells:         !o.NoTopicCells,
		DepImpls:           !o.NoDepImpls,
		DepBodies:          o.DepBodies,
		HTTPSeedRequest:    !o.NoHTTPRoutes && o.HTTPSeedRequest,
		GoSumHash:          goSum,
	}, nil
}

var pcfeVersionMemo *string

// pcfeVersionHex content-hashes the running pc-fe binary (the same proxy for
// "extraction logic version" run.sh's extract-key uses); "" when unhashable
// (exec wrappers, deleted binary) — the store is then disabled, never guessed.
func pcfeVersionHex() string {
	if pcfeVersionMemo != nil {
		return *pcfeVersionMemo
	}
	v := ""
	if exe, err := os.Executable(); err == nil {
		if b, err := os.ReadFile(exe); err == nil {
			s := sha256.Sum256(b)
			v = fmt.Sprintf("%x", s[:])
		}
	}
	pcfeVersionMemo = &v
	return v
}

// fnSetHash digests the sorted iid set of every emitted function — the
// structural guard that a snapshot's function universe matches the freshly
// rebuilt SSA even when every store-key input matched.
func fnSetHash(iidOf map[*ssa.Function][]byte) []byte {
	ids := make([]string, 0, len(iidOf))
	for _, id := range iidOf {
		ids = append(ids, string(id)) // fixed-width 32-byte iids: no framing ambiguity
	}
	sort.Strings(ids)
	h := sha256.New()
	for _, id := range ids {
		h.Write([]byte(id))
	}
	return h.Sum(nil)
}

func typesPkgs(pkgs []*ssa.Package) []*types.Package {
	out := make([]*types.Package, 0, len(pkgs))
	for _, sp := range pkgs {
		if sp != nil && sp.Pkg != nil {
			out = append(out, sp.Pkg)
		}
	}
	return out
}

// canonicalFlow serializes the LocalFlow WITHOUT callee_iids (those are embedded
// separately into the bid), so structural body identity is independent of how
// callees are keyed.
func canonicalFlow(fl *pb.LocalFlow) []byte {
	clone := proto.Clone(fl).(*pb.LocalFlow)
	for _, cs := range clone.Callsites {
		cs.CalleeIids = nil
		cs.TargetFqns = nil // names the same callees, so it is not body identity either
		cs.Span = nil
	}
	for _, v := range clone.Vertices {
		v.Span = nil
		// cosmetic: identity is field_path — a field RENAME must not cold-start
		v.FieldNames = nil
	}
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(clone)
	return b
}

func signatureOf(fn *ssa.Function) *pb.Signature {
	sig := fn.Signature
	s := &pb.Signature{HasReceiver: sig.Recv() != nil, Variadic: sig.Variadic()}
	ts := func(t types.Type) string { return hash.TypeStringIn(fn, t) }
	if sig.Recv() != nil {
		s.Params = append(s.Params, &pb.Param{Name: "recv", Type: ts(sig.Recv().Type())})
	}
	if params := sig.Params(); params != nil {
		for i := 0; i < params.Len(); i++ {
			p := params.At(i)
			t := ts(p.Type())
			s.Params = append(s.Params, &pb.Param{Name: paramName(fn, i, p), Type: t, ByRef: isByRef(t)})
		}
	}
	if rs := sig.Results(); rs != nil {
		for i := 0; i < rs.Len(); i++ {
			s.Returns = append(s.Returns, &pb.TypeRef{Type: ts(rs.At(i).Type())})
		}
	}
	return s
}

// paramName is the declared name of parameter i. An instance's fn.Signature
// is shared with every identical instantiated signature (hash.CanonicalInstances),
// so its names may be another function's; the SSA parameters are created from
// the instance's own syntax, so read the name there when they exist.
func paramName(fn *ssa.Function, i int, p *types.Var) string {
	if !hash.CanonicalInstances || !hash.IsInstanceLike(fn) {
		return p.Name()
	}
	off := 0
	if fn.Signature.Recv() != nil {
		off = 1
	}
	if j := off + i; j < len(fn.Params) {
		return fn.Params[j].Name()
	}
	return ""
}

func isByRef(typ string) bool {
	return strings.HasPrefix(typ, "*") || strings.HasPrefix(typ, "[]") || strings.HasPrefix(typ, "map[")
}

func spanOf(fn *ssa.Function, paths *relpath.Rel) *pb.Span {
	if fn.Prog == nil || !fn.Pos().IsValid() {
		return nil
	}
	p := fn.Prog.Fset.Position(fn.Pos())
	return &pb.Span{File: paths.File(p.Filename), Line: int32(p.Line), Col: int32(p.Column)}
}

func inScopeSet(pkgs []*ssa.Package) map[*ssa.Package]bool {
	m := make(map[*ssa.Package]bool, len(pkgs))
	for _, p := range pkgs {
		m[p] = true
	}
	return m
}

// requestParamIdxs: InParam indices (receiver excluded — same numbering the
// LocalFlow vertices use) of a gRPC handler's request-message params: pointer
// to a named struct living in a pb/api package. This feeds the CGF
// source_params only: there the request must be a recognised pb type, because
// the parameter list decides which function parameters the core seeds as
// untrusted input, and --pb-paths must keep its meaning there.
func requestParamIdxs(fn *ssa.Function, pbp pkgclass.PbPaths) []uint32 {
	var out []uint32
	hasRecv := fn.Signature.Recv() != nil
	idx := uint32(0)
	for i, p := range fn.Params {
		if i == 0 && hasRecv {
			continue
		}
		t := p.Type()
		if ptr, ok := t.Underlying().(*types.Pointer); ok {
			if named, ok := ptr.Elem().(*types.Named); ok {
				if _, isStruct := named.Underlying().(*types.Struct); isStruct {
					if pkg := named.Obj().Pkg(); pkg != nil && pbp.Match(pkg.Path()) {
						out = append(out, idx)
					}
				}
			}
		}
		idx++
	}
	return out
}

// handlerRequests: InParam indices (receiver excluded — same numbering
// as requestParamIdxs) of a gRPC handler's request-message params, read from
// the SIGNATURE of the handler method: every parameter that is a pointer to a
// named struct, and every stream that gives messages. context.Context and a
// stream that only takes messages are not in the list, so unary (ctx, *Req)
// yields [1], and server-stream (*Req, stream) and client/bidirectional
// streams (stream) yield [0]. This feeds the Flow IR
// endpoint list only — not the CGF source_params. There the rules differ on
// purpose: the Flow IR must keep every handler as an entry from outside,
// whether or not the request type sits in a pb/api package (request types of
// a real service often live in <module>/pkg/<svc>/v1, which the package-path
// rule never matches), while source_params decide untrusted-input seeding and
// keep the package-path rule of requestParamIdxs. A message without fields
// brings no data, so its parameter is not in the list.
func handlerRequests(fn *ssa.Function) (params []uint32, streams []flowir.StreamParam) {
	hasRecv := fn.Signature.Recv() != nil
	idx := uint32(0)
	for i, p := range fn.Params {
		if i == 0 && hasRecv {
			continue
		}
		if s, ok := grpcapi.StreamOf(p.Type()); ok && s.Server {
			if !isMessage(s.Gives) {
				s.Gives = nil
			}
			if s.Gives != nil {
				params = append(params, idx)
			}
			streams = append(streams, flowir.StreamParam{Param: idx, Stream: s})
		} else if isMessage(p.Type()) {
			params = append(params, idx)
		}
		idx++
	}
	return params, streams
}

// isMessage: t is a pointer to a message that can hold data.
func isMessage(t types.Type) bool {
	if t == nil {
		return false
	}
	ptr, ok := t.Underlying().(*types.Pointer)
	if !ok {
		return false
	}
	named, ok := types.Unalias(ptr.Elem()).(*types.Named)
	if !ok {
		return false
	}
	st, ok := named.Underlying().(*types.Struct)
	return ok && !isEmptyMessage(st)
}

// isEmptyMessage reports whether st is generated code for a message without
// fields: it has fields, and all of them are for the library that reads and
// writes messages.
func isEmptyMessage(st *types.Struct) bool {
	for i := range st.NumFields() {
		switch name := st.Field(i).Name(); name {
		case "state", "sizeCache", "unknownFields":
		default:
			if !strings.HasPrefix(name, "XXX_") {
				return false
			}
		}
	}
	return st.NumFields() > 0
}

// mergeParams unions source_params index sets, sorted (deterministic CGF bytes
// and stable summary_key input).
func mergeParams(a, b []uint32) []uint32 {
	set := map[uint32]bool{}
	for _, v := range a {
		set[v] = true
	}
	for _, v := range b {
		set[v] = true
	}
	out := make([]uint32, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func sanitize(s string) string {
	r := strings.NewReplacer("/", "_", "\\", "_", ":", "_")
	return r.Replace(s)
}

func short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// funcPkg is the package whose code fn is: the package of its origin for an
// instance of a generic function, of its parent for an anonymous function.
func funcPkg(fn *ssa.Function) *types.Package {
	for fn != nil {
		if fn.Pkg != nil {
			return fn.Pkg.Pkg
		}
		if o := fn.Origin(); o != nil && o != fn {
			fn = o
			continue
		}
		fn = fn.Parent()
	}
	return nil
}
