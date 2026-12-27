// Package lib is a small dependency module: its functions are reached only
// through the calls of the app module, so the dependency Flow IR walk is what
// gives them bodies.
package lib

import (
	"fmt"
	"io"
	"sort"
	"strings"
)

// Upper calls into the standard library: a static edge the walk follows.
func Upper(s string) string {
	return strings.ToUpper(s)
}

// Tag calls through an interface that the app passes in: the call inside the
// dependency stays where the dispatcher of today leaves it.
func Tag(w io.Writer, p []byte) (int, error) {
	return w.Write(p)
}

// Store is a type whose method the app takes as a value.
type Store struct {
	items map[string]string
}

// Get returns a stored item.
func (s *Store) Get(k string) string {
	return s.items[k]
}

// Set stores an item.
func (s *Store) Set(k, v string) {
	s.items[k] = v
}

// Map is a generic helper the app instantiates.
func Map[T, U any](in []T, f func(T) U) []U {
	out := make([]U, 0, len(in))
	for _, x := range in {
		out = append(out, f(x))
	}
	return out
}

// Describe sorts with a closure and formats the result.
func Describe(items []string) string {
	sorted := make([]string, len(items))
	copy(sorted, items)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return fmt.Sprintf("%d: %v", len(sorted), sorted)
}
