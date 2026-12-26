package flowir

import (
	"sort"

	"github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// AddUnusedArgs states that the body of the function with this symbol never
// reads the arguments at the given positions (the catalog numbering: for a
// method 0 is the receiver and the parameters count from 1, for a function the
// first parameter is 0). The function must have no FlowFunction record in this
// package. An empty list adds nothing. Two functions can have one symbol: a
// symbol given again keeps only the positions that both lists name, and loses
// its entry when none is left, so the result does not depend on the order of
// the calls. The first entry states FACT_UNUSED_ARGS.
func (p *Package) AddUnusedArgs(symbol string, args []uint32) {
	if len(args) == 0 {
		return
	}
	list := p.pb.UnusedArgs
	i := sort.Search(len(list), func(i int) bool { return p.pb.Strings[list[i].Symbol] >= symbol })
	if i < len(list) && p.pb.Strings[list[i].Symbol] == symbol {
		in := map[uint32]bool{}
		for _, a := range args {
			in[a] = true
		}
		var both []uint32
		for _, a := range list[i].Args {
			if in[a] {
				both = append(both, a)
			}
		}
		if len(both) == 0 {
			p.pb.UnusedArgs = append(list[:i], list[i+1:]...)
			return
		}
		list[i].Args = both
		return
	}
	p.addFact(flowirpb.FactKind_FACT_UNUSED_ARGS)
	sorted := append([]uint32(nil), args...)
	sort.Slice(sorted, func(a, b int) bool { return sorted[a] < sorted[b] })
	e := &flowirpb.UnusedArgs{Symbol: p.str(symbol), Args: sorted}
	list = append(list, nil)
	copy(list[i+1:], list[i:])
	list[i] = e
	p.pb.UnusedArgs = list
}
