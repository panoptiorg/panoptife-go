// Command server makes the program whole: it uses every type of the fixture.
package main

import (
	"context"

	"example.com/remotesites/app"
	"example.com/remotesites/pb"
	"example.com/remotesites/pb/ar"
	"example.com/remotesites/pb/asm"
	"example.com/remotesites/pb/cv"
	"example.com/remotesites/pb/dt"
	escv1 "example.com/remotesites/pb/esc.v1"
	"example.com/remotesites/pb/fm"
	"example.com/remotesites/pb/g1"
	"example.com/remotesites/pb/lk"
	"example.com/remotesites/pb/lp"
	"example.com/remotesites/pb/ms"
	"example.com/remotesites/pb/nl"
	"example.com/remotesites/pb/pu"
	"example.com/remotesites/pb/sx"
	"example.com/remotesites/pb/tg"
	"example.com/remotesites/pb/to"
	"example.com/remotesites/pb/tw"
	grpc "google.golang.org/grpc"
)

func main() {
	ctx := context.Background()
	cc, _ := grpc.NewClient("search:443")
	s := pb.NewSearchClient(cc)
	l := pb.NewLookupClient(cc)
	app.Direct(ctx, s, "q")
	app.Narrowed(ctx, s, "q")
	app.Shared(ctx, app.Plain{}, "q")
	app.Shared(ctx, s, "q")
	app.Local(ctx, app.Plain{}, "q")
	app.Stream(ctx, s, "q")
	app.Wrapped(ctx, app.Retry{Inner: l}, "q")
	app.Mapped(ctx, app.Mapper{}, "q")
	app.Pooled(ctx, pb.NewPooledClient(cc), "q")
	app.Hooked(ctx, pb.NewHookedClient(cc), "q")
	app.Mocked(ctx, pb.NewMockedClient(cc), "q")
	app.BadEcho(ctx, pb.NewEchoClient(cc), "q")
	app.BadCopy(ctx, pb.NewCopyClient(cc), "q")
	app.BadStatus(ctx, pb.NewStatusClient(cc), "q")
	app.BadBuf(ctx, pb.NewBufClient(cc), "q")
	app.BadSelect(ctx, pb.NewSelectClient(cc), "q")
	app.BadPanic(ctx, pb.NewPanicClient(cc), "q")
	app.BadClosure(ctx, pb.NewClosureClient(cc), "q")
	app.BadMap(ctx, pb.NewMapClient(cc), "q")
	app.BadGlobal(ctx, pb.NewGlobalClient(cc), "q")
	app.BadHook(ctx, pb.NewHookClient(cc), "q")
	app.BadKeep(ctx, pb.NewKeepClient(cc), "q")
	app.BadSend(ctx, pb.NewSendClient(cc), "q")
	app.BadAlias(ctx, pb.NewAliasClient(cc), "q")
	app.BadLast(ctx, pb.NewLastClient(cc), "q")
	app.Old(ctx, pb.NewGogoClient(cc), "q")
	app.Modern(ctx, pb.NewModernClient(cc), "q")
	app.Opened(ctx, pb.NewOpenClient(cc))
	app.UsedMock(ctx, pb.NewUsedMockClient(cc), "q")
	app.InitMock(ctx, pb.NewInitMockClient(cc), "q")
	app.VarMock(ctx, pb.NewVarMockClient(cc), "q")
	app.ExportMock(ctx, pb.NewExportMockClient(cc), "q")
	app.BlankMock(ctx, pb.NewBlankMockClient(cc), "q")
	app.AsmMock(ctx, asm.NewAsmMockClient(cc), "q")
	app.LinkMock(ctx, lk.NewLinkMockClient(cc), "q")
	app.TagMock(ctx, tg.NewTagMockClient(cc), "q")
	app.CallVarMock(ctx, cv.NewCallVarMockClient(cc), "q")
	app.PushMock(ctx, pu.NewPushMockClient(cc), "q")
	app.DirTagMock(ctx, dt.NewDirTagMockClient(cc), "q")
	app.FactoryMock(ctx, "q")
	app.LinkPushMock(ctx, "q")
	app.TagOnlyMock(ctx, to.NewTagOnlyMockClient(cc), "q")
	app.AsmRefMock(ctx, ar.NewAsmRefMockClient(cc), "q")
	app.AsmTagMock(ctx, sx.NewAsmTagMockClient(cc), "q")
	app.NlMock(ctx, nl.NewNlMockClient(cc), "q")
	app.EscMock(ctx, "q")
	_ = escv1.NewEscMockClient(cc)
	_ = fm.NewFactoryMockClient(cc)
	_ = lp.NewLinkPushMockClient(cc)
	app.Twin(ctx, tw.NewTwinAClient(cc), "q")
	app.Twin(ctx, tw.NewTwinBClient(cc), "q")
	ox := tw.NewTwinAClient(cc)
	app.Single(ctx, ox, "q")
	app.Named(&ms.Item{Name: "q"})
	app.Asked(ctx, g1.NewQueryClient(cc), "q")
	app.Asked(ctx, g1.NewOtherClient(cc), "q")
	app.Mixed(ctx, ox, "q")
	app.Mixed(ctx, app.LocalMix{}, "q")
	app.Generic(ctx, ox, "q")
	app.Generic(ctx, app.GenAny[int]{}, "q")
	if st, err := s.Watch(ctx, &pb.SearchRequest{Query: "q"}); err == nil {
		app.StreamRecv(st)
	}
}
