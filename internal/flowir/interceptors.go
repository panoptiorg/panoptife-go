package flowir

import (
	"go/types"

	"golang.org/x/tools/go/ssa"
)

const grpcPkg = "google.golang.org/grpc"

// IsServerInterceptor reports whether sig is that of a gRPC server interceptor:
// func(ctx, request any, *grpc.UnaryServerInfo, grpc.UnaryHandler) (any, error).
func IsServerInterceptor(sig *types.Signature) bool {
	ps := sig.Params()
	if ps.Len() != 4 || !types.IsInterface(ps.At(1).Type()) {
		return false
	}
	info, ok := types.Unalias(ps.At(2).Type()).(*types.Pointer)
	return ok && isNamed(info.Elem(), grpcPkg, "UnaryServerInfo") && isNamed(ps.At(3).Type(), grpcPkg, "UnaryHandler")
}

func isNamed(t types.Type, pkg, name string) bool {
	n, ok := types.Unalias(t).(*types.Named)
	return ok && n.Obj().Name() == name && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == pkg
}

// passesOn reports whether the operand a of the call is the request that an
// interceptor gives on to the next handler as it is. The handler is an entry
// point too and gets the same request there, so this way says nothing new.
func (b *fb) passesOn(cc *ssa.CallCommon, a ssa.Value) bool {
	if !b.p.Interceptors || cc.IsInvoke() || !isNamed(cc.Value.Type(), grpcPkg, "UnaryHandler") {
		return false
	}
	p, ok := a.(*ssa.Parameter)
	if !ok || p.Parent() != b.fn {
		return false
	}
	params := b.fn.Params
	return IsServerInterceptor(b.fn.Signature) && len(params) >= 3 && p == params[len(params)-3]
}
