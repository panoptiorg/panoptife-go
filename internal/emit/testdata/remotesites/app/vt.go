package app

import (
	"context"

	"example.com/remotesites/pb"
)

// Pooled calls a client whose stub runs a pool switch and a pool getter:
// that code gets no data of the request, so the site is remote.
func Pooled(ctx context.Context, cli pb.PooledClient, q string) string {
	r, _ := cli.Get(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// Hooked calls a client whose stub gives the request to code of the
// program: not remote.
func Hooked(ctx context.Context, cli pb.HookedClient, q string) string {
	r, _ := cli.Put(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// Mocked calls a client that a mock of the same package implements too: not
// remote.
func Mocked(ctx context.Context, cli pb.MockedClient, q string) string {
	r, _ := cli.Ask(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// Old calls a client whose stub calls the concrete connection's Invoke: a
// remote site.
func Old(ctx context.Context, cli pb.GogoClient, q string) string {
	r, _ := cli.Old(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// Modern calls a client with the current generated stub shape: remote.
func Modern(ctx context.Context, cli pb.ModernClient, q string) string {
	r, _ := cli.Get(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// Opened opens a client stream: the stream keeps the context, so not remote.
func Opened(ctx context.Context, cli pb.OpenClient) bool {
	st, err := cli.Open(ctx)
	return st != nil && err == nil
}
