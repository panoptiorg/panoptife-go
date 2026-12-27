// Package pool is the hand-written switch of a message pool, as a platform
// library gives it to generated clients.
package pool

import "context"

var enabled bool

// Enabled tells whether generated clients take their messages from a pool.
func Enabled() bool { return enabled }

// Note keeps a request, as a hand-written hook can.
var Notes []string

func Note(q string) { Notes = append(Notes, q) }

// Ctx is a hook that gets a call's context.
func Ctx(ctx context.Context) { _ = ctx }
