// Package pb fakes protoc-gen-go-grpc output. The service and the method
// have the same names in two directories, and the package name is pb in both.
package pb

import "context"

type ClashRequest struct{ Name string }

type ClashResponse struct{}

type ClashServer interface {
	Handle(context.Context, *ClashRequest) (*ClashResponse, error)
}

type UnimplementedClashServer struct{}

func (UnimplementedClashServer) Handle(context.Context, *ClashRequest) (*ClashResponse, error) {
	return nil, nil
}
