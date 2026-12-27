package flowir

import (
	"cmp"
	"fmt"
	"go/token"
	"go/types"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ssa"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
	"github.com/panoptiorg/panoptife-go/internal/hash"
)

// Some library functions call a method of an argument: fmt.Fprintf(w, ...)
// calls w.Write, and (*http.Client).Do calls client.Transport.RoundTrip. When
// the program has this method, the data goes on in the program. At a call of
// such a library function the Flow IR has one more site, for the call of the
// method. It stands right after the site of the library function.

// maxMethods is how many methods of the program one such call can run. With
// more of them the call says nothing about one of them.
const maxMethods = 8

// LibraryCalls says which library functions call a method of an argument.
type LibraryCalls struct {
	calls map[string][]methodCall // by the library function
	wraps map[string]int          // by the library function: the operand that its result writes to

	records map[*ssa.Function]bool
	methods map[string][]*ssa.Function // the methods with a record, by name
	own     map[*types.Package]bool    // the packages with a record
	stored  map[*types.Var]*typeSet    // by a field that calls names
}

// typeSet holds the types of the values that the program puts into a field.
type typeSet struct {
	types []types.Type
	other bool // also a value whose type is not known
}

// methodCall is the call of a method of an operand. The operands of a call are
// the receiver, if there is one, and then the arguments.
type methodCall struct {
	operand int
	fields  []string // from the operand to the object of the method
	method  string
	args    []methodArg
	later   bool // the method can also run after the library function returned
}

// methodArg is an operand of the library function. With through, it is the
// first result of this function, called with the operands.
type methodArg struct {
	through  string
	operands []int
}

// ParseLibraryCalls reads a text with lines of three forms. Text after # is a
// comment.
//
//	wraps <function> <n>
//	calls <function> $<n>[.Field].Method(<argument>, ...)
//	later <function> $<n>[.Field].Method(<argument>, ...)
//
// The first form: the first result of the function is an object that writes to
// the operand n (bufio.NewWriter). The second form: the function calls the
// method of the operand n, or of a field of it. An argument is $<n>, or
// <function>($<n>, ...) for the first result of this function. The third form:
// the same, but the method can also run later (a writer that keeps the data in
// a buffer). The names of the functions have the form of types.Func.FullName.
func ParseLibraryCalls(text string) (*LibraryCalls, error) {
	l := &LibraryCalls{calls: map[string][]methodCall{}, wraps: map[string]int{}}
	for no, line := range strings.Split(text, "\n") {
		line, _, _ = strings.Cut(line, "#")
		word := strings.Fields(line)
		if len(word) == 0 {
			continue
		}
		ok := len(word) >= 3
		if ok {
			rest := strings.Join(word[2:], "")
			switch word[0] {
			case "wraps":
				var n int
				if n, ok = operand("$" + rest); ok {
					l.wraps[word[1]] = n
				}
			case "calls", "later":
				var c methodCall
				if c, ok = parseMethodCall(rest); ok {
					c.later = word[0] == "later"
					l.calls[word[1]] = append(l.calls[word[1]], c)
				}
			default:
				ok = false
			}
		}
		if !ok {
			return nil, fmt.Errorf("line %d: %q is no call of a method", no+1, strings.TrimSpace(line))
		}
	}
	return l, nil
}

func operand(s string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimPrefix(s, "$"))
	return n, err == nil && n >= 0 && strings.HasPrefix(s, "$")
}

func parseMethodCall(s string) (c methodCall, ok bool) {
	on, args, ok := strings.Cut(strings.TrimSuffix(s, ")"), "(")
	names := strings.Split(on, ".")
	if !ok || !strings.HasSuffix(s, ")") || len(names) < 2 {
		return c, false
	}
	if c.operand, ok = operand(names[0]); !ok {
		return c, false
	}
	c.fields, c.method = names[1:len(names)-1], names[len(names)-1]
	for args != "" {
		var a methodArg
		if !strings.HasPrefix(args, "$") {
			// the name of a method has parentheses too: the operands start
			// at the last one before the first $
			at := strings.Index(args, "($")
			end := strings.Index(args, ")")
			if at > 0 {
				end = at + strings.Index(args[at:], ")")
			}
			if at <= 0 || end < at {
				return c, false
			}
			a.through = args[:at]
			for x := range strings.SplitSeq(args[at+1:end], ",") {
				n, ok := operand(x)
				if !ok {
					return c, false
				}
				a.operands = append(a.operands, n)
			}
			args = strings.TrimPrefix(args[end+1:], ",")
		} else {
			x, rest, _ := strings.Cut(args, ",")
			n, ok := operand(x)
			if !ok {
				return c, false
			}
			a.operands, args = []int{n}, rest
		}
		c.args = append(c.args, a)
	}
	return c, true
}

// SetRecords gives the functions of the program: those that have a record.
func (l *LibraryCalls) SetRecords(fns []*ssa.Function) {
	if l == nil {
		return
	}
	l.records, l.methods, l.own = map[*ssa.Function]bool{}, map[string][]*ssa.Function{}, map[*types.Package]bool{}
	for _, fn := range fns {
		l.records[fn] = true
		if fn.Pkg != nil {
			l.own[fn.Pkg.Pkg] = true
		}
		if fn.Signature.Recv() != nil && fn.Synthetic == "" {
			l.methods[fn.Name()] = append(l.methods[fn.Name()], fn)
		}
	}
	l.findStores(fns)
	for _, ms := range l.methods {
		slices.SortFunc(ms, func(a, b *ssa.Function) int { return cmp.Compare(hash.FQN(a), hash.FQN(b)) })
	}
}

// findStores fills stored.
func (l *LibraryCalls) findStores(fns []*ssa.Function) {
	l.stored = map[*types.Var]*typeSet{}
	names := map[string]bool{}
	for _, cs := range l.calls {
		for _, c := range cs {
			for _, f := range c.fields {
				names[f] = true
			}
		}
	}
	if len(names) == 0 {
		return
	}
	for _, fn := range fns {
		for _, b := range fn.Blocks {
			for _, in := range b.Instrs {
				st, ok := in.(*ssa.Store)
				if !ok {
					continue
				}
				fa, ok := st.Addr.(*ssa.FieldAddr)
				if !ok {
					continue
				}
				f := fieldAt(fa.X.Type(), fa.Field)
				if !names[f.Name()] || !types.IsInterface(f.Type()) {
					continue
				}
				s := l.stored[f]
				if s == nil {
					s = &typeSet{}
					l.stored[f] = s
				}
				t := l.object(st.Val).Type()
				if types.IsInterface(t) {
					s.other = true
				} else if !slices.ContainsFunc(s.types, func(x types.Type) bool { return types.Identical(x, t) }) {
					s.types = append(s.types, t)
				}
			}
		}
	}
}

// Objects gives the interface values of which the library function at ci calls
// a method that the program has.
func (l *LibraryCalls) Objects(ci ssa.CallInstruction) (out []ssa.Value) {
	callee := ci.Common().StaticCallee()
	if callee == nil || l.records[callee] {
		return nil
	}
	for _, c := range l.calls[hash.FQN(callee)] {
		if c.operand >= len(ci.Common().Args) || len(c.fields) > 0 {
			continue
		}
		x := l.object(ci.Common().Args[c.operand])
		if !types.IsInterface(x.Type()) || slices.Contains(out, x) {
			continue
		}
		if _, fns, _ := l.methodsOf(ci.Parent().Prog, x.Type(), c.method); len(fns) > 0 {
			out = append(out, x)
		}
	}
	return out
}

// object is the value that an interface value holds. An object of a library
// that writes to another object stands for this one.
func (l *LibraryCalls) object(x ssa.Value) ssa.Value {
	for {
		var c *ssa.Call
		switch v := x.(type) {
		case *ssa.MakeInterface:
			x = v.X
			continue
		case *ssa.ChangeInterface:
			x = v.X
			continue
		case *ssa.Call:
			c = v
		case *ssa.Extract:
			if t, ok := v.Tuple.(*ssa.Call); ok && v.Index == 0 {
				c = t
			}
		}
		if c == nil || c.Call.StaticCallee() == nil {
			return x
		}
		n, ok := l.wraps[hash.FQN(c.Call.StaticCallee())]
		if !ok || n >= len(c.Call.Args) {
			return x
		}
		x = c.Call.Args[n]
	}
}

// methodsOf is what a call of the method runs on a value of the type t: the
// fields that lead to the object of the method, and the functions. sure: the
// value has this type, and the call runs the one function.
func (l *LibraryCalls) methodsOf(prog *ssa.Program, t types.Type, method string) (way []int, fns []*ssa.Function, sure bool) {
	if !types.IsInterface(t) {
		n := namedOf(t)
		if n == nil || !l.own[n.Obj().Pkg()] {
			return nil, nil, false // what a library does with its own types is in the catalog
		}
		obj, index, _ := types.LookupFieldOrMethod(t, true, n.Obj().Pkg(), method)
		m, ok := obj.(*types.Func)
		if !ok {
			return nil, nil, false
		}
		way = index[:len(index)-1]
		if recv := m.Signature().Recv().Type(); !types.IsInterface(recv) {
			fn := prog.FuncValue(m)
			if fn == nil {
				return nil, nil, false
			}
			return way, []*ssa.Function{fn}, true
		}
		for _, i := range way {
			t = fieldAt(t, i).Type()
		}
	}
	iface, ok := t.Underlying().(*types.Interface)
	if !ok {
		return nil, nil, false
	}
	for _, fn := range l.methods[method] {
		recv := fn.Signature.Recv().Type()
		if types.Implements(recv, iface) || types.Implements(types.NewPointer(recv), iface) {
			fns = append(fns, fn)
		}
	}
	return way, fns, false
}

func namedOf(t types.Type) *types.Named {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		t = p.Elem()
	}
	n, _ := types.Unalias(t).(*types.Named)
	return n
}

// structOf is the struct that t is or points to.
func structOf(t types.Type) *types.Struct {
	if p, ok := t.Underlying().(*types.Pointer); ok {
		t = p.Elem()
	}
	st, _ := t.Underlying().(*types.Struct)
	return st
}

func fieldAt(t types.Type, i int) *types.Var { return structOf(t).Field(i) }

// methodSite is the site of a method that a library function calls.
type methodSite struct {
	methodCall
	object  ssa.Value
	t       types.Type // the type of the object, as far as it is known
	way     []int      // the fields from the object to the receiver of the method
	fns     []*ssa.Function
	sure    bool
	through []*fpb.Site // for each argument: the call of methodArg.through
	names   []*ssa.Function
	site    *fpb.Site
}

func (m *methodSite) sites() (n uint32) {
	for _, s := range append(m.through, m.site) {
		if s != nil {
			n++
		}
	}
	return n
}

// operandsOf gives the operands of a call of a library function that is in
// the table.
func (b *fb) operandsOf(ci ssa.CallInstruction) ([]methodCall, []ssa.Value) {
	l, callee := b.p.Library, ci.Common().StaticCallee()
	if l == nil || callee == nil || l.records[callee] {
		return nil, nil
	}
	return l.calls[hash.FQN(callee)], ci.Common().Args
}

// prepareMethods makes the sites of the methods that the library function
// calls at ci. They have their place in the order of the sites; the walk gives
// them the arguments.
func (b *fb) prepareMethods(ci ssa.CallInstruction, library *fpb.Site) {
	calls, operands := b.operandsOf(ci)
	for _, c := range calls {
		if c.operand >= len(operands) {
			continue
		}
		m := &methodSite{methodCall: c, object: b.p.Library.object(operands[c.operand])}
		if !b.findMethods(m) || !b.throughOf(m, operands) {
			continue
		}
		newSite := func(sig *types.Signature) *fpb.Site {
			s := &fpb.Site{CgfSite: library.CgfSite, Kind: library.Kind, Line: library.Line, Col: library.Col}
			si := uint32(len(b.out.Sites))
			b.out.Sites = append(b.out.Sites, s)
			for j := range sig.Results().Len() {
				n := b.newNode(fpb.NodeKind_NODE_RESULT, sig.Results().At(j).Type(), ci.Pos())
				b.out.Nodes[n].Site, b.out.Nodes[n].Index = si, uint32(j)
				s.Results = append(s.Results, n)
			}
			return s
		}
		for i, fn := range m.names {
			if fn != nil {
				m.through[i] = newSite(fn.Signature)
			}
		}
		m.site = newSite(m.fns[0].Signature)
		if c.later && m.site.Kind == fpb.SiteKind_SITE_CALL {
			m.site.Kind = fpb.SiteKind_SITE_GO
		}
		b.methodSites[ci] = append(b.methodSites[ci], m)
	}
}

// findMethods fills way, fns and sure.
func (b *fb) findMethods(m *methodSite) bool {
	l, t := b.p.Library, m.object.Type()
	if known := b.part.Types[m.object]; known != nil {
		t = known
	}
	m.t = t
	var field *types.Var
	for _, name := range m.fields {
		i := fieldNamed(t, name)
		if i < 0 {
			return false
		}
		m.way = append(m.way, i)
		field = fieldAt(t, i)
		t = field.Type()
	}
	if s := l.stored[field]; field != nil && types.IsInterface(t) && (s == nil || !s.other) {
		// the types that the program puts there
		if s == nil {
			return false
		}
		for _, t := range s.types {
			if way, fns, _ := l.methodsOf(b.fn.Prog, t, m.method); len(way) == 0 {
				m.fns = append(m.fns, fns...)
			}
		}
		m.sure = len(s.types) == 1 && len(m.fns) == 1
	} else {
		var way []int
		way, m.fns, m.sure = l.methodsOf(b.fn.Prog, t, m.method)
		m.way = append(m.way, way...)
	}
	return len(m.fns) > 0 && len(m.fns) <= maxMethods
}

func fieldNamed(t types.Type, name string) int {
	st := structOf(t)
	for i := 0; st != nil && i < st.NumFields(); i++ {
		if st.Field(i).Name() == name {
			return i
		}
	}
	return -1
}

// throughOf finds the library functions that the arguments go through.
func (b *fb) throughOf(m *methodSite, operands []ssa.Value) bool {
	m.through, m.names = make([]*fpb.Site, len(m.args)), make([]*ssa.Function, len(m.args))
	for i, a := range m.args {
		if slices.ContainsFunc(a.operands, func(n int) bool { return n >= len(operands) }) {
			return false
		}
		if a.through == "" {
			continue
		}
		at := strings.LastIndex(a.through, ".")
		pkg := b.fn.Prog.ImportedPackage(a.through[:max(at, 0)])
		if pkg == nil || pkg.Func(a.through[at+1:]) == nil {
			return false
		}
		m.names[i] = pkg.Func(a.through[at+1:])
	}
	return true
}

// callMethods states the calls of the methods that the library function at ci
// runs. When the type of the object is known, the library function changes the
// object only through this method: its own site gets another node for it.
func (b *fb) callMethods(ci ssa.CallInstruction, library *fpb.Site) {
	operands := ci.Common().Args
	for _, m := range b.methodSites[ci] {
		pos := ci.Pos()
		recv := b.receiverOf(m, pos)
		if m.sure && len(m.fields) == 0 {
			library.Args[m.operand] = b.local(operands[m.operand].Type(), pos)
		}
		args := []uint32{recv}
		params := m.fns[0].Signature.Params()
		for i, a := range m.args {
			var n uint32
			var from types.Type
			if s := m.through[i]; s != nil {
				for _, o := range a.operands {
					s.Args = append(s.Args, b.in(operands[o]))
				}
				b.stateCall(s)
				b.callsFunctions(s, m.names[i:i+1], false)
				n, from = s.Results[0], m.names[i].Signature.Results().At(0).Type()
			} else {
				n, from = b.in(operands[a.operands[0]]), operands[a.operands[0]].Type()
			}
			if i < params.Len() {
				n = b.asType(n, from, params.At(i).Type(), pos)
			}
			args = append(args, n)
		}
		m.site.Args = args
		b.stateCall(m.site)
		b.callsFunctions(m.site, m.fns, !m.sure)
		results := m.fns[0].Signature.Results()
		of := ci.Common().Signature().Results()
		for j := range min(results.Len(), of.Len(), len(library.Results)) {
			if t := results.At(j).Type(); types.Identical(t, of.At(j).Type()) {
				b.move(m.site.Results[j], library.Results[j], t, t)
			}
		}
	}
}

// partOf is the part of the object n of the type t that the way through its
// fields leads to.
func (b *fb) partOf(n uint32, t types.Type, way []int, pos token.Pos) uint32 {
	n, _, _, _ = b.follow(n, t, way, pos)
	return n
}

// follow goes from the object n of the type t through the fields of the way. It
// gives the last part with its type, and the object and the content that it was
// read from.
func (b *fb) follow(n uint32, t types.Type, way []int, pos token.Pos) (part uint32, of types.Type, holder uint32, at *fpb.Content) {
	holder = none
	for _, i := range way {
		f := fieldAt(t, i).Type()
		holder, at = n, b.fieldContent(t, i)
		if !isRecord(f) {
			n = b.local(f, pos)
			b.load(holder, n, at)
		} else {
			// a struct in a struct: one object, as in the function object
			k := memberKey{holder, contentKey(at)}
			part, ok := b.embedded[k]
			if !ok {
				part = b.local(types.NewPointer(f), pos)
				b.embedded[k] = part
				b.load(holder, part, at)
				b.store(part, holder, at)
			}
			n = part
		}
		t = f
	}
	return n, t, holder, at
}

// receiverOf is the node that the method gets as its receiver: the object, or
// the part of it that the way leads to. A write of the method to this part is a
// write to the object.
func (b *fb) receiverOf(m *methodSite, pos token.Pos) uint32 {
	n, t, holder, at := b.follow(b.in(m.object), m.t, m.way, pos)
	if !m.sure || n == none {
		return n
	}
	_, wants := m.fns[0].Signature.Recv().Type().Underlying().(*types.Pointer)
	p, has := t.Underlying().(*types.Pointer)
	switch {
	case wants && !has && !isRecord(t) && holder != none:
		// the address of a part that is no struct
		cell, now := b.local(types.NewPointer(t), pos), b.local(t, pos)
		b.store(n, cell, cDeref())
		b.load(cell, now, cDeref())
		b.store(now, holder, at)
		return cell
	case !wants && has && !isRecord(p.Elem()):
		v := b.local(p.Elem(), pos)
		b.load(n, v, cDeref())
		return v
	}
	return n
}

// asType is the value n as a value of the type to: a text that a method gets as
// bytes is made of the text.
func (b *fb) asType(n uint32, from, to types.Type, pos token.Pos) uint32 {
	if types.AssignableTo(from, to) {
		return n
	}
	out := b.local(to, pos)
	b.derive(n, out, fpb.DeriveHow_DERIVE_CONVERT)
	return out
}

// callsFunctions states the functions that the site runs: the one function,
// or with any one of them, by the type of the receiver.
func (b *fb) callsFunctions(s *fpb.Site, fns []*ssa.Function, any bool) {
	s.Dispatch = fpb.Dispatch_DISPATCH_STATIC
	s.HasReceiver = fns[0].Signature.Recv() != nil
	s.Callee = b.p.str(hash.FQN(fns[0]))
	if any {
		s.Dispatch = fpb.Dispatch_DISPATCH_INTERFACE
	}
	ps := pendingSite{site: s}
	for _, fn := range fns {
		t := pendingTarget{iid: b.iidOf(fn), symbol: b.p.str(hash.FQN(fn))}
		if r := fn.Signature.Recv(); r != nil {
			t.recv = b.p.receiver(b.fn, r.Type())
		}
		ps.targets = append(ps.targets, t)
	}
	b.p.targets = append(b.p.targets, ps)
}
