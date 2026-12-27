// pc-fe — the Panopticode Go frontend. Loads Go packages, builds SSA + a
// dispatch call graph (VTA/CHA), extracts the CGF (code graph facts + LocalFlow
// value-flow sidecar + contract facts), and writes one protobuf file per
// package.
package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/panoptiorg/panoptife-go/internal/buildinfo"
	"github.com/panoptiorg/panoptife-go/internal/emit"
	"github.com/panoptiorg/panoptife-go/internal/gitenv"
	"github.com/panoptiorg/panoptife-go/internal/pkgclass"
	"github.com/spf13/cobra"
)

// usageError marks a mistake in the command line (exit 2), as opposed to a
// failed extraction (exit 1).
type usageError struct{ msg, cmd string }

func (e *usageError) Error() string {
	return e.msg + "\nRun '" + e.cmd + " --help' for usage."
}

func main() {
	gitenv.Set()
	var (
		scope           string
		outDir          string
		mode            string
		base            string
		head            string
		verbose         bool
		includeMocks    bool
		dispatch        string
		cgStoreDir      string
		fieldPaths      bool
		closureFlow     bool
		containers      bool
		libWrite        bool
		heapSlots       bool
		byRefOut        bool
		heapScope       string
		heapNarrow      bool
		ifaceIdent      bool
		heapDrop        bool
		errResults      bool
		errStrict       bool
		allowMissing    bool
		pbPaths         string
		mockPaths       string
		requireContr    bool
		surfaceReads    bool
		canonInst       bool
		httpRoutes      bool
		httpCalls       bool
		topicCells      bool
		seedRequest     bool
		depImpls        bool
		depBodies       bool
		flowIRDir       string
		flowIRWithout   []string
		flowIRDeps      bool
		flowIRNoBody    string
		flowIRReport    string
		readsFiles      []string
		libraryFiles    []string
		closedOffTags   []string
		closedBuildTags []string
		mapGroups       bool
		ifaceMethods    bool
	)

	root := &cobra.Command{
		Use:   "pc-fe",
		Short: "Panopticode Go frontend: source → CGF protobuf",
		// cobra's default Execute() already prints "Error: <err>" to stderr on a
		// non-nil RunE return; without this the error was printed a SECOND time
		// below, so a --require-contracts CI failure showed the same line twice.
		SilenceErrors: true,
		SilenceUsage:  true,
		Version:       "version",
		Args:          cobra.ArbitraryArgs,
		RunE: func(c *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &usageError{fmt.Sprintf("unknown command %q", args[0]), c.CommandPath()}
			}
			return c.Help()
		},
	}
	root.SetVersionTemplate(buildinfo.Version("pc-fe") + "\n")
	root.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		return &usageError{err.Error(), c.CommandPath()}
	})

	buildCmd := &cobra.Command{
		Use:   "build <repo-dir>",
		Short: "Extract CGF for a Go repo (module dir)",
		Args: func(c *cobra.Command, args []string) error {
			switch {
			case len(args) == 0:
				return &usageError{"missing <repo-dir>: the directory of the Go module to extract", c.CommandPath()}
			case len(args) > 1:
				return &usageError{fmt.Sprintf("expected one <repo-dir>, got %d arguments", len(args)), c.CommandPath()}
			}
			return nil
		},
		// A failed extraction is not a usage error: dumping the flag list
		// would bury the diagnostic that explains it (see noContractsHint).
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if heapSlots && heapScope != "chan" && heapScope != "all" {
				return fmt.Errorf("--heap-slots-scope must be chan|all, got %q", heapScope)
			}
			pbp, err := pkgclass.ParsePb(pbPaths)
			if err != nil {
				return err
			}
			mkp, err := pkgclass.ParseMock(mockPaths)
			if err != nil {
				return err
			}
			if flowIRDir == "" {
				for _, name := range []string{"flow-ir-without", "library-calls", "reads", "never-build-tags", "extra-build-tags",
					"flow-ir-deps", "flow-ir-no-body", "flow-ir-deps-report", "iface-methods", "map-field-groups"} {
					if cmd.Flags().Changed(name) {
						return &usageError{"--" + name + " needs --flow-ir", cmd.CommandPath()}
					}
				}
			}
			opts := emit.Options{
				RepoDir:                 args[0],
				Scope:                   scope,
				OutDir:                  outDir,
				Mode:                    mode,
				Base:                    base,
				Head:                    head,
				Verbose:                 verbose,
				IncludeMocks:            includeMocks,
				AllowMissingScope:       allowMissing,
				Dispatch:                dispatch,
				CgStoreDir:              cgStoreDir,
				NoFieldPaths:            !fieldPaths,
				NoClosureFlow:           !closureFlow,
				NoContainerWrites:       !containers,
				NoLibraryWriteback:      !libWrite,
				HeapSlots:               heapSlots,
				HeapAllFields:           heapScope == "all",
				HeapIfaceNarrow:         heapNarrow,
				NoHeapIfaceIdentity:     !ifaceIdent,
				HeapIfaceDrop:           heapDrop,
				ByRefOut:                byRefOut,
				ErrorResults:            errResults,
				ErrorResultsStrict:      errStrict,
				PbPaths:                 pbp,
				MockPaths:               mkp,
				RequireContracts:        requireContr,
				NoSurfaceReads:          !surfaceReads,
				NoCanonicalInstanceIDs:  !canonInst,
				NoHTTPRoutes:            !httpRoutes,
				NoHTTPCalls:             !httpCalls,
				NoTopicCells:            !topicCells,
				HTTPSeedRequest:         seedRequest,
				NoDepImpls:              !depImpls,
				DepBodies:               depBodies,
				FlowIRDir:               flowIRDir,
				FlowIRDeps:              flowIRDeps,
				FlowIRNoBody:            flowIRNoBody,
				FlowIRDepsReport:        flowIRReport,
				ClosedDispatchOffTags:   closedOffTags,
				ClosedDispatchBuildTags: closedBuildTags,
				MapFieldGroups:          mapGroups,
				IfaceMethods:            ifaceMethods,
			}
			if flowIRDir != "" {
				if err := opts.EnableFlowParts(flowIRWithout, libraryFiles, readsFiles); err != nil {
					return &usageError{err.Error(), cmd.CommandPath()}
				}
			}
			return emit.Run(opts)
		},
	}
	buildCmd.Flags().StringVar(&scope, "scope", "./...", "comma-separated package patterns to load")
	buildCmd.Flags().StringVar(&outDir, "out", "", "output dir for CGF .pb files (default <repo>/../output/cgf/<repo>)")
	buildCmd.Flags().StringVar(&mode, "mode", "main", "extraction mode: main | mr")
	buildCmd.Flags().StringVar(&base, "base", "", "mr mode: base SHA")
	buildCmd.Flags().StringVar(&head, "head", "", "mr mode: head SHA")
	buildCmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "verbose logging")
	buildCmd.Flags().BoolVar(&allowMissing, "allow-missing-scope", false, "extract even when requested scope packages never loaded. ESCAPE HATCH: the output is then partial and every count from it is only a lower bound")
	buildCmd.Flags().BoolVar(&includeMocks, "include-mocks", false, "analyze mockgen packages too (default: exclude them entirely)")
	buildCmd.Flags().StringVar(&dispatch, "dispatch", "vta", "virtual-dispatch resolution: vta (precise) | cha (near-linear, over-approx) | off (skip call-graph build; func-value calls opaque, interface calls unresolved but not opaque)")
	buildCmd.Flags().StringVar(&cgStoreDir, "cgstore", "", "call-graph snapshot store dir: re-extracting an unchanged commit replays dispatch instead of rebuilding vta/cha (empty or 'off' disables; bypassed on dirty trees)")
	buildCmd.Flags().BoolVar(&fieldPaths, "field-paths", true, "k=2 field-path facts in LocalFlow; false restores field-insensitive emission")
	buildCmd.Flags().BoolVar(&closureFlow, "closure-flow", true, "closure free-variable slots + MakeClosure binding sites; false restores the previous emission")
	buildCmd.Flags().BoolVar(&containers, "container-writes", true, "map writes (m[k] = v) and channel sends (ch <- v, select send cases) put the value into the map/channel, so later reads in the function see it; false restores the previous emission, which drops both")
	buildCmd.Flags().BoolVar(&libWrite, "library-writeback", true, "at calls into library code (no emitted body), a pointer/slice/map/chan argument's port also flows back into the caller's value, so a catalog [[propagators]] rule (e.g. sb.WriteString fills sb) reaches later uses; inert unless a rule fires. false restores the previous emission")
	buildCmd.Flags().BoolVar(&heapSlots, "heap-slots", false, "heap-cell in/out slots + ssa.Send + precise ssa.Select + the copy builtin; DEFAULT OFF — a program-wide object-insensitive join, opt-in because the join can add false positives")
	buildCmd.Flags().StringVar(&heapScope, "heap-slots-scope", "chan", "which struct fields become heap cells: chan (channel-typed only) | all (every field). Ignored without --heap-slots")
	buildCmd.Flags().BoolVar(&heapNarrow, "heap-iface-narrow", false, "tag interface-typed heap cells with the concrete type on both sides (reader's type assertion, writer's MakeInterface) so the core drops pairings the assertion cannot accept. Ignored without --heap-slots; DEFAULT OFF — emission change, off must reproduce the previous CGF byte-for-byte")
	buildCmd.Flags().BoolVar(&ifaceIdent, "heap-iface-identity", true, "with --heap-iface-narrow: tag both sides by type identity (aliases resolved), so an alias-typed write still reaches a reader asserting the aliased type; false restores the previous spelling-based tags, which dropped such true flows")
	buildCmd.Flags().BoolVar(&heapDrop, "heap-iface-drop", false, "experimental, only to compare with --heap-iface-narrow: never open a heap cell for an interface-typed field. This loses many true flows")
	buildCmd.Flags().BoolVar(&errResults, "error-results", false, "mark which callsite results are error-typed (CallSite.error_results) so the core's default leaf can refuse to taint them, which removes a large class of false positives. Needs the core's --no-error-leaf to have any effect; DEFAULT OFF — emission change, off must reproduce the previous CGF byte-for-byte")
	buildCmd.Flags().BoolVar(&errStrict, "error-results-strict", false, "also drop the result-TUPLE source alias for multi-result calls, so the core's error filter reaches x, err := f() producers and not only 1-result ones. Ignored without --error-results; DEFAULT OFF — it removes false positives but can also lose true findings, so it has its own flag")
	buildCmd.Flags().StringVar(&pbPaths, "pb-paths", "pb,api", "comma-separated PATH SEGMENTS that mark a generated protobuf/gRPC package (matched as \"/<seg>/\" or a trailing \"/<seg>\"). This one list gates name-based remote-call recognition, stream ports, pb-getter canonicalization and gRPC handler request-param sourcing — a layout it does not match silently loses stream ports and handler request sources (calls on a generated <Svc>Client are still linked by their ...grpc.CallOption shape). Add your own: --pb-paths=pb,api,gen,proto,genproto. Rides in the cgstore key, so a change cold-starts the graph cache")
	buildCmd.Flags().StringVar(&mockPaths, "mock-paths", "mock,mocks", "comma-separated path segments that mark a mockgen package (dropped unless --include-mocks). mockgen's own naming — a mock_ package prefix, _mock.go / zzz_ files — and the generated-code headers of mockgen, mockery, minimock, counterfeiter and moq are always recognised and not configurable")
	buildCmd.Flags().BoolVar(&requireContr, "require-contracts", false, "exit 3 when the extraction finds no boundary at all — no gRPC method, GraphQL field, HTTP route, HTTP handler or message consumer, and no remote, HTTP client or Kafka topic site — instead of only warning. An unsupported stack (or a --pb-paths miss) otherwise looks like a successful run with an empty result — use this in CI")
	buildCmd.Flags().BoolVar(&canonInst, "canonical-instance-ids", true, "name and hash generic instances from their type arguments' identity, so the same commit always yields the same iids (go/ssa creates one instance per identity class for whichever package asks first, and packages build in parallel); false restores the previous, build-order-dependent emission")
	buildCmd.Flags().BoolVar(&surfaceReads, "surface-reads", true, "a load of an untrusted net/http.Request field (Body, URL, Header, Form, ...) gets a synthetic read:net/http.Request.<Field> call site whose result flows into the loaded value, so the catalog can name it as a source; false restores the previous emission")
	buildCmd.Flags().BoolVar(&httpRoutes, "http-routes", true, "router registrations (net/http ServeMux incl. Go 1.22 patterns, chi v5, gin, echo v4, gorilla/mux) become Endpoint{HTTP} + HttpRoute contracts bound to their handlers; false restores the previous emission")
	buildCmd.Flags().BoolVar(&httpCalls, "http-calls", true, "net/http client calls (Get/Post/PostForm/Head, NewRequest[WithContext], the same on *http.Client) also get a synthetic http:<METHOD> <path> site the core links to a route; inert when nothing links. false restores the previous emission")
	buildCmd.Flags().BoolVar(&topicCells, "topic-cells", true, "Kafka produce/consume calls (kafka-go, sarama, franz-go) with a constant or os.Getenv topic (the symbol ${env:NAME}) become heap-cell writes/reads of the message payload keyed by topic, joined across repos by the core; sarama ConsumeClaim callbacks get Endpoint{MESSAGE}. false restores the previous emission")
	buildCmd.Flags().BoolVar(&seedRequest, "http-seed-request", false, "with --http-routes: also add the request parameters (r, c) of each handler of HTTP requests to source_params of the CGF. Off by default, because a whole request taints every context.Context that it gives out")
	buildCmd.Flags().BoolVar(&byRefOut, "byref-out", false, "by-ref param/receiver out-slots + the caller-side arg back-edge; DEFAULT OFF — an emission change, so off must reproduce the previous CGF byte-for-byte")

	buildCmd.Flags().BoolVar(&depImpls, "dep-impls", true, "an interface call that dispatch cannot resolve gets, as targets, the methods that dependency modules declare for it (1 to 10 types; none from mock packages or test files), so the call links to the summary in that module's own CGF; the call also keeps its unresolved entry, so the default leaf still applies. false restores the previous emission: such a call has no target. Targets that the call graph itself finds in a dependency stay. Rides in the cgstore key")
	buildCmd.Flags().BoolVar(&depBodies, "dep-bodies", false, "also build the SSA bodies of dependency packages before the call graph, so VTA sees flows that run through them and finds more dependency targets. Emits the same functions. DEFAULT OFF: roughly doubles the SSA and call-graph time. Rides in the cgstore key")

	buildCmd.Flags().StringVar(&flowIRDir, "flow-ir", "", "also write the Flow IR to this directory, one file for each CGF package file. The Flow IR is the input of panopticode scan. The CGF does not change")
	buildCmd.Flags().StringSliceVar(&flowIRWithout, "flow-ir-without", nil, "for work on the frontend: parts of the Flow IR to switch off, out of "+strings.Join(emit.FlowPartNames(), ", "))
	buildCmd.Flags().StringSliceVar(&libraryFiles, "library-calls", nil, "with --flow-ir: more files that say which library functions call a method of an argument, one call on each line (calls fmt.Fprintf $0.Write($1)). The files add to the built-in list")
	buildCmd.Flags().StringSliceVar(&readsFiles, "reads", nil, "with --flow-ir: more files that name the library packages and functions that only read what their arguments lead to, one name on each line (path, path.F, (*path.T).M). The files add to the built-in list")
	buildCmd.Flags().StringSliceVar(&closedOffTags, "never-build-tags", nil, "with --flow-ir: build tags that no binary of this repository is built with (for example integration,e2e). Code that only these tags add cannot be the target of an interface call")
	buildCmd.Flags().StringSliceVar(&closedBuildTags, "extra-build-tags", nil, "with --flow-ir: custom build tags that the binaries can be built with, more than the tags that the files of this repository use (for example jsoniter of a dependency). The frontend takes all other custom tags as off")

	// For work on the frontend: no product uses these, and they are hidden.
	buildCmd.Flags().BoolVar(&flowIRDeps, "flow-ir-deps", false, "for work on the frontend: also write Flow IR for the dependency functions that in-scope code reaches. Switches off unused-args and function-values")
	buildCmd.Flags().StringVar(&flowIRNoBody, "flow-ir-no-body", "", "for work on the frontend: with --flow-ir-deps, a file of packages and functions that get no body (package <path>, package <path>/..., function <symbol>)")
	buildCmd.Flags().StringVar(&flowIRReport, "flow-ir-deps-report", "", "for work on the frontend: with --flow-ir-deps, write a TSV report of the walk to this file")
	buildCmd.Flags().BoolVar(&ifaceMethods, "iface-methods", false, "for work on the frontend: state the method set of each interface type")
	buildCmd.Flags().BoolVar(&mapGroups, "map-field-groups", false, "for work on the frontend: prove the key sets of map fields that hold the same new map together")
	for _, name := range []string{"flow-ir-deps", "flow-ir-no-body", "flow-ir-deps-report", "iface-methods", "map-field-groups"} {
		if err := buildCmd.Flags().MarkHidden(name); err != nil {
			panic(err) // only for a name that no flag has
		}
	}

	root.AddCommand(buildCmd)
	root.AddCommand(flowirDumpCmd())

	// cgfdump and cgfstat take Go's single-dash -version; so does pc-fe.
	if len(os.Args) == 2 && os.Args[1] == "-version" {
		os.Args[1] = "--version"
	}
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		if errors.Is(err, emit.ErrNoContracts) {
			os.Exit(3) // --require-contracts: distinct from a real failure
		}
		var ue *usageError
		if errors.As(err, &ue) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}
