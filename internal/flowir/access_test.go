package flowir

import (
	"strings"
	"testing"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// fieldSteps are the dump lines of the LOAD and STORE steps of the function
// with a field content, without the node numbers.
func fieldSteps(v *view) []string {
	var out []string
	for _, line := range strings.Split(Text(&fpb.FlowPackage{Types: v.p.Types, Fields: v.p.Fields, Consts: v.p.Consts, Strings: v.p.Strings, Manifest: v.p.Manifest, Functions: []*fpb.FlowFunction{v.f}}), "\n") {
		if !strings.Contains(line, " field(") {
			continue
		}
		f := strings.Fields(line)
		// "step A -> B OP content decl=[...] @l:c"
		out = append(out, strings.Join(f[4:], " "))
	}
	return out
}

func TestAccessFacts(t *testing.T) {
	x := load(t, `package fx

type Inner struct{ X string }

type Outer struct {
	Inner
	Y string
}

func Read(o *Outer) string { return o.Y }

func Promoted(o *Outer) string { return o.X }

func Explicit(o *Outer) string { return o.Inner.X }

func Write(o *Outer, v string) { o.Y = v }

func Lit(v string) *Outer { return &Outer{Y: v} }

func Unkeyed(v string) *Inner { return &Inner{v} }

func Value(o Outer) string { return o.Y }

func Addr(o *Outer) *string { return &o.Y }

type Box[T any] struct{ V T }

func Generic(b *Box[string]) string { return b.V }
`)
	const outer, inner = "decl=[example.com/fx.Outer]", "decl=[example.com/fx.Inner]"
	cases := map[string][]string{
		"Read": {"LOAD field(example.com/fx.Outer.Y) " + outer + " @10:39"},
		// the hop through the embedded struct names no field in the source
		"Promoted": {
			"LOAD field(example.com/fx.Outer.Inner) " + outer,
			"STORE field(example.com/fx.Outer.Inner) " + outer,
			"LOAD field(example.com/fx.Inner.X) " + inner + " @12:43",
		},
		"Explicit": {
			"LOAD field(example.com/fx.Outer.Inner) " + outer + " @14:43",
			"STORE field(example.com/fx.Outer.Inner) " + outer + " @14:43",
			"LOAD field(example.com/fx.Inner.X) " + inner + " @14:49",
		},
		"Write": {"STORE field(example.com/fx.Outer.Y) " + outer + " @16:36"},
		// the key of the literal, not the colon
		"Lit": {"STORE field(example.com/fx.Outer.Y) " + outer + " @18:43"},
		// no field name in an unkeyed literal
		"Unkeyed": {"STORE field(example.com/fx.Inner.X) " + inner},
		"Value":   {"LOAD field(example.com/fx.Outer.Y) " + outer + " @22:39"},
		// an instance names its generic type too, without type arguments
		"Generic": {"LOAD field(example.com/fx.Box[string].V) decl=[example.com/fx.Box[string],example.com/fx.Box] @28:48"},
		"Addr": {
			"LOAD field(example.com/fx.Outer.Y) " + outer + " @24:41",
			"STORE field(example.com/fx.Outer.Y) " + outer + " @24:41",
		},
	}
	for name, want := range cases {
		v := x.fn("example.com/fx." + name)
		got := fieldSteps(v)
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s:\n got %q\nwant %q", name, got, want)
		}
	}
	for _, k := range []fpb.FactKind{fpb.FactKind_FACT_DECL_TYPES, fpb.FactKind_FACT_ACCESS_POSITIONS} {
		if !hasFact(x.pkg, k) {
			t.Errorf("the manifest must list %s", k)
		}
	}
}
