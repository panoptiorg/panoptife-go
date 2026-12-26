package emit

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

const gqlEnumFixture = "../../fixtures/gqlenum/app"

// With --closed-sources a GraphQL endpoint lists the parts of the resolver
// arguments that the generated gqlgen unmarshalers decode through a gqlgen
// enum (IsValid true only on its constants, UnmarshalGQL that rejects the
// rest): the field Label, each element of Labels, the value behind Opt, and
// Occupation. Name is a plain string, and so is each element of Notes (a
// named string type with a String method, but not an enum); Loose's IsValid accepts a value that is not a
// constant; Parse fills its input with encoding/json, not from an argument;
// Early's unmarshaler stores the field before it tests the decoder's error.
func TestClosedSources(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: gqlEnumFixture, ClosedSources: true})
	res := fir["example.com/gqlenum/resolver"]
	if res == nil {
		t.Fatal("no Flow IR file for the resolver package")
	}
	if !hasFact(res, fpb.FactKind_FACT_CLOSED_SOURCES) {
		t.Error("the resolver file does not state FACT_CLOSED_SOURCES")
	}
	got := closedLines(res)
	want := []string{
		"Create graphql: param 1 .Label",
		"Create graphql: param 1 .Labels[]",
		"Create graphql: param 1 .Occupation",
		"Create graphql: param 1 .Opt*",
		"Early graphql: -",
		"Parse graphql: -",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("closed parts:\n got  %q\n want %q", got, want)
	}
}

// Without the option the endpoints have no closed parts and the files do not
// state the fact.
func TestClosedSourcesOff(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: gqlEnumFixture})
	for path, p := range fir {
		if hasFact(p, fpb.FactKind_FACT_CLOSED_SOURCES) {
			t.Errorf("%s states FACT_CLOSED_SOURCES without the option", path)
		}
		for _, f := range p.Functions {
			for _, e := range f.Endpoints {
				if len(e.Closed) > 0 {
					t.Errorf("%s: closed parts without the option", p.Strings[f.Symbol])
				}
			}
		}
	}
}

// closedLines spells each endpoint of p as "<method> <kind>: param <i>
// <path>" per closed part, or "-" when it has none; sorted.
func closedLines(p *fpb.FlowPackage) []string {
	var out []string
	for _, f := range p.Functions {
		sym := p.Strings[f.Symbol]
		name := sym[strings.LastIndex(sym, ".")+1:]
		for _, e := range f.Endpoints {
			head := name + " " + p.Strings[e.Kind] + ":"
			if len(e.Closed) == 0 {
				out = append(out, head+" -")
			}
			for _, c := range e.Closed {
				var b strings.Builder
				for _, s := range c.Path {
					switch {
					case s.GetElement():
						b.WriteString("[]")
					case s.GetDeref():
						b.WriteString("*")
					default:
						b.WriteString("." + p.Fields[s.GetField()].Name)
					}
				}
				out = append(out, fmt.Sprintf("%s param %d %s", head, c.Param, b.String()))
			}
		}
	}
	sort.Strings(out)
	return out
}
