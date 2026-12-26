// A program that loads a plugin: a plugin can add any type, so no call is
// closed.
package main

import (
	"fmt"
	"os"
	"plugin"
)

type SubBuilder interface{ BuildWhere(string) string }

func empty(q any, s string) string {
	if b, ok := q.(SubBuilder); ok {
		return b.BuildWhere(s)
	}
	return ""
}

func main() {
	p, err := plugin.Open(os.Args[1])
	fmt.Println(p, err, empty(os.Args[2], os.Args[3]))
}
