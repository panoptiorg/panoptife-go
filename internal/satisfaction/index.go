package satisfaction

import (
	"go/types"
	"sort"
)

// TypeRow / IfaceRow / Pair are the persisted satisfaction facts, each tagged
// with the declaring (for Pair: implementing) package for shard grouping.
type TypeRow struct {
	Pkg  string
	Key  string
	Msfp []byte
}

type IfaceRow struct {
	Pkg string
	Key string
	Ifp []byte
}

type Pair struct {
	Pkg         string // implementing type's package (shard key)
	TypeKey     string
	IfaceKey    string
	PointerOnly bool
}

// Index is the materialized relation over the in-scope package set.
//
// Scope note: types AND interfaces are enumerated from in-scope package
// scopes only. Cross-package satisfaction between two in-scope packages (the
// common case) is covered; interfaces declared in dep packages
// (generated pb, stdlib) are NOT — a delta consumer must widen this or
// conservatively invalidate on dep changes (dep changes bump go.sum, which is
// already in the store key, so correctness is unaffected).
type Index struct {
	Types  []TypeRow
	Ifaces []IfaceRow
	Pairs  []Pair
}

// Build enumerates named types/interfaces declared in pkgs and computes
// fingerprints + satisfaction pairs. Candidate pruning: an interface is only
// checked against types that have its (arbitrary) first method's Id in their
// pointer method set — the reverse-index idea .
func Build(pkgs []*types.Package) *Index {
	idx := &Index{}
	sorted := append([]*types.Package(nil), pkgs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path() < sorted[j].Path() })

	type namedType struct {
		named *types.Named
		key   string
		pkg   string
	}
	var concretes []namedType
	var ifaces []struct {
		iface *types.Interface
		named *types.Named
		key   string
		pkg   string
	}
	for _, p := range sorted {
		scope := p.Scope()
		for _, name := range scope.Names() { // Names() is sorted
			tn, ok := scope.Lookup(name).(*types.TypeName)
			if !ok || tn.IsAlias() {
				continue
			}
			named, ok := tn.Type().(*types.Named)
			if !ok {
				continue
			}
			if iface, ok := named.Underlying().(*types.Interface); ok {
				if iface.NumMethods() == 0 {
					continue // interface{} matches everything; useless fact
				}
				idx.Ifaces = append(idx.Ifaces, IfaceRow{Pkg: p.Path(), Key: TypeKey(named), Ifp: Ifp(iface)})
				ifaces = append(ifaces, struct {
					iface *types.Interface
					named *types.Named
					key   string
					pkg   string
				}{iface, named, TypeKey(named), p.Path()})
				continue
			}
			ms := types.NewMethodSet(types.NewPointer(named))
			if ms.Len() == 0 {
				continue // no methods: can never satisfy a non-empty interface
			}
			concretes = append(concretes, namedType{named, TypeKey(named), p.Path()})
			idx.Types = append(idx.Types, TypeRow{Pkg: p.Path(), Key: TypeKey(named), Msfp: Msfp(named)})
		}
	}

	named := make([]*types.Named, len(concretes))
	for i, c := range concretes {
		named[i] = c.named
	}
	inames := make([]*types.Named, len(ifaces))
	for i, ir := range ifaces {
		inames[i] = ir.named
	}
	idx.Pairs = Match(named, inames)
	return idx
}

// Match is the satisfaction relation between the given concrete types and
// interfaces: a pair for each concrete type whose pointer method set
// implements the interface. PointerOnly says that the value method set does
// not. A type or interface that cannot take part (no methods, an interface as
// the concrete side) gives no pair. The result is
// sorted by type key, then interface key.
func Match(concretes, ifaces []*types.Named) []Pair {
	// methodID -> indices into cs whose pointer method set contains it
	var cs []*types.Named
	byMethod := map[string][]int{}
	for _, n := range concretes {
		if _, isIface := n.Underlying().(*types.Interface); isIface {
			continue
		}
		ms := types.NewMethodSet(types.NewPointer(n))
		if ms.Len() == 0 {
			continue
		}
		i := len(cs)
		cs = append(cs, n)
		for j := 0; j < ms.Len(); j++ {
			if f, ok := ms.At(j).Obj().(*types.Func); ok {
				byMethod[f.Id()] = append(byMethod[f.Id()], i)
			}
		}
	}
	var pairs []Pair
	for _, in := range ifaces {
		iface, ok := in.Underlying().(*types.Interface)
		if !ok || iface.NumMethods() == 0 {
			continue
		}
		for _, ci := range byMethod[iface.Method(0).Id()] {
			c := cs[ci]
			if !types.Implements(types.NewPointer(c), iface) {
				continue
			}
			pairs = append(pairs, Pair{
				Pkg: c.Obj().Pkg().Path(), TypeKey: TypeKey(c), IfaceKey: TypeKey(in),
				PointerOnly: !types.Implements(c, iface),
			})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		a, b := pairs[i], pairs[j]
		if a.TypeKey != b.TypeKey {
			return a.TypeKey < b.TypeKey
		}
		return a.IfaceKey < b.IfaceKey
	})
	return pairs
}
