package graphql

import (
	"fmt"
	"go/token"
	"go/types"
	"sort"
	"strings"

	"golang.org/x/tools/go/ssa"
)

// Closed parts of resolver arguments.
//
// The gqlgen source model says that a resolver argument is the request input
// decoded by the generated unmarshalers of the exec package. Under that model
// a part of the argument whose type T is a gqlgen enum can only hold one of
// T's constants or the zero value, when:
//
//   - T's IsValid returns true only where the value equals a constant;
//   - T's UnmarshalGQL sets the value once and returns a nil error only where
//     IsValid of the set value is true (or where it set nothing);
//   - each generated unmarshaler on the way, on a return with a nil error,
//     returns a value whose part comes from a zero value or from such a
//     decoder whose error was tested nil on that path.
//
// The gqlgen library facts used: graphql.ErrorOnPath(ctx, err) is nil only
// when err is nil; graphql.ProcessArgField returns the zero value with a nil
// error or the results of the decoder it is given. A value of T made in any
// other way (json.Unmarshal, a database scan, a conversion) is not a resolver
// argument and gets nothing from this.

// ClosedPath is a leaf part of a resolver argument: argument Param (as in
// Field.ArgParamIdx), reached by Steps from the argument value.
type ClosedPath struct {
	Param uint32
	Steps []PathStep
	// Leaf is the enum type at the end of the path; Key spells the path
	// (".i" field i, "[]" element, "*" deref) and Proof says what was
	// checked, for the audit report.
	Leaf  types.Type
	Key   string
	Proof string
}

// PathStep is one step: field Field of struct type Owner, a slice or array
// element, or the value behind a pointer to a value that is not a struct.
type PathStep struct {
	Owner types.Type
	Field int
	Elem  bool
	Deref bool
}

const gqlgenGraphql = "github.com/99designs/gqlgen/graphql"

// ClosedArgs gives the closed leaf parts of the arguments of resolver field f.
func ClosedArgs(prog *ssa.Program, f Field) []ClosedPath {
	if f.Exec == nil || f.ResolverFn == nil {
		return nil
	}
	c := &closedCheck{prog: prog, enums: map[types.Type]enumProof{}, fns: map[*ssa.Function]pathSet{}}
	argsFn := c.execMethod(f.Exec, "field_"+strings.Replace(f.TypeField, ".", "_", 1)+"_args")
	if argsFn == nil {
		return nil
	}
	params := f.ResolverFn.Signature.Params()
	var out []ClosedPath
	for _, a := range f.Args {
		if int(a.ParamIdx) >= params.Len() {
			continue
		}
		pt := params.At(int(a.ParamIdx)).Type()
		dec := c.argDecoder(argsFn, a.Name)
		if dec == nil {
			continue
		}
		rt := dec.Signature.Results().At(0).Type()
		if !types.Identical(rt, pt) {
			continue
		}
		set := c.fnPaths(dec)
		for _, l := range c.leaves(pt) {
			if set.has(l.key) {
				proof := fmt.Sprintf("args %s; decoder %s; %s", argsFn.Name(), dec.Name(), c.enums[l.leaf].text)
				out = append(out, ClosedPath{Param: a.ParamIdx, Steps: l.steps, Leaf: l.leaf, Key: l.key, Proof: proof})
			}
		}
	}
	return out
}

type closedCheck struct {
	prog  *ssa.Program
	enums map[types.Type]enumProof
	fns   map[*ssa.Function]pathSet
}

type enumProof struct {
	ok   bool
	text string
}

// pathSet is a set of leaf path keys; all means every leaf of the type.
type pathSet struct {
	all  bool
	keys map[string]bool
}

var (
	noPaths  = pathSet{keys: map[string]bool{}}
	allPaths = pathSet{all: true}
)

func (s pathSet) has(k string) bool { return s.all || s.keys[k] }

func (s pathSet) and(o pathSet) pathSet {
	switch {
	case s.all:
		return o
	case o.all:
		return s
	}
	out := pathSet{keys: map[string]bool{}}
	for k := range s.keys {
		if o.keys[k] {
			out.keys[k] = true
		}
	}
	return out
}

// under puts the paths of s under prefix p, for a value of type t (all is
// spelled out as the leaves of t).
func (c *closedCheck) under(p string, t types.Type, s pathSet) pathSet {
	out := pathSet{keys: map[string]bool{}}
	if s.all {
		for _, l := range c.leaves(t) {
			out.keys[p+l.key] = true
		}
		return out
	}
	for k := range s.keys {
		out.keys[p+k] = true
	}
	return out
}

func (s pathSet) or(o pathSet) pathSet {
	if s.all || o.all {
		return allPaths
	}
	out := pathSet{keys: map[string]bool{}}
	for k := range s.keys {
		out.keys[k] = true
	}
	for k := range o.keys {
		out.keys[k] = true
	}
	return out
}

type leaf struct {
	key   string
	steps []PathStep
	leaf  types.Type
}

// leaves lists the parts of a value of type t whose type is a checked enum:
// through struct fields, slice and array elements, and pointers, up to a
// fixed depth and without entering a type twice on one path.
func (c *closedCheck) leaves(t types.Type) []leaf {
	var out []leaf
	var walk func(t types.Type, key string, steps []PathStep, depth int, on map[types.Type]bool)
	walk = func(t types.Type, key string, steps []PathStep, depth int, on map[types.Type]bool) {
		if depth > 8 || on[t] {
			return
		}
		if c.enum(t).ok {
			out = append(out, leaf{key: key, steps: append([]PathStep(nil), steps...), leaf: t})
			return
		}
		on[t] = true
		defer delete(on, t)
		switch u := t.Underlying().(type) {
		case *types.Pointer:
			if _, isStruct := u.Elem().Underlying().(*types.Struct); isStruct {
				walk(u.Elem(), key, steps, depth+1, on)
			} else {
				walk(u.Elem(), key+"*", append(steps, PathStep{Deref: true}), depth+1, on)
			}
		case *types.Slice:
			walk(u.Elem(), key+"[]", append(steps, PathStep{Elem: true}), depth+1, on)
		case *types.Array:
			walk(u.Elem(), key+"[]", append(steps, PathStep{Elem: true}), depth+1, on)
		case *types.Struct:
			for i := 0; i < u.NumFields(); i++ {
				walk(u.Field(i).Type(), fmt.Sprintf("%s.%d", key, i), append(steps, PathStep{Owner: t, Field: i}), depth+1, on)
			}
		}
	}
	walk(t, "", nil, 0, map[types.Type]bool{})
	sort.Slice(out, func(i, j int) bool { return out[i].key < out[j].key })
	return out
}

// enum checks T's IsValid and UnmarshalGQL.
func (c *closedCheck) enum(t types.Type) enumProof {
	if p, ok := c.enums[t]; ok {
		return p
	}
	c.enums[t] = enumProof{} // a type is not its own part
	p := enumProof{}
	named, ok := types.Unalias(t).(*types.Named)
	if ok && named.TypeArgs().Len() == 0 {
		if _, basic := named.Underlying().(*types.Basic); basic {
			isValid := c.method(named, "IsValid")
			unmarshal := c.method(types.NewPointer(named), "UnmarshalGQL")
			if isValid != nil && unmarshal != nil && validTest(isValid) && setsChecked(unmarshal, isValid) {
				p = enumProof{ok: true, text: fmt.Sprintf("enum %s: IsValid %s, UnmarshalGQL %s",
					named.Obj().Name(), c.pos(isValid), c.pos(unmarshal))}
			}
		}
	}
	c.enums[t] = p
	return p
}

func (c *closedCheck) pos(fn *ssa.Function) string {
	p := c.prog.Fset.Position(fn.Pos())
	return fmt.Sprintf("%s:%d", p.Filename, p.Line)
}

// method is the SSA function of method name of type t, with a body.
func (c *closedCheck) method(t types.Type, name string) *ssa.Function {
	sel := c.prog.MethodSets.MethodSet(t).Lookup(nil, name)
	if sel == nil {
		base := types.Unalias(t)
		if p, ok := base.(*types.Pointer); ok {
			base = types.Unalias(p.Elem())
		}
		if n, ok := base.(*types.Named); ok {
			sel = c.prog.MethodSets.MethodSet(t).Lookup(n.Obj().Pkg(), name)
		}
	}
	if sel == nil {
		return nil
	}
	fn := c.prog.MethodValue(sel)
	if fn == nil || fn.Blocks == nil || fn.Synthetic != "" {
		return nil
	}
	return fn
}

// execMethod is the method name of *executionContext in the exec package.
func (c *closedCheck) execMethod(exec *ssa.Package, name string) *ssa.Function {
	tn, ok := exec.Pkg.Scope().Lookup("executionContext").(*types.TypeName)
	if !ok {
		return nil
	}
	return c.method(types.NewPointer(tn.Type()), name)
}

// validTest: fn(e T) bool returns true only on paths where e equals a
// constant, and does nothing else: tests of e against constants, jumps, and
// returns of constant booleans.
func validTest(fn *ssa.Function) bool {
	if len(fn.Params) != 1 || fn.Signature.Results().Len() != 1 {
		return false
	}
	e := fn.Params[0]
	equal := map[*ssa.BasicBlock]bool{} // on every path into the block, e equals a constant
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			switch x := in.(type) {
			case *ssa.BinOp:
				if x.Op != token.EQL && x.Op != token.NEQ || !isConstOf(x, e) {
					return false
				}
			case *ssa.If:
				if _, ok := x.Cond.(*ssa.BinOp); !ok {
					return false
				}
			case *ssa.Return:
				k, ok := x.Results[0].(*ssa.Const)
				if !ok || k.Value == nil {
					return false
				}
			case *ssa.Jump, *ssa.DebugRef:
			default:
				return false
			}
		}
	}
	// forward: a block is "equal" when every edge into it says so
	for changed, first := true, true; changed; first = false {
		changed = false
		for _, b := range fn.Blocks {
			if b.Index == 0 {
				continue
			}
			eq := len(b.Preds) > 0
			for _, pr := range b.Preds {
				if !edgeEqual(pr, b, equal) {
					eq = false
				}
			}
			if eq != equal[b] || first {
				if eq != equal[b] {
					changed = true
				}
				equal[b] = eq
			}
		}
	}
	for _, b := range fn.Blocks {
		r, ok := b.Instrs[len(b.Instrs)-1].(*ssa.Return)
		if !ok {
			continue
		}
		if k := r.Results[0].(*ssa.Const); k.Value.ExactString() == "true" && !equal[b] {
			return false
		}
	}
	return true
}

func isConstOf(x *ssa.BinOp, e ssa.Value) bool {
	_, kx := x.X.(*ssa.Const)
	_, ky := x.Y.(*ssa.Const)
	return x.X == e && ky || x.Y == e && kx
}

// edgeEqual: the edge pr -> b says e equals a constant, or pr is equal.
func edgeEqual(pr, b *ssa.BasicBlock, equal map[*ssa.BasicBlock]bool) bool {
	if equal[pr] {
		return true
	}
	iff, ok := pr.Instrs[len(pr.Instrs)-1].(*ssa.If)
	if !ok || pr.Succs[0] == pr.Succs[1] {
		return false
	}
	op := iff.Cond.(*ssa.BinOp)
	return op.Op == token.EQL && pr.Succs[0] == b || op.Op == token.NEQ && pr.Succs[1] == b
}

// setsChecked: fn(e *T, v) error stores *e at most once, uses e only to load
// it, store it and call isValid on the loaded value, and returns a nil error
// only where the store did not happen or where isValid of a value loaded
// after the store was true.
func setsChecked(fn *ssa.Function, isValid *ssa.Function) bool {
	if len(fn.Params) != 2 || fn.Signature.Results().Len() != 1 {
		return false
	}
	e := fn.Params[0]
	var store *ssa.Store
	var loads []*ssa.UnOp
	for _, r := range *e.Referrers() {
		switch x := r.(type) {
		case *ssa.Store:
			if x.Addr != e || x.Val == e || store != nil {
				return false
			}
			store = x
		case *ssa.UnOp:
			if x.Op != token.MUL {
				return false
			}
			loads = append(loads, x)
		case *ssa.DebugRef:
		default:
			return false
		}
	}
	// the true edges of isValid on a value loaded after the store
	var okEdges []*ssa.BasicBlock
	for _, l := range loads {
		for _, r := range *l.Referrers() {
			call, ok := r.(*ssa.Call)
			if !ok {
				continue
			}
			if call.Call.StaticCallee() != isValid || store == nil || !after(store, l) {
				continue
			}
			for _, cr := range *call.Referrers() {
				if iff, ok := cr.(*ssa.If); ok && iff.Block().Succs[0] != iff.Block().Succs[1] {
					okEdges = append(okEdges, iff.Block().Succs[0])
				}
				if not, ok := cr.(*ssa.UnOp); ok && not.Op == token.NOT {
					for _, nr := range *not.Referrers() {
						if iff, ok := nr.(*ssa.If); ok && iff.Block().Succs[0] != iff.Block().Succs[1] {
							okEdges = append(okEdges, iff.Block().Succs[1])
						}
					}
				}
			}
		}
	}
	for _, b := range fn.Blocks {
		r, ok := b.Instrs[len(b.Instrs)-1].(*ssa.Return)
		if !ok {
			continue
		}
		if k, isConst := r.Results[0].(*ssa.Const); !isConst || !k.IsNil() {
			continue // an error that is not the nil constant
		}
		if store == nil || !reachableAfter(store, b) {
			continue // nothing set on the way here
		}
		covered := false
		for _, s := range okEdges {
			if len(s.Preds) == 1 && s.Dominates(b) {
				covered = true
			}
		}
		if !covered {
			return false
		}
	}
	return true
}

// after: instruction b runs after a on every path (a's block dominates b's,
// and in one block a comes first).
func after(a, b ssa.Instruction) bool {
	if a.Block() != b.Block() {
		return a.Block().Dominates(b.Block())
	}
	for _, in := range a.Block().Instrs {
		if in == a {
			return true
		}
		if in == b {
			return false
		}
	}
	return false
}

// reachableAfter: block b can run after instruction a.
func reachableAfter(a ssa.Instruction, b *ssa.BasicBlock) bool {
	seen := map[*ssa.BasicBlock]bool{}
	work := []*ssa.BasicBlock{a.Block()}
	start := true
	for len(work) > 0 {
		x := work[len(work)-1]
		work = work[:len(work)-1]
		if x == b && !start {
			return true
		}
		if x == b && start {
			return true // the rest of a's own block
		}
		start = false
		for _, s := range x.Succs {
			if !seen[s] {
				seen[s] = true
				work = append(work, s)
			}
		}
	}
	return false
}

// argDecoder finds, in the generated args function, the decoder of argument
// name: args["name"] = arg, set once, where arg is the value of
// graphql.ProcessArgField(ctx, rawArgs, "name", ec.<decoder>) or of a direct
// call of the decoder, tested nil before the store.
func (c *closedCheck) argDecoder(argsFn *ssa.Function, name string) *ssa.Function {
	var found *ssa.Function
	n := 0
	for _, b := range argsFn.Blocks {
		for _, in := range b.Instrs {
			mu, ok := in.(*ssa.MapUpdate)
			if !ok {
				continue
			}
			k, ok := mu.Key.(*ssa.Const)
			if !ok || k.Value == nil {
				return nil // a computed key could be any argument
			}
			if k.Value.ExactString() != fmt.Sprintf("%q", name) {
				continue
			}
			n++
			mi, ok := mu.Value.(*ssa.MakeInterface)
			if !ok {
				return nil
			}
			call, ok := resultOf(mi.X)
			if !ok || !testedBefore(call, mu) {
				return nil
			}
			found = c.decoderOf(call)
		}
	}
	if n != 1 {
		return nil
	}
	return found
}

// resultOf: v is result 0 of a call returning (value, error).
func resultOf(v ssa.Value) (*ssa.Call, bool) {
	ex, ok := v.(*ssa.Extract)
	if !ok || ex.Index != 0 {
		return nil, false
	}
	call, ok := ex.Tuple.(*ssa.Call)
	return call, ok
}

// decoderOf is the generated decoder that call runs: its static callee, or
// the decoder given to graphql.ProcessArgField.
func (c *closedCheck) decoderOf(call *ssa.Call) *ssa.Function {
	fn := call.Call.StaticCallee()
	if fn == nil {
		return nil
	}
	if o := fn.Origin(); o != nil && o.Pkg != nil && o.Pkg.Pkg.Path() == gqlgenGraphql && o.Name() == "ProcessArgField" {
		if len(call.Call.Args) != 4 {
			return nil
		}
		mc, ok := call.Call.Args[3].(*ssa.MakeClosure)
		if !ok {
			return nil
		}
		bound, ok := mc.Fn.(*ssa.Function)
		if !ok || bound.Object() == nil {
			return nil
		}
		m, ok := bound.Object().(*types.Func)
		if !ok {
			return nil
		}
		return c.prog.FuncValue(m)
	}
	if fn.Synthetic != "" || fn.Blocks == nil {
		return nil
	}
	return fn
}

// errOf is the error result of call: result 1 of a pair, or the call itself.
func errOf(call *ssa.Call) ssa.Value {
	if call.Call.Signature().Results().Len() == 1 {
		return call
	}
	for _, r := range *call.Referrers() {
		if ex, ok := r.(*ssa.Extract); ok && ex.Index == 1 {
			return ex
		}
	}
	return nil
}

// testedBefore: in runs only where the error of call was tested nil.
func testedBefore(call *ssa.Call, in ssa.Instruction) bool {
	e := errOf(call)
	if e == nil {
		return false
	}
	for _, s := range nilEdges(e) {
		if s.Dominates(in.Block()) {
			return true
		}
	}
	return false
}

// nilEdges are the blocks entered only by the edge where e == nil.
func nilEdges(e ssa.Value) []*ssa.BasicBlock {
	var out []*ssa.BasicBlock
	for _, r := range *e.Referrers() {
		op, ok := r.(*ssa.BinOp)
		if !ok || (op.Op != token.EQL && op.Op != token.NEQ) || !nilOperand(op, e) {
			continue
		}
		for _, rr := range *op.Referrers() {
			iff, ok := rr.(*ssa.If)
			if !ok {
				continue
			}
			b := iff.Block()
			s := b.Succs[1]
			if op.Op == token.EQL {
				s = b.Succs[0]
			}
			if b.Succs[0] != b.Succs[1] && len(s.Preds) == 1 {
				out = append(out, s)
			}
		}
	}
	return out
}

// errEdges are the blocks entered only by the edge where e != nil.
func errEdges(e ssa.Value) []*ssa.BasicBlock {
	var out []*ssa.BasicBlock
	for _, r := range *e.Referrers() {
		op, ok := r.(*ssa.BinOp)
		if !ok || (op.Op != token.EQL && op.Op != token.NEQ) || !nilOperand(op, e) {
			continue
		}
		for _, rr := range *op.Referrers() {
			iff, ok := rr.(*ssa.If)
			if !ok {
				continue
			}
			b := iff.Block()
			s := b.Succs[0]
			if op.Op == token.EQL {
				s = b.Succs[1]
			}
			if b.Succs[0] != b.Succs[1] && len(s.Preds) == 1 {
				out = append(out, s)
			}
		}
	}
	return out
}

func nilOperand(op *ssa.BinOp, e ssa.Value) bool {
	isNil := func(v ssa.Value) bool { k, ok := v.(*ssa.Const); return ok && k.IsNil() }
	return op.X == e && isNil(op.Y) || op.Y == e && isNil(op.X)
}

// fnPaths is the set of leaf parts of fn's first result that, on every
// return whose error can be nil, hold a constant of the enum or the zero
// value. A function being checked counts as having none (recursion).
func (c *closedCheck) fnPaths(fn *ssa.Function) pathSet {
	if s, ok := c.fns[fn]; ok {
		return s
	}
	c.fns[fn] = noPaths
	s := noPaths
	if fn.Blocks != nil && fn.Signature.Results().Len() == 2 && isError(fn.Signature.Results().At(1).Type()) {
		s = allPaths
		for _, b := range fn.Blocks {
			r, ok := b.Instrs[len(b.Instrs)-1].(*ssa.Return)
			if !ok {
				continue
			}
			s = s.and(c.returnPaths(r))
		}
	}
	c.fns[fn] = s
	return s
}

func isError(t types.Type) bool {
	return types.Identical(t, types.Universe.Lookup("error").Type())
}

// returnPaths: the closed parts of the value a return gives, where its error
// can be nil.
func (c *closedCheck) returnPaths(r *ssa.Return) pathSet {
	v, e := r.Results[0], r.Results[1]
	if k, ok := e.(*ssa.Const); ok && k.IsNil() {
		return c.valuePaths(v, r, nil)
	}
	// on a path where e is known not nil, the value is not used
	for _, s := range errEdges(e) {
		if s.Dominates(r.Block()) {
			return allPaths
		}
	}
	// the error of a call (directly or through graphql.ErrorOnPath): the
	// return is a success only where that call's error is nil
	call := errSource(e)
	if call == nil {
		return noPaths
	}
	return c.valuePaths(v, r, call)
}

// errSource: e is the error of a call, or graphql.ErrorOnPath(ctx, that
// error), which is nil only when its error is nil.
func errSource(e ssa.Value) *ssa.Call {
	if call, ok := e.(*ssa.Call); ok {
		if fn := call.Call.StaticCallee(); fn != nil && fn.Pkg != nil && fn.Pkg.Pkg.Path() == gqlgenGraphql && fn.Name() == "ErrorOnPath" && len(call.Call.Args) == 2 {
			e = call.Call.Args[1]
		}
	}
	switch x := e.(type) {
	case *ssa.Extract:
		if call, ok := x.Tuple.(*ssa.Call); ok && x.Index == 1 {
			return call
		}
	case *ssa.Call:
		if x.Call.Signature().Results().Len() == 1 {
			return x
		}
	}
	return nil
}

// valuePaths: the closed parts of v where it is used at instruction at, when
// the error of nilCall (if set) is nil there.
func (c *closedCheck) valuePaths(v ssa.Value, at ssa.Instruction, nilCall *ssa.Call) pathSet {
	tested := func(call *ssa.Call) bool { return call == nilCall || testedBefore(call, at) }
	switch x := v.(type) {
	case *ssa.Const:
		return allPaths // a constant or the zero value
	case *ssa.Phi:
		s := allPaths
		for i, ev := range x.Edges {
			// the value on edge i is used at the end of predecessor i
			pred := x.Block().Preds[i]
			s = s.and(c.valuePaths(ev, pred.Instrs[len(pred.Instrs)-1], nilCall))
		}
		return s
	case *ssa.Extract:
		call, ok := resultOf(x)
		if !ok || !tested(call) {
			return noPaths
		}
		dec := c.decoderOf(call)
		if dec == nil {
			return noPaths
		}
		return c.fnPaths(dec)
	case *ssa.UnOp:
		if a, ok := x.X.(*ssa.Alloc); ok && x.Op == token.MUL {
			return c.localPaths(a, x, tested)
		}
	case *ssa.Alloc:
		ptr := x.Type().(*types.Pointer)
		s := c.localPaths(x, at, tested)
		if _, isStruct := ptr.Elem().Underlying().(*types.Struct); isStruct || s.all {
			return s
		}
		return c.under("*", ptr.Elem(), s)
	case *ssa.MakeSlice:
		return c.slicePaths(x, tested)
	}
	return noPaths
}

// localPaths: the closed parts of a local variable a read at instruction at.
// It is an enum set by its UnmarshalGQL, a struct whose fields are stored
// only with closed values, or a variable that is never stored.
func (c *closedCheck) localPaths(a *ssa.Alloc, at ssa.Instruction, tested func(*ssa.Call) bool) pathSet {
	t := a.Type().(*types.Pointer).Elem()
	if c.enum(t).ok {
		// var res T; err := res.UnmarshalGQL(v): closed where err is nil
		unmarshal := c.method(types.NewPointer(t), "UnmarshalGQL")
		var set *ssa.Call
		for _, r := range *a.Referrers() {
			switch x := r.(type) {
			case *ssa.Call:
				if x.Call.StaticCallee() != unmarshal || len(x.Call.Args) != 2 || x.Call.Args[0] != a || x.Call.Args[1] == a || set != nil {
					return noPaths
				}
				set = x
			case *ssa.UnOp:
				if x.Op != token.MUL {
					return noPaths
				}
			case *ssa.Return, *ssa.DebugRef:
			default:
				return noPaths
			}
		}
		if set == nil || tested(set) {
			return allPaths
		}
		return noPaths
	}
	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		return noPaths
	}
	fields := make([]pathSet, st.NumFields())
	for i := range fields {
		fields[i] = allPaths // a field never stored holds the zero value
	}
	for _, r := range *a.Referrers() {
		switch x := r.(type) {
		case *ssa.FieldAddr:
			for _, fr := range *x.Referrers() {
				switch y := fr.(type) {
				case *ssa.Store:
					if y.Addr != x || y.Val == x {
						fields[x.Field] = noPaths
						continue
					}
					fields[x.Field] = fields[x.Field].and(c.storedPaths(y, tested))
				case *ssa.UnOp:
					if y.Op != token.MUL {
						fields[x.Field] = noPaths
					}
				case *ssa.DebugRef:
				default:
					fields[x.Field] = noPaths
				}
			}
		case *ssa.UnOp:
			if x.Op != token.MUL {
				return noPaths
			}
		case *ssa.Store:
			if x.Addr != a || x.Val == a {
				return noPaths
			}
			if k, ok := x.Val.(*ssa.Const); !ok || k.Value != nil {
				return noPaths // only the zero value may be stored whole
			}
		case *ssa.Return, *ssa.DebugRef:
		default:
			return noPaths
		}
	}
	out := pathSet{keys: map[string]bool{}}
	for i, s := range fields {
		out = out.or(c.under(fmt.Sprintf(".%d", i), st.Field(i).Type(), s))
	}
	return c.onlyLeaves(t, out)
}

// onlyLeaves drops keys that are not leaves of t.
func (c *closedCheck) onlyLeaves(t types.Type, s pathSet) pathSet {
	out := pathSet{keys: map[string]bool{}}
	for _, l := range c.leaves(t) {
		if s.has(l.key) {
			out.keys[l.key] = true
		}
	}
	return out
}

// storedPaths: the closed parts of the value a store writes, where the value
// is known closed at the store.
func (c *closedCheck) storedPaths(st *ssa.Store, tested func(*ssa.Call) bool) pathSet {
	return c.valuePaths(st.Val, st, nil)
}

// slicePaths: a new slice whose elements are stored only with closed values,
// each either after its decoder's error was tested nil or in a block that
// ends by testing that error and returns on the error edge.
func (c *closedCheck) slicePaths(s *ssa.MakeSlice, tested func(*ssa.Call) bool) pathSet {
	elem := s.Type().Underlying().(*types.Slice).Elem()
	es := allPaths
	for _, r := range *s.Referrers() {
		switch x := r.(type) {
		case *ssa.IndexAddr:
			for _, ir := range *x.Referrers() {
				st, ok := ir.(*ssa.Store)
				if !ok || st.Addr != x || st.Val == x {
					return noPaths
				}
				call, ok := resultOf(st.Val)
				if !ok {
					es = es.and(c.valuePaths(st.Val, st, nil))
					continue
				}
				if !testedBefore(call, st) && !testedRightAfter(call, st) {
					return noPaths
				}
				dec := c.decoderOf(call)
				if dec == nil {
					return noPaths
				}
				es = es.and(c.fnPaths(dec))
			}
		case *ssa.Return, *ssa.Phi, *ssa.DebugRef:
		case *ssa.Call:
			if b, ok := x.Call.Value.(*ssa.Builtin); !ok || b.Name() != "len" {
				return noPaths
			}
		default:
			return noPaths
		}
	}
	return c.onlyLeaves(s.Type(), c.under("[]", elem, es))
}

// testedRightAfter: the block of st ends by testing call's error, and every
// return reachable from the error edge gives an error that is not nil
// there (the slice is not used on that path).
func testedRightAfter(call *ssa.Call, st *ssa.Store) bool {
	e := errOf(call)
	if e == nil {
		return false
	}
	b := st.Block()
	for _, s := range errEdges(e) {
		if len(s.Preds) == 1 && s.Preds[0] == b {
			r, ok := s.Instrs[len(s.Instrs)-1].(*ssa.Return)
			if ok && len(r.Results) == 2 && r.Results[1] == e {
				if k, isConst := r.Results[0].(*ssa.Const); isConst && k.IsNil() {
					return true
				}
			}
		}
	}
	return false
}
