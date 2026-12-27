package flowir

import (
	"go/token"
	"go/types"
	"sort"

	"golang.org/x/tools/go/ssa"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// callResult is the call and the result component that v reads, if v is a call
// result.
func callResult(v ssa.Value) (*ssa.Call, uint32) {
	switch x := v.(type) {
	case *ssa.Call:
		if _, tup := x.Type().(*types.Tuple); !tup {
			return x, 0
		}
	case *ssa.Extract:
		if c, ok := x.Tuple.(*ssa.Call); ok {
			return c, uint32(x.Index)
		}
	}
	return nil, 0
}

func isNilConst(v ssa.Value) bool {
	c, ok := v.(*ssa.Const)
	return ok && c.IsNil()
}

// condition reads the branch condition: a bool call result, or a comparison
// of an error call result with nil. It gives the outcome of each branch.
func (b *fb) condition(cond ssa.Value) (call *ssa.Call, res uint32, onTrue, onFalse fpb.Outcome, ok bool) {
	neg := false
	for {
		u, isU := cond.(*ssa.UnOp)
		if !isU || u.Op != token.NOT {
			break
		}
		neg = !neg
		cond = u.X
	}
	cond = b.seen(cond)
	onTrue, onFalse = fpb.Outcome_OUTCOME_TRUE, fpb.Outcome_OUTCOME_FALSE
	if c, r := callResult(cond); c != nil {
		if bt, isB := cond.Type().Underlying().(*types.Basic); !isB || bt.Info()&types.IsBoolean == 0 {
			return nil, 0, 0, 0, false
		}
		call, res = c, r
	} else if be, isB := cond.(*ssa.BinOp); isB && (be.Op == token.EQL || be.Op == token.NEQ) {
		var x ssa.Value
		switch {
		case isNilConst(be.Y):
			x = be.X
		case isNilConst(be.X):
			x = be.Y
		default:
			return nil, 0, 0, 0, false
		}
		x = b.seen(x)
		c, r := callResult(x)
		if c == nil || !types.Identical(x.Type(), errorType) {
			return nil, 0, 0, 0, false
		}
		call, res = c, r
		onTrue, onFalse = fpb.Outcome_OUTCOME_NOT_NIL, fpb.Outcome_OUTCOME_NIL
		if be.Op == token.EQL {
			onTrue, onFalse = onFalse, onTrue
		}
	} else {
		return nil, 0, 0, 0, false
	}
	if neg {
		onTrue, onFalse = onFalse, onTrue
	}
	return call, res, onTrue, onFalse, true
}

func domDepth(b *ssa.BasicBlock) int {
	d := 0
	for x := b.Idom(); x != nil; x = x.Idom() {
		d++
	}
	return d
}

// prepareGuards finds the branches whose condition is the outcome of a call.
// A branch that only that edge reaches is a region: there the call's
// arguments are read as guarded copies.
func (b *fb) prepareGuards(order []*ssa.BasicBlock) {
	for _, blk := range order {
		if len(blk.Instrs) == 0 {
			continue
		}
		iff, ok := blk.Instrs[len(blk.Instrs)-1].(*ssa.If)
		if !ok || len(blk.Succs) != 2 || blk.Succs[0] == blk.Succs[1] {
			continue
		}
		call, res, onTrue, onFalse, ok := b.condition(iff.Cond)
		if !ok {
			continue
		}
		si, ok := b.siteIdx[call]
		if !ok {
			continue
		}
		cc := call.Common()
		var args []ssa.Value
		if cc.IsInvoke() {
			args = append(args, b.seen(cc.Value))
		}
		for _, a := range cc.Args {
			args = append(args, b.seen(a))
		}
		for j, out := range []fpb.Outcome{onTrue, onFalse} {
			head := blk.Succs[j]
			if len(head.Preds) != 1 {
				continue
			}
			g := &guardRegion{head: head, site: si, res: res, out: out, args: args, depth: domDepth(head)}
			for i, a := range args {
				u, ok := a.(*ssa.UnOp)
				if !ok || u.Op != token.MUL {
					continue
				}
				if fa, ok := u.X.(*ssa.FieldAddr); ok {
					g.fields = append(g.fields, fieldArg{base: fa.X, fld: fa.Field, arg: i, val: a})
				}
			}
			b.regions = append(b.regions, g)
		}
	}
	sort.SliceStable(b.regions, func(i, j int) bool { return b.regions[i].depth < b.regions[j].depth })
}

// sharedFieldLoad: a load of a field that a validator call took as an
// argument reads the validated value, if the object has not been written in
// between. It returns the guarded node, or none.
func (b *fb) sharedFieldLoad(fa *ssa.FieldAddr, base uint32, self ssa.Value) uint32 {
	if b.p.Checks {
		return none // the reader of the facts knows what each call can write
	}
	for gi, g := range b.regions {
		if !g.head.Dominates(b.blk) {
			continue
		}
		for _, f := range g.fields {
			if f.fld != fa.Field || f.base != fa.X || f.val == self {
				continue
			}
			prev, ok := b.loadBase[f.val]
			if !ok || prev != base {
				continue
			}
			if _, tracked := b.objs[allocOf(fa.X)]; !tracked && b.fieldStores[fieldStoreKey{fa.X, fa.Field}] > 0 {
				continue
			}
			return b.guard(b.val(f.val), gi, f.arg, f.val.Type())
		}
	}
	return none
}

func allocOf(v ssa.Value) *ssa.Alloc {
	al, _ := v.(*ssa.Alloc)
	return al
}
