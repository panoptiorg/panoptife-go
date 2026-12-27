package flowir

import (
	"testing"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// After a recovered panic the function returns from its Recover block: the
// named result written before the panic is the value returned.
func TestRecoverBlockReturns(t *testing.T) {
	x := load(t, `package fx

func Pass(x string) (r string) {
	defer func() { recover() }()
	r = x
	panic(0)
}
`)
	before := x.pkg.DeadBlocks
	v := x.fn("example.com/fx.Pass")
	if x.pkg.DeadBlocks != before {
		t.Errorf("dead blocks: %d, want none\n%s", x.pkg.DeadBlocks-before, Text(v.p))
	}
	var ret []uint32
	for i, n := range v.f.Nodes {
		if n.Kind == fpb.NodeKind_NODE_RETURN {
			ret = append(ret, uint32(i))
		}
	}
	if len(ret) != 1 {
		t.Fatalf("return nodes = %v, want one\n%s", ret, Text(v.p))
	}
	if !v.flowsTo(v.param(0), ret[0], map[uint32]bool{}) {
		t.Errorf("the parameter does not reach the return\n%s", Text(v.p))
	}
}

// flowsTo: some chain of steps (any op, forward) leads from node a to node b.
func (v *view) flowsTo(a, b uint32, seen map[uint32]bool) bool {
	if a == b {
		return true
	}
	if seen[a] {
		return false
	}
	seen[a] = true
	for _, s := range v.f.Steps {
		if s.From == a && v.flowsTo(s.To, b, seen) {
			return true
		}
	}
	return false
}
