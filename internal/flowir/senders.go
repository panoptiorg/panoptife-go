package flowir

import (
	"go/token"
	"go/types"
	"slices"

	"golang.org/x/tools/go/ssa"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
	"github.com/panoptiorg/panoptife-go/internal/frameworks"
	"github.com/panoptiorg/panoptife-go/internal/hash"
)

// A function of the program can send a request for its callers:
//
//	func (c *Client) do(method, path string, in, out any) error {
//		req, err := http.NewRequest(method, c.base+path, encode(in))
//		…
//	}
//
// Only the caller knows the method and the path. So this file reads the
// function with the arguments of one call, and states one more site at the
// call. It has the contract, the values of the caller that go out, and what the
// call gets of the answer. The call itself still runs the code of the function.

// senderDepth is how many functions stand between the caller and the library.
const senderDepth = 4

// mostSends: a function with more requests than this, also in the functions that
// it calls, is no way to send one.
const mostSends = 6

// scope is a function that runs with the arguments of one call. nil is the
// function whose facts are made.
type scope struct {
	fn *ssa.Function
	// args are the values of the parameters, in the scope up. A call that says
	// nothing about them has none.
	args []ssa.Value
	up   *scope
}

// value follows a parameter to the value that the caller gives for it.
func (s *scope) value(v ssa.Value) (ssa.Value, *scope) {
	for s != nil && s.args != nil {
		p, ok := v.(*ssa.Parameter)
		if !ok {
			break
		}
		i := parameterIndex(s.fn, p)
		if i < 0 || i >= len(s.args) {
			break
		}
		v, s = s.args[i], s.up
	}
	return v, s
}

// depth is how many calls stand between the scope and the function whose facts are made.
func (s *scope) depth() int {
	n := 0
	for ; s != nil; s = s.up {
		n++
	}
	return n
}

// firstResults are the values that fn returns as its first result.
func firstResults(fn *ssa.Function) []ssa.Value {
	var out []ssa.Value
	for _, blk := range fn.Blocks {
		for _, in := range blk.Instrs {
			ret, ok := in.(*ssa.Return)
			if !ok || len(ret.Results) == 0 {
				continue
			}
			if stored := storesOf(ret.Results[0]); stored != nil {
				out = append(out, stored...) // a named result
			} else {
				out = append(out, ret.Results[0])
			}
		}
	}
	return out
}

// storesOf are the values that the variable gets, when v reads a variable.
func storesOf(v ssa.Value) []ssa.Value {
	u, ok := v.(*ssa.UnOp)
	if !ok || u.Op != token.MUL {
		return nil
	}
	al, ok := u.X.(*ssa.Alloc)
	if !ok || al.Referrers() == nil {
		return nil
	}
	var out []ssa.Value
	for _, r := range *al.Referrers() {
		if st, ok := r.(*ssa.Store); ok && st.Addr == al {
			out = append(out, st.Val)
		}
	}
	return out
}

func parameterIndex(fn *ssa.Function, p *ssa.Parameter) int {
	for i, x := range fn.Params {
		if x == p {
			return i
		}
	}
	return -1
}

// eval gives texts with the values of the parameters.
func (s *scope) eval(q *Senders) frameworks.Eval {
	e := frameworks.Eval{Field: q.fields.Of, Format: true}
	if s != nil {
		e.Param = func(x *ssa.Parameter) (frameworks.Str, bool) {
			v, up := s.value(x)
			if v == ssa.Value(x) {
				return frameworks.Str{}, false
			}
			return up.eval(q).Of(v), true
		}
	}
	return e
}

// scoped is a value and the scope in which it stands.
type scoped struct {
	v ssa.Value
	s *scope
}

// send is a call in a function that sends a request: with the library, or with
// another function of the program.
type send struct {
	ci  ssa.CallInstruction
	own *ssa.Function
}

// Senders knows the requests that the functions of the program send for their
// callers.
type Senders struct {
	hasRecord func(*ssa.Function) bool
	fields    *frameworks.Fields // the texts that the fields of structs hold
	senders   map[*ssa.Function]*sender
	// through has the requests that a call sends by a function of the program
	through map[ssa.CallInstruction][]*through
	// sent are the calls that make a request, when the contract is at the call that sends it
	sent map[*ssa.Call]bool
}

// NewSenders reads fns, the functions with a record of their own.
func NewSenders(fns []*ssa.Function, hasRecord func(*ssa.Function) bool) *Senders {
	q := &Senders{
		hasRecord: hasRecord,
		fields:    frameworks.BuildFields(fns),
		senders:   map[*ssa.Function]*sender{},
		through:   map[ssa.CallInstruction][]*through{},
		sent:      map[*ssa.Call]bool{},
	}
	for _, fn := range fns {
		for _, blk := range fn.Blocks {
			for _, in := range blk.Instrs {
				ci, ok := in.(ssa.CallInstruction)
				if !ok {
					continue
				}
				if q.sentRequest(ci.Common()) != nil {
					if r, ok := q.httpRequest(nil, ci); ok {
						if _, _, ok := contractOf(r.in.eval(q), r.call, r.args); ok {
							q.sent[r.made] = true
						}
					}
				}
				if all := q.sentBy(ci); len(all) > 0 {
					q.through[ci] = all
					for _, t := range all {
						if t.made != nil {
							q.sent[t.made] = true
						}
					}
				}
			}
		}
	}
	return q
}

// sender is what a function of the program sends.
type sender struct {
	sends []send
	// requests is how many requests they send, through all functions
	requests int
}

// through is the request that a call sends by a function of the program.
type through struct {
	contract, host string
	request
	// site is the site for it, and gives is what the call gets of the answer
	site  *fpb.Site
	gives given
}

// given is the part of an answer in the result of a call.
type given struct {
	how answerKind
	// out are the variables that get the answer, and that the function does not make
	out []scoped
}

type answerKind uint8

const (
	noAnswer answerKind = iota
	answerResponse
	answerText  // the bytes or the text of the body
	answerValue // the value that the body describes
)

// sentFor begins the name of the site for a request that a function of the
// program sends for its caller.
const sentFor = "<request>:"

// isHost: not only a name such as {ORDERS_URL}.
func isHost(host string) bool { return host != "" && host[0] != '{' }

// reach is the value of the function whose facts are made that the value holds:
// id for url.PathEscape(id). False: there is none.
func (x scoped) reach(depth int) (ssa.Value, bool) {
	v, in := x.s.value(x.v)
	if _, isConst := v.(*ssa.Const); in == nil || isConst {
		return v, true
	}
	if depth > traceDepth {
		return v, false
	}
	var parts []ssa.Value
	switch y := v.(type) {
	case *ssa.Call:
		parts = y.Call.Args
	case *ssa.Convert:
		parts = []ssa.Value{y.X}
	case *ssa.ChangeType:
		parts = []ssa.Value{y.X}
	case *ssa.MakeInterface:
		parts = []ssa.Value{y.X}
	case *ssa.Extract:
		parts = []ssa.Value{y.Tuple}
	}
	for _, part := range parts {
		if found, ok := (scoped{part, in}).reach(depth + 1); ok {
			if _, isConst := found.(*ssa.Const); !isConst {
				return found, true
			}
		}
	}
	return v, false
}

func isNil(v ssa.Value) bool {
	c, ok := v.(*ssa.Const)
	return ok && c.Value == nil
}

func (q *Senders) hasCode(fn *ssa.Function) bool {
	return fn != nil && len(fn.Blocks) > 0 && q.hasRecord != nil && q.hasRecord(fn)
}

// asksCaller: a text or a request in the arguments comes from a parameter of the
// function, so its callers know more about it.
func asksCaller(args []ssa.Value) bool {
	seen := map[ssa.Value]bool{}
	var asks func(v ssa.Value, depth int) bool
	asks = func(v ssa.Value, depth int) bool {
		if v == nil || seen[v] || depth > traceDepth {
			return false
		}
		seen[v] = true
		if local := frameworks.LocalValue(v); local != nil {
			return asks(local, depth+1)
		}
		switch x := v.(type) {
		case *ssa.Parameter:
			return isText(x.Type()) || isRequest(x.Type())
		case *ssa.BinOp:
			return asks(x.X, depth+1) || asks(x.Y, depth+1)
		case *ssa.Extract:
			return asks(x.Tuple, depth+1)
		case *ssa.MakeInterface:
			return asks(x.X, depth+1)
		case *ssa.Convert:
			return asks(x.X, depth+1)
		case *ssa.ChangeType:
			return asks(x.X, depth+1)
		case *ssa.Slice:
			elems, _ := frameworks.SliceElems(x)
			return slices.ContainsFunc(elems, func(e ssa.Value) bool { return asks(e, depth+1) })
		case *ssa.Call:
			return slices.ContainsFunc(x.Call.Args, func(a ssa.Value) bool { return asks(a, depth+1) })
		}
		return false
	}
	return slices.ContainsFunc(args, func(a ssa.Value) bool {
		return (isText(a.Type()) || isRequest(a.Type())) && asks(a, 0)
	})
}

func isText(t types.Type) bool {
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Info()&types.IsString != 0
}

func isRequest(t types.Type) bool { return isNamed(pointee(t), "net/http", "Request") }

// senderOf finds the calls in fn that send a request about which the callers of
// fn know more.
func (q *Senders) senderOf(fn *ssa.Function) *sender {
	if known, ok := q.senders[fn]; ok {
		return known
	}
	out := &sender{}
	q.senders[fn] = out // for a function that calls itself
	var sends []send
	requests := 0
	for _, blk := range fn.Blocks {
		for _, in := range blk.Instrs {
			ci, ok := in.(ssa.CallInstruction)
			if !ok || !asksCaller(ci.Common().Args) {
				continue
			}
			if call, _, ok := frameworks.MatchClientCall(ci.Common()); ok && !call.Builds() || q.sentRequest(ci.Common()) != nil {
				sends = append(sends, send{ci: ci})
				requests++
			} else if own := ci.Common().StaticCallee(); own != fn && q.hasCode(own) && len(q.senderOf(own).sends) > 0 {
				sends = append(sends, send{ci: ci, own: own})
				requests += q.senderOf(own).requests
			}
		}
	}
	if requests <= mostSends {
		out.sends, out.requests = sends, requests
	}
	return out
}

// sentBy are the requests that the call sends by a function of the program, when
// the call says more about them than this function says.
func (q *Senders) sentBy(ci ssa.CallInstruction) []*through {
	fn := ci.Common().StaticCallee()
	if !q.hasCode(fn) {
		return nil
	}
	var out []*through
	seen := map[string]bool{}
	for _, t := range q.follow(&scope{fn: fn, args: ci.Common().Args}, 0) {
		if !seen[t.contract] {
			seen[t.contract] = true
			out = append(out, t)
		}
	}
	return out
}

func (q *Senders) follow(s *scope, depth int) []*through {
	if depth > senderDepth {
		return nil
	}
	var out []*through
	for _, x := range q.senderOf(s.fn).sends {
		if x.own != nil {
			for _, t := range q.follow(&scope{fn: x.own, args: x.ci.Common().Args, up: s}, depth+1) {
				t.gives = q.givesOf(s, x.ci, t.gives)
				out = append(out, t)
			}
			continue
		}
		r, ok := q.httpRequest(s, x.ci)
		if !ok {
			continue
		}
		contract, host, ok := contractOf(r.in.eval(q), r.call, r.args)
		if !ok {
			continue
		}
		if a, ok := q.httpRequest(s.alone(), x.ci); ok {
			alone, aloneHost, known := contractOf(a.in.eval(q), a.call, a.args)
			if known && alone == contract && (aloneHost == host || !isHost(host)) {
				continue
			}
		}
		t := &through{contract: contract, host: host, request: r}
		t.gives = q.givesOf(s, x.ci, given{how: answerResponse})
		out = append(out, t)
	}
	return out
}

// alone is the same way without what the first call says.
func (s *scope) alone() *scope {
	if s == nil {
		return nil
	}
	if s.up == nil {
		return &scope{fn: s.fn}
	}
	return &scope{fn: s.fn, args: s.args, up: s.up.alone()}
}

// ---- the answer ----

// givesOf says what the function of the scope gives of the answer that the call
// ci in it gets.
func (q *Senders) givesOf(s *scope, ci ssa.CallInstruction, got given) given {
	var out given
	a := &answers{s: s, ci: ci, got: got}
	for _, v := range got.out {
		if v.s == s {
			a.decoded = append(a.decoded, v.v)
		} else {
			out.out = append(out.out, v)
		}
	}
	for _, blk := range s.fn.Blocks {
		for _, in := range blk.Instrs {
			x, ok := in.(ssa.CallInstruction)
			if !ok {
				continue
			}
			if text, to := decodes(x.Common()); to != nil && a.kind(text, 0) != noAnswer {
				if to := (scoped{to, s}).plain(); to.s == s {
					a.decoded = append(a.decoded, to.v)
				} else {
					out.out = append(out.out, to)
				}
			}
		}
	}
	if len(out.out) > 0 {
		return out // the text is read, also when the function returns the response
	}
	for _, v := range firstResults(s.fn) {
		if how := a.kind(v, 0); how != noAnswer {
			out.how = how
			break
		}
	}
	return out
}

type answers struct {
	s       *scope
	ci      ssa.CallInstruction
	got     given
	decoded []ssa.Value // the variables that get the decoded answer
}

// kind says how the value holds the answer.
func (a *answers) kind(v ssa.Value, depth int) answerKind {
	if v == nil || depth > traceDepth {
		return noAnswer
	}
	if call := a.ci.Value(); call != nil && v == ssa.Value(call) {
		return a.got.how
	}
	for _, d := range a.decoded {
		if v == d {
			return answerValue
		}
	}
	if local := frameworks.LocalValue(v); local != nil {
		if how := a.kind(local, depth+1); how != noAnswer {
			return how
		}
	}
	next := func(x ssa.Value) answerKind { return a.kind(x, depth+1) }
	switch x := v.(type) {
	case *ssa.Extract:
		if x.Index == 0 {
			return next(x.Tuple)
		}
	case *ssa.MakeInterface:
		return next(x.X)
	case *ssa.ChangeInterface:
		return next(x.X)
	case *ssa.ChangeType:
		return next(x.X)
	case *ssa.Convert:
		return next(x.X)
	case *ssa.UnOp:
		if x.Op != token.MUL {
			return noAnswer
		}
		if f, ok := x.X.(*ssa.FieldAddr); ok {
			// resp.Body
			if next(f.X) == answerResponse && fieldAt(f.X.Type(), f.Field).Name() == "Body" {
				return answerText
			}
			return noAnswer
		}
		for _, v := range storesOf(x) {
			if how := next(v); how != noAnswer {
				return how
			}
		}
		return next(x.X)
	case *ssa.Phi:
		for _, e := range x.Edges {
			if how := next(e); how != noAnswer {
				return how
			}
		}
	case *ssa.Call:
		for _, c := range readers {
			if frameworks.MatchCallee(x.Common(), c.pkgs, "", c.name) && next(x.Call.Args[0]) != noAnswer {
				return answerText
			}
		}
	}
	return noAnswer
}

// decodes: the call reads the value of a text into a variable, as
// json.Unmarshal(text, &v) and json.NewDecoder(reader).Decode(&v) do.
func decodes(cc *ssa.CallCommon) (text, to ssa.Value) {
	f := cc.StaticCallee()
	if f == nil || len(cc.Args) != 2 {
		return nil, nil
	}
	switch f.Name() {
	case "Unmarshal":
		if f.Signature.Recv() == nil {
			return cc.Args[0], cc.Args[1]
		}
	case "Decode":
		if made, ok := cc.Args[0].(*ssa.Call); ok && len(made.Call.Args) == 1 {
			if n := made.Call.StaticCallee(); n != nil && n.Name() == "NewDecoder" {
				return made.Call.Args[0], cc.Args[1]
			}
		}
	}
	return nil, nil
}

// plain is the value that an interface holds, in the function that makes it.
func (x scoped) plain() scoped {
	for {
		x.v, x.s = x.s.value(x.v)
		switch y := x.v.(type) {
		case *ssa.MakeInterface:
			x.v = y.X
		case *ssa.ChangeInterface:
			x.v = y.X
		default:
			return x
		}
	}
}

// ---- the site ----

// throughs are the requests of Senders.through, for the sites of this function.
func (p *Package) throughs(ci ssa.CallInstruction) []*through {
	if !p.Requests {
		return nil
	}
	var out []*through
	for _, t := range p.Senders.through[ci] {
		own := *t
		out = append(out, &own)
	}
	return out
}

// prepareSent makes the sites of the requests that the call sends by a function
// of the program. The walk gives them the arguments.
func (b *fb) prepareSent(ci ssa.CallInstruction, of *fpb.Site) {
	for _, t := range b.p.throughs(ci) {
		t.site = &fpb.Site{CgfSite: of.CgfSite, Kind: of.Kind, Line: of.Line, Col: of.Col}
		si := uint32(len(b.out.Sites))
		b.out.Sites = append(b.out.Sites, t.site)
		if t.gives.how == answerResponse || t.gives.how == answerText {
			b.prepareDecoded(ci, t.site, si, t.gives.how)
		}
		if ty := t.resultType(ci); ty != nil && len(t.site.Results) == 0 {
			n := b.newNode(fpb.NodeKind_NODE_RESULT, ty, ci.Pos())
			b.out.Nodes[n].Site = si
			t.site.Results = append(t.site.Results, n)
		}
		if b.throughs == nil {
			b.throughs = map[ssa.CallInstruction][]*through{}
		}
		b.throughs[ci] = append(b.throughs[ci], t)
	}
}

// resultType is the type of the answer for the caller. nil: it gets none.
func (t *through) resultType(ci ssa.CallInstruction) types.Type {
	if results := ci.Common().Signature().Results(); t.gives.how != noAnswer && results.Len() > 0 {
		return results.At(0).Type()
	}
	for _, x := range t.gives.out {
		if p, ok := x.v.Type().Underlying().(*types.Pointer); ok {
			return p
		}
	}
	return nil
}

func (b *fb) sentThrough(ci ssa.CallInstruction) {
	for _, t := range b.throughs[ci] {
		s := t.site
		s.Dispatch = fpb.Dispatch_DISPATCH_STATIC
		s.Callee = b.p.str(sentFor + hash.FQN(ci.Common().StaticCallee()))
		s.Rpc = b.p.str(t.contract)
		if t.host != "" {
			s.Host = b.p.str(t.host)
		}
		b.addressParts(scoped{t.args[t.call.URLArg], t.in}, s)
		if i := t.call.BodyArg(); i >= 0 {
			body, before := (scoped{t.args[i], t.in}), len(s.Request)
			b.encodedParts(body, placeBody, s)
			if v, ok := body.reach(0); ok && len(s.Request) == before && !isNil(v) {
				// a text that the caller has
				s.Request = append(s.Request, b.p.part(b.fn, uint32(len(s.Args)), nil, placeBody))
				s.Args = append(s.Args, b.in(v))
			}
		}
		b.stateCall(s)
		if !b.readsAnswer(s) && len(s.Results) > 0 {
			b.answerThrough(ci, t)
		}
	}
}

// answerThrough states where the caller has the answer: in the result of its
// call, or in a variable that it gave to it.
func (b *fb) answerThrough(ci ssa.CallInstruction, t *through) {
	s, result := t.site, t.site.Results[0]
	add := func(path ...*fpb.Content) {
		part := b.p.part(b.fn, 0, path, placeBody)
		if ty := t.resultType(ci); t.gives.how != answerResponse && t.gives.how != answerText {
			b.p.sent(b.fn, ty, messageDepth)
			part.Type = b.p.typeEntry(b.fn, elementOf(ty))
		}
		s.Response = append(s.Response, part)
	}
	if t.gives.how != noAnswer {
		if t.gives.how == answerResponse {
			add(cField(b.p.field(b.p.typ("net/http.Response"), "Body", "")))
		} else {
			add()
		}
		own := b.out.Sites[b.siteIdx[ci]].Results
		ty := ci.Common().Signature().Results().At(0).Type()
		if len(own) > 0 {
			b.move(result, own[0], ty, ty)
		}
		return
	}
	add()
	for _, x := range t.gives.out {
		b.fill(result, x.v, ci.Pos())
	}
}
