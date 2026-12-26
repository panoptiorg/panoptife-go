// Package api has the form of the generated code of a service, in a module of
// its own.
package api

import (
	"context"

	"google.golang.org/grpc"
)

type Order struct {
	state  int
	Note   string      `protobuf:"bytes,1,opt,name=note,proto3" json:"note,omitempty"`
	Buyer  *Buyer      `protobuf:"bytes,2,opt,name=buyer,proto3" json:"buyer,omitempty"`
	Items  []*Item     `protobuf:"bytes,3,rep,name=items,proto3" json:"items,omitempty"`
	Pay    isOrder_Pay `protobuf_oneof:"pay"`
	Parent *Order      `protobuf:"bytes,6,opt,name=parent,proto3" json:"parent,omitempty"`
}

type isOrder_Pay interface{ isOrder_Pay() }

type Order_Card struct {
	Card string `protobuf:"bytes,4,opt,name=card,proto3,oneof"`
}

type Order_Bill struct {
	Bill *Bill `protobuf:"bytes,5,opt,name=bill,proto3,oneof"`
}

func (*Order_Card) isOrder_Pay() {}
func (*Order_Bill) isOrder_Pay() {}

// Order_Old is a message inside of Order, and no case of the group.
type Order_Old struct {
	Text string `protobuf:"bytes,1,opt,name=text,proto3" json:"text,omitempty"`
}

type Buyer struct {
	Name string `protobuf:"bytes,1,opt,name=name,proto3" json:"name,omitempty"`
}

type Item struct {
	Count int64 `protobuf:"varint,1,opt,name=count,proto3" json:"count,omitempty"`
}

type Bill struct {
	Place string `protobuf:"bytes,1,opt,name=place,proto3" json:"place,omitempty"`
}

type Receipt struct {
	Number string `protobuf:"bytes,1,opt,name=number,proto3" json:"number,omitempty"`
}

// Unused is in no method of the program.
type Unused struct {
	Text string `protobuf:"bytes,1,opt,name=text,proto3" json:"text,omitempty"`
}

const Shop_Buy_FullMethodName = "/acme.shop.v1.Shop/Buy"

type ShopClient interface {
	Buy(ctx context.Context, in *Order, opts ...grpc.CallOption) (*Receipt, error)
}
