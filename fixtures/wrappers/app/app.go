// Package app exercises SYNTHETIC WRAPPER transparency.
//
// x/tools/go/ssa auto-generates package-less, Synthetic!="" functions for
// method values (`$bound`), method expressions (`$thunk`) and methods promoted
// from an embedded struct. If emit drops all of them and the resolver
// refuses them as dispatch targets, a call through such a func value resolves
// to ZERO targets, goes `Opaque`, falls back to the default leaf, and the entire
// callee body becomes invisible from that call site.
//
// Each handler below routes request data to the SQL sink through exactly one of
// those wrapper kinds, with no channel or goroutine in the way — unlike the real
// batch pool case, which additionally needs heap-field slots and is NOT covered
// here.
package app

import (
	"context"
	"strings"

	"example.com/wrappers/pb"
	"example.com/wrappers/store"
)

type Implementation struct {
	pb.UnimplementedWrapServer
	storage *store.Storage
	// runner holds a METHOD VALUE: `i.query` compiles to
	// MakeClosure((*Implementation).query$bound, [i]).
	runner func(string) string
	// finder holds a METHOD EXPRESSION: (*Implementation).lookup has an explicit
	// receiver param, which ssa implements with a $thunk wrapper.
	finder func(*Implementation, string) string
}

func New() *Implementation {
	i := &Implementation{storage: &store.Storage{}}
	i.runner = i.query                  // <- the $bound wrapper
	i.finder = (*Implementation).lookup // <- the $thunk wrapper
	return i
}

// query is the wrapped method: it reaches the sink. Invisible from `runner`
// unless the $bound wrapper is emitted.
func (i *Implementation) query(q string) string {
	row, _ := i.storage.Selectx("SELECT * FROM t WHERE q = " + q)
	return row
}

// HandleBound: request -> stored method value -> query -> Selectx.
func (i *Implementation) HandleBound(ctx context.Context, req *pb.WrapRequest) error {
	_ = i.runner(req.GetQuery())
	return nil
}

// --- method expression (`$thunk`) ---

func (i *Implementation) lookup(q string) string {
	row, _ := i.storage.Selectx("SELECT * FROM u WHERE q = " + q)
	return row
}

// HandleThunk: request -> stored method expression -> lookup -> Selectx.
func (i *Implementation) HandleThunk(ctx context.Context, req *pb.WrapRequest) error {
	_ = i.finder(i, req.GetQuery())
	return nil
}

// thunked is stored once and never again, so a call of it is a direct call of
// lookup: no wrapper is in the way.
var thunked = (*Implementation).lookup

// HandleVariable: request -> lookup -> Selectx.
func (i *Implementation) HandleVariable(ctx context.Context, req *pb.WrapRequest) error {
	_ = thunked(i, req.GetQuery())
	return nil
}

// --- embedded promotion wrapper ---

type base struct{ storage *store.Storage }

// Search is promoted onto Decorated; calling it through the Searcher interface
// dispatches to a synthetic promotion wrapper, not to base.Search directly.
func (b base) Search(q string) string {
	row, _ := b.storage.Selectx("SELECT * FROM v WHERE q = " + q)
	return row
}

type Decorated struct{ base }

type Searcher interface{ Search(string) string }

// HandlePromoted: request -> interface call -> promotion wrapper -> base.Search.
func (i *Implementation) HandlePromoted(ctx context.Context, req *pb.WrapRequest) error {
	var s Searcher = Decorated{base{storage: i.storage}}
	_ = s.Search(req.GetQuery())
	return nil
}

// --- negative control ---

// HandleOutOfScope routes the request through a method value on a STDLIB type.
// `strings.Builder` is out of scope, so declaringScopePkg rejects its wrapper
// and no chain may appear — wrapper support must stay scope-limited, not emit every wrapper
// in the program.
func (i *Implementation) HandleOutOfScope(ctx context.Context, req *pb.WrapRequest) error {
	var b strings.Builder
	write := b.WriteString // $bound on an out-of-scope type
	_, _ = write(req.GetQuery())
	return nil
}
