package emit

import (
	"strings"
	"testing"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// A library can hold a function in a package variable. A call through it has the
// name of the variable, so that a rule can describe it like a function. When the
// program writes a function of its own into the variable, the call can reach that
// function, and it stays the call of a value.
func TestCallThroughTheVariableOfALibrary(t *testing.T) {
	for folder, want := range map[string]string{
		"read":    "static flag.Usage []",
		"written": "value  [example.com/libvariable.help]",
	} {
		_, fir := runFlowIR(t, Options{RepoDir: "testdata/libraryvariable/" + folder})
		p := fir["example.com/libvariable"]
		if p == nil {
			t.Fatalf("%s: no Flow IR file", folder)
		}
		var got string
		for _, f := range p.Functions {
			if p.Strings[f.Symbol] != "example.com/libvariable.Show" || len(f.Sites) != 1 {
				continue
			}
			s := f.Sites[0]
			kind := map[fpb.Dispatch]string{fpb.Dispatch_DISPATCH_STATIC: "static", fpb.Dispatch_DISPATCH_FUNC_VALUE: "value"}[s.Dispatch]
			var targets []string
			for _, i := range s.Targets {
				if c := p.Callees[i]; c.Iid != "" {
					targets = append(targets, p.Strings[c.Symbol])
				}
			}
			got = kind + " " + p.Strings[s.Callee] + " [" + strings.Join(targets, " ") + "]"
		}
		if got != want {
			t.Errorf("%s: the call is %q, want %q", folder, got, want)
		}
	}
}
