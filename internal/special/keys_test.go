package special

import (
	"sort"
	"strings"
	"testing"
)

// keys lists the constant keys of a copy.
func keys(c *Copy) string {
	var out []string
	for _, k := range c.Keys {
		out = append(out, strings.ReplaceAll(k.Name(), "p.", ""))
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

const stores = `
type store struct{ data map[string]string }
type name string
type user struct{}
func (s *store) put(key, v string) { s.data[key] = v }
func (s *store) get(key string) string { return s.data[key] }
func (s *store) load(key string) string { if key == "" { key = "main" }; return s.data[key] }
func putIn(s *store, group, key, v string) { s.put(group+":"+key, v) }
func byNumber(m map[int]string, i int) string { return m[i+1] }
func byName(m map[name]string, n name) string { return m[n] }
func byAny(m map[any]string, k any) string { return m[k] }
func fixed(m map[string]string, v string) { m["a"] = v }
func option(key, v string) func(map[string]string) { return func(m map[string]string) { m[key] = v } }
func save(key string, v any)   // code outside the program
func write(text string, v any) // code outside the program: no parameter is a key
func saveAs(k, v string) { save(k, v) }
func writeAs(k, v string) { write(k, v) }
func inContext(c context.Context, k any, v string) context.Context { return context.WithValue(c, k, v) }
func twice(m map[string]string, key string) { m[key] = input(); key += "2"; m[key] = input() }
func count(m map[string]int, words []string) { for _, w := range words { m[w]++ } }
`

func TestConstantKeys(t *testing.T) {
	withKeys = true
	defer func() { withKeys = false }()
	for _, tc := range []struct {
		name, src string
		// the function that caller calls ("f>g": the copy of g that the copy
		// of f calls), and the keys of its copy; "-" = the call goes to the
		// record for all callers
		callee, keys string
	}{
		{"read", `func caller(s *store) { s.get("a") }`, "get", `"a":string`},
		{"write", `func caller(s *store) { s.put("a", input()) }`, "put", `"a":string`},
		{"default", `func caller(s *store) { s.load("") }`, "load", `"main":string`},
		{"through a helper", `func caller(s *store) { putIn(s, "g", "a", input()) }`, "putIn>put", `"g:a":string`},
		{"part of the key", `func caller(s *store) { putIn(s, "g", input(), input()) }`, "putIn", "-"},
		{"any key", `func caller(s *store) { s.get(input()) }`, "get", "-"},
		{"number", `func caller(m map[int]string) { byNumber(m, 2) }`, "byNumber", "3:int"},
		{"type of a text", `func caller(m map[name]string) { byName(m, "a") }`, "byName", `"a":name`},
		{"value in an interface", `func caller(m map[any]string) { byAny(m, name("a")) }`, "byAny", `"a":name`},
		{"empty struct in an interface", `func caller(m map[any]string) { byAny(m, user{}) }`, "byAny", `user{}:user`},
		{"constant for all callers", `func caller(m map[string]string) { fixed(m, input()) }`, "fixed", "-"},
		{"context", `func caller(c context.Context) { inContext(c, user{}, input()) }`, "inContext", `user{}:user`},
		{"library function with a key", `func caller() { saveAs("a", input()) }`, "saveAs", `"a":string`},
		{"library function without a key", `func caller() { writeAs("a", input()) }`, "writeAs", "-"},
		{"two keys", `func caller(m map[string]string) { twice(m, "a") }`, "twice", `"a":string "a2":string`},
		{"list of keys", `func caller(m map[string]int) { count(m, []string{"a"}) }`, "count", "-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, all, _, _ := find(t, common+stores+tc.src, 64)
			var c *Copy
			for _, x := range all {
				if x.Fn.Name() == "caller" {
					c = x
				}
			}
			for _, name := range strings.Split(tc.callee, ">") {
				if c != nil {
					c = callOf(t, c, name)
				}
			}
			got := "-"
			if c != nil {
				got = keys(c)
			}
			if got != tc.keys {
				t.Errorf("the copy of %s has the keys %s, want %s", tc.callee, got, tc.keys)
			}
		})
	}
}

// Callers that give the same key share a copy.
func TestCopiesForKeys(t *testing.T) {
	const src = `
func one(s *store) { s.put("a", input()) }
func two(s *store) { s.put("a", input()) }
func three(s *store) { s.put("b", input()) }
func four(s *store) { s.put(input(), input()) }`
	for _, on := range []bool{true, false} {
		withKeys = on
		_, _, copies, _ := find(t, common+stores+src, 64)
		var got []string
		for _, c := range copies {
			got = append(got, c.Fn.Name()+" "+keys(c))
		}
		want := ""
		if on {
			want = `put "a":string, put "b":string`
		}
		if s := strings.Join(got, ", "); s != want {
			t.Errorf("with keys %v: the copies %s, want %s", on, s, want)
		}
	}
	withKeys = false
}

// The function literal that an option function returns has the key of the
// option function's caller.
func TestKeyInALiteral(t *testing.T) {
	withKeys = true
	defer func() { withKeys = false }()
	_, _, copies, _ := find(t, common+stores+`func caller() { option("a", input()); option("b", input()) }`, 64)
	var got []string
	for _, c := range copies {
		if c.Fn.Name() == "option$1" {
			got = append(got, keys(c))
		}
	}
	if s := strings.Join(got, ", "); s != `"a":string, "b":string` {
		t.Errorf("the copies of the literal have the keys %s", s)
	}
}
