package flowir

import (
	"go/ast"
	"go/token"
	"sort"
)

// statements are the statements of a function in the order of the source text:
// a statement comes before the ones inside it.
type statements struct {
	list []ast.Stmt
	up   []int // the statement around each one, -1 for none
}

func statementsOf(syntax ast.Node) *statements {
	s := &statements{}
	if syntax == nil {
		return s
	}
	var open []int // for each open node, the innermost statement
	ast.Inspect(syntax, func(n ast.Node) bool {
		if n == nil {
			open = open[:len(open)-1]
			return true
		}
		around := -1
		if len(open) > 0 {
			around = open[len(open)-1]
		}
		if x, ok := n.(ast.Stmt); ok {
			s.list, s.up = append(s.list, x), append(s.up, around)
			around = len(s.list) - 1
		}
		open = append(open, around)
		return true
	})
	return s
}

// at is the innermost statement at a position, nil when there is none.
func (s *statements) at(pos token.Pos) ast.Stmt {
	i := sort.Search(len(s.list), func(i int) bool { return s.list[i].Pos() > pos }) - 1
	for i >= 0 && s.list[i].End() <= pos {
		i = s.up[i]
	}
	if i < 0 {
		return nil
	}
	return s.list[i]
}

// statement is the innermost statement of the function at a position; nil when
// the function has no source.
func (b *fb) statement(pos token.Pos) ast.Stmt {
	if !pos.IsValid() {
		return nil
	}
	if b.stmts == nil {
		b.stmts = statementsOf(b.fn.Syntax())
	}
	return b.stmts.at(pos)
}
