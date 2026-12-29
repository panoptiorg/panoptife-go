// Package bank has the form of older generated code: no constants with the names
// of the methods.
package bank

import (
	"context"

	"google.golang.org/grpc"
)

type Rate struct{ Text string }

type BankClient interface {
	GetB2BRate(ctx context.Context, in *Rate, opts ...grpc.CallOption) (*Rate, error)
}

type bankClient struct{ cc grpc.ClientConnInterface }

func (c *bankClient) GetB2BRate(ctx context.Context, in *Rate, opts ...grpc.CallOption) (*Rate, error) {
	out := new(Rate)
	err := c.cc.Invoke(ctx, "/acme.Bank/GetB2bRate", in, out, opts...)
	return out, err
}

type BankServer interface {
	GetB2BRate(context.Context, *Rate) (*Rate, error)
}

var Bank_ServiceDesc = grpc.ServiceDesc{ServiceName: "acme.Bank", HandlerType: (*BankServer)(nil)}

func RegisterBankServer(s grpc.ServiceRegistrar, srv BankServer) {
	s.RegisterService(&Bank_ServiceDesc, srv)
}
