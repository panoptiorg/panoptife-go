package v1

import "context"

type server struct {
	UnimplementedOrderServiceServer
}

// GetOrder is a unary handler: (ctx, *Req).
func (s *server) GetOrder(ctx context.Context, req *GetOrderRequest) (*GetOrderResponse, error) {
	_ = req.Id
	return &GetOrderResponse{}, nil
}

// WatchOrders is a server-stream handler: (*Req, stream).
func (s *server) WatchOrders(req *WatchOrdersRequest, stream OrderService_GetOrderStreamServer) error {
	_ = req.Filter
	return stream.Send(&OrderUpdate{Id: req.Filter})
}

// UploadOrders is a client-stream handler: (stream) — no request parameter
// of any shape, yet the handler is still an entry from outside.
func (s *server) UploadOrders(stream OrderService_UploadOrdersStreamServer) error {
	_, err := stream.Recv()
	return err
}
