package app

import (
	"context"

	"example.com/remotesites/pb"
)

// Each function calls a client whose stub lets data of the request reach its
// results or code of the program: not remote.

func BadEcho(ctx context.Context, cli pb.EchoClient, q string) string {
	r, _ := cli.Echo(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

func BadCopy(ctx context.Context, cli pb.CopyClient, q string) string {
	r, _ := cli.Copy(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

func BadStatus(ctx context.Context, cli pb.StatusClient, q string) string {
	r, _ := cli.Status(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

func BadBuf(ctx context.Context, cli pb.BufClient, q string) string {
	r, _ := cli.Buf(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

func BadSelect(ctx context.Context, cli pb.SelectClient, q string) string {
	r, _ := cli.Select(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

func BadPanic(ctx context.Context, cli pb.PanicClient, q string) string {
	r, _ := cli.Panic(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

func BadClosure(ctx context.Context, cli pb.ClosureClient, q string) string {
	r, _ := cli.Closure(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

func BadMap(ctx context.Context, cli pb.MapClient, q string) string {
	r, _ := cli.Map(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

func BadGlobal(ctx context.Context, cli pb.GlobalClient, q string) string {
	r, _ := cli.Global(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

func BadHook(ctx context.Context, cli pb.HookClient, q string) string {
	r, _ := cli.Hook(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

func BadKeep(ctx context.Context, cli pb.KeepClient, q string) string {
	r, _ := cli.Keep(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

func BadSend(ctx context.Context, cli pb.SendClient, q string) string {
	r, _ := cli.Send(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

func BadAlias(ctx context.Context, cli pb.AliasClient, q string) string {
	r, _ := cli.Alias(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}

func BadLast(ctx context.Context, cli pb.LastClient, q string) string {
	r, _ := cli.Last(ctx, &pb.SearchRequest{Query: q})
	return r.Text
}
