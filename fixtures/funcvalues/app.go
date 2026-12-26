// Package fvapp holds functions as values.
package fvapp

import (
	"io"
	"strings"
)

var clean = strings.ToLower

var replaced = strings.ToLower

func init() { replaced = strings.ToUpper }

func own(s string) string { return s }

func apply(f func(string) string, s string) string { return f(s) }

func ByVariable(s string) string { return clean(s) }

func ByOpenVariable(s string) string { return replaced(s) }

func ByArgument(s string) string { return apply(strings.TrimSpace, s) }

func Again(s string) string { return apply(strings.TrimSpace, s) }

func ByOwn(s string) string { return apply(own, s) }

func ByMethodValue(r *strings.Replacer, s string) string { return apply(r.Replace, s) }

func ByMethodExpression(r *strings.Replacer, s string) string {
	f := (*strings.Replacer).Replace
	if len(s) > 3 {
		f = nil
	}
	return f(r, s)
}

func ByInterfaceValue(r io.Reader, b []byte) (int, error) {
	f := r.Read
	if len(b) > 3 {
		f = nil
	}
	return f(b)
}

func ByLiteral(s string) string {
	return func() string { return s }()
}
