package app

import (
	"context"
	_ "unsafe"

	"example.com/remotesites/pb"
	escv1 "example.com/remotesites/pb/esc.v1"
	"example.com/remotesites/pb/nl"
)

// NlHook is set by a file under another build tag.
var NlHook func() any

// NlMock: a file under another build tag, in another directory, pulls a
// function of the mock file by linkname (local).
func NlMock(ctx context.Context, cli nl.NlMockClient, q string) string {
	if NlHook != nil {
		cli = NlHook().(nl.NlMockClient)
	}
	r, _ := cli.AskNlMock(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

//go:linkname mkEsc example.com/remotesites/pb/esc%2ev1.makeEscMock
func mkEsc() escv1.EscMockClient

// EscMock: a linkname target in escaped form names the mock file's
// function (local).
func EscMock(ctx context.Context, q string) string {
	r, _ := mkEsc().AskEscMock(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}
