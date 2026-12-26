// Package lib is a library: no main package, so no call is closed.
package lib

import "fmt"

type SubBuilder interface{ BuildWhere(string) string }

func Empty(q any, s string) string {
	if b, ok := q.(SubBuilder); ok {
		return b.BuildWhere(s)
	}
	return fmt.Sprint(q)
}
