package emit

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
	"testing"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

const fmtVerbsFixture = "../../fixtures/fmtverbs/app"

// With --format-verbs a variadic element that a printf-like call prints only
// as its type name (%T) or address (%p of a pointer) reaches the slice through
// a DERIVE_TYPE_NAME / DERIVE_ADDRESS step; every other element is stored as
// before. Printf-like: fmt and log, and the wrappers that pass the format and
// the arguments on (lib.Errorf, lib.Wrap of Errorf, (*lib.Logger).Warnf), in a
// dependency module, and lib.Warnf, whose message helper prints the
// arguments alone only when the format is empty. lib.Keep, lib.Swap, lib.Leak
// lib.Infof, lib.RangeF and lib.GotoF have the signature but are not. A
// method expression call (lib.L.Logf(recv, ...)) has the receiver as its
// first argument.
func TestFormatVerbs(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: fmtVerbsFixture, FormatVerbs: true})
	app := fir["example.com/fmtverbs/app"]
	if app == nil {
		t.Fatal("no Flow IR file for the app package")
	}
	if !hasFact(app, fpb.FactKind_FACT_FORMAT_VERBS) {
		t.Error("the app file does not state FACT_FORMAT_VERBS")
	}
	got := formatDeriveLines(t, app, "Handle")
	want := []string{
		"17 TYPE_NAME", // lib.Errorf("type %T, err %v", r, s)
		"18 TYPE_NAME", // lib.Wrap("%s / %T", s, r)
		"19 ADDRESS",   // (&lib.Logger{}).Warnf("ptr %p", r)
		"22 TYPE_NAME", // fmt.Printf("%T\n", r, s): r only; s is an extra argument
		"23 TYPE_NAME", // fmt.Fprintf(os.Stderr, "%*d %T\n", n, n, m): m only
		"31 TYPE_NAME", // fmt.Printf("%T %d\n", r): %d has no argument (MISSING)
		"32 TYPE_NAME", // fmt.Printf("%[2]T %[1]v\n", s, r): r only
		"33 TYPE_NAME", // fmt.Sprintf("%%T %T", s)
		"35 TYPE_NAME", // lib.Warnf(ctx, "warn %T: %v", r, s), through a message helper
		"41 TYPE_NAME", // lib.L{}.Logf("pre", "%T", r): a method with the receiver first
	}
	if strings.Join(got, "; ") != strings.Join(want, "; ") {
		t.Errorf("format derives:\n got  %v\n want %v", got, want)
	}
}

// formatDeriveLines lists, for the function named fn, each DERIVE_TYPE_NAME /
// DERIVE_ADDRESS step as "<line of its result node> <how>", sorted.
func formatDeriveLines(t *testing.T, p *fpb.FlowPackage, fn string) []string {
	t.Helper()
	var out []string
	found := false
	for _, f := range p.Functions {
		if !strings.HasSuffix(p.Strings[f.Symbol], "."+fn) {
			continue
		}
		found = true
		for _, s := range f.Steps {
			if s.Op != fpb.Op_OP_DERIVE {
				continue
			}
			switch s.How {
			case fpb.DeriveHow_DERIVE_TYPE_NAME, fpb.DeriveHow_DERIVE_ADDRESS:
				how := strings.TrimPrefix(s.How.String(), "DERIVE_")
				out = append(out, fmt.Sprintf("%d %s", f.Nodes[s.To].Line, how))
			}
		}
	}
	if !found {
		t.Fatalf("no function %s", fn)
	}
	sort.Strings(out)
	return out
}

// Without the option the files are those of the build before it; with it,
// the CGF is the same and only the Flow IR of packages with such calls changes.
func TestFormatVerbsOffUnchanged(t *testing.T) {
	off := flowIRBytes(t, Options{RepoDir: fmtVerbsFixture})
	on := flowIRBytes(t, Options{RepoDir: fmtVerbsFixture, FormatVerbs: true})
	if len(on) != len(off) {
		t.Fatalf("files: off %d, on %d", len(off), len(on))
	}
	for name, b := range off {
		same := bytes.Equal(b, on[name])
		switch {
		case strings.HasPrefix(name, "cgf/") && !same:
			t.Errorf("%s differs between the option off and on", name)
		case name == "fir/example.com_fmtverbs_app.pb" && same:
			t.Errorf("%s is the same with the option on", name)
		}
	}
}
