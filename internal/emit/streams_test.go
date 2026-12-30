package emit

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

const streamsDir = "testdata/grpcstreams"

// part writes a part of a parameter: the messages that come in are in the
// field Recv of the stream, the messages that go out are its elements.
func part(p *fpb.FlowPackage, m *fpb.MessagePart) string {
	var path []string
	for _, c := range m.Path {
		if f := c.GetField(); c.GetElement() {
			path = append(path, "[]")
		} else {
			field := p.Fields[f]
			path = append(path, p.Types[field.OwnerType]+"#"+field.Name)
		}
	}
	return fmt.Sprintf("%d %s %s", m.Param, strings.Join(path, "."), p.Types[m.Type])
}

// A type that has all methods of a service is a server of it, with the methods
// that it has from a base type. The full name of a method comes from the
// generated code.
func TestServersOfAService(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: streamsDir})
	var got []string
	for _, p := range fir {
		for _, f := range p.Functions {
			for _, e := range f.Endpoints {
				line := fmt.Sprintf("%s %s %v", p.Strings[f.Symbol], p.Strings[e.Contract], e.Params)
				for _, r := range e.Requests {
					line += " from " + part(p, r)
				}
				if e.Answer != nil {
					line += " to " + part(p, e.Answer)
				}
				got = append(got, line)
			}
		}
	}
	slices.Sort(got)
	want := []string{
		"(*example.com/streams.server).Talk /acme.chat.v1.Chat/Talk [0] from 0 google.golang.org/grpc.ServerStream#Recv *example.com/streams/pb.Message to 0 [] *example.com/streams/pb.Reply",
		"(example.com/streams.base).Get /acme.chat.v1.Chat/Get [1]",
		"(example.com/streams.journal).GetLast /acme.Log/get_last [1]",
		"(example.com/streams.journal).Read /acme.Log/Read [0] to 1 [] *example.com/streams/old.Line",
	}
	if !slices.Equal(got, want) {
		t.Errorf("entries:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A call of a client names the method. A Send into a stream names the method
// that opened the stream. The steps of a stream say all that the call does,
// but not when the program has its own type of stream.
func TestCallsOfAService(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: streamsDir})
	p := fir["example.com/streams"]
	var got []string
	for _, f := range p.Functions {
		name := p.Strings[f.Symbol]
		if !strings.HasSuffix(name, "streams.call") && !strings.HasSuffix(name, "streams.say") {
			continue
		}
		for _, s := range f.Sites {
			got = append(got, name[strings.LastIndex(name, ".")+1:]+" "+call(p, s))
		}
	}
	slices.Sort(got)
	want := []string{
		"call Chat/Talk /acme.chat.v1.Chat/Talk gives *example.com/streams/pb.Reply",
		"call Chat/Watch /acme.chat.v1.Chat/Watch gives *example.com/streams/pb.Reply",
		"call Log/GetLast /acme.Log/get_last",
		"call Recv stated",
		"call say",
		"say Send sends /acme.chat.v1.Chat/Talk gives *example.com/streams/pb.Reply",
	}
	if !slices.Equal(got, want) {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// call writes what a site says about a method of another service.
func call(p *fpb.FlowPackage, s *fpb.Site) string {
	callee := p.Strings[s.Callee]
	line := callee[strings.LastIndex(callee, ".")+1:]
	if s.Sends {
		line += " sends"
	}
	if s.Rpc != 0 {
		line += " " + p.Strings[s.Rpc]
	}
	if s.Answer != 0 {
		line += " gives " + p.Types[s.Answer]
	}
	if s.Stated {
		line += " stated"
	}
	return line
}

// Two methods have the same messages, so the type of a stream does not say
// which method opened it. The way of the stream through the program does.
func TestMethodOfAStream(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: streamsDir, FunctionValues: true})
	p := fir["example.com/streams"]
	const enter, leave = "Enter", "Leave"
	want := map[string]string{
		"inGoroutine":      enter,
		"inClosure$1":      leave,
		"again":            enter,
		"inLoop":           leave,
		"either":           "",
		"put":              enter, // the method of holder, and the function
		"fromHelper":       leave,
		"anyMessage":       enter,
		"exchange":         leave,
		"Send$bound$value": leave,
	}
	seen := 0
	for _, f := range p.Functions {
		name := p.Strings[f.Symbol]
		method, ok := want[name[strings.LastIndex(name, ".")+1:]]
		if !ok {
			continue
		}
		for _, s := range f.Sites {
			if c := p.Strings[s.Callee]; !strings.HasSuffix(c, ").Send") && !strings.HasSuffix(c, ").SendMsg") {
				continue
			}
			seen++
			got := p.Strings[s.Rpc]
			if method == "" && got != "" || method != "" && got != "/acme.chat.v1.Room/"+method {
				t.Errorf("%s sends to %q, want %q", name, got, method)
			}
			if !s.Stated || s.Sends != (method != "") {
				t.Errorf("%s: %s", name, call(p, s))
			}
		}
	}
	if seen != len(want)+1 {
		t.Errorf("%d calls, want %d", seen, len(want)+1)
	}
}

// An object that has a stream in an embedded field hands its messages on. So a
// call on such an object works on the field too.
func TestStreamInAWrapper(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: streamsDir})
	p := fir["example.com/streams"]
	var got []string
	for _, f := range p.Functions {
		if p.Strings[f.Symbol] != "example.com/streams.exchange" {
			continue
		}
		for _, s := range f.Steps {
			if s.Op == fpb.Op_OP_LOAD || s.Op == fpb.Op_OP_STORE {
				of := "element"
				if i := s.Content.GetField(); i != 0 {
					of = p.Fields[i].Name
				}
				got = append(got, fmt.Sprintf("%s %s", s.Op, of))
			}
		}
	}
	want := []string{
		"OP_STORE element", "OP_LOAD notes", "OP_STORE element", // Send
		"OP_LOAD Recv", "OP_LOAD notes", "OP_LOAD Recv", // Recv
	}
	if !slices.Equal(got, want) {
		t.Errorf("steps %q, want %q", got, want)
	}
}

// A call through the interface of a client can run a type of the program that
// is around the client. The call is still a call of the service.
func TestTypeAroundAClient(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: streamsDir})
	p := fir["example.com/streams"]
	for _, f := range p.Functions {
		if p.Strings[f.Symbol] != "example.com/streams.ask" {
			continue
		}
		var targets []string
		for _, c := range f.Sites[0].Targets {
			targets = append(targets, p.Strings[p.Callees[c].Symbol])
		}
		if got := p.Strings[f.Sites[0].Rpc]; got != "/acme.chat.v1.Chat/Get" || !slices.Contains(targets, "(*example.com/streams.logged).Get") {
			t.Errorf("method %q, targets %q", got, targets)
		}
	}
}

// All methods of a service are no proof that a type is a server of it.
func TestWhatIsAServer(t *testing.T) {
	want := map[string]string{
		"asserted":  "(*example.com/servers/asserted.server).Add",
		"described": "(example.com/servers/described.server).Add",
		"given":     "(*example.com/servers/given.server).Add",
		"adapter":   "",
	}
	for name, server := range want {
		_, fir := runFlowIR(t, Options{RepoDir: "testdata/grpcservers", Scope: "./" + name})
		got := ""
		for _, p := range fir {
			for _, f := range p.Functions {
				if len(f.Endpoints) > 0 {
					got += p.Strings[f.Symbol]
				}
			}
		}
		if got != server {
			t.Errorf("%s: the server is %q, want %q", name, got, server)
		}
	}
}

// The generated code of a gateway spells the method GetB2bRate as Go does.
func TestNameBesideAGateway(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: "testdata/grpcservers", Scope: "./gateway/..."})
	var got []string
	for _, p := range fir {
		for _, f := range p.Functions {
			for _, e := range f.Endpoints {
				if p.Strings[e.Kind] == "grpc" {
					got = append(got, p.Strings[f.Symbol]+" "+p.Strings[e.Contract])
				}
			}
		}
	}
	want := []string{"(*example.com/servers/gateway.server).GetB2BRate /acme.Bank/GetB2bRate"}
	if !slices.Equal(got, want) {
		t.Errorf("servers %q, want %q", got, want)
	}
}

// A program can hand a message on without a word about its fields, and the
// generated code can be in another module. The fields are stated all the same.
func TestFieldsOfAMessage(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: "testdata/grpcmessages"})
	p := fir["example.com/gate"]
	var got []string
	for _, f := range p.Fields {
		if owner, ok := strings.CutPrefix(p.Types[f.OwnerType], "example.com/api."); ok {
			got = append(got, strings.TrimSpace(owner+"."+f.Name+" "+f.Wire+" "+p.Types[f.Type]))
		}
	}
	slices.Sort(got)
	want := []string{
		"Bill.Place pb:1 string",
		"Buyer.Name pb:1 string",
		"Item.Count pb:1 int64",
		"Order.Buyer pb:2 *example.com/api.Buyer",
		"Order.Items pb:3 []*example.com/api.Item",
		"Order.Note pb:1 string",
		"Order.Parent pb:6 *example.com/api.Order",
		"Order.Pay",
		"Order_Bill.Bill pb:5 *example.com/api.Bill",
		"Order_Card.Card pb:4 string",
		"Receipt.Number pb:1 string",
	}
	if !slices.Equal(got, want) {
		t.Errorf("fields:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
