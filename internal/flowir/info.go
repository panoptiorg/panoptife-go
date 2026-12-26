package flowir

import (
	"go/types"

	"golang.org/x/tools/go/ssa"

	pb "github.com/panoptiorg/panoptife-go/internal/cgfpb"
	"github.com/panoptiorg/panoptife-go/internal/flow"
	"github.com/panoptiorg/panoptife-go/internal/hash"
)

// FuncInfo is what the CGF says about a function: the facts that Flow IR
// repeats so that a reader needs no CGF to name a function or a call.
type FuncInfo struct {
	IID    []byte
	Symbol string // full name, as the CGF function record has it
	File   string // source file, relative to the repository root
	Line   uint32
	// Calls holds the callee facts of each CGF call site, by CGF site index.
	Calls map[uint32]SiteCallee
}

// SiteCallee is the callee side of one CGF call site.
type SiteCallee struct {
	// Name is the callee name of the site: the function, or the interface
	// method of an interface call.
	Name    string
	Targets []CallTarget
	// Closed: Targets are every function the call can reach (an interface
	// call only); an empty list then means it reaches none.
	Closed bool
	// One is the function that the call always runs, when the front end knows
	// it: also for a call of a package variable that only its initializer
	// writes.
	One *ssa.Function
	// Remote: the call goes to another service through a generated gRPC
	// client stub, and runs no other code of the program (flow.Result.Remote).
	Remote bool
}

// CallTarget is one callee that a CGF call site lists.
type CallTarget struct {
	IID    []byte
	Symbol string
	// Recv is the receiver type of the target function, when it has one.
	// It is as declared: a pointer receiver is a pointer type.
	Recv types.Type
	// Fn is the target function, when it is known.
	Fn *ssa.Function
}

// InfoOf reads the identity and the call targets of a function from its CGF
// record f and the callee resolution res that produced it.
func InfoOf(owner hash.Owner, f *pb.Function, res *flow.Result) FuncInfo {
	info := FuncInfo{IID: f.Id.GetIid(), Symbol: f.Fqn, Calls: map[uint32]SiteCallee{}}
	if sp := f.Span; sp != nil {
		info.File, info.Line = sp.File, uint32(sp.Line)
	}
	if f.Flow == nil {
		return info
	}
	for i, cs := range f.Flow.Callsites {
		sc := SiteCallee{Name: cs.CalleeFqn, Closed: res != nil && res.Closed[cs.Id], Remote: res != nil && res.Remote[cs.Id]}
		var callee flow.Callee
		if i < len(res.Callees) {
			callee = res.Callees[i]
			if callee.Kind != pb.CallSite_INVOKES_REMOTE {
				sc.One = callee.Static
			}
		}
		// The names of the targets are the target_fqns of the site when it
		// has them (one per iid); every other site lists one callee name.
		named := len(cs.TargetFqns) == len(cs.CalleeIids)
		iids := cs.CalleeIids
		if sc.Closed {
			// The call reaches the resolved targets only. The CGF has one
			// more entry, for the part that is not resolved.
			iids = iids[:len(callee.Targets)]
		}
		lib := res.Library[cs.Id]
		// The targets in the standard library stand after the resolved ones
		// and before the entry for the part that is not resolved.
		at := len(iids)
		if len(lib) > 0 {
			at = min(len(callee.Targets), len(iids))
		}
		for j, iid := range iids {
			if j == at {
				sc.Targets = append(sc.Targets, targetsOf(owner, lib)...)
			}
			t := CallTarget{IID: iid, Symbol: cs.CalleeFqn}
			if named {
				t.Symbol = cs.TargetFqns[j]
			}
			if fn := calleeFunc(callee, j); fn != nil {
				t.Fn = fn
				if r := fn.Signature.Recv(); r != nil {
					t.Recv = r.Type()
				}
			}
			sc.Targets = append(sc.Targets, t)
		}
		if at == len(iids) {
			sc.Targets = append(sc.Targets, targetsOf(owner, lib)...)
		}
		sc.Targets = append(sc.Targets, targetsOf(owner, res.Around[cs.Id])...)
		info.Calls[cs.Id] = sc
	}
	return info
}

// targetsOf states functions as targets.
func targetsOf(owner hash.Owner, fns []*ssa.Function) []CallTarget {
	out := make([]CallTarget, len(fns))
	for i, fn := range fns {
		out[i] = CallTarget{IID: owner.IID(fn), Symbol: hash.FQN(fn), Fn: fn}
		if r := fn.Signature.Recv(); r != nil {
			out[i].Recv = r.Type()
		}
	}
	return out
}

// calleeFunc is the function that the j-th callee iid of a site stands for: the
// static callee, or the j-th dispatch target. A site that calls a remote
// contract has no function, and neither has the entry that stands for the
// unresolved part of a dispatch.
func calleeFunc(c flow.Callee, j int) *ssa.Function {
	switch {
	case c.Kind == pb.CallSite_INVOKES_REMOTE && c.RemoteFullName != "":
		return nil
	case c.Static != nil:
		if j == 0 {
			return c.Static
		}
	case j < len(c.Targets):
		return c.Targets[j]
	}
	return nil
}
