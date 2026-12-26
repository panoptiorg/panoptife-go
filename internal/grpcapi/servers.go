package grpcapi

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/ssa"
)

// serving says if the program uses a type as a server of a service. All
// methods of the service are no proof: a type that calls the service for the
// program can have the same methods. The proof is one of these:
//
//   - the type embeds a type of the generated code for servers, such as
//     UnimplementedBillingServer;
//   - the program converts it to the generated interface: registers it, or
//     says `var _ pb.BillingServer = (*server)(nil)`;
//   - the program registers a server of the service, but no code says which
//     type it is: a container for dependency injection gives it.
func (x *Index) serving(own map[*types.Package]bool, fns []*ssa.Function) func(*service, *types.Named) bool {
	converted := map[*service]map[*types.Named]bool{}
	registered := map[*service]bool{}
	is := func(s *service, t types.Type) {
		n := namedOf(t)
		if n == nil || types.IsInterface(n) {
			registered[s] = true
			return
		}
		if converted[s] == nil {
			converted[s] = map[*types.Named]bool{}
		}
		converted[s][n.Origin()] = true
	}
	asked := map[types.Type][]*service{}
	for pkg := range own {
		for v, t := range x.assertions(pkg) {
			for _, s := range x.asksFor(t, asked) {
				is(s, v)
			}
		}
	}
	for _, fn := range fns {
		for _, b := range fn.Blocks {
			for _, in := range b.Instrs {
				switch i := in.(type) {
				case *ssa.MakeInterface:
					for _, s := range x.asksFor(i.Type(), asked) {
						is(s, i.X.Type())
					}
				case ssa.CallInstruction:
					for _, a := range i.Common().Args {
						if _, ok := a.(*ssa.MakeInterface); ok {
							continue // its type is known
						}
						if s := x.server[namedOf(a.Type())]; s != nil && x.registers(i.Common(), s) {
							registered[s] = true
						}
						if s := x.described(a); s != nil && packageOf(fn) != s.pkg {
							registered[s] = true // RegisterService(&pb.Billing_ServiceDesc, server)
						}
					}
				}
			}
		}
	}
	return func(s *service, t *types.Named) bool {
		if s.sealed || embedsServer(t, s, map[types.Type]bool{}) || converted[s][t.Origin()] {
			return true
		}
		return len(converted[s]) == 0 && registered[s]
	}
}

// asksFor are the services whose generated interface t is, or embeds.
func (x *Index) asksFor(t types.Type, known map[types.Type][]*service) []*service {
	if found, ok := known[t]; ok {
		return found
	}
	known[t] = nil
	var out []*service
	if s := x.server[namedOf(t)]; s != nil {
		out = append(out, s)
	} else if iface, ok := t.Underlying().(*types.Interface); ok {
		for e := range iface.EmbeddedTypes() {
			out = append(out, x.asksFor(e, known)...)
		}
	}
	known[t] = out
	return out
}

// assertions are the values and the types of the declarations
// `var _ T = value` in the package.
func (x *Index) assertions(pkg *types.Package) map[types.Type]types.Type {
	p := x.loaded[pkg]
	if p == nil || p.TypesInfo == nil {
		return nil
	}
	out := map[types.Type]types.Type{}
	for _, f := range p.Syntax {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.VAR {
				continue
			}
			for _, spec := range g.Specs {
				v := spec.(*ast.ValueSpec)
				if v.Type == nil || v.Names[0].Name != "_" {
					continue
				}
				for _, value := range v.Values {
					if t := p.TypesInfo.TypeOf(value); t != nil {
						out[t] = p.TypesInfo.TypeOf(v.Type)
					}
				}
			}
		}
	}
	return out
}

// registers: the call is Register<Service>Server of the generated code.
func (x *Index) registers(cc *ssa.CallCommon, s *service) bool {
	f := cc.StaticCallee()
	return f != nil && packageOf(f) == s.pkg && f.Name() == "Register"+s.name+"Server"
}

// described is the service whose description in the generated code v is.
func (x *Index) described(v ssa.Value) *service {
	g, ok := v.(*ssa.Global)
	if !ok || g.Pkg == nil {
		return nil
	}
	name := strings.TrimPrefix(g.Name(), "_")
	for _, suffix := range []string{"_ServiceDesc", "_serviceDesc"} {
		if of, ok := strings.CutSuffix(name, suffix); ok {
			if tn, ok := g.Pkg.Pkg.Scope().Lookup(of + "Server").(*types.TypeName); ok {
				return x.server[namedOf(tn.Type())]
			}
		}
	}
	return nil
}

func packageOf(fn *ssa.Function) *types.Package {
	if fn.Pkg != nil {
		return fn.Pkg.Pkg
	}
	if o := fn.Object(); o != nil {
		return o.Pkg()
	}
	return nil
}

// embedsServer: the type embeds, at some depth, a type that the generated code
// has for servers of s.
func embedsServer(t types.Type, s *service, seen map[types.Type]bool) bool {
	n := namedOf(t)
	if n == nil || seen[n] {
		return false
	}
	seen[n] = true
	if n.Obj().Pkg() == s.pkg {
		name := n.Obj().Name()
		return name == "Unimplemented"+s.name+"Server" || name == "Unsafe"+s.name+"Server" || n == s.named
	}
	st, ok := n.Underlying().(*types.Struct)
	if !ok {
		return false
	}
	for f := range st.Fields() {
		if f.Embedded() && embedsServer(f.Type(), s, seen) {
			return true
		}
	}
	return false
}
