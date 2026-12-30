// Command changed hands a pointer to a generic function whose other variant takes an
// interface value. The type arguments have the same name.
package main

type opts struct{ a, b bool }

func set[T any](v T) {
	if x, ok := any(v).(*opts); ok {
		x.a = true
	}
}

func outer[T any](v T, f func(T)) { f(v) }

func one(v any) {
	type T interface{}
	outer[T](v, set[T])
}

func two(o *opts) {
	type T *opts
	outer[T](o, set[T])
}

func show(o *opts) {
	if o.a {
		println("a")
	}
}

func main() {
	o := &opts{}
	one(1)
	two(o)
	show(o)
}
