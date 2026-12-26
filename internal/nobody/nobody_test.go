package nobody

import "testing"

func TestParse(t *testing.T) {
	l, err := Parse("# comment\n\npackage strings\npackage example.com/x/...\nfunction strings.ToUpper\nfunction (*example.com/x/lib.Store).Get\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := l.BlocksPackage("strings"); !ok {
		t.Error("strings not blocked")
	}
	if _, ok := l.BlocksPackage("example.com/x/lib"); !ok {
		t.Error("example.com/x/lib not blocked by subtree")
	}
	if _, ok := l.BlocksPackage("example.com/x/lib/deep"); !ok {
		t.Error("example.com/x/lib/deep not blocked by subtree")
	}
	if _, ok := l.BlocksPackage("example.com/x"); !ok {
		t.Error("the subtree rule covers the path itself")
	}
	if r, ok := l.BlocksFunction("strings.ToUpper"); !ok || r != "function strings.ToUpper" {
		t.Errorf("strings.ToUpper: %q %v", r, ok)
	}
	if _, ok := l.BlocksFunction("(example.com/x/lib.Store).Get"); !ok {
		t.Error("value receiver spelling must match the star rule")
	}
	if _, ok := l.BlocksFunction("(*strings.Builder).WriteString"); ok {
		t.Error("unrelated function blocked")
	}
	for _, bad := range []string{"package", "function", "entry foo", "package /..."} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
	if l, err := Parse(""); err != nil || l == nil {
		t.Errorf("empty list: %v", err)
	}
}
