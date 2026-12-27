package flowir

import (
	"go/token"
	"go/types"

	"golang.org/x/tools/go/ssa"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
	"github.com/panoptiorg/panoptife-go/internal/frameworks"
)

// A function that reads the text of an answer only to decode it into variables
// knows the names in the answer:
//
//	err := json.NewDecoder(resp.Body).Decode(&user)
//
// Then the site of the request has one more result for each variable, with the
// type of the variable, and the call that decodes gives it to the variable. So
// user.Name gets the part "name" of the answer, and not all parts.

// decodedAnswer is an answer of the site for the variable of a call that decodes.
type decodedAnswer struct {
	node   uint32
	result uint32
	to     ssa.Value
}

// prepareAnswer adds them for a call of the library that sends a request.
func (b *fb) prepareAnswer(ci ssa.CallInstruction, s *fpb.Site, si uint32) {
	if !b.p.Requests {
		return
	}
	r, ok := b.p.Senders.httpRequest(nil, ci)
	if !ok || r.ready == nil && r.call.Builds() {
		return
	}
	if _, _, ok := contractOf(r.in.eval(b.p.Senders), r.call, r.args); ok {
		b.prepareDecoded(ci, s, si, answerResponse)
	}
}

// prepareDecoded adds the results for the site at index si, which gives the
// answer of ci as its first result.
func (b *fb) prepareDecoded(ci ssa.CallInstruction, s *fpb.Site, si uint32, how answerKind) {
	call, ok := ci.(*ssa.Call)
	if !ok {
		return
	}
	r := &reader{seen: map[ssa.Value]bool{}}
	if call.Common().Signature().Results().Len() == 1 {
		r.read(call, how)
	} else {
		for _, x := range *call.Referrers() {
			if e, ok := x.(*ssa.Extract); ok && e.Index == 0 {
				r.read(e, how)
			}
		}
	}
	if r.other {
		return
	}
	for _, d := range r.decodes {
		_, to := decodes(d.Common())
		to = scoped{v: to}.plain().v
		if _, ok := to.Type().Underlying().(*types.Pointer); !ok {
			return
		}
	}
	for _, d := range r.decodes {
		_, to := decodes(d.Common())
		to = scoped{v: to}.plain().v
		n := b.newNode(fpb.NodeKind_NODE_RESULT, to.Type(), ci.Pos())
		b.out.Nodes[n].Site = si
		b.out.Nodes[n].Index = uint32(len(s.Results))
		if b.reads == nil {
			b.reads = map[ssa.CallInstruction][]decodedAnswer{}
			b.decoded = map[*fpb.Site][]decodedAnswer{}
		}
		answer := decodedAnswer{node: n, result: uint32(len(s.Results)), to: to}
		b.reads[d] = append(b.reads[d], answer)
		b.decoded[s] = append(b.decoded[s], answer)
		s.Results = append(s.Results, n)
	}
}

// readsAnswer states the parts of the results of prepareDecoded. False: there are none.
func (b *fb) readsAnswer(s *fpb.Site) bool {
	for _, d := range b.decoded[s] {
		b.p.sent(b.fn, d.to.Type(), messageDepth)
		part := b.p.part(b.fn, d.result, nil, placeBody)
		part.Type = b.p.typeEntry(b.fn, elementOf(d.to.Type()))
		s.Response = append(s.Response, part)
	}
	return len(b.decoded[s]) > 0
}

// decodedAnswers gives the answers to the variables of the call that decodes.
func (b *fb) decodedAnswers(ci ssa.CallInstruction) {
	for _, d := range b.reads[ci] {
		b.fill(d.node, d.to, ci.Pos())
	}
}

// fill writes the value that the pointer from points to into the variable at to.
func (b *fb) fill(from uint32, to ssa.Value, pos token.Pos) {
	p, ok := to.Type().Underlying().(*types.Pointer)
	if !ok {
		return
	}
	if ptrRecord(p) {
		b.move(from, b.in(to), p, p)
		return
	}
	held := b.local(p.Elem(), pos)
	b.load(from, held, cDeref())
	b.store(held, b.in(to), cDeref())
}

// reader follows an answer to the calls that decode it.
type reader struct {
	seen    map[ssa.Value]bool
	decodes []ssa.CallInstruction
	// other: the function does more with the text than decode it
	other bool
}

// read follows the uses of a value that holds the answer.
func (r *reader) read(v ssa.Value, how answerKind) {
	if r.seen[v] || v.Referrers() == nil {
		return
	}
	r.seen[v] = true
	for _, use := range *v.Referrers() {
		switch x := use.(type) {
		case *ssa.DebugRef, *ssa.If:
		case *ssa.BinOp:
			if x.Op != token.EQL && x.Op != token.NEQ {
				r.other = true
			}
		case *ssa.FieldAddr:
			if how == answerResponse && fieldAt(x.X.Type(), x.Field).Name() == "Body" {
				r.variable(x, answerText)
			}
		case *ssa.Store:
			if al, ok := x.Addr.(*ssa.Alloc); ok && x.Val == v {
				r.variable(al, how)
			} else {
				r.other = true
			}
		case *ssa.Extract:
			if x.Index == 0 {
				r.read(x, how)
			}
		case *ssa.Phi:
			r.read(x, how)
		case *ssa.ChangeInterface:
			r.read(x, how)
		case *ssa.MakeInterface:
			r.read(x, how)
		case ssa.CallInstruction:
			r.call(x, v, how)
		default:
			r.other = true
		}
	}
}

// variable follows the reads of the variable at addr.
func (r *reader) variable(addr ssa.Value, how answerKind) {
	if r.seen[addr] || addr.Referrers() == nil {
		return
	}
	r.seen[addr] = true
	for _, use := range *addr.Referrers() {
		switch x := use.(type) {
		case *ssa.UnOp:
			r.read(x, how)
		case *ssa.Store:
			if x.Val == addr {
				r.other = true
			}
		case *ssa.DebugRef:
		case *ssa.MakeClosure:
			for i, held := range x.Bindings {
				if held == addr {
					r.variable(x.Fn.(*ssa.Function).FreeVars[i], how)
				}
			}
		default:
			r.other = true
		}
	}
}

func (r *reader) call(ci ssa.CallInstruction, v ssa.Value, how answerKind) {
	cc := ci.Common()
	if cc.IsInvoke() && cc.Value == v && cc.Method.Name() == "Close" {
		return
	}
	if text, _ := decodes(cc); text == v {
		r.decodes = append(r.decodes, ci)
		return
	}
	if b, ok := cc.Value.(*ssa.Builtin); ok && b.Name() == "len" {
		return
	}
	made, ok := ci.(*ssa.Call)
	if !ok || how != answerText {
		r.other = true
		return
	}
	for _, c := range readers {
		if frameworks.MatchCallee(cc, c.pkgs, "", c.name) {
			r.read(made, how)
			return
		}
	}
	if f := cc.StaticCallee(); f != nil && f.Name() == "NewDecoder" && len(cc.Args) == 1 {
		r.decoder(made)
		return
	}
	r.other = true
}

// decoder follows the uses of a decoder.
func (r *reader) decoder(made *ssa.Call) {
	for _, use := range *made.Referrers() {
		ci, ok := use.(ssa.CallInstruction)
		if !ok {
			if _, ok := use.(*ssa.DebugRef); !ok {
				r.other = true
			}
			continue
		}
		if _, to := decodes(ci.Common()); to != nil {
			r.decodes = append(r.decodes, ci)
		} else if f := ci.Common().StaticCallee(); f == nil || f.Name() != "UseNumber" && f.Name() != "DisallowUnknownFields" {
			r.other = true
		}
	}
}

// readers are the functions that give the text of a reader back, or a reader of
// the same text.
var readers = []struct {
	pkgs []string
	name string
}{
	{[]string{"io", "io/ioutil"}, "ReadAll"},
	{[]string{"io"}, "LimitReader"},
	{[]string{"io"}, "NopCloser"},
	{[]string{"bytes"}, "NewReader"},
	{[]string{"bufio"}, "NewReader"},
}
