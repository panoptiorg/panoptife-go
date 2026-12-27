// Package grpc stands in for the gRPC library: the client connection
// interface and the library's own connection.
package grpc

import "context"

type CallOption interface{ isCallOption() }

type ClientConnInterface interface {
	Invoke(ctx context.Context, method string, args, reply any, opts ...CallOption) error
}

type ClientConn struct{ target string }

func NewClient(target string) (*ClientConn, error) { return &ClientConn{target}, nil }

func (cc *ClientConn) Invoke(ctx context.Context, method string, args, reply any, opts ...CallOption) error {
	return nil
}

// ClientStream is the client side of a stream.
type ClientStream interface {
	RecvMsg(m any) error
	CloseSend() error
}

type clientStream struct{ method string }

// NewClientStream opens a stream of the connection.
func NewClientStream(cc ClientConnInterface, method string) ClientStream {
	return &clientStream{method}
}

func (s *clientStream) RecvMsg(m any) error { return nil }

func (s *clientStream) CloseSend() error { return nil }
