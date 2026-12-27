package flowir

import (
	"go/constant"
	"go/token"
	"go/types"
	"reflect"
	"slices"
	"strings"

	"golang.org/x/tools/go/ssa"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
	"github.com/panoptiorg/panoptife-go/internal/frameworks"
	"github.com/panoptiorg/panoptife-go/internal/hash"
)

// Two services meet at a contract: an HTTP method and path, a GraphQL field, a
// Kafka topic. Both sides write the same text for it. A contract alone does not
// say which value of the caller is which value of the handler, so each side also
// states the parts of the request: where a part is in its own values, and its
// place in the request (body, query, path, headers, args, value, key).

// The places of a part.
const (
	placeBody    = "body"
	placeQuery   = "query"
	placePath    = "path"
	placeHeaders = "headers"
	placeArgs    = "args"
	placeValue   = "value"
	placeKey     = "key"
)

// HTTPContract is the contract of a route or of a call. The method "" is not
// known; a route that takes every method has "*".
func HTTPContract(method, path string) string {
	if method == "" {
		method = "*"
	}
	return "http:" + method + " " + path
}

// GraphQLContract is the contract of a field: "Mutation.createUser".
func GraphQLContract(field string) string { return "graphql:" + field }

// KafkaContract is the contract of a topic.
func KafkaContract(topic string) string { return "kafka:" + topic }

// ---- handlers ----

// Argument is a parameter of a handler that has a name in the request.
type Argument struct {
	Param uint32
	Name  string
}

// httpParts are the parts of the HTTP request that fn gets in these parameters.
// The parameter is a *http.Request, or the context of a router that holds one.
func (p *Package) httpParts(fn *ssa.Function, params []uint32) []*fpb.MessagePart {
	var out []*fpb.MessagePart
	for _, i := range params {
		if int(i) >= fn.Signature.Params().Len() {
			continue
		}
		var above []*fpb.Content
		owner := pointee(fn.Signature.Params().At(int(i)).Type())
		if !isNamed(owner, "net/http", "Request") {
			// the context of gin or echo
			if st, ok := owner.Underlying().(*types.Struct); ok && hasField(st, "Params") {
				out = append(out, p.part(fn, i, []*fpb.Content{p.virtual(fn, owner, "Params")}, placePath))
			}
			above = []*fpb.Content{p.virtual(fn, owner, "Request")}
		}
		for _, f := range requestFields {
			path := append(slices.Clone(above), cField(p.field(p.typ("net/http.Request"), f.name, "")))
			for _, place := range f.places {
				out = append(out, p.part(fn, i, path, place))
			}
		}
	}
	return out
}

// httpAnswer is the parameter that a handler writes its answer into. A router
// with a context of its own has the writer inside, and there the facts do not
// show the answer: it has no place then.
func (p *Package) httpAnswer(fn *ssa.Function) *fpb.MessagePart {
	for i := range fn.Signature.Params().Len() {
		if isNamed(fn.Signature.Params().At(i).Type(), "net/http", "ResponseWriter") {
			return p.part(fn, uint32(i), nil, placeBody)
		}
	}
	return &fpb.MessagePart{}
}

// requestFields are the fields of http.Request with data of the caller. The
// address holds the path and the query, and Form holds the query and the body.
var requestFields = []struct {
	name   string
	places []string
}{
	{"URL", []string{placePath, placeQuery}},
	{"RequestURI", []string{placePath, placeQuery}},
	{"Header", []string{placeHeaders}},
	{"Host", []string{placeHeaders}},
	{"Body", []string{placeBody}},
	{"Form", []string{placeBody, placeQuery}},
	{"PostForm", []string{placeBody}},
	{"MultipartForm", []string{placeBody}},
}

// argumentParts are the arguments of a GraphQL field in the parameters of fn.
func (p *Package) argumentParts(fn *ssa.Function, args []Argument) []*fpb.MessagePart {
	var out []*fpb.MessagePart
	for _, a := range args {
		if int(a.Param) >= fn.Signature.Params().Len() {
			continue
		}
		t := fn.Signature.Params().At(int(a.Param)).Type()
		p.sent(fn, t, messageDepth)
		part := p.part(fn, a.Param, nil, placeArgs, a.Name)
		part.Type = p.typeEntry(fn, elementOf(t))
		out = append(out, part)
	}
	return out
}

// part is one part of a request. names are the names on the wire from its place
// down to it.
func (p *Package) part(fn *ssa.Function, at uint32, path []*fpb.Content, place string, names ...string) *fpb.MessagePart {
	out := &fpb.MessagePart{Param: at, Path: path, Place: p.str(place)}
	for _, name := range names {
		out.Names = append(out.Names, p.str(name))
	}
	return out
}

// virtual is a field of t, also of an interface or of a list: there a rule for
// the methods of t keeps its data under this name.
func (p *Package) virtual(fn *ssa.Function, t types.Type, name string) *fpb.Content {
	return cField(p.field(p.typeEntry(fn, t), name, ""))
}

// ---- calls ----

// request states the contract of a call that sends a request over HTTP, or that
// sends or gets a message of a topic. Then it states the parts.
func (b *fb) request(ci ssa.CallInstruction, s *fpb.Site) {
	if !b.p.Requests || s.Rpc != 0 {
		return
	}
	if b.httpCall(ci, s) {
		return
	}
	b.topicCall(ci, s)
}

func (b *fb) httpCall(ci ssa.CallInstruction, s *fpb.Site) bool {
	cc := ci.Common()
	r, ok := b.p.Senders.httpRequest(nil, ci)
	if !ok {
		return false
	}
	call, args := r.call, r.args
	contract, host, ok := contractOf(r.in.eval(b.p.Senders), call, args)
	if !ok {
		return false
	}
	s.Rpc = b.p.str(contract)
	if host != "" {
		s.Host = b.p.str(host)
	}
	first := uint32(len(s.Args) - len(cc.Args)) // the receiver of an interface call
	if r.ready != nil {
		at := first + uint32(slices.Index(cc.Args, r.ready))
		field := func(name string) []*fpb.Content {
			return []*fpb.Content{cField(b.p.field(b.p.typ("net/http.Request"), name, ""))}
		}
		s.Request = append(s.Request, b.p.part(b.fn, at, field("Header"), placeHeaders))
		if call.BodyArg() >= 0 {
			s.Request = append(s.Request, b.p.part(b.fn, at, field("Body"), placeBody))
		}
	} else if i := call.BodyArg(); i >= 0 {
		s.Request = append(s.Request, b.p.part(b.fn, b.positionOf(cc, args[i], first), nil, placeBody))
	}
	b.addressParts(scoped{args[call.URLArg], r.in}, s)
	if i := call.BodyArg(); i >= 0 {
		b.encodedParts(scoped{args[i], r.in}, placeBody, s)
	}
	if b.readsAnswer(s) {
		return true
	}
	if results := cc.Signature().Results(); results.Len() > 0 && isNamed(pointee(results.At(0).Type()), "net/http", "Response") {
		body := []*fpb.Content{cField(b.p.field(b.p.typ("net/http.Response"), "Body", ""))}
		s.Response = append(s.Response, b.p.part(b.fn, 0, body, placeBody))
	}
	return true
}

// positionOf is the argument of the site that holds v.
func (b *fb) positionOf(cc *ssa.CallCommon, v ssa.Value, first uint32) uint32 {
	return first + uint32(slices.Index(cc.Args, v))
}

// request is an HTTP request that a call sends.
type request struct {
	call *frameworks.ClientCall
	// args are the arguments of the call that began it, and in is where they stand
	args []ssa.Value
	in   *scope
	// ready is the argument with the request that another call made
	ready ssa.Value
	made  *ssa.Call
}

// httpRequest matches a call that sends an HTTP request, in the function of the
// scope. A call that makes a request counts when no other call is known to send it.
func (q *Senders) httpRequest(s *scope, ci ssa.CallInstruction) (r request, ok bool) {
	cc := ci.Common()
	if call, args, ok := frameworks.MatchClientCall(cc); ok {
		made, _ := ci.(*ssa.Call)
		return request{call: call, args: args, in: s}, !call.Builds() || !q.sent[made]
	}
	ready := q.sentRequest(cc)
	if ready == nil {
		return request{}, false
	}
	made, in := q.madeBy(scoped{ready, s}, 0)
	if made == nil {
		return request{}, false
	}
	call, args, ok := frameworks.MatchClientCall(made.Common())
	return request{call: call, args: args, in: in, ready: ready, made: made}, ok
}

// contractOf is the contract of a call that begins an HTTP request, and the
// host when the program says it. False: the program does not say one part of
// the address.
func contractOf(e frameworks.Eval, call *frameworks.ClientCall, args []ssa.Value) (contract, host string, ok bool) {
	if call.URLArg >= len(args) || call.BodyArg() >= len(args) {
		return "", "", false
	}
	method := call.Method
	if call.MethodArg >= 0 {
		if m, ok := e.Of(args[call.MethodArg]).Known(); ok {
			if method = strings.ToUpper(m); method == "" {
				method = "GET" // so says net/http
			}
		}
	}
	url := e.Of(args[call.URLArg])
	if url.ContinuedByParam() {
		return "", "", false
	}
	path := frameworks.CanonPath(frameworks.ClientPath(url))
	_, known := url.Known()
	if !known && strings.Trim(path, "/{}*") == "" {
		return "", "", false
	}
	return HTTPContract(method, path), frameworks.ClientHost(url), true
}

// sentRequest is the argument of a call that sends an HTTP request, as
// (*http.Client).Do does: Do(*http.Request) (*http.Response, error). A function
// with a record of its own is not the end of the way: its code sends the request.
func (q *Senders) sentRequest(cc *ssa.CallCommon) ssa.Value {
	name := ""
	if cc.IsInvoke() {
		name = cc.Method.Name()
	} else if f := cc.StaticCallee(); f != nil && (q.hasRecord == nil || !q.hasRecord(f)) {
		name = f.Name()
	}
	results := cc.Signature().Results()
	if name != "Do" && name != "RoundTrip" || results.Len() != 2 || !isNamed(pointee(results.At(0).Type()), "net/http", "Response") {
		return nil
	}
	for _, a := range cc.Args {
		if isRequest(a.Type()) {
			return a
		}
	}
	return nil
}

// madeBy is the call that made the request, and the scope in which it stands.
func (q *Senders) madeBy(of scoped, depth int) (*ssa.Call, *scope) {
	if depth > traceDepth {
		return nil, nil
	}
	v, in := of.s.value(of.v)
	if local := frameworks.LocalValue(v); local != nil {
		return q.madeBy(scoped{local, in}, depth+1)
	}
	switch x := v.(type) {
	case *ssa.Extract:
		if x.Index == 0 {
			return q.madeBy(scoped{x.Tuple, in}, depth+1)
		}
	case *ssa.Call:
		if call, _, ok := frameworks.MatchClientCall(x.Common()); ok && call.Builds() {
			return x, in
		}
		for _, name := range []string{"WithContext", "Clone"} {
			if frameworks.MatchCallee(x.Common(), []string{"net/http"}, "Request", name) {
				return q.madeBy(scoped{x.Call.Args[0], in}, depth+1)
			}
		}
		// a function of the program that makes requests
		if own := x.Call.StaticCallee(); q.hasCode(own) && in.depth() < senderDepth {
			for _, v := range firstResults(own) {
				if made, at := q.madeBy(scoped{v, &scope{fn: own, args: x.Call.Args, up: in}}, depth+1); made != nil {
					return made, at
				}
			}
		}
	}
	return nil, nil
}

func (b *fb) topicCall(ci ssa.CallInstruction, s *fpb.Site) {
	cc := ci.Common()
	message, topics := b.p.Topics.Sent(cc)
	if message != nil {
		at := uint32(len(s.Args)-len(cc.Args)) + uint32(slices.Index(cc.Args, message))
		b.topicParts(message.Type(), at, topics, &s.Request)
		if elems, ok := frameworks.SliceElems(message); ok {
			for _, m := range elems {
				b.messageValue(m, topics, s)
			}
		} else {
			b.messageValue(message, topics, s)
		}
	} else if topics = b.p.Topics.Received(b.fn, cc); len(topics) > 0 && cc.Signature().Results().Len() > 0 {
		b.topicParts(cc.Signature().Results().At(0).Type(), 0, topics, &s.Response)
	}
	if len(topics) > 0 {
		s.Rpc = b.p.str(KafkaContract(topics[0]))
	}
}

// messageValue states the value that a message carries as a text.
func (b *fb) messageValue(message ssa.Value, topics []string, s *fpb.Site) {
	if vals, ok := frameworks.FieldStores(message, "Value"); ok {
		before := len(s.Request)
		for _, v := range vals {
			b.encodedParts(scoped{v: v}, placeValue, s)
		}
		b.forTopics(topics, before, &s.Request)
	}
}

// topicParts states the fields of a message of type t, or of a list of them.
func (b *fb) topicParts(t types.Type, at uint32, topics []string, out *[]*fpb.MessagePart) {
	before := len(*out)
	var above []*fpb.Content
	switch u := t.Underlying().(type) {
	case *types.Chan:
		t, above = u.Elem(), []*fpb.Content{cElem()}
	case *types.Slice:
		if _, isNamed := types.Unalias(t).(*types.Named); !isNamed {
			t, above = u.Elem(), []*fpb.Content{cElem()}
		}
	}
	for _, f := range []struct{ name, place string }{{"Value", placeValue}, {"Key", placeKey}, {"Headers", placeHeaders}} {
		path := append(slices.Clone(above), b.p.virtual(b.fn, pointee(t), f.name))
		*out = append(*out, b.p.part(b.fn, at, path, f.place))
	}
	b.forTopics(topics, before, out)
}

// forTopics gives the parts from before on to each topic: a call can have more
// than one. The first one is the contract of the site.
func (b *fb) forTopics(topics []string, before int, out *[]*fpb.MessagePart) {
	parts := slices.Clone((*out)[before:])
	for _, topic := range topics[min(1, len(topics)):] {
		for _, m := range parts {
			*out = append(*out, &fpb.MessagePart{Param: m.Param, Path: m.Path, Type: m.Type, Place: m.Place, Names: m.Names, Contract: b.p.str(KafkaContract(topic))})
		}
	}
}

// ---- values behind a text ----

// traceDepth is how many steps a value is followed back in its function.
const traceDepth = 12

// encodedParts adds an argument for each value that the function writes as JSON
// into the text v. The text has no fields, and the value has them.
func (b *fb) encodedParts(v scoped, place string, s *fpb.Site) {
	for _, held := range encodedIn(v) {
		x := held.v
		if m, ok := x.(*ssa.MakeInterface); ok {
			x = m.X
		}
		if _, isConst := x.(*ssa.Const); isConst {
			continue
		}
		b.p.sent(b.fn, x.Type(), messageDepth)
		part := b.p.part(b.fn, uint32(len(s.Args)), nil, place)
		part.Type = b.p.typeEntry(b.fn, elementOf(x.Type()))
		s.Args = append(s.Args, b.in(x))
		s.Request = append(s.Request, part)
	}
}

// encodedIn are the values that a function of the kind of json.Marshal writes
// into the text, the bytes or the reader v.
func encodedIn(of scoped) []scoped {
	var out []scoped
	seen := map[scoped]bool{}
	var walk func(v ssa.Value, in *scope, depth int)
	walk = func(v ssa.Value, in *scope, depth int) {
		if v == nil || depth > traceDepth {
			return
		}
		v, in = in.value(v)
		if seen[scoped{v, in}] {
			return
		}
		seen[scoped{v, in}] = true
		// a value of a function behind the call is one of the caller, or it has no name here
		add := func(all ...ssa.Value) {
			for _, x := range all {
				if x, up := in.value(x); up == nil {
					out = append(out, scoped{v: x})
				} else if m, ok := x.(*ssa.MakeInterface); ok {
					if x, up := up.value(m.X); up == nil {
						out = append(out, scoped{v: x})
					}
				}
			}
		}
		if local := frameworks.LocalValue(v); local != nil {
			walk(local, in, depth+1)
		}
		switch x := v.(type) {
		case *ssa.MakeInterface:
			walk(x.X, in, depth+1)
		case *ssa.ChangeInterface:
			walk(x.X, in, depth+1)
		case *ssa.ChangeType:
			walk(x.X, in, depth+1)
		case *ssa.Convert:
			walk(x.X, in, depth+1)
		case *ssa.Extract:
			if x.Index == 0 {
				walk(x.Tuple, in, depth+1)
			}
		case *ssa.Phi:
			for _, e := range x.Edges {
				walk(e, in, depth+1)
			}
		case *ssa.Alloc:
			add(encodedInto(x)...)
		case *ssa.Call:
			switch args := x.Call.Args; {
			case isMarshal(x.Common()):
				add(args[0])
			case carries(x.Common()):
				walk(args[0], in, depth+1)
			}
			add(encodedInto(x)...)
		}
	}
	walk(of.v, of.s, 0)
	return out
}

// isMarshal: a function func(any) ([]byte, error) with the name of json.Marshal.
func isMarshal(cc *ssa.CallCommon) bool {
	f := cc.StaticCallee()
	if f == nil || f.Signature.Recv() != nil || len(cc.Args) == 0 || f.Name() != "Marshal" && f.Name() != "MarshalIndent" {
		return false
	}
	_, any := cc.Args[0].Type().Underlying().(*types.Interface)
	return any && strings.HasSuffix(hash.PackagePath(f), "json")
}

// carries: the call puts its first argument into a reader or a buffer.
func carries(cc *ssa.CallCommon) bool {
	for _, c := range [][2]string{
		{"bytes", "NewReader"}, {"bytes", "NewBuffer"}, {"strings", "NewReader"}, {"bytes", "NewBufferString"}, {"io", "NopCloser"},
	} {
		if frameworks.MatchCallee(cc, []string{c[0]}, "", c[1]) {
			return true
		}
	}
	return false
}

// encodedInto are the values that json.NewEncoder(buffer).Encode writes.
func encodedInto(buffer ssa.Value) []ssa.Value {
	if !isNamed(pointee(buffer.Type()), "bytes", "Buffer") {
		return nil
	}
	var out []ssa.Value
	for _, use := range *buffer.Referrers() {
		writer, ok := use.(*ssa.MakeInterface)
		if !ok {
			continue
		}
		for _, use := range *writer.Referrers() {
			encoder, ok := use.(*ssa.Call)
			if !ok || encoder.Call.StaticCallee() == nil || encoder.Call.StaticCallee().Name() != "NewEncoder" {
				continue
			}
			for _, use := range *encoder.Referrers() {
				call, ok := use.(ssa.CallInstruction)
				if !ok || call.Common().StaticCallee() == nil {
					continue
				}
				if cc := call.Common(); cc.StaticCallee().Name() == "Encode" && len(cc.Args) == 2 {
					out = append(out, cc.Args[1])
				}
			}
		}
	}
	return out
}

// addressParts adds an argument for each value in the address v: a value before
// the first ? is in the path, and one after it in the query. When a piece of
// the address is not known, the address as a whole is in both.
func (b *fb) addressParts(v scoped, s *fpb.Site) {
	query, name := false, ""
	all := pieces(v, 0)
	for i, held := range all {
		piece, ok := held.reach(0)
		if !ok && i > 0 {
			continue
		}
		if c, ok := piece.(*ssa.Const); ok {
			text := ""
			if c.Value != nil && c.Value.Kind() == constant.String {
				text = constant.StringVal(c.Value)
			}
			if at := strings.IndexByte(text, '?'); at >= 0 {
				query = true
			}
			name = ""
			if at := strings.LastIndexAny(text, "?&"); strings.HasSuffix(text, "=") {
				name = text[at+1 : len(text)-1]
			}
			continue
		}
		if i == 0 && len(all) > 1 {
			continue // the address of the service
		}
		if !ok {
			continue
		}
		at := uint32(len(s.Args))
		s.Args = append(s.Args, b.in(piece))
		switch {
		case query && name != "":
			s.Request = append(s.Request, b.p.part(b.fn, at, nil, placeQuery, name))
		case query:
			s.Request = append(s.Request, b.p.part(b.fn, at, nil, placeQuery))
		case i == 0:
			// all of the address in one value
			s.Request = append(s.Request, b.p.part(b.fn, at, nil, placePath), b.p.part(b.fn, at, nil, placeQuery))
		default:
			s.Request = append(s.Request, b.p.part(b.fn, at, nil, placePath))
		}
	}
}

// pieces are the values that make up a text, in their order: a+b, and
// fmt.Sprintf with a constant format. A constant stands for its own text.
func pieces(of scoped, depth int) []scoped {
	v, in := of.s.value(of.v)
	if depth > traceDepth {
		return []scoped{{v, in}}
	}
	if local := frameworks.LocalValue(v); local != nil {
		return pieces(scoped{local, in}, depth+1)
	}
	switch x := v.(type) {
	case *ssa.MakeInterface:
		return pieces(scoped{x.X, in}, depth+1)
	case *ssa.BinOp:
		if x.Op == token.ADD {
			return append(pieces(scoped{x.X, in}, depth+1), pieces(scoped{x.Y, in}, depth+1)...)
		}
	case *ssa.Call:
		if !frameworks.MatchCallee(x.Common(), []string{"fmt"}, "", "Sprintf") {
			break
		}
		first, _ := in.value(x.Call.Args[0])
		format, isConst := first.(*ssa.Const)
		args, known := frameworks.SliceElems(x.Call.Args[1])
		if !isConst || !known || format.Value == nil {
			break
		}
		texts, ok := betweenVerbs(constant.StringVal(format.Value))
		if !ok || len(texts) != len(args)+1 {
			break
		}
		var out []scoped
		for i, text := range texts {
			if text != "" {
				out = append(out, scoped{v: ssa.NewConst(constant.MakeString(text), types.Typ[types.String])})
			}
			if i < len(args) {
				out = append(out, pieces(scoped{args[i], in}, depth+1)...)
			}
		}
		return out
	}
	return []scoped{{v, in}}
}

// betweenVerbs are the texts before, between and behind the verbs of a format.
// False: a verb names its argument, or takes its width from one.
func betweenVerbs(format string) ([]string, bool) {
	var out []string
	var text strings.Builder
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			text.WriteByte(format[i])
			continue
		}
		for i++; i < len(format) && strings.IndexByte("+-# 0123456789.", format[i]) >= 0; i++ {
		}
		switch {
		case i == len(format) || format[i] == '*' || format[i] == '[':
			return nil, false
		case format[i] == '%':
			text.WriteByte('%')
		default:
			out = append(out, text.String())
			text.Reset()
		}
	}
	return append(out, text.String()), true
}

// ---- types ----

// sent states the names on the wire and the types of the fields of t, when it is
// a struct that the program writes as JSON or reads from it.
func (p *Package) sent(fn *ssa.Function, t types.Type, depth int) {
	t = elementOf(t)
	st, ok := t.Underlying().(*types.Struct)
	if !ok || depth == 0 {
		return
	}
	if message, _ := messageOf(t); message != nil {
		p.message(fn, message, depth)
		return
	}
	owner := p.typeEntry(fn, t)
	if p.messageDepths[owner] >= depth {
		return
	}
	p.messageDepths[owner] = depth
	for i := range st.NumFields() {
		f := st.Field(i)
		wire := wireName(f, st.Tag(i))
		if wire == "" {
			wire = "json:" + f.Name()
			if f.Embedded() && isStruct(pointee(f.Type())) {
				wire = "json:*"
			}
		}
		def := p.pb.Fields[p.field(owner, f.Name(), wire)]
		def.Wire = wire
		if wire != "json:" {
			def.Type = p.typeEntry(fn, f.Type())
			p.sent(fn, f.Type(), depth-1)
		}
	}
}

// otherTag is the name of a field in a form, a query, a path or a header.
func otherTag(tag reflect.StructTag) string {
	for _, key := range []string{"form", "query", "uri", "param", "header"} {
		if name := strings.Split(tag.Get(key), ",")[0]; name != "" && name != "-" {
			return name
		}
	}
	return ""
}

func pointee(t types.Type) types.Type {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		return types.Unalias(p.Elem())
	}
	return types.Unalias(t)
}

// elementOf is the type behind pointers and lists.
func elementOf(t types.Type) types.Type {
	for {
		switch u := types.Unalias(t).(type) {
		case *types.Pointer:
			t = u.Elem()
		case *types.Slice:
			t = u.Elem()
		case *types.Array:
			t = u.Elem()
		default:
			return u
		}
	}
}

func hasField(st *types.Struct, name string) bool {
	for i := range st.NumFields() {
		if st.Field(i).Name() == name {
			return true
		}
	}
	return false
}
