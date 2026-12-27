// Calls in generic bodies: the interface is not one type there, so no call
// in a generic body is closed. Getter has no implementation, so the generic
// body's call has no target at all.
package main

import "fmt"

type I[T any] interface{ M() T }

type impl struct{ s string }

func (x impl) M() string { return x.s }

func Call[T any](x I[T]) T { return x.M() }

func Call2[T any, P interface{ M() T }](p P) T { return p.M() }

func Clo[T any](x I[T]) func() T { return func() T { return x.M() } }

type Getter interface{ Get() string }

func Gen[T any](g Getter, _ T) string { return g.Get() }

func main() {
	fmt.Println(Call[string](impl{"a"}), Call2[string](impl{"b"}), Clo[string](impl{"c"})())
	var g Getter
	if g != nil {
		fmt.Println(Gen[int](g, 1))
	}
}
