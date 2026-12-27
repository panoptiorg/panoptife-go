package flowir

import (
	"go/token"

	"golang.org/x/tools/go/ssa"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// versions tracks the objects that a write may overwrite. A local object whose
// address does not escape has one node per write, of a field or of the whole
// object: the write makes a new object node, and the later reads see that
// node. Where two paths meet, a merge node copies from each path.
type versions struct {
	alloc     *ssa.Alloc
	v0        uint32
	storeNode map[*ssa.Store]uint32
	merge     map[*ssa.BasicBlock]uint32
	in, out   []uint32 // by block index
}

// eligible reports whether the address of al stays inside this function and
// is used only to read and write the object and its fields: it is not stored,
// passed, captured or converted. An object that gets its value once has no
// old value.
func eligible(al *ssa.Alloc) bool {
	if al.Referrers() == nil || !isStruct(elemOf(al.Type())) {
		return false
	}
	fieldStore, wholeStores := false, 0
	for _, r := range *al.Referrers() {
		switch x := r.(type) {
		case *ssa.DebugRef:
		case *ssa.UnOp:
			if x.Op.String() != "*" {
				return false
			}
		case *ssa.Store:
			if x.Addr != ssa.Value(al) || x.Val == ssa.Value(al) {
				return false
			}
			wholeStores++
		case *ssa.FieldAddr:
			if x.X != ssa.Value(al) || x.Referrers() == nil {
				return false
			}
			for _, rr := range *x.Referrers() {
				switch y := rr.(type) {
				case *ssa.DebugRef:
				case *ssa.UnOp:
					if y.Op.String() != "*" {
						return false
					}
				case *ssa.Store:
					if y.Addr != ssa.Value(x) || y.Val == ssa.Value(x) {
						return false
					}
					fieldStore = true
				default:
					return false
				}
			}
		default:
			return false
		}
	}
	return fieldStore || wholeStores > 1
}

func (b *fb) prepareObjects(order []*ssa.BasicBlock) {
	var allocs []*ssa.Alloc
	for _, blk := range order {
		for _, in := range blk.Instrs {
			if al, ok := in.(*ssa.Alloc); ok && eligible(al) {
				allocs = append(allocs, al)
			}
		}
	}
	for _, al := range allocs {
		vs := &versions{
			alloc:     al,
			v0:        b.val(al),
			storeNode: map[*ssa.Store]uint32{},
			merge:     map[*ssa.BasicBlock]uint32{},
			in:        make([]uint32, len(b.fn.Blocks)),
			out:       make([]uint32, len(b.fn.Blocks)),
		}
		for i := range vs.in {
			vs.in[i], vs.out[i] = none, none
		}
		for _, blk := range order {
			if !al.Block().Dominates(blk) {
				continue
			}
			for _, in := range blk.Instrs {
				if st, ok := in.(*ssa.Store); ok {
					fa, ok := st.Addr.(*ssa.FieldAddr)
					if ok && fa.X == ssa.Value(al) || st.Addr == ssa.Value(al) {
						vs.storeNode[st] = b.local(al.Type(), st.Pos())
					}
				}
			}
		}
		b.solveVersions(vs, order)
		b.objs[al] = vs
		b.objOrder = append(b.objOrder, vs)
	}
}

// solveVersions finds, for each block, the version of the object at its start
// and at its end. A merge node is made where the paths into a block differ.
func (b *fb) solveVersions(vs *versions, order []*ssa.BasicBlock) {
	for changed := true; changed; {
		changed = false
		for _, blk := range order {
			if !vs.alloc.Block().Dominates(blk) {
				continue
			}
			var in uint32
			switch m, merged := vs.merge[blk]; {
			case blk == vs.alloc.Block():
				in = vs.v0
			case merged:
				in = m
			default:
				var set []uint32
				for _, p := range blk.Preds {
					o := vs.out[p.Index]
					if o == none {
						continue
					}
					dup := false
					for _, s := range set {
						dup = dup || s == o
					}
					if !dup {
						set = append(set, o)
					}
				}
				switch len(set) {
				case 0:
					in = none
				case 1:
					in = set[0]
				default:
					m := b.local(vs.alloc.Type(), token.NoPos)
					vs.merge[blk] = m
					in = m
				}
			}
			out := in
			for _, instr := range blk.Instrs {
				if st, ok := instr.(*ssa.Store); ok {
					if n, ok := vs.storeNode[st]; ok {
						out = n
					}
				}
			}
			if vs.in[blk.Index] != in || vs.out[blk.Index] != out {
				vs.in[blk.Index], vs.out[blk.Index] = in, out
				changed = true
			}
		}
	}
}

// enterBlock sets the current version of each tracked object at the start of
// blk.
func (b *fb) enterBlock(blk *ssa.BasicBlock) {
	for _, vs := range b.objOrder {
		b.cur[vs.alloc] = vs.in[blk.Index]
	}
}

// finishObjects writes the copies into the merge nodes.
func (b *fb) finishObjects() {
	for _, vs := range b.objOrder {
		for _, blk := range b.fn.Blocks {
			m, ok := vs.merge[blk]
			if !ok {
				continue
			}
			for _, p := range blk.Preds {
				if o := vs.out[p.Index]; o != none && o != m {
					b.copyStep(o, m)
				}
			}
		}
	}
}

// strongStore writes field content c of the tracked object: a new object node
// holds the new value and the old object without the old data under c.
func (b *fb) strongStore(vs *versions, st *ssa.Store, c *fpb.Content, v uint32) {
	nn := vs.storeNode[st]
	old := b.cur[vs.alloc]
	b.store(v, nn, c)
	if old != none {
		b.step(&fpb.Step{From: old, To: nn, Op: fpb.Op_OP_COPY, Clear: c})
	}
	b.cur[vs.alloc] = nn
}

// wholeStore writes the tracked object as a whole: a new object node holds the
// new value, and nothing of the old one.
func (b *fb) wholeStore(vs *versions, st *ssa.Store, v uint32) {
	nn := vs.storeNode[st]
	b.copyStep(v, nn)
	b.cur[vs.alloc] = nn
}
