package bank

import (
	"context"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/grpc"
)

func RegisterBankHandler(ctx context.Context, conn grpc.ClientConnInterface) error {
	ctx = runtime.AnnotateContext(ctx, "/acme.Bank/GetB2BRate")
	_, err := (&bankClient{conn}).GetB2BRate(ctx, &Rate{})
	return err
}
