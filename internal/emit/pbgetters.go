package emit

// Generated protobuf getters of dependency packages. Without --flow-ir-deps a
// dependency function has no Flow IR body, so a call of it is a call of an
// extern. For a getter of a generated protobuf message that loses the field:
// the engine's typed default makes no flow into a number result, so
// d.GetYear() of a request date is clean. This pass gives exactly these
// getters their Flow IR body, the load of the field: every static callee of
// in-scope code, and every target of its interface calls (a helper that takes
// `interface{ GetId() string }`), that flow.GeneratedPbGetter proves by
// structure, in any
// dependency package. An optional field and a member of a oneof have their own
// form of getter, and the same proof. The body is written from the types (flowir
// AddFieldGetter), so no dependency package is built. It runs after the CGF is
// on disk and writes Flow IR only.

import (
	"fmt"
	"sort"
	"time"

	"golang.org/x/tools/go/ssa"

	"github.com/panoptiorg/panoptife-go/internal/flow"
	"github.com/panoptiorg/panoptife-go/internal/flowir"
	"github.com/panoptiorg/panoptife-go/internal/hash"
	"github.com/panoptiorg/panoptife-go/internal/loader"
	"github.com/panoptiorg/panoptife-go/internal/relpath"
)

// pbGetterCount is the census of the getter pass.
type pbGetterCount struct {
	getters  int // getters that got a Flow IR body
	packages int // dependency packages they are in
	sites    int // in-scope call sites whose callee now has a body
	noSource int // getters of a generated message with neither a body nor syntax
	rejected int // getters of a generated message whose code is more than the field read
	// generated String methods of messages and enums that got a body, and the
	// in-scope call sites that reach them
	messageStrings, enumStrings, stringSites int
	// generated Number and Enum methods of enums that got a body, and the
	// in-scope call sites that reach them
	enumNumbers, numberSites int
	unused                   unusedArgsCount // with Options.UnusedArgs
}

// unusedArgsCount is the census of the unused-argument facts.
type unusedArgsCount struct {
	functions int // dependency functions that in-scope code calls or reaches through dispatch, without std
	static    int // of them, static callees
	dispatch  int // of them, targets of interface or function-value calls (and not static callees)
	noSyntax  int // of them, no declaration with a body to read
	stated    int // of them, functions with at least one unused argument
	args      int // unused arguments stated
	packages  int // dependency packages with a stated function
	std       int // standard library functions left out
}

func (c unusedArgsCount) summary() string {
	return fmt.Sprintf("flowir: unused arguments: %d dependency functions called from in-scope code (%d static, %d dispatch only; %d of std left out); no syntax: %d; stated: %d functions, %d arguments, in %d packages",
		c.functions, c.static, c.dispatch, c.std, c.noSyntax, c.stated, c.args, c.packages)
}

func (c pbGetterCount) summary() string {
	return fmt.Sprintf("flowir: dependency protobuf getters with a body: %d in %d packages; in-scope call sites that reach them: %d; no source: %d; code is more than the field read: %d; String methods with a body: %d of messages, %d of enums, reached from %d in-scope call sites; Number and Enum methods with a body: %d, reached from %d in-scope call sites",
		c.getters, c.packages, c.sites, c.noSource, c.rejected, c.messageStrings, c.enumStrings, c.stringSites, c.enumNumbers, c.numberSites)
}

// buildPbGetterFlowIR writes the Flow IR bodies of the generated protobuf
// getters of dependency packages that in-scope code calls, statically or through
// an interface. fns are the in-scope functions. With o.UnusedArgs it also states the unused
// arguments of the other dependency functions that fns call statically or
// reach through disp.
func buildPbGetterFlowIR(o Options, ld *loader.Loaded, owner hash.Owner, disp flow.Dispatcher, fns []*ssa.Function, flowIID func(*ssa.Function) []byte, paths *relpath.Rel) (*depFlowIR, pbGetterCount) {
	scopePaths := map[string]bool{}
	for _, sp := range ld.InitPkgs {
		if sp != nil && sp.Pkg != nil {
			scopePaths[sp.Pkg.Path()] = true
		}
	}
	w := &depWalk{
		owner:    owner,
		paths:    paths,
		isMock:   ld.IsMockFile,
		scope:    scopePaths,
		textFree: o.TextFreeTypes,
		mapTests: o.MapKeyTests,
		res: &depFlowIR{
			flowPkgs:         map[string]*flowir.Package{},
			noBody:           map[string]int{},
			sites:            map[string]int{},
			sitesWithTargets: map[string]int{},
		},
		flowIID: flowIID,
	}
	t0 := time.Now()
	var c pbGetterCount
	field := map[*ssa.Function]flow.PbField{}
	strs := map[*ssa.Function]flow.PbString{}
	enums := map[*ssa.Function]flow.PbEnum{}
	sites := map[*ssa.Function]int{}
	seen := map[*ssa.Function]bool{}
	// the dependency functions for the unused-argument facts: true for a
	// static callee
	called := map[*ssa.Function]bool{}
	tried := map[*ssa.Function]bool{}
	getter := func(sc *ssa.Function) {
		if tried[sc] {
			return
		}
		tried[sc] = true
		f, why := flow.GeneratedPbGetter(sc)
		switch why {
		case "":
			field[sc] = f
		case "body":
			c.rejected++
		case "no source":
			c.noSource++
		}
	}
	for _, fn := range fns {
		for _, blk := range fn.Blocks {
			for _, in := range blk.Instrs {
				ci, ok := in.(ssa.CallInstruction)
				if !ok {
					continue
				}
				if o.UnusedArgs {
					w.collectCalled(ci, disp, called)
				}
				if ci.Common().IsInvoke() {
					for _, t := range w.targetsOf(ci, disp) {
						getter(t)
						if _, ok := field[t]; ok {
							sites[t]++
						}
					}
					continue
				}
				sc := ci.Common().StaticCallee()
				if sc == nil || !w.isDependency(sc) {
					continue
				}
				if !seen[sc] {
					seen[sc] = true
					if kind, why := flow.GeneratedPbString(sc); why == "" {
						strs[sc] = kind
					} else if kind := flow.GeneratedPbEnum(sc); kind != flow.PbEnumNone {
						enums[sc] = kind
					} else {
						getter(sc)
					}
				}
				_, isField := field[sc]
				_, isStr := strs[sc]
				if _, isEnum := enums[sc]; isField || isStr || isEnum {
					sites[sc]++
				}
			}
		}
	}
	cands := make([]*ssa.Function, 0, len(field)+len(strs)+len(enums))
	for sc := range field {
		cands = append(cands, sc)
	}
	for sc := range strs {
		cands = append(cands, sc)
	}
	for sc := range enums {
		cands = append(cands, sc)
	}
	sort.Slice(cands, func(i, j int) bool { return hash.FuncLess(cands[i], cands[j]) })
	for _, sc := range cands {
		pkgPath := hash.PackagePath(sc)
		fp := w.flowPkg(pkgPath)
		info, _ := w.funcInfo(sc)
		var why string
		_, isField := field[sc]
		switch {
		case strs[sc] == flow.PbStringMessage:
			why = fp.AddMessageString(sc, info)
		case strs[sc] == flow.PbStringEnum:
			why = fp.AddEnumString(sc, info)
		case isField:
			why = fp.AddFieldGetter(sc, info, flowir.FieldRead(field[sc]))
		default:
			why = fp.AddEnumNumber(sc, info, enums[sc] == flow.PbEnumPointer)
		}
		if why != "" {
			w.event("flowir_panic", pkgPath, hash.FQN(sc), why)
			continue
		}
		switch {
		case strs[sc] == flow.PbStringMessage:
			c.messageStrings++
			c.stringSites += sites[sc]
		case strs[sc] == flow.PbStringEnum:
			c.enumStrings++
			c.stringSites += sites[sc]
		case isField:
			c.getters++
			c.sites += sites[sc]
		default:
			c.enumNumbers++
			c.numberSites += sites[sc]
		}
	}
	if o.UnusedArgs {
		c.unused = w.addUnusedArgs(called, cands)
	}
	for _, fp := range w.res.flowPkgs {
		if len(fp.Proto().Functions) > 0 {
			c.packages++
		}
	}
	w.res.wall = time.Since(t0)
	return w.res, c
}

// collectCalled adds the dependency functions that the call ci reaches to
// called: its static callee (marked true), or the targets that disp gives an
// interface or function-value call. A capped site adds nothing.
func (w *depWalk) collectCalled(ci ssa.CallInstruction, disp flow.Dispatcher, called map[*ssa.Function]bool) {
	cc := ci.Common()
	if !cc.IsInvoke() {
		if sc := cc.StaticCallee(); sc != nil {
			if w.isDependency(sc) {
				called[sc] = true
			}
			return
		}
	}
	for _, t := range w.targetsOf(ci, disp) {
		if !called[t] {
			called[t] = false
		}
	}
}

// targetsOf gives the dependency functions that disp names as the targets of an
// interface or function-value call. A capped site has none.
func (w *depWalk) targetsOf(ci ssa.CallInstruction, disp flow.Dispatcher) (out []*ssa.Function) {
	if disp == nil {
		return nil
	}
	ts, _, capped := disp.TargetsAt(ci)
	if capped {
		return nil
	}
	for _, t := range ts {
		if t != nil && w.isDependency(t) {
			out = append(out, t)
		}
	}
	return out
}

// addUnusedArgs states the unused arguments of the called functions, in the
// Flow IR file of their package, in symbol order. A function of the standard
// library, or one of withBody (it got a body above: a getter of a field, or a
// generated method of an enum), gets no entry.
func (w *depWalk) addUnusedArgs(called map[*ssa.Function]bool, withBody []*ssa.Function) unusedArgsCount {
	var c unusedArgsCount
	has := make(map[*ssa.Function]bool, len(withBody))
	for _, fn := range withBody {
		has[fn] = true
	}
	fns := make([]*ssa.Function, 0, len(called))
	for fn := range called {
		if has[fn] {
			continue
		}
		if w.owner.Modules[hash.PackagePath(fn)] == "" {
			c.std++
			continue
		}
		fns = append(fns, fn)
	}
	sort.Slice(fns, func(i, j int) bool { return hash.FuncLess(fns[i], fns[j]) })
	pkgs := map[string]bool{}
	for _, fn := range fns {
		c.functions++
		if called[fn] {
			c.static++
		} else {
			c.dispatch++
		}
		args, ok := flow.UnusedArgs(fn)
		if !ok {
			c.noSyntax++
			continue
		}
		if len(args) == 0 {
			continue
		}
		pkgPath := hash.PackagePath(fn)
		w.flowPkg(pkgPath).AddUnusedArgs(hash.FQN(fn), args)
		pkgs[pkgPath] = true
		c.stated++
		c.args += len(args)
	}
	c.packages = len(pkgs)
	return c
}
