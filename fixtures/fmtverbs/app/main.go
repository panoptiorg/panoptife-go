// Package main calls printf-like functions with format verbs that print a
// value's content and verbs that print only its type name or address.
package main

import (
	"fmt"
	"os"

	"example.com/fmtverbs/lib"
)

// Req is a request.
type Req struct{ Name string }

// Handle prints its arguments in many ways.
func Handle(r *Req, s string, n int, m map[string]int) {
	lib.Errorf("type %T, err %v", r, s)
	lib.Wrap("%s / %T", s, r)
	(&lib.Logger{}).Warnf("ptr %p", r)
	fmt.Printf("val %p\n", s)
	fmt.Printf("%[1]T %[1]v\n", r)
	fmt.Printf("%T\n", r, s)
	fmt.Fprintf(os.Stderr, "%*d %T\n", n, n, m)
	f := "%T"
	if n > 0 {
		f = "%v"
	}
	fmt.Printf(f, r)
	lib.Keep("%T", r)
	lib.Swap("%T", r)
	fmt.Printf("%T %d\n", r)
	fmt.Printf("%[2]T %[1]v\n", s, r)
	_ = fmt.Sprintf("%%T %T", s)
	lib.Leak("%T", r)
	lib.Warnf(lib.Ctx{}, "warn %T: %v", r, s)
	lib.Infof(lib.Ctx{}, "info %T", r)
	lib.RangeF("%T", r)
	lib.GotoF("%T", r)
	lib.L.Logf(lib.L{}, "%T", "%v", r)
	lib.S.Logf("%T", "%v", r)
	lib.L{}.Logf("pre", "%T", r)
}

func main() { Handle(&Req{os.Args[0]}, os.Args[1], len(os.Args), nil) }
