package emit

import (
	"sort"

	"golang.org/x/tools/go/ssa"

	"github.com/panoptiorg/panoptife-go/internal/flow"
	"github.com/panoptiorg/panoptife-go/internal/hash"
)

// tiedDispatcher gives the functions that tie on hash.FuncLess one answer
// at each call: the union of the targets of the matching call in each of
// them. They have one FQN, one iid, one position and one printed body, but
// not always one set of targets: each method value of an interface method
// gets its own bound wrapper, and the call graph gives each wrapper the
// types that reach that method value. The output has one record per iid,
// so that record must cover all of them, and it must not depend on which of
// them the input lists first.
type tiedDispatcher struct {
	flow.Dispatcher
	// group is the tie group of each function in one (two or more)
	group map[*ssa.Function][]*ssa.Function
}

// tieDispatch wraps d for the tie groups of fns, which is sorted with
// hash.FuncLess; d itself when there is no such group.
func tieDispatch(d flow.Dispatcher, fns []*ssa.Function) flow.Dispatcher {
	if d == nil {
		return d
	}
	group := map[*ssa.Function][]*ssa.Function{}
	for i := 0; i < len(fns); {
		j := i + 1
		for j < len(fns) && !hash.FuncLess(fns[i], fns[j]) {
			j++
		}
		if j-i > 1 {
			g := fns[i:j:j]
			for _, fn := range g {
				group[fn] = g
			}
		}
		i = j
	}
	if len(group) == 0 {
		return d
	}
	return &tiedDispatcher{Dispatcher: d, group: group}
}

// calls lists the call instructions of fn in block and instruction order.
func calls(fn *ssa.Function) []ssa.CallInstruction {
	var out []ssa.CallInstruction
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if c, ok := in.(ssa.CallInstruction); ok {
				out = append(out, c)
			}
		}
	}
	return out
}

// peerSites is the call of each function of site's tie group that matches
// site (the same place in the same printed body); nil when site's function
// is in no group.
func (t *tiedDispatcher) peerSites(site ssa.CallInstruction) []ssa.CallInstruction {
	g := t.group[site.Parent()]
	if g == nil {
		return nil
	}
	k := -1
	for i, c := range calls(site.Parent()) {
		if c == site {
			k = i
			break
		}
	}
	if k < 0 {
		return nil
	}
	var out []ssa.CallInstruction
	for _, fn := range g {
		cs := calls(fn)
		if k >= len(cs) {
			return nil // not the same body: no union
		}
		out = append(out, cs[k])
	}
	return out
}

// TargetsAt is the union of the targets of the matching calls, ordered by
// hash.FuncLess; capped when one of them is. The confidence is the one the
// call graph gives a site with that many targets.
func (t *tiedDispatcher) TargetsAt(site ssa.CallInstruction) ([]*ssa.Function, float32, bool) {
	peers := t.peerSites(site)
	if peers == nil {
		return t.Dispatcher.TargetsAt(site)
	}
	seen := map[*ssa.Function]bool{}
	var union []*ssa.Function
	for _, c := range peers {
		ts, _, capped := t.Dispatcher.TargetsAt(c)
		if capped {
			return nil, 1.0, true
		}
		for _, f := range ts {
			if !seen[f] {
				seen[f] = true
				union = append(union, f)
			}
		}
	}
	sort.Slice(union, func(i, j int) bool { return hash.FuncLess(union[i], union[j]) })
	switch len(union) {
	case 0:
		return nil, 1.0, false
	case 1:
		return union, 1.0, false
	default:
		return union, 1.0 / float32(len(union)), false
	}
}

// LibraryTargetsAt is the union of the library targets of the matching calls.
func (t *tiedDispatcher) LibraryTargetsAt(site ssa.CallInstruction) []*ssa.Function {
	r, ok := t.Dispatcher.(libraryDispatcher)
	if !ok {
		return nil
	}
	peers := t.peerSites(site)
	if peers == nil {
		return r.LibraryTargetsAt(site)
	}
	seen := map[*ssa.Function]bool{}
	var union []*ssa.Function
	for _, c := range peers {
		for _, f := range r.LibraryTargetsAt(c) {
			if !seen[f] {
				seen[f] = true
				union = append(union, f)
			}
		}
	}
	sort.Slice(union, func(i, j int) bool { return hash.FuncLess(union[i], union[j]) })
	return union
}

// DepImplSite: a matching call got its targets from the declared
// implementations in the dependencies.
func (t *tiedDispatcher) DepImplSite(site ssa.CallInstruction) bool {
	r, ok := t.Dispatcher.(interface {
		DepImplSite(ssa.CallInstruction) bool
	})
	if !ok {
		return false
	}
	peers := t.peerSites(site)
	if peers == nil {
		return r.DepImplSite(site)
	}
	for _, c := range peers {
		if r.DepImplSite(c) {
			return true
		}
	}
	return false
}
