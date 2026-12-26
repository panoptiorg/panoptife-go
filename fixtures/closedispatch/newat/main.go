// reflect.NewAt gives a *W over the memory of a Sender value.
package main

import (
	"fmt"
	"os"
	"reflect"
	"unsafe"
)

type Sender interface{ Send2() string }

type impl struct{ s string }

func (i impl) Send2() string { return i.s }

type W interface{ A() string }

func U(w W) string { return w.A() }

func main() {
	var s Sender = impl{os.Args[0]}
	w := reflect.NewAt(reflect.TypeOf((*W)(nil)).Elem(), unsafe.Pointer(&s)).Interface().(*W)
	fmt.Println(U(*w))
}
