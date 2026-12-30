// The gateway of the service spells a method in another way than the wire.
package main

import (
	"context"

	"example.com/servers/gateway/bank"
	"google.golang.org/grpc"
)

type server struct{}

func (*server) GetB2BRate(ctx context.Context, r *bank.Rate) (*bank.Rate, error) { return r, nil }

func register(r grpc.ServiceRegistrar) { bank.RegisterBankServer(r, &server{}) }

func main() {
	register(nil)
	_ = bank.RegisterBankHandler(context.Background(), nil)
}
