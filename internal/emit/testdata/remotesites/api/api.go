// Package api is hand-written: its path and the name MapperClient look like
// a protobuf client, but the program implements the interface itself.
package api

import "context"

type MapperClient interface {
	Map(ctx context.Context, in string) (string, error)
}
