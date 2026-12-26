package flowir

import (
	"go/constant"
	"testing"

	"golang.org/x/tools/go/ssa"

	"github.com/panoptiorg/panoptife-go/internal/flow"
	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// In a copy for callers that give one key, the steps and the calls that use
// the key have the constant.
func TestConstantKeyOfACopy(t *testing.T) {
	const src = `package fx

import "context"

type Key string

func Put(ctx context.Context, m map[Key]string, key Key, v string) context.Context {
	old := m[key]
	m[key] = v
	return context.WithValue(ctx, key, old)
}
`
	x := load(t, src)
	fn := x.funcNamed("example.com/fx.Put")
	key := ssa.NewConst(constant.MakeString("user"), fn.Params[2].Type())
	keys := map[ssa.Value]*ssa.Const{fn.Params[2]: key}
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if boxed, ok := in.(*ssa.MakeInterface); ok && boxed.X == ssa.Value(fn.Params[2]) {
				keys[boxed] = key
			}
		}
	}
	if len(keys) != 2 {
		t.Fatalf("%d values of the key, want the parameter and the interface value", len(keys))
	}
	res := flow.Build(fn, nil, flow.Opts{FieldPaths: true, ClosureFlow: true})
	if why := x.pkg.AddPart(fn, FuncInfo{IID: iidOf(fn)}, res.Sites, iidOf, Part{Keys: keys}); why != "" {
		t.Fatal(why)
	}
	f := &view{t: t, p: x.pkg.pb, f: x.pkg.pb.Functions[len(x.pkg.pb.Functions)-1]}
	f.one(fpb.Op_OP_LOAD, "map_value_at:user")
	f.one(fpb.Op_OP_STORE, "map_value_at:user")
	arg := f.f.Nodes[f.f.Sites[0].Args[1]]
	if arg.Kind != fpb.NodeKind_NODE_CONST || f.p.Consts[arg.ConstText] != "user" {
		t.Errorf("the key of the call is %+v", arg)
	}

	all := load(t, src).fn("example.com/fx.Put")
	all.one(fpb.Op_OP_LOAD, "map_value")
	all.one(fpb.Op_OP_STORE, "map_value")
}
