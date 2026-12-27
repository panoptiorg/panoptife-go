package hash

import (
	"bytes"

	"golang.org/x/tools/go/ssa"
)

// FuncLess orders functions by the FQN, then the rest of the iid (package
// path, signature), then the source position, then the ssa name, then the
// printed body. Two functions can share an FQN (the bound-method wrappers of
// one method; generic instances whose type arguments are type parameters of
// the same name), and the input of a sort often comes from a map, so a sort
// by FQN alone leaves their order, and the one that the first entry per iid
// keeps, to chance. Functions that tie on the whole key have the same
// printed body, but can still differ: each method value of an interface
// method has its own bound wrapper, with its own dispatch targets. A user of
// the order treats such a tie group as one function.
//
// For a generic instance (or a function nested in one) the signature is
// SignatureString and the ssa name is left out: its signature object and
// its name come from whichever caller made the instance first, and the
// packages are built in parallel.
func FuncLess(a, b *ssa.Function) bool {
	if x, y := FQN(a), FQN(b); x != y {
		return x < y
	}
	if x, y := PackagePath(a), PackagePath(b); x != y {
		return x < y
	}
	ca, cb := canonical(a), canonical(b)
	if ca != cb {
		return !ca
	}
	if ca {
		if x, y := SignatureString(a.Signature), SignatureString(b.Signature); x != y {
			return x < y
		}
	} else if x, y := a.Signature.String(), b.Signature.String(); x != y {
		return x < y
	}
	if x, y := position(a), position(b); x != y {
		return x < y
	}
	if !ca {
		if x, y := a.String(), b.String(); x != y {
			return x < y
		}
	}
	return bodyText(a) < bodyText(b)
}

// position is the source position of fn as file:line:column ("" when it has
// none). Raw token.Pos values depend on the order in which files were
// parsed, so they are not compared.
func position(fn *ssa.Function) string {
	if fn.Prog == nil || !fn.Pos().IsValid() {
		return ""
	}
	return fn.Prog.Fset.Position(fn.Pos()).String()
}

// bodyText is the printed ssa form of fn (only its signature when it has no
// body).
func bodyText(fn *ssa.Function) string {
	var buf bytes.Buffer
	ssa.WriteFunction(&buf, fn)
	return buf.String()
}
