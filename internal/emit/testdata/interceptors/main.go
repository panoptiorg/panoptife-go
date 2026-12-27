package main

import (
	"context"

	"example.com/inter/lib"
	"google.golang.org/grpc"
)

type auth struct{ name string }

func (a *auth) Unary(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	lib.Log(a.name, info.FullMethod)
	return handler(ctx, req)
}

func metrics(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	return handler(ctx, req)
}

func main() {
	a := &auth{name: "auth"}
	grpc.NewServer(grpc.ChainUnaryInterceptor(lib.Logging(true), lib.Trace(false), a.Unary, metrics))
}
