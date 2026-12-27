// Package gg stands for github.com/gogo/protobuf/grpc (regen/cosmos fork):
// an interface the generated clients hold.
package gg

import (
	"context"

	grpc "google.golang.org/grpc"
)

type ClientConn interface {
	Invoke(ctx context.Context, method string, args, reply any, opts ...grpc.CallOption) error
	NewStream(ctx context.Context, method string, opts ...grpc.CallOption) (grpc.ClientStream, error)
}
