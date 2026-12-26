// Package lib has interceptors for many servers.
package lib

import (
	"context"

	"google.golang.org/grpc"
)

func Log(args ...any) {}

func Logging(payload bool) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if payload {
			Log("request", req)
		}
		return handler(ctx, req)
	}
}

func Trace(payload bool) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if payload {
			Log("trace", req)
		}
		return handler(ctx, req)
	}
}

// Unused is an interceptor that this program does not have.
func Unused() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		Log("unused", req)
		return handler(ctx, req)
	}
}
