// Package lib has the interface calls.
package lib

import "example.com/cddep"

// SubBuilder has no implementation in the program (mocks is not linked).
type SubBuilder interface{ BuildWhere(string) string }

func Empty(q any, s string) string {
	if b, ok := q.(SubBuilder); ok {
		return b.BuildWhere(s)
	}
	return ""
}

// Execer is implemented only by *dep.Pool, which user code makes.
type Execer interface{ Exec(string) string }

func Closed(s string) string {
	var e Execer = dep.NewPool()
	return e.Exec(s)
}

// Getter is implemented by *dep.Pool and by a type that only dependency
// code makes.
type Getter interface{ Query(string) string }

// Opened: dep.Open returns a type that dependency code makes, which VTA does
// not see; the call stays open.
func Opened(s string, fromDep bool) string {
	var g Getter = dep.NewPool()
	if fromDep {
		g = dep.Open()
	}
	return g.Query(s)
}

// Lister is implemented by dep.Lister and by the generic Box, whose
// instances the source does not spell out.
type Lister interface{ List(string) string }

type Box[T any] struct{ v T }

func (Box[T]) List(s string) string { return s }

func Generic(s string) string {
	var l Lister = dep.Lister{}
	return l.List(s)
}

// Shower is implemented by dep.Wrap, whose method comes from an embedded
// interface value.
type Shower interface {
	Show(string) string
	Mark()
}

func Embedded(s string) string {
	var sh Shower = dep.NewWrap()
	return sh.Show(s)
}

// Namer is implemented by named, which the program has but VTA does not see
// at the call: the call stays open, though it has no target.
type Namer interface{ Name() string }

type named struct{}

func (named) Name() string { return "n" }

func Unseen(q any) string {
	if n, ok := q.(Namer); ok {
		return n.Name()
	}
	return ""
}
