package flowir

import (
	"fmt"
	"slices"
	"testing"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

const orderSource = `package fx

type node struct{ next *node; text string }

func use(string)
func cond() bool

func Straight(a, b *node) { use(a.text); a.next = b; use(b.text) }

func Branch(a, b *node) {
	if cond() {
		b.text = "x"
	} else {
		a.next = b
	}
	use(b.text)
}

func Loop(a *node) {
	for cond() {
		a.text = "x"
		a = a.next
	}
	use(a.text)
}

func Recovers(a *node) (out string) {
	defer func() { recover() }()
	if cond() {
		a.text = "x"
	}
	out = a.text
	return out
}
`

// reach are the blocks that can run after block i.
func reach(f *fpb.FlowFunction, i uint32) []uint32 {
	var out []uint32
	for todo := f.Blocks[i].Succs; len(todo) > 0; {
		b := todo[0]
		todo = todo[1:]
		if !slices.Contains(out, b) {
			out = append(out, b)
			todo = append(slices.Clone(todo), f.Blocks[b].Succs...)
		}
	}
	return out
}

func TestStepOrder(t *testing.T) {
	x := load(t, orderSource)
	x.pkg.StepOrder = true
	for name, want := range map[string]struct {
		blocks int
		loop   bool // a block can run again
	}{"Straight": {0, false}, "Branch": {4, false}, "Loop": {4, true}, "Recovers": {4, false}} {
		f := x.fn("example.com/fx." + name).f
		if len(f.Blocks) != want.blocks {
			t.Errorf("%s: %d blocks, want %d", name, len(f.Blocks), want.blocks)
			continue
		}
		steps, sites, site := 0, 0, 0
		loop := false
		for i, b := range f.Blocks {
			steps += int(b.Steps)
			sites += int(b.Sites)
			for last := uint32(0); site < sites; site++ {
				if at := f.Sites[site].Step; at < last || at > b.Steps {
					t.Errorf("%s: site %d is after %d steps of block %d with %d steps, the site before it after %d", name, site, at, i, b.Steps, last)
				} else {
					last = at
				}
			}
			loop = loop || slices.Contains(reach(f, uint32(i)), uint32(i))
		}
		if want.blocks > 0 && (steps != len(f.Steps) || sites != len(f.Sites)) {
			t.Errorf("%s: the blocks have %d steps and %d sites, the function has %d and %d", name, steps, sites, len(f.Steps), len(f.Sites))
		}
		if loop != want.loop {
			t.Errorf("%s: loop %v, want %v", name, loop, want.loop)
		}
	}
}

// After a panic the function goes on in its recover block.
func TestStepOrderAfterPanic(t *testing.T) {
	x := load(t, orderSource)
	x.pkg.StepOrder = true
	f := x.fn("example.com/fx.Recovers").f
	last := uint32(len(f.Blocks) - 1)
	for i := range f.Blocks[:last] {
		// two times: the panic can come from each step of the block
		if n := len(f.Blocks[i].Succs); n < 2 || !slices.Equal(f.Blocks[i].Succs[n-2:], []uint32{last, last}) {
			t.Errorf("block %d has the successors %v, want %d two times at the end", i, f.Blocks[i].Succs, last)
		}
	}
}

func TestNoStepOrder(t *testing.T) {
	x := load(t, orderSource)
	f := x.fn("example.com/fx.Branch").f
	if len(f.Blocks) != 0 {
		t.Errorf("%d blocks without the option", len(f.Blocks))
	}
	for i, s := range f.Sites {
		if s.Step != 0 {
			t.Errorf("site %d has the step %d without the option", i, s.Step)
		}
	}
}

const againSource = `package fx

type obj struct{ name, note string }

func fill(o *obj) string { o.name = "x"; return "" }
func log(args ...string) {}
func same(s string) string { return s }

func Beside(o *obj)   { log(o.name, fill(o)) }
func Sum(o *obj)      { log(o.name + fill(o)) }
func Before(o *obj)   { log(fill(o), o.name) }
func Inside(o *obj)   { log(same(o.name)) }
func Apart(o *obj)    { s := o.name; fill(o); log(s) }
func Two(o *obj)      { log(o.name, fill(o), o.note, fill(o)) }
func Literal(o *obj)  { l := []string{o.name, fill(o)}; log(l...) }
`

// A read with another call after it in its statement stands also after this
// call.
func TestReadsAgain(t *testing.T) {
	for _, on := range []bool{true, false} {
		x := load(t, againSource)
		x.pkg.StepOrder = on
		for name, want := range map[string]int{
			"Beside": 1, "Sum": 1, "Before": 0, "Inside": 0, "Apart": 0, "Two": 2, "Literal": 1,
		} {
			f := x.fn("example.com/fx." + name).f
			seen := map[string][]int{}
			for i, s := range f.Steps {
				if _, field := s.Content.GetC().(*fpb.Content_Field); field && s.Op == fpb.Op_OP_LOAD {
					k := fmt.Sprint(s.From, s.To, s.Content.GetField())
					seen[k] = append(seen[k], i)
				}
			}
			again := 0
			for _, at := range seen {
				again += len(at) - 1
				if len(at) == 2 {
					between := 0
					for _, c := range f.Sites {
						if int(c.Step) > at[0] && int(c.Step) <= at[1] {
							between++
						}
					}
					if between == 0 {
						t.Errorf("%s: no call between the two reads at %v", name, at)
					}
				}
			}
			if !on {
				want = 0
			}
			if again != want {
				t.Errorf("%s, order %v: %d reads stand again, want %d", name, on, again, want)
			}
		}
	}
}
