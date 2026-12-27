package flowir

import (
	"go/constant"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/ssa"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// What the branches of a function tell (FACT_CHECKS). After
//
//	if err := check(id); err != nil { return err }
//
// the call check(id) had no error. The statement is on each way out of the
// block with the branch, so a reader can also join the ways of several
// checks, and it can tell what a caller knows when this function ends
// without an error.

// tellsEnding: the function has a result whose outcome a caller can test.
func (b *fb) tellsEnding() bool {
	if !b.p.Checks {
		return false
	}
	res := b.fn.Signature.Results()
	for i := 0; i < res.Len(); i++ {
		if t := res.At(i).Type(); isBool(t) || types.Identical(t, errorType) {
			return true
		}
	}
	return false
}

func isBool(t types.Type) bool {
	bt, ok := t.Underlying().(*types.Basic)
	return ok && bt.Info()&types.IsBoolean != 0
}

// stateWay: the steps run only when the function comes from the block p.
func (b *fb) stateWay(steps []*fpb.Step, p *ssa.BasicBlock) {
	no, ok := b.blockNo[p]
	if !ok || !b.p.Checks {
		return
	}
	for _, s := range steps {
		s.FromBlock = no + 1
	}
}

// joins: the value is a bool or an error that a block joins where ways meet.
// A branch can test it later:
//
//	valid := ok(a) && ok(b)
func joins(v ssa.Value) bool {
	phi, ok := v.(*ssa.Phi)
	return ok && (isBool(phi.Type()) || types.Identical(phi.Type(), errorType))
}

// stateJoined states how the values that the block blk joins get their
// outcomes.
func (b *fb) stateJoined(blk *ssa.BasicBlock, out *fpb.Block) {
	for _, in := range blk.Instrs {
		phi, ok := in.(*ssa.Phi)
		if !ok {
			return
		}
		if !joins(phi) {
			continue
		}
		for k, p := range blk.Preds {
			no, ok := b.blockNo[p]
			if !ok || !b.edgeRuns(p, blk) {
				continue
			}
			b.outcomes(phi.Edges[k], func(o fpb.Outcome, when []*fpb.Check) {
				out.Joined = append(out.Joined, &fpb.Joined{Value: b.val(phi), Outcome: o, OnlyWhen: when, From: no + 1})
			})
		}
	}
}

// stateChecks states what is true on each way out of the block blk, and how
// the function can end after it. ways: the place in out.Succs of the
// successors of blk that can run.
func (b *fb) stateChecks(blk *ssa.BasicBlock, out *fpb.Block, ways map[int]uint32) {
	if !b.p.Checks || len(blk.Instrs) == 0 {
		return
	}
	b.stateJoined(blk, out)
	switch last := blk.Instrs[len(blk.Instrs)-1].(type) {
	case *ssa.If:
		if blk.Succs[0] == blk.Succs[1] {
			return
		}
		for i := range blk.Succs {
			w, runs := ways[i]
			if c := b.truth(last.Cond, i == 0); runs && c != nil {
				c.Way = w
				out.Checks = append(out.Checks, c)
			}
		}
	case *ssa.Panic:
		out.Panics = true
	case *ssa.Return:
		for i, v := range last.Results {
			phi, ok := v.(*ssa.Phi)
			if !ok || phi.Block() != blk {
				b.ending(out, i, v, 0)
				continue
			}
			for k, p := range blk.Preds {
				if no, ok := b.blockNo[p]; ok && b.edgeRuns(p, blk) {
					b.ending(out, i, phi.Edges[k], no+1)
				}
			}
		}
	}
}

// truth is what the condition tells when it has the value val: how a call
// ended, or that a value is a constant. Nil when it tells nothing of this.
func (b *fb) truth(cond ssa.Value, val bool) *fpb.Check {
	for {
		u, ok := cond.(*ssa.UnOp)
		if !ok || u.Op != token.NOT {
			break
		}
		cond, val = u.X, !val
	}
	cond = b.seen(cond)
	if joins(cond) {
		return b.joinedIs(cond, val, fpb.Outcome_OUTCOME_TRUE, fpb.Outcome_OUTCOME_FALSE)
	}
	if call, res, onTrue, onFalse, ok := b.condition(cond); ok {
		si, isSite := b.siteIdx[call]
		if !isSite {
			return nil
		}
		if !val {
			onTrue = onFalse
		}
		return &fpb.Check{Site: si, Result: res, Outcome: onTrue}
	}
	if a := b.atom(cond, val); a != nil {
		return &fpb.Check{Value: b.val(a.subject)}
	}
	if be, ok := cond.(*ssa.BinOp); ok && (be.Op == token.EQL || be.Op == token.NEQ) {
		x, y := b.seen(be.X), b.seen(be.Y)
		if isNilConst(x) {
			x, y = y, x
		}
		isNil := val == (be.Op == token.EQL)
		switch {
		case !isNilConst(y) || isNilConst(x):
		case joins(x):
			return b.joinedIs(x, isNil, fpb.Outcome_OUTCOME_NIL, fpb.Outcome_OUTCOME_NOT_NIL)
		case isNil:
			return &fpb.Check{Value: b.val(x)}
		}
	}
	return nil
}

// joinedIs: the joined value v has the outcome yes when is is true, else no.
func (b *fb) joinedIs(v ssa.Value, is bool, yes, no fpb.Outcome) *fpb.Check {
	if !is {
		yes = no
	}
	return &fpb.Check{Value: b.val(v), Outcome: yes, Joined: true}
}

// ending states the outcomes that the result number i, the value v, can have
// when the function ends after the block of out. from: see Ending.from.
func (b *fb) ending(out *fpb.Block, i int, v ssa.Value, from uint32) {
	b.outcomes(v, func(o fpb.Outcome, when []*fpb.Check) {
		out.Endings = append(out.Endings, &fpb.Ending{Result: uint32(i), Outcome: o, OnlyWhen: when, From: from})
	})
}

// outcomes gives each outcome that the value v of type bool or error can
// have, with what is true then.
func (b *fb) outcomes(v ssa.Value, add func(fpb.Outcome, []*fpb.Check)) {
	v = b.seen(v)
	when := func(c *fpb.Check) []*fpb.Check {
		if c == nil {
			return nil
		}
		return []*fpb.Check{c}
	}
	switch {
	case isBool(v.Type()):
		c, isConst := v.(*ssa.Const)
		if !isConst || constant.BoolVal(c.Value) {
			add(fpb.Outcome_OUTCOME_TRUE, when(b.truth(v, true)))
		}
		if !isConst || !constant.BoolVal(c.Value) {
			add(fpb.Outcome_OUTCOME_FALSE, when(b.truth(v, false)))
		}
	case types.Identical(v.Type(), errorType):
		ended := func(o fpb.Outcome) []*fpb.Check {
			if joins(v) {
				return when(&fpb.Check{Value: b.val(v), Outcome: o, Joined: true})
			}
			call, res := callResult(v)
			if si, ok := b.siteIdx[call]; ok && call != nil {
				return when(&fpb.Check{Site: si, Result: res, Outcome: o})
			}
			return nil
		}
		if !b.neverNil(v) {
			add(fpb.Outcome_OUTCOME_NIL, ended(fpb.Outcome_OUTCOME_NIL))
		}
		if !isNilConst(v) {
			add(fpb.Outcome_OUTCOME_NOT_NIL, ended(fpb.Outcome_OUTCOME_NOT_NIL))
		}
	}
}

// neverNil: the error v holds a value for sure: the code puts one into it, or
// it is one of the errors that a package declares (var ErrEmpty = ...).
func (b *fb) neverNil(v ssa.Value) bool {
	switch x := v.(type) {
	case *ssa.MakeInterface:
		return true
	case *ssa.ChangeInterface:
		return b.neverNil(x.X)
	case *ssa.UnOp:
		g, global := x.X.(*ssa.Global)
		return global && x.Op == token.MUL && b.p.keepsError(g)
	}
	return false
}

// keepsError reports whether the package variable g holds an error for sure:
// the package gives it one value, where it declares it. No library declares an
// error that is nil, and its code can be unknown.
func (p *Package) keepsError(g *ssa.Global) bool {
	if known, ok := p.errors[g]; ok {
		return known
	}
	keeps, stores, code := true, 0, false
	start := g.Pkg.Func("init")
	for _, fn := range p.packageFuncs(g.Pkg.Prog, g.Pkg) {
		code = code || fn.Blocks != nil
		for _, blk := range fn.Blocks {
			for _, in := range blk.Instrs {
				if st, ok := in.(*ssa.Store); ok && st.Addr == g {
					stores++
					keeps = keeps && fn == start && !isNilConst(st.Val)
				}
			}
		}
	}
	p.errors[g] = !code || keeps && stores == 1
	return p.errors[g]
}
