package flowir

import (
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"testing"
)

func TestFormatArgVerbs(t *testing.T) {
	for _, c := range []struct {
		format string
		n      int
		want   string // fmt.Sprint of the verbs as strings
	}{
		{"%T %v", 2, "[T v]"},
		{"%s", 2, "[s !]"},             // the second argument is printed as EXTRA
		{"%[2]T %[1]v", 2, "[v T]"},    // explicit indexes
		{"%[1]T %[1]v", 1, "[Tv]"},     // one argument, two verbs
		{"%[1]T", 2, "[T ]"},           // reordered: no EXTRA
		{"%*d %T", 3, "[* d T]"},       // a star width reads an argument
		{"%-8.*f|%p", 3, "[* f p]"},    // flags, width, star precision
		{"%%T %T", 1, "[T]"},           // a literal percent reads nothing
		{"%T %d", 1, "[T]"},            // too few arguments: %!d(MISSING)
		{"%[3]T", 2, "[ ]"},            // index out of range: BADINDEX
		{"%", 1, "[!]"},                // no verb; the argument is EXTRA
		{"no verbs", 1, "[!]"},         // everything is EXTRA
		{"%[1]2T %v", 2, "[v ]"},       // width after an index: BADINDEX, then %v reads the first
		{"%[1].2T %v", 2, "[v ]"},      // precision after an index: the same
		{"%[1]T %[1][2]T", 2, "[T[ ]"}, // an index after an index: '[' is the verb
		{"%99999999T", 1, "[!]"},       // a number above 1e6 ends the format: EXTRA
		{"%.99999999T", 1, "[!]"},      // the same for a precision
		{"%[18446744073709551617]T %v", 2, "[v ]"},
		{"%é", 1, "[é]"}, // a multi-byte verb is a bad verb: it prints the value
		{"%6.2[1]T", 1, "[T]"},
	} {
		verbs := formatArgVerbs(c.format, c.n)
		s := make([]string, len(verbs))
		for i, v := range verbs {
			s[i] = string(v)
		}
		if got := fmt.Sprint(s); got != c.want {
			t.Errorf("%q with %d: %s, want %s", c.format, c.n, got, c.want)
		}
	}
}

type secret struct{ S string }

// A value that formatArgVerbs says only %T, or only %p, prints must not show
// its content in what fmt prints, for formats made at random from the parts
// that fmt's parser reads.
func TestFormatArgVerbsAgainstFmt(t *testing.T) {
	parts := []string{"%", "%", "%", "T", "T", "p", "v", "s", "d", "[", "]", "1", "2", "3", "0", "9",
		"99999999", ".", "*", "#", "-", "+", " ", "x", "é", "%%", "[1]", "[2]", "[3]", "[0]"}
	check := func(format string, n int) {
		args := make([]any, n)
		for i := range args {
			args[i] = &secret{"SECRET" + strconv.Itoa(i) + "!"}
		}
		out := fmt.Sprintf(format, args...)
		for i, v := range formatArgVerbs(format, n) {
			if how, ok := contentFreeVerbs(v); ok && strings.Contains(out, "SECRET"+strconv.Itoa(i)+"!") {
				t.Errorf("%q with %d: argument %d is read as %s only, but fmt prints its content: %s", format, n, i, how, out)
			}
		}
	}
	for _, f := range []string{"%[1]2T %v", "%[1].2T %v", "%[1]T %[1][2]T", "%99999999T", "%.99999999T",
		"%[18446744073709551617]T %v", "%T %v", "%[2]T %[1]v"} {
		check(f, 2)
	}
	r := rand.New(rand.NewSource(1))
	for k := 0; k < 50000; k++ {
		var b strings.Builder
		for j := 0; j < 1+r.Intn(8); j++ {
			b.WriteString(parts[r.Intn(len(parts))])
		}
		check(b.String(), r.Intn(4))
	}
}

// contentFreeVerbs is contentFree for a pointer value.
func contentFreeVerbs(v []rune) (string, bool) {
	if len(v) == 0 {
		return "", false
	}
	for _, r := range v[1:] {
		if r != v[0] {
			return "", false
		}
	}
	return string(v[0]), v[0] == 'T' || v[0] == 'p'
}
