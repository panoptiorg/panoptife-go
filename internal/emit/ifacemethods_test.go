package emit

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/panoptiorg/panoptife-go/internal/flowir"
	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
	"google.golang.org/protobuf/proto"
)

// The method sets of the interface types in the type table: one declared in
// scope, one out of scope, one that embeds another (flattened), and error;
// the empty interface and a type parameter get no entry. any and interface{} spell the
// same signature.
func TestIfaceMethods(t *testing.T) {
	o := Options{RepoDir: "../../fixtures/ifacemethods", Scope: "./app", IfaceMethods: true, FlowIRDir: t.TempDir()}
	runCGF(t, o)
	b, err := os.ReadFile(filepath.Join(o.FlowIRDir, flowFile(t, o.FlowIRDir, "example.com/ifm/app")))
	if err != nil {
		t.Fatal(err)
	}
	p, err := flowir.Read(b)
	if err != nil {
		t.Fatal(err)
	}
	if !hasFact(p, fpb.FactKind_FACT_IFACE_METHODS) {
		t.Fatal("FACT_IFACE_METHODS not stated")
	}
	got := map[string][]string{}
	last := uint32(0)
	for _, e := range p.IfaceMethods {
		if e.Type <= last {
			t.Errorf("entries not sorted by type: %d after %d", e.Type, last)
		}
		last = e.Type
		var ms []string
		for _, m := range e.Methods {
			ms = append(ms, p.Strings[m])
		}
		got[p.Types[e.Type]] = ms
	}
	sql := []string{"ToSql() (string, []any, error)"}
	want := map[string][]string{
		"example.com/ifm/app.sqlizer":    sql,
		"example.com/ifm/dep.Sqlizer":    sql,
		"example.com/ifm/app.readCloser": {"Close() error", "Read([]byte) (int, error)"},
		"error":                          {"Error() string"},
	}
	for typ, ms := range want {
		if !reflect.DeepEqual(got[typ], ms) {
			t.Errorf("%s: methods %q, want %q", typ, got[typ], ms)
		}
	}
	for typ := range got {
		if _, ok := want[typ]; !ok {
			t.Errorf("unexpected entry %s: %q", typ, got[typ])
		}
	}
	for i, typ := range p.Types {
		if typ == "any" || typ == "interface{}" {
			for _, e := range p.IfaceMethods {
				if e.Type == uint32(i) {
					t.Errorf("the empty interface has an entry")
				}
			}
		}
	}

	// without the option: no fact and no table
	o2 := Options{RepoDir: o.RepoDir, Scope: o.Scope, FlowIRDir: t.TempDir()}
	runCGF(t, o2)
	b2, err := os.ReadFile(filepath.Join(o2.FlowIRDir, flowFile(t, o2.FlowIRDir, "example.com/ifm/app")))
	if err != nil {
		t.Fatal(err)
	}
	p2, err := flowir.Read(b2)
	if err != nil {
		t.Fatal(err)
	}
	if hasFact(p2, fpb.FactKind_FACT_IFACE_METHODS) || len(p2.IfaceMethods) > 0 {
		t.Error("iface_methods written without the option")
	}
	// with it, the rest of the file is the same: the table, its fact and
	// the method strings, added at the end of the string table, are all
	// that differ
	if len(p.Strings) < len(p2.Strings) {
		t.Fatalf("string table shrank: %d < %d", len(p.Strings), len(p2.Strings))
	}
	q := proto.Clone(p).(*fpb.FlowPackage)
	q.IfaceMethods = nil
	q.Strings = q.Strings[:len(p2.Strings)]
	var facts []fpb.FactKind
	for _, f := range q.Manifest.Facts {
		if f != fpb.FactKind_FACT_IFACE_METHODS {
			facts = append(facts, f)
		}
	}
	q.Manifest.Facts = facts
	if !proto.Equal(q, p2) {
		t.Error("the option changes more than iface_methods, its fact and the new strings")
	}
}

// flowFile is the name of the Flow IR file of package pkg in dir.
func flowFile(t *testing.T, dir, pkg string) string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "*.pb"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		p, err := flowir.Read(b)
		if err == nil && p.Package == pkg {
			return filepath.Base(f)
		}
	}
	t.Fatalf("no Flow IR file for %s in %s", pkg, dir)
	return ""
}
