// Package pb is a stand-in for protoc-gen-go output: messages, the client
// interfaces of two services, and the client stream object of a
// server-stream method. The client stubs are in pb_grpc.go.
package pb

import (
	"context"

	grpc "google.golang.org/grpc"
)

type SearchRequest struct{ Query string }

type SearchResponse struct{ Text string }

type SearchClient interface {
	Search(ctx context.Context, in *SearchRequest, opts ...grpc.CallOption) (*SearchResponse, error)
	Watch(ctx context.Context, in *SearchRequest, opts ...grpc.CallOption) (Search_WatchClient, error)
}

type Search_WatchClient interface {
	Recv() (*SearchResponse, error)
	CloseSend() error
}

type LookupClient interface {
	Lookup(ctx context.Context, in *SearchRequest, opts ...grpc.CallOption) (*SearchResponse, error)
}
