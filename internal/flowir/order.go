package flowir

import (
	"go/ast"
	"go/token"

	"golang.org/x/tools/go/ssa"
	"google.golang.org/protobuf/proto"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// stateBlock states the block blk, whose instructions are done: how many steps
// and sites it has, and which blocks can run next (FACT_ORDER). With it a
// reader can tell which of two writes of a place runs first. A function with
// one block needs no statement, but for how it ends (see stateChecks).
func (b *fb) stateBlock(blk *ssa.BasicBlock, order []*ssa.BasicBlock) {
	if !b.p.StepOrder || len(order) < 2 && !b.tellsEnding() {
		return
	}
	if b.blockNo == nil {
		b.blockNo = map[*ssa.BasicBlock]uint32{}
		for i, x := range order {
			b.blockNo[x] = uint32(i)
		}
	}
	out := &fpb.Block{Steps: uint32(len(b.out.Steps) - b.first)}
	for _, in := range blk.Instrs {
		if ci, ok := in.(ssa.CallInstruction); ok {
			if _, ok := b.siteIdx[ci]; ok {
				out.Sites++
				for _, m := range b.methodSites[ci] {
					out.Sites += m.sites()
				}
				out.Sites += uint32(len(b.throughs[ci]))
			}
		}
	}
	ways := map[int]uint32{} // the successors of blk, to their place in out.Succs
	for i, s := range blk.Succs {
		if no, ok := b.blockNo[s]; ok && b.edgeRuns(blk, s) {
			ways[i] = uint32(len(out.Succs))
			out.Succs = append(out.Succs, no)
		}
	}
	b.stateChecks(blk, out, ways)
	// after a recovered panic, which can come from each step of the block: it is
	// there two times
	if r := b.fn.Recover; r != nil && r != blk {
		if no, ok := b.blockNo[r]; ok {
			out.Succs = append(out.Succs, no, no)
		}
	}
	b.out.Blocks = append(b.out.Blocks, out)
}

// stateCall states where the call s stands between the steps of its block.
func (b *fb) stateCall(s *fpb.Site) {
	if b.p.StepOrder {
		s.Step = uint32(len(b.out.Steps) - b.first)
	}
}

// readsAgain has the reads of a block that also stand after a later call. The
// language does not say if a variable is read before or after another call of
// the same statement: in log(o.name, fill(o)) the text can have the new name.
// So such a read stands at its place and after the last of these calls.
type readsAgain struct {
	b     *fb
	calls map[ast.Stmt][]*ssa.Call // the calls that did not run yet
	steps map[*ssa.Call][]*fpb.Step
}

func (b *fb) readsAgain(blk *ssa.BasicBlock) *readsAgain {
	if !b.p.StepOrder {
		return nil
	}
	r := &readsAgain{b: b, calls: map[ast.Stmt][]*ssa.Call{}, steps: map[*ssa.Call][]*fpb.Step{}}
	for _, in := range blk.Instrs {
		if c, ok := in.(*ssa.Call); ok && b.isSite(c) {
			if st := b.statement(c.Pos()); st != nil {
				r.calls[st] = append(r.calls[st], c)
			}
		}
	}
	return r
}

func (b *fb) isSite(c *ssa.Call) bool {
	_, ok := b.siteIdx[c]
	return ok
}

// after gets each instruction of the block when its steps are there: the steps
// from first on.
func (r *readsAgain) after(in ssa.Instruction, first int) {
	if r == nil {
		return
	}
	switch x := in.(type) {
	case *ssa.Call:
		if st := r.b.statement(x.Pos()); st != nil && r.b.isSite(x) {
			r.calls[st] = r.calls[st][1:]
		}
		r.b.out.Steps = append(r.b.out.Steps, r.steps[x]...)
	case *ssa.UnOp:
		if x.Op != token.MUL {
			return
		}
		last := r.lastCall(x.Pos())
		if last == nil {
			return
		}
		for _, s := range r.b.out.Steps[first:] {
			if s.Op == fpb.Op_OP_LOAD || s.Op == fpb.Op_OP_COPY {
				r.steps[last] = append(r.steps[last], proto.Clone(s).(*fpb.Step))
			}
		}
	}
}

// lastCall is the last call after the read at pos in its statement, nil when
// there is none. A call that the read is a part of runs after the read.
func (r *readsAgain) lastCall(pos token.Pos) *ssa.Call {
	st := r.b.statement(pos)
	if st == nil {
		return nil
	}
	calls := r.calls[st]
	for i := len(calls) - 1; i >= 0; i-- {
		e := r.b.callExpr(calls[i].Pos())
		if e != nil && (pos < e.Pos() || pos >= e.End()) {
			return calls[i]
		}
	}
	return nil
}

// callExpr is the call in the text of the function that has its "(" at pos.
func (b *fb) callExpr(pos token.Pos) *ast.CallExpr {
	if b.callText == nil {
		b.callText = map[token.Pos]*ast.CallExpr{}
		if syntax := b.fn.Syntax(); syntax != nil {
			ast.Inspect(syntax, func(n ast.Node) bool {
				if e, ok := n.(*ast.CallExpr); ok {
					b.callText[e.Lparen] = e
				}
				return true
			})
		}
	}
	return b.callText[pos]
}
