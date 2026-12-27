// Package old has the form of older generated code: a type for each stream, and
// the name of a method only in the call.
package old

import (
	"context"

	"google.golang.org/grpc"
)

type Line struct{ Text string }

type LogServer interface {
	Read(*Line, Log_ReadServer) error
	GetLast(context.Context, *Line) (*Line, error)
}

type Log_ReadServer interface {
	Send(*Line) error
	grpc.ServerStream
}

type LogClient interface {
	GetLast(ctx context.Context, in *Line, opts ...grpc.CallOption) (*Line, error)
}

func RegisterLogServer(s grpc.ServiceRegistrar, srv LogServer) { s.RegisterService(nil, srv) }

type logClient struct{ cc grpc.ClientConnInterface }

func (c *logClient) GetLast(ctx context.Context, in *Line, opts ...grpc.CallOption) (*Line, error) {
	out := new(Line)
	return out, c.cc.Invoke(ctx, "/acme.Log/get_last", in, out, opts...)
}

func (c *logClient) read(ctx context.Context) error {
	return c.cc.Invoke(ctx, "/acme.Log/Read", nil, nil)
}
