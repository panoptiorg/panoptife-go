package emit

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/panoptiorg/panoptife-go/internal/flowir"
	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// lines are the lines of the text form of the package that begin with one of
// these words, without the numbers of nodes.
func lines(p *fpb.FlowPackage, words ...string) []string {
	var out []string
	for _, line := range strings.Split(flowir.Text(p), "\n") {
		line = strings.TrimSpace(line)
		if slices.ContainsFunc(words, func(w string) bool { return strings.HasPrefix(line, w+" ") }) {
			out = append(out, line)
		}
		if _, contract, ok := strings.Cut(line, " rpc="); ok {
			contract, callee, _ := strings.Cut(contract, " callee=")
			out = append(out, callee+" -> "+contract)
		}
	}
	return out
}

func compare(t *testing.T, got []string, want string) {
	t.Helper()
	var wanted []string
	for _, line := range strings.Split(strings.TrimSpace(want), "\n") {
		wanted = append(wanted, strings.TrimSpace(line))
	}
	if !slices.Equal(got, wanted) {
		t.Errorf("got\n\t%s\nwant\n\t%s", strings.Join(got, "\n\t"), strings.Join(wanted, "\n\t"))
	}
}

func TestHTTPRequests(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: "testdata/requests", Scope: "./...", Requests: true, FlowIRHTTPStarts: true, FunctionValues: true})
	web, notes := fir["example.com/requests/web"], fir["example.com/requests/notes"]
	if !hasFact(web, fpb.FactKind_FACT_REQUESTS) {
		t.Error("the file does not state FACT_REQUESTS")
	}
	compare(t, lines(web, "request", "response"), `
		(*net/http.Client).Do -> http:DELETE /users/{} host=notes
		request 1.field(net/http.Request.Header)  in headers
		request 1.field(net/http.Request.Body)  in body
		request 2  in path
		response 0.field(net/http.Response.Body)  in body
		net/http.Get -> http:GET /users/{} host=notes
		request 1  in path
		response 0.field(net/http.Response.Body)  in body
		<request>:(example.com/requests/web.client).Do -> http:POST /post host=notes
		request 0  in body
		response 0.field(net/http.Response.Body)  in body
		net/http.Post -> http:POST /post host=notes
		request 2  in body
		request 3 example.com/requests/web.NewNote in body
		response 0.field(net/http.Response.Body)  in body
		(*net/http.Client).Do -> http:POST /{}/users/{}/notes host={NOTES}
		request 1.field(net/http.Request.Header)  in headers
		request 1.field(net/http.Request.Body)  in body
		request 2  in path
		request 3  in query.kind
		request 4 example.com/requests/web.NewNote in body
		response 2 example.com/requests/web.Stored in body
	`)
	wires := map[string]string{}
	for _, f := range web.Fields {
		if strings.HasSuffix(web.Types[f.OwnerType], "NewNote") {
			wires[f.Name] = f.Wire + " " + web.Types[f.Type]
		}
	}
	want := map[string]string{"Text": "json:text string", "Author": "json:author string", "Secret": "json: ", "Rank": "json:Rank int"}
	if !maps.Equal(wires, want) {
		t.Errorf("fields: got %q, want %q", wires, want)
	}
	var contracts []string
	for _, f := range notes.Functions {
		for _, e := range f.Endpoints {
			contracts = append(contracts, notes.Strings[e.Contract])
			if notes.Strings[e.Answer.GetPlace()] != "body" || e.Answer.Param != 0 {
				t.Errorf("answer: %v", e.Answer)
			}
			places := map[string]string{}
			for _, m := range e.Requests {
				name := notes.Fields[m.Path[0].GetField()].Name
				places[name] += notes.Strings[m.Place] + " "
			}
			if places["Body"] != "body " || places["URL"] != "path query " || places["Header"] != "headers " {
				t.Errorf("places: %q", places)
			}
		}
	}
	slices.Sort(contracts)
	if want := []string{"http:POST /post", "http:POST /users/{}/notes"}; !slices.Equal(contracts, want) {
		t.Errorf("contracts: got %q, want %q", contracts, want)
	}
}

func TestKafkaRequests(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: "../flow/testdata/kafkacells", Scope: "./...", Requests: true})
	p := fir["example.com/kafkacells"]
	// the topic from the environment is not known, so Env has no contract
	compare(t, lines(p), `
		(github.com/IBM/sarama.ConsumerGroupClaim).Messages -> kafka:orders
		(*github.com/segmentio/kafka-go.Writer).WriteMessages -> kafka:wtopic
		(*github.com/twmb/franz-go/pkg/kgo.Client).PollFetches -> kafka:orders
		(*github.com/twmb/franz-go/pkg/kgo.Client).PollFetches -> kafka:alpha
		(*github.com/twmb/franz-go/pkg/kgo.Client).PollFetches -> kafka:beta
		(*github.com/segmentio/kafka-go.Writer).WriteMessages -> kafka:env:PFX-orders
		(*github.com/segmentio/kafka-go.Writer).WriteMessages -> kafka:orders
		(*github.com/segmentio/kafka-go.Reader).ReadMessage -> kafka:orders
		(*github.com/segmentio/kafka-go.Writer).WriteMessages -> kafka:orders
	`)
	parts := lines(p, "request", "response")
	slices.Sort(parts)
	var values []string
	for _, part := range slices.Compact(parts) {
		if strings.HasSuffix(part, " in value") {
			values = append(values, part)
		}
	}
	compare(t, values, `
		request 2.element.field(github.com/segmentio/kafka-go.Message.Value)  in value
		response 0.element.field(github.com/IBM/sarama.ConsumerMessage.Value)  in value
		response 0.field(github.com/segmentio/kafka-go.Message.Value)  in value
		response 0.field(github.com/twmb/franz-go/pkg/kgo.Fetches.Value)  in value
	`)
}

// The program makes one writer and one reader, so their topic is the topic of the
// calls that do not see where they come from.
func TestKafkaHandleFromElsewhere(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: "testdata/requests", Scope: "./...", Requests: true})
	compare(t, lines(fir["example.com/requests/orders"], "request"), `
		(example.com/requests/orders.queue).WriteMessages -> kafka:orders.placed
		request 2.element.field(github.com/segmentio/kafka-go.Message.Value)  in value
		request 2.element.field(github.com/segmentio/kafka-go.Message.Key)  in key
		request 2.element.field(github.com/segmentio/kafka-go.Message.Headers)  in headers
		request 3 example.com/requests/orders.Placed in value
	`)
	compare(t, lines(fir["example.com/requests/mailer"]), `
		(*github.com/segmentio/kafka-go.Reader).ReadMessage -> kafka:orders.placed
	`)
}

func TestGraphQLRequests(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: gqlEnumFixture, ClosedSources: true, Requests: true})
	compare(t, lines(fir["example.com/gqlenum/resolver"], "endpoint"), `
		endpoint graphql "graphql:Mutation.create" params=[1] request=1 example.com/gqlenum/model.Input in args.input
		endpoint graphql "graphql:Mutation.early" params=[1] request=1 example.com/gqlenum/model.EarlyInput in args.input
		endpoint graphql "graphql:Mutation.parse" params=[1] request=1 string in args.raw
	`)
}

// Without the option the files state nothing about requests.
func TestRequestsOff(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: "testdata/requests", Scope: "./...", FlowIRHTTPStarts: true})
	for path, p := range fir {
		if got := lines(p, "request", "response"); hasFact(p, fpb.FactKind_FACT_REQUESTS) || len(got) > 0 {
			t.Errorf("%s: %q", path, got)
		}
	}
}

// sendersText is the text form of the program testdata/senders.
func sendersText(t *testing.T) (*fpb.FlowPackage, string) {
	_, fir := runFlowIR(t, Options{RepoDir: "testdata/senders", Scope: "./...", Requests: true, FunctionValues: true})
	p := fir["example.com/senders"]
	return p, flowir.Text(p)
}

// contractsOf are the calls with a contract and their parts, in the function name.
func contractsOf(text, name string) []string {
	_, body, _ := strings.Cut(text, "ANALYSED example.com/senders."+name+" ")
	body, _, _ = strings.Cut(body, "\nfunction ")
	var out []string
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if _, call, ok := strings.Cut(line, " rpc="); ok {
			out = append(out, call)
		} else if strings.HasPrefix(line, "request ") || strings.HasPrefix(line, "response ") {
			out = append(out, line)
		}
	}
	return out
}

// One function makes the request and another one sends it, with the library:
// the call that sends has the contract, and only this call.
func TestRequestOfAnotherFunction(t *testing.T) {
	_, text := sendersText(t)
	compare(t, contractsOf(text, "archive"), `
		http:PATCH /archive/{} host=orders:8080 callee=(*net/http.Client).Do
		request 1.field(net/http.Request.Header)  in headers
		request 1.field(net/http.Request.Body)  in body
		request 2  in path
		response 0.field(net/http.Response.Body)  in body
	`)
	if n := strings.Count(text, "rpc=http:PATCH /archive/{}"); n != 1 {
		t.Errorf("the request is at %d calls", n)
	}
	// a request that no call is known to send stays where the program makes it
	compare(t, contractsOf(text, "auditRequest"), `
		http:POST /audit/{} host=orders:8080 callee=net/http.NewRequest
		request 2  in body
		request 3  in path
	`)
}

// The same with a function of the program that sends it.
func TestRequestOfAnotherFunctionSentByHelper(t *testing.T) {
	_, text := sendersText(t)
	compare(t, contractsOf(text, "restore"), `
		http:PUT /archive/{} host=orders:8080 callee=<request>:(*example.com/senders.Client).send
		request 0  in path
		response 0 example.com/senders.Order in body
	`)
	if n := strings.Count(text, "rpc=http:PUT /archive/{}"); n != 1 {
		t.Errorf("the request is at %d calls", n)
	}
}

// A function that sends many requests is not read again for each of its callers.
func TestManyRequestsOfHelpers(t *testing.T) {
	_, text := sendersText(t)
	if got := contractsOf(text, "load"); got != nil {
		t.Errorf("load: got %q", got)
	}
	if got := strings.Count(strings.Join(contractsOf(text, "one"), "\n"), "http:GET /reports/"); got != 4 {
		t.Errorf("one: got %d requests, want 4", got)
	}
}

// A field with one text has the host of the text, or the name of its setting.
func TestHostInField(t *testing.T) {
	_, text := sendersText(t)
	for name, want := range map[string]string{
		"byName":   "http:GET /{}/orders/new host={SHOP_ORDERS} callee=net/http.Get",
		"byMirror": "http:GET /{}/orders/old host={main.Mirror.address} callee=net/http.Get",
	} {
		if got := contractsOf(text, name); len(got) == 0 || got[0] != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
}

// A function that sends a request for its callers: the call has the contract,
// and the parts are values of the caller.
func TestRequestsOfHelpers(t *testing.T) {
	p, text := sendersText(t)
	of := func(name string) []string { return contractsOf(text, name) }
	compare(t, of("add"), `
		http:POST /orders host=orders:8080 callee=<request>:(*example.com/senders.Client).do
		request 0 example.com/senders.Order in body
		response 0 example.com/senders.Order in body
	`)
	compare(t, of("change"), `
		http:PUT /orders/{} host=orders:8080 callee=<request>:(*example.com/senders.Client).do
		request 0  in path
		request 1  in query.note
	`)
	compare(t, of("remove"), `
		http:DELETE /orders/{} host=orders:8080 callee=<request>:(*example.com/senders.Client).send
		request 0  in path
	`)
	if got := of("show"); got != nil {
		t.Errorf("show: got %q", got)
	}
	compare(t, of("known"), `
		http:GET /orders/{} host=orders:8080 callee=net/http.Get
		request 1  in path
		response 2 example.com/senders.Order in body
	`)
	compare(t, of("raw"), `
		http:GET /orders/{} host=orders:8080 callee=net/http.Get
		request 1  in path
		response 0.field(net/http.Response.Body)  in body
	`)
	for _, f := range p.Functions {
		sites := uint32(0)
		for _, b := range f.Blocks {
			sites += b.Sites
		}
		if len(f.Blocks) > 0 && int(sites) != len(f.Sites) {
			t.Errorf("the blocks have %d sites, the function has %d", sites, len(f.Sites))
		}
	}
}
