package flowir

import (
	"go/types"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"

	"github.com/panoptiorg/panoptife-go/internal/flow"
	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

const libraryTable = `
# writers
calls fmt.Fprintf $0.Write(fmt.Sprintf($1, $2))
calls io.WriteString $0.Write($1)
wraps bufio.NewWriter 0
calls (*bufio.Writer).WriteString $0.Write($1)
calls (*net/http.Client).Do $0.Transport.RoundTrip($1)
`

const librarySource = `package fx

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"strings"
)

type own struct{ last []byte }

func (o *own) Write(p []byte) (int, error) { o.last = p; return len(p), nil }

type second struct{ n int }

func (s *second) Write(p []byte) (int, error) { s.n += len(p); return len(p), nil }

type holder struct {
	own
	name string
}

type list []string

func (l list) Write(p []byte) (int, error) { l[0] = string(p); return len(p), nil }

func Known(o *own, x string)        { fmt.Fprintf(o, "v %s", x) }
func Part(h *holder, x string)      { fmt.Fprintf(h, "v %s", x) }
func Value(l *list, x string)       { io.WriteString(l, x) }
func Any(w io.Writer, x string)     { io.WriteString(w, x) }
func Second(x string) { io.WriteString(&second{}, x) }
func Library(x string)              { var b strings.Builder; io.WriteString(&b, x) }
func Around(o *own, x string)       { w := bufio.NewWriter(o); w.WriteString(x) }
func Twice(o *own, x, y string)     { io.WriteString(o, x); o.last = nil; io.WriteString(o, y) }
func Later(o *own, x string)        { defer io.WriteString(o, x) }

type trace struct{ next http.RoundTripper }

func (t *trace) RoundTrip(r *http.Request) (*http.Response, error) { return t.next.RoundTrip(r) }

type unused struct{}

func (unused) RoundTrip(r *http.Request) (*http.Response, error) { return nil, nil }

func Client() *http.Client                 { return &http.Client{Transport: &trace{}} }
func Do(c *http.Client, r *http.Request) error { _, err := c.Do(r); return err }
func Branch(o *own, x string) {
	if x == "" {
		io.WriteString(o, "empty")
	} else {
		fmt.Fprintf(o, "v %s", x)
	}
	io.WriteString(o, x)
}
`

func loadLibrary(t *testing.T) *fixture {
	x := load(t, librarySource)
	l, err := ParseLibraryCalls(libraryTable)
	if err != nil {
		t.Fatal(err)
	}
	var fns []*ssa.Function
	for f := range ssautil.AllFunctions(x.ld.Prog) {
		if f.Package() != nil && f.Package().Pkg.Path() == "example.com/fx" {
			fns = append(fns, f)
		}
	}
	l.SetRecords(fns)
	x.pkg.Library = l
	return x
}

// siteTexts gives the callees of the sites of a function: "library" for a call
// that is in the code (this test has no call graph), "any" when the type of the
// receiver decides.
func (v *view) siteTexts() (out []string) {
	for _, s := range v.f.Sites {
		how := map[fpb.Dispatch]string{fpb.Dispatch_DISPATCH_STATIC: "", fpb.Dispatch_DISPATCH_INTERFACE: "any "}[s.Dispatch]
		name := strings.ReplaceAll(v.str(s.Callee), "example.com/fx.", "")
		if name == "" {
			name = "library"
		}
		out = append(out, how+name)
	}
	return out
}

func TestLibraryCallHasASiteForTheMethod(t *testing.T) {
	x := loadLibrary(t)
	for name, want := range map[string][]string{
		"Known":   {"library", "fmt.Sprintf", "(*own).Write"},
		"Part":    {"library", "fmt.Sprintf", "(*own).Write"},
		"Value":   {"library", "(list).Write"},
		"Any":     {"library", "any (*own).Write"},
		"Library": {"library"},
		"Around":  {"library", "library", "(*own).Write"},
		"Twice":   {"library", "(*own).Write", "library", "(*own).Write"},
		"Later":   {"library", "(*own).Write"},
		"Do":      {"library", "(*trace).RoundTrip"}, // no client has an "unused"
	} {
		if got := x.fn("example.com/fx." + name).siteTexts(); !slices.Equal(got, want) {
			t.Errorf("%s: the sites %q, want %q", name, got, want)
		}
	}
}

// The method gets the object and the text. The library function gets no object
// when the type of the object is known: it changes the object only through the
// method.
func TestArgumentsOfTheMethod(t *testing.T) {
	x := loadLibrary(t)
	x.pkg.Library.calls["fmt.Fprintf"][0].args[0].operands = []int{1, 2}

	v := x.fn("example.com/fx.Known")
	library, text, method := v.f.Sites[0], v.f.Sites[1], v.f.Sites[2]
	if !v.reads(method.Args[0], v.param(0)) {
		t.Errorf("Known: the receiver of Write is not the parameter")
	}
	if v.reads(library.Args[0], v.param(0)) {
		t.Errorf("Known: fmt.Fprintf still has the object")
	}
	if got := v.steps(fpb.Op_OP_DERIVE, ""); !slices.ContainsFunc(got, func(s *fpb.Step) bool {
		return s.From == text.Results[0] && s.To == method.Args[1] && s.How == fpb.DeriveHow_DERIVE_CONVERT
	}) {
		t.Errorf("Known: Write does not get the text of fmt.Sprintf as bytes")
	}

	// a write of the method to the part is a write to the object
	v = x.fn("example.com/fx.Part")
	part := v.f.Sites[2].Args[0]
	if s := v.one(fpb.Op_OP_LOAD, "holder.own"); s.To != part || !v.reads(s.From, v.param(0)) {
		t.Errorf("Part: the receiver of Write is not the part of the object")
	}
	if s := v.one(fpb.Op_OP_STORE, "holder.own"); s.From != part {
		t.Errorf("Part: the part does not go back into the object")
	}

	// a method of the value behind a pointer
	v = x.fn("example.com/fx.Value")
	if s := v.one(fpb.Op_OP_LOAD, "deref"); s.To != v.f.Sites[1].Args[0] {
		t.Errorf("Value: the receiver of Write is not the value")
	}

	// a writer of any type: also the code of a library can run
	v = x.fn("example.com/fx.Any")
	x.pkg.Resolve(x.pkg)
	if !v.reads(v.f.Sites[0].Args[0], v.param(0)) || len(v.f.Sites[1].Targets) != 3 {
		t.Errorf("Any: the library function has no object, or Write has %d targets, want 3", len(v.f.Sites[1].Targets))
	}
}

// Of the callers that give one type of writer, the method is known.
func TestKnownTypeOfTheObject(t *testing.T) {
	x := loadLibrary(t)
	for f := range ssautil.AllFunctions(x.ld.Prog) {
		if f.String() != "example.com/fx.Any" {
			continue
		}
		var at ssa.CallInstruction
		for _, in := range f.Blocks[0].Instrs {
			if ci, ok := in.(ssa.CallInstruction); ok {
				at = ci
			}
		}
		objects := x.pkg.Library.Objects(at)
		if len(objects) != 1 || objects[0] != f.Params[0] {
			t.Fatalf("the objects %v, want the parameter w", objects)
		}
		own := f.Pkg.Pkg.Scope().Lookup("own").Type()
		sites := flow.Build(f, nil, flow.Opts{FieldPaths: true, ClosureFlow: true}).Sites
		part := Part{Types: map[ssa.Value]types.Type{f.Params[0]: types.NewPointer(own)}}
		if why := x.pkg.AddPart(f, FuncInfo{IID: iidOf(f)}, sites, iidOf, part); why != "" {
			t.Fatal(why)
		}
		v := &view{t: t, p: x.pkg.pb, f: x.pkg.pb.Functions[len(x.pkg.pb.Functions)-1]}
		if got, want := v.siteTexts(), []string{"library", "(*own).Write"}; !slices.Equal(got, want) {
			t.Errorf("the sites %q, want %q", got, want)
		}
	}
}

// With the order of the steps, each block states how many sites it has.
func TestOrderWithLibraryCalls(t *testing.T) {
	x := loadLibrary(t)
	x.pkg.StepOrder = true
	var got []uint32
	for _, b := range x.fn("example.com/fx.Branch").f.Blocks {
		got = append(got, b.Sites)
	}
	slices.Sort(got)
	if !slices.Equal(got, []uint32{0, 2, 2, 3}) {
		t.Errorf("the numbers of sites of the blocks are %d", got)
	}
}

// A method that the library can call later has a site that runs beside the rest.
func TestLaterLibraryCall(t *testing.T) {
	for word, want := range map[string]fpb.SiteKind{"calls": fpb.SiteKind_SITE_CALL, "later": fpb.SiteKind_SITE_GO} {
		x := loadLibrary(t)
		l, err := ParseLibraryCalls(word + " io.WriteString $0.Write($1)")
		if err != nil {
			t.Fatal(err)
		}
		if c := l.calls["io.WriteString"][0]; c.later != (word == "later") {
			t.Errorf("%s: later is %v", word, c.later)
		}
		x.pkg.Library.calls = l.calls
		n := 0
		for _, s := range x.fn("example.com/fx.Branch").f.Sites {
			if s.Kind == fpb.SiteKind_SITE_GO {
				n++
			}
		}
		if (n > 0) != (want == fpb.SiteKind_SITE_GO) {
			t.Errorf("%s: %d sites run beside the rest", word, n)
		}
	}
}

func TestParseLibraryCalls(t *testing.T) {
	for _, line := range []string{
		"calls fmt.Fprint", "calls fmt.Fprint $0", "calls fmt.Fprint $0.Write", "calls fmt.Fprint 0.Write($1)",
		"calls fmt.Fprint $0.Write(1)", "calls fmt.Fprint $0.Write(fmt.Sprint(1))", "calls fmt.Fprint $x.Write()",
		"wraps bufio.NewWriter", "wraps bufio.NewWriter w", "runs fmt.Fprint $0.Write($1)",
	} {
		if _, err := ParseLibraryCalls("# comment\n" + line); err == nil || !strings.Contains(err.Error(), "line 2") {
			t.Errorf("%q: the error %v", line, err)
		}
	}
	l, err := ParseLibraryCalls("calls (*a/b.C).Do $0.D.Run($1, (*a/b.C).Text($0, $2)) # comment")
	if err != nil {
		t.Fatal(err)
	}
	c := l.calls["(*a/b.C).Do"][0]
	if c.operand != 0 || !slices.Equal(c.fields, []string{"D"}) || c.method != "Run" || len(c.args) != 2 ||
		c.args[0].through != "" || !slices.Equal(c.args[0].operands, []int{1}) ||
		c.args[1].through != "(*a/b.C).Text" || !slices.Equal(c.args[1].operands, []int{0, 2}) {
		t.Errorf("read as %+v", c)
	}
}
