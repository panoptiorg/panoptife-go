package emit

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

const fvPkg = "example.com/fvapp"

func runFunctionValues(t *testing.T, on bool) *fpb.FlowPackage {
	t.Helper()
	_, fir := runFlowIR(t, Options{RepoDir: "../../fixtures/funcvalues", FunctionValues: on})
	p := fir[fvPkg]
	if p == nil {
		t.Fatalf("no Flow IR file for %s", fvPkg)
	}
	return p
}

// recordText spells a function that only hands its parameters to one call and
// returns what the call returns: "<call kind> <callee>(<parameter>, ...) ->
// <return>, ...". Anything else is spelled as "other".
func recordText(p *fpb.FlowPackage, f *fpb.FlowFunction) string {
	if len(f.Sites) != 1 {
		return "other"
	}
	s := f.Sites[0]
	var args, rets []string
	for _, a := range s.Args {
		if n := f.Nodes[a]; n.Kind == fpb.NodeKind_NODE_PARAM {
			args = append(args, fmt.Sprint("p", n.Index))
		} else {
			return "other"
		}
	}
	for _, st := range f.Steps {
		from, to := f.Nodes[st.From], f.Nodes[st.To]
		if st.Op != fpb.Op_OP_COPY || from.Kind != fpb.NodeKind_NODE_RESULT || to.Kind != fpb.NodeKind_NODE_RETURN {
			return "other"
		}
		rets = append(rets, fmt.Sprintf("r%d=%d", to.Index, from.Index))
	}
	kind := map[fpb.Dispatch]string{
		fpb.Dispatch_DISPATCH_STATIC: "static", fpb.Dispatch_DISPATCH_INTERFACE: "interface", fpb.Dispatch_DISPATCH_FUNC_VALUE: "value",
	}[s.Dispatch]
	return fmt.Sprintf("%s %s(%s) -> %s", kind, p.Strings[s.Callee], strings.Join(args, ", "), strings.Join(rets, ", "))
}

// With --function-values each library function that the package uses as a value
// has one record, which calls the function with the arguments in their order.
func TestFunctionValuesHaveRecords(t *testing.T) {
	p := runFunctionValues(t, true)
	byIID := map[string]*fpb.FlowFunction{}
	var got []string
	for _, f := range p.Functions {
		byIID[f.Iid] = f
		if name := p.Strings[f.Symbol]; strings.HasSuffix(name, "$value") {
			got = append(got, name+": "+recordText(p, f))
		}
	}
	sort.Strings(got)
	want := []string{
		"(*strings.Replacer).Replace$bound$value: static (*strings.Replacer).Replace(p1, p0) -> r0=0",
		"(*strings.Replacer).Replace$thunk$value: static (*strings.Replacer).Replace(p0, p1) -> r0=0",
		"(io.Reader).Read$bound$value: interface (io.Reader).Read(p1, p0) -> r0=0, r1=1",
		"strings.ToLower$value: static strings.ToLower(p0) -> r0=0",
		"strings.ToUpper$value: static strings.ToUpper(p0) -> r0=0",
		"strings.TrimSpace$value: static strings.TrimSpace(p0) -> r0=0",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("records:\n got  %s\n want %s", strings.Join(got, "\n      "), strings.Join(want, "\n      "))
	}
	// every value names a function that has a record
	for _, f := range p.Functions {
		for _, n := range f.Nodes {
			if n.Kind == fpb.NodeKind_NODE_FUNC_REF && byIID[n.Func] == nil {
				t.Errorf("%s: a function value names %s, which has no record", p.Strings[f.Symbol], n.Func)
			}
		}
	}
}

// siteText spells the calls of function name: "<kind> <callee>".
func siteText(t *testing.T, p *fpb.FlowPackage, name string) string {
	t.Helper()
	for _, f := range p.Functions {
		if p.Strings[f.Symbol] != fvPkg+"."+name {
			continue
		}
		var out []string
		for _, s := range f.Sites {
			switch s.Dispatch {
			case fpb.Dispatch_DISPATCH_FUNC_VALUE:
				out = append(out, "value")
			case fpb.Dispatch_DISPATCH_STATIC:
				out = append(out, "static "+p.Strings[s.Callee])
			default:
				out = append(out, "other")
			}
		}
		return strings.Join(out, ", ")
	}
	t.Fatalf("no function %s", name)
	return ""
}

// A call of a package variable that only its initializer writes is a call of
// the function. A variable with a second write stays a value, and so does a
// function literal, whose captured variables a direct call would lose.
func TestFunctionValueCalls(t *testing.T) {
	on, off := runFunctionValues(t, true), runFunctionValues(t, false)
	for _, c := range []struct{ name, on, off string }{
		{"ByVariable", "static strings.ToLower", "value"},
		{"ByOpenVariable", "value", "value"},
		{"ByLiteral", "value", "value"},
		{"ByOwn", "static " + fvPkg + ".apply", "static " + fvPkg + ".apply"},
	} {
		if got := siteText(t, on, c.name); got != c.on {
			t.Errorf("%s with the option: %s, want %s", c.name, got, c.on)
		}
		if got := siteText(t, off, c.name); got != c.off {
			t.Errorf("%s without the option: %s, want %s", c.name, got, c.off)
		}
	}
	for _, f := range off.Functions {
		if strings.HasSuffix(off.Strings[f.Symbol], "$value") {
			t.Errorf("without the option there is a record %s", off.Strings[f.Symbol])
		}
	}
}
