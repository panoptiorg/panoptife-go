// The program registers a value with no type, with the description of the
// service.
package main

import (
	"context"

	"example.com/servers/log"
	"google.golang.org/grpc"
)

type server struct{}

func (server) Add(ctx context.Context, l *log.Line) (*log.Line, error) { return l, nil }

func register(r grpc.ServiceRegistrar, s any) { r.RegisterService(&log.Log_ServiceDesc, s) }

func main() { register(nil, server{}) }
