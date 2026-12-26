package special

import (
	"strings"
	"testing"
)

func TestRecordsThatNothingCalls(t *testing.T) {
	const flags = `
func load(on bool) { if on { log("on", input()) } }
func alone(on bool) { if on { log("on", input()) } }
func helper(on bool) { log("x", input()); load(on) }
func literal(on bool) func() { if on { return func() { log("on", input()) } }; return nil }
func both(on bool) func() { return func() { log("both", input()) } }
type page struct{ n int }
func (x *page) show(on bool) { if on { log("on", input()) } }
func (x *page) Error() string { return "" }
func (x *page) Scan(on any) error { if on == nil { log("on", input()) }; return nil }
type viewer interface{ show(on bool) }
func view() viewer { return &page{} }
func again(on bool, n int) { if on { log("on", input()) }; if n > 0 { again(on, n-1) } }
`
	for _, tc := range []struct {
		name, src string
		// only: the functions of flags whose record for all callers no call
		// needs
		only string
	}{
		{"each call goes to a copy", `func caller() { alone(false) }`, "alone"},
		{"another call does not", `func caller(on bool) { alone(false); alone(on) }`, ""},
		{"nothing calls it", ``, ""},
		{"it is also a value", `func caller() { alone(false); f := alone; f(input() == "") }`, ""},
		{"it is a value of a package variable", `var f = alone
			func caller() { alone(false) }`, ""},
		{"through a helper", `func caller() { helper(false) }`, "load helper"},
		{"through a helper with another caller", `func caller(on bool) { helper(false); go helper(on) }`, ""},
		{"a literal that no copy makes", `func caller() { literal(false) }`, "literal literal$1"},
		{"a literal that the copy makes too", `func caller() { literal(true) }`, ""},
		{"a method", `func caller(x *page) { x.show(false) }`, "show"},
		{"a method value", `func caller(x *page) { x.show(false); f := x.show; f(input() == "") }`, ""},
		{"a method through an interface", `func caller(x viewer) { x.show(false) }`, "show"},
		{"a call that stays open", `func caller(x viewer, on bool) { x.show(false); x.show(on) }`, ""},
		{"a method of an interface of a library", `var _ sql.Scanner = (*page)(nil)
			func caller(x *page) { x.Scan(nil) }`, ""},
		{"it calls itself", `func caller() { again(false, len(input())) }`, "again"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, all, _, _ := find(t, strings.Replace(common, `"context"`, `"context"; "database/sql"`, 1)+"\nvar _ sql.DB\n"+flags+tc.src, 64)
			var got []string
			for _, c := range all {
				if c.OnlyCopies {
					got = append(got, c.Fn.Name())
				}
			}
			if s := strings.Join(got, " "); s != tc.only {
				t.Errorf("only copies are called of %q, want %q", s, tc.only)
			}
		})
	}
}
