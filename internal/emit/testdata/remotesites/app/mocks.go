package app

import (
	"context"

	"example.com/remotesites/pb"
	"example.com/remotesites/pb/asm"
	"example.com/remotesites/pb/lk"
	"example.com/remotesites/pb/tg"
)

// Each function calls a generated client whose package also has a mock of it.
// A mock that no other file of the program uses is no possible target; one
// that the program can reach keeps the site not remote.

// UsedMock: a hand-written file builds the mock (local).
func UsedMock(ctx context.Context, cli pb.UsedMockClient, q string) string {
	r, _ := cli.AskUsedMock(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// InitMock: the mock file registers the mock at init (local).
func InitMock(ctx context.Context, cli pb.InitMockClient, q string) string {
	r, _ := cli.AskInitMock(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// VarMock: the mock file keeps a mock in a variable (local).
func VarMock(ctx context.Context, cli pb.VarMockClient, q string) string {
	r, _ := cli.AskVarMock(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// ExportMock: the mock file has an //export directive (local).
func ExportMock(ctx context.Context, cli pb.ExportMockClient, q string) string {
	r, _ := cli.AskExportMock(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// BlankMock: the mock file only checks the interface (remote).
func BlankMock(ctx context.Context, cli pb.BlankMockClient, q string) string {
	r, _ := cli.AskBlankMock(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// AsmMock: the mock's package has an assembly file (local).
func AsmMock(ctx context.Context, cli asm.AsmMockClient, q string) string {
	r, _ := cli.AskAsmMock(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// LinkMock: a linkname directive names the mock's package (local).
func LinkMock(ctx context.Context, cli lk.LinkMockClient, q string) string {
	r, _ := cli.AskLinkMock(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// TagMock: a file under another build tag imports the mock's package (local).
func TagMock(ctx context.Context, cli tg.TagMockClient, q string) string {
	r, _ := cli.AskTagMock(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}
