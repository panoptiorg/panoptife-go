package emit

import (
	"slices"
	"testing"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// Each interceptor that the server of the program has is an entry with the
// request as its parameter 1. An interceptor of a library that the program does
// not use is none.
func TestServerInterceptorsAreEntries(t *testing.T) {
	entries := func(o Options) (out []string) {
		o.RepoDir = "testdata/interceptors"
		_, fir := runFlowIR(t, o)
		for _, p := range fir {
			for _, f := range p.Functions {
				for _, e := range f.Endpoints {
					if p.Strings[e.Kind] != "grpc-interceptor" || !slices.Equal(e.Params, []uint32{1}) {
						t.Errorf("%s: entry %s with the parameters %v", p.Strings[f.Symbol], p.Strings[e.Kind], e.Params)
					}
					if name := p.Strings[f.Symbol]; f.OnlyCopiesCalled {
						t.Errorf("%s: the entry is at the record that nothing uses", name)
					} else {
						out = append(out, name)
					}
				}
			}
		}
		slices.Sort(out)
		return out
	}
	want := []string{
		"(*example.com/inter.auth).Unary",
		"example.com/inter.metrics",
		"example.com/inter/lib.Logging$1",
		"example.com/inter/lib.Trace$1",
	}
	if got := entries(Options{}); got != nil {
		t.Errorf("without the option: %q", got)
	}
	if got := entries(Options{Interceptors: true}); !slices.Equal(got, want) {
		t.Errorf("entries %q, want %q", got, want)
	}
	if got := entries(Options{Interceptors: true, CallerCopies: true}); !slices.Equal(got, want) {
		t.Errorf("entries with copies %q, want %q", got, want)
	}
}

// An interceptor gives the request on to its handler. The handler is an entry
// too, so with the option the request does not go there from the interceptor.
func TestInterceptorGivesNoRequestOn(t *testing.T) {
	for _, on := range []bool{false, true} {
		_, fir := runFlowIR(t, Options{RepoDir: "testdata/interceptors", Interceptors: on})
		p := fir["example.com/inter"]
		n := 0
		for _, f := range p.Functions {
			if p.Strings[f.Symbol] != "example.com/inter.metrics" {
				continue
			}
			for _, s := range f.Sites {
				request := f.Nodes[s.Args[1]]
				if is := request.Kind == fpb.NodeKind_NODE_PARAM && request.Index == 1; is == on {
					t.Errorf("option %v: the handler gets the request: %v", on, is)
				}
				if ctx := f.Nodes[s.Args[0]]; ctx.Kind != fpb.NodeKind_NODE_PARAM || ctx.Index != 0 {
					t.Errorf("option %v: the handler does not get the context", on)
				}
				n++
			}
		}
		if n != 1 {
			t.Errorf("option %v: %d calls of a handler, want 1", on, n)
		}
	}
}
