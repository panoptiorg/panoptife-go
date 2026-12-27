// Two ways a call runs a function that the targets do not name: an
// interface value read from the memory of another one through unsafe, and a
// method promoted from an embedded field (a wrapper runs, with the outer
// value as receiver).
package main

import (
	"fmt"
	"os"
	"unsafe"

	"example.com/cdudep"
)

type Getter interface{ Get() string }

type S struct {
	Tag string
	dep.T
}

type SP struct {
	Tag string
	*dep.P
}

func Use(g Getter) string { return g.Get() }

// Writer has no implementation; a Sender value is read as one.
type Writer interface{ Write2() string }

type Sender interface{ Send2() string }

type impl struct{ s string }

func (i impl) Send2() string { return i.s }

func UseW(w Writer) string { return w.Write2() }

//go:noinline
func mk(a []string) Sender {
	if len(a) > 5 {
		return nil
	}
	return impl{a[0]}
}

func main() {
	fmt.Println(Use(S{Tag: "x", T: dep.T{F: os.Args[0]}}), Use(SP{Tag: "y", P: &dep.P{F: "p"}}))
	s := mk(os.Args)
	w := *(*Writer)(unsafe.Pointer(&s))
	if len(os.Args) > 5 {
		fmt.Println(s.Send2())
	}
	fmt.Println(UseW(w))
}
