// Package log has the form of generated code that no server must embed.
package log

import (
	"context"

	"google.golang.org/grpc"
)

type Line struct{ Text string }

const Log_Add_FullMethodName = "/acme.Log/Add"

type LogClient interface {
	Add(ctx context.Context, in *Line, opts ...grpc.CallOption) (*Line, error)
}

type LogServer interface {
	Add(context.Context, *Line) (*Line, error)
}

var Log_ServiceDesc = grpc.ServiceDesc{ServiceName: "acme.Log", HandlerType: (*LogServer)(nil)}

func RegisterLogServer(s grpc.ServiceRegistrar, srv LogServer) {
	s.RegisterService(&Log_ServiceDesc, srv)
}
