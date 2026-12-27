package main

import (
	"context"
	"os"

	"example.com/unuseddep/lib"
)

type query struct{ s string }

func (q query) ToSql() (string, []any, error) { return q.s, nil, nil }

var hook = lib.Hook

func main() {
	ctx := context.Background()
	in := os.Args[0]
	var dst string
	db := lib.New(len(os.Args) > 1)
	_ = db.Getx(ctx, &dst, query{s: in})
	p := &lib.Pool{}
	_ = p.Getx(ctx, &dst, query{s: in})
	lib.Discard(in, 1)
	lib.Keep(in, 2)
	lib.Unnamed{}.M(1, in)
	lib.Check(nil)
	_ = lib.Capture(in)()
	_ = lib.Shadow(in)
	lib.Ignore(in)
	lib.Ignore(3)
	hook(in)
}
