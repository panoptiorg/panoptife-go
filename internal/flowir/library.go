package flowir

import (
	"crypto/sha256"
	"fmt"

	"golang.org/x/tools/go/ssa"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
	"github.com/panoptiorg/panoptife-go/internal/hash"
)

// A program can hold a library function as a value: `var clean = strings.ToLower`,
// `apply(strings.ToLower, x)`, `f := replacer.Replace`. The library function has
// no record, and the value names it only by its iid, so a reader cannot tell
// what a call of the value does. With HasRecord set, such a value names a small
// record of its own: a function with the same parameters that calls the library
// function directly. All that is known about a direct call then holds for a call
// of the value. A package has one such record for each library function that it
// uses in this way. The record has the file and the line of the first function
// that does.

// libraryValue is a record that AddLibraryValues writes.
type libraryValue struct {
	fn    *ssa.Function
	call  *ssa.CallCommon // the call in a wrapper that the compiler made, else nil
	info  FuncInfo
	iidOf IIDFunc
}

// valueIID is the iid that a function value names.
func (b *fb) valueIID(fn *ssa.Function) []byte {
	p := b.p
	iid := b.iidOf(fn)
	if p.HasRecord == nil || p.HasRecord(fn) || fn.Parent() != nil {
		return iid
	}
	if v, ok := p.libraryIdx[fn]; ok {
		return p.library[v].info.IID
	}
	call, ok := wrappedCall(fn)
	if !ok {
		return iid
	}
	h := sha256.New()
	fmt.Fprintf(h, "value in %s\n", p.pb.Package)
	h.Write(iid)
	v := libraryValue{fn: fn, call: call, iidOf: b.iidOf, info: FuncInfo{
		IID: h.Sum(nil), Symbol: hash.FQN(fn) + "$value", File: b.info.File, Line: b.info.Line,
	}}
	if p.libraryIdx == nil {
		p.libraryIdx = map[*ssa.Function]int{}
	}
	p.libraryIdx[fn] = len(p.library)
	p.library = append(p.library, v)
	return v.info.IID
}

// wrappedCall is the call that fn runs when the compiler made fn for a method
// value or a method expression, and nil for a function that is declared. Not
// ok: the call is not known.
func wrappedCall(fn *ssa.Function) (call *ssa.CallCommon, ok bool) {
	if fn.Synthetic == "" || fn.Origin() != nil {
		return nil, fn.Signature.Recv() == nil && len(fn.FreeVars) == 0
	}
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if ci, is := in.(ssa.CallInstruction); is {
				if call != nil {
					return nil, false
				}
				call = ci.Common()
			}
		}
	}
	return call, call != nil && (call.IsInvoke() || call.StaticCallee() != nil)
}

// AddLibraryValues writes the records of the library functions that the
// functions of the package use as values. Call it once, after all functions are
// added and before Resolve.
func (p *Package) AddLibraryValues() {
	for i := 0; i < len(p.library); i++ {
		if why := p.addLibraryValue(p.library[i]); why != "" {
			p.LibraryFailed = append(p.LibraryFailed, p.library[i].info.Symbol+": "+why)
		}
	}
	p.LibraryValues = len(p.library)
}

func (p *Package) addLibraryValue(v libraryValue) (reason string) {
	ff := p.newFunction(v.info)
	defer func() {
		if r := recover(); r != nil {
			reason = fmt.Sprintf("builder panic: %v", r)
		}
		p.put(ff, v.info, reason)
	}()
	b := newFB(p, v.fn, ff, nil, v.iidOf)
	b.info = v.info
	sig := v.fn.Signature
	var args []uint32
	for i := 0; i < sig.Params().Len(); i++ {
		n := b.newNode(fpb.NodeKind_NODE_PARAM, sig.Params().At(i).Type(), v.fn.Pos())
		b.out.Nodes[n].Index = uint32(i)
		args = append(args, n)
	}
	// the receiver of a method value is captured; a call has it first
	for i, fv := range v.fn.FreeVars {
		n := b.newNode(fpb.NodeKind_NODE_PARAM, fv.Type(), v.fn.Pos())
		b.out.Nodes[n].Index = uint32(sig.Params().Len() + i)
		args = append([]uint32{n}, args...)
	}
	s := &fpb.Site{Dispatch: fpb.Dispatch_DISPATCH_STATIC, Args: args, Line: v.info.Line}
	to := pendingTarget{}
	if v.call != nil && v.call.IsInvoke() {
		s.Dispatch, s.HasReceiver = fpb.Dispatch_DISPATCH_INTERFACE, true
		s.Callee = p.str(v.call.Method.FullName())
	} else {
		fn := v.fn
		if v.call != nil {
			fn = v.call.StaticCallee()
		}
		s.Callee = p.str(hash.FQN(fn))
		to = pendingTarget{iid: v.iidOf(fn), symbol: s.Callee}
		if r := fn.Signature.Recv(); r != nil {
			s.HasReceiver = true
			to.recv = p.receiver(v.fn, r.Type())
		}
		p.targets = append(p.targets, pendingSite{site: s, targets: []pendingTarget{to}})
	}
	b.out.Sites = append(b.out.Sites, s)
	for j := 0; j < sig.Results().Len(); j++ {
		t := sig.Results().At(j).Type()
		n := b.newNode(fpb.NodeKind_NODE_RESULT, t, v.fn.Pos())
		b.out.Nodes[n].Index = uint32(j)
		s.Results = append(s.Results, n)
		b.move(n, b.retNode(j), t, t)
	}
	if v.call != nil && v.call.IsInvoke() {
		for _, stream := range p.API.Streams(v.call.Value.Type()) {
			s.Stated = b.streamSteps(stream, v.call.Method.Name(), args[0], s) || s.Stated
		}
		b.calledMethod(v.call, s)
	}
	ff.Body = fpb.BodyState_BODY_ANALYSED
	return ""
}
