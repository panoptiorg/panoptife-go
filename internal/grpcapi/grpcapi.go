// Package grpcapi reads what the generated code of a gRPC service says about
// it: the full name of each method on the wire, the functions of the program
// that serve the method, and the calls of the method.
package grpcapi

import (
	"cmp"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
)

// Index knows the gRPC services of a loaded program. It can be used by many
// goroutines at the same time. A nil Index knows none.
type Index struct {
	loaded map[*types.Package]*packages.Package

	mu    sync.Mutex
	texts map[*types.Package]map[string]string // see textsOf

	servers []*service // the generated <Service>Server interfaces
	clients []*service // the generated <Service>Client interfaces
	server  map[*types.Named]*service
	client  map[*types.Named]*service
	// opens maps the type of a client stream to the full name of the method
	// whose call opens it, or to "" when calls of two methods do. It has the
	// types of the messages too, see messages.
	opens map[string]string
	// narrowed holds the answers of clientOf.
	narrowed map[types.Type]*service
	uses     *uses
	kinds    map[string][]Stream // the answers of Streams
}

// service is a generated interface: the methods of one service, as a server
// has them or as a client has them.
type service struct {
	pkg     *types.Package
	name    string // of the service, in Go
	named   *types.Named
	iface   *types.Interface
	methods []*types.Func // the exported methods
	// sealed: only a type that embeds a type of the generated code has all
	// methods of the interface.
	sealed bool
}

// New indexes the services of the packages and of all packages that they
// import. fns are the functions of the program.
func New(pkgs []*packages.Package, fns []*ssa.Function) *Index {
	x := &Index{
		loaded:   map[*types.Package]*packages.Package{},
		texts:    map[*types.Package]map[string]string{},
		server:   map[*types.Named]*service{},
		client:   map[*types.Named]*service{},
		opens:    map[string]string{},
		narrowed: map[types.Type]*service{},
		uses:     usesIn(fns),
		kinds:    map[string][]Stream{},
	}
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		if p.Types != nil {
			x.loaded[p.Types] = p
		}
	})
	for pkg := range x.loaded {
		scope := pkg.Scope()
		for _, name := range scope.Names() {
			if s := x.service(scope.Lookup(name), "Server"); s != nil {
				x.servers = append(x.servers, s)
			} else if s := x.service(scope.Lookup(name), "Client"); s != nil {
				x.clients = append(x.clients, s)
			}
		}
	}
	for _, list := range [][]*service{x.servers, x.clients} {
		slices.SortFunc(list, func(a, b *service) int {
			return cmp.Or(cmp.Compare(a.pkg.Path(), b.pkg.Path()), cmp.Compare(a.name, b.name))
		})
	}
	for _, s := range x.servers {
		x.server[s.named] = s
	}
	for _, s := range x.clients {
		x.client[s.named] = s
		for _, m := range s.methods {
			stream := firstResult(m)
			st, ok := StreamOf(stream)
			if !ok || st.Server || st.Sends == nil {
				continue
			}
			for _, key := range []string{types.TypeString(stream, nil), messages(st)} {
				name := x.FullName(s.pkg, s.name, m.Name())
				if old, ok := x.opens[key]; ok && old != name {
					name = ""
				}
				x.opens[key] = name
			}
		}
	}
	return x
}

// service gives the generated interface <Service><suffix> that o declares, or
// nil. The interface is of generated gRPC code when the package has the full
// name of one of its methods.
func (x *Index) service(o types.Object, suffix string) *service {
	tn, ok := o.(*types.TypeName)
	if !ok || !tn.Exported() || tn.IsAlias() {
		return nil
	}
	name, ok := strings.CutSuffix(tn.Name(), suffix)
	if !ok || name == "" || strings.Contains(name, "_") {
		return nil // <Service>_<Method>Server is the type of a stream
	}
	named, ok := tn.Type().(*types.Named)
	if !ok || named.TypeParams().Len() > 0 {
		return nil
	}
	iface, ok := named.Underlying().(*types.Interface)
	if !ok {
		return nil
	}
	s := &service{pkg: tn.Pkg(), name: name, named: named, iface: iface}
	for m := range iface.Methods() {
		if m.Exported() {
			s.methods = append(s.methods, m)
		} else {
			s.sealed = true
		}
	}
	has := func(m *types.Func) bool { return x.FullName(s.pkg, name, m.Name()) != "" }
	if !slices.ContainsFunc(s.methods, has) {
		return nil
	}
	return s
}

// FullName is the name of a method as each call has it on the wire:
// "/acme.billing.v1.Billing/Charge". service and method are the names in Go.
// It is "" when the generated package does not say it.
func (x *Index) FullName(pkg *types.Package, service, method string) string {
	if x == nil {
		return ""
	}
	c, ok := pkg.Scope().Lookup(service + "_" + method + "_FullMethodName").(*types.Const)
	if ok && c.Val().Kind() == constant.String {
		return constant.StringVal(c.Val())
	}
	return x.textsOf(pkg)[inGo(service)+"/"+inGo(method)]
}

var fullName = regexp.MustCompile(`^/(?:[\w.]+\.)?(\w+)/(\w+)$`)

// textsOf finds the full names of methods in the texts of the package, under
// the names of the service and the method. Older generated code has them only
// there. Two different names for one method are none.
func (x *Index) textsOf(pkg *types.Package) map[string]string {
	x.mu.Lock()
	defer x.mu.Unlock()
	if found, ok := x.texts[pkg]; ok {
		return found
	}
	found := map[string]string{}
	x.texts[pkg] = found
	p := x.loaded[pkg]
	if p == nil {
		return found
	}
	for _, f := range p.Syntax {
		if !slices.ContainsFunc(f.Imports, isTransport) || slices.ContainsFunc(f.Imports, isGateway) {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			text, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			if m := fullName.FindStringSubmatch(text); m != nil {
				key := inGo(m[1]) + "/" + inGo(m[2])
				if old, ok := found[key]; ok && old != text {
					text = ""
				}
				found[key] = text
			}
			return true
		})
	}
	return found
}

// isTransport: the generated code of a service imports the library that sends
// its messages.
func isTransport(i *ast.ImportSpec) bool {
	path, err := strconv.Unquote(i.Path.Value)
	return err == nil && path == Library
}

// isGateway: the generated code of an HTTP gateway writes a method in Go
// spelling: "/acme.Bank/GetB2BRate" for the method GetB2bRate. That is not the
// name on the wire.
func isGateway(i *ast.ImportSpec) bool {
	path, err := strconv.Unquote(i.Path.Value)
	return err == nil && strings.Contains(path, "/grpc-gateway/") && strings.HasSuffix(path, "/runtime")
}

// Library is the path of the package that sends the messages.
const Library = "google.golang.org/grpc"

// inGo makes the name of a .proto file and its name in Go the same:
// get_user and GetUser.
func inGo(name string) string {
	return strings.ToLower(strings.ReplaceAll(name, "_", ""))
}

// Handler is a function of the program that serves a gRPC method.
type Handler struct {
	Fn *ssa.Function
	// Name is the full name of the method.
	Name string
}

// Handlers finds the functions in the packages pkgs that serve a method. A
// server is a type of these packages that has all methods of a service, when
// the program uses it as a server (see serving). A server can have a method
// from a type that it embeds. The methods that the generated code has for a
// method without a server are none. fns are the functions of the packages.
func (x *Index) Handlers(prog *ssa.Program, pkgs map[*ssa.Package]bool, fns []*ssa.Function) []Handler {
	if x == nil {
		return nil
	}
	byMethod := map[string][]*service{}
	for _, s := range x.servers {
		byMethod[s.methods[0].Name()] = append(byMethod[s.methods[0].Name()], s)
	}
	if len(byMethod) == 0 {
		return nil
	}
	own := map[*types.Package]bool{}
	for p := range pkgs {
		if p != nil && p.Pkg != nil {
			own[p.Pkg] = true
		}
	}
	var out []Handler
	seen := map[Handler]bool{}
	serves := x.serving(own, fns)
	for _, t := range serverTypes(own, fns) {
		methods := prog.MethodSets.MethodSet(t)
		for i := range methods.Len() {
			for _, s := range byMethod[methods.At(i).Obj().Name()] {
				if !types.Implements(t, s.iface) || !serves(s, namedOf(t)) {
					continue
				}
				for _, m := range s.methods {
					h := Handler{
						Fn:   declared(prog, own, methods.Lookup(m.Pkg(), m.Name())),
						Name: x.FullName(s.pkg, s.name, m.Name()),
					}
					if h.Fn != nil && h.Name != "" && !seen[h] {
						seen[h] = true
						out = append(out, h)
					}
				}
			}
		}
	}
	slices.SortFunc(out, func(a, b Handler) int {
		return cmp.Or(cmp.Compare(a.Fn.String(), b.Fn.String()), cmp.Compare(a.Name, b.Name))
	})
	return out
}

// serverTypes are the types that can be a server: the struct types and other
// named types of the packages, and the types that a function of the packages
// uses as an interface, for the instances of generic types.
func serverTypes(own map[*types.Package]bool, fns []*ssa.Function) []types.Type {
	var out []types.Type
	seen := map[types.Type]bool{}
	add := func(n *types.Named) {
		if seen[n] || n.TypeParams().Len() > n.TypeArgs().Len() || types.IsInterface(n) {
			return
		}
		seen[n] = true
		if n.NumMethods() > 0 || embeds(n) {
			out = append(out, types.NewPointer(n))
		}
	}
	for pkg := range own {
		scope := pkg.Scope()
		for _, name := range scope.Names() {
			if tn, ok := scope.Lookup(name).(*types.TypeName); ok && !tn.IsAlias() {
				if n, ok := tn.Type().(*types.Named); ok {
					add(n)
				}
			}
		}
	}
	for _, fn := range fns {
		for _, b := range fn.Blocks {
			for _, in := range b.Instrs {
				if m, ok := in.(*ssa.MakeInterface); ok {
					if n := namedOf(m.X.Type()); n != nil {
						add(n)
					}
				}
			}
		}
	}
	return out
}

func embeds(n *types.Named) bool {
	st, ok := n.Underlying().(*types.Struct)
	if !ok {
		return false
	}
	for f := range st.Fields() {
		if f.Embedded() {
			return true
		}
	}
	return false
}

// declared is the function that the program has for the method, or nil: the
// method of an embedded interface has none, and the method of a package that
// is not in own, or that the generated code has for a method without a
// server, is not of interest.
func declared(prog *ssa.Program, own map[*types.Package]bool, sel *types.Selection) *ssa.Function {
	if sel == nil {
		return nil
	}
	m, ok := sel.Obj().(*types.Func)
	if !ok || !own[m.Pkg()] {
		return nil
	}
	recv := m.Signature().Recv().Type()
	n := namedOf(recv)
	if n == nil || types.IsInterface(n) || strings.HasPrefix(n.Obj().Name(), "Unimplemented") {
		return nil
	}
	of := prog.MethodSets.MethodSet(recv).Lookup(m.Pkg(), m.Name())
	if of == nil || len(of.Index()) != 1 {
		return nil
	}
	return prog.MethodValue(of)
}

func namedOf(t types.Type) *types.Named {
	t = types.Unalias(t)
	if p, ok := t.(*types.Pointer); ok {
		t = types.Unalias(p.Elem())
	}
	n, _ := t.(*types.Named)
	return n
}

func firstResult(m *types.Func) types.Type {
	if r := m.Signature().Results(); r.Len() > 0 {
		return types.Unalias(r.At(0).Type())
	}
	return nil
}

// clientOf is the generated client that a value of the interface type t is:
// t is its type, or an interface of the program that only this client has. A
// program often names just the methods that it uses, so that a test can have
// its own client.
func (x *Index) clientOf(t types.Type) *service {
	if n, ok := t.(*types.Named); ok && x.client[n] != nil {
		return x.client[n]
	}
	iface, ok := t.Underlying().(*types.Interface)
	if !ok || !slices.ContainsFunc(slices.Collect(iface.Methods()), takesCallOptions) {
		return nil
	}
	x.mu.Lock()
	found, known := x.narrowed[t]
	x.mu.Unlock()
	if known {
		return found
	}
	for _, s := range x.clients {
		if !types.Implements(s.named, iface) {
			continue
		}
		if found != nil {
			found = nil // two clients: the call does not say which one
			break
		}
		found = s
	}
	x.mu.Lock()
	x.narrowed[t] = found
	x.mu.Unlock()
	return found
}

// takesCallOptions: each method of a generated client ends with
// `...grpc.CallOption`.
func takesCallOptions(m *types.Func) bool {
	sig := m.Signature()
	if !sig.Variadic() {
		return false
	}
	last, ok := sig.Params().At(sig.Params().Len() - 1).Type().(*types.Slice)
	if !ok {
		return false
	}
	n, ok := types.Unalias(last.Elem()).(*types.Named)
	return ok && n.Obj().Name() == "CallOption" && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == Library
}
