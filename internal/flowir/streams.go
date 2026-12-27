package flowir

import (
	"go/types"
	"slices"
	"strings"

	"golang.org/x/tools/go/ssa"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
	"github.com/panoptiorg/panoptife-go/internal/grpcapi"
	"github.com/panoptiorg/panoptife-go/internal/hash"
)

// A gRPC stream holds two lists of messages. Those that come in are in its
// field Recv: a call of Recv reads them. Those that go out are its elements: a
// call of Send adds one. So the request of a method with a stream is the field
// Recv of this parameter, and its answer is the elements.

// StreamParam is a parameter of an entry that is a stream.
type StreamParam struct {
	Param  uint32 // numbered as NODE_PARAM
	Stream grpcapi.Stream
}

// AddStreamEndpoint is AddEndpoint for a function with streams. A stream that
// gives messages is also in params.
func (p *Package) AddStreamEndpoint(fn *ssa.Function, iid []byte, kind, contract string, params []uint32, streams []StreamParam) {
	e := &fpb.Endpoint{Kind: p.str(kind), Contract: p.str(contract), Params: append([]uint32(nil), params...)}
	p.messages(fn, fn.Signature)
	if kind == "http" && p.Requests {
		e.Requests, e.Answer = p.httpParts(fn, params), p.httpAnswer(fn)
	}
	for _, s := range streams {
		p.message(fn, s.Stream.Gives, messageDepth)
		p.message(fn, s.Stream.Sends, messageDepth)
		if s.Stream.Gives != nil {
			e.Requests = append(e.Requests, &fpb.MessagePart{
				Param: s.Param,
				Path:  []*fpb.Content{p.received(fn, s.Stream)},
				Type:  p.typeEntry(fn, s.Stream.Gives),
			})
		}
		if s.Stream.Sends != nil {
			e.Answer = &fpb.MessagePart{
				Param: s.Param,
				Path:  []*fpb.Content{cElem()},
				Type:  p.typeEntry(fn, s.Stream.Sends),
			}
		}
	}
	p.addEndpoint(iid, e)
}

// received is the content of a stream that holds the messages that come in.
func (p *Package) received(fn *ssa.Function, s grpcapi.Stream) *fpb.Content {
	return cField(p.field(p.typeEntry(fn, s.Base), "Recv", ""))
}

// calledMethod names the method of another service that the call goes to.
func (b *fb) calledMethod(cc *ssa.CallCommon, s *fpb.Site) {
	if b.p.API == nil {
		return
	}
	name := b.p.API.Called(cc)
	if name == "" {
		return
	}
	s.Rpc = b.p.str(name)
	b.p.messages(b.fn, cc.Signature())
	streams := b.p.API.Streams(cc.Value.Type())
	s.Sends = len(streams) > 0
	if !s.Sends && cc.Signature().Results().Len() > 0 {
		if stream, ok := grpcapi.StreamOf(cc.Signature().Results().At(0).Type()); ok {
			streams = append(streams, stream)
		}
	}
	for _, stream := range streams {
		b.p.message(b.fn, stream.Gives, messageDepth)
		b.p.message(b.fn, stream.Sends, messageDepth)
		if stream.Gives != nil {
			s.Answer = b.p.typeEntry(b.fn, stream.Gives)
		}
	}
}

// streamCall states a call that gives a message of a stream, or takes one. The
// object can be the stream, or an object of the program that has the stream in
// an embedded field and the method from it.
func (b *fb) streamCall(ci ssa.CallInstruction, s *fpb.Site) {
	cc := ci.Common()
	if !cc.IsInvoke() || len(s.Args) == 0 {
		return
	}
	object, method, stated := b.in(cc.Value), cc.Method.Name(), false
	if method == "SendMsg" && len(s.Args) == 2 {
		// it takes a value of any type: name the message in it
		if m, ok := cc.Args[0].(*ssa.MakeInterface); ok {
			s.Args[1] = b.in(m.X)
		}
	}
	for _, stream := range b.p.API.Streams(cc.Value.Type()) {
		stated = b.streamSteps(stream, method, object, s) || stated
	}
	for _, w := range b.p.API.Wrappers(cc.Value.Type(), method) {
		stated = b.streamSteps(w.Stream, method, b.partOf(object, w.Type, w.Way, ci.Pos()), s) || stated
	}
	callee := b.info.Calls[s.CgfSite]
	if name := cc.Method.FullName(); callee.Name != name && cc.Method.Pkg() != nil && cc.Method.Pkg().Path() == grpcapi.Library {
		// a method that every stream has: the CGF has the name of the contract
		for i := range callee.Targets {
			if t := &callee.Targets[i]; t.Fn == nil && t.Symbol == callee.Name {
				t.IID, t.Symbol = hash.IIDFromParts("", "", name, ""), name
			}
		}
		callee.Name = name
		b.info.Calls[s.CgfSite] = callee
	}
	s.Stated = stated && !slices.ContainsFunc(callee.Targets, func(t CallTarget) bool {
		// the program has its own type of stream, around another one
		return t.Fn != nil && hash.PackagePath(t.Fn) != grpcapi.Library && !isGeneratedStream(t.Recv)
	})
}

// streamSteps are the steps of a method of the stream in the node object. The
// site has the message and the results. False: the steps do not say all that
// the method does.
func (b *fb) streamSteps(stream grpcapi.Stream, method string, object uint32, s *fpb.Site) bool {
	switch method {
	case "Recv", "CloseAndRecv":
		if stream.Gives == nil || len(s.Results) == 0 {
			return false
		}
		b.load(object, s.Results[0], b.p.received(b.fn, stream))
	case "Send", "SendAndClose", "SendMsg":
		if stream.Sends == nil || len(s.Args) < 2 {
			return false
		}
		b.store(s.Args[1], object, cElem())
	default:
		return false
	}
	return true
}

// isGeneratedStream: recv is the type that older generated code has for the
// stream of a method: usersWatchServer for the interface Users_WatchServer.
func isGeneratedStream(recv types.Type) bool {
	if recv == nil {
		return false
	}
	if p, ok := types.Unalias(recv).(*types.Pointer); ok {
		recv = p.Elem()
	}
	r, ok := types.Unalias(recv).(*types.Named)
	if !ok || r.Obj().Exported() || r.Obj().Pkg() == nil {
		return false
	}
	scope := r.Obj().Pkg().Scope()
	return slices.ContainsFunc(scope.Names(), func(name string) bool {
		if !strings.Contains(name, "_") || !strings.EqualFold(strings.ReplaceAll(name, "_", ""), r.Obj().Name()) {
			return false
		}
		_, ok := grpcapi.StreamOf(scope.Lookup(name).Type())
		return ok
	})
}
