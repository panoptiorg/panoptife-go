// Package app exercises CLOSURE FREE VARIABLES.
//
// Without closure slots, `fn.FreeVars` is never referenced in the frontend, so a value a
// closure needs from its creation scope entered it nowhere: the closure's own
// body was summarized (it has its own sink_hits), but the captured value had no
// in-slot, and the invocation site could not supply one either — a closure is
// called through `cc.Value`, which is not an arg port. Every one of the four
// handlers below would therefore produce ZERO chains.
//
// The important case is a query executed inside a transaction closure:
// the `Queryx` inside `withTx(…, func(ctx, tx) error { … })` is
// unreachable for the captured query, so the finding survives only if
// some unrelated, wider path happens to reach the sink.
package app

import (
	"context"

	"example.com/closureflow/pb"
	"example.com/closureflow/store"
)

type Implementation struct {
	pb.UnimplementedClosureServer
}

func New() *Implementation { return &Implementation{} }

// HandleTx is the common transaction idiom: the query is built OUTSIDE the closure and
// captured; the SQL exec happens INSIDE it. It needs closure slots to give a chain,
// and the route must descend through the closure to reach (*Tx).Selectx.
func (i *Implementation) HandleTx(ctx context.Context, req *pb.ClosureRequest) error {
	q := "SELECT * FROM t WHERE q = " + req.GetQuery()
	return store.WithTx(func(tx *store.Tx) error {
		return tx.Selectx(q) // sqli SINK — `q` is the FreeVar
	})
}

type holder struct{ q string }

func (h *holder) run() error { return (&store.MaskDB{}).Selectx(h.q) }

// HandleBoundRecv captures through a `$bound` wrapper, whose single free var is
// the RECEIVER. The wrapper must be visible, and the binding must carry the receiver into
// it. `f()` passes zero args, so there is no arg port to carry it.
func (i *Implementation) HandleBoundRecv(ctx context.Context, req *pb.ClosureRequest) error {
	h := &holder{q: req.GetQuery()}
	f := h.run // MakeClosure((*holder).run$bound, [h])
	return f()
}

// HandleTwoCaptures is the tie-break-independence guard. ONE
// closure with TWO captures and two SAME-CLASS sinks, one per capture — only
// `m` is tainted. If the binding arg indices were shifted by one, or the two
// bindings were paired with the wrong free vars, the fact would land on `n`'s
// slot and the route would terminate at (*NoteDB).Selectx instead. No sort
// order makes that assertion pass vacuously.
func (i *Implementation) HandleTwoCaptures(ctx context.Context, req *pb.ClosureRequest) error {
	m := req.GetMaskEq()
	n := store.Notes() // untainted, but a real captured variable
	return store.WithTx(func(tx *store.Tx) error {
		if err := (&store.NoteDB{}).Selectx("note = " + n); err != nil {
			return err
		}
		return (&store.MaskDB{}).Selectx("mask = " + m)
	})
}

// HandleUncaptured is the precision negative: the request IS tainted and a
// closure IS created with a binding, but the binding is untainted. If the
// synthetic binding site ever smeared whole-object taint (a result port, a
// default leaf), this would light up.
func (i *Implementation) HandleUncaptured(ctx context.Context, req *pb.ClosureRequest) error {
	s := store.Notes()
	_ = req.GetQuery() // tainted, captured by nothing
	return store.WithTx(func(tx *store.Tx) error {
		return (&store.MaskDB{}).Selectx(s)
	})
}
