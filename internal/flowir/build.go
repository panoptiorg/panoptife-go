package flowir

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strconv"
	"unicode/utf8"

	"golang.org/x/tools/go/ssa"
	"google.golang.org/protobuf/proto"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// IIDFunc names a function by iid; Flow IR refers to functions by it.
type IIDFunc func(*ssa.Function) []byte

// Part is what is known about the callers of one record of a function.
type Part struct {
	// Taken holds blocks whose condition has only one outcome for these
	// callers, each with the block that runs next.
	Taken map[*ssa.BasicBlock]*ssa.BasicBlock
	// Closures names the record of a function literal that this record makes,
	// where it is not the record for all callers.
	Closures map[*ssa.MakeClosure][]byte
	// Keys holds the values that are one constant for these callers, where a
	// step or a call uses them as the key of a map.
	Keys map[ssa.Value]*ssa.Const
	// Types holds the types of interface values that have one type for these
	// callers, where a library function calls a method of the value.
	Types map[ssa.Value]types.Type
	// OnlyCopies: this record is for all callers, and each call goes to a
	// record for some callers.
	OnlyCopies bool
}

// AddFunction adds the Flow IR of fn. sites maps each call instruction to the
// index of its CallSite in the CGF function. A function that cannot be
// analysed is added with BODY_NONE; the returned string says why.
func (p *Package) AddFunction(fn *ssa.Function, info FuncInfo, sites map[ssa.CallInstruction]uint32, iidOf IIDFunc) (reason string) {
	return p.AddPart(fn, info, sites, iidOf, Part{})
}

// AddPart is AddFunction for a record that leaves out the code that its
// callers switch off.
func (p *Package) AddPart(fn *ssa.Function, info FuncInfo, sites map[ssa.CallInstruction]uint32, iidOf IIDFunc, part Part) (reason string) {
	ff := p.newFunction(info)
	defer func() {
		if r := recover(); r != nil {
			reason = fmt.Sprintf("builder panic: %v", r)
		}
		p.put(ff, info, reason)
	}()
	if len(fn.Blocks) == 0 {
		return "no body"
	}
	b := newFB(p, fn, ff, sites, iidOf)
	b.info = info
	b.part = part
	ff.OnlyCopiesCalled = part.OnlyCopies
	if p.Printf != nil {
		b.fmtHow = formatDerives(fn, p.Printf)
	}
	b.run()
	ff.Body = fpb.BodyState_BODY_ANALYSED
	return ""
}

func (p *Package) newFunction(info FuncInfo) *fpb.FlowFunction {
	return &fpb.FlowFunction{Iid: IID(info.IID), Symbol: p.str(info.Symbol), File: p.str(info.File), Line: info.Line}
}

// put adds the record of one function; with a reason, a BODY_NONE record.
func (p *Package) put(ff *fpb.FlowFunction, info FuncInfo, reason string) {
	if reason != "" {
		ff = p.newFunction(info)
		ff.Body = fpb.BodyState_BODY_NONE
	}
	// Two functions can have one iid: the compiler makes a bound method
	// wrapper for each method value, and all wrappers of a method have the
	// one name that the iid is made from. A function appears once.
	if i, dup := p.funcIdx[ff.Iid]; dup {
		if proto.Equal(p.pb.Functions[i], ff) {
			p.Duplicates++
		} else {
			p.Conflicts++
			p.ConflictSymbols = append(p.ConflictSymbols, info.Symbol)
		}
		return
	}
	if reason != "" {
		p.None++
	} else {
		p.Analysed++
	}
	p.funcIdx[ff.Iid] = len(p.pb.Functions)
	p.pb.Functions = append(p.pb.Functions, ff)
}

const none = ^uint32(0)

// addr is the address of a field or element: a location, not a value.
type addr struct {
	base ssa.Value
	c    *fpb.Content
}

type guardRegion struct {
	head  *ssa.BasicBlock // first block of the branch
	site  uint32
	res   uint32
	out   fpb.Outcome
	args  []ssa.Value // site argument values, by position
	depth int
	// field arguments: loads of a field of an object, by (object value, field)
	fields []fieldArg
}

type fieldArg struct {
	base ssa.Value
	fld  int
	arg  int
	ver  uint32 // node of the object when the argument was read
	val  ssa.Value
}

type gkey struct {
	node uint32
	g    int
}

type memberKey struct {
	base uint32
	f    uint32
}

type fb struct {
	// fmtHow holds the variadic element stores that a format verb prints
	// with no content (see formatDerives); nil when Printf is off.
	fmtHow   map[*ssa.Store]fpb.DeriveHow
	p        *Package
	fn       *ssa.Function
	out      *fpb.FlowFunction
	sites    map[ssa.CallInstruction]uint32
	iidOf    IIDFunc
	info     FuncInfo
	part     Part
	throughs map[ssa.CallInstruction][]*through      // see prepareSent
	reads    map[ssa.CallInstruction][]decodedAnswer // by the call that decodes, see decoded.go
	decoded  map[*fpb.Site][]decodedAnswer
	stops    *bool // canRecover, once it is known

	nodeOf      map[ssa.Value]uint32
	addrOf      map[ssa.Value]addr
	consts      map[string]uint32
	funcRefs    map[*ssa.Function]uint32
	globals     map[*ssa.Global]uint32
	rets        map[int]uint32
	siteIdx     map[ssa.CallInstruction]uint32        // flow site index
	methodSites map[ssa.CallInstruction][]*methodSite // see libcalls.go
	embedded    map[memberKey]uint32
	rangeX      map[*ssa.Range]ssa.Value
	guarded     map[gkey]uint32

	regions []*guardRegion
	// constant tests (see consttest.go)
	tests       []*testRegion
	testGuarded map[gkey]uint32
	keys        map[ssa.Value]valueKeyInfo
	// stores to the field of an object value, anywhere in the function
	fieldStores map[fieldStoreKey]int

	// strong-update objects
	objs     map[*ssa.Alloc]*versions
	objOrder []*versions
	loadBase map[ssa.Value]uint32
	cur      map[*ssa.Alloc]uint32 // current version, while a block is walked

	// variables that the SSA form keeps in memory (see variables.go), by
	// address, and what each read of one sees
	vars     map[ssa.Value]*variable
	varOrder []*variable
	varReads map[ssa.Value]versionRead
	stmts    *statements                 // made for its first use
	callText map[token.Pos]*ast.CallExpr // the calls of the text by their "("

	// result components that different return statements give different values
	manyResults map[int]bool

	// values of panics (see panics.go)
	stoppers  []stopper
	pending   []uint32 // for each stopper
	recovered uint32
	panicOf   map[ssa.CallInstruction]uint32

	blk     *ssa.BasicBlock            // block being walked
	first   int                        // the number of steps before blk
	blockNo map[*ssa.BasicBlock]uint32 // the place of each block in the output (see stateBlock)
	dead    map[*ssa.BasicBlock]bool

	// cells are the whole-pointee writes of the block being walked that a
	// later read can be ordered after.
	cells map[ssa.Value]*cellState

	// at is the position of the field name that the instruction being
	// walked selects; src holds the field names of the function's source
	// (see access.go).
	at  token.Pos
	src *sourceText
}

type fieldStoreKey struct {
	base ssa.Value
	fld  int
}

func newFB(p *Package, fn *ssa.Function, ff *fpb.FlowFunction, sites map[ssa.CallInstruction]uint32, iidOf IIDFunc) *fb {
	return &fb{
		p: p, fn: fn, out: ff, sites: sites, iidOf: iidOf,
		nodeOf:      map[ssa.Value]uint32{},
		addrOf:      map[ssa.Value]addr{},
		consts:      map[string]uint32{},
		funcRefs:    map[*ssa.Function]uint32{},
		globals:     map[*ssa.Global]uint32{},
		rets:        map[int]uint32{},
		siteIdx:     map[ssa.CallInstruction]uint32{},
		methodSites: map[ssa.CallInstruction][]*methodSite{},
		embedded:    map[memberKey]uint32{},
		rangeX:      map[*ssa.Range]ssa.Value{},
		guarded:     map[gkey]uint32{},
		testGuarded: map[gkey]uint32{},
		keys:        map[ssa.Value]valueKeyInfo{},
		fieldStores: map[fieldStoreKey]int{},
		objs:        map[*ssa.Alloc]*versions{},
		loadBase:    map[ssa.Value]uint32{},
		cur:         map[*ssa.Alloc]uint32{},
		vars:        map[ssa.Value]*variable{},
		varReads:    map[ssa.Value]versionRead{},
	}
}

// ---- nodes ----

func (b *fb) newNode(kind fpb.NodeKind, t types.Type, pos token.Pos) uint32 {
	n := &fpb.Node{
		Kind:      kind,
		TypeClass: b.p.classOf(t),
		Type:      b.p.typeEntry(b.fn, t),
	}
	b.p.noteConcrete(b.fn, n.Type, t)
	if pos.IsValid() && b.fn.Prog != nil {
		pp := b.fn.Prog.Fset.Position(pos)
		n.Line, n.Col = uint32(pp.Line), uint32(pp.Column)
	}
	id := uint32(len(b.out.Nodes))
	b.out.Nodes = append(b.out.Nodes, n)
	return id
}

func (b *fb) local(t types.Type, pos token.Pos) uint32 {
	return b.newNode(fpb.NodeKind_NODE_LOCAL, t, pos)
}

func (b *fb) step(s *fpb.Step) { b.out.Steps = append(b.out.Steps, s) }

func (b *fb) copyStep(from, to uint32) {
	if from == to || from == none || to == none {
		return
	}
	b.step(&fpb.Step{From: from, To: to, Op: fpb.Op_OP_COPY})
}

func (b *fb) load(from, to uint32, c *fpb.Content) {
	if from == none || to == none {
		return
	}
	s := &fpb.Step{From: from, To: to, Op: fpb.Op_OP_LOAD, Content: c}
	b.access(s)
	b.step(s)
}

func (b *fb) store(from, to uint32, c *fpb.Content) {
	if from == none || to == none {
		return
	}
	s := &fpb.Step{From: from, To: to, Op: fpb.Op_OP_STORE, Content: c}
	b.access(s)
	b.step(s)
}

func (b *fb) derive(from, to uint32, how fpb.DeriveHow) {
	if from == none || to == none {
		return
	}
	b.step(&fpb.Step{From: from, To: to, Op: fpb.Op_OP_DERIVE, How: how})
}

// same states that two nodes hold one object. A nil holds no object, and one
// node stands for every nil of a type: two variables that can be nil are not
// one object because of it.
func (b *fb) same(a, c uint32) {
	if a == c || a == none || c == none || b.isConst(a) || b.isConst(c) {
		return
	}
	if a > c {
		a, c = c, a
	}
	for _, s := range b.out.Same {
		if s.A == a && s.B == c {
			return
		}
	}
	b.out.Same = append(b.out.Same, &fpb.Same{A: a, B: c})
}

// move copies a value. A pointer to a struct or to an array is an object, so
// its copy is the same object as well.
func (b *fb) move(from, to uint32, ft, tt types.Type) {
	b.copyStep(from, to)
	if ptrRecord(ft) || ptrRecord(tt) {
		b.same(from, to)
	}
}

func (b *fb) isConst(n uint32) bool { return b.out.Nodes[n].Kind == fpb.NodeKind_NODE_CONST }

func cField(i uint32) *fpb.Content {
	return &fpb.Content{C: &fpb.Content_Field{Field: i}}
}
func cElem() *fpb.Content  { return &fpb.Content{C: &fpb.Content_Element{Element: true}} }
func cKey() *fpb.Content   { return &fpb.Content{C: &fpb.Content_MapKey{MapKey: true}} }
func cDeref() *fpb.Content { return &fpb.Content{C: &fpb.Content_Deref{Deref: true}} }
func cUnknown() *fpb.Content {
	return &fpb.Content{C: &fpb.Content_Unknown{Unknown: true}}
}
func cCapture(k uint32) *fpb.Content {
	return &fpb.Content{C: &fpb.Content_Capture{Capture: k}}
}

// fieldContent is the content for field i of the struct of type t.
func (b *fb) fieldContent(t types.Type, i int) *fpb.Content {
	for {
		if p, ok := t.Underlying().(*types.Pointer); ok {
			t = p.Elem()
			continue
		}
		break
	}
	st, ok := t.Underlying().(*types.Struct)
	if !ok || i >= st.NumFields() {
		return cUnknown()
	}
	owner := b.p.typeEntry(b.fn, t)
	return cField(b.p.field(owner, st.Field(i).Name(), wireName(st.Field(i), st.Tag(i))))
}

// mapContent is the content of a map value under key k.
func (b *fb) mapContent(k ssa.Value) *fpb.Content {
	if c := b.part.Keys[k]; c != nil {
		k = c
	}
	if c, ok := k.(*ssa.Const); ok {
		return &fpb.Content{C: &fpb.Content_MapValueAt{MapValueAt: b.p.konst(constText(c))}}
	}
	return &fpb.Content{C: &fpb.Content_MapValue{MapValue: true}}
}

func constText(c *ssa.Const) string {
	if c.Value == nil {
		if c.IsNil() {
			return "nil"
		}
		if n, ok := types.Unalias(c.Type()).(*types.Named); ok && isStruct(n) {
			// key{}: values of two types are two keys of a context or a map
			return types.TypeString(n, nil) + "{}"
		}
		return ""
	}
	if c.Value.Kind() == constant.String {
		t := constant.StringVal(c.Value)
		if !utf8.ValidString(t) {
			// a protobuf string holds UTF-8 only: keep the bytes, quoted
			return strconv.QuoteToASCII(t)
		}
		return t
	}
	return c.Value.ExactString()
}

// ---- value to node ----

// val is the node of a value. A value that is only an address is made into a
// node on first use as a value.
func (b *fb) val(v ssa.Value) uint32 {
	if n, ok := b.nodeOf[v]; ok {
		return n
	}
	switch x := v.(type) {
	case *ssa.Const:
		text := constText(x)
		key := typeString(b.fn, x.Type()) + "\x00" + text
		if n, ok := b.consts[key]; ok {
			return n
		}
		n := b.newNode(fpb.NodeKind_NODE_CONST, x.Type(), token.NoPos)
		b.out.Nodes[n].ConstText = b.p.konst(text)
		b.consts[key] = n
		return n
	case *ssa.Function:
		if n, ok := b.funcRefs[x]; ok {
			return n
		}
		n := b.newNode(fpb.NodeKind_NODE_FUNC_REF, x.Type(), token.NoPos)
		b.out.Nodes[n].Func = IID(b.valueIID(x))
		b.funcRefs[x] = n
		return n
	case *ssa.Global:
		if n, ok := b.globals[x]; ok {
			return n
		}
		n := b.newNode(fpb.NodeKind_NODE_GLOBAL, x.Type(), x.Pos())
		b.out.Nodes[n].Symbol = x.Pkg.Pkg.Path() + "." + x.Name()
		b.globals[x] = n
		return n
	case *ssa.Builtin:
		return none
	case *ssa.Extract:
		if call, ok := x.Tuple.(*ssa.Call); ok {
			if si, ok := b.siteIdx[call]; ok {
				n := b.out.Sites[si].Results[x.Index]
				b.nodeOf[v] = n
				return n
			}
		}
	case *ssa.Call:
		if si, ok := b.siteIdx[x]; ok {
			if r := b.out.Sites[si].Results; x.Common().Signature().Results().Len() == 1 {
				b.nodeOf[v] = r[0]
				return r[0]
			}
		}
	}
	if r, ok := b.varReads[v]; ok {
		n := b.versionNode(r)
		b.nodeOf[v] = n
		return n
	}
	if ad, ok := b.addrOf[v]; ok {
		n := b.addressValue(v, ad)
		b.nodeOf[v] = n
		return n
	}
	n := b.local(v.Type(), v.Pos())
	b.nodeOf[v] = n
	return n
}

// addressValue is the node of an address that is used as a value: passed,
// stored or returned. What is written through it has to reach the location.
//
// The address of a struct or of an array is the object itself: it is loaded
// from its holder, and stored back into the holder, so a write to its parts is
// a write to the part of the holder. The address of any other value is a cell: it
// holds the value of the location, and the value that is read out of the cell
// is stored back into the location.
func (b *fb) addressValue(v ssa.Value, ad addr) uint32 {
	if ptrRecord(v.Type()) {
		return b.object(v)
	}
	cell := b.local(v.Type(), v.Pos())
	base, c := b.resolve(ad)
	et := elemOf(v.Type())
	held := b.local(et, v.Pos())
	b.withAccess(v, func() { b.load(base, held, c) })
	b.store(held, cell, cDeref())
	now := b.local(et, v.Pos())
	b.load(cell, now, cDeref())
	b.withAccess(v, func() { b.store(now, base, c) })
	return cell
}

// use is the node that an instruction in block blk reads for v: the value
// itself, or its guarded copy where a branch of a validator call or a
// constant test dominates blk.
func (b *fb) use(v ssa.Value, blk *ssa.BasicBlock) uint32 {
	v = b.seen(v)
	n := b.val(v)
	if n == none {
		return n
	}
	if _, ok := v.(*ssa.Const); ok {
		return n
	}
	for gi, g := range b.regions {
		if !g.head.Dominates(blk) {
			continue
		}
		for ai, a := range g.args {
			if a != v {
				continue
			}
			n = b.guard(n, gi, ai, v.Type())
			break
		}
	}
	for ti, r := range b.tests {
		if r.head.Dominates(blk) && b.testCovers(r, v) {
			n = b.testGuard(n, ti, v.Type())
		}
	}
	return n
}

// guard is the copy of node n that exists only where region gi holds. It
// is the same value, so a write through a reference (a map, an interface, a
// pointer) reaches the object that n names.
func (b *fb) guard(n uint32, gi, arg int, t types.Type) uint32 {
	k := gkey{n, gi}
	if g, ok := b.guarded[k]; ok {
		return g
	}
	r := b.regions[gi]
	g := b.local(t, token.NoPos)
	b.guarded[k] = g
	b.step(&fpb.Step{From: n, To: g, Op: fpb.Op_OP_COPY,
		Guard: &fpb.Guard{Site: r.site, Result: r.res, Outcome: r.out, Arg: uint32(arg)}})
	if sharedContent(t) {
		b.same(n, g)
	}
	return g
}

// resolve gives the object node and content that an address names, at the
// current point of the walk.
func (b *fb) resolve(ad addr) (uint32, *fpb.Content) {
	return b.object(ad.base), ad.c
}

// object is the node of the object that pointer value p points to, now.
func (b *fb) object(p ssa.Value) uint32 {
	if al, ok := p.(*ssa.Alloc); ok {
		if _, ok := b.objs[al]; ok {
			return b.cur[al]
		}
	}
	if c := b.cells[p]; c != nil {
		return b.cellRead(p, c)
	}
	if ad, ok := b.addrOf[p]; ok {
		// pointer to an embedded struct: one object per (holder, field)
		base, c := b.resolve(ad)
		k := memberKey{base, contentKey(c)}
		if n, ok := b.embedded[k]; ok {
			return n
		}
		n := b.local(p.Type(), p.Pos())
		b.embedded[k] = n
		b.withAccess(p, func() {
			b.load(base, n, c)
			b.store(n, base, c)
		})
		return n
	}
	return b.use(p, b.blk)
}

func contentKey(c *fpb.Content) uint32 {
	switch x := c.GetC().(type) {
	case *fpb.Content_Field:
		return x.Field
	}
	return 1 << 30
}

// ---- run ----

func (b *fb) run() {
	fn := b.fn
	// parameters, in order
	hasRecv := fn.Signature.Recv() != nil
	idx := uint32(0)
	for i, p := range fn.Params {
		if i == 0 && hasRecv {
			n := b.newNode(fpb.NodeKind_NODE_RECEIVER, p.Type(), p.Pos())
			b.nodeOf[p] = n
			continue
		}
		n := b.newNode(fpb.NodeKind_NODE_PARAM, p.Type(), p.Pos())
		b.out.Nodes[n].Index = idx
		b.nodeOf[p] = n
		idx++
	}
	for i, fv := range fn.FreeVars {
		n := b.newNode(fpb.NodeKind_NODE_PARAM, fv.Type(), fv.Pos())
		b.out.Nodes[n].Index = idx + uint32(i)
		b.nodeOf[fv] = n
	}
	b.preparePanics(idx)

	b.markDead()
	order := b.blockOrder()
	b.prepareSites(order)
	b.prepareVariables(order)
	b.prepareReturns(order)
	b.prepareObjects(order)
	b.prepareGuards(order)
	b.prepareTests(order)

	for _, blk := range order {
		b.blk, b.first = blk, len(b.out.Steps)
		b.endOrder()
		b.enterBlock(blk)
		again := b.readsAgain(blk)
		for _, in := range blk.Instrs {
			first := len(b.out.Steps)
			b.instr(in)
			again.after(in, first)
		}
		b.stateBlock(blk, order)
	}
	b.finishObjects()
	b.finishVariables()
}

// blockOrder is a pre-order of the dominator tree, then any block that the
// tree does not reach.
func (b *fb) blockOrder() []*ssa.BasicBlock {
	var out []*ssa.BasicBlock
	seen := map[*ssa.BasicBlock]bool{}
	var walk func(*ssa.BasicBlock)
	walk = func(x *ssa.BasicBlock) {
		if seen[x] || b.dead[x] {
			return
		}
		seen[x] = true
		out = append(out, x)
		for _, d := range x.Dominees() {
			walk(d)
		}
	}
	walk(b.fn.Blocks[0])
	for _, x := range b.fn.Blocks {
		walk(x)
	}
	return out
}

// takenEdge is the one successor of blk that can run when the condition of
// blk is a constant or has one outcome in this record (Part.Taken), and nil
// when blk has no such condition. A condition that is read from configuration
// is not a constant.
func (b *fb) takenEdge(blk *ssa.BasicBlock) *ssa.BasicBlock {
	if t := b.part.Taken[blk]; t != nil {
		return t
	}
	if len(blk.Instrs) == 0 || len(blk.Succs) != 2 {
		return nil
	}
	in, ok := blk.Instrs[len(blk.Instrs)-1].(*ssa.If)
	if !ok {
		return nil
	}
	c, ok := in.Cond.(*ssa.Const)
	if !ok || c.Value == nil || c.Value.Kind() != constant.Bool {
		return nil
	}
	if constant.BoolVal(c.Value) {
		return blk.Succs[0]
	}
	return blk.Succs[1]
}

// markDead finds the blocks that no execution reaches when each constant
// condition goes the one way it can. Execution starts at the entry block,
// and after a recovered panic at the Recover block, which has no
// predecessor.
func (b *fb) markDead() {
	reached := map[*ssa.BasicBlock]bool{}
	var walk func(*ssa.BasicBlock)
	walk = func(x *ssa.BasicBlock) {
		if reached[x] {
			return
		}
		reached[x] = true
		if t := b.takenEdge(x); t != nil {
			walk(t)
			return
		}
		for _, s := range x.Succs {
			walk(s)
		}
	}
	walk(b.fn.Blocks[0])
	if b.fn.Recover != nil && b.canRecover() {
		walk(b.fn.Recover)
	}
	b.dead = map[*ssa.BasicBlock]bool{}
	for _, x := range b.fn.Blocks {
		if !reached[x] {
			b.dead[x] = true
			b.p.DeadBlocks++
		}
	}
}

// edgeRuns reports whether control can go from pred to blk.
func (b *fb) edgeRuns(pred, blk *ssa.BasicBlock) bool {
	if b.dead[pred] {
		return false
	}
	t := b.takenEdge(pred)
	return t == nil || t == blk
}

// prepareReturns finds the result components for which the function returns
// more than one value.
func (b *fb) prepareReturns(order []*ssa.BasicBlock) {
	first := map[int]ssa.Value{}
	b.manyResults = map[int]bool{}
	for _, blk := range order {
		ret, ok := blk.Instrs[len(blk.Instrs)-1].(*ssa.Return)
		if !ok {
			continue
		}
		for j, r := range ret.Results {
			r = b.seen(r)
			if _, ok := r.(*ssa.Const); ok {
				continue
			}
			if first[j] == nil {
				first[j] = r
			} else if first[j] != r {
				b.manyResults[j] = true
			}
		}
	}
}

// prepareSites creates a site, with its result nodes, for each call that has a
// CallSite in the CGF, and notes each store to a field of an object.
func (b *fb) prepareSites(order []*ssa.BasicBlock) {
	for _, blk := range order {
		for _, in := range blk.Instrs {
			if st, ok := in.(*ssa.Store); ok {
				if fa, ok := st.Addr.(*ssa.FieldAddr); ok {
					b.fieldStores[fieldStoreKey{fa.X, fa.Field}]++
				}
			}
			ci, ok := in.(ssa.CallInstruction)
			if !ok {
				continue
			}
			cgf, ok := b.sites[ci]
			if !ok || b.isStepBuiltin(ci.Common()) {
				continue
			}
			s := &fpb.Site{CgfSite: cgf}
			switch ci.(type) {
			case *ssa.Go:
				s.Kind = fpb.SiteKind_SITE_GO
			case *ssa.Defer:
				s.Kind = fpb.SiteKind_SITE_DEFER
			}
			if pp := in.Pos(); pp.IsValid() && b.fn.Prog != nil {
				p := b.fn.Prog.Fset.Position(pp)
				s.Line, s.Col = uint32(p.Line), uint32(p.Column)
			}
			si := uint32(len(b.out.Sites))
			b.out.Sites = append(b.out.Sites, s)
			b.siteIdx[ci] = si
			if v := ci.Value(); v != nil {
				for j, rt := range resultTypes(v.Type()) {
					n := b.newNode(fpb.NodeKind_NODE_RESULT, rt, in.Pos())
					b.out.Nodes[n].Site = si
					b.out.Nodes[n].Index = uint32(j)
					s.Results = append(s.Results, n)
				}
			}
			b.panicResult(ci, s, si)
			b.prepareMethods(ci, s)
			b.prepareAnswer(ci, s, si)
			b.prepareSent(ci, s)
		}
	}
}

func resultTypes(t types.Type) []types.Type {
	if tup, ok := t.(*types.Tuple); ok {
		out := make([]types.Type, tup.Len())
		for i := range out {
			out[i] = tup.At(i).Type()
		}
		return out
	}
	return []types.Type{t}
}

// isStepBuiltin: builtins whose effect Flow IR states as steps, not as a site.
func (b *fb) isStepBuiltin(cc *ssa.CallCommon) bool {
	if cc.IsInvoke() {
		return false
	}
	bi, ok := cc.Value.(*ssa.Builtin)
	if !ok {
		return false
	}
	switch bi.Name() {
	case "append", "copy", "len", "cap", "min", "max":
		return true
	}
	return false
}
