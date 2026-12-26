package flowir

import (
	"slices"
	"testing"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// sameObject reports whether the graph states that nodes a and b are one
// object.
func sameObject(v *view, a, b uint32) bool {
	return slices.ContainsFunc(v.f.Same, func(s *fpb.Same) bool {
		return s.A == min(a, b) && s.B == max(a, b)
	})
}

// returned is the node that is copied into the one return node.
func returned(v *view) uint32 {
	v.t.Helper()
	rets := v2(v, fpb.NodeKind_NODE_RETURN)
	if len(rets) == 1 {
		for _, s := range v.f.Steps {
			if s.Op == fpb.Op_OP_COPY && s.To == rets[0] {
				return s.From
			}
		}
	}
	v.t.Fatalf("want one return node with a copy into it, have %d\n%s", len(rets), Text(v.p))
	return 0
}

// A conversion that changes only the type of a reference gives the same object.
func TestReferenceConversionIsSameObject(t *testing.T) {
	x := load(t, `package fx

type list []string

func Send(c chan string) chan<- string { return c }

func Base(l list) []string { return l }

func Named(s []string) list { return list(s) }
`)
	for _, name := range []string{"Send", "Base", "Named"} {
		f := x.fn("example.com/fx." + name)
		from, to := f.param(0), returned(f)
		if from == to || !f.reads(to, from) {
			t.Errorf("%s: node %d must be a copy of the parameter %d\n%s", name, to, from, Text(f.p))
		}
		if !sameObject(f, from, to) {
			t.Errorf("%s: nodes %d and %d are not stated as one object\n%s", name, from, to, Text(f.p))
		}
	}
}

// A converted struct has the fields of its new type, and each one holds what
// the field at the same place held.
func TestStructConversionCopiesEachField(t *testing.T) {
	x := load(t, `package fx

type A struct{ f, g string }
type B A

func use(B) {}

func F(p *A) {
	use(B(*p))
}
`)
	f := x.fn("example.com/fx.F")
	to := f.f.Sites[0].Args[0]
	for _, name := range []string{"f", "g"} {
		ld := f.one(fpb.Op_OP_LOAD, "A."+name)
		st := f.one(fpb.Op_OP_STORE, "B."+name)
		if st.From != ld.To {
			t.Errorf("%s: B.%s gets node %d, want the value of A.%s (node %d)", name, name, st.From, name, ld.To)
		}
		if st.To != to {
			t.Errorf("%s: the store goes to node %d, want the converted value %d", name, st.To, to)
		}
		if !f.reads(to, ld.From) {
			t.Errorf("%s: the field is loaded from node %d, which is not the source of the conversion\n%s", name, ld.From, Text(f.p))
		}
	}
}

func TestSelectSendStoresElement(t *testing.T) {
	x := load(t, `package fx

func F(c, d chan string, v, w string) {
	select {
	case c <- v:
	case <-d:
	case d <- w:
	}
}
`)
	f := x.fn("example.com/fx.F")
	stores := f.steps(fpb.Op_OP_STORE, "element")
	if len(stores) != 2 {
		t.Fatalf("want one element store per send case, have %d\n%s", len(stores), Text(f.p))
	}
	for i, want := range [][2]uint32{{f.param(2), f.param(0)}, {f.param(3), f.param(1)}} {
		if stores[i].From != want[0] || stores[i].To != want[1] {
			t.Errorf("send %d: store %d -> %d, want %d -> %d", i, stores[i].From, stores[i].To, want[0], want[1])
		}
	}
}

// The value of a whole array, like that of a struct, is a copy of the object:
// no content named deref lies between the two.
func TestWholeArrayThroughPointer(t *testing.T) {
	x := load(t, `package fx

type arr [2]string

func Load(p *arr) arr { return *p }

func Store(p *arr, v arr) { *p = v }

type ref *arr

func Convert(p *arr) ref { return ref(p) }
`)
	f := x.fn("example.com/fx.Load")
	if got := returned(f); !f.reads(got, f.param(0)) {
		t.Errorf("Load: the result is not a copy of *p\n%s", Text(f.p))
	}
	if n := len(f.steps(fpb.Op_OP_LOAD, "deref")); n != 0 {
		t.Errorf("Load: %d deref loads\n%s", n, Text(f.p))
	}

	f = x.fn("example.com/fx.Store")
	if n := len(f.steps(fpb.Op_OP_STORE, "deref")); n != 0 {
		t.Errorf("Store: %d deref stores\n%s", n, Text(f.p))
	}
	// v is a parameter that is kept in memory or not: in both cases its value
	// reaches p by plain copies
	if !f.reads(f.param(0), f.param(1)) {
		t.Errorf("Store: v is not copied into the object p\n%s", Text(f.p))
	}

	// a pointer to an array is an object: its copy is the same object
	f = x.fn("example.com/fx.Convert")
	if from, to := f.param(0), returned(f); !sameObject(f, from, to) {
		t.Errorf("Convert: nodes %d and %d are not stated as one object\n%s", from, to, Text(f.p))
	}
}

// The zero values of two struct types are two keys.
func TestZeroStructConstantNamesItsType(t *testing.T) {
	x := load(t, `package fx

import "context"

type kA struct{}
type kB struct{}

func F(ctx context.Context) {
	ctx.Value(kA{})
	ctx.Value(kB{})
}

func M(m map[any]string, v string) {
	m[kA{}] = v
	m[kB{}] = v
}
`)
	f := x.fn("example.com/fx.F")
	if len(f.f.Sites) != 2 {
		t.Fatalf("want 2 sites, have %d", len(f.f.Sites))
	}
	var texts []string
	for _, s := range f.f.Sites {
		// the key is converted to an interface: follow the copy to the constant
		key := s.Args[len(s.Args)-1]
		for _, st := range f.f.Steps {
			if st.Op == fpb.Op_OP_COPY && st.To == key {
				key = st.From
			}
		}
		n := f.f.Nodes[key]
		if n.Kind != fpb.NodeKind_NODE_CONST {
			t.Fatalf("the key is not a constant: %v\n%s", n.Kind, Text(f.p))
		}
		texts = append(texts, f.p.Consts[n.ConstText])
	}
	if want := []string{"example.com/fx.kA{}", "example.com/fx.kB{}"}; !slices.Equal(texts, want) {
		t.Errorf("constant texts %q, want %q", texts, want)
	}
}

// A store of a whole struct into a local object makes a new version: the old
// content does not reach a later read.
func TestWholeStoreDropsOldContent(t *testing.T) {
	x := load(t, `package fx

type U struct{ a, b string }

func use(string) {}

func Reset(v string) {
	var u U
	u.a = v
	u = U{}
	use(u.a)
}

func Replace(v string, w U) {
	var u U
	u.a = v
	u = w
	use(u.a)
}
`)
	for _, name := range []string{"Reset", "Replace"} {
		f := x.fn("example.com/fx." + name)
		written := f.one(fpb.Op_OP_STORE, "U.a").To
		read := f.one(fpb.Op_OP_LOAD, "U.a").From
		// every node whose content can reach the object that is read
		reach := []uint32{read}
		for i := 0; i < len(reach); i++ {
			for _, s := range f.f.Steps {
				if s.Op == fpb.Op_OP_COPY && s.To == reach[i] && !slices.Contains(reach, s.From) {
					reach = append(reach, s.From)
				}
			}
		}
		if slices.Contains(reach, written) {
			t.Errorf("%s: the read of node %d sees node %d, written before the whole store\n%s", name, read, written, Text(f.p))
		}
		for _, n := range reach {
			if sameObject(f, n, written) {
				t.Errorf("%s: node %d is the same object as the written node %d", name, n, written)
			}
		}
		if name == "Replace" && !slices.ContainsFunc(reach, func(n uint32) bool { return f.reads(n, f.param(1)) }) {
			t.Errorf("%s: the new value w does not reach the read\n%s", name, Text(f.p))
		}
	}
}
