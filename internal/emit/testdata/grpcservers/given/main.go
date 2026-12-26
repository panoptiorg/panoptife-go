// A container gives the server to the function that registers it, so no code
// says which type it is.
package main

import (
	"context"

	"example.com/servers/log"
	"google.golang.org/grpc"
)

type server struct{}

func newServer() *server { return &server{} }

func (*server) Add(ctx context.Context, l *log.Line) (*log.Line, error) { return l, nil }

func register(r grpc.ServiceRegistrar, s log.LogServer) { log.RegisterLogServer(r, s) }

func provide(functions ...any) {}

func main() { provide(newServer, register) }
