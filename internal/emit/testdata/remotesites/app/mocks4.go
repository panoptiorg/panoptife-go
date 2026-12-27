package app

import (
	"context"

	"example.com/remotesites/pb"
	"example.com/remotesites/pb/ar"
	"example.com/remotesites/pb/sx"
)

// AsmRefMock: an assembly file of the program names a symbol of the mock's
// package (local).
func AsmRefMock(ctx context.Context, cli ar.AsmRefMockClient, q string) string {
	r, _ := cli.AskAsmRefMock(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// AsmTagMock: an assembly file that only a build tag brings in is in the
// mock's directory (local).
func AsmTagMock(ctx context.Context, cli sx.AsmTagMockClient, q string) string {
	r, _ := cli.AskAsmTagMock(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}
