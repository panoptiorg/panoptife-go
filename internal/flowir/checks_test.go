package flowir

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

var checksCall = regexp.MustCompile(`\b(check|ok|use)\b`)

const checksSource = `package fx

import "errors"

type req struct{ ID, Kind string }

var errBad = errors.New("bad")

func check(s string) error
func ok(s string) bool
func use(s string)

func Early(r *req) error {
	if err := check(r.ID); err != nil {
		return err
	}
	use(r.ID)
	return nil
}

func Turned(r *req) {
	if !ok(r.ID) {
		return
	}
	use(r.ID)
}

func Pointer(r *req) string {
	if r == nil {
		return ""
	}
	return r.ID
}

func Word(r *req) {
	if r.Kind == "a" {
		use(r.Kind)
	}
}

func Param(err error) error {
	if err == nil {
		return nil
	}
	return errBad
}

func Last(r *req) error { return check(r.ID) }

func Opposite(r *req) bool { return !ok(r.ID) }

func Always() bool { return true }

func Must(err error) {
	if err != nil {
		panic(err)
	}
}

func Both(r *req) {
	valid := ok(r.ID) &&
		ok(r.Kind)
	if valid {
		use(r.ID)
	}
}

func Chain(r *req) {
	err := check(r.ID)
	if err == nil {
		err = check(r.Kind)
	}
	if err != nil {
		return
	}
	use(r.ID)
}

func Joined(r *req) (err error) {
	if ok(r.ID) {
		err = check(r.Kind)
	} else {
		err = errBad
	}
	return
}
`

// called is the name of what a call site calls: each line of the source has
// one call at most.
func (v *view) called(site uint32) string {
	line := strings.Split(checksSource, "\n")[v.f.Sites[site].Line-1]
	return checksCall.FindString(line)
}

// blockNames: a block has the names of its calls, or its number.
func (v *view) blockNames() []string {
	var out []string
	site := uint32(0)
	for i, b := range v.f.Blocks {
		var calls []string
		for ; b.Sites > 0; b.Sites-- {
			calls = append(calls, v.called(site))
			site++
		}
		if calls == nil {
			calls = []string{fmt.Sprint(i)}
		}
		out = append(out, strings.Join(calls, "+"))
	}
	return out
}

// tells are the statements of FACT_CHECKS in the function. "check>use: check
// nil" is true on the way between the two blocks. "use: ends nil if check nil"
// says that the function can end so after the block. "from": only when the
// function comes from that block. "joined" is a value that the block joins.
func (v *view) tells() []string {
	names := v.blockNames()
	outcome := func(o fpb.Outcome) string {
		return strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(o.String(), "OUTCOME_"), "_", " "))
	}
	text := func(c *fpb.Check) string {
		if c.Joined {
			return "joined " + outcome(c.Outcome)
		}
		if c.Outcome == fpb.Outcome_OUTCOME_UNSPECIFIED {
			n := v.f.Nodes[c.Value]
			return strings.ToLower(strings.TrimPrefix(n.Kind.String(), "NODE_")) + " is constant"
		}
		return v.called(c.Site) + " " + outcome(c.Outcome)
	}
	var out []string
	for i, b := range v.f.Blocks {
		if b.Panics {
			out = append(out, names[i]+": panics")
		}
		for _, c := range b.Checks {
			out = append(out, fmt.Sprintf("%s>%s: %s", names[i], names[b.Succs[c.Way]], text(c)))
		}
		can := func(what string, o fpb.Outcome, when []*fpb.Check, from uint32) {
			s := fmt.Sprintf("%s: %s %s", names[i], what, outcome(o))
			for _, c := range when {
				s += " if " + text(c)
			}
			if from > 0 {
				s += " from " + names[from-1]
			}
			out = append(out, s)
		}
		for _, j := range b.Joined {
			can("joined", j.Outcome, j.OnlyWhen, j.From)
		}
		for _, e := range b.Endings {
			can("ends", e.Outcome, e.OnlyWhen, e.From)
		}
	}
	return out
}

func TestChecks(t *testing.T) {
	x := load(t, checksSource)
	x.pkg.StepOrder, x.pkg.Checks = true, true
	for name, want := range map[string][]string{
		"Early": {
			"check>1: check not nil", "check>use: check nil",
			"1: ends nil if check nil", "1: ends not nil if check not nil", "use: ends nil",
		},
		"Turned":   {"ok>use: ok true", "ok>2: ok false"},
		"Pointer":  {"0>1: param is constant"},
		"Word":     {"0>use: local is constant"},
		"Param":    {"0>1: param is constant", "1: ends nil", "2: ends not nil"},
		"Last":     {"check: ends nil if check nil", "check: ends not nil if check not nil"},
		"Opposite": {"ok: ends true if ok false", "ok: ends false if ok true"},
		"Always":   {"0: ends true"},
		"Must":     {"0>2: param is constant", "1: panics"},
		// the first call gives false, or the second one says it
		"Both": {
			"ok>ok: ok true", "ok>2: ok false", "2>use: joined true", "2>4: joined false",
			"2: joined false from ok", "2: joined true if ok true from ok", "2: joined false if ok false from ok",
		},
		// two calls have the name check: the first one gives the error of the
		// way over its own block
		"Chain": {
			"check>check: check nil", "check>2: check not nil", "2>3: joined not nil", "2>use: joined nil",
			"2: joined nil if check nil from check", "2: joined not nil if check not nil from check",
			"2: joined nil if check nil from check", "2: joined not nil if check not nil from check",
		},
		"Joined": {
			"ok>check: ok true", "ok>3: ok false",
			"2: joined nil if check nil from check", "2: joined not nil if check not nil from check", "2: joined not nil from 3",
			"2: ends nil if check nil from check", "2: ends not nil if check not nil from check", "2: ends not nil from 3",
		},
	} {
		if got := x.fn("example.com/fx." + name).tells(); !slices.Equal(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", name, got, want)
		}
	}
}

// Without the option the facts say nothing of checks.
func TestChecksAreAnOption(t *testing.T) {
	x := load(t, checksSource)
	x.pkg.StepOrder = true
	for _, name := range []string{"Early", "Joined"} {
		if got := x.fn("example.com/fx." + name).tells(); len(got) > 0 {
			t.Errorf("%s: %q", name, got)
		}
	}
}
