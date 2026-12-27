// Package app holds interface values of several kinds, so that their types
// enter the Flow IR type table.
package app

import (
	"io"

	"example.com/ifm/dep"
)

// sqlizer is declared in scope with the same method as dep.Sqlizer, spelled
// with any.
type sqlizer interface {
	ToSql() (string, []any, error)
}

// readCloser embeds an interface of the standard library.
type readCloser interface {
	io.Reader
	Close() error
}

// Number is a constraint: a type parameter is not an interface type here.
type Number interface {
	~int | ~int64
	String() string
}

func Local(s sqlizer) string {
	q, _, _ := s.ToSql()
	return q
}

func Out(s dep.Sqlizer) string {
	q, _, _ := s.ToSql()
	return q
}

func Embedded(r readCloser) error {
	return r.Close()
}

func Empty(v any) any {
	return v
}

func Param[T Number](v T) string {
	return v.String()
}

var _ = Param[myInt]

type myInt int

func (myInt) String() string { return "" }
