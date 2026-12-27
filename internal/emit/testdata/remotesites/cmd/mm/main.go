// Command mm holds a client and its mock in a main package.
package main

import (
	"context"

	"example.com/remotesites/app"
	"example.com/remotesites/pb"
	grpc "google.golang.org/grpc"
)

// MainMock: another package pulls a function of the mock file by the
// linker's name of a main package's symbol (local).
func MainMock(ctx context.Context, q string) string {
	var cc grpc.ClientConnInterface
	cli := NewMainMockClient(cc)
	if v := app.MainHook(); v != nil {
		cli = v.(MainMockClient)
	}
	r, _ := cli.AskMainMock(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

func main() { MainMock(context.Background(), "q") }
