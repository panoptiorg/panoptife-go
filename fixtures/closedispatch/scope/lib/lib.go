package lib

import "fmt"

// Sink is implemented only in extra, which only cmd/b imports.
type Sink interface{ Put(s string) }

var Reg Sink

func Run(s string) {
	if Reg != nil {
		Reg.Put(s)
	}
	fmt.Println(s)
}
