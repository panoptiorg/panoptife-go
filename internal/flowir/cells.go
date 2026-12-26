package flowir

import (
	"go/types"

	"golang.org/x/tools/go/ssa"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// Versions of a cell for a must-write.
//
// A write `*p = v` of a whole pointee (see wholePointeeWrite) replaces what
// the cell held. The graph has no order of writes on one cell, so the write is
// always a weak update: a STORE of v into the cell. A read of the cell can see
// the new value only when the emitter orders the read after the write; then the
// read gets a new version of the cell, which is a copy of the old version that
// clears deref, plus the stored value: the old data does not reach the read.
//
// The order is proved only inside one basic block, between the write and a
// read of the same pointer value, when nothing between them can write the
// cell:
//   - the block has no back edge into itself between the two instructions, so
//     no older write comes after the write;
//   - no call, go, defer, map update, send or select sits between them, because
//     the callee or a goroutine it starts can write through any pointer it was
//     given, and a call to a builtin (copy, append) can write the memory that
//     the pointer points into;
//   - no other store sits between them, because the pointer of that store can
//     be equal to p: a store through another pointer, to a field, to an element
//     or to a package variable;
//   - the read names the pointer by the same SSA value as the write, so it
//     reads the one cell that the write replaced.
//
// A write that fails these conditions for every later read stays a weak
// update; a read in another block sees the cell itself, with every write.
// Holders of the cell (callers, a closure that captured it) read the cell
// itself too, so each write goes there in all cases.
//
// A version hands out the reference that the cell points to: a slice, a map, a
// pointer, a channel, a function or an interface read from a version is the
// same content that a reader of the cell itself gets. A write through that
// reference (an element, an entry, a field) lands in the memory the cell
// points to, so the read stores the value back into the cell; otherwise that
// write would reach only the version, and a reader that sees the cell — after
// a call, or in another block — would miss it. A value that no write goes
// through (a string, a number) stays on the version alone.

// sharedContent reports whether a write through a value of type t reaches
// memory that other readers of that value see: a slice, a map, a pointer, a
// channel, a function or an interface holds a reference, so an element, an
// entry, a field or a target write through it lands in shared content. A
// string, a number or a bool is a snapshot.
func sharedContent(t types.Type) bool {
	switch t.Underlying().(type) {
	case *types.Slice, *types.Map, *types.Pointer, *types.Chan, *types.Signature, *types.Interface:
		return true
	}
	return false
}

// cellState is what the block knows about the cell that a pointer value names.
type cellState struct {
	ver     uint32 // node of the cell as the last read in this block sees it
	val     uint32 // value of the write that no read has used yet
	pending bool   // a write after ver is not yet in a version
}

// endOrder forgets the cells: from here a read of any of them sees the cell
// itself.
func (b *fb) endOrder() { b.cells = nil }

// breaksOrder reports whether an instruction can write a cell that it names
// no pointer of.
func breaksOrder(in ssa.Instruction) bool {
	switch in.(type) {
	case *ssa.Call, *ssa.Go, *ssa.Defer, *ssa.RunDefers, *ssa.MapUpdate, *ssa.Send, *ssa.Select:
		return true
	}
	return false
}

// cellWrite states the must-write st of value node v, and reports whether it
// did: the write goes to the cell itself, and a later read in the block that
// the conditions above allow gets the version.
func (b *fb) cellWrite(st *ssa.Store, v uint32, own *cellState) bool {
	root := b.use(st.Addr, b.blk)
	if root == none {
		return false
	}
	b.store(v, root, cDeref())
	base := root
	if own != nil {
		base = own.ver
	}
	b.cells = map[ssa.Value]*cellState{st.Addr: {ver: base, val: v, pending: true}}
	return true
}

// cellRead is the node that a read of the cell p names sees.
func (b *fb) cellRead(p ssa.Value, c *cellState) uint32 {
	if c.pending {
		nn := b.local(p.Type(), p.Pos())
		b.step(&fpb.Step{From: c.ver, To: nn, Op: fpb.Op_OP_COPY, Clear: cDeref()})
		b.store(c.val, nn, cDeref())
		c.ver, c.pending = nn, false
	}
	return c.ver
}
