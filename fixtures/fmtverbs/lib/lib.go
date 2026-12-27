// Package lib is a dependency with printf-like wrappers and two look-alikes.
package lib

import "fmt"

// Errorf passes its format and arguments on to fmt: printf-like.
func Errorf(format string, args ...any) { _ = fmt.Sprintf(format, args...) }

// Wrap calls Errorf the same way: a wrapper of a wrapper.
func Wrap(format string, args ...any) { Errorf(format, args...) }

// Logger has a printf-like method.
type Logger struct{}

// Warnf passes its format and arguments on to fmt.
func (l *Logger) Warnf(format string, args ...interface{}) { fmt.Println(fmt.Sprintf(format, args...)) }

// Kept holds what Keep gets.
var Kept []any

// Keep has the signature of a printf wrapper but keeps the values.
func Keep(format string, args ...any) {
	Kept = append(Kept, format)
	Kept = append(Kept, args...)
}

// Swap passes the arguments as the format.
func Swap(format string, args ...any) { _ = fmt.Sprintf(fmt.Sprint(args...), format) }

// Leak formats its arguments and also keeps them.
func Leak(format string, args ...any) {
	_ = fmt.Sprintf(format, args...)
	Kept = args
}

// message formats like a structured logger does: the format with the
// arguments when the format is not empty, else the arguments alone.
func message(template string, fmtArgs []any) string {
	if len(fmtArgs) == 0 {
		return template
	}
	if template != "" {
		return fmt.Sprintf(template, fmtArgs...)
	}
	if len(fmtArgs) == 1 {
		if s, ok := fmtArgs[0].(string); ok {
			return s
		}
	}
	return fmt.Sprint(fmtArgs...)
}

// Ctx stands for a context value.
type Ctx struct{}

// Warnf logs through message.
func Warnf(ctx Ctx, format string, args ...any) { fmt.Println(message(format, args)) }

// early prints the arguments before it reads the format.
func early(template string, fmtArgs []any) string {
	if len(fmtArgs) == 1 {
		return fmt.Sprint(fmtArgs...)
	}
	if template != "" {
		return fmt.Sprintf(template, fmtArgs...)
	}
	return template
}

// Infof logs through early.
func Infof(ctx Ctx, format string, args ...any) { fmt.Println(early(format, args)) }

// RangeF changes its format in a range clause.
func RangeF(format string, args ...any) {
	for _, format = range []string{"%v"} {
	}
	fmt.Println(fmt.Sprintf(format, args...))
}

// GotoF jumps out of the non-empty format block to code that keeps the
// arguments.
func GotoF(format string, args ...any) {
	if format != "" {
		if len(args) > 0 {
			goto leak
		}
		fmt.Println(fmt.Sprintf(format, args...))
		return
	}
leak:
	Kept = args
}

// L has a printf-like method after another string parameter.
type L struct{}

// Logf prints a prefix and the formatted arguments.
func (L) Logf(prefix, format string, args ...any) { fmt.Println(prefix, fmt.Sprintf(format, args...)) }

// S is a string type with a printf-like method.
type S string

// Logf prints the formatted arguments.
func (s S) Logf(format string, args ...any) { fmt.Println(fmt.Sprintf(format, args...)) }
