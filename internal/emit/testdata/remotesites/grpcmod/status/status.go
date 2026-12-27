// Package status makes errors with a message.
package status

import "fmt"

func Errorf(format string, a ...any) error { return fmt.Errorf(format, a...) }
