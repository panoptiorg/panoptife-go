package lib

import "fmt"

// Sink has no implementation in the default build.
type Sink interface{ Put(s string) }

var Reg Sink

func Run(s string) {
	if Reg != nil {
		Reg.Put(s)
	}
	fmt.Println(s)
}
