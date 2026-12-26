package emit

import (
	"strings"
	"testing"

	"github.com/panoptiorg/panoptife-go/internal/flowir"
	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

const pbDepFixture = "../../fixtures/pbdep/app"

// A generated protobuf getter of a dependency package gets its Flow IR body
// without --flow-ir-deps: the load of its field, with the field's declaring
// type. Look-alikes keep no body: a Get method with no field behind it, a
// generated message's getter that does more than read the field, a getter of
// a struct that is no generated message, and a plain function. The generated
// String of a message gets the load of each exported field into the returned
// text, and that of an enum the copy of the receiver; String methods of other
// code keep no body.
func TestPbDependencyGetters(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: pbDepFixture})
	lib := fir["example.com/pbdep/lib"]
	if lib == nil {
		t.Fatal("no Flow IR file for the dependency package")
	}
	dump := flowir.Text(lib)
	for _, c := range []struct{ fn, step string }{
		{"(*example.com/pbdep/lib.Date).GetYear", "LOAD field(example.com/pbdep/lib.Date.Year) decl=[example.com/pbdep/lib.Date]"},
		{"(*example.com/pbdep/lib.Date).GetNote", "LOAD field(example.com/pbdep/lib.Date.Note) decl=[example.com/pbdep/lib.Date]"},
		{"(*example.com/pbdep/lib.Order).GetNumber", "LOAD field(example.com/pbdep/lib.Order.Number) decl=[example.com/pbdep/lib.Order]"},
		{"(*example.com/pbdep/lib.Older).GetName", "LOAD field(example.com/pbdep/lib.Older.Name) decl=[example.com/pbdep/lib.Older]"},
	} {
		f := depFunc(t, fir, c.fn)
		if f == nil || f.Body != fpb.BodyState_BODY_ANALYSED {
			t.Errorf("%s: no analysed body", c.fn)
		}
		if !strings.Contains(dump, c.step) {
			t.Errorf("%s: no step %q in\n%s", c.fn, c.step, dump)
		}
	}
	for _, c := range []struct {
		fn    string
		steps []string
	}{
		{"(*example.com/pbdep/lib.Card).GetPan", []string{"LOAD field(example.com/pbdep/lib.Card.Pan)", "LOAD deref"}},
		{"(*example.com/pbdep/lib.Card).GetDay", []string{"LOAD field(example.com/pbdep/lib.Card.Day)", "LOAD deref"}},
		{"(*example.com/pbdep/lib.Card).GetPhone", []string{"LOAD field(example.com/pbdep/lib.Card.Owner)", "COPY", "LOAD field(example.com/pbdep/lib.Card_Phone.Phone)"}},
		{"(example.com/pbdep/lib.Kind).Number", []string{"COPY"}},
		{"(example.com/pbdep/lib.Kind).Enum", []string{"STORE deref", "COPY"}},
		{"(*example.com/pbdep/lib.Card).GetEmail", []string{"LOAD field(example.com/pbdep/lib.Card.Owner)", "COPY", "LOAD field(example.com/pbdep/lib.Card_Email.Email)"}},
	} {
		if depFunc(t, fir, c.fn) == nil {
			t.Errorf("%s: no body", c.fn)
			continue
		}
		rest := funcText(dump, c.fn)
		for _, step := range c.steps {
			_, after, ok := strings.Cut(rest, step)
			if !ok {
				t.Errorf("%s: no step %q in the order of %q in\n%s", c.fn, step, c.steps, funcText(dump, c.fn))
				break
			}
			rest = after
		}
	}
	for _, c := range []struct{ fn, step string }{
		{"(*example.com/pbdep/lib.Date).String", "LOAD field(example.com/pbdep/lib.Date.Year)"},
		{"(*example.com/pbdep/lib.Date).String", "LOAD field(example.com/pbdep/lib.Date.Note)"},
		{"(example.com/pbdep/lib.Kind).String", "COPY"},
		{"(*example.com/pbdep/lib.Older).String", "LOAD field(example.com/pbdep/lib.Older.Name)"},
	} {
		f := depFunc(t, fir, c.fn)
		if f == nil || f.Body != fpb.BodyState_BODY_ANALYSED {
			t.Errorf("%s: no analysed body", c.fn)
			continue
		}
		if !strings.Contains(funcText(dump, c.fn), c.step) {
			t.Errorf("%s: no step %q in\n%s", c.fn, c.step, funcText(dump, c.fn))
		}
	}
	if txt := funcText(dump, "(*example.com/pbdep/lib.Date).String"); strings.Count(txt, "DERIVE") != 2 || strings.Contains(txt, "state") {
		t.Errorf("Date.String: want one derive for each of the 2 exported fields and no state field:\n%s", txt)
	}
	for _, fn := range []string{
		"(*example.com/pbdep/lib.Count).String",
		"(example.com/pbdep/lib.Mood).String",
		"(*example.com/pbdep/lib.Date).GetLabel",
		"(*example.com/pbdep/lib.Order).GetOwner",
		"(*example.com/pbdep/lib.Count).GetN",
		"(*example.com/pbdep/lib.Card).GetCvv",
		"(example.com/pbdep/lib.Mood).Number",
		"(*example.com/pbdep/lib.Plain).GetX",
		"(*example.com/pbdep/lib.Older).GetN",
		"example.com/pbdep/lib.Helper",
	} {
		if depFunc(t, fir, fn) != nil {
			t.Errorf("%s must have no body", fn)
		}
	}
	app := fir["example.com/pbdep/app"]
	if app == nil {
		t.Fatal("no Flow IR file for the app")
	}
	linked := map[string]bool{}
	for _, c := range app.Callees {
		linked[app.Strings[c.Symbol]] = c.Iid != ""
	}
	for fn, want := range map[string]bool{
		"(*example.com/pbdep/lib.Date).GetYear":    true,
		"(*example.com/pbdep/lib.Date).GetNote":    true,
		"(*example.com/pbdep/lib.Order).GetNumber": true,
		"(*example.com/pbdep/lib.Date).GetLabel":   false,
		"(*example.com/pbdep/lib.Plain).GetX":      false,
		"example.com/pbdep/lib.Helper":             false,
		"(*example.com/pbdep/lib.Date).String":     true,
		"(example.com/pbdep/lib.Kind).String":      true,
		"(*example.com/pbdep/lib.Count).String":    false,
		"(example.com/pbdep/lib.Mood).String":      false,
	} {
		if got, ok := linked[fn]; !ok || got != want {
			t.Errorf("app call of %s: linked to a body %v (listed %v), want %v", fn, got, ok, want)
		}
	}
}

// funcText is the part of a Flow IR dump that belongs to function fn.
func funcText(dump, fn string) string {
	var out []string
	in := false
	for _, l := range strings.Split(dump, "\n") {
		if strings.HasPrefix(l, "function ") || strings.HasPrefix(l, "implements ") {
			in = strings.HasPrefix(l, "function ") && strings.Contains(l, " "+fn+" ")
		}
		if in {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}
