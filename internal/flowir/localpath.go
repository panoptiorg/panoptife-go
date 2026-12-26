package flowir

import (
	"go/constant"
	"go/token"
	"strings"

	"golang.org/x/tools/go/ssa"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// A path that cannot lead out of its folder:
//
//	name := filepath.Clean("/" + r.FormValue("name"))
//	os.Open(filepath.Join(folder, name))
//
// Clean and Join take out each ".." that leads above the root. So the result
// for a path from the root on has none, and behind another path it stays below
// that path. Alone it is any path of the machine: the facts say DERIVE_LOCAL_PATH
// only when each use puts the result behind another path, or does not open it.

// localPath gives the parts of the path that the call cleans, when the result
// cannot lead out of a folder.
func localPath(ci ssa.CallInstruction) []ssa.Value {
	c, ok := ci.(*ssa.Call)
	if !ok {
		return nil
	}
	var parts []ssa.Value
	switch args := c.Call.Args; pathFunction(c) {
	case "Clean":
		parts = args
	case "Join":
		if s, ok := args[0].(*ssa.Slice); ok {
			l, _ := literal(s)
			parts = l.values
		}
	}
	if len(parts) == 0 || !fromRoot(parts[0]) || !behindPath(c, map[ssa.Value]bool{}) {
		return nil
	}
	return parts
}

// pathFunction is the name of the function of path or path/filepath that the
// call runs, or "".
func pathFunction(c *ssa.Call) string {
	if f := c.Call.StaticCallee(); f != nil && f.Pkg != nil && f.Signature.Recv() == nil {
		if p := f.Pkg.Pkg.Path(); p == "path" || p == "path/filepath" {
			return f.Name()
		}
	}
	return ""
}

// fromRoot: the text begins with a slash.
func fromRoot(v ssa.Value) bool {
	switch v := v.(type) {
	case *ssa.Const:
		return v.Value != nil && v.Value.Kind() == constant.String && strings.HasPrefix(constant.StringVal(v.Value), "/")
	case *ssa.BinOp:
		return v.Op == token.ADD && fromRoot(v.X)
	case *ssa.Call:
		switch pathFunction(v) {
		case "Clean", "FromSlash", "ToSlash":
			return fromRoot(v.Call.Args[0])
		}
	}
	return false
}

// behindPath: each use of the path v puts it behind another path, compares it,
// or shows it in a text.
func behindPath(v ssa.Value, seen map[ssa.Value]bool) bool {
	if seen[v] {
		return true
	}
	seen[v] = true
	for _, r := range *v.Referrers() {
		ok := false
		switch r := r.(type) {
		case *ssa.DebugRef:
			ok = true
		case *ssa.BinOp:
			switch r.Op {
			case token.ADD:
				// a path that goes on after it begins with it
				ok = r.X != v || r.Y != v && behindPath(r, seen)
			default:
				ok = true
			}
		case *ssa.Slice:
			// without its slash it is a path below the current folder
			ok = isOne(r.Low)
		case *ssa.Phi:
			ok = behindPath(r, seen)
		case *ssa.Store:
			ok = r.Val == v && partOfPath(r, seen)
		case *ssa.MakeInterface:
			// a path can begin with the text that fmt.Sprintf makes
			ok = onlyFor(r, func(c *ssa.Call) bool { return makesText(c) && !isString(c.Type()) })
		case *ssa.Call:
			ok = pathStays(r, v, seen)
		}
		if !ok {
			return false
		}
	}
	return true
}

// partOfPath: the store puts the path into the list of parts of a Join. As the
// first part the new path begins with it.
func partOfPath(st *ssa.Store, seen map[ssa.Value]bool) bool {
	at, ok := st.Addr.(*ssa.IndexAddr)
	if !ok {
		return false
	}
	arr, ok := at.X.(*ssa.Alloc)
	if !ok {
		return false
	}
	for _, r := range *arr.Referrers() {
		s, ok := r.(*ssa.Slice)
		if !ok {
			continue
		}
		for _, to := range *s.Referrers() {
			if _, ok := to.(*ssa.DebugRef); ok {
				continue
			}
			c, ok := to.(*ssa.Call)
			if !ok || pathFunction(c) != "Join" || isZero(at.Index) && !behindPath(c, seen) {
				return false
			}
		}
	}
	return true
}

// pathStays: the call reads the path v, or its result is such a path again.
func pathStays(c *ssa.Call, v ssa.Value, seen map[ssa.Value]bool) bool {
	switch pathFunction(c) {
	case "Base", "Ext":
		return true
	case "Clean", "Dir", "FromSlash", "ToSlash":
		return behindPath(c, seen)
	}
	f := c.Call.StaticCallee()
	if f == nil || f.Pkg == nil || f.Pkg.Pkg.Path() != "strings" || c.Call.Args[0] != v {
		return false
	}
	switch f.Name() {
	case "HasPrefix", "HasSuffix", "Contains", "EqualFold":
		return true
	case "TrimPrefix", "TrimLeft":
		k, ok := c.Call.Args[1].(*ssa.Const)
		return ok && k.Value != nil && constant.StringVal(k.Value) == "/"
	case "TrimSuffix", "TrimRight", "ToLower", "ToUpper":
		return behindPath(c, seen)
	}
	return false
}

func isOne(v ssa.Value) bool {
	c, ok := v.(*ssa.Const)
	if !ok || c.Value == nil {
		return false
	}
	n, exact := constant.Int64Val(constant.ToInt(c.Value))
	return exact && n == 1
}

// localPathStep states the call that localPath finds: a step from each part of
// the path to the result. The call itself then moves nothing.
func (b *fb) localPathStep(c ssa.CallInstruction, parts []ssa.Value) {
	to := b.val(c.Value())
	for _, p := range parts {
		if _, ok := p.(*ssa.Const); !ok {
			b.derive(b.in(p), to, fpb.DeriveHow_DERIVE_LOCAL_PATH)
		}
	}
}
