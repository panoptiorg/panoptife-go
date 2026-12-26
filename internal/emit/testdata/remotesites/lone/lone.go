// Package lone is in the scope, but no main package imports it: the stub it
// gives to app.Peeked is in no binary of the repository.
package lone

import (
	"context"

	"example.com/remotesites/app"
	"example.com/remotesites/pb/dz"
	grpc "google.golang.org/grpc"
)

func Run(ctx context.Context, cc grpc.ClientConnInterface) string {
	return app.Peeked(ctx, dz.NewPeekClient(cc), "q")
}
