package flowir

import (
	"go/token"

	"golang.org/x/tools/go/ssa"
)

// Who can read and write a local variable.
//
// A function literal captures a variable by its address, so the variable can
// change while the function that declares it calls something. A family is the
// variable with every function that can name it. It is complete only when each
// use of the address is a read, a write or a capture, in the function that
// declares the variable and in each function literal; any other use (the
// address is passed, stored or converted) can hand it to code that is not in
// the family.
type family struct {
	complete bool
	members  map[*ssa.Function]*member
}

// member is one function of a family.
type member struct {
	fn   *ssa.Function
	cell ssa.Value // the address here: *ssa.Alloc where the variable is declared, *ssa.FreeVar in a function literal

	// up makes this function literal with the instruction made; both are nil
	// where the variable is declared.
	up   *member
	made *ssa.MakeClosure
	// inStep: up runs the function literal only by a call or a defer statement
	// of its own, so up stands still until it ends, and no other code has it.
	inStep bool
	below  []*member // the function literals that this function makes

	writes bool // writes the variable
	// writesOpen: one of these writes can run when a function literal already
	// holds the variable.
	writesOpen bool
}

// familyOf is the family of the variable that cell is the address of, nil
// when the declaration is not known.
func (p *Package) familyOf(cell ssa.Value) *family {
	al := p.declared(cell)
	if al == nil {
		return nil
	}
	f, ok := p.families[al]
	if !ok {
		f = &family{complete: true, members: map[*ssa.Function]*member{}}
		f.add(al.Parent(), al, nil, nil)
		if p.families == nil {
			p.families = map[*ssa.Alloc]*family{}
		}
		p.families[al] = f
	}
	return f
}

// declared follows a captured address to the declaration of the variable.
func (p *Package) declared(v ssa.Value) *ssa.Alloc {
	for {
		switch x := v.(type) {
		case *ssa.Alloc:
			return x
		case *ssa.FreeVar:
			mc := p.maker(x.Parent())
			if mc == nil {
				return nil
			}
			v = nil
			for i, fv := range x.Parent().FreeVars {
				if fv == x {
					v = mc.Bindings[i]
				}
			}
		default:
			return nil
		}
	}
}

// maker is the instruction that makes the function literal fn.
func (p *Package) maker(fn *ssa.Function) *ssa.MakeClosure {
	up := fn.Parent()
	if up == nil {
		return nil
	}
	made, ok := p.makers[up]
	if !ok {
		made = map[*ssa.Function]*ssa.MakeClosure{}
		for _, blk := range up.Blocks {
			for _, in := range blk.Instrs {
				if mc, ok := in.(*ssa.MakeClosure); ok {
					made[mc.Fn.(*ssa.Function)] = mc
				}
			}
		}
		if p.makers == nil {
			p.makers = map[*ssa.Function]map[*ssa.Function]*ssa.MakeClosure{}
		}
		p.makers[up] = made
	}
	return made[fn]
}

func (f *family) add(fn *ssa.Function, cell ssa.Value, up *member, made *ssa.MakeClosure) {
	refs := cell.Referrers()
	if refs == nil || f.members[fn] != nil {
		f.complete = false
		return
	}
	m := &member{fn: fn, cell: cell, up: up, made: made, inStep: made != nil && runInStep(made)}
	f.members[fn] = m
	if up != nil {
		up.below = append(up.below, m)
	}
	for _, r := range *refs {
		switch x := r.(type) {
		case *ssa.DebugRef:
		case *ssa.UnOp:
			f.complete = f.complete && x.Op == token.MUL
		case *ssa.Store:
			f.complete = f.complete && x.Addr == cell && x.Val != cell
			m.writes = true
		case *ssa.MakeClosure:
			lit := x.Fn.(*ssa.Function)
			if lit.Parent() != fn || lit.Blocks == nil {
				f.complete = false // a method value: the wrapper passes the address on
				return
			}
			for i, bound := range x.Bindings {
				if bound == cell {
					f.add(lit, lit.FreeVars[i], m, x)
				}
			}
		default:
			f.complete = false
		}
		if !f.complete {
			return
		}
	}
	m.writesOpen = m.writes && (up != nil || writeAfterCapture(cell.(*ssa.Alloc), m.below))
}

// runInStep reports whether the function that makes the function literal mc
// is the only one that has it, and runs it only by a call or a defer
// statement.
func runInStep(mc *ssa.MakeClosure) bool {
	for _, r := range *mc.Referrers() {
		var cc *ssa.CallCommon
		switch x := r.(type) {
		case *ssa.DebugRef:
			continue
		case *ssa.Call:
			cc = x.Common()
		case *ssa.Defer:
			if x.DeferStack != nil {
				return false // runs when another function ends
			}
			cc = x.Common()
		default:
			return false
		}
		if cc.Value != ssa.Value(mc) {
			return false
		}
		for _, a := range cc.Args {
			if a == ssa.Value(mc) {
				return false
			}
		}
	}
	return true
}

// writeAfterCapture reports whether a write of al can run after one of the
// function literals in lits took its address. A path that comes to the
// declaration again has a new variable.
func writeAfterCapture(al *ssa.Alloc, lits []*member) bool {
	seen := map[*ssa.BasicBlock]bool{}
	var walk func(in []ssa.Instruction, blk *ssa.BasicBlock) bool
	walk = func(rest []ssa.Instruction, blk *ssa.BasicBlock) bool {
		for _, in := range rest {
			if in == ssa.Instruction(al) {
				return false
			}
			if st, ok := in.(*ssa.Store); ok && st.Addr == ssa.Value(al) {
				return true
			}
		}
		for _, s := range blk.Succs {
			if !seen[s] {
				seen[s] = true
				if walk(s.Instrs, s) {
					return true
				}
			}
		}
		return false
	}
	for _, m := range lits {
		blk := m.made.Block()
		for i, in := range blk.Instrs {
			if in == ssa.Instruction(m.made) && walk(blk.Instrs[i+1:], blk) {
				return true
			}
		}
	}
	return false
}

// isBelow reports whether m is a function literal in the body of other, at
// any depth.
func (m *member) isBelow(other *member) bool {
	for x := m.up; x != nil; x = x.up {
		if x == other {
			return true
		}
	}
	return false
}

// writesBelow reports whether a run of the function literal m, or of one that
// it makes, writes the variable; and whether such a run can happen at another
// time than the calls of m that the function above makes.
func (m *member) writesBelow() (writes, anyTime bool) {
	writes = m.writes
	for _, lit := range m.below {
		w, a := lit.writesBelow()
		writes, anyTime = writes || w, anyTime || a
	}
	return writes, anyTime || writes && !m.inStep
}

// writtenOutside reports whether the variable can be written while m runs, by
// a function that m does not call or defer as its own function literal: by a
// function above m, by another function literal, or by a second run of m.
func (f *family) writtenOutside(m *member) bool {
	// the functions above m stand still while m runs, and m runs once at a time
	still := func(x *member) bool {
		for ; x.up != nil; x = x.up {
			if !x.inStep {
				return false
			}
		}
		return true
	}
	alone := still(m)
	for _, w := range f.members {
		if !w.writesOpen {
			continue
		}
		if !alone || w != m && !w.isBelow(m) && !m.isBelow(w) && !still(w) {
			return true
		}
	}
	return false
}
