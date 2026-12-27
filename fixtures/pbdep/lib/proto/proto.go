// Package proto has the function that the older generated code calls.
package proto

import "fmt"

func CompactTextString(m any) string { return fmt.Sprint(m) }
