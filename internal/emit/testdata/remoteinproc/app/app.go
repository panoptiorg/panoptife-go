// Package app calls remote services in each way that --remote-sites marks,
// and makes calls of the same shape that it does not mark because code of
// this program can run there.
package app

import (
	"context"

	"example.com/remoteinproc/api"
	"example.com/remoteinproc/pb"
	grpc "google.golang.org/grpc"
)

// Direct calls the generated client; only the generated stub implements
// SearchClient: a remote site.
func Direct(ctx context.Context, cli pb.SearchClient, q string) string {
	r, _ := cli.Search(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// watcher is a local interface that only the generated stub implements: a
// remote site.
type watcher interface {
	Watch(ctx context.Context, in *pb.SearchRequest, opts ...grpc.CallOption) (pb.Search_WatchClient, error)
}

func Narrowed(ctx context.Context, w watcher, q string) bool {
	_, err := w.Watch(ctx, &pb.SearchRequest{Query: q})
	return err == nil
}

// searcher is a local interface that the generated stub and Plain
// implement: Plain can run there, so the site is not remote.
type searcher interface {
	Search(ctx context.Context, in *pb.SearchRequest, opts ...grpc.CallOption) (*pb.SearchResponse, error)
}

func Shared(ctx context.Context, s searcher, q string) string {
	r, _ := s.Search(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// Plain has a method with the signature of the client method.
type Plain struct{}

func (Plain) Search(ctx context.Context, in *pb.SearchRequest, opts ...grpc.CallOption) (*pb.SearchResponse, error) {
	return &pb.SearchResponse{Text: in.Query}, nil
}

func Local(ctx context.Context, p Plain, q string) string {
	r, _ := p.Search(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// Stream opens a stream (a remote site), then reads it: Recv and CloseSend
// on the stream object are not remote sites.
func Stream(ctx context.Context, cli pb.SearchClient, q string) string {
	st, err := cli.Watch(ctx, &pb.SearchRequest{Query: q})
	if err != nil {
		return ""
	}
	defer st.CloseSend()
	r, _ := st.Recv()
	return r.Text
}

// Retry wraps the generated Lookup client by hand: it implements
// LookupClient too, so a call on LookupClient is not remote.
type Retry struct{ Inner pb.LookupClient }

func (r Retry) Lookup(ctx context.Context, in *pb.SearchRequest, opts ...grpc.CallOption) (*pb.SearchResponse, error) {
	if in.Query == "" {
		return &pb.SearchResponse{Text: in.Query}, nil
	}
	return r.Inner.Lookup(ctx, in, opts...)
}

func Wrapped(ctx context.Context, cli pb.LookupClient, q string) string {
	r, _ := cli.Lookup(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// Mapper is a hand-written implementation of api.MapperClient.
type Mapper struct{}

func (Mapper) Map(ctx context.Context, in string) (string, error) { return in, nil }

func Mapped(ctx context.Context, m api.MapperClient, q string) string {
	r, _ := m.Map(ctx, q)
	return r
}
