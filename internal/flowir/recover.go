package flowir

import (
	"go/ast"
	"slices"
	"strings"

	"golang.org/x/tools/go/ssa"
)

// Can a function go on after a panic?
//
// The SSA form gives each function with a defer statement a Recover block: it
// returns the results as they are when a deferred call has stopped a panic. A
// panic stops only when the function that the defer statement runs calls
// recover itself. In every other function no execution comes to this block.

// canRecover reports whether a deferred call of the function can stop a panic.
// A deferred function value or interface method can when one of its known
// targets can. A function without source cannot. A function value that such a
// function gives (defer lib.Quiet()()) can, when it is not from the standard
// library: no function there gives one that stops a panic.
func (b *fb) canRecover() bool {
	if b.stops == nil {
		stops := slices.ContainsFunc(deferred(b.fn), b.stopsPanic)
		b.stops = &stops
	}
	return *b.stops
}

func (b *fb) stopsPanic(d *ssa.Defer) bool {
	if _, builtin := d.Call.Value.(*ssa.Builtin); builtin {
		return false // recover, called by the defer statement itself, stops nothing
	}
	if f := d.Call.StaticCallee(); f != nil {
		return callsRecover(f)
	}
	if maker := madeByLibrary(d.Call.Value); maker != nil && !isStandard(maker.Pkg) {
		return true
	}
	site, ok := b.sites[d]
	return ok && slices.ContainsFunc(b.info.Calls[site].Targets, func(t CallTarget) bool {
		return t.Fn != nil && callsRecover(t.Fn)
	})
}

// madeByLibrary is the function without source that gives the function value v,
// or nil.
func madeByLibrary(v ssa.Value) *ssa.Function {
	if x, ok := v.(*ssa.Extract); ok {
		v = x.Tuple
	}
	c, ok := v.(*ssa.Call)
	if !ok {
		return nil
	}
	if f := c.Call.StaticCallee(); f != nil && f.Blocks == nil && f.Pkg != nil {
		return f
	}
	return nil
}

// isStandard: the import path of a package of the standard library has no dot
// in its first element.
func isStandard(p *ssa.Package) bool {
	first, _, _ := strings.Cut(p.Pkg.Path(), "/")
	return !strings.Contains(first, ".")
}

// deferred lists the defer statements whose calls run at the end of fn: its
// own, and the ones in the body of a range loop over a function, which is a
// function of its own in the SSA form.
func deferred(fn *ssa.Function) []*ssa.Defer {
	var out []*ssa.Defer
	var walk func(f *ssa.Function)
	walk = func(f *ssa.Function) {
		for _, blk := range f.Blocks {
			for _, in := range blk.Instrs {
				if d, ok := in.(*ssa.Defer); ok && (f == fn || d.DeferStack != nil) {
					out = append(out, d)
				}
			}
		}
		for _, x := range f.AnonFuncs {
			if _, body := x.Syntax().(*ast.RangeStmt); body {
				walk(x)
			}
		}
	}
	walk(fn)
	return out
}

// callsRecover reports whether f itself calls recover, or defers it.
func callsRecover(f *ssa.Function) bool {
	if f.Blocks == nil {
		d, ok := f.Syntax().(*ast.FuncDecl)
		return ok && d.Body != nil && recoverInBody(d.Body)
	}
	for _, blk := range f.Blocks {
		for _, in := range blk.Instrs {
			c, ok := in.(ssa.CallInstruction)
			if !ok {
				continue
			}
			if bi, ok := c.Common().Value.(*ssa.Builtin); ok && bi.Name() == "recover" {
				return true
			}
			// the wrapper of a method value runs the method in its own place
			if to := c.Common().StaticCallee(); f.Synthetic != "" && to != nil && to != f && callsRecover(to) {
				return true
			}
		}
	}
	return false
}

// recoverInBody finds a call of recover in a function that is not built. The
// function literals in it are other functions.
func recoverInBody(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "recover" {
				found = true
			}
		}
		return !found
	})
	return found
}
