package loader

import (
	"go/build"
	"go/build/constraint"
	"testing"
)

// A left-out file counts only when a build with other custom tags, on the
// load's own operating system and architecture, would have it.
func TestBuildable(t *testing.T) {
	tc := tagCtx{minor: 22}
	other := "windows"
	if build.Default.GOOS == "windows" {
		other = "linux"
	}
	for _, c := range []struct {
		expr string
		want bool
	}{
		{"//go:build prod", true},
		{"//go:build !prod && prod", false},
		{"//go:build " + other + " && !appengine", false},
		{"//go:build " + build.Default.GOOS + " && appengine", true},
		{"//go:build race", false},
		{"//go:build ignore", false},
		{"//go:build go1.1", true},
		{"//go:build a && !b || c", true},
		{"//go:build !cgo", true},
		{"//go:build cgo", true},
		{"//go:build go1.99", true},
		{"//go:build !go1.21", false},
		{"//go:build !go1.23", true},
	} {
		x, err := constraint.Parse(c.expr)
		if err != nil {
			t.Fatal(err)
		}
		if got := tc.buildable(x); got != c.want {
			t.Errorf("%s: buildable = %v, want %v", c.expr, got, c.want)
		}
	}
	for name, want := range map[string]bool{
		"a_" + other + ".go":                false,
		"a_" + build.Default.GOOS + ".go":   true,
		"a_" + build.Default.GOARCH + ".go": true,
		"plain.go":                          true,
	} {
		if got := tc.nameMatches(name); got != want {
			t.Errorf("nameMatches(%s) = %v, want %v", name, got, want)
		}
	}
}

// A dotted custom tag whose first part names an architecture is a custom
// tag: when the repository's own files use it, it is possible.
func TestBuildableDottedCustomTag(t *testing.T) {
	other := "arm64"
	if build.Default.GOARCH == "arm64" {
		other = "amd64"
	}
	tc := tagCtx{minor: 22, maybe: map[string]bool{other + ".custom": true}}
	level := map[string]string{"amd64": "amd64.v3", "arm64": "arm64.v8.2"}
	for expr, want := range map[string]bool{
		"//go:build " + other + ".custom":  true,
		"//go:build !" + other + ".custom": true,
		"//go:build " + level[other]:       false,
	} {
		x, err := constraint.Parse(expr)
		if err != nil {
			t.Fatal(err)
		}
		if got := tc.buildable(x); got != want {
			t.Errorf("%s: buildable = %v, want %v", expr, got, want)
		}
	}
}

// A feature level of an architecture is not a custom tag: it is off on
// another architecture, and not known on the load's one (the binaries'
// GOAMD64 and similar settings are not known).
func TestBuildableFeatureLevel(t *testing.T) {
	tc := tagCtx{minor: 22, maybe: map[string]bool{}}
	level := map[string]string{"amd64": "amd64.v3", "arm64": "arm64.v8.2"}
	own, ok := level[build.Default.GOARCH]
	if !ok {
		t.Skip("no feature level case for " + build.Default.GOARCH)
	}
	other := "arm64"
	if build.Default.GOARCH == "arm64" {
		other = "amd64"
	}
	for expr, want := range map[string]bool{
		"//go:build " + own:          true,
		"//go:build " + level[other]: false,
		"//go:build prod":            false,
		// a dotted custom tag is not a feature level: off as an unknown
		// custom tag here, possible when the repository's files use it
		"//go:build " + other + ".custom":  false,
		"//go:build !" + other + ".custom": true,
	} {
		x, err := constraint.Parse(expr)
		if err != nil {
			t.Fatal(err)
		}
		if got := tc.buildable(x); got != want {
			t.Errorf("%s: buildable = %v, want %v", expr, got, want)
		}
	}
}
