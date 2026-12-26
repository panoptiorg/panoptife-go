package app

import (
	"context"

	"example.com/remotesites/pb"
	"example.com/remotesites/pb/fm"
	"example.com/remotesites/pb/lp"
	"example.com/remotesites/pb/to"
)

// FactoryMock: the client comes from a factory method that the mock file
// declares on the program's factory type (local).
func FactoryMock(ctx context.Context, q string) string {
	r, _ := fm.DefaultFactory.New().AskFactoryMock(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// makeLinkPushMock is given by a linkname directive of the mock file.
func makeLinkPushMock() lp.LinkPushMockClient

// LinkPushMock: the client comes from a function that the mock file pushes
// into this package by linkname (local).
func LinkPushMock(ctx context.Context, q string) string {
	r, _ := makeLinkPushMock().AskLinkPushMock(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

// TagOnlyMock: a main package that only a build tag brings in builds the
// mock (local).
func TagOnlyMock(ctx context.Context, cli to.TagOnlyMockClient, q string) string {
	r, _ := cli.AskTagOnlyMock(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}
