package app

import (
	"context"

	"example.com/remotesites/pb"
	"example.com/remotesites/pb/cv"
	"example.com/remotesites/pb/dt"
	"example.com/remotesites/pb/pu"
)

// CallVarMock: a blank variable of the mock file registers the mock (local).
func CallVarMock(ctx context.Context, cli cv.CallVarMockClient, q string) string {
	r, _ := cli.AskCallVarMock(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// PushMock: the mock file pushes a symbol by linkname (local).
func PushMock(ctx context.Context, cli pu.PushMockClient, q string) string {
	r, _ := cli.AskPushMock(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// DirTagMock: a file under another build tag in the mock's directory builds the mock (local).
func DirTagMock(ctx context.Context, cli dt.DirTagMockClient, q string) string {
	r, _ := cli.AskDirTagMock(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}
