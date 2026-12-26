// The app of the depbodies fixture: it calls into its local dependency module
// and into the standard library in the forms the dependency Flow IR walk has
// to reach — a static call, a call through an interface the app passes in, a
// generic instance, a method value, and a stdlib sort with a closure.
package main

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"example.com/depbodies/lib"
)

func main() {
	s := os.Getenv("INPUT")
	fmt.Println(sink(strings.ToUpper(lib.Upper(s))))

	store := &lib.Store{}
	get := store.Get
	items := lib.Map([]string{s, "done"}, get)
	sort.Slice(items, func(i, j int) bool { return items[i] < items[j] })
	if _, err := lib.Tag(os.Stdout, []byte("done")); err != nil {
		fmt.Println("write failed")
	}
	fmt.Println(sink(lib.Describe(items)))
}

// sink marks the value the toy catalog names as a sink.
func sink(s string) string {
	return s
}
