// The dependency's AsW makes a dep.W from a Sender's memory; no type
// implements dep.W. Getter has no implementation either, and only the
// dependency's run-time-typed At reads memory.
package main

import (
	"fmt"
	"os"
	"reflect"
	"unsafe"

	"example.com/cdnadep"
)

type Sender interface{ Send2() string }

type impl struct{ s string }

func (i impl) Send2() string { return i.s }

type Getter interface{ Get() string }

func U(w dep.W) string { return w.A() }

func G(g Getter) string { return g.Get() }

func main() {
	var s Sender = impl{os.Args[0]}
	n := len(os.Args)
	fmt.Println(U(dep.AsW(unsafe.Pointer(&s))), dep.At(reflect.TypeOf(n), unsafe.Pointer(&n)).Int())
	var g Getter
	if g != nil {
		fmt.Println(G(g))
	}
}
