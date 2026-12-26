// A program that imports nothing: runtime is linked but not loaded, and
// recover() hands its error types to user code, so no call is closed.
package main

type failure interface{ Error() string }

func at(xs []int, i int) (n int, msg string) {
	defer func() {
		if e, ok := recover().(failure); ok {
			msg = e.Error()
		}
	}()
	return xs[i], ""
}

func main() {
	_, msg := at(nil, 3)
	println(msg)
}
