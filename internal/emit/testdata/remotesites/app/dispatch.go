package app

import (
	"context"

	"example.com/remotesites/pb"
	"example.com/remotesites/pb/g1"
	grpc "google.golang.org/grpc"
)

// fetcher is a local interface that two generated clients of two services
// implement; no hand-written type does: a remote site.
type fetcher interface {
	Fetch(ctx context.Context, in *pb.SearchRequest, opts ...grpc.CallOption) (*pb.SearchResponse, error)
}

func Twin(ctx context.Context, f fetcher, q string) string {
	r, _ := f.Fetch(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// looker: two client interfaces of one generated client match it, and only
// that client's stub and a mock that no other file uses implement it: a
// remote site.
type looker interface {
	Look(ctx context.Context, in *pb.SearchRequest, opts ...grpc.CallOption) (*pb.SearchResponse, error)
}

func Single(ctx context.Context, l looker, q string) string {
	r, _ := l.Look(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// mixer: the generated client and LocalMix implement it: not remote.
type mixer interface {
	Mix(ctx context.Context, in *pb.SearchRequest, opts ...grpc.CallOption) (*pb.SearchResponse, error)
}

func Mixed(ctx context.Context, m mixer, q string) string {
	r, _ := m.Mix(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// LocalMix serves Mix in the program.
type LocalMix struct{}

func (LocalMix) Mix(ctx context.Context, in *pb.SearchRequest, opts ...grpc.CallOption) (*pb.SearchResponse, error) {
	return &pb.SearchResponse{Text: in.Query}, nil
}

// gener: the generated client implements it, and so can each instance of
// the generic type GenAny: the methods the call can run are not known, so
// the site is not remote.
type gener interface {
	Gen(ctx context.Context, in *pb.SearchRequest, opts ...grpc.CallOption) (*pb.SearchResponse, error)
}

func Generic(ctx context.Context, g gener, q string) string {
	r, _ := g.Gen(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

type GenAny[T any] struct{ V T }

func (GenAny[T]) Gen(ctx context.Context, in *pb.SearchRequest, opts ...grpc.CallOption) (*pb.SearchResponse, error) {
	return &pb.SearchResponse{Text: in.Query}, nil
}

// recver: only the generated stream object implements it; its Recv reads a
// stream that is already open: not remote.
type recver interface {
	Recv() (*pb.SearchResponse, error)
}

func StreamRecv(r recver) string {
	m, _ := r.Recv()
	return m.Text
}

// peeker: only a generated stub implements it, and no binary of the
// repository holds that stub (only the package lone, which no main
// package imports, makes one). The call runs no method in a binary: not
// remote.
type peeker interface {
	Peek(ctx context.Context, in *pb.SearchRequest, opts ...grpc.CallOption) (*pb.SearchResponse, error)
}

func Peeked(ctx context.Context, p peeker, q string) string {
	r, _ := p.Peek(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// namer: only a generated message implements it; its getter calls no
// client connection: not remote.
type namer interface {
	GetName() string
}

func Named(n namer) string {
	return n.GetName()
}

// asker: two clients of a gogo-fork generator implement it; they hold the
// connection as an interface of another package (gg.ClientConn), not as a
// gRPC library type: a remote site.
type asker interface {
	Ask(ctx context.Context, in *g1.Req, opts ...grpc.CallOption) (*g1.Resp, error)
}

func Asked(ctx context.Context, a asker, q string) string {
	r, _ := a.Ask(ctx, &g1.Req{Q: q})
	return r.Text
}
