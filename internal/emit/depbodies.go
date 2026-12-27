package emit

// The dependency Flow IR walk (--flow-ir-deps). With the option on, the
// frontend also writes Flow IR for the functions OUTSIDE the scope that
// in-scope code reaches: a call into a dependency then links to a body the
// engine can read, instead of only to a summary row or a guess. The walk runs
// after the CGF of the in-scope functions is on disk, so the option changes
// the Flow IR output and nothing else. No new dispatch analysis: an interface
// call or a function-value call inside a dependency gets whatever targets the
// dispatcher of today answers for it, and keeps the unresolved form otherwise.

import (
	"container/heap"
	"fmt"
	"go/types"
	"os"
	"sort"
	"strings"
	"time"

	"golang.org/x/tools/go/ssa"

	"github.com/panoptiorg/panoptife-go/internal/buildinfo"
	"github.com/panoptiorg/panoptife-go/internal/flow"
	"github.com/panoptiorg/panoptife-go/internal/flowir"
	"github.com/panoptiorg/panoptife-go/internal/hash"
	"github.com/panoptiorg/panoptife-go/internal/loader"
	"github.com/panoptiorg/panoptife-go/internal/nobody"
	"github.com/panoptiorg/panoptife-go/internal/relpath"
)

// depEvent is one line of the --flow-ir-deps-report TSV.
type depEvent struct {
	kind, pkg, fn, detail string
}

// depFlowIR is the result of the dependency walk: the Flow IR packages of the
// reached dependency functions, and the census of the walk.
type depFlowIR struct {
	flowPkgs map[string]*flowir.Package // dependency package path -> Flow IR
	events   []depEvent
	// reached functions with a body, by class
	bodyStdlib, bodyModule int
	builtPkgs              int // dependency packages the walk built
	// functions with no body, by kind
	noBody map[string]int
	// call sites inside dependency functions, by form
	sites            map[string]int
	sitesWithTargets map[string]int // interface / function_value
	wall             time.Duration  // the walk, the builds and the Flow IR of dependencies
	inScopeBytes     int            // filled by writeFlowIR
	depBytes         int            // filled by writeFlowIR
}

// buildDepFlowIR runs the reach walk and builds the Flow IR of the reached
// dependency functions. fns are the in-scope functions in the order emit
// collected them; iidOf maps each of them to its iid.
func buildDepFlowIR(o Options, ld *loader.Loaded, owner hash.Owner, disp flow.Dispatcher, fns []*ssa.Function, iidOf map[*ssa.Function][]byte, flowIID func(*ssa.Function) []byte, paths *relpath.Rel) (*depFlowIR, error) {
	var nb *nobody.List
	if o.FlowIRNoBody != "" {
		b, err := os.ReadFile(o.FlowIRNoBody)
		if err != nil {
			return nil, err
		}
		if nb, err = nobody.Parse(string(b)); err != nil {
			return nil, fmt.Errorf("%s: %w", o.FlowIRNoBody, err)
		}
	}
	scopePaths := map[string]bool{}
	for _, sp := range ld.InitPkgs {
		if sp != nil && sp.Pkg != nil {
			scopePaths[sp.Pkg.Path()] = true
		}
	}
	w := &depWalk{
		owner:     owner,
		disp:      disp,
		iidOf:     iidOf,
		paths:     paths,
		isMock:    ld.IsMockFile,
		noBody:    nb,
		scope:     scopePaths,
		textFree:  o.TextFreeTypes,
		mapTests:  o.MapKeyTests,
		mapGroups: o.MapFieldGroups,
		printf:    printfIf(o.FormatVerbs, ld.Printf),
		reached:   map[*ssa.Function]bool{},
		queued:    map[*ssa.Function]bool{},
		built:     map[*ssa.Package]bool{},
		panicked:  map[*ssa.Package]bool{},
		res: &depFlowIR{
			flowPkgs:         map[string]*flowir.Package{},
			noBody:           map[string]int{},
			sites:            map[string]int{},
			sitesWithTargets: map[string]int{},
		},
		flowIID: flowIID,
	}
	t0 := time.Now()
	w.seed(fns)
	w.drain()
	w.res.wall = time.Since(t0)
	return w.res, nil
}

// depWalk reaches dependency functions from the in-scope ones and writes their
// Flow IR. One walk, one goroutine: dependency packages are built one at a
// time, and every work list is sorted, so two runs see the functions in the
// same order and write the same bytes.
type depWalk struct {
	owner   hash.Owner
	disp    flow.Dispatcher
	iidOf   map[*ssa.Function][]byte
	paths   *relpath.Rel
	isMock  func(string) bool
	noBody  *nobody.List
	scope   map[string]bool // the package paths that get Flow IR already
	flowIID func(*ssa.Function) []byte

	textFree  bool                // Options.TextFreeTypes
	mapTests  bool                // Options.MapKeyTests
	mapGroups bool                // Options.MapFieldGroups
	printf    map[*types.Func]int // Options.FormatVerbs: the loader's printf-like functions
	reached   map[*ssa.Function]bool
	queued    map[*ssa.Function]bool
	queue     depQueue // the function with the smallest symbol comes out first
	pushed    int      // functions put into the queue so far
	built     map[*ssa.Package]bool
	panicked  map[*ssa.Package]bool

	res *depFlowIR
}

// seed puts the functions the in-scope code refers to into the work list.
// Package initializers of dependencies are not seeds and are not followed.
func (w *depWalk) seed(fns []*ssa.Function) {
	var cand []*ssa.Function
	seen := map[*ssa.Function]bool{}
	for _, fn := range fns {
		w.referrals(fn, func(x *ssa.Function) {
			if x == nil || seen[x] || !w.isDependency(x) {
				return
			}
			seen[x] = true
			cand = append(cand, x)
		})
	}
	w.follow(cand)
}

// drain processes the work list in symbol order. A function without a body
// stops the walk: nothing is followed through it.
func (w *depWalk) drain() {
	for w.queue.Len() > 0 {
		fn := heap.Pop(&w.queue).(depQueued).fn
		if w.reached[fn] {
			continue
		}
		w.reached[fn] = true
		if w.visit(fn) {
			w.follow(w.referrals(fn, nil))
		}
	}
}

// follow adds newly reached functions to the work list. The symbol of a
// function is computed once, here: the queue orders by it, and a walk over the
// standard library meets tens of thousands of functions.
func (w *depWalk) follow(cand []*ssa.Function) {
	fresh := make([]depQueued, 0, len(cand))
	for _, fn := range cand {
		if !w.queued[fn] {
			w.queued[fn] = true
			fresh = append(fresh, depQueued{name: hash.FQN(fn), fn: fn})
		}
	}
	// Two functions can have one symbol; the order in which this call meets
	// them must not depend on a map, so equal symbols keep the order of cand.
	sort.SliceStable(fresh, func(i, j int) bool { return fresh[i].name < fresh[j].name })
	for _, q := range fresh {
		q.seq = w.pushed
		w.pushed++
		heap.Push(&w.queue, q)
	}
}

// depQueued is one function that waits for its visit.
type depQueued struct {
	name string // its symbol
	seq  int    // its place among all functions ever queued; orders equal symbols
	fn   *ssa.Function
}

// depQueue is a heap of depQueued by symbol, then by seq.
type depQueue []depQueued

func (q depQueue) Len() int { return len(q) }
func (q depQueue) Less(i, j int) bool {
	if q[i].name != q[j].name {
		return q[i].name < q[j].name
	}
	return q[i].seq < q[j].seq
}
func (q depQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *depQueue) Push(x any)   { *q = append(*q, x.(depQueued)) }
func (q *depQueue) Pop() any {
	old := *q
	n := len(old)
	x := old[n-1]
	*q = old[:n-1]
	return x
}

// isDependency reports whether fn is a function the walk may take a body
// from: outside the scope, not a package initializer, not in a file emit
// leaves out.
func (w *depWalk) isDependency(fn *ssa.Function) bool {
	if fn == nil || isPkgInit(fn) {
		return false
	}
	if file := fileOf(fn); file != "" && excludedFile(file, w.isMock) {
		return false
	}
	return !w.scope[hash.PackagePath(fn)]
}

// visit writes the Flow IR body of one reached dependency function and reports
// whether the walk goes through it.
func (w *depWalk) visit(fn *ssa.Function) bool {
	sym := hash.FQN(fn)
	pkgPath := hash.PackagePath(fn)
	if rule, blocked := w.noBody.BlocksPackage(pkgPath); blocked {
		w.noBodyEvent("no_body_list_package", pkgPath, sym, rule)
		return false
	}
	if rule, blocked := w.noBody.BlocksFunction(sym); blocked {
		w.noBodyEvent("no_body_list_function", pkgPath, sym, rule)
		return false
	}
	// Build the SSA body of the package on demand: only when the walk reaches
	// a function of it that has no body yet, one package at a time, under
	// recover.
	if len(fn.Blocks) == 0 {
		if sp := w.packageOf(fn); sp != nil && !w.built[sp] {
			w.buildPackage(sp, fn)
		}
	}
	if sp := w.packageOf(fn); sp != nil && w.panicked[sp] {
		return false // the package build panicked: no body here
	}
	if len(fn.Blocks) == 0 {
		w.noBodyEvent("no_blocks", pkgPath, sym, "")
		return false
	}
	fp := w.flowPkg(pkgPath)
	info, sites := w.funcInfo(fn)
	if why := fp.AddFunction(fn, info, sites, w.flowIID); why != "" {
		// The record stays BODY_NONE; the calls inside it were read before the
		// panic, so the walk still follows them.
		w.noBodyEvent("flowir_panic", pkgPath, sym, why)
		return true
	}
	if w.owner.Modules[pkgPath] != "" {
		w.res.bodyModule++
	} else {
		w.res.bodyStdlib++
	}
	return true
}

// buildPackage builds one dependency package under recover. A panic leaves
// every function of the package without a body and puts one line in the
// report.
func (w *depWalk) buildPackage(sp *ssa.Package, fn *ssa.Function) {
	w.built[sp] = true
	defer func() {
		if r := recover(); r != nil {
			w.panicked[sp] = true
			w.res.noBody["build_panic"]++
			w.event("build_panic", sp.Pkg.Path(), hash.FQN(fn), fmt.Sprint(r))
		}
	}()
	sp.Build()
	w.res.builtPkgs++
}

// packageOf is the SSA package whose build can give fn its body: its own, or,
// for a package-less generic instance, the one that declares the generic
// function. Origin() of a nested function builds its declaring package as a
// side effect, so only top-level instances (parent == nil) ask for it here —
// the walk builds every package itself, under recover.
func (w *depWalk) packageOf(fn *ssa.Function) *ssa.Package {
	if fn.Pkg != nil {
		return fn.Pkg
	}
	if fn.Parent() == nil && len(fn.TypeArgs()) > 0 {
		if o := fn.Origin(); o != nil {
			return o.Pkg
		}
	}
	return nil
}

// referrals lists the dependency functions that fn refers to: the static
// callees, the functions an operand holds (a function, a closure, a method
// value or a method expression wrapper), and the targets the dispatcher of
// today gives the interface and function-value calls. With add set, the list
// goes straight to it; otherwise it is returned for the caller to follow.
func (w *depWalk) referrals(fn *ssa.Function, add func(*ssa.Function)) []*ssa.Function {
	var out []*ssa.Function
	if add == nil {
		seen := map[*ssa.Function]bool{}
		add = func(x *ssa.Function) {
			if x == nil || seen[x] || w.iidOf[x] != nil || !w.isDependency(x) {
				return
			}
			seen[x] = true
			out = append(out, x)
		}
	} else {
		wrapped := add
		add = func(x *ssa.Function) {
			if x == nil || w.iidOf[x] != nil || !w.isDependency(x) {
				return
			}
			wrapped(x)
		}
	}
	if fn.Blocks == nil {
		return nil // never built: no edges are visible in it
	}
	for _, blk := range fn.Blocks {
		for _, in := range blk.Instrs {
			for _, op := range in.Operands(nil) {
				if rf, ok := (*op).(*ssa.Function); ok {
					add(rf)
				}
			}
			ci, ok := in.(ssa.CallInstruction)
			if !ok {
				continue
			}
			cc := ci.Common()
			if sc := cc.StaticCallee(); sc != nil {
				add(sc)
			}
			if !cc.IsInvoke() && (cc.Value == nil || isStaticCallValue(cc.Value)) {
				continue
			}
			// an interface call or a call of a function value: the targets the
			// dispatcher of today resolves for it
			for _, t := range w.dynamicTargets(ci) {
				add(t)
			}
		}
	}
	return out
}

// isStaticCallValue reports whether v is a value a call names statically: a
// function or a builtin.
func isStaticCallValue(v ssa.Value) bool {
	switch v.(type) {
	case *ssa.Function, *ssa.Builtin:
		return true
	}
	return false
}

// dynamicTargets lists the dispatch targets of a dynamic call site: the
// interface calls and the function-value calls the dispatcher of today
// resolves. A capped site keeps no target.
func (w *depWalk) dynamicTargets(ci ssa.CallInstruction) []*ssa.Function {
	if w.disp == nil {
		return nil
	}
	ts, _, capped := w.disp.TargetsAt(ci)
	if capped {
		return nil
	}
	return ts
}

// isPkgInit reports whether fn is, or is nested in, a package initializer of
// a dependency: the synthetic one, or a user func init.
func isPkgInit(fn *ssa.Function) bool {
	for f := fn; f != nil; f = f.Parent() {
		if f.Synthetic == "package initializer" {
			return true
		}
		if f.Synthetic == "" && f.Name() == "init" && f.Pkg != nil {
			return true
		}
	}
	return false
}

// flowPkg returns the Flow IR package of a dependency package path.
func (w *depWalk) flowPkg(pkgPath string) *flowir.Package {
	if fp := w.res.flowPkgs[pkgPath]; fp != nil {
		return fp
	}
	fp := flowir.NewPackage(pkgPath, buildinfo.Version("pc-fe"))
	fp.Dep = true
	fp.TextFree = w.textFree
	fp.MapKeyTests = w.mapTests
	fp.MapFieldGroups = w.mapGroups
	fp.Printf = w.printf
	w.res.flowPkgs[pkgPath] = fp
	return fp
}

// funcInfo states what the Flow IR of a dependency function needs about it:
// the facts a CGF function record carries for in-scope code, read from the SSA
// alone. It also builds the site index: every call instruction that Flow IR
// gives a site, under a sequential number, with the callee and the dispatch
// targets the CGF would name.
func (w *depWalk) funcInfo(fn *ssa.Function) (flowir.FuncInfo, map[ssa.CallInstruction]uint32) {
	info := flowir.FuncInfo{IID: w.owner.IID(fn), Symbol: hash.FQN(fn), Calls: map[uint32]flowir.SiteCallee{}}
	if fn.Prog != nil && fn.Pos().IsValid() {
		p := fn.Prog.Fset.Position(fn.Pos())
		info.File, info.Line = w.paths.File(p.Filename), uint32(p.Line)
	}
	sites := map[ssa.CallInstruction]uint32{}
	for _, blk := range fn.Blocks {
		for _, in := range blk.Instrs {
			ci, ok := in.(ssa.CallInstruction)
			if !ok {
				continue
			}
			cc := ci.Common()
			if isStepBuiltin(cc) {
				continue // Flow IR states these as steps, not as sites
			}
			idx := uint32(len(sites))
			sites[ci] = idx
			sc := flowir.SiteCallee{}
			switch {
			case cc.IsInvoke():
				if cc.Method != nil {
					sc.Name = cc.Method.FullName()
				}
				if w.siteTargets(ci, sc.Name, &sc) {
					w.res.sitesWithTargets["interface"]++
				}
				w.res.sites["interface"]++
			default:
				if s := cc.StaticCallee(); s != nil {
					if _, isB := cc.Value.(*ssa.Builtin); isB {
						sc.Name = hash.TypeStringIn(fn, cc.Value.Type())
					} else {
						sc.Name = hash.FQN(s)
					}
					sc.Targets = append(sc.Targets, w.callTarget(s))
					w.res.sites["static"]++
				} else {
					// a call of a function value, or of a package-level
					// variable: named by the type of the called value, as the
					// CGF names it
					sc.Name = hash.TypeStringIn(fn, cc.Value.Type())
					if w.siteTargets(ci, sc.Name, &sc) {
						w.res.sitesWithTargets["function_value"]++
					}
					w.res.sites["function_value"]++
				}
			}
			info.Calls[idx] = sc
		}
	}
	return info, sites
}

// siteTargets fills the targets the dispatcher answers for a dynamic site. A
// site left without targets keeps the stand-in entry that names the callee by
// symbol only, exactly as an unresolved site of in-scope code has.
func (w *depWalk) siteTargets(ci ssa.CallInstruction, name string, sc *flowir.SiteCallee) bool {
	ts := w.dynamicTargets(ci)
	for _, t := range ts {
		sc.Targets = append(sc.Targets, w.callTarget(t))
	}
	if len(sc.Targets) == 0 {
		sc.Targets = append(sc.Targets, flowir.CallTarget{IID: hash.IIDFromParts("", "", name, ""), Symbol: name})
	}
	return len(ts) > 0
}

// callTarget is one callee of a site, named as the CGF names it.
func (w *depWalk) callTarget(fn *ssa.Function) flowir.CallTarget {
	t := flowir.CallTarget{IID: w.flowIID(fn), Symbol: hash.FQN(fn)}
	if r := fn.Signature.Recv(); r != nil {
		t.Recv = r.Type()
	}
	return t
}

// isStepBuiltin mirrors flowir's step builtins: the calls whose effect Flow IR
// states as steps, which get no site here either.
func isStepBuiltin(cc *ssa.CallCommon) bool {
	if cc.IsInvoke() {
		return false
	}
	bi, ok := cc.Value.(*ssa.Builtin)
	if !ok {
		return false
	}
	switch bi.Name() {
	case "append", "copy", "len", "cap", "min", "max":
		return true
	}
	return false
}

// noBodyEvent records one report line and counts the function as without body.
func (w *depWalk) noBodyEvent(kind, pkg, fn, detail string) {
	w.res.noBody[kind]++
	w.event(kind, pkg, fn, detail)
}

// event records one report line.
func (w *depWalk) event(kind, pkg, fn, detail string) {
	w.res.events = append(w.res.events, depEvent{kind: kind, pkg: pkg, fn: fn, detail: detail})
}

// report renders the TSV: one line per event, in walk order, then the counts,
// sorted: how many packages and functions the walk took, and why it left out
// the others.
func (r *depFlowIR) report() string {
	var b strings.Builder
	for _, e := range r.events {
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\n", e.kind, e.pkg, e.fn, e.detail)
	}
	counts := map[string]string{
		"dep_functions_with_body_stdlib": fmt.Sprint(r.bodyStdlib),
		"dep_functions_with_body_module": fmt.Sprint(r.bodyModule),
		"dep_packages_built":             fmt.Sprint(r.builtPkgs),
		"dep_wall_time":                  r.wall.Round(time.Millisecond).String(),
		"flowir_bytes_in_scope":          fmt.Sprint(r.inScopeBytes),
		"flowir_bytes_deps":              fmt.Sprint(r.depBytes),
	}
	for _, k := range []string{"build_panic", "flowir_panic", "no_body_list_package", "no_body_list_function", "no_blocks"} {
		counts["dep_functions_no_body_"+k] = fmt.Sprint(r.noBody[k])
	}
	for _, k := range []string{"static", "interface", "function_value"} {
		counts["dep_call_sites_"+k] = fmt.Sprint(r.sites[k])
	}
	for _, k := range []string{"interface", "function_value"} {
		counts["dep_call_sites_with_targets_"+k] = fmt.Sprint(r.sitesWithTargets[k])
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "count\t\t\t%s=%s\n", k, counts[k])
	}
	return b.String()
}

// summary is the one-line census for stderr.
func (r *depFlowIR) summary() string {
	return fmt.Sprintf("flowir-deps: functions_with_body=%d (stdlib=%d module=%d) no_body=%d packages_built=%d sites_static=%d interface=%d func_value=%d wall=%s",
		r.bodyStdlib+r.bodyModule, r.bodyStdlib, r.bodyModule,
		r.noBody["build_panic"]+r.noBody["flowir_panic"]+r.noBody["no_body_list_package"]+r.noBody["no_body_list_function"]+r.noBody["no_blocks"],
		r.builtPkgs, r.sites["static"], r.sites["interface"], r.sites["function_value"], r.wall.Round(time.Millisecond))
}

// printfIf gives the printf-like functions when the format verb facts are on.
func printfIf(on bool, printf map[*types.Func]int) map[*types.Func]int {
	if !on {
		return nil
	}
	return printf
}
