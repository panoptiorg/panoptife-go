// Package special finds the parts of a function that a caller switches off.
//
// A shared function often has parts that one caller never runs. A bool
// argument is false at this call, an options object has only some of its
// fields set, or the type of an argument decides a type check. One record of
// the function for all callers holds the flows of all its parts, so each
// caller gets flows that it cannot have.
//
// Find reads each function once for each set of facts that its calls give (a
// constant, a new object with constant fields, the type of an interface
// value). When these facts decide a condition and so switch off code that
// moves data, the function gets one more copy, and the calls with these facts
// go to it. Two calls that switch off the same code share one copy. A call
// about which nothing is known goes to the record for all callers, and so does
// each call over a limit.
//
// The type of an argument also tells which method a call through an interface
// runs: of all the methods that such a call can reach, the copy names the one
// of this type.
//
// A condition is decided only when everything that it reads is known. The
// fields of an object count as known when the function that makes the object
// is the only one that can write them (see objectOf).
package special

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/types"
	"sort"
	"strings"

	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/types/typeutil"
)

// Program is the analysed code.
type Program struct {
	// Packages are the packages of the program.
	Packages []*types.Package
	// Funcs are the functions that have a record. Each has a body.
	Funcs []*ssa.Function
	// Targets are the functions that a call can run, as the record of fn
	// lists them. A function without a record is nil. all: the call can run no
	// other function.
	Targets func(fn *ssa.Function, ci ssa.CallInstruction) (targets []*ssa.Function, all bool)
	// Generated reports whether fn is code that a generator wrote for a
	// message type. The library behind the message calls such a function; the
	// program itself counts as its caller only where it names the function.
	Generated func(fn *ssa.Function) bool
	// Reads names packages and functions of libraries that only read what
	// their arguments lead to: they do not change it, and they give no pointer
	// to it to other code. A package has its import path, a function the name
	// that types.Func.FullName gives: path.F, (path.T).M, (*path.T).M.
	Reads map[string]bool
	// Passive are packages outside the program whose code changes no object
	// that the program makes: generated message code, and mocks.
	Passive map[*types.Package]bool
	// Size is how many instructions the copies of one function can have
	// together, or, for the functions with more than PerFunction copies that
	// call each other, the copies of all these functions. A function that
	// needs more gets no copy. Total is the most copies of all functions
	// together.
	Size, PerFunction, Total int
	// Keys: a constant that a caller gives as the key of a map makes a copy
	// too (see keys.go).
	Keys bool
	// Objects, when not nil, gives the interface values of which a library
	// function calls a method of the program at ci. The type of such a value
	// makes a copy too (see objects.go).
	Objects func(ci ssa.CallInstruction) []ssa.Value
}

// Copy is one record of a function.
type Copy struct {
	Fn *ssa.Function
	// ID is "" for the record for all callers. Another copy has a text that
	// depends only on the arguments that its callers give.
	ID string
	// Taken holds the blocks whose condition has one outcome here, with the
	// block that runs next.
	Taken map[*ssa.BasicBlock]*ssa.BasicBlock
	// Calls holds the calls of which a target is not the record for all
	// callers: one entry for each target, nil where it is.
	Calls map[ssa.CallInstruction][]*Copy
	// Closures holds the function literals that have an own copy here.
	Closures map[*ssa.MakeClosure]*Copy
	// Only holds the calls through an interface that run one function here,
	// because the type of the object is known. The targets of the call can
	// lack this function. Calls has then one entry for the call.
	Only map[ssa.CallInstruction]*ssa.Function
	// Keys holds the keys of maps that are one constant here.
	Keys map[ssa.Value]*ssa.Const
	// Types holds the types of the interface values that Program.Objects gives,
	// where it is one type here.
	Types map[ssa.Value]types.Type
	// OnlyCopies, of the record for all callers: each call goes to another
	// copy (see uncalled.go).
	OnlyCopies bool

	facts string // what is known about the arguments
	class int
}

// Stats counts the work of Find.
type Stats struct {
	Functions int // functions with a copy of their own
	Copies    int
	Calls     int // calls that go to a copy
	Limited   int // calls that a limit keeps on the record for all callers
	Methods   int // calls through an interface that run one known method
}

type finder struct {
	Program
	has      map[*ssa.Function]bool
	names    map[types.Type]string
	sameName map[string][]types.Type
	places   map[*ssa.BasicBlock]map[ssa.Instruction]int
	order    map[*ssa.Function][]*ssa.BasicBlock
	prog     *ssa.Program
	own      map[*types.Package]bool   // the packages of the program
	shared   map[*types.Package]bool   // those that code outside the program knows
	objects  map[ssa.Value]*object     // by variable, or by parameter
	stores   map[*ssa.Alloc]*ssa.Store // see onlyStore
	effects  map[effectKey]*effect
	live     map[*ssa.Function]bool // the functions that the program can run
	todo     []*ssa.Function        // those that are not read yet
	changed  typeutil.Map           // of *changes
	given    typeutil.Map           // the types that code outside the program gets values of
	// instances are the type arguments of the instances without a body.
	instances      typeutil.Map
	stored         typeutil.Map          // of *left, by closed interface type
	parts          map[types.Type][]path // see shownParts
	tables         typeutil.Map          // of *table, by map type
	boxed          []types.Type          // the types of the objects that become interface values
	isBoxed        typeutil.Map
	invoked        map[string][]types.Type    // the interface types that the program calls a method on, by its name
	methodsOf      map[string][]*ssa.Function // the methods with a record, by name
	fills          map[*ssa.Function]*run     // the functions that write into a table
	calls          map[*ssa.Function][]site
	asValue        map[*ssa.Function]bool // see callsTo
	deciding       map[*ssa.Function]uint64
	getters        map[*ssa.Function]int // field + 1; 0 = no getter
	small          map[string]*run
	general        map[*ssa.Function]*run // what runs in the record for all callers
	byFacts        map[*ssa.Function]map[string]*Copy
	made           []*Copy
	runs           int
	keyUses        map[*ssa.Function][]keyUse    // see keysOf
	objectUses     map[*ssa.Function][]keyUse    // see objectsOf
	libraryMethods map[string][]*types.Signature // the methods of the interfaces of the libraries, by name; nil: each signature
	// sameObjects are pairs of types that a pointer conversion connects.
	sameObjects [][2]types.Type
	stats       Stats
}

// maxFacts is how many different sets of facts one function is read for, and
// maxRuns, for each function of the program, how many sets all functions are
// read for together.
const (
	maxFacts = 400
	maxRuns  = 10
)

// Find gives the record for all callers of each function, and then every
// other copy that a call goes to.
func Find(prog Program) (all []*Copy, special []*Copy, stats Stats) {
	p := &finder{
		Program:    prog,
		has:        make(map[*ssa.Function]bool, len(prog.Funcs)),
		names:      map[types.Type]string{},
		sameName:   map[string][]types.Type{},
		places:     map[*ssa.BasicBlock]map[ssa.Instruction]int{},
		order:      map[*ssa.Function][]*ssa.BasicBlock{},
		own:        map[*types.Package]bool{},
		shared:     map[*types.Package]bool{},
		live:       map[*ssa.Function]bool{},
		parts:      map[types.Type][]path{},
		fills:      map[*ssa.Function]*run{},
		invoked:    map[string][]types.Type{},
		objects:    map[ssa.Value]*object{},
		stores:     map[*ssa.Alloc]*ssa.Store{},
		effects:    map[effectKey]*effect{},
		deciding:   map[*ssa.Function]uint64{},
		getters:    map[*ssa.Function]int{},
		small:      map[string]*run{},
		general:    map[*ssa.Function]*run{},
		byFacts:    map[*ssa.Function]map[string]*Copy{},
		keyUses:    map[*ssa.Function][]keyUse{},
		objectUses: map[*ssa.Function][]keyUse{},
	}
	for _, q := range prog.Packages {
		p.own[q] = true
	}
	for _, fn := range prog.Funcs {
		if len(fn.Blocks) > 0 && fn.TypeParams().Len() == len(fn.TypeArgs()) {
			p.has[fn] = true
		}
		if o := fn.Object(); o != nil && o.Pkg() != nil {
			p.own[o.Pkg()] = true
		}
		p.prog = fn.Prog
	}
	p.findChanges()
	p.findDeciding()
	for _, fn := range prog.Funcs {
		c := &Copy{Fn: fn}
		if p.has[fn] {
			if r := p.eval(fn, nil, 0); !r.failed {
				p.describe(c, r, nil)
			}
		}
		all = append(all, c)
	}
	special = p.merge(all)
	p.markUncalled(all, special)
	functions := map[*ssa.Function]bool{}
	for _, c := range append(append([]*Copy{}, all...), special...) {
		if c.ID != "" {
			functions[c.Fn] = true
		}
		p.stats.Calls += len(c.Calls)
		p.stats.Methods += len(c.Only)
	}
	p.stats.Functions, p.stats.Copies = len(functions), len(special)
	return all, special, p.stats
}

// merge makes one copy of all copies of a function that leave out the same
// code and whose calls go to the same copies, and drops each copy that is the
// same as the record for all callers. Copies can call each other, so the
// comparison starts with the code alone and then goes on with the calls until
// nothing changes. merge gives the copies that a call of a record in all, or
// of another copy, goes to.
func (p *finder) merge(all []*Copy) []*Copy {
	copies := map[*ssa.Function][]*Copy{}
	for _, c := range p.made {
		copies[c.Fn] = append(copies[c.Fn], c)
	}
	general := make(map[*ssa.Function]*Copy, len(all))
	var nodes []*Copy
	for _, c := range all {
		general[c.Fn] = c
		if len(copies[c.Fn]) > 0 {
			nodes = append(append(nodes, c), copies[c.Fn]...)
		}
	}
	// the places of a function where a copy goes to another copy
	type place struct {
		at ssa.Instruction
		i  int
	}
	places := map[*ssa.Function][]place{}
	for fn := range copies {
		calls, closures := callsOf(fn), closuresOf(fn)
		for _, ci := range calls {
			n := 0
			for _, c := range append([]*Copy{general[fn]}, copies[fn]...) {
				n = max(n, len(c.Calls[ci]))
			}
			for i := 0; i < n; i++ {
				places[fn] = append(places[fn], place{ci, i})
			}
		}
		for _, mc := range closures {
			for _, c := range append([]*Copy{general[fn]}, copies[fn]...) {
				if c.Closures[mc] != nil {
					places[fn] = append(places[fn], place{mc, 0})
					break
				}
			}
		}
	}
	// single are the functions with one record: they have more kinds of
	// callers than the limit. Copies for some of the kinds would be a choice
	// by chance, and each function that calls these copies would need copies
	// of its own.
	single := map[*ssa.Function]bool{}
	target := func(c *Copy, x place) *Copy {
		var t *Copy
		if mc, ok := x.at.(*ssa.MakeClosure); ok {
			t = c.Closures[mc]
		} else if ts := c.Calls[x.at.(ssa.CallInstruction)]; x.i < len(ts) {
			t = ts[x.i]
		}
		if t != nil && single[t.Fn] {
			return nil
		}
		return t
	}
	number := map[string]int{}
	classOf := func(text string) int {
		n, ok := number[text]
		if !ok {
			n = len(number) + 1
			number[text] = n
		}
		return n
	}
	index := make(map[*ssa.Function]int, len(all))
	start := make(map[*Copy]int, len(nodes))
	for i, c := range all {
		index[c.Fn] = i
	}
	for _, c := range nodes {
		var sb strings.Builder
		fmt.Fprintf(&sb, "%d:", index[c.Fn])
		for _, b := range c.Fn.Blocks {
			if t := c.Taken[b]; t != nil {
				fmt.Fprintf(&sb, "%d>%d;", b.Index, t.Index)
			}
		}
		if len(c.Keys) > 0 {
			for i, u := range p.keysOf(c.Fn) {
				if k := c.Keys[u.key]; k != nil {
					fmt.Fprintf(&sb, "k%d=%s;", i, k)
				}
			}
		}
		if len(c.Types) > 0 {
			for i, u := range p.objectsOf(c.Fn) {
				if t := c.Types[u.key]; t != nil {
					fmt.Fprintf(&sb, "t%d=%s;", i, p.typeText(t))
				}
			}
		}
		if len(c.Only) > 0 {
			for i, ci := range callsOf(c.Fn) {
				if t := c.Only[ci]; t != nil {
					fmt.Fprintf(&sb, "%d=%d;", i, index[t])
				}
			}
		}
		start[c] = classOf(sb.String())
		c.class = start[c]
	}
	chosen := map[int]*Copy{}
	for {
		for _, c := range nodes {
			c.class = start[c]
		}
		for classes := 0; ; {
			number = map[string]int{}
			next := make([]int, len(nodes))
			for i, c := range nodes {
				var sb strings.Builder
				fmt.Fprintf(&sb, "%d:", start[c])
				for _, x := range places[c.Fn] {
					n := 0
					if t := target(c, x); t != nil && t.class != general[t.Fn].class {
						n = t.class
					}
					fmt.Fprintf(&sb, "%d,", n)
				}
				next[i] = classOf(sb.String())
			}
			for i, c := range nodes {
				c.class = next[i]
			}
			if len(number) == classes {
				break
			}
			classes = len(number)
		}
		// one copy for each class: the one with the first text
		clear(chosen)
		for _, c := range nodes {
			if c == general[c.Fn] || c.class == general[c.Fn].class {
				continue
			}
			if old := chosen[c.class]; old == nil || c.facts < old.facts {
				chosen[c.class] = c
			}
		}
		// the copies that a call goes to
		kinds := map[*ssa.Function]int{}
		calls := map[[2]*ssa.Function]bool{}
		seen := map[*Copy]bool{}
		todo := append([]*Copy{}, all...)
		for len(todo) > 0 {
			c := todo[0]
			todo = todo[1:]
			var ts []*Copy
			for _, ci := range callsOf(c.Fn) {
				ts = append(ts, c.Calls[ci]...)
			}
			for _, mc := range closuresOf(c.Fn) {
				ts = append(ts, c.Closures[mc])
			}
			for _, t := range ts {
				if t == nil || single[t.Fn] || chosen[t.class] == nil {
					continue
				}
				calls[[2]*ssa.Function{c.Fn, t.Fn}] = true
				if t = chosen[t.class]; !seen[t] {
					seen[t] = true
					kinds[t.Fn]++
					todo = append(todo, t)
				}
			}
		}
		many := p.tooMany(kinds, calls)
		if len(many) == 0 {
			break
		}
		for _, fn := range many {
			single[fn] = true
		}
	}
	var out []*Copy
	todo := append([]*Copy{}, all...)
	// final is the copy that stands for t.
	final := func(t *Copy) *Copy {
		if t != nil && single[t.Fn] {
			p.stats.Limited++
			return nil
		}
		if t == nil || chosen[t.class] == nil {
			return nil
		}
		x := chosen[t.class]
		if x.ID == "" {
			if len(out) >= p.Total {
				p.stats.Limited++
				return nil
			}
			h := sha256.Sum256([]byte(x.facts))
			x.ID = hex.EncodeToString(h[:12])
			out = append(out, x)
			todo = append(todo, x)
		}
		return x
	}
	for len(todo) > 0 {
		c := todo[0]
		todo = todo[1:]
		for _, ci := range callsOf(c.Fn) {
			ts := c.Calls[ci]
			some := false
			for i := range ts {
				ts[i] = final(ts[i])
				some = some || ts[i] != nil
			}
			if !some {
				delete(c.Calls, ci)
			}
		}
		for _, mc := range closuresOf(c.Fn) {
			if t := final(c.Closures[mc]); t != nil {
				c.Closures[mc] = t
			} else {
				delete(c.Closures, mc)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if x, y := index[out[i].Fn], index[out[j].Fn]; x != y {
			return x < y
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// fewCopies is how many copies a function of any size can get.
const fewCopies = 4

// tooMany gives the functions whose copies have too many instructions. kinds
// is how many copies each function needs, and calls are the pairs of functions
// where a record of the first one calls a copy of the second one.
func (p *finder) tooMany(kinds map[*ssa.Function]int, calls map[[2]*ssa.Function]bool) (out []*ssa.Function) {
	size := func(fn *ssa.Function) int {
		n := 1
		for _, b := range fn.Blocks {
			n += len(b.Instrs)
		}
		return n * kinds[fn]
	}
	// the functions with more than PerFunction copies, in groups that call
	// each other
	group := map[*ssa.Function]*ssa.Function{}
	var first func(fn *ssa.Function) *ssa.Function
	first = func(fn *ssa.Function) *ssa.Function {
		if group[fn] != fn {
			group[fn] = first(group[fn])
		}
		return group[fn]
	}
	for fn, n := range kinds {
		if n > max(p.PerFunction, fewCopies) {
			group[fn] = fn
		} else if n > fewCopies && size(fn) > p.Size {
			out = append(out, fn)
		}
	}
	for c := range calls {
		if group[c[0]] != nil && group[c[1]] != nil {
			group[first(c[0])] = first(c[1])
		}
	}
	sizes := map[*ssa.Function]int{}
	for fn := range group {
		sizes[first(fn)] += size(fn)
	}
	for fn := range group {
		if sizes[first(fn)] > p.Size {
			out = append(out, fn)
		}
	}
	return out
}

func callsOf(fn *ssa.Function) (out []ssa.CallInstruction) {
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if ci, ok := in.(ssa.CallInstruction); ok {
				out = append(out, ci)
			}
		}
	}
	return out
}

func closuresOf(fn *ssa.Function) (out []*ssa.MakeClosure) {
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if mc, ok := in.(*ssa.MakeClosure); ok {
				out = append(out, mc)
			}
		}
	}
	return out
}

func (p *finder) getter(fn *ssa.Function) (int, bool) {
	n, ok := p.getters[fn]
	if !ok {
		if f, is := getter(fn); is {
			n = f + 1
		}
		p.getters[fn] = n
	}
	return n - 1, n > 0
}

// quick gives what is known about the results of fn for these arguments.
func (p *finder) quick(fn *ssa.Function, args []*value, depth int) *run {
	k := fmt.Sprintf("%p %d ", fn, depth) + p.facts(args)
	if r, ok := p.small[k]; ok {
		return r
	}
	open := &run{failed: true}
	p.small[k] = open // a function that calls itself
	r := p.eval(fn, args, depth)
	out := &run{rets: r.rets, failed: r.failed}
	p.small[k] = out
	return out
}

func (p *finder) facts(args []*value) string {
	var sb strings.Builder
	for _, a := range args {
		if a == nil {
			a = unknown
		}
		a.text(&sb, p.typeText)
		sb.WriteByte(';')
	}
	return sb.String()
}

// forAll is what runs in the record of fn for all callers.
func (p *finder) forAll(fn *ssa.Function) *run {
	r, ok := p.general[fn]
	if !ok {
		full := p.eval(fn, nil, 0)
		r = &run{fn: fn, reached: full.reached, edges: full.edges, failed: full.failed, only: full.only}
		if !full.failed {
			r.keys = full.constKeys()
			r.types = full.knownTypes()
		}
		p.general[fn] = r
	}
	return r
}

// copyFor is the copy of fn for a call with these facts; nil is the record
// for all callers. The copy of a function that calls itself with the same
// facts is not complete yet when its own call asks for it.
func (p *finder) copyFor(fn *ssa.Function, args []*value) *Copy {
	k := p.facts(args)
	m := p.byFacts[fn]
	if m == nil {
		m = map[string]*Copy{}
		p.byFacts[fn] = m
	}
	if c, ok := m[k]; ok {
		return c
	}
	if len(m) >= maxFacts || p.runs >= maxRuns*(len(p.Funcs)+100) {
		p.stats.Limited++
		return nil
	}
	p.runs++
	m[k] = nil
	g := p.forAll(fn)
	if g.failed {
		return nil
	}
	r := p.eval(fn, args, 0)
	if r.failed {
		return nil
	}
	c := &Copy{Fn: fn, facts: k}
	m[k] = c
	own := p.describe(c, r, g)
	if !own && len(c.Calls) == 0 && len(c.Closures) == 0 {
		m[k] = nil
		return nil
	}
	p.made = append(p.made, c)
	return c
}

// describe writes into c what is left out in one reading of a function, and
// where its calls go. With g, the reading for all callers, it reports whether
// c itself leaves out more than g.
func (p *finder) describe(c *Copy, r, g *run) (own bool) {
	c.Taken = map[*ssa.BasicBlock]*ssa.BasicBlock{}
	c.Calls = map[ssa.CallInstruction][]*Copy{}
	c.Closures = map[*ssa.MakeClosure]*Copy{}
	c.Only = r.only
	taken := func(r *run) {
		for _, b := range r.fn.Blocks {
			if r.reached[b] && len(b.Succs) == 2 && b.Succs[0] != b.Succs[1] {
				yes, no := r.edges[edge{b, 0}], r.edges[edge{b, 1}]
				if yes && !no {
					c.Taken[b] = b.Succs[0]
				} else if no && !yes {
					c.Taken[b] = b.Succs[1]
				}
			}
		}
	}
	if own = p.leavesOut(r, g); own {
		taken(r)
	} else if g != nil && p.leavesOut(g, nil) {
		taken(g)
	}
	c.Keys = r.constKeys()
	c.Types = r.knownTypes()
	if g != nil {
		for ci := range r.only {
			if _, ok := g.only[ci]; !ok {
				own = true
			}
		}
		for k := range c.Keys {
			own = own || g.keys[k] == nil
		}
		for v := range c.Types {
			own = own || g.types[v] == nil
		}
	}
	for _, b := range r.fn.Blocks {
		if !r.reached[b] {
			continue
		}
		for _, in := range b.Instrs {
			if mc, ok := in.(*ssa.MakeClosure); ok {
				if x := p.copyOf(r, mc.Fn.(*ssa.Function), nil, mc.Bindings, mc); x != nil {
					c.Closures[mc] = x
				}
			}
			ci, ok := in.(ssa.CallInstruction)
			if !ok {
				continue
			}
			ts, _ := p.Targets(r.fn, ci)
			if t := r.only[ci]; t != nil {
				ts = []*ssa.Function{t}
			}
			for i, t := range ts {
				if t == nil {
					continue
				}
				args := arguments(ci, t)
				if args == nil {
					continue
				}
				if x := p.copyOf(r, t, args[:len(t.Params)], args[len(t.Params):], ci); x != nil {
					if c.Calls[ci] == nil {
						c.Calls[ci] = make([]*Copy, len(ts))
					}
					c.Calls[ci][i] = x
				}
			}
		}
	}
	return own
}

// copyOf is the copy that a call or a function literal in the reading r goes
// to; nil is the record for all callers.
func (p *finder) copyOf(r *run, fn *ssa.Function, args, captured []ssa.Value, at ssa.Instruction) *Copy {
	if !p.has[fn] || p.deciding[fn] == 0 {
		return nil
	}
	facts := make([]*value, len(fn.Params)+len(fn.FreeVars))
	any := false
	give := func(i int, v ssa.Value) {
		facts[i] = unknown
		if i >= 64 || p.deciding[fn]&(1<<i) == 0 {
			return
		}
		var x *value
		if recv, ok := r.receiver(at, fn, i); ok {
			x = recv
		} else {
			x = r.argument(v, at)
		}
		if x == nil {
			return
		}
		x = x.cut(maxDepth)
		facts[i] = x
		any = any || x.kind != unknownKind
	}
	for i := range fn.Params {
		facts[i] = unknown
		if i < len(args) {
			give(i, args[i])
		}
	}
	for i := range fn.FreeVars {
		facts[len(fn.Params)+i] = unknown
		if i < len(captured) {
			give(len(fn.Params)+i, captured[i])
		}
	}
	if !any {
		return nil
	}
	return p.copyFor(fn, facts)
}

// receiver is what is known about the receiver that the target fn of an
// interface call gets. Not ok: the instruction at is no such call.
func (r *run) receiver(at ssa.Instruction, fn *ssa.Function, i int) (*value, bool) {
	ci, ok := at.(ssa.CallInstruction)
	if !ok || i != 0 || !ci.Common().IsInvoke() {
		return nil, false
	}
	v := r.of(ci.Common().Value, at)
	if v == nil || v.kind != boxKind || len(fn.Params) == 0 {
		return unknown, true
	}
	fields, ok := promoted(v.t, ci.Common().Method, fn)
	if !ok {
		return unknown, true
	}
	x := v.x
	for _, f := range fields {
		x = x.behind().field(f)
	}
	if _, ok := fn.Params[0].Type().Underlying().(*types.Pointer); !ok {
		return x.behind(), true
	}
	if x != nil && x.kind == structKind {
		return &value{kind: refKind, x: x}, true // the address of an embedded struct
	}
	return x, true
}

// leavesOut reports whether code that moves data runs in the reading g (nil =
// every block of the function) and not in r.
func (p *finder) leavesOut(r, g *run) bool {
	for _, b := range r.fn.Blocks {
		if g != nil && !g.reached[b] {
			continue
		}
		if !r.reached[b] {
			if movesData(b) {
				return true
			}
			continue
		}
		for i, s := range b.Succs {
			if g != nil && !g.edges[edge{b, i}] || r.edges[edge{b, i}] || !r.reached[s] {
				continue
			}
			if mergesData(b, s) {
				return true
			}
		}
	}
	return false
}

func movesData(b *ssa.BasicBlock) bool {
	for _, in := range b.Instrs {
		switch x := in.(type) {
		case ssa.CallInstruction:
			if bi, ok := x.Common().Value.(*ssa.Builtin); !ok || bi.Name() == "append" || bi.Name() == "copy" {
				return true
			}
		case *ssa.Store:
			if _, ok := x.Val.(*ssa.Const); !ok {
				return true
			}
		case *ssa.MapUpdate, *ssa.Send, *ssa.MakeClosure:
			return true
		case *ssa.Return:
			for _, v := range x.Results {
				if _, ok := v.(*ssa.Const); !ok {
					return true
				}
			}
		}
	}
	for _, s := range b.Succs {
		if mergesData(b, s) {
			return true
		}
	}
	return false
}

// mergesData: a phi of the block s gets a value from b that is no constant.
func mergesData(b, s *ssa.BasicBlock) bool {
	for _, in := range s.Instrs {
		phi, ok := in.(*ssa.Phi)
		if !ok {
			return false
		}
		for i, pred := range s.Preds {
			if pred != b {
				continue
			}
			if _, ok := phi.Edges[i].(*ssa.Const); !ok {
				return true
			}
		}
	}
	return false
}
