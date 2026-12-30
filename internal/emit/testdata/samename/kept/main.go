// Command kept hands an interface value to a generic function whose other variant
// takes a pointer. The type arguments have the same name.
package main

type opts struct{ a, b bool }

func (o *opts) isB() bool { return o.b }

type reader interface{ isB() bool }

var last reader

func put[T any](v T) {
	c := make(chan T, 1)
	c <- v
}

func outer[T any](v T, f func(T)) { f(v) }

func one(r reader) {
	type T interface{ isB() bool }
	outer[T](r, put[T])
}

func two(o *opts) {
	type T *opts
	outer[T](o, put[T])
}

func keep() { last = &opts{} }

func main() {
	keep()
	one(last)
	two(&opts{})
}
