package flowir

import (
	"testing"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// versionCopies are the copies of a cell that clear deref: each one is a
// version that a read of the cell took.
func (v *view) versionCopies() []*fpb.Step {
	v.t.Helper()
	var out []*fpb.Step
	for _, s := range v.f.Steps {
		if s.Op == fpb.Op_OP_COPY && s.Clear != nil && v.content(s.Clear) == "deref" {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		v.t.Fatalf("no version of a cell\n%s", Text(v.p))
	}
	return out
}

// valueReadFrom is the node that a deref read of the version ver names.
func (v *view) valueReadFrom(ver uint32) uint32 {
	v.t.Helper()
	for _, s := range v.f.Steps {
		if s.Op == fpb.Op_OP_LOAD && v.content(s.Content) == "deref" && s.From == ver {
			return s.To
		}
	}
	v.t.Fatalf("the version %d is never read\n%s", ver, Text(v.p))
	return 0
}

// storedBack reports whether a deref store carries the value node val into the
// cell node cell.
func (v *view) storedBack(val, cell uint32) bool {
	for _, s := range v.steps(fpb.Op_OP_STORE, "deref") {
		if s.From == val && s.To == cell {
			return true
		}
	}
	return false
}

// TRUE twins: the code reads a cell into a version, writes through the
// reference it got (an element, an entry, a field), and then reads the cell
// itself. The write must reach the cell, so the value read from the version is
// stored back into it.
func TestWriteThroughAValueReadFromAVersionReachesTheCell(t *testing.T) {
	x := load(t, `package fx

import "sort"

type box struct{ v string }

func useSlice([]string)
func useMap(map[string]string)
func useBox(*box)

func Slice(items []string) {
	s := make([]string, 1)
	f := func() { _ = s }
	_ = f
	copy(s, items)
	useSlice(s)
}

func Map(k, v string) {
	m := map[string]string{}
	f := func() { _ = m }
	_ = f
	m[k] = v
	useMap(m)
}

func Pointer(s string) {
	p := &box{}
	f := func() { _ = p }
	_ = f
	p.v = s
	useBox(p)
}

func SortClosure(items []string) {
	sorted := make([]string, len(items))
	copy(sorted, items)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
}

func CalledClosure(items []string) bool {
	sorted := make([]string, len(items))
	copy(sorted, items)
	less := func(i, j int) bool { return sorted[i] < sorted[j] }
	return less(0, 1)
}
`)
	for _, name := range []string{"Slice", "Map", "Pointer", "SortClosure", "CalledClosure"} {
		f := x.fn("example.com/fx." + name)
		cps := f.versionCopies()
		if len(cps) != 1 {
			t.Fatalf("%s: want one version read, have %d\n%s", name, len(cps), Text(f.p))
		}
		cell, ver := cps[0].From, cps[0].To
		val := f.valueReadFrom(ver)
		if !f.storedBack(val, cell) {
			t.Errorf("%s: the value read from the version must be stored back into the cell\n%s", name, Text(f.p))
		}
	}
}

// FALSE twins: after the write through the reference, the code overwrites the
// whole cell with a clean value and then reads the cell with nothing in
// between. That read takes a version of the cell, and the version is a copy
// that clears deref, so the old elements must not reach it.
func TestAnOverwriteAfterAWriteThroughAReferenceHidesTheOldElements(t *testing.T) {
	x := load(t, `package fx

type box struct{ v string }

func Slice(items []string) string {
	s := make([]string, 1)
	f := func() { _ = s }
	_ = f
	copy(s, items)
	s = make([]string, 1)
	return s[0]
}

func Map(k, v string) string {
	m := map[string]string{}
	f := func() { _ = m }
	_ = f
	m[k] = v
	m = map[string]string{}
	return m[k]
}

func Pointer(s string) string {
	p := &box{}
	f := func() { _ = p }
	_ = f
	p.v = s
	p = &box{}
	return p.v
}
`)
	for _, name := range []string{"Slice", "Map", "Pointer"} {
		f := x.fn("example.com/fx." + name)
		cps := f.versionCopies()
		if len(cps) != 2 {
			t.Fatalf("%s: want the read before and the read after the overwrite, have %d versions\n%s", name, len(cps), Text(f.p))
		}
		if cps[1].From != cps[0].From {
			t.Errorf("%s: the read after the overwrite must take a version of the same cell\n%s", name, Text(f.p))
		}
		old := f.valueReadFrom(cps[0].To)
		clean := f.valueReadFrom(cps[1].To)
		for _, s := range f.f.Steps {
			if s.From == old && (s.To == cps[0].To || s.To == cps[1].To || s.To == clean) {
				t.Errorf("%s: the value written through the reference must not reach the read after the overwrite: %+v\n%s", name, s, Text(f.p))
			}
		}
	}
}
