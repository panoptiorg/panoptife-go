package emit

import (
	"go/types"

	"golang.org/x/tools/go/ssa"

	"github.com/panoptiorg/panoptife-go/internal/flowir"
)

// serverInterceptors gives the functions that a gRPC server of the program can
// call with each request message (grpc.UnaryServerInterceptor), with the index
// of the parameter that gets the message. A function that no main package
// leads to is left out: a library has interceptors for many servers. fns are
// the functions of the program; targets are those that a call can run.
func serverInterceptors(fns []*ssa.Function, targets func(*ssa.Function, ssa.CallInstruction) []*ssa.Function) map[*ssa.Function]uint32 {
	found := map[*ssa.Function]uint32{}
	for _, fn := range fns {
		// the wrapper of a method value calls the method, which is one itself
		if fn.Synthetic == "" && flowir.IsServerInterceptor(fn.Signature) {
			found[fn] = 1
		}
	}
	if len(found) == 0 {
		return nil
	}
	if live := reached(fns, targets); live != nil {
		for fn := range found {
			if !live[fn] {
				delete(found, fn)
			}
		}
	}
	return found
}

// reached gives the functions that the main packages lead to: by a call, as a
// function value, or as a method of a value that becomes an interface value.
// It is nil when the program has no main package.
func reached(fns []*ssa.Function, targets func(*ssa.Function, ssa.CallInstruction) []*ssa.Function) map[*ssa.Function]bool {
	live := map[*ssa.Function]bool{}
	var todo []*ssa.Function
	add := func(fn *ssa.Function) {
		if fn != nil && !live[fn] {
			live[fn] = true
			todo = append(todo, fn)
		}
	}
	for _, fn := range fns {
		if fn.Name() == "main" && fn.Pkg != nil && fn.Pkg.Pkg.Name() == "main" && fn.Parent() == nil {
			add(fn)
		}
	}
	if len(todo) == 0 {
		return nil
	}
	for _, fn := range fns {
		if fn.Pkg != nil && fn == fn.Pkg.Func("init") {
			add(fn)
		}
	}
	own := map[*ssa.Function]bool{}
	methods := map[*types.TypeName][]*ssa.Function{}
	for _, fn := range fns {
		own[fn] = true
		if r := fn.Signature.Recv(); r != nil {
			if n := receiverType(r.Type()); n != nil {
				methods[n] = append(methods[n], fn)
			}
		}
	}
	boxed := map[*types.TypeName]bool{}
	for len(todo) > 0 {
		fn := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if !own[fn] && fn.Synthetic == "" {
			continue // the code of a library
		}
		for _, b := range fn.Blocks {
			for _, in := range b.Instrs {
				for _, op := range in.Operands(nil) {
					if f, ok := (*op).(*ssa.Function); ok {
						add(f)
					}
				}
				switch x := in.(type) {
				case ssa.CallInstruction:
					for _, t := range targets(fn, x) {
						add(t)
					}
				case *ssa.MakeInterface:
					if n := receiverType(x.X.Type()); n != nil && !boxed[n] {
						boxed[n] = true
						for _, m := range methods[n] {
							add(m)
						}
					}
				}
			}
		}
	}
	return live
}

// receiverType is the named type that t is or points to; the instances of a
// generic type have one name.
func receiverType(t types.Type) *types.TypeName {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		t = p.Elem()
	}
	if n, ok := types.Unalias(t).(*types.Named); ok {
		return n.Obj()
	}
	return nil
}
