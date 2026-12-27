package flowir

import (
	"go/token"
	"go/types"
	"slices"

	"golang.org/x/tools/go/ssa"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

func isBasic(t types.Type) bool {
	if t == nil {
		return false
	}
	_, ok := t.Underlying().(*types.Basic)
	return ok
}

func isString(t types.Type) bool {
	if t == nil {
		return false
	}
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Info()&types.IsString != 0
}

func (b *fb) in(v ssa.Value) uint32 { return b.use(v, b.blk) }

// instr states the data flow of one SSA instruction.
func (b *fb) instr(in ssa.Instruction) {
	if breaksOrder(in) {
		b.endOrder()
	}
	b.at = b.accessAt(in)
	defer func() { b.at = token.NoPos }()
	switch x := in.(type) {
	case *ssa.Alloc:
		b.val(x)
	case *ssa.Phi:
		n := b.val(x)
		for i, e := range x.Edges {
			if !b.edgeRuns(x.Block().Preds[i], x.Block()) {
				continue
			}
			from := b.use(e, x.Block().Preds[i])
			first := len(b.out.Steps)
			b.move(from, n, e.Type(), x.Type())
			b.stateWay(b.out.Steps[first:], x.Block().Preds[i])
		}
	case *ssa.Call:
		b.call(x)
	case *ssa.Go:
		b.call(x)
	case *ssa.Defer:
		b.call(x)
	case *ssa.BinOp:
		n := b.val(x)
		how := fpb.DeriveHow_DERIVE_ARITH
		switch x.Op {
		case token.EQL, token.NEQ, token.LSS, token.LEQ, token.GTR, token.GEQ:
			how = fpb.DeriveHow_DERIVE_COMPARE
		case token.ADD:
			if isString(x.Type()) {
				how = fpb.DeriveHow_DERIVE_CONCAT
			}
		}
		b.derive(b.in(x.X), n, how)
		b.derive(b.in(x.Y), n, how)
	case *ssa.UnOp:
		b.unop(x)
	case *ssa.ChangeType:
		b.changeType(x)
	case *ssa.Convert:
		b.derive(b.in(x.X), b.val(x), fpb.DeriveHow_DERIVE_CONVERT)
	case *ssa.MultiConvert:
		b.derive(b.in(x.X), b.val(x), fpb.DeriveHow_DERIVE_CONVERT)
	case *ssa.ChangeInterface:
		b.move(b.in(x.X), b.val(x), x.X.Type(), x.Type())
	case *ssa.MakeInterface:
		b.move(b.in(x.X), b.val(x), x.X.Type(), x.Type())
	case *ssa.SliceToArrayPointer:
		b.move(b.in(x.X), b.val(x), x.X.Type(), x.Type())
	case *ssa.TypeAssert:
		if !x.CommaOk {
			b.move(b.in(x.X), b.val(x), x.X.Type(), x.Type())
		}
	case *ssa.Slice:
		b.derive(b.in(x.X), b.val(x), fpb.DeriveHow_DERIVE_SLICE)
	case *ssa.Field:
		b.load(b.in(x.X), b.val(x), b.fieldContent(x.X.Type(), x.Field))
	case *ssa.FieldAddr:
		b.address(x, addr{x.X, b.fieldContent(x.X.Type(), x.Field)})
	case *ssa.IndexAddr:
		b.address(x, addr{x.X, cElem()})
	case *ssa.Index:
		if isString(x.X.Type()) {
			b.derive(b.in(x.X), b.val(x), fpb.DeriveHow_DERIVE_OTHER)
		} else {
			b.load(b.in(x.X), b.val(x), cElem())
		}
	case *ssa.Lookup:
		if x.CommaOk {
			break
		}
		if _, isMap := x.X.Type().Underlying().(*types.Map); isMap {
			b.load(b.in(x.X), b.val(x), b.mapContent(x.Index))
		} else {
			b.derive(b.in(x.X), b.val(x), fpb.DeriveHow_DERIVE_OTHER)
		}
	case *ssa.MapUpdate:
		m := b.in(x.Map)
		b.store(b.in(x.Value), m, b.mapContent(x.Key))
		b.store(b.in(x.Key), m, cKey())
	case *ssa.Store:
		b.storeInstr(x)
	case *ssa.Send:
		b.store(b.in(x.X), b.in(x.Chan), cElem())
	case *ssa.MakeClosure:
		n := b.val(x)
		fn := x.Fn.(*ssa.Function)
		b.out.Nodes[n].Kind = fpb.NodeKind_NODE_FUNC_REF
		b.out.Nodes[n].Func = IID(b.valueIID(fn))
		if id := b.part.Closures[x]; id != nil {
			b.out.Nodes[n].Func = IID(id)
		}
		for k, bind := range x.Bindings {
			b.store(b.in(bind), n, cCapture(uint32(k)))
		}
		b.capturePending(x, n)
	case *ssa.Extract:
		b.extract(x)
	case *ssa.Return:
		for j, r := range x.Results {
			if b.manyResults[j] {
				// the objects of different return statements are not one object
				b.copyStep(b.in(r), b.retNode(j))
			} else {
				b.move(b.in(r), b.retNode(j), r.Type(), nil)
			}
		}
	case *ssa.Select:
		// the values that its cases receive are read through Extract
		for _, st := range x.States {
			if st.Dir == types.SendOnly {
				b.store(b.in(st.Send), b.in(st.Chan), cElem())
			}
		}
	case *ssa.Range, *ssa.Next:
		// tuples: their components are read through Extract
	case *ssa.MakeSlice, *ssa.MakeMap, *ssa.MakeChan:
		b.val(in.(ssa.Value))
	case *ssa.Panic:
		if b.p.Panics != nil && hasData(x.X) {
			b.panics(b.in(x.X), x)
		}
	case *ssa.If, *ssa.Jump, *ssa.RunDefers, *ssa.DebugRef:
	default:
		// an instruction that Flow IR has no rule for: its result is computed
		// from its operands
		v, ok := in.(ssa.Value)
		if !ok {
			return
		}
		n := b.val(v)
		for _, op := range in.Operands(nil) {
			if op != nil && *op != nil {
				b.derive(b.in(*op), n, fpb.DeriveHow_DERIVE_OTHER)
			}
		}
	}
}

func (b *fb) retNode(j int) uint32 {
	if n, ok := b.rets[j]; ok {
		return n
	}
	var t types.Type
	if rs := b.fn.Signature.Results(); j < rs.Len() {
		t = rs.At(j).Type()
	}
	n := b.newNode(fpb.NodeKind_NODE_RETURN, t, token.NoPos)
	b.out.Nodes[n].Index = uint32(j)
	b.rets[j] = n
	return n
}

func (b *fb) unop(x *ssa.UnOp) {
	switch x.Op {
	case token.MUL:
		b.deref(x)
	case token.ARROW:
		if x.CommaOk {
			return
		}
		b.load(b.in(x.X), b.val(x), cElem())
	case token.NOT:
		b.derive(b.in(x.X), b.val(x), fpb.DeriveHow_DERIVE_OTHER)
	default:
		b.derive(b.in(x.X), b.val(x), fpb.DeriveHow_DERIVE_ARITH)
	}
}

// otherValue states the copies of f: the new value can be another one.
func (b *fb) otherValue(f func()) {
	first := len(b.out.Steps)
	f()
	for _, s := range b.out.Steps[first:] {
		s.OtherValue = b.p.Checks && s.Op == fpb.Op_OP_COPY
	}
}

// address notes what the address x points to. A block before this one can
// have asked for the value of x already, where ways meet:
//
//	for i := range items {
//		if items[i].N > n {
//			best = &items[i]
//
// Its node gets the value now.
func (b *fb) address(x ssa.Value, ad addr) {
	b.addrOf[x] = ad
	if n, ok := b.nodeOf[x]; ok {
		b.move(b.addressValue(x, ad), n, x.Type(), x.Type())
	}
}

// changeType states a conversion that changes the type of a value and not the
// value: chan T to chan<- T, a slice to a named slice type. A value that is a
// reference stays the same object, so a write through the result reaches it.
// A struct has the fields of its new type after it, and each one holds what
// the field at the same place held.
func (b *fb) changeType(x *ssa.ChangeType) {
	from, to := b.in(x.X), b.val(x)
	st, isStruct := x.Type().Underlying().(*types.Struct)
	switch {
	case isBasic(x.Type()) && isBasic(x.X.Type()):
		b.derive(from, to, fpb.DeriveHow_DERIVE_CONVERT)
	case isStruct:
		b.copyStep(from, to)
		for i := range st.NumFields() {
			part := b.local(st.Field(i).Type(), x.Pos())
			b.load(from, part, b.fieldContent(x.X.Type(), i))
			b.store(part, to, b.fieldContent(x.Type(), i))
		}
	default:
		b.move(from, to, x.X.Type(), x.Type())
		if sharedContent(x.Type()) {
			b.same(from, to)
		}
	}
}

// deref reads through a pointer.
func (b *fb) deref(x *ssa.UnOp) {
	n := b.val(x)
	if v := b.vars[x.X]; v != nil {
		if _, ok := b.varReads[x]; !ok {
			b.load(v.cell, n, cDeref())
		}
		return
	}
	if ad, ok := b.addrOf[x.X]; ok {
		base, c := b.resolve(ad)
		if fa, ok := x.X.(*ssa.FieldAddr); ok {
			b.loadBase[x] = base
			if g := b.sharedFieldLoad(fa, base, x); g != none {
				b.copyStep(g, n)
				return
			}
		}
		b.load(base, n, c)
		return
	}
	p := b.object(x.X)
	if isRecord(elemOf(x.X.Type())) {
		// the value copy of a struct or an array is a snapshot
		b.copyStep(p, n)
		return
	}
	b.load(p, n, cDeref())
	// the read took a version of a cell: the version is a copy of the cell,
	// so the value it hands out is the reference that the cell points to, and
	// a write through it must reach every reader of the cell too
	if root := b.in(x.X); root != p && sharedContent(x.Type()) {
		b.store(n, root, cDeref())
	}
}

func (b *fb) storeInstr(st *ssa.Store) {
	v := b.in(st.Val)
	if x := b.vars[st.Addr]; x != nil {
		if x.shown[x.index[st]] {
			b.store(v, x.cell, cDeref())
		}
		return
	}
	if how, ok := b.fmtHow[st]; ok && v != none {
		// a format verb prints only the type name or the address of the value
		n := b.local(st.Val.Type(), st.Pos())
		b.derive(v, n, how)
		v = n
	}
	own := b.cells[st.Addr]
	// the pointer of this store can be equal to any other pointer
	b.endOrder()
	if ad, ok := b.addrOf[st.Addr]; ok {
		if fa, ok := st.Addr.(*ssa.FieldAddr); ok {
			if al := allocOf(fa.X); al != nil {
				if vs, ok := b.objs[al]; ok {
					b.strongStore(vs, st, ad.c, v)
					return
				}
			}
		}
		base, c := b.resolve(ad)
		b.store(v, base, c)
		return
	}
	if al, ok := st.Addr.(*ssa.Alloc); ok && b.objs[al] != nil {
		b.wholeStore(b.objs[al], st, v)
		return
	}
	if isRecord(elemOf(st.Addr.Type())) {
		b.copyStep(v, b.object(st.Addr))
		return
	}
	if wholePointeeWrite(st) && v != none && b.cellWrite(st, v, own) {
		return
	}
	b.store(v, b.object(st.Addr), cDeref())
}

// wholePointeeWrite reports whether st is a must-write of everything its
// pointer points to: the old value of the pointee is gone after it. That
// holds when
//   - the address is a pointer value, not the address of a field or an
//     element, so the write replaces the pointee and not a part of it;
//   - the pointee has no parts: a struct or an array keeps the content that
//     the write does not name;
//   - the pointer names one cell: a pointer that joins several (a phi) writes
//     one of them, and the others keep their value;
//   - the cell is not a package variable: other functions write and read it
//     too, and the store alone does not bound what it holds.
//
// The store is an instruction that runs each time it is reached, so the
// condition of the block needs no check.
func wholePointeeWrite(st *ssa.Store) bool {
	switch st.Addr.(type) {
	case *ssa.FieldAddr, *ssa.IndexAddr, *ssa.Phi, *ssa.Global:
		return false
	}
	elem := elemOf(st.Addr.Type())
	if elem == nil {
		return false
	}
	switch elem.Underlying().(type) {
	case *types.Struct, *types.Array:
		return false
	}
	return true
}

func (b *fb) extract(x *ssa.Extract) {
	switch t := x.Tuple.(type) {
	case *ssa.Call:
		b.val(x)
	case *ssa.TypeAssert:
		if x.Index == 0 {
			b.otherValue(func() { b.move(b.in(t.X), b.val(x), t.X.Type(), x.Type()) })
		}
	case *ssa.Lookup:
		if x.Index == 0 {
			if _, isMap := t.X.Type().Underlying().(*types.Map); isMap {
				b.load(b.in(t.X), b.val(x), b.mapContent(t.Index))
			} else {
				b.derive(b.in(t.X), b.val(x), fpb.DeriveHow_DERIVE_OTHER)
			}
		}
	case *ssa.UnOp:
		if x.Index == 0 {
			b.load(b.in(t.X), b.val(x), cElem())
		}
	case *ssa.Next:
		rng, ok := t.Iter.(*ssa.Range)
		if !ok {
			return
		}
		switch {
		case t.IsString && x.Index == 2:
			b.derive(b.in(rng.X), b.val(x), fpb.DeriveHow_DERIVE_OTHER)
		case !t.IsString && x.Index == 1:
			b.load(b.in(rng.X), b.val(x), cKey())
		case !t.IsString && x.Index == 2:
			b.load(b.in(rng.X), b.val(x), &fpb.Content{C: &fpb.Content_MapValue{MapValue: true}})
		default:
			b.val(x)
		}
	case *ssa.Select:
		k := x.Index - 2
		for _, st := range t.States {
			if st.Dir != types.RecvOnly {
				continue
			}
			if k == 0 {
				b.load(b.in(st.Chan), b.val(x), cElem())
				return
			}
			k--
		}
	}
}

// call states a call site and the builtins that act as steps.
func (b *fb) call(ci ssa.CallInstruction) {
	cc := ci.Common()
	if b.isStepBuiltin(cc) {
		b.builtin(ci, cc)
		return
	}
	if bi, ok := cc.Value.(*ssa.Builtin); ok && bi.Name() == "recover" && ci.Value() != nil {
		b.copyStep(b.recovered, b.val(ci.Value()))
	}
	si, ok := b.siteIdx[ci]
	if !ok {
		return
	}
	s := b.out.Sites[si]
	args := cc.Args
	switch {
	case cc.IsInvoke():
		s.Dispatch = fpb.Dispatch_DISPATCH_INTERFACE
		s.HasReceiver = true
		args = append([]ssa.Value{cc.Value}, cc.Args...)
	default:
		if f, ok := cc.Value.(*ssa.Function); ok {
			s.Dispatch = fpb.Dispatch_DISPATCH_STATIC
			s.HasReceiver = f.Signature.Recv() != nil
		} else if _, ok := cc.Value.(*ssa.Builtin); ok {
			s.Dispatch = fpb.Dispatch_DISPATCH_STATIC
		} else if sc := b.info.Calls[s.CgfSite]; b.p.HasRecord != nil && sc.One != nil && cc.StaticCallee() == nil {
			s.Dispatch = fpb.Dispatch_DISPATCH_STATIC
			s.HasReceiver = sc.One.Signature.Recv() != nil
		} else if name, ok := libraryVariable(cc.Value); ok && !slices.ContainsFunc(sc.Targets, knownFunction) {
			s.Dispatch = fpb.Dispatch_DISPATCH_STATIC
			s.Callee = b.p.str(name)
		} else {
			s.Dispatch = fpb.Dispatch_DISPATCH_FUNC_VALUE
			s.FuncValue = b.in(cc.Value)
		}
	}
	parts := localPath(ci)
	if parts != nil {
		b.localPathStep(ci, parts)
	}
	for _, a := range args {
		if c := b.part.Keys[a]; c != nil {
			a = c
		}
		if parts != nil || b.passesOn(cc, a) {
			s.Args = append(s.Args, b.local(a.Type(), ci.Pos()))
			continue
		}
		s.Args = append(s.Args, b.in(a))
	}
	b.stateLists(ci, args, s)
	b.givePending(ci, s)
	if n, ok := b.panicOf[ci]; ok {
		b.panics(n, ci)
	}
	b.stateCall(s)
	b.streamCall(ci, s)
	b.callTargets(s)
	b.callMethods(ci, s)
	b.calledMethod(cc, s)
	b.request(ci, s)
	b.sentThrough(ci)
	b.decodedAnswers(ci)
}

// libraryVariable gives the name of the package variable that v reads, when the
// program does not hold the code of its package. A library can offer a function
// as a variable:
//
//	var String = ptr.To[string] // k8s.io/utils/pointer
//
// A call through it then has the name of the variable, and a rule can describe
// it like a function.
func libraryVariable(v ssa.Value) (string, bool) {
	load, ok := v.(*ssa.UnOp)
	if !ok || load.Op != token.MUL {
		return "", false
	}
	g, ok := load.X.(*ssa.Global)
	if !ok || g.Pkg == nil {
		return "", false
	}
	if start := g.Pkg.Func("init"); start == nil || start.Blocks != nil {
		return "", false
	}
	return g.String(), true
}

// knownFunction: the target is a function that the front end found, and not the
// entry for the part that is not resolved.
func knownFunction(t CallTarget) bool { return t.Fn != nil }

// callTargets states the callee of a site, as the CGF names it when the site has
// no name yet.
func (b *fb) callTargets(s *fpb.Site) {
	sc, ok := b.info.Calls[s.CgfSite]
	if !ok {
		return
	}
	named := s.Callee != 0 // the variable of a library: it has no target that the program holds
	if s.Dispatch != fpb.Dispatch_DISPATCH_FUNC_VALUE && !named {
		s.Callee = b.p.str(sc.Name)
	}
	if sc.Closed && s.Dispatch == fpb.Dispatch_DISPATCH_INTERFACE {
		s.Closed = true
		b.p.addFact(fpb.FactKind_FACT_CLOSED_DISPATCH)
	}
	if sc.Remote && b.p.RemoteSites {
		s.Remote = true
		b.p.RemoteSiteCount++
	}
	if s.Stated || named {
		return
	}
	ps := pendingSite{site: s}
	for _, t := range sc.Targets {
		pt := pendingTarget{iid: t.IID, symbol: b.p.str(t.Symbol)}
		if t.Recv != nil {
			pt.recv = b.p.receiver(b.fn, t.Recv)
		}
		ps.targets = append(ps.targets, pt)
	}
	if len(ps.targets) > 0 {
		b.p.targets = append(b.p.targets, ps)
	}
}

func (b *fb) builtin(ci ssa.CallInstruction, cc *ssa.CallCommon) {
	name := cc.Value.(*ssa.Builtin).Name()
	v := ci.Value()
	if v == nil {
		return
	}
	n := b.val(v)
	switch name {
	case "len", "cap":
		b.derive(b.in(cc.Args[0]), n, fpb.DeriveHow_DERIVE_LEN)
	case "append":
		s := b.in(cc.Args[0])
		b.otherValue(func() { b.copyStep(s, n) })
		if len(cc.Args) > 1 {
			b.element(cc.Args[1], n, cc.Args[0].Type())
		}
	case "copy":
		// the result is a count; the effect is on the destination
		if len(cc.Args) == 2 {
			b.element(cc.Args[1], b.in(cc.Args[0]), cc.Args[0].Type())
		}
	case "min", "max":
		// the result is one of the arguments, not changed
		for _, a := range cc.Args {
			b.move(b.in(a), n, a.Type(), v.Type())
		}
	}
}

// element stores the elements of src (a slice, or a string) into the elements
// of dst.
func (b *fb) element(src ssa.Value, dst uint32, dstType types.Type) {
	sn := b.in(src)
	if isString(src.Type()) {
		b.store(sn, dst, cElem())
		return
	}
	var et types.Type
	if sl, ok := dstType.Underlying().(*types.Slice); ok {
		et = sl.Elem()
	}
	e := b.local(et, token.NoPos)
	b.load(sn, e, cElem())
	b.store(e, dst, cElem())
}
