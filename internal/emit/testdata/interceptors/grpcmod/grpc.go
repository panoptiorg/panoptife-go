// Package grpc has the declarations of the gRPC server that the test needs.
package grpc

import "context"

type UnaryServerInfo struct {
	Server     any
	FullMethod string
}

type UnaryHandler func(ctx context.Context, req any) (any, error)

type UnaryServerInterceptor func(ctx context.Context, req any, info *UnaryServerInfo, handler UnaryHandler) (any, error)

type ServerOption interface{ apply(*Server) }

type Server struct{ unary []UnaryServerInterceptor }

type chain []UnaryServerInterceptor

func (c chain) apply(s *Server) { s.unary = append(s.unary, c...) }

func ChainUnaryInterceptor(is ...UnaryServerInterceptor) ServerOption { return chain(is) }

func NewServer(opts ...ServerOption) *Server {
	s := &Server{}
	for _, o := range opts {
		o.apply(s)
	}
	return s
}
