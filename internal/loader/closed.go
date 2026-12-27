package loader

import (
	"errors"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/types/typeutil"
)

// Universe is the whole program of the main packages in scope: the packages
// of their import closure and every concrete type in them that has methods.
// It answers whether the targets found at an interface call are every
// function the call can reach (Closed).
//
// "Every" is relative to the binaries of this repository. A package of this
// repository that another repository's main imports can be given another
// implementation there; that flow belongs to the other binary.
type Universe struct {
	mu   sync.Mutex
	pkgs map[*types.Package]bool
	// byName lists, per method name, the concrete types (T, not *T) whose
	// method set or whose pointer's method set has a method of that name.
	byName map[string][]types.Type
	// open lists the method names of each type whose instances the source
	// does not spell out: a generic type, or a type with type parameters.
	open [][]string
	ms   typeutil.MethodSetCache
	// cache holds the methods that a call through an interface method can
	// run, or nil when the set is not known (see required).
	cache map[*types.Func]map[*types.Func]bool
	known map[*types.Func]bool
	// unsafeIfaces are the interface types inside the target type of a
	// conversion from unsafe.Pointer: memory of another interface value can
	// be read as one of them, so a call through it is never closed.
	unsafeIfaces []*types.Interface
	// Outside are the main packages outside the scope that the check
	// loaded, so that their types are among the types looked at.
	Outside []string
	// Separate are the nested modules (relative to the repository) whose
	// main packages the check leaves out: they import none of the
	// repository's modules (see separateModule).
	Separate []string
	// variant are the packages whose types a build with other tags can
	// change (see universe); an interface of one, or one that embeds one,
	// can lose methods there
	variant map[*types.Package]bool
	// all is every package of the program; tagFiles are the Go files (not
	// tests) that the load leaves out by a tag and a build with other tags
	// would have, also the main packages that only tags bring in. See
	// Unused.
	all      []*packages.Package
	tagFiles []string
	unused   *unusedFiles
}

// universe builds the Universe of the main packages among roots, or gives
// nil (no call is closed) and the reason:
//   - no main package in scope, or a main package of the repository's own
//     modules that is not in scope (see ownMains);
//   - a go.work in effect, or another module of the same version-control
//     tree whose go.mod names one of the repository's modules (see
//     siblings): their main packages can import this code;
//   - the go command's GOOS or GOARCH is not the one of file selection here;
//   - a package of the closure with errors or without types from source;
//   - runtime not loaded, or "plugin" imported;
//   - a file that the load leaves out by a tag, but that a build with other
//     tags would have, and that imports a package the program does not
//     have, or embeds a type that is not resolved (see tagged); offTags are
//     tags that the binaries are not built with, so such files do not count;
//   - a call to reflect.NewAt in the repository's own modules, or a generic
//     conversion from unsafe.Pointer reached from generic code (see
//     unsafeScan).
//
// The program is taken to be type-safe: unsafe code and reflection never
// make an interface value whose dynamic type does not implement the
// interface. Where the program does so in a form that unsafeScan sees, the
// interface's calls stay open; other forms (raw memory words written through
// pointers of other types, a dependency's reflect.NewAt over a type it is
// given) are not looked for.
//
// The build configuration of the load (GOOS, GOARCH, compiler; the race,
// msan, asan, purego and boringcrypto tags off; in the standard library the
// load's tags) must be the binaries' one, and the binaries are built with a
// Go release not older than the go command of the load. A custom tag that
// no file of the repository's own modules uses, and that the operator does
// not name (buildTags), is taken as off. cgo, a feature level of the load's
// architecture, newer Go releases and the
// other custom tags are not taken as known: a package with a file that only
// they bring in (with a method or a type) or that they can leave out is
// variant, and every type that is or embeds one of its types keeps open
// the method names its package can have in such a build (see tagged,
// droppable and embedsGaining).
//
// Reflection makes no new method: a type that reflect.StructOf makes has
// the methods of its one embedded field, whose type (or pointer) then
// implements the same interface and is among the types looked at.
func universe(roots []*packages.Package, repoDir string, offTags, buildTags []string) (*Universe, string) {
	var mains []*packages.Package
	loadedDirs := map[string]bool{}
	modRoots := map[string]bool{realPath(repoDir): true}
	modPaths := map[string]bool{}
	for _, p := range roots {
		if p.Name == "main" {
			mains = append(mains, p)
		}
		for _, f := range append(append([]string{}, p.GoFiles...), p.OtherFiles...) {
			loadedDirs[realPath(filepath.Dir(f))] = true
		}
		if p.Module != nil && p.Module.Main && p.Module.Dir != "" {
			modRoots[realPath(p.Module.Dir)] = true
			modPaths[p.Module.Path] = true
		}
	}
	if len(mains) == 0 {
		return nil, "no main package in scope"
	}
	tc, why := goEnv(repoDir)
	if why != "" {
		return nil, why
	}
	tc.off = map[string]bool{}
	for _, t := range offTags {
		tc.off[t] = true
	}
	tc.maybe = map[string]bool{}
	for _, t := range buildTags {
		tc.maybe[t] = true
	}
	for _, r := range sortedKeys(modRoots) {
		ownTags(r, tc.maybe)
	}
	if w := goWork(repoDir); w != "" {
		if why := workspace(w, modRoots, modPaths); why != "" {
			return nil, why
		}
	}
	if why := siblings(repoDir, modRoots, modPaths); why != "" {
		return nil, why
	}
	var all []*packages.Package
	byPath := map[string]*types.Package{}
	packages.Visit(mains, nil, func(p *packages.Package) {
		all = append(all, p)
		if p.Types != nil {
			byPath[p.PkgPath] = p.Types
		}
		switch {
		case why != "":
		case len(p.Errors) > 0 || p.Types == nil || p.TypesInfo == nil || len(p.Syntax) == 0 && len(p.CompiledGoFiles) > 0:
			why = "package " + p.PkgPath + " is not type-checked from source"
		case p.PkgPath == "plugin":
			why = "the program imports plugin"
		}
	})
	if why != "" {
		return nil, why
	}
	// A package of the program with a file that a build with other tags
	// would add or drop is variant: in such a build its types can have any
	// method name that its types have, that its left-out files declare,
	// embed or alias, or that a variant type they embed can have (possible).
	// Every type of the program that is or embeds a type of a variant
	// package keeps those names open (gains; see the end of universe).
	gains := map[*types.TypeName][]string{}
	variant := map[*types.Package]bool{}
	for _, p := range all {
		if p.Module == nil {
			continue // the standard library: the load's configuration decides
		}
		_, decls, why := tc.tagged(p.IgnoredFiles, p.Types, byPath, nil)
		if why != "" {
			return nil, why
		}
		if decls {
			variant[p.Types] = true
		}
		for _, f := range p.GoFiles {
			if tc.droppable(f) {
				variant[p.Types] = true
			}
		}
	}
	possibleOf := func(p *packages.Package) []string {
		possible, _, _ := tc.tagged(p.IgnoredFiles, p.Types, byPath, gains)
		for _, name := range p.Types.Scope().Names() {
			if tn, ok := p.Types.Scope().Lookup(name).(*types.TypeName); ok {
				possible = append(possible, methodNames(tn.Type())...)
			}
		}
		return uniq(possible)
	}
	for round := 0; round <= len(variant); round++ {
		changed := false
		for _, p := range all {
			if !variant[p.Types] {
				continue
			}
			possible := possibleOf(p)
			for _, name := range p.Types.Scope().Names() {
				tn, ok := p.Types.Scope().Lookup(name).(*types.TypeName)
				if !ok {
					continue
				}
				if n, ok := types.Unalias(tn.Type()).(*types.Named); ok {
					tn = n.Origin().Obj()
				}
				if len(gains[tn]) != len(possible) {
					gains[tn] = possible
					changed = true
				}
			}
		}
		if !changed {
			break
		}
	}
	// a type that only left-out files declare can have any of the possible
	// names of its package
	var tagOpen [][]string
	for _, p := range all {
		if variant[p.Types] {
			tagOpen = append(tagOpen, possibleOf(p))
		}
	}
	var separate, tagFiles []string
	for _, p := range all {
		for _, f := range p.IgnoredFiles {
			if strings.HasSuffix(f, ".go") && !strings.HasSuffix(f, "_test.go") {
				tagFiles = append(tagFiles, f)
			}
		}
	}
	for _, r := range sortedKeys(modRoots) {
		methods, sep, mainFiles, why := ownMains(tc, r, goWork(repoDir), modRoots, modPaths, loadedDirs, byPath, gains)
		tagFiles = append(tagFiles, mainFiles...)
		if why != "" {
			return nil, why
		}
		for _, d := range sep {
			if rel, err := filepath.Rel(realPath(repoDir), d); err == nil {
				d = filepath.ToSlash(rel)
			}
			separate = append(separate, d)
		}
		if len(methods) > 0 {
			tagOpen = append(tagOpen, methods)
		}
	}
	u := &Universe{
		pkgs:     map[*types.Package]bool{},
		byName:   map[string][]types.Type{},
		cache:    map[*types.Func]map[*types.Func]bool{},
		known:    map[*types.Func]bool{},
		open:     tagOpen,
		variant:  variant,
		all:      all,
		tagFiles: tagFiles,
	}
	runtimeIn := false
	for _, p := range all {
		u.pkgs[p.Types] = true
		if p.PkgPath == "runtime" {
			runtimeIn = true
		}
	}
	if !runtimeIn {
		return nil, "runtime is not loaded"
	}
	seen := map[types.Type]bool{}
	var unnamed []types.Type // unnamed struct types, deduplicated by types.Identical
	add := func(t types.Type) {
		if t == nil || seen[t] {
			return
		}
		seen[t] = true
		if _, isIface := t.Underlying().(*types.Interface); isIface {
			return
		}
		if _, isPtr := t.(*types.Pointer); isPtr {
			return // its element is added on its own
		}
		if named, ok := t.(*types.Named); ok && named.TypeParams().Len() > 0 && named.TypeArgs().Len() == 0 {
			u.open = append(u.open, u.names(t)) // a generic type: its instances
			return
		}
		if hasTypeParam(t) {
			u.open = append(u.open, u.names(t))
			return
		}
		if _, ok := t.(*types.Struct); ok {
			for _, o := range unnamed {
				if types.Identical(o, t) {
					return
				}
			}
			unnamed = append(unnamed, t)
		}
		for _, n := range u.names(t) {
			u.byName[n] = append(u.byName[n], t)
		}
	}
	for _, p := range all {
		info := p.TypesInfo
		for id, obj := range info.Defs {
			if tn, ok := obj.(*types.TypeName); ok && !tn.IsAlias() && id != nil {
				add(tn.Type())
			}
		}
		for _, inst := range info.Instances {
			if named, ok := inst.Type.(*types.Named); ok {
				add(named)
			}
		}
		for _, tv := range info.Types {
			if st, ok := tv.Type.(*types.Struct); ok && hasEmbedded(st) {
				add(st)
			}
		}
	}
	for t := range seen {
		extra := embedsGaining(t, gains, map[types.Type]bool{})
		if len(extra) > 0 || u.methodsMentionVariant(t) {
			u.open = append(u.open, append(u.names(t), extra...))
		}
	}
	if why := u.unsafeScan(all); why != "" {
		return nil, why
	}
	u.Separate = separate
	return u, ""
}

// methodNames lists the method names of t and of *t.
func methodNames(t types.Type) []string {
	var out []string
	for _, x := range []types.Type{t, types.NewPointer(t)} {
		ms := types.NewMethodSet(x)
		for i := 0; i < ms.Len(); i++ {
			out = append(out, ms.At(i).Obj().Name())
		}
	}
	return out
}

func uniq(in []string) []string {
	set := map[string]bool{}
	var out []string
	for _, x := range in {
		if !set[x] {
			set[x] = true
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return out
}

// embedsGaining gives the method names that type t gets from the types in
// gains that it embeds (through any depth of embedded fields), or nil.
func embedsGaining(t types.Type, gains map[*types.TypeName][]string, seen map[types.Type]bool) []string {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	t = types.Unalias(t)
	if seen[t] {
		return nil
	}
	seen[t] = true
	var out []string
	if n, ok := t.(*types.Named); ok {
		out = append(out, gains[n.Origin().Obj()]...)
	}
	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		return out
	}
	for i := 0; i < st.NumFields(); i++ {
		if f := st.Field(i); f.Embedded() {
			out = append(out, embedsGaining(f.Type(), gains, seen)...)
		}
	}
	return out
}

// names lists the method names of t and of *t.
func (u *Universe) names(t types.Type) []string {
	set := map[string]bool{}
	for _, x := range []types.Type{t, types.NewPointer(t)} {
		ms := u.ms.MethodSet(x)
		for i := 0; i < ms.Len(); i++ {
			set[ms.At(i).Obj().Name()] = true
		}
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func hasEmbedded(st *types.Struct) bool {
	for i := 0; i < st.NumFields(); i++ {
		if st.Field(i).Embedded() {
			return true
		}
	}
	return false
}

// hasTypeParam: t is built from a type parameter.
func hasTypeParam(t types.Type) bool {
	seen := map[types.Type]bool{}
	var walk func(t types.Type) bool
	walk = func(t types.Type) bool {
		if t == nil || seen[t] {
			return false
		}
		seen[t] = true
		switch x := t.(type) {
		case *types.TypeParam:
			return true
		case *types.Named:
			for i := 0; i < x.TypeArgs().Len(); i++ {
				if walk(x.TypeArgs().At(i)) {
					return true
				}
			}
			return false
		case *types.Alias:
			return walk(types.Unalias(x))
		case *types.Pointer:
			return walk(x.Elem())
		case *types.Slice:
			return walk(x.Elem())
		case *types.Array:
			return walk(x.Elem())
		case *types.Map:
			return walk(x.Key()) || walk(x.Elem())
		case *types.Chan:
			return walk(x.Elem())
		case *types.Struct:
			for i := 0; i < x.NumFields(); i++ {
				if walk(x.Field(i).Type()) {
					return true
				}
			}
		case *types.Signature:
			for _, tup := range []*types.Tuple{x.Params(), x.Results()} {
				for i := 0; i < tup.Len(); i++ {
					if walk(tup.At(i).Type()) {
						return true
					}
				}
			}
		case *types.Interface:
			for i := 0; i < x.NumMethods(); i++ {
				if walk(x.Method(i).Type()) {
					return true
				}
			}
		}
		return false
	}
	return walk(t)
}

// required is the set of methods that a call of interface method m can run:
// for each concrete type T of the program that implements m's interface, the
// method that T (or *T) has for m. It is nil when that set is not known: a
// type whose instances the source does not spell out can have the interface's
// method names, or a type gets the method from an embedded interface.
func (u *Universe) required(m *types.Func) map[*types.Func]bool {
	if u.known[m] {
		return u.cache[m]
	}
	u.known[m] = true
	recv := m.Type().(*types.Signature).Recv()
	if recv == nil {
		return nil
	}
	iface, ok := recv.Type().Underlying().(*types.Interface)
	if !ok {
		return nil
	}
	var names []string
	for i := 0; i < iface.NumMethods(); i++ {
		names = append(names, iface.Method(i).Name())
	}
	if len(names) == 0 {
		return nil
	}
	for _, o := range u.open {
		if covers(o, names) {
			return nil
		}
	}
	rarest := names[0]
	for _, n := range names[1:] {
		if len(u.byName[n]) < len(u.byName[rarest]) {
			rarest = n
		}
	}
	out := map[*types.Func]bool{}
	for _, t := range u.byName[rarest] {
		for _, x := range []types.Type{t, types.NewPointer(t)} {
			if !types.Implements(x, iface) {
				continue
			}
			sel := u.ms.MethodSet(x).Lookup(m.Pkg(), m.Name())
			if sel == nil || len(sel.Index()) > 1 {
				return nil // a promoted method runs a wrapper, not the listed method
			}
			fn, ok := sel.Obj().(*types.Func)
			if !ok {
				return nil
			}
			if r := fn.Type().(*types.Signature).Recv(); r == nil || types.IsInterface(r.Type()) {
				return nil // the method of an embedded interface value
			}
			out[fn.Origin()] = true
		}
	}
	u.cache[m] = out
	return out
}

// variantIface: interface type t is declared in a variant package, or
// embeds (at any depth) an interface that is: a build with other tags can
// take methods away from it, and more types then implement it.
func (u *Universe) variantIface(t types.Type, seen map[types.Type]bool) bool {
	t = types.Unalias(t)
	if seen[t] {
		return false
	}
	seen[t] = true
	if n, ok := t.(*types.Named); ok && n.Obj().Pkg() != nil && u.variant[n.Obj().Pkg()] {
		return true
	}
	it, ok := t.Underlying().(*types.Interface)
	if !ok {
		return false
	}
	for i := 0; i < it.NumEmbeddeds(); i++ {
		if u.variantIface(it.EmbeddedType(i), seen) {
			return true
		}
	}
	for i := 0; i < it.NumMethods(); i++ {
		if u.mentionsVariant(it.Method(i).Type(), map[types.Type]bool{}) {
			return true
		}
	}
	return false
}

// methodsMentionVariant: a method of t or *t has a signature that names a
// type of a variant package, so t can implement other interfaces in a build
// with other tags.
func (u *Universe) methodsMentionVariant(t types.Type) bool {
	if len(u.variant) == 0 {
		return false
	}
	if _, ok := t.Underlying().(*types.Interface); ok {
		return false
	}
	for _, x := range []types.Type{t, types.NewPointer(t)} {
		ms := u.ms.MethodSet(x)
		for i := 0; i < ms.Len(); i++ {
			if u.mentionsVariant(ms.At(i).Obj().Type(), map[types.Type]bool{}) {
				return true
			}
		}
	}
	return false
}

// mentionsVariant: type t names a type of a variant package (through type
// arguments, elements, fields and signatures). A method whose signature
// does can match other methods in a build with other tags.
func (u *Universe) mentionsVariant(t types.Type, seen map[types.Type]bool) bool {
	if t == nil || seen[t] {
		return false
	}
	seen[t] = true
	switch x := t.(type) {
	case *types.Alias:
		if x.Obj().Pkg() != nil && u.variant[x.Obj().Pkg()] {
			return true
		}
		return u.mentionsVariant(types.Unalias(x), seen)
	case *types.Named:
		if x.Obj().Pkg() != nil && u.variant[x.Obj().Pkg()] {
			return true
		}
		for i := 0; i < x.TypeArgs().Len(); i++ {
			if u.mentionsVariant(x.TypeArgs().At(i), seen) {
				return true
			}
		}
		return false // its own structure is fixed by its own package
	case *types.Pointer:
		return u.mentionsVariant(x.Elem(), seen)
	case *types.Slice:
		return u.mentionsVariant(x.Elem(), seen)
	case *types.Array:
		return u.mentionsVariant(x.Elem(), seen)
	case *types.Chan:
		return u.mentionsVariant(x.Elem(), seen)
	case *types.Map:
		return u.mentionsVariant(x.Key(), seen) || u.mentionsVariant(x.Elem(), seen)
	case *types.Struct:
		for i := 0; i < x.NumFields(); i++ {
			if u.mentionsVariant(x.Field(i).Type(), seen) {
				return true
			}
		}
	case *types.Signature:
		for _, tup := range []*types.Tuple{x.Params(), x.Results()} {
			for i := 0; i < tup.Len(); i++ {
				if u.mentionsVariant(tup.At(i).Type(), seen) {
					return true
				}
			}
		}
	case *types.Interface:
		for i := 0; i < x.NumMethods(); i++ {
			if u.mentionsVariant(x.Method(i).Type(), seen) {
				return true
			}
		}
	}
	return false
}

func covers(have, want []string) bool {
	set := map[string]bool{}
	for _, n := range have {
		set[n] = true
	}
	for _, n := range want {
		if !set[n] {
			return false
		}
	}
	return true
}

// Closed: the interface call cc in caller (whose code is in package at),
// with these targets, can run no function outside the targets. An empty
// target list is closed when no concrete type of the program implements the
// interface. A call in a generic body, or through a method or receiver type
// built from a type parameter, is not closed: its interface is not one type.
func (u *Universe) Closed(cc *ssa.CallCommon, caller *ssa.Function, at *types.Package, targets []*ssa.Function) bool {
	req := u.reach(cc, caller, at)
	if req == nil {
		return false
	}
	have := map[*types.Func]bool{}
	for _, t := range targets {
		if fn, ok := t.Object().(*types.Func); ok {
			have[fn.Origin()] = true
		}
	}
	for fn := range req {
		if !have[fn] {
			return false
		}
	}
	return true
}

// reach is every method that the interface call cc in caller (whose code is
// in package at) can run, under the conditions of Closed; nil when that set
// is not known.
func (u *Universe) reach(cc *ssa.CallCommon, caller *ssa.Function, at *types.Package) map[*types.Func]bool {
	if u == nil || cc == nil || !cc.IsInvoke() || !u.pkgs[at] {
		return nil
	}
	m := cc.Method
	if hasTypeParam(m.Type()) || hasTypeParam(cc.Value.Type()) || genericBody(caller) {
		return nil
	}
	if u.variantIface(cc.Value.Type(), map[types.Type]bool{}) {
		return nil
	}
	if iface, ok := cc.Value.Type().Underlying().(*types.Interface); ok {
		for _, o := range u.unsafeIfaces {
			if types.Identical(o, iface) {
				return nil
			}
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.required(m)
}

// Methods is every method that the interface call cc in caller (whose code is
// in package at) can run, under the conditions of Closed; nil when that set
// is not known.
func (u *Universe) Methods(cc *ssa.CallCommon, caller *ssa.Function, at *types.Package) map[*types.Func]bool {
	return u.reach(cc, caller, at)
}

// NotOnlyStubs tells why the interface call cc in caller (whose code is in
// package at) can run a method that is not a stub; "" when every method it
// can run is known, under the conditions of Closed, and each one is a stub
// (stub gives "" for a generated gRPC client method, else its reason). ""
// also when no type of the program implements the interface. For a method
// that is not a stub it gives the reason of stub and the first such method
// in name order.
func (u *Universe) NotOnlyStubs(cc *ssa.CallCommon, caller *ssa.Function, at *types.Package, stub func(*types.Func) string) (string, *types.Func) {
	req := u.reach(cc, caller, at)
	if req == nil {
		return "the methods the call can run are not known", nil
	}
	fns := make([]*types.Func, 0, len(req))
	for fn := range req {
		fns = append(fns, fn)
	}
	sort.Slice(fns, func(i, j int) bool { return fns[i].FullName() < fns[j].FullName() })
	for _, fn := range fns {
		if why := stub(fn); why != "" {
			if u.Unused(fn) {
				continue // no value of its receiver type can exist
			}
			return why, fn
		}
	}
	return "", nil
}

// OnlyLiveStubs tells why the interface call cc in caller (whose code is in
// package at) is not a call that runs only generated client stubs; "" when
// NotOnlyStubs gives "" and at least one method that the call can run is a
// stub of a type the program can make (not Unused).
func (u *Universe) OnlyLiveStubs(cc *ssa.CallCommon, caller *ssa.Function, at *types.Package, stub func(*types.Func) string) (string, *types.Func) {
	if why, m := u.NotOnlyStubs(cc, caller, at, stub); why != "" {
		return why, m
	}
	for fn := range u.reach(cc, caller, at) {
		if stub(fn) == "" && !u.Unused(fn) {
			return "", nil
		}
	}
	return "no stub of a type the program can make", nil
}

// unusedFiles holds what Unused reads from the whole program, built on its
// first call.
type unusedFiles struct {
	fset *token.FileSet
	// file is the package and syntax of each file of the program
	file map[*token.File]unusedFile
	// usedOut are the files with an object that another file uses
	usedOut map[*token.File]bool
	// targets are the symbols that //go:linkname directives name; linkFiles
	// are the files with any //go:linkname directive
	targets   []string
	linkFiles map[*token.File]bool
	// asmDirs are the directories with an assembly file that the load
	// leaves out by a tag; asm is the text of every assembly file of the
	// program outside the standard library
	asmDirs    map[string]bool
	asm        []string
	asmUnknown bool
	// tagged are the package paths that a tagged-out file imports, and the
	// directories of the tagged-out files
	taggedImports, taggedDirs map[string]bool
	known                     map[*token.File]bool
	cache                     map[*token.File]bool
}

type unusedFile struct {
	pkg *packages.Package
	ast *ast.File
}

// Unused: method fn is declared on a type whose values the program cannot
// make, so a call through an interface never runs it. Its receiver's type
// T is declared in a file F of the program, and:
//   - no object that F declares (a type, function, variable, constant,
//     method or field) is used (types.Info.Uses) in another file of the
//     program: a value of T, or of a type that holds T, needs a name of F
//     outside F, and the code of F runs only when something outside calls
//     into it;
//   - F has no init function, and each package-level variable of F is
//     blank with no call (a conversion is no call) in its value: those run
//     without a call into F;
//   - F has no //export directive (cgo code can call it), its package has
//     no assembly file, and no //go:linkname directive of the program names
//     its package;
//   - no file that the load leaves out by a tag, but that a build with
//     other tags would have, is in F's directory or imports F's package.
//
// A mock that only tests build is such a type: tests are not the program.
func (u *Universe) Unused(fn *types.Func) bool {
	sig, ok := fn.Type().(*types.Signature)
	if !ok || sig.Recv() == nil {
		return false
	}
	t := sig.Recv().Type()
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	named, ok := types.Unalias(t).(*types.Named)
	if !ok || named.Obj().Pkg() == nil {
		return false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.unused == nil {
		u.unused = u.scanUnused()
	}
	x := u.unused
	tf := x.fset.File(named.Obj().Pos())
	if tf == nil {
		return false
	}
	if x.known[tf] {
		return x.cache[tf]
	}
	x.known[tf] = true
	v := x.closed(tf)
	x.cache[tf] = v
	return v
}

func (x *unusedFiles) closed(tf *token.File) bool {
	uf, ok := x.file[tf]
	if !ok || x.usedOut[tf] {
		return false
	}
	p, f := uf.pkg, uf.ast
	// the package's directory (a cgo file's syntax has a build-cache name)
	dir := filepath.Dir(tf.Name())
	if len(p.GoFiles) > 0 {
		dir = filepath.Dir(p.GoFiles[0])
	}
	if x.linkFiles[tf] || x.asmUnknown || x.taggedImports[p.PkgPath] || x.taggedDirs[dir] || x.asmDirs[dir] {
		return false
	}
	for _, t := range x.targets {
		// the linker names the symbols of a main package main.<name>
		if lt := linkTarget(t); strings.HasPrefix(lt, p.PkgPath+".") || p.Name == "main" && strings.HasPrefix(lt, "main.") {
			return false
		}
	}
	// assembly names a symbol of another package as <path>·<name>, with
	// the slashes of the path written as U+2215
	asmName := strings.ReplaceAll(p.PkgPath, "/", "\u2215") + "\u00b7"
	for _, a := range x.asm {
		if strings.Contains(a, asmName) {
			return false
		}
	}
	// cgo (C code can call into the package): the load type-checks the
	// files that cgo writes, not the source files
	src := map[string]bool{}
	for _, g := range p.GoFiles {
		src[g] = true
	}
	for _, c := range p.CompiledGoFiles {
		if !src[c] {
			return false
		}
	}
	for _, o := range p.OtherFiles {
		if strings.HasSuffix(o, ".s") || strings.HasSuffix(o, ".S") {
			return false
		}
	}
	for _, g := range f.Comments {
		for _, c := range g.List {
			if strings.HasPrefix(c.Text, "//export ") {
				return false
			}
		}
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil && d.Name.Name == "init" {
				return false
			}
			if d.Recv != nil && !ownReceiver(d, p.TypesInfo, x.fset, tf) {
				return false // a method of another file's type: dispatch on its values can run it
			}
		case *ast.GenDecl:
			if d.Tok != token.VAR {
				continue
			}
			for _, s := range d.Specs {
				vs := s.(*ast.ValueSpec)
				for _, n := range vs.Names {
					if n.Name != "_" {
						return false
					}
				}
				for _, v := range vs.Values {
					if hasCall(v, p.TypesInfo) {
						return false
					}
				}
			}
		}
	}
	return true
}

// linkTarget is the symbol that a //go:linkname target names, with the
// linker's escapes of the import path (%xx) undone.
func linkTarget(t string) string {
	var b strings.Builder
	for i := 0; i < len(t); i++ {
		if t[i] == '%' && i+2 < len(t) {
			if v, err := strconv.ParseUint(t[i+1:i+3], 16, 8); err == nil {
				b.WriteByte(byte(v))
				i += 2
				continue
			}
		}
		b.WriteByte(t[i])
	}
	return b.String()
}

// ownReceiver: the receiver base type of method declaration d is declared
// in file tf.
func ownReceiver(d *ast.FuncDecl, info *types.Info, fset *token.FileSet, tf *token.File) bool {
	fn, ok := info.Defs[d.Name].(*types.Func)
	if !ok {
		return false
	}
	sig, ok := fn.Type().(*types.Signature)
	if !ok || sig.Recv() == nil {
		return false
	}
	t := sig.Recv().Type()
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	named, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return false
	}
	return fset.File(named.Origin().Obj().Pos()) == tf
}

// hasCall: expression e has a call that is not a conversion.
func hasCall(e ast.Expr, info *types.Info) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok || found {
			return !found
		}
		if tv, ok := info.Types[c.Fun]; !ok || !tv.IsType() {
			found = true
		}
		return !found
	})
	return found
}

func (u *Universe) scanUnused() *unusedFiles {
	x := &unusedFiles{
		file: map[*token.File]unusedFile{}, usedOut: map[*token.File]bool{}, linkFiles: map[*token.File]bool{},
		asmDirs:       map[string]bool{},
		taggedImports: map[string]bool{}, taggedDirs: map[string]bool{},
		known: map[*token.File]bool{}, cache: map[*token.File]bool{},
	}
	for _, p := range u.all {
		if x.fset == nil {
			x.fset = p.Fset
		}
		for _, f := range p.Syntax {
			tf := p.Fset.File(f.Pos())
			if tf != nil {
				x.file[tf] = unusedFile{p, f}
			}
			for _, g := range f.Comments {
				for _, c := range g.List {
					if rest, ok := strings.CutPrefix(c.Text, "//go:linkname "); ok {
						x.linkFiles[tf] = true
						if fields := strings.Fields(rest); len(fields) >= 2 {
							x.targets = append(x.targets, fields[1])
						}
					}
				}
			}
		}
	}
	for _, p := range u.all {
		if p.TypesInfo == nil {
			continue
		}
		for id, obj := range p.TypesInfo.Uses {
			if obj == nil || !obj.Pos().IsValid() || obj.Pkg() == nil {
				continue
			}
			decl := p.Fset.File(obj.Pos())
			if decl != nil && decl != p.Fset.File(id.Pos()) {
				x.usedOut[decl] = true
			}
		}
	}
	isAsm := func(f string) bool { return strings.HasSuffix(f, ".s") || strings.HasSuffix(f, ".S") }
	for _, p := range u.all {
		for _, f := range p.IgnoredFiles {
			if isAsm(f) {
				x.asmDirs[filepath.Dir(f)] = true
			}
		}
		if p.Module == nil {
			continue // the standard library names no package of the program
		}
		for _, f := range p.OtherFiles {
			if isAsm(f) {
				b, err := os.ReadFile(f)
				if err != nil {
					x.asmUnknown = true // its text is not known: it can name any package
				}
				x.asm = append(x.asm, string(b))
			}
		}
	}
	fset := token.NewFileSet()
	for _, f := range u.tagFiles {
		x.taggedDirs[filepath.Dir(f)] = true
		af, err := parser.ParseFile(fset, f, nil, parser.ParseComments)
		if err != nil {
			// its imports and directives are not known: it can import
			// or link to any package
			for _, p := range u.all {
				x.taggedImports[p.PkgPath] = true
			}
			continue
		}
		for _, im := range af.Imports {
			if path, err := strconv.Unquote(im.Path.Value); err == nil {
				x.taggedImports[path] = true
			}
		}
		for _, g := range af.Comments {
			for _, c := range g.List {
				if rest, ok := strings.CutPrefix(c.Text, "//go:linkname "); ok {
					if fields := strings.Fields(rest); len(fields) >= 2 {
						x.targets = append(x.targets, fields[1])
					}
				}
			}
		}
	}
	return x
}

// genericBody: fn is, or is inside, a generic function that is not an
// instance.
func genericBody(fn *ssa.Function) bool {
	for ; fn != nil; fn = fn.Parent() {
		if fn.TypeParams().Len() > 0 && len(fn.TypeArgs()) == 0 {
			return true
		}
	}
	return false
}

func isUnsafePointer(t types.Type) bool {
	if t == nil {
		return false
	}
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Kind() == types.UnsafePointer
}

// unsafeScan finds, in every package of the program, the conversions
// between unsafe.Pointer and another type, either way, and keeps the
// interface types that the other type holds (unsafeIfaces). A conversion in
// a generic body to or from a type built from a type parameter of a
// function or type outside the standard library adds the interfaces of the
// type arguments of its instances, followed through generic callers to the
// types the program spells out; when that is not possible, or the
// repository's own code calls reflect.NewAt, it gives the reason no call is
// closed. A dependency's call
// of reflect.NewAt with a type that reflect.TypeOf or reflect.TypeFor names
// adds the interfaces of that type; with any other type it is taken to give
// the type of the memory (as protobuf's message reflection does).
func (u *Universe) unsafeScan(all []*packages.Package) string {
	generic := map[types.Object]bool{} // functions and types with a generic unsafe conversion
	for _, p := range all {
		info := p.TypesInfo
		std := p.Module == nil
		own := p.Module != nil && p.Module.Main
		for _, f := range p.Syntax {
			why := ""
			ast.Inspect(f, func(n ast.Node) bool {
				if n == nil {
					return false
				}
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if fn, ok := typeutil.Callee(info, call).(*types.Func); ok && !std && fn.Pkg() != nil && fn.Pkg().Path() == "reflect" && fn.Name() == "NewAt" && len(call.Args) == 2 {
					switch t := staticReflectType(info, call.Args[0]); {
					case own:
						why = "the program calls reflect.NewAt in " + p.PkgPath
					case t != nil:
						u.unsafeIfaces = append(u.unsafeIfaces, ifacesIn(t)...)
					}
				}
				if len(call.Args) != 1 {
					return true
				}
				tv, ok := info.Types[call.Fun]
				if !ok || !tv.IsType() {
					return true
				}
				from := info.TypeOf(call.Args[0])
				var other types.Type
				switch {
				case isUnsafePointer(from) && !isUnsafePointer(tv.Type):
					other = tv.Type
				case isUnsafePointer(tv.Type) && !isUnsafePointer(from):
					other = from
				default:
					return true
				}
				u.unsafeIfaces = append(u.unsafeIfaces, ifacesIn(other)...)
				if hasTypeParam(other) && !std {
					for _, o := range genericAround(p, call.Pos()) {
						generic[o] = true
					}
				}
				return true
			})
			if why != "" {
				return why
			}
		}
	}
	// The type arguments of an instance of such a function or type are the
	// types its conversion works on. A type argument built from a type
	// parameter makes the generic function or type around the instance one
	// more such declaration, so its instances are followed in turn, until
	// every type argument is a type the program spells out.
	for changed := len(generic) > 0; changed; {
		changed = false
		for _, p := range all {
			info := p.TypesInfo
			for id, inst := range info.Instances {
				obj := info.Uses[id]
				if obj == nil {
					obj = info.Defs[id]
				}
				if fn, ok := obj.(*types.Func); ok {
					obj = fn.Origin()
				}
				if obj == nil || !generic[obj] {
					continue
				}
				for i := 0; i < inst.TypeArgs.Len(); i++ {
					a := inst.TypeArgs.At(i)
					if !hasTypeParam(a) {
						u.unsafeIfaces = append(u.unsafeIfaces, ifacesIn(a)...)
						continue
					}
					around := genericAround(p, id.Pos())
					if len(around) == 0 {
						return "a generic conversion from unsafe.Pointer in " + obj.Pkg().Path() + "." + obj.Name() +
							" is instantiated at " + p.Fset.Position(id.Pos()).String() + " with a type parameter outside a generic declaration"
					}
					for _, o := range around {
						if !generic[o] {
							generic[o] = true
							changed = true
						}
					}
				}
			}
		}
	}
	return ""
}

// genericAround gives the generic declarations of package p around position
// pos: the function or method (with its receiver's type), or the type
// declaration, that declares type parameters.
func genericAround(p *packages.Package, pos token.Pos) []types.Object {
	for _, f := range p.Syntax {
		if pos < f.Pos() || pos >= f.End() {
			continue
		}
		for _, d := range f.Decls {
			if pos < d.Pos() || pos >= d.End() {
				continue
			}
			var out []types.Object
			switch x := d.(type) {
			case *ast.FuncDecl:
				if obj := p.TypesInfo.Defs[x.Name]; obj != nil {
					out = append(out, obj)
				}
				if x.Recv != nil && len(x.Recv.List) == 1 {
					if named := recvNamed(p.TypesInfo.TypeOf(x.Recv.List[0].Type)); named != nil {
						out = append(out, named.Origin().Obj())
					}
				}
			case *ast.GenDecl:
				for _, spec := range x.Specs {
					if ts, ok := spec.(*ast.TypeSpec); ok && ts.TypeParams != nil && pos >= ts.Pos() && pos < ts.End() {
						if obj := p.TypesInfo.Defs[ts.Name]; obj != nil {
							out = append(out, obj)
						}
					}
				}
			}
			return out
		}
	}
	return nil
}

// staticReflectType is the type that a reflect.Type expression names when
// it is reflect.TypeOf(e) or reflect.TypeFor[T](), followed by any number of
// .Elem() calls, or nil.
func staticReflectType(info *types.Info, e ast.Expr) types.Type {
	elems := 0
	for {
		call, ok := ast.Unparen(e).(*ast.CallExpr)
		if !ok {
			return nil
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Elem" && len(call.Args) == 0 {
			if tv, ok := info.Types[sel.X]; ok && isReflectType(tv.Type) {
				elems++
				e = sel.X
				continue
			}
		}
		fn, ok := typeutil.Callee(info, call).(*types.Func)
		if !ok || fn.Pkg() == nil || fn.Pkg().Path() != "reflect" {
			return nil
		}
		var t types.Type
		switch fn.Name() {
		case "TypeOf":
			if len(call.Args) != 1 {
				return nil
			}
			t = info.TypeOf(call.Args[0])
		case "TypeFor":
			if inst, ok := info.Instances[calleeIdent(call.Fun)]; ok && inst.TypeArgs.Len() == 1 {
				t = inst.TypeArgs.At(0)
			}
		}
		for ; t != nil && elems > 0; elems-- {
			switch x := t.Underlying().(type) {
			case *types.Pointer:
				t = x.Elem()
			case *types.Slice:
				t = x.Elem()
			case *types.Array:
				t = x.Elem()
			case *types.Map:
				t = x.Elem()
			case *types.Chan:
				t = x.Elem()
			default:
				return nil
			}
		}
		return t
	}
}

func isReflectType(t types.Type) bool {
	n, ok := types.Unalias(t).(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == "reflect" && n.Obj().Name() == "Type"
}

// calleeIdent is the identifier that names a called function, through a
// package selector and explicit type arguments.
func calleeIdent(e ast.Expr) *ast.Ident {
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		return x
	case *ast.SelectorExpr:
		return x.Sel
	case *ast.IndexExpr:
		return calleeIdent(x.X)
	case *ast.IndexListExpr:
		return calleeIdent(x.X)
	}
	return nil
}

// recvNamed is the named type of a receiver type (through a pointer).
func recvNamed(t types.Type) *types.Named {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	n, _ := types.Unalias(t).(*types.Named)
	return n
}

// ifacesIn lists the interface types that a value of type t holds in its
// memory or can hand out: t itself, and through pointers, arrays, slices,
// struct fields, maps, channels and function parameters and results. A type
// parameter is not looked into.
func ifacesIn(t types.Type) []*types.Interface {
	var out []*types.Interface
	seen := map[types.Type]bool{}
	var walk func(t types.Type)
	walk = func(t types.Type) {
		if t == nil || seen[t] {
			return
		}
		seen[t] = true
		if _, ok := t.(*types.TypeParam); ok {
			return
		}
		switch x := t.Underlying().(type) {
		case *types.Interface:
			out = append(out, x)
		case *types.Pointer:
			walk(x.Elem())
		case *types.Array:
			walk(x.Elem())
		case *types.Slice:
			walk(x.Elem())
		case *types.Chan:
			walk(x.Elem())
		case *types.Map:
			walk(x.Key())
			walk(x.Elem())
		case *types.Struct:
			for i := 0; i < x.NumFields(); i++ {
				walk(x.Field(i).Type())
			}
		case *types.Signature:
			for _, tup := range []*types.Tuple{x.Params(), x.Results()} {
				for i := 0; i < tup.Len(); i++ {
					walk(tup.At(i).Type())
				}
			}
		}
	}
	walk(t)
	return out
}

// ownMains walks a module root of the repository (nested modules
// included; not testdata, vendor, node_modules or .git: the go command
// builds a main package in a directory whose name starts with "." or "_"
// when its path is given) for main packages that the load does not have. A main package with
// Go or cgo files that is not loaded gives the reason no call is closed; one
// that only tags bring in is looked at as tagged files are (see tagged).
// A nested module that is not loaded and that separateModule finds apart
// from the repository's modules is left out and given back; work is the
// go.work that the load uses ("" for none).
func ownMains(tc tagCtx, root, work string, roots, paths, loaded map[string]bool, byPath map[string]*types.Package, gains map[*types.TypeName][]string) ([]string, []string, []string, string) {
	why := ""
	var methods, separate, mainFiles []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || why != "" {
			return nil
		}
		name := d.Name()
		if path != root && (name == "testdata" || name == "vendor" || name == "node_modules" || name == ".git") {
			return filepath.SkipDir
		}
		if path != root && !roots[realPath(path)] {
			if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil && separateModule(path, work, paths) == "" {
				separate = append(separate, realPath(path))
				return filepath.SkipDir
			}
		}
		if loaded[realPath(path)] {
			return nil
		}
		bp, err := build.Default.ImportDir(path, 0)
		var noGo *build.NoGoError
		if err != nil && !errors.As(err, &noGo) {
			return nil
		}
		if bp == nil {
			return nil
		}
		if len(bp.GoFiles)+len(bp.CgoFiles) > 0 {
			if bp.Name == "main" {
				why = "the main package in " + path + " is not in scope"
			}
			return nil
		}
		var files []string
		for _, f := range bp.IgnoredGoFiles {
			if !strings.HasSuffix(f, "_test.go") && packageName(filepath.Join(path, f)) == "main" {
				files = append(files, filepath.Join(path, f))
			}
		}
		m, _, w := tc.tagged(files, nil, byPath, gains)
		methods = append(methods, m...)
		mainFiles = append(mainFiles, files...)
		why = w
		return nil
	})
	return methods, separate, mainFiles, why
}

// separateModule says why the module at dir (a nested module of the
// repository that the load does not have) can be part of a program with
// the repository's code, or "" when it cannot: then its binaries do not
// hold a type of the repository's modules (paths), and no value of theirs
// reaches a call of this code. It can when a go.mod under dir names one of
// paths (a require or replace) or replaces a module by a local directory,
// when a go.mod is before go 1.17 (whose go.mod does not list the modules
// that it reaches through others), or when a Go file under dir (any build
// tag) imports a package of paths (see importsOwn). A go.work joins
// modules with no require line: the module is not apart when a go.work is
// under dir, or when the go.work that the go command finds from dir
// (upward) is not work, the one of the load (whose use list is checked
// apart, see workspace).
func separateModule(dir, work string, paths map[string]bool) string {
	for d := filepath.Dir(realPath(dir)); ; d = filepath.Dir(d) {
		w := filepath.Join(d, "go.work")
		if _, err := os.Stat(w); err == nil {
			if work == "" || realPath(w) != realPath(work) {
				return "the go.work " + w + " is in effect in " + dir
			}
			break
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	why := ""
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			why = path + " cannot be read"
			return filepath.SkipAll
		}
		if d.IsDir() {
			if name := d.Name(); path != dir && (name == "testdata" || name == "vendor" || name == "node_modules" || name == ".git") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == "go.work" {
			why = "the go.work " + path + " can join other modules to it"
			return filepath.SkipAll
		}
		if d.Name() != "go.mod" {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			why = path + " cannot be read"
			return filepath.SkipAll
		}
		minor := -1
		for _, line := range strings.Split(string(src), "\n") {
			if i := strings.Index(line, "//"); i >= 0 {
				line = line[:i]
			}
			f := strings.Fields(line)
			if len(f) == 2 && f[0] == "go" {
				if _, m, ok := strings.Cut(f[1], "."); ok {
					m, _, _ = strings.Cut(m, ".")
					if n, err := strconv.Atoi(m); err == nil && strings.HasPrefix(f[1], "1.") {
						minor = n
					}
				}
			}
			if i := indexOf(f, "=>"); i >= 0 && i+1 < len(f) {
				if t := f[i+1]; strings.HasPrefix(t, "./") || strings.HasPrefix(t, "../") || filepath.IsAbs(t) || t == "." || t == ".." {
					why = path + " replaces a module by the directory " + t
					return filepath.SkipAll
				}
			}
		}
		if minor < 17 {
			why = path + " is before go 1.17"
			return filepath.SkipAll
		}
		return nil
	})
	if why != "" {
		return why
	}
	return importsOwn(dir, paths)
}

// indexOf gives the index of s in f, or -1.
func indexOf(f []string, s string) int {
	for i, x := range f {
		if x == s {
			return i
		}
	}
	return -1
}

// ownTags adds to tags every build tag that a non-test Go file under module
// root root (nested modules included; not testdata, vendor, node_modules or
// .git) uses in its build constraint.
func ownTags(root string, tags map[string]bool) {
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && (name == "testdata" || name == "vendor" || name == "node_modules" || name == ".git") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		for _, l := range constraintLines(path) {
			if expr, err := constraint.Parse(l); err == nil {
				expr.Eval(func(tag string) bool { tags[tag] = true; return false })
			}
		}
		return nil
	})
}

// constraintLines are the build constraint lines of file f that go/build
// reads: its //go:build line, or its +build lines when there is none.
func constraintLines(f string) []string {
	af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ParseComments|parser.PackageClauseOnly)
	if err != nil {
		return nil
	}
	var goBuild, plus []string
	for _, cg := range af.Comments {
		if cg.Pos() >= af.Package {
			break
		}
		for _, c := range cg.List {
			switch {
			case constraint.IsGoBuild(c.Text):
				goBuild = append(goBuild, c.Text)
			case constraint.IsPlusBuild(c.Text):
				plus = append(plus, c.Text)
			}
		}
	}
	if len(goBuild) == 0 {
		return plus
	}
	return goBuild
}

// packageName is the package clause of file f, or "".
func packageName(f string) string {
	af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.PackageClauseOnly)
	if err != nil {
		return ""
	}
	return af.Name.Name
}

// siblings: another module of the version-control tree that holds repoDir
// (up to the directory with .git), nested ones under the repository's own
// module roots included, names one of the repository's module paths in its
// go.mod, so its main packages can import this code. Without a .git directory at or above
// repoDir nothing is looked at.
func siblings(repoDir string, roots, paths map[string]bool) string {
	top := ""
	for dir := realPath(repoDir); ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			top = dir
			break
		}
		if filepath.Dir(dir) == dir {
			return ""
		}
	}
	why := ""
	_ = filepath.WalkDir(top, func(path string, d fs.DirEntry, err error) error {
		if err != nil || why != "" {
			return nil
		}
		if d.IsDir() {
			// a module can sit in a directory whose name starts with "." or
			// "_": only version-control and package-manager trees are left
			if name := d.Name(); path != top && (name == ".git" || name == "vendor" || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != "go.mod" {
			return nil
		}
		if roots[realPath(filepath.Dir(path))] {
			return nil // a module root of the repository itself
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		for _, f := range strings.Fields(string(src)) {
			if paths[strings.Trim(f, `"`)] {
				why = "the module " + filepath.Dir(path) + " uses " + strings.Trim(f, `"`)
				return nil
			}
		}
		return nil
	})
	return why
}

// goEnv gives the tag context of the go command for repoDir, or the reason
// no call is closed: its GOOS or GOARCH (go env -w settings included) is not
// the one that file selection here uses.
func goEnv(repoDir string) (tagCtx, string) {
	cmd := exec.Command("go", "env", "GOOS", "GOARCH", "GOVERSION")
	cmd.Dir = repoDir
	out, err := cmd.Output()
	if err != nil {
		return tagCtx{}, "go env failed: " + err.Error()
	}
	got := strings.Fields(string(out))
	if len(got) != 3 || got[0] != build.Default.GOOS || got[1] != build.Default.GOARCH {
		return tagCtx{}, "go env gives " + strings.Join(got, " ") + ", file selection uses " + build.Default.GOOS + "/" + build.Default.GOARCH
	}
	tc := tagCtx{minor: -1}
	if v, ok := strings.CutPrefix(got[2], "go1."); ok {
		n := 0
		for _, c := range v {
			if c < '0' || c > '9' {
				break
			}
			n = n*10 + int(c-'0')
		}
		tc.minor = n
	}
	return tc, ""
}

// goWork is the go.work file in effect for repoDir, or "".
func goWork(repoDir string) string {
	switch w := os.Getenv("GOWORK"); w {
	case "off":
		return ""
	case "":
	default:
		return w
	}
	for dir := realPath(repoDir); ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			return filepath.Join(dir, "go.work")
		}
		if filepath.Dir(dir) == dir {
			return ""
		}
	}
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// tagCtx is the build configuration of the load as far as it decides
// build tags: the operating system, the architecture and the compiler of
// build.Default, and the Go release of the go command (minor; -1 when not
// known).
type tagCtx struct {
	minor int
	off   map[string]bool // tags that the binaries are not built with
	// maybe are the custom tags that the binaries can be built with: those
	// that files of the repository's own modules use, and those that the
	// operator names; any other custom tag is off
	maybe map[string]bool
}

// tagValue gives the value of a build tag that the build configuration of
// the load decides (an operating system, an architecture, the compiler, a
// Go release not newer than the load's; the race, msan, asan, purego and
// boringcrypto tags are off), and false for any other tag (cgo, a newer Go
// release, a custom tag).
func (tc tagCtx) tagValue(tag string) (value, known bool) {
	ctx := build.Default
	switch tag {
	case "gc":
		return ctx.Compiler == "gc", true
	case "gccgo":
		return ctx.Compiler == "gccgo", true
	case "unix":
		return unixOS[ctx.GOOS], true
	case "race", "msan", "asan", "purego", "boringcrypto", "ignore":
		return false, true
	}
	if tc.off[tag] {
		return false, true
	}
	// a feature level of an architecture (amd64.v3, arm64.v8.2, 386.sse2):
	// false on another architecture, and on the load's one not known (the
	// binaries' GOAMD64 and similar settings are not known)
	if arch, level, ok := strings.Cut(tag, "."); ok && featureLevel[arch] != nil && featureLevel[arch].MatchString(level) {
		return false, arch != ctx.GOARCH
	}
	if tag != "cgo" && !strings.HasPrefix(tag, "go1.") && !strings.HasPrefix(tag, "goexperiment.") && !knownOS[tag] && !knownArch[tag] && tc.maybe != nil && !tc.maybe[tag] {
		return false, true
	}
	if v, ok := strings.CutPrefix(tag, "go1."); ok && tc.minor >= 0 {
		n := 0
		for _, c := range v {
			if c < '0' || c > '9' {
				return false, false
			}
			n = n*10 + int(c-'0')
		}
		if n <= tc.minor {
			return true, true
		}
		return false, false
	}
	if knownOS[tag] {
		return tag == ctx.GOOS || tag == "unix" || ctx.GOOS == "android" && tag == "linux" || ctx.GOOS == "ios" && tag == "darwin" || ctx.GOOS == "illumos" && tag == "solaris", true
	}
	if knownArch[tag] {
		return tag == ctx.GOARCH, true
	}
	return false, false
}

var unixOS = setOf("aix android darwin dragonfly freebsd hurd illumos ios linux netbsd openbsd solaris")

// buildable: some setting of the tags that the load does not decide makes
// the constraint true.
func (tc tagCtx) buildable(expr constraint.Expr) bool {
	var custom []string
	seen := map[string]bool{}
	expr.Eval(func(tag string) bool {
		if _, known := tc.tagValue(tag); !known && !seen[tag] {
			seen[tag] = true
			custom = append(custom, tag)
		}
		return false
	})
	if len(custom) > 16 {
		return true
	}
	for bits := 0; bits < 1<<len(custom); bits++ {
		set := map[string]bool{}
		for i, t := range custom {
			set[t] = bits&(1<<i) != 0
		}
		if expr.Eval(func(tag string) bool {
			if v, known := tc.tagValue(tag); known {
				return v
			}
			return set[tag]
		}) {
			return true
		}
	}
	return false
}

var knownOS = setOf("aix android darwin dragonfly freebsd hurd illumos ios js linux nacl netbsd openbsd plan9 solaris wasip1 windows zos")

// featureLevel matches, per architecture, the feature levels that the go
// command sets as build tags <GOARCH>.<level> (GOAMD64, GOARM, GOARM64,
// GO386, GOMIPS, GOMIPS64, GOPPC64, GORISCV64, GOWASM). Another dotted tag
// is a custom tag.
var featureLevel = map[string]*regexp.Regexp{
	"amd64":    regexp.MustCompile(`^v[1-4]$`),
	"arm":      regexp.MustCompile(`^[5-7]$`),
	"arm64":    regexp.MustCompile(`^v(8|9)\.[0-9]$`),
	"386":      regexp.MustCompile(`^(sse2|softfloat)$`),
	"mips":     regexp.MustCompile(`^(hardfloat|softfloat)$`),
	"mipsle":   regexp.MustCompile(`^(hardfloat|softfloat)$`),
	"mips64":   regexp.MustCompile(`^(hardfloat|softfloat)$`),
	"mips64le": regexp.MustCompile(`^(hardfloat|softfloat)$`),
	"ppc64":    regexp.MustCompile(`^power[0-9]+$`),
	"ppc64le":  regexp.MustCompile(`^power[0-9]+$`),
	"riscv64":  regexp.MustCompile(`^rva[0-9]+u64$`),
	"wasm":     regexp.MustCompile(`^(satconv|signext)$`),
}

var knownArch = setOf("386 amd64 amd64p32 arm armbe arm64 arm64be loong64 mips mipsle mips64 mips64le mips64p32 mips64p32le ppc ppc64 ppc64le riscv riscv64 s390 s390x sparc sparc64 wasm")

func setOf(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// tagged looks at files of package pkg (nil for a package the program does
// not have) that the load leaves out. A file that a build with other tags
// would have (see taggedOut) can add the methods it declares, the methods it
// promotes from embedded types, and the code of the packages it imports. It
// gives those method names and whether such a file declares a method or a
// type, or the reason no call is closed: a file that
// imports a package the program does not have (in byPath), that embeds a
// type it does not resolve, or that cannot be parsed.
func (tc tagCtx) tagged(files []string, pkg *types.Package, byPath map[string]*types.Package, gains map[*types.TypeName][]string) (methods []string, decls bool, why string) {
	for _, f := range files {
		if !tc.taggedOut(f) {
			continue
		}
		af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, false, "the build leaves out " + f + " by a tag, and it does not parse"
		}
		imported := map[string]*types.Package{}
		var dots []*types.Package
		for _, im := range af.Imports {
			path := strings.Trim(im.Path.Value, `"`)
			if path == "C" || path == "unsafe" {
				continue
			}
			ip, ok := byPath[path]
			if !ok {
				return nil, false, "the build leaves out " + f + " by a tag, and it imports " + path + ", which the program does not have"
			}
			name := ip.Name()
			if im.Name != nil {
				name = im.Name.Name
			}
			if name == "." {
				dots = append(dots, ip)
				continue
			}
			imported[name] = ip
		}
		embedded := func(e ast.Expr) {
			names, ok := embeddedNames(e, pkg, imported, dots, gains)
			if !ok {
				why = "the build leaves out " + f + " by a tag, and it embeds a type that is not resolved"
			}
			methods = append(methods, names...)
		}
		ast.Inspect(af, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.FuncDecl:
				if x.Recv != nil {
					methods = append(methods, x.Name.Name)
					decls = true
				}
			case *ast.TypeSpec:
				// a type that this file declares, or declares again in
				// place of the load's one: an alias or a defined type has
				// the methods of the type it names (and its embedded ones)
				decls = true
				switch ast.Unparen(x.Type).(type) {
				case *ast.Ident, *ast.SelectorExpr, *ast.StarExpr, *ast.IndexExpr, *ast.IndexListExpr:
					embedded(x.Type)
				}
			case *ast.StructType:
				for _, fld := range x.Fields.List {
					if len(fld.Names) == 0 {
						embedded(fld.Type)
					}
				}
			case *ast.InterfaceType:
				for _, fld := range x.Methods.List {
					for _, nm := range fld.Names {
						methods = append(methods, nm.Name)
					}
					if len(fld.Names) == 0 {
						embedded(fld.Type)
					}
				}
			}
			return why == ""
		})
		if why != "" {
			return nil, false, why
		}
	}
	return methods, decls, ""
}

// embeddedNames gives the method names that embedding type expression e
// promotes, or false when e does not name a type of pkg, of an imported
// package (dots: imported with ".") or of the universe scope. The names
// include those that left-out files give the type or a type it embeds
// (gains). A name that pkg does not have is a type
// of the left-out files themselves: its methods and embedded types are
// looked at there.
func embeddedNames(e ast.Expr, pkg *types.Package, imported map[string]*types.Package, dots []*types.Package, gains map[*types.TypeName][]string) ([]string, bool) {
	for {
		switch x := e.(type) {
		case *ast.StarExpr:
			e = x.X
			continue
		case *ast.ParenExpr:
			e = x.X
			continue
		case *ast.IndexExpr:
			e = x.X
			continue
		case *ast.IndexListExpr:
			e = x.X
			continue
		case *ast.BinaryExpr, *ast.UnaryExpr:
			return nil, true // a type set term in a constraint: no methods
		}
		break
	}
	var obj types.Object
	switch x := e.(type) {
	case *ast.Ident:
		if pkg != nil {
			obj = pkg.Scope().Lookup(x.Name)
		}
		for _, d := range dots {
			if obj == nil {
				obj = d.Scope().Lookup(x.Name)
			}
		}
		if obj == nil {
			obj = types.Universe.Lookup(x.Name)
		}
		if obj == nil {
			return nil, true
		}
	case *ast.SelectorExpr:
		id, ok := x.X.(*ast.Ident)
		if !ok || imported[id.Name] == nil {
			return nil, false
		}
		obj = imported[id.Name].Scope().Lookup(x.Sel.Name)
	}
	tn, ok := obj.(*types.TypeName)
	if !ok {
		return nil, false
	}
	var out []string
	for _, t := range []types.Type{tn.Type(), types.NewPointer(tn.Type())} {
		ms := types.NewMethodSet(t)
		for i := 0; i < ms.Len(); i++ {
			out = append(out, ms.At(i).Obj().Name())
		}
	}
	// and what other left-out files give it or the types it embeds
	out = append(out, embedsGaining(tn.Type(), gains, map[types.Type]bool{})...)
	return out, true
}

// taggedOut: a build with other tags than the load's (the load's
// operating system and architecture kept) would have file f. A file named
// for another operating system or architecture (name_GOOS.go, name_GOARCH.go)
// never is; a test file never is; a file that cannot be read or parsed may
// be.
func (tc tagCtx) taggedOut(f string) bool {
	if !strings.HasSuffix(f, ".go") || strings.HasSuffix(f, "_test.go") || !tc.nameMatches(filepath.Base(f)) {
		return false
	}
	for _, l := range constraintLines(f) {
		expr, err := constraint.Parse(l)
		if err != nil {
			return true
		}
		if !tc.buildable(expr) {
			return false
		}
	}
	return true
}

// droppable: some setting of the tags that the load does not decide leaves
// out file f, which the load has (a cgo file included).
func (tc tagCtx) droppable(f string) bool {
	if af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly); err == nil {
		for _, im := range af.Imports {
			if im.Path.Value == `"C"` {
				return true // cgo is not decided
			}
		}
	}
	for _, l := range constraintLines(f) {
		expr, err := constraint.Parse(l)
		if err != nil {
			return true
		}
		if tc.buildable(&constraint.NotExpr{X: expr}) {
			return true
		}
	}
	return false
}

// nameMatches: a file name's _GOOS / _GOARCH suffix, if any, fits the load.
func (tc tagCtx) nameMatches(name string) bool {
	name = strings.TrimSuffix(name, ".go")
	parts := strings.Split(name, "_")
	n := len(parts)
	if n >= 2 && knownOS[parts[n-2]] && knownArch[parts[n-1]] {
		v1, _ := tc.tagValue(parts[n-2])
		v2, _ := tc.tagValue(parts[n-1])
		return v1 && v2
	}
	if n >= 2 && (knownOS[parts[n-1]] || knownArch[parts[n-1]]) {
		v, _ := tc.tagValue(parts[n-1])
		return v
	}
	return true
}

// realPath is the absolute path of p with symbolic links resolved, or p.
func realPath(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		p = a
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p
}

// missingMains gives the directories of the main packages of the main
// module of pkgs (not under testdata, vendor, node_modules or .git, not in a
// nested module) that pkgs do not have, with Go or cgo files that the
// default build context selects. ownMains, which sees every module of the
// repository, refuses any that are still not loaded.
func missingMains(pkgs []*packages.Package) []string {
	loaded := map[string]bool{}
	root := ""
	for _, p := range pkgs {
		for _, f := range append(append([]string{}, p.GoFiles...), p.OtherFiles...) {
			loaded[realPath(filepath.Dir(f))] = true
		}
		if p.Module != nil && p.Module.Main && p.Module.Dir != "" && root == "" {
			root = realPath(p.Module.Dir)
		}
	}
	if root == "" {
		return nil
	}
	var out []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		name := d.Name()
		if path != root {
			if name == "testdata" || name == "vendor" || name == "node_modules" || name == ".git" {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
				return filepath.SkipDir
			}
		}
		if loaded[realPath(path)] {
			return nil
		}
		bp, err := build.Default.ImportDir(path, 0)
		if err == nil && bp.Name == "main" && len(bp.GoFiles)+len(bp.CgoFiles) > 0 {
			out = append(out, realPath(path))
		}
		return nil
	})
	return out
}

// workspace checks the go.work file w that the load used. The build is
// taken to use it too, as the go command does in its directory. A
// workspace whose directory is not a module root of the repository, or
// that uses a module outside that directory, can join other code to this
// code; one that uses a module the load does not have, whose Go files
// import one of the repository's modules, has main packages that use this
// code (a workspace module can import another without a require line).
// Each gives the reason no call is closed.
func workspace(w string, roots, paths map[string]bool) string {
	dir := realPath(filepath.Dir(w))
	if !roots[dir] {
		return "a go.work outside the repository's module roots is in effect (" + w + ")"
	}
	src, err := os.ReadFile(w)
	if err != nil {
		return "the go.work " + w + " cannot be read"
	}
	for _, u := range workUses(string(src)) {
		// as the go command reads it: an absolute path as it is, a
		// relative one from the go.work's directory
		p := filepath.FromSlash(u)
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		m := realPath(p)
		if fi, err := os.Stat(m); err != nil || !fi.IsDir() {
			return "the go.work " + w + " uses " + u + ", which cannot be read"
		}
		if rel, err := filepath.Rel(dir, m); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "the go.work " + w + " uses a module outside its directory (" + u + ")"
		}
		if roots[m] {
			continue
		}
		if why := importsOwn(m, paths); why != "" {
			return "the go.work " + w + " uses " + u + ", whose " + why
		}
	}
	return ""
}

// modulePaths gives the module paths that the go.mod files under root
// declare (not under testdata, vendor, node_modules or .git), or why they
// cannot be read.
func modulePaths(root string) (map[string]bool, string) {
	out := map[string]bool{}
	why := ""
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			why = path + " cannot be read"
			return filepath.SkipAll
		}
		if d.IsDir() {
			if name := d.Name(); path != root && (name == "testdata" || name == "vendor" || name == "node_modules" || name == ".git") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != "go.mod" {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			why = path + " cannot be read"
			return filepath.SkipAll
		}
		for _, line := range strings.Split(string(src), "\n") {
			if i := strings.Index(line, "//"); i >= 0 {
				line = line[:i]
			}
			if f := strings.Fields(line); len(f) == 2 && f[0] == "module" {
				out[strings.Trim(f[1], "`\"")] = true
				break
			}
		}
		return nil
	})
	return out, why
}

// workUses gives the paths of the use directives of a go.work file.
func workUses(src string) []string {
	var out []string
	block := false
	for _, line := range strings.Split(src, "\n") {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		f := strings.Fields(line)
		switch {
		case len(f) == 0:
		case block && f[0] == ")":
			block = false
		case block:
			out = append(out, strings.Trim(f[0], "`\""))
		case f[0] == "use" && len(f) >= 2 && f[1] == "(":
			block = true
		case f[0] == "use" && len(f) >= 2:
			out = append(out, strings.Trim(f[1], "`\""))
		}
	}
	return out
}

// importsOwn walks a module directory (not testdata, vendor, node_modules
// or .git) for a go.mod or a Go file that names one of paths, and says
// which. An import path belongs to the module with the longest path that
// it starts with, as the go command resolves it: a module of the walked
// directory whose path starts with one of paths
// (example.com/r/pkg/v2 under example.com/r) owns its own packages.
func importsOwn(root string, paths map[string]bool) string {
	inner, why := modulePaths(root)
	if why != "" {
		return why
	}
	own := func(p string) bool {
		best := ""
		for _, set := range []map[string]bool{paths, inner} {
			for q := range set {
				if (p == q || strings.HasPrefix(p, q+"/")) && len(q) > len(best) {
					best = q
				}
			}
		}
		return best != "" && paths[best] && !inner[best]
	}
	fset := token.NewFileSet()
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if why != "" {
			return filepath.SkipAll
		}
		if err != nil {
			why = path + " cannot be read"
			return filepath.SkipAll
		}
		if d.IsDir() {
			if name := d.Name(); path != root && (name == "testdata" || name == "vendor" || name == "node_modules" || name == ".git") {
				return filepath.SkipDir
			}
			return nil
		}
		switch {
		case d.Name() == "go.mod":
			src, err := os.ReadFile(path)
			if err != nil {
				why = path + " cannot be read"
				return filepath.SkipAll
			}
			for _, f := range strings.Fields(string(src)) {
				if paths[strings.Trim(f, `"`)] {
					why = "go.mod " + path + " names " + strings.Trim(f, `"`)
					return nil
				}
			}
		case strings.HasSuffix(d.Name(), ".go"):
			f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				why = "file " + path + " does not parse"
				return nil
			}
			for _, im := range f.Imports {
				if p := strings.Trim(im.Path.Value, `"`); own(p) {
					why = "file " + path + " imports " + p
					return nil
				}
			}
		}
		return nil
	})
	return why
}
