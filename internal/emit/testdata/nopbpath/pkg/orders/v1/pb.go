// Package pb fakes protoc-gen-go output. The request types live in the
// service package itself — a package path with no "pb" or "api" segment —
// which is exactly the layout the CGF package-path rule does not see.
package v1

import "context"

type GetOrderRequest struct{ Id string }

type GetOrderResponse struct{}

type WatchOrdersRequest struct{ Filter string }

type OrderUpdate struct{ Id string }

type UploadedOrder struct{ Id string }

type OrderService_GetOrderStreamServer interface {
	Recv() (*WatchOrdersRequest, error)
	Send(*OrderUpdate) error
}

type OrderService_UploadOrdersStreamServer interface {
	Send(*OrderUpdate) error
	Recv() (*UploadedOrder, error)
	SendAndClose() error
}

type OrderServiceServer interface {
	GetOrder(context.Context, *GetOrderRequest) (*GetOrderResponse, error)
	WatchOrders(*WatchOrdersRequest, OrderService_GetOrderStreamServer) error
	UploadOrders(OrderService_UploadOrdersStreamServer) error
}

type UnimplementedOrderServiceServer struct{}

func (UnimplementedOrderServiceServer) GetOrder(context.Context, *GetOrderRequest) (*GetOrderResponse, error) {
	return nil, nil
}

func (UnimplementedOrderServiceServer) WatchOrders(*WatchOrdersRequest, OrderService_GetOrderStreamServer) error {
	return nil
}

func (UnimplementedOrderServiceServer) UploadOrders(OrderService_UploadOrdersStreamServer) error {
	return nil
}
