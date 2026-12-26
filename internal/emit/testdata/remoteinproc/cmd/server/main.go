// Command server connects the generated clients to an in-process channel of
// its own: the stubs' Invoke can then run code of this program, so no call
// on a client is a remote site.
package main

import (
	"context"

	"example.com/remoteinproc/app"
	"example.com/remoteinproc/pb"
	grpc "google.golang.org/grpc"
)

// channel serves every call in this process: the reply is the request.
type channel struct{}

func (channel) Invoke(ctx context.Context, method string, args, reply any, opts ...grpc.CallOption) error {
	if r, ok := reply.(*pb.SearchResponse); ok {
		if a, ok := args.(*pb.SearchRequest); ok {
			r.Text = a.Query
		}
	}
	return nil
}

func main() {
	ctx := context.Background()
	s := pb.NewSearchClient(channel{})
	app.Direct(ctx, s, "q")
	app.Narrowed(ctx, s, "q")
	app.Stream(ctx, s, "q")
}
