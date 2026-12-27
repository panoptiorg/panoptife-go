// Unsafe forms that make an interface value from the memory of another:
// no type implements W1..W7, yet each call runs impl.Send2.
package main

import (
	"fmt"
	"os"
	"unsafe"
)

type Sender interface{ Send2() string }

type impl struct{ s string }

func (i impl) Send2() string { return i.s }

//go:noinline
func mk(a []string) Sender {
	if len(a) > 5 {
		return nil
	}
	return impl{a[0]}
}

type W1 interface{ A1() string }
type W2 interface{ A2() string }
type W3 interface{ A3() string }
type W4 interface{ A4() string }
type W5 interface{ A5() string }
type W6 interface{ A6() string }
type W7 interface{ A7() string }
type W8 interface{ A8() string }

func U1(w W1) string { return w.A1() }
func U2(w W2) string { return w.A2() }
func U3(w W3) string { return w.A3() }
func U4(w W4) string { return w.A4() }
func U5(w W5) string { return w.A5() }
func U6(w W6) string { return w.A6() }
func U7(w W7) string { return w.A7() }
func U8(w W8) string { return w.A8() }

// P is a named type whose underlying type is unsafe.Pointer.
type P unsafe.Pointer

// UP is an alias of unsafe.Pointer.
type UP = unsafe.Pointer

func Cast[T any](p unsafe.Pointer) *T { return (*T)(p) }

// Wrap and Box reach Cast with their own type parameters: their instances
// name the types.
func Wrap[U any](p unsafe.Pointer) U { return *Cast[U](p) }

type Box[T any] struct{}

func (Box[T]) Get(p unsafe.Pointer) T { return *Cast[T](p) }

func main() {
	s := mk(os.Args)
	if len(os.Args) > 5 {
		fmt.Println(s.Send2())
	}
	var w1 W1 // the words of s written through a target type with no interface
	*(*[2]uintptr)(unsafe.Pointer(&w1)) = *(*[2]uintptr)(unsafe.Pointer(&s))
	p := P(unsafe.Pointer(&s))
	var up UP = unsafe.Pointer(&s)
	f := func() Sender { return s }
	g := *(*func() W4)(unsafe.Pointer(&f))
	var w7 W7 // bytes copied
	copy(unsafe.Slice((*byte)(unsafe.Pointer(&w7)), unsafe.Sizeof(w7)), unsafe.Slice((*byte)(unsafe.Pointer(&s)), unsafe.Sizeof(s)))
	fmt.Println(U1(w1), U2(*(*W2)(p)), U3(*(*W3)(up)), U4(g()), U5(*Cast[W5](unsafe.Pointer(&s))), U7(w7))
	fmt.Println(U6(Wrap[W6](unsafe.Pointer(&s))), U8(Box[W8]{}.Get(unsafe.Pointer(&s))))
}
