package flowir

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"sort"
	"strings"

	"golang.org/x/tools/go/ssa"
)

// Constant key sets of maps. A map whose every key is made from constants,
// and that no code can reach except to read it or to add such a key, can
// only ever hold those keys. Then `_, ok := m[x]` with ok true says that x is
// one of them.
//
// The map is held by a place: a package variable, a local variable whose
// address is taken (a closure capture, for one), a local map value, or an
// unexported field of a struct type. Its key set is known when all of these
// hold:
//   - every store of the place stores a new map (make or a literal) or nil;
//   - every key that is added to such a map, or to a read of the place, is a
//     constant or is made from constants (see constDerived);
//   - such a map is only read: indexed, ranged over, given to len, delete or
//     clear; it is not stored anywhere else, passed to a call, converted,
//     returned, captured or merged with another value;
//   - the address of the place is used only to read and store it.
// A package variable is looked for in every function of its package, and
// when exported, in every function of each package that imports its package;
// an exported one is taken only in a main package or under an internal
// directory, where Go limits its importers to the tree that is built.
// A field is looked for in every function of the package of its struct type:
// it must be unexported (no other package and no reflection can write it),
// its struct type must not be generic or local to a function, and no value of
// a type with that struct as underlying type may be converted. The field is
// one place in every type with the same underlying struct, type parameters
// whose constraint allows that struct included, tags ignored (see
// fieldPlace.is). A package that imports unsafe, or declares a function
// whose body is in assembly, has no known field key sets. Unsafe
// code in another package that writes the field is not looked for. If a
// function looked at has source but no SSA body, and its source names the
// place, the key set is not known.
//
// When every key is a constant, the keys are the constants of an EQUALS
// test. When some key is only made from constants, the set is still closed
// but its texts are not listed: a MAP_KEYS test states that.

type keySet struct {
	keys    []*ssa.Const
	derived bool // some key is made from constants, not a constant itself
	known   bool
}

// constKeys gives the key set of map m: the constant keys (sorted), whether
// some key is only made from constants, and whether m can hold no other key.
func (p *Package) constKeys(m ssa.Value) (keys []*ssa.Const, derived, known bool) {
	ks := &keySet{known: true}
	switch x := m.(type) {
	case *ssa.MakeMap:
		ks.known = ks.mapUses(x, nil)
	case *ssa.UnOp:
		if x.Op != token.MUL {
			return nil, false, false
		}
		switch v := x.X.(type) {
		case *ssa.Global:
			return p.placeKeys(v, func(ks *keySet) bool { return ks.globalUses(v, p.packageFuncs) })
		case *ssa.Alloc:
			ks.known = ks.addrUses(v, func(a ssa.Value) bool { return a == ssa.Value(v) })
		case *ssa.FieldAddr:
			if f := mapField(v.X.Type(), v.Field); f != nil {
				return p.fieldKeys(f, v.Parent().Prog)
			}
			return nil, false, false
		default:
			return nil, false, false
		}
	case *ssa.Field:
		if f := mapField(x.X.Type(), x.Field); f != nil {
			return p.fieldKeys(f, x.Parent().Prog)
		}
		return nil, false, false
	default:
		return nil, false, false
	}
	if !ks.known {
		return nil, false, false
	}
	return ks.sorted(), ks.derived, true
}

// placeKeys is the key set of a package variable or field, worked out once.
func (p *Package) placeKeys(place any, check func(*keySet) bool) ([]*ssa.Const, bool, bool) {
	if ks, ok := p.mapKeys[place]; ok {
		return ks.keys, ks.derived, ks.known
	}
	ks := &keySet{known: true}
	ks.known = check(ks)
	if ks.known {
		ks.keys = ks.sorted()
	} else {
		ks.keys, ks.derived = nil, false
	}
	p.mapKeys[place] = ks
	return ks.keys, ks.derived, ks.known
}

// sorted is the constant keys without repeats, in a fixed order.
func (ks *keySet) sorted() []*ssa.Const {
	type ent struct {
		k string
		c *ssa.Const
	}
	seen := map[string]bool{}
	var es []ent
	for _, c := range ks.keys {
		k := c.Type().String() + "\x00" + constText(c)
		if !seen[k] {
			seen[k] = true
			es = append(es, ent{k, c})
		}
	}
	sort.Slice(es, func(i, j int) bool { return es[i].k < es[j].k })
	out := make([]*ssa.Const, len(es))
	for i, e := range es {
		out[i] = e.c
	}
	return out
}

// key takes one key written into the map: a constant, or a value made from
// constants. Any other key makes the set unknown.
func (ks *keySet) key(k ssa.Value) bool {
	if c, ok := k.(*ssa.Const); ok && c.Value != nil {
		ks.keys = append(ks.keys, c)
		return true
	}
	if constDerived(k, map[ssa.Value]bool{}) {
		ks.derived = true
		return true
	}
	return false
}

// mapUses: every use of map value v reads it or adds a key that ks takes. A
// store of v is allowed only to an address that store accepts (the place
// being checked).
func (ks *keySet) mapUses(v ssa.Value, store func(ssa.Value) bool) bool {
	refs := v.Referrers()
	if refs == nil {
		return false
	}
	for _, r := range *refs {
		switch x := r.(type) {
		case *ssa.Lookup:
			if x.X != v {
				return false
			}
		case *ssa.MapUpdate:
			if x.Map != v || x.Value == v || x.Key == v || !ks.key(x.Key) {
				return false
			}
		case *ssa.Range:
		case *ssa.DebugRef:
		case *ssa.Call:
			if !readingBuiltin(x.Common(), v) {
				return false
			}
		case *ssa.Store:
			if store == nil || x.Val != v || !store(x.Addr) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// readingBuiltin: the call is len, delete or clear with v as the map only.
func readingBuiltin(cc *ssa.CallCommon, v ssa.Value) bool {
	bi, ok := cc.Value.(*ssa.Builtin)
	if !ok || len(cc.Args) == 0 || cc.Args[0] != v {
		return false
	}
	switch bi.Name() {
	case "len", "delete", "clear":
	default:
		return false
	}
	for _, a := range cc.Args[1:] {
		if a == v {
			return false
		}
	}
	return true
}

// storedMap: a value stored into the place is nil or a new map whose uses
// are known.
func (ks *keySet) storedMap(val ssa.Value, store func(ssa.Value) bool) bool {
	switch x := val.(type) {
	case *ssa.Const:
		return x.IsNil()
	case *ssa.MakeMap:
		return ks.mapUses(x, store)
	}
	return false
}

// addrUse: one use of an address of the place: a read whose map value is
// only read, or a store of a new map.
func (ks *keySet) addrUse(in ssa.Instruction, addr ssa.Value, store func(ssa.Value) bool) bool {
	switch x := in.(type) {
	case *ssa.UnOp:
		return x.Op == token.MUL && x.X == addr && ks.mapUses(x, nil)
	case *ssa.Store:
		return x.Addr == addr && x.Val != addr && ks.storedMap(x.Val, store)
	case *ssa.DebugRef:
		return true
	}
	return false
}

// addrUses checks every use of address a.
func (ks *keySet) addrUses(a ssa.Value, store func(ssa.Value) bool) bool {
	refs := a.Referrers()
	if refs == nil {
		return false
	}
	for _, r := range *refs {
		if !ks.addrUse(r, a, store) {
			return false
		}
	}
	return true
}

// packageFuncs is functionsOf for one package, worked out once.
func (p *Package) packageFuncs(prog *ssa.Program, pkg *ssa.Package) []*ssa.Function {
	if fs, ok := p.pkgFuncs[pkg]; ok {
		return fs
	}
	fs := functionsOf(prog, map[*ssa.Package]bool{pkg: true})
	p.pkgFuncs[pkg] = fs
	return fs
}

type funcsOfPackage func(*ssa.Program, *ssa.Package) []*ssa.Function

// globalUses checks every use of g.
func (ks *keySet) globalUses(g *ssa.Global, one funcsOfPackage) bool {
	store := func(a ssa.Value) bool { return a == ssa.Value(g) }
	return eachUse(g, one, func(in ssa.Instruction) bool { return ks.addrUse(in, g, store) })
}

// eachUse asks ok about every instruction that names g, in every function that
// can name it. It is false when ok is false for one of them, and when a use can
// be out of sight.
func eachUse(g *ssa.Global, one funcsOfPackage, ok func(ssa.Instruction) bool) bool {
	if g.Pkg == nil || g.Pkg.Prog == nil {
		return false
	}
	prog := g.Pkg.Prog
	scan := map[*ssa.Package]bool{g.Pkg: true}
	if g.Object() == nil {
		return false
	}
	if g.Object().Exported() {
		// a package outside the build can import the package and write the
		// variable, unless Go limits who imports it: a main package, or a
		// package under an internal directory (importers in the same tree)
		if !boundedImporters(g.Pkg.Pkg) {
			return false
		}
		for _, pkg := range prog.AllPackages() {
			for _, imp := range pkg.Pkg.Imports() {
				if imp == g.Pkg.Pkg {
					scan[pkg] = true
				}
			}
		}
	}
	fns := one(prog, g.Pkg)
	if len(scan) > 1 {
		fns = functionsOf(prog, scan)
	}
	for _, fn := range fns {
		if fn.Blocks == nil {
			if noBodyMayName(fn, g.Name()) {
				return false
			}
			continue
		}
		for _, blk := range fn.Blocks {
			for _, in := range blk.Instrs {
				for _, op := range in.Operands(nil) {
					if op == nil || *op != g {
						continue
					}
					if !ok(in) {
						return false
					}
				}
			}
		}
	}
	return true
}

// boundedImporters: only a known part of the build can import pkg.
func boundedImporters(pkg *types.Package) bool {
	if pkg.Name() == "main" {
		return true
	}
	for _, el := range strings.Split(pkg.Path(), "/") {
		if el == "internal" {
			return true
		}
	}
	return false
}

// fieldPlace is an unexported map field of a non-generic named struct type.
type fieldPlace struct {
	named *types.Named
	index int
	v     *types.Var
}

// mapField is the field place of field i of the struct that t is or points
// to, when it can hold a known key set.
func mapField(t types.Type, i int) *fieldPlace {
	if p, ok := t.Underlying().(*types.Pointer); ok {
		t = p.Elem()
	}
	named, ok := types.Unalias(t).(*types.Named)
	if !ok || named.TypeParams().Len() > 0 || named.TypeArgs().Len() > 0 {
		return nil
	}
	// a type declared inside a function (perhaps a generic one) is not
	// looked for
	if obj := named.Obj(); obj.Pkg() == nil || obj.Parent() != obj.Pkg().Scope() {
		return nil
	}
	st, ok := named.Underlying().(*types.Struct)
	if !ok || i < 0 || i >= st.NumFields() {
		return nil
	}
	v := st.Field(i)
	if v.Exported() || v.Pkg() == nil {
		return nil
	}
	return &fieldPlace{named: named, index: i, v: v}
}

// is: the type t (or the type it points to) has f's underlying struct, tags
// ignored. The field is one place in every type with that struct: f's named
// type, its twins, and unnamed struct types with the same fields. Such types can only
// be written where the unexported field is visible, in the package of f,
// which is the package looked at; but a value moves between them without a
// conversion that this package shows (an assignment of an unnamed struct
// value, a conversion through an exported twin or alias, a generic
// conversion, a conversion that ignores tags), so they are not told apart.
func (f *fieldPlace) is(t types.Type) bool {
	if p, ok := t.Underlying().(*types.Pointer); ok {
		t = p.Elem()
	}
	if tp, ok := types.Unalias(t).(*types.TypeParam); ok {
		return allows(tp.Constraint(), f.named.Underlying(), 0)
	}
	return types.IdenticalIgnoreTags(t.Underlying(), f.named.Underlying())
}

// allows: a type parameter with this constraint can be instantiated with a
// type whose underlying type is st. A constraint whose form is not read here
// counts as allowing it.
func allows(constraint types.Type, st types.Type, depth int) bool {
	iface, ok := constraint.Underlying().(*types.Interface)
	if !ok || depth > 8 {
		return true
	}
	if iface.NumEmbeddeds() == 0 {
		return true // no type terms: any type
	}
	for i := 0; i < iface.NumEmbeddeds(); i++ {
		switch e := iface.EmbeddedType(i).(type) {
		case *types.Union:
			found := false
			for j := 0; j < e.Len(); j++ {
				if termAllows(e.Term(j).Type(), st, depth) {
					found = true
				}
			}
			if !found {
				return false // every term set must allow it
			}
		default:
			if !termAllows(e, st, depth) {
				return false
			}
		}
	}
	return true
}

func termAllows(t, st types.Type, depth int) bool {
	if _, ok := t.Underlying().(*types.Interface); ok {
		return allows(t, st, depth+1)
	}
	return types.IdenticalIgnoreTags(t.Underlying(), st)
}

// fieldKeys is the key set of map field f, worked out once: of f alone, or,
// with MapFieldGroups, of the group of fields that share a map with f.
func (p *Package) fieldKeys(f *fieldPlace, prog *ssa.Program) ([]*ssa.Const, bool, bool) {
	if p.MapFieldGroups {
		return p.groupKeys(f, prog)
	}
	return p.placeKeys(p.place(f), func(ks *keySet) bool {
		return ks.fieldUses(f, prog, p.packageFuncs, func(a ssa.Value) bool {
			fa, ok := a.(*ssa.FieldAddr)
			return ok && fa.Field == f.index && f.is(fa.X.Type())
		})
	})
}

// groupKeys is the key set of a group of map fields: f, and every field that
// a new map stored into a field of the group is also stored into, again and
// again until no field is added. All fields of a group can hold the same map,
// so a key added through any of them is in the map that each of them reads:
// the key set of each field is the one set of every key added through any
// field of the group or to any map stored into one. Each field of the group
// is checked as a single field is (fieldUses), except that a new map may also
// be stored into another map field of a named struct type, which then joins
// the group. If one field fails, no field of the group has a known key set.
func (p *Package) groupKeys(f *fieldPlace, prog *ssa.Program) ([]*ssa.Const, bool, bool) {
	if ks, ok := p.mapKeys[p.place(f)]; ok {
		return ks.keys, ks.derived, ks.known
	}
	ks := &keySet{known: true}
	group := map[mapFieldKey]bool{p.place(f): true}
	order := []mapFieldKey{p.place(f)}
	queue := []*fieldPlace{f}
	store := func(a ssa.Value) bool {
		fa, ok := a.(*ssa.FieldAddr)
		if !ok {
			return false
		}
		g := mapField(fa.X.Type(), fa.Field)
		if g == nil {
			return false
		}
		if k := p.place(g); !group[k] {
			group[k] = true
			order = append(order, k)
			queue = append(queue, g)
		}
		return true
	}
	for len(queue) > 0 && ks.known {
		g := queue[0]
		queue = queue[1:]
		if _, done := p.mapKeys[p.place(g)]; done {
			// a field already worked out in another group: that set does not
			// include this group's keys
			ks.known = false
			break
		}
		ks.known = ks.fieldUses(g, prog, p.packageFuncs, store)
	}
	if ks.known {
		ks.keys = ks.sorted()
	} else {
		ks.keys, ks.derived = nil, false
	}
	for _, k := range order {
		p.mapKeys[k] = ks
	}
	return ks.keys, ks.derived, ks.known
}

// mapFieldKey names a map field place: a representative of the underlying
// struct (the first identical struct seen, see place) and the field index,
// the same for every type with that struct.
type mapFieldKey struct {
	rep   *types.Struct
	index int
}

// place is the key of f: struct types are told apart by
// types.IdenticalIgnoreTags (a conversion ignores tags),
// not by how they print (a field type written as an alias prints by its
// alias name).
func (p *Package) place(f *fieldPlace) mapFieldKey {
	st := f.named.Underlying().(*types.Struct)
	for _, r := range p.structReps {
		if types.IdenticalIgnoreTags(r, st) {
			return mapFieldKey{rep: r, index: f.index}
		}
	}
	p.structReps = append(p.structReps, st)
	return mapFieldKey{rep: st, index: f.index}
}

// fieldUses checks every read, write and address of the field in the
// package of its struct type, and that no value of the type is converted.
// store says which addresses a new map stored into the field may also be
// stored into.
func (ks *keySet) fieldUses(f *fieldPlace, prog *ssa.Program, one funcsOfPackage, store func(ssa.Value) bool) bool {
	if prog == nil {
		return false
	}
	pkg := prog.Package(f.v.Pkg())
	if pkg == nil || importsUnsafe(f.v.Pkg()) {
		return false
	}
	for _, fn := range one(prog, pkg) {
		if fn.Blocks == nil {
			if noBodyMayName(fn, f.v.Name()) {
				return false
			}
			continue
		}
		for _, blk := range fn.Blocks {
			for _, in := range blk.Instrs {
				switch x := in.(type) {
				case *ssa.FieldAddr:
					if x.Field == f.index && f.is(x.X.Type()) && !ks.addrUses(x, store) {
						return false
					}
				case *ssa.Field:
					if x.Field == f.index && f.is(x.X.Type()) && !ks.mapUses(x, nil) {
						return false
					}
				case *ssa.ChangeType:
					if f.is(x.X.Type()) || f.is(x.Type()) {
						return false
					}
				case *ssa.Convert:
					if f.is(x.X.Type()) || f.is(x.Type()) {
						return false
					}
				}
			}
		}
	}
	return true
}

// constDerived: v is computed only from constants, through conversions,
// arithmetic, string concatenation, and pure standard calls whose arguments
// are made from constants. A parameter, a read of memory, a global variable
// and any other call are not.
func constDerived(v ssa.Value, seen map[ssa.Value]bool) bool {
	if seen[v] {
		return false
	}
	seen[v] = true
	switch x := v.(type) {
	case *ssa.Const:
		return x.Value != nil
	case *ssa.Convert:
		return constDerived(x.X, seen)
	case *ssa.ChangeType:
		return constDerived(x.X, seen)
	case *ssa.MultiConvert:
		return constDerived(x.X, seen)
	case *ssa.MakeInterface:
		// fmt calls a String, Error or Format method of the value: a type
		// with methods can give any text
		return noMethods(x.X.Type()) && constDerived(x.X, seen)
	case *ssa.BinOp:
		return constDerived(x.X, seen) && constDerived(x.Y, seen)
	case *ssa.UnOp:
		switch x.Op {
		case token.SUB, token.XOR, token.NOT:
			return constDerived(x.X, seen)
		}
		return false
	case *ssa.Phi:
		for _, e := range x.Edges {
			if !constDerived(e, seen) {
				return false
			}
		}
		return len(x.Edges) > 0
	case *ssa.Call:
		return pureConstCall(x.Common(), seen)
	}
	return false
}

// noMethods: t is a basic type and neither t nor *t has methods.
func noMethods(t types.Type) bool {
	if _, ok := t.Underlying().(*types.Basic); !ok {
		return false
	}
	return types.NewMethodSet(t).Len() == 0 && types.NewMethodSet(types.NewPointer(t)).Len() == 0
}

// pureConstCall: a call of a pure standard function on values made from
// constants. A slice argument must be a slice literal made from constants.
func pureConstCall(cc *ssa.CallCommon, seen map[ssa.Value]bool) bool {
	callee := cc.StaticCallee()
	if callee == nil || cc.IsInvoke() || callee.Pkg == nil {
		return false
	}
	args := func(from int) bool {
		for _, a := range cc.Args[from:] {
			if !constDerived(a, seen) {
				return false
			}
		}
		return true
	}
	switch callee.Pkg.Pkg.Path() + "." + callee.Name() {
	case "strconv.Itoa", "strconv.FormatInt", "strconv.FormatUint", "strconv.FormatBool", "strconv.Quote",
		"strings.ToLower", "strings.ToUpper", "strings.TrimSpace":
		return args(0)
	case "strings.Join":
		return len(cc.Args) == 2 && constSlice(cc.Args[0], seen) && constDerived(cc.Args[1], seen)
	case "fmt.Sprint":
		return len(cc.Args) == 1 && constSlice(cc.Args[0], seen)
	case "fmt.Sprintf":
		c, ok := cc.Args[0].(*ssa.Const)
		return len(cc.Args) == 2 && ok && c.Value != nil && c.Value.Kind() == constant.String && constSlice(cc.Args[1], seen)
	}
	return false
}

// constSlice: v is a slice literal (or a variadic argument list) whose every
// element is made from constants, or nil.
func constSlice(v ssa.Value, seen map[ssa.Value]bool) bool {
	if c, ok := v.(*ssa.Const); ok && c.IsNil() {
		return true
	}
	sl, ok := v.(*ssa.Slice)
	if !ok {
		return false
	}
	arr, ok := sl.X.(*ssa.Alloc)
	if !ok {
		return false
	}
	refs := arr.Referrers()
	if refs == nil {
		return false
	}
	for _, r := range *refs {
		switch x := r.(type) {
		case *ssa.Slice:
			if x != sl {
				return false
			}
		case *ssa.IndexAddr:
			ir := x.Referrers()
			if ir == nil {
				return false
			}
			for _, w := range *ir {
				st, ok := w.(*ssa.Store)
				if !ok || st.Addr != x || !constDerived(st.Val, seen) {
					return false
				}
			}
		case *ssa.DebugRef:
		default:
			return false
		}
	}
	// the slice itself is only given to this call
	if srefs := sl.Referrers(); srefs == nil || len(*srefs) != 1 {
		return false
	}
	return true
}

// functionsOf lists the functions of the packages in scan: the package
// members, the methods of their types, the closures inside them, and every
// function of those packages that one of them refers to (the bodies of init
// functions, instances of generic functions).
func functionsOf(prog *ssa.Program, scan map[*ssa.Package]bool) []*ssa.Function {
	var out []*ssa.Function
	seen := map[*ssa.Function]bool{}
	var add func(*ssa.Function)
	add = func(f *ssa.Function) {
		if f == nil || seen[f] {
			return
		}
		seen[f] = true
		out = append(out, f)
		for _, a := range f.AnonFuncs {
			add(a)
		}
	}
	var pkgs []*ssa.Package
	for pkg := range scan {
		pkgs = append(pkgs, pkg)
	}
	sort.Slice(pkgs, func(i, j int) bool { return pkgs[i].Pkg.Path() < pkgs[j].Pkg.Path() })
	for _, pkg := range pkgs {
		names := make([]string, 0, len(pkg.Members))
		for n := range pkg.Members {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			switch m := pkg.Members[n].(type) {
			case *ssa.Function:
				add(m)
			case *ssa.Type:
				named, ok := m.Type().(*types.Named)
				if !ok {
					continue
				}
				for i := 0; i < named.NumMethods(); i++ {
					add(prog.FuncValue(named.Method(i)))
				}
			}
		}
	}
	inScan := func(f *ssa.Function) bool {
		if f.Pkg != nil && scan[f.Pkg] {
			return true
		}
		o := f.Origin()
		return o != nil && o.Pkg != nil && scan[o.Pkg]
	}
	for i := 0; i < len(out); i++ {
		for _, blk := range out[i].Blocks {
			for _, in := range blk.Instrs {
				for _, op := range in.Operands(nil) {
					if op == nil {
						continue
					}
					if f, ok := (*op).(*ssa.Function); ok && inScan(f) {
						add(f)
					}
				}
			}
		}
	}
	return out
}

// noBodyMayName: a function without an SSA body may use the place: its
// source names it, or it has no source (a package that is not built, or one
// read from export data: its package initializer is not seen).
func noBodyMayName(fn *ssa.Function, name string) bool {
	if fn.Syntax() == nil {
		return true
	}
	if d, ok := fn.Syntax().(*ast.FuncDecl); ok && d.Body == nil {
		return true // given in assembly: it may write any memory it is given
	}
	return namesIdent(fn.Syntax(), name)
}

// namesIdent: the source of a function names an identifier with this name.
func namesIdent(syntax ast.Node, name string) bool {
	if syntax == nil {
		return false
	}
	found := false
	ast.Inspect(syntax, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == name {
			found = true
		}
		return !found
	})
	return found
}

// importsUnsafe: the package can write memory past a field (unsafe.Pointer
// conversions, unsafe.Slice, unsafe.Add, ...).
func importsUnsafe(pkg *types.Package) bool {
	for _, imp := range pkg.Imports() {
		if imp.Path() == "unsafe" {
			return true
		}
	}
	return false
}
