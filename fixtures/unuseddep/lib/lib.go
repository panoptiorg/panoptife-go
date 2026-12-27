// Package lib is a dependency whose functions read some of their arguments
// and leave others unread.
package lib

import (
	"context"
	"fmt"
)

// Sqlizer builds a query text.
type Sqlizer interface {
	ToSql() (string, []any, error)
}

// DB runs queries.
type DB interface {
	Getx(ctx context.Context, dst any, q Sqlizer) error
}

// errDatabase is the DB of a failed setup: it reads no argument.
type errDatabase struct{ err error }

func (e errDatabase) Getx(ctx context.Context, dst any, q Sqlizer) error {
	_ = ctx
	_, _ = dst, q
	return e.err
}

// Pool reads the query, not the context or the destination.
type Pool struct{ last string }

func (p *Pool) Getx(ctx context.Context, dst any, q Sqlizer) error {
	_ = ctx
	s, _, err := q.ToSql()
	p.last = s
	return err
}

// New gives the DB.
func New(fail bool) DB {
	if fail {
		return errDatabase{err: fmt.Errorf("no database")}
	}
	return &Pool{}
}

// Discard reads none of its arguments.
func Discard(_ string, args ...any) {}

// Keep passes its arguments on.
func Keep(msg string, args ...any) { fmt.Println(msg, args) }

// Unnamed has a method with no names.
type Unnamed struct{}

func (Unnamed) M(int, string) {}

// Check reads its argument in a test.
func Check(p *int) bool { return p == nil }

// Capture reads its argument in a closure.
func Capture(s string) func() string { return func() string { return s } }

// Shadow declares a new s and never reads the parameter; the name check
// counts the new s as a read.
func Shadow(s string) string {
	{
		s := "x"
		return s
	}
}

// Ignore is generic and reads nothing.
func Ignore[T any](v T) {}

// Hook is called through a function value.
func Hook(msg string) {}
