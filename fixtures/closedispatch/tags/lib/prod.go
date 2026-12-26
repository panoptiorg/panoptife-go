//go:build prod

package lib

import "fmt"

// prodSink exists only in a build with the prod tag.
type prodSink struct{}

func (prodSink) Put(s string) { fmt.Println(s) }

func init() { Reg = prodSink{} }
