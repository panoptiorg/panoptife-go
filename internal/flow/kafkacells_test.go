package flow

import (
	"sort"
	"strings"
	"sync"
	"testing"

	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"

	pb "github.com/panoptiorg/panoptife-go/internal/cgfpb"
	"github.com/panoptiorg/panoptife-go/internal/loader"
)

// Kafka topic cells and request direction at the LocalFlow level, on
// testdata/kafkacells and testdata/requests.

var kafkaCells struct {
	sync.Once
	ld  *loader.Loaded
	idx *TopicIndex
	err error
}

// buildKafkaCells builds fn of testdata/kafkacells with topic cells on and
// the program's topic index, as emit does.
func buildKafkaCells(t *testing.T, fqn string) *Result {
	t.Helper()
	kafkaCells.Do(func() {
		kafkaCells.ld, kafkaCells.err = loader.Load("testdata/kafkacells", "./...", false, true, false, nil)
		if kafkaCells.err != nil {
			return
		}
		var fns []*ssa.Function
		for fn := range ssautil.AllFunctions(kafkaCells.ld.Prog) {
			if len(fn.Blocks) > 0 && strings.Contains(fn.String(), "example.com/kafkacells.") {
				fns = append(fns, fn)
			}
		}
		sort.Slice(fns, func(i, j int) bool { return fns[i].String() < fns[j].String() })
		kafkaCells.idx = BuildTopicIndex(kafkaCells.ld.Prog, fns)
	})
	if kafkaCells.err != nil {
		t.Fatalf("load: %v", kafkaCells.err)
	}
	for fn := range ssautil.AllFunctions(kafkaCells.ld.Prog) {
		if fn.String() == fqn && fn.Blocks != nil {
			return Build(fn, nil, Opts{FieldPaths: true, ClosureFlow: true, TopicCells: true, Topics: kafkaCells.idx})
		}
	}
	t.Fatalf("function %q not found", fqn)
	return nil
}

// topicVerts returns the cell vertices of kind by topic name.
func topicVerts(res *Result, kind pb.VertexKind) map[string]*pb.FlowVertex {
	out := map[string]*pb.FlowVertex{}
	for _, v := range res.Flow.Vertices {
		if v.Kind == kind && strings.HasPrefix(v.SymName, "kafka topic ") && len(v.FieldPath) == 0 {
			out[strings.TrimPrefix(v.SymName, "kafka topic ")] = v
		}
	}
	return out
}

// execReach reports, for the fn's (*sql.DB).Exec calls in order, whether a
// cell read reaches each one's query argument.
func execReach(res *Result) []bool {
	reads := map[uint32]bool{}
	for _, v := range res.Flow.Vertices {
		if v.Kind == pb.VertexKind_IN_GLOBAL {
			reads[v.Id] = true
		}
	}
	var execs []uint32
	for _, cs := range res.Flow.Callsites {
		if cs.CalleeFqn == "(*database/sql.DB).Exec" {
			execs = append(execs, cs.Id)
		}
	}
	out := make([]bool, len(execs))
	for _, e := range res.Flow.Edges {
		to := res.Flow.Vertices[e.To]
		if !reads[e.From] || to.Kind != pb.VertexKind_CALL_ARG_PORT || to.Index != 1 {
			continue
		}
		for i, cs := range execs {
			if to.CallsiteId == cs {
				out[i] = true
			}
		}
	}
	return out
}

// A kafka-go writer that names its topic is decisive — even when
// the message is a parameter, and even when a message names another.
func TestKafkaWriterTopicIsDecisive(t *testing.T) {
	for fn, want := range map[string]string{
		"example.com/kafkacells.Publish": "orders",
		"example.com/kafkacells.Both":    "wtopic",
	} {
		res := buildKafkaCells(t, fn)
		got := topicVerts(res, pb.VertexKind_OUT_FIELD)
		if len(got) != 1 || got[want] == nil {
			t.Errorf("%s: cells %v, want exactly %q", fn, keys(got), want)
		}
		if res.Topics.Produce.Resolved != 1 {
			t.Errorf("%s: produce census %+v, want resolved", fn, res.Topics.Produce)
		}
	}
	// the parameter message reaches the cell through its payload field
	res := buildKafkaCells(t, "example.com/kafkacells.Publish")
	w := topicVerts(res, pb.VertexKind_OUT_FIELD)["orders"]
	reached := false
	for _, e := range res.Flow.Edges {
		v := res.Flow.Vertices[e.From]
		if e.To == w.Id && v.Kind == pb.VertexKind_IN_PARAM && v.Index == 1 &&
			len(v.FieldNames) == 1 && v.FieldNames[0] == "Value" {
			reached = true
		}
	}
	if !reached {
		t.Error("Publish: msg.Value must flow into the orders cell")
	}
}

// The cell holds payloads. A consumer's m.Value reads it; m.Topic
// and m.Key do not — for kafka-go, sarama and franz-go. On the
// producer side the key does not enter the cell.
func TestTopicCellIsPayloadOnly(t *testing.T) {
	for _, fn := range []string{
		"example.com/kafkacells.Read",
		"(example.com/kafkacells.handler).ConsumeClaim",
		"example.com/kafkacells.Each$1", // the EachRecord callback
	} {
		res := buildKafkaCells(t, fn)
		if topicVerts(res, pb.VertexKind_IN_GLOBAL)["orders"] == nil {
			t.Errorf("%s: no orders cell read", fn)
			continue
		}
		got := execReach(res)
		if len(got) != 3 || !got[0] || got[1] || got[2] {
			t.Errorf("%s: cell reaches Exec(Value, Topic, Key) = %v, want [true false false]", fn, got)
		}
	}

	res := buildKafkaCells(t, "example.com/kafkacells.Write")
	w := topicVerts(res, pb.VertexKind_OUT_FIELD)["orders"]
	into := map[uint32]bool{}
	for _, e := range res.Flow.Edges {
		if e.To == w.Id {
			if v := res.Flow.Vertices[e.From]; v.Kind == pb.VertexKind_IN_PARAM {
				into[v.Index] = true
			}
		}
	}
	if !into[2] || into[1] {
		t.Errorf("Write: params into the cell %v, want val (2) and not key (1)", into)
	}
}

// A franz-go EachRecord callback reads the topics its batch was
// polled for; the binding is not counted twice in the census.
func TestFranzEachRecordCallback(t *testing.T) {
	res := buildKafkaCells(t, "example.com/kafkacells.Each$1")
	if r := topicVerts(res, pb.VertexKind_IN_GLOBAL)["orders"]; r == nil || r.Type != "[]byte" {
		t.Fatalf("EachRecord callback: orders read %+v, want the []byte payload", r)
	}
	if c := res.Topics.Consume.Sites; c != 0 {
		t.Errorf("the callback counted %d consume sites; the PollFetches call is the site", c)
	}
	outer := buildKafkaCells(t, "example.com/kafkacells.Each")
	if c := outer.Topics.Consume; c.Sites != 1 || c.Resolved != 1 {
		t.Errorf("Each: consume census %+v, want one resolved PollFetches site", c)
	}
}

// A symbolic topic cannot collide with a literal one.
func TestTopicSymbolsUnambiguous(t *testing.T) {
	env := topicVerts(buildKafkaCells(t, "example.com/kafkacells.Env"), pb.VertexKind_OUT_FIELD)
	lit := topicVerts(buildKafkaCells(t, "example.com/kafkacells.Lit"), pb.VertexKind_OUT_FIELD)
	e, l := env["${env:PFX}-orders"], lit["env:PFX-orders"]
	if e == nil || l == nil {
		t.Fatalf("cells: env %v, literal %v", keys(env), keys(lit))
	}
	if string(e.Sym) == string(l.Sym) {
		t.Error("the env symbol and the literal topic share a cell")
	}
	if sym, _ := TopicCell("${env:PFX}-orders"); string(sym) != string(e.Sym) {
		t.Error("the env cell must be ContractIID(msg:kafka:${env:PFX}-orders)")
	}
}

func keys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// A `read:` source is for a request this process RECEIVES. One it
// builds to send — NewRequest*, a literal, its Clone, a response's Request —
// gets none; a parameter, a field of one, an accessor's result and a
// handler's r.WithContext(ctx) keep theirs.
func TestReadSitesSkipOutgoingRequests(t *testing.T) {
	ld, err := loader.Load("testdata/requests", "./...", false, true, false, nil)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	want := map[string]int{
		"example.com/requests.Param":        1,
		"example.com/requests.FieldOfParam": 1,
		"example.com/requests.Accessor":     1,
		"example.com/requests.Derived":      1,
		"example.com/requests.Built":        0,
		"example.com/requests.Literal":      0,
		"example.com/requests.Cloned":       0,
		"example.com/requests.FromResponse": 0,
	}
	for fn := range ssautil.AllFunctions(ld.Prog) {
		n, ok := want[fn.String()]
		if !ok || fn.Blocks == nil {
			continue
		}
		res := Build(fn, nil, Opts{FieldPaths: true, ClosureFlow: true, SurfaceReads: true})
		got := 0
		for _, cs := range res.Flow.Callsites {
			if strings.HasPrefix(cs.CalleeFqn, "read:") {
				got++
			}
		}
		if got != n {
			t.Errorf("%s: %d read: sites, want %d", fn, got, n)
		}
		delete(want, fn.String())
	}
	if len(want) != 0 {
		t.Fatalf("functions not found: %v", keys(want))
	}
}
