package flowir

import (
	"fmt"
	"go/token"
	"go/types"
	"strconv"

	"golang.org/x/tools/go/ssa"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// Constant tests: a branch that is taken only when a value equals one of a
// set of constants. In the blocks that such a branch dominates, a read of the
// tested value is a guarded copy (Guard.test); the engine takes no taint
// through it, because the value is one of the constants.
//
// The edge shapes that say "x is one of the constants":
//   - x == C on its true edge, x != C on its false edge (one constant each;
//     a chain x == C1 || x == C2, a switch case with several constants and
//     x != C1 && x != C2 all lower to several such edges into one block);
//   - x == c on its true edge, when c is an element of a fixed list (see
//     fixedListOf);
//   - the ok of v, ok := m[x] on its true edge, and m[x] itself on its true
//     edge when m is a map to bool, when every key that m can ever hold is a
//     constant (see constKeys): x is one of those keys.
//
// A block is the region of a test when every edge into it that can run is
// such an edge on the same tested value; the constants are the union over
// the edges. Any other edge into the block (the end of the if body, a loop
// back edge, the default of a switch) means no test.

// testRegion is the part of the function where a constant test holds.
type testRegion struct {
	head *ssa.BasicBlock // the block that only passing edges enter
	test uint32          // 1-based index into FlowFunction.tests
	out  fpb.Outcome     // the outcome of the test's result on the passing edges
	// vals are the values that hold one of the constants wherever head
	// dominates the read.
	vals map[ssa.Value]bool
	// key, when set, names a value by struct field path from a root that is
	// fixed before head (no memory read): every value with this key holds one
	// of the constants wherever head dominates the read.
	key string
}

// testAtom is one edge from an if block into a test region.
type testAtom struct {
	from    *ssa.BasicBlock
	subject ssa.Value
	consts  []*ssa.Const
	mapKeys bool      // the subject is a key of a map whose keys are made from constants
	result  ssa.Value // the bool value that the if reads (without negation)
	negated bool      // the test is x != C
	out     fpb.Outcome
}

// prepareTests finds the test regions of the function and states their tests.
func (b *fb) prepareTests(order []*ssa.BasicBlock) {
	for _, head := range order {
		var atoms []*testAtom
		ok := true
		for _, pred := range head.Preds {
			if !b.edgeRuns(pred, head) {
				continue
			}
			a := b.passAtom(pred, head)
			if a == nil {
				ok = false
				break
			}
			atoms = append(atoms, a)
		}
		if ok && len(atoms) > 0 {
			b.addTestRegion(head, atoms)
		}
	}
}

// passAtom reads the edge from blk to head: the tested value and its
// constants when the edge is taken only if the value is one of them.
func (b *fb) passAtom(blk, head *ssa.BasicBlock) *testAtom {
	if len(blk.Instrs) == 0 || len(blk.Succs) != 2 || blk.Succs[0] == blk.Succs[1] {
		return nil
	}
	iff, ok := blk.Instrs[len(blk.Instrs)-1].(*ssa.If)
	if !ok {
		return nil
	}
	cond := iff.Cond
	trueSucc := blk.Succs[0]
	for {
		u, isU := cond.(*ssa.UnOp)
		if !isU || u.Op != token.NOT {
			break
		}
		cond = u.X
		if trueSucc == blk.Succs[0] {
			trueSucc = blk.Succs[1]
		} else {
			trueSucc = blk.Succs[0]
		}
	}
	a := b.atom(cond, trueSucc == head)
	if a != nil {
		a.from = blk
	}
	return a
}

// atom reads the condition: the tested value and its constants, when the
// condition has the value passOnTrue only if the tested value is one of them.
func (b *fb) atom(cond ssa.Value, passOnTrue bool) *testAtom {
	out := fpb.Outcome_OUTCOME_FALSE
	if passOnTrue {
		out = fpb.Outcome_OUTCOME_TRUE
	}
	switch c := cond.(type) {
	case *ssa.BinOp:
		if c.Op != token.EQL && c.Op != token.NEQ {
			return nil
		}
		x, k := c.X, c.Y
		if _, isConst := x.(*ssa.Const); isConst {
			x, k = k, x
		}
		if passOnTrue != (c.Op == token.EQL) {
			return nil // the edge says x is not C
		}
		for _, side := range [2][2]ssa.Value{{x, k}, {k, x}} {
			consts, other := b.p.elementOfFixed(side[0]), b.seen(side[1])
			if _, isConst := other.(*ssa.Const); consts != nil && !isConst && isBasic(other.Type()) {
				return &testAtom{subject: other, consts: consts, result: c, negated: c.Op == token.NEQ, out: out}
			}
		}
		x = b.seen(x)
		kc, isConst := k.(*ssa.Const)
		if !isConst || kc.Value == nil {
			return nil
		}
		if _, both := x.(*ssa.Const); both || !isBasic(x.Type()) {
			return nil
		}
		return &testAtom{subject: x, consts: []*ssa.Const{kc}, result: c, negated: c.Op == token.NEQ, out: out}
	case *ssa.Extract:
		if lk, isLk := c.Tuple.(*ssa.Lookup); isLk && lk.CommaOk && c.Index == 1 && passOnTrue {
			return b.keyAtom(lk, c, out)
		}
	case *ssa.Lookup:
		// a key that is not there gives false
		if !c.CommaOk && passOnTrue {
			return b.keyAtom(c, c, out)
		}
	}
	return nil
}

// keyAtom reads a lookup whose result is true only for a key of the map.
func (b *fb) keyAtom(lk *ssa.Lookup, result ssa.Value, out fpb.Outcome) *testAtom {
	if _, isMap := lk.X.Type().Underlying().(*types.Map); !isMap || !isBasic(lk.Index.Type()) {
		return nil
	}
	keys, derived, known := b.p.constKeys(lk.X)
	switch {
	case !known:
		return nil
	case derived:
		// the keys are made from constants, not all written as one:
		// the test says "x is a key of the map", without the texts
		if !b.p.MapKeyTests {
			return nil
		}
		return &testAtom{subject: b.seen(lk.Index), mapKeys: true, result: result, out: out}
	case len(keys) == 0:
		return nil
	}
	return &testAtom{subject: b.seen(lk.Index), consts: keys, result: result, out: out}
}

// addTestRegion states the test of the edges atoms into head, if they test
// one value and some read of that value can be guarded.
func (b *fb) addTestRegion(head *ssa.BasicBlock, atoms []*testAtom) {
	if atoms[0].mapKeys && len(atoms) > 1 {
		return // a key set without texts does not join with other edges
	}
	s0 := atoms[0].subject
	k0, load0, root0 := b.valueKey(s0)
	same := true
	for _, a := range atoms[1:] {
		if a.subject != s0 {
			same = false
		}
		if k, _, _ := b.valueKey(a.subject); k != k0 {
			return
		}
	}
	r := &testRegion{head: head, vals: map[ssa.Value]bool{}}
	// the tested value itself, when it is computed once before head: every
	// read of it under head reads the value that the edge tested
	if same && fixedBefore(s0, head) {
		r.vals[s0] = true
	}
	switch {
	case !load0:
		// a field of a field of a value fixed before head: every read of
		// the same path is the same value
		if fixedBefore(root0, head) {
			r.key = k0
		}
	case b.loadsUnchanged(atoms, root0):
		// a value read from memory: a new read of the same place at the
		// start of head, with no write or call since the tested read, reads
		// the tested value
		for _, in := range head.Instrs {
			if writesPlace(in, root0) {
				break
			}
			if u, ok := in.(*ssa.UnOp); ok && u.Op == token.MUL {
				if k, _, _ := b.valueKey(u); k == k0 {
					r.vals[u] = true
				}
			}
		}
	}
	if len(r.vals) == 0 && r.key == "" {
		return
	}
	t := &fpb.ConstTest{Kind: fpb.ConstTestKind_CONST_TEST_EQUALS, Value: b.val(s0)}
	if atoms[0].mapKeys {
		t.Kind = fpb.ConstTestKind_CONST_TEST_MAP_KEYS
	}
	if len(atoms) == 1 {
		t.Result = b.val(atoms[0].result)
		t.Negated = atoms[0].negated
		r.out = atoms[0].out
	} else {
		// several edges: the result is "the value is one of the constants"
		t.Result = b.local(types.Typ[types.Bool], token.NoPos)
		r.out = fpb.Outcome_OUTCOME_TRUE
	}
	seen := map[uint32]bool{}
	for _, a := range atoms {
		for _, c := range a.consts {
			n := b.val(c)
			if !seen[n] {
				seen[n] = true
				t.Consts = append(t.Consts, n)
			}
		}
	}
	b.out.Tests = append(b.out.Tests, t)
	r.test = uint32(len(b.out.Tests))
	b.tests = append(b.tests, r)
	b.p.addFact(fpb.FactKind_FACT_CONST_TESTS)
}

// loadsUnchanged: each edge tests a read of memory made in its own if block,
// and nothing in that block after the read writes memory or calls.
func (b *fb) loadsUnchanged(atoms []*testAtom, root ssa.Value) bool {
	for _, a := range atoms {
		u, ok := a.subject.(*ssa.UnOp)
		if !ok || u.Op != token.MUL || u.Block() != a.from {
			return false
		}
		after := false
		for _, in := range a.from.Instrs {
			if in == ssa.Instruction(u) {
				after = true
				continue
			}
			if after && writesPlace(in, root) {
				return false
			}
		}
	}
	return true
}

// writesPlace: the instruction can change what a later read of a place
// under root sees. A local variable whose address is only used to read and
// write its fields here is changed by a store into it and by nothing else.
func writesPlace(in ssa.Instruction, root ssa.Value) bool {
	if al, ok := root.(*ssa.Alloc); ok && localOnly(al) {
		st, ok := in.(*ssa.Store)
		if !ok {
			return false
		}
		_, r := addrKey(st.Addr)
		return r == ssa.Value(al)
	}
	return writesMemory(in)
}

// localOnly: the address of the local variable a, and of each field path in
// it, is only read through and stored through; it does not leave the function
// or reach a call, so no call can change the variable.
func localOnly(a *ssa.Alloc) bool {
	if a.Heap {
		return false
	}
	var ok func(v ssa.Value) bool
	ok = func(v ssa.Value) bool {
		refs := v.Referrers()
		if refs == nil {
			return false
		}
		for _, r := range *refs {
			switch x := r.(type) {
			case *ssa.FieldAddr:
				if !ok(x) {
					return false
				}
			case *ssa.UnOp:
				if x.Op != token.MUL {
					return false
				}
			case *ssa.Store:
				if x.Addr != v || x.Val == v {
					return false
				}
			case *ssa.DebugRef:
			default:
				return false
			}
		}
		return true
	}
	return ok(a)
}

// writesMemory: the instruction can change what a later read of memory sees.
func writesMemory(in ssa.Instruction) bool {
	switch in.(type) {
	case *ssa.Store, *ssa.Call, *ssa.Go, *ssa.Defer, *ssa.RunDefers, *ssa.MapUpdate, *ssa.Send, *ssa.Select:
		return true
	}
	return false
}

// fixedBefore: v is computed once, before head is entered, on every path
// to head; so under head, v still holds the value it had at the edge. A value
// that head dominates can be computed again after the test (a loop).
func fixedBefore(v ssa.Value, head *ssa.BasicBlock) bool {
	in, ok := v.(ssa.Instruction)
	if !ok {
		return true // a parameter, free variable, global or constant
	}
	d := in.Block()
	return d != nil && d != head && d.Dominates(head)
}

// valueKey names the value: a read of a field path through a pointer
// ("*" + address), a field path of a value, or the value itself. load says
// that the value is read from memory; root is the value that the path starts
// from.
func (b *fb) valueKey(v ssa.Value) (key string, load bool, root ssa.Value) {
	if k, ok := b.keys[v]; ok {
		return k.key, k.load, k.root
	}
	switch x := v.(type) {
	case *ssa.UnOp:
		if x.Op == token.MUL {
			a, r := addrKey(x.X)
			key, load, root = "*"+a, true, r
		}
	case *ssa.Field:
		k, l, r := b.valueKey(x.X)
		key, load, root = k+"."+strconv.Itoa(x.Field), l, r
	}
	if key == "" {
		key, root = fmt.Sprintf("%p", v), v
	}
	b.keys[v] = valueKeyInfo{key, load, root}
	return key, load, root
}

type valueKeyInfo struct {
	key  string
	load bool
	root ssa.Value
}

func addrKey(p ssa.Value) (string, ssa.Value) {
	if fa, ok := p.(*ssa.FieldAddr); ok {
		k, r := addrKey(fa.X)
		return k + "&" + strconv.Itoa(fa.Field), r
	}
	return fmt.Sprintf("%p", p), p
}

// testCovers: in a block that r's head dominates, v holds one of the constants.
func (b *fb) testCovers(r *testRegion, v ssa.Value) bool {
	if r.vals[v] {
		return true
	}
	if r.key == "" {
		return false
	}
	k, load, _ := b.valueKey(v)
	return !load && k == r.key
}

// testGuard is the copy of node n that exists only where test region ti holds.
func (b *fb) testGuard(n uint32, ti int, t types.Type) uint32 {
	k := gkey{n, ti}
	if g, ok := b.testGuarded[k]; ok {
		return g
	}
	r := b.tests[ti]
	g := b.local(t, token.NoPos)
	b.testGuarded[k] = g
	b.step(&fpb.Step{From: n, To: g, Op: fpb.Op_OP_COPY, Guard: &fpb.Guard{Test: r.test, Outcome: r.out}})
	if sharedContent(t) {
		b.same(n, g)
	}
	return g
}
