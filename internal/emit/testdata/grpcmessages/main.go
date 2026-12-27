package main

import (
	"context"

	"example.com/api"
)

type gate struct{ shop api.ShopClient }

// hand names no field of the order.
func (g gate) hand(ctx context.Context, o *api.Order) (*api.Receipt, error) {
	return g.shop.Buy(ctx, o)
}

func main() { gate{}.hand(context.Background(), nil) }
