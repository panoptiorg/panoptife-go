package loader

import (
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/packages"
)

// printfFunc says how a printf-like function takes its format and arguments:
// the index of the format parameter and of the argument list (receiver not
// counted), and whether the argument list is the variadic last parameter.
type printfFunc struct {
	format, args int
	variadic     bool
}

// printfSeeds are the standard functions that format their variadic
// arguments with a format string: the package path, the receiver type name
// (empty for a function), the name, and the index of the format parameter.
var printfSeeds = []struct {
	pkg, recv, name string
	format          int
}{
	{"fmt", "", "Printf", 0}, {"fmt", "", "Sprintf", 0}, {"fmt", "", "Errorf", 0},
	{"fmt", "", "Fprintf", 1}, {"fmt", "", "Appendf", 1},
	{"log", "", "Printf", 0}, {"log", "", "Fatalf", 0}, {"log", "", "Panicf", 0},
	{"log", "Logger", "Printf", 0}, {"log", "Logger", "Fatalf", 0}, {"log", "Logger", "Panicf", 0},
}

// printfFormats gives the printf-like functions whose argument list is the
// variadic last parameter, each with the index of its format parameter
// (receiver not counted): the calls where the compiler builds the argument
// list at the call site.
func printfFormats(pkgs []*packages.Package) map[*types.Func]int {
	out := map[*types.Func]int{}
	for f, pf := range printfFuncs(pkgs) {
		if pf.variadic {
			out[f] = pf.format
		}
	}
	return out
}

// printfFuncs finds the printf-like functions of the loaded program: the
// standard ones above, and every function or method in a loaded package with
// a string parameter f and a parameter a that is a slice of an interface type,
// such that, when f is not empty:
//
//   - every use of a passes it on to a printf-like function as its argument
//     list, with f as its format (`fmt.Sprintf(f, a...)`, `helper(f, a)`), or
//     is len(a), or compares a with nil;
//   - f and a are never assigned (also by a range clause) and their address
//     is never taken;
//   - at least one such call is made.
//
// "When f is not empty": the statements after a top-level `if f != "" {...}`
// whose block ends in a return are not read, unless the body has a goto. A format with a verb is never
// empty, so at a call site where a verb applies f is not empty.
// The search repeats until no function is added, so a wrapper of a wrapper is
// found too.
//
// It reads syntax and type information only; it builds nothing.
func printfFuncs(pkgs []*packages.Package) map[*types.Func]printfFunc {
	out := map[*types.Func]printfFunc{}
	type cand struct {
		obj  *types.Func
		body *ast.BlockStmt
		info *types.Info
		pf   printfFunc
	}
	var cands []cand
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		if p.Types != nil {
			for _, s := range printfSeeds {
				if p.Types.Path() == s.pkg {
					if f := lookupFunc(p.Types, s.recv, s.name); f != nil {
						n := f.Type().(*types.Signature).Params().Len()
						out[f] = printfFunc{format: s.format, args: n - 1, variadic: true}
					}
				}
			}
		}
		if p.TypesInfo == nil {
			return
		}
		for _, file := range p.Syntax {
			for _, d := range file.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok || fd.Body == nil {
					continue
				}
				obj, ok := p.TypesInfo.Defs[fd.Name].(*types.Func)
				if !ok {
					continue
				}
				sig := obj.Type().(*types.Signature)
				ps := sig.Params()
				for ai := 0; ai < ps.Len(); ai++ {
					if !isIfaceSlice(ps.At(ai)) {
						continue
					}
					for fi := 0; fi < ps.Len(); fi++ {
						if isStringParam(ps.At(fi)) {
							pf := printfFunc{format: fi, args: ai, variadic: sig.Variadic() && ai == ps.Len()-1}
							cands = append(cands, cand{obj, fd.Body, p.TypesInfo, pf})
						}
					}
				}
			}
		}
	})
	for changed := true; changed; {
		changed = false
		for _, c := range cands {
			if _, done := out[c.obj]; done {
				continue
			}
			ps := c.obj.Type().(*types.Signature).Params()
			if onlyForwards(c.body, c.info, ps.At(c.pf.format), ps.At(c.pf.args), out) {
				out[c.obj] = c.pf
				changed = true
			}
		}
	}
	return out
}

// onlyForwards checks body against the conditions of printfFuncs.
func onlyForwards(body *ast.BlockStmt, info *types.Info, format, args types.Object, known map[*types.Func]printfFunc) bool {
	stmts := body.List
	if !hasGoto(body) { // a goto can leave the block for the statements after it
		for i, s := range stmts {
			if formatNonEmptyReturn(s, info, format) {
				stmts = stmts[:i+1]
				break
			}
		}
	}
	allowed := map[*ast.Ident]bool{} // the uses of args that the conditions allow
	forwards := 0
	bad := false
	for _, s := range stmts {
		ast.Inspect(s, func(n ast.Node) bool {
			switch e := n.(type) {
			case *ast.CallExpr:
				if id := lenOf(e, info); id != nil && info.Uses[id] == args {
					allowed[id] = true
					return true
				}
				g := calleeFunc(e, info)
				if g == nil {
					return true
				}
				pf, ok := known[g.Origin()]
				if !ok || pf.format >= len(e.Args) || pf.args >= len(e.Args) || isMethodExpr(e, info) {
					return true
				}
				if pf.variadic != e.Ellipsis.IsValid() || pf.variadic && pf.args != len(e.Args)-1 {
					return true
				}
				if usesObj(e.Args[pf.format], info, format) && usesObj(e.Args[pf.args], info, args) {
					allowed[ast.Unparen(e.Args[pf.args]).(*ast.Ident)] = true
					forwards++
				}
			case *ast.BinaryExpr:
				if (e.Op == token.EQL || e.Op == token.NEQ) && isNil(e.X, e.Y, info) {
					for _, x := range []ast.Expr{e.X, e.Y} {
						if id, ok := ast.Unparen(x).(*ast.Ident); ok && info.Uses[id] == args {
							allowed[id] = true
						}
					}
				}
			case *ast.AssignStmt:
				for _, l := range e.Lhs {
					if usesObj(l, info, format) || usesObj(l, info, args) {
						bad = true
					}
				}
			case *ast.RangeStmt:
				if e.Tok == token.ASSIGN {
					for _, x := range []ast.Expr{e.Key, e.Value} {
						if x != nil && (usesObj(x, info, format) || usesObj(x, info, args)) {
							bad = true
						}
					}
				}
			case *ast.UnaryExpr:
				if e.Op == token.AND && (usesObj(e.X, info, format) || usesObj(e.X, info, args)) {
					bad = true
				}
			}
			return true
		})
	}
	if bad || forwards == 0 {
		return false
	}
	for _, s := range stmts {
		ast.Inspect(s, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && info.Uses[id] == args && !allowed[id] {
				bad = true
			}
			return !bad
		})
	}
	return !bad
}

// formatNonEmptyReturn reports whether s is `if f != "" { ...; return ... }`
// with no init statement and no else.
func formatNonEmptyReturn(s ast.Stmt, info *types.Info, format types.Object) bool {
	is, ok := s.(*ast.IfStmt)
	if !ok || is.Init != nil || is.Else != nil || len(is.Body.List) == 0 {
		return false
	}
	if _, ret := is.Body.List[len(is.Body.List)-1].(*ast.ReturnStmt); !ret {
		return false
	}
	be, ok := ast.Unparen(is.Cond).(*ast.BinaryExpr)
	if !ok || be.Op != token.NEQ {
		return false
	}
	empty := func(e ast.Expr) bool {
		tv, ok := info.Types[e]
		return ok && tv.Value != nil && tv.Value.ExactString() == `""`
	}
	return usesObj(be.X, info, format) && empty(be.Y) || usesObj(be.Y, info, format) && empty(be.X)
}

// lenOf gives x of a call len(x) of the builtin, x an identifier.
func lenOf(call *ast.CallExpr, info *types.Info) *ast.Ident {
	fn, ok := ast.Unparen(call.Fun).(*ast.Ident)
	if !ok || len(call.Args) != 1 {
		return nil
	}
	if b, ok := info.Uses[fn].(*types.Builtin); !ok || b.Name() != "len" {
		return nil
	}
	id, _ := ast.Unparen(call.Args[0]).(*ast.Ident)
	return id
}

func isNil(x, y ast.Expr, info *types.Info) bool {
	for _, e := range []ast.Expr{x, y} {
		if tv, ok := info.Types[e]; ok && tv.IsNil() {
			return true
		}
	}
	return false
}

// isMethodExpr reports whether call calls a method expression (T.m or (*T).m),
// whose arguments start with the receiver.
func isMethodExpr(call *ast.CallExpr, info *types.Info) bool {
	sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok {
		return false
	}
	s, ok := info.Selections[sel]
	return ok && s.Kind() == types.MethodExpr
}

func calleeFunc(call *ast.CallExpr, info *types.Info) *types.Func {
	var id *ast.Ident
	switch f := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		id = f
	case *ast.SelectorExpr:
		id = f.Sel
	case *ast.IndexExpr:
		return calleeFunc(&ast.CallExpr{Fun: f.X}, info)
	case *ast.IndexListExpr:
		return calleeFunc(&ast.CallExpr{Fun: f.X}, info)
	default:
		return nil
	}
	fn, _ := info.Uses[id].(*types.Func)
	return fn
}

func usesObj(e ast.Expr, info *types.Info, obj types.Object) bool {
	id, ok := ast.Unparen(e).(*ast.Ident)
	return ok && info.Uses[id] == obj
}

func lookupFunc(pkg *types.Package, recv, name string) *types.Func {
	if recv == "" {
		f, _ := pkg.Scope().Lookup(name).(*types.Func)
		return f
	}
	tn, ok := pkg.Scope().Lookup(recv).(*types.TypeName)
	if !ok {
		return nil
	}
	obj, _, _ := types.LookupFieldOrMethod(types.NewPointer(tn.Type()), true, pkg, name)
	f, _ := obj.(*types.Func)
	return f
}

func isStringParam(v *types.Var) bool {
	b, ok := v.Type().Underlying().(*types.Basic)
	return ok && b.Kind() == types.String
}

func isIfaceSlice(v *types.Var) bool {
	s, ok := v.Type().(*types.Slice)
	if !ok {
		return false
	}
	_, ok = s.Elem().Underlying().(*types.Interface)
	return ok
}

// hasGoto reports whether body has a goto statement.
func hasGoto(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if b, ok := n.(*ast.BranchStmt); ok && b.Tok == token.GOTO {
			found = true
		}
		return !found
	})
	return found
}
