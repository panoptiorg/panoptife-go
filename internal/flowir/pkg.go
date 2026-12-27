// Package flowir writes the open value-flow graph of each function ("Flow IR")
// next to the CGF. It states what the code does, per SSA instruction, and
// leaves every flow rule to the engine.
package flowir

import (
	"fmt"
	"go/types"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ssa"
	"google.golang.org/protobuf/proto"

	"github.com/panoptiorg/panoptife-go/internal/flow"
	"github.com/panoptiorg/panoptife-go/internal/flowirpb"
	"github.com/panoptiorg/panoptife-go/internal/grpcapi"
	"github.com/panoptiorg/panoptife-go/internal/hash"
	"github.com/panoptiorg/panoptife-go/internal/satisfaction"
)

// SchemaVersion of proto/flowir.proto.
const SchemaVersion = 1

// Facts is the manifest of this frontend: every fact kind it analyses.
var Facts = []flowirpb.FactKind{
	flowirpb.FactKind_FACT_TYPES,
	flowirpb.FactKind_FACT_RESULT_COMPONENTS,
	flowirpb.FactKind_FACT_STORE_LOAD,
	flowirpb.FactKind_FACT_SAME,
	flowirpb.FactKind_FACT_CLEARS,
	flowirpb.FactKind_FACT_GUARDS,
	flowirpb.FactKind_FACT_CONSTS,
	flowirpb.FactKind_FACT_FUNC_REFS,
	flowirpb.FactKind_FACT_MAP_KEYS,
	flowirpb.FactKind_FACT_GLOBALS,
	flowirpb.FactKind_FACT_FUNCTIONS,
	flowirpb.FactKind_FACT_CALL_TARGETS,
	flowirpb.FactKind_FACT_ENDPOINTS,
	flowirpb.FactKind_FACT_STRUCT_POINTERS,
	flowirpb.FactKind_FACT_IMPLEMENTS,
	flowirpb.FactKind_FACT_DECL_TYPES,
	flowirpb.FactKind_FACT_ACCESS_POSITIONS,
}

// Package accumulates the Flow IR of the functions of one CGF package file and
// owns the tables (types, fields, constants) that the functions share.
type Package struct {
	pb       *flowirpb.FlowPackage
	typeIdx  map[string]uint32
	typeOf   map[uint32]types.Type // the Go type of each type table entry, kept for text_free_types
	originOf map[uint32]types.Type // the generic type of an entry that genericOf adds, kept for iface_methods
	mapKeys  map[any]*keySet       // key sets of maps held by package variables and fields (see mapkeys.go)
	// fixedLists are the lists of constants in package variables (see fixedlist.go).
	fixedLists map[*ssa.Global]*fixedList
	// presentGlobals are the keys that a package map variable surely holds
	// (see globalPresentKeys); nil when not known.
	presentGlobals map[*ssa.Global][]*ssa.Const
	pkgFuncs       map[*ssa.Package][]*ssa.Function
	errors         map[*ssa.Global]bool   // see keepsError
	families       map[*ssa.Alloc]*family // see captured.go
	makers         map[*ssa.Function]map[*ssa.Function]*ssa.MakeClosure
	structReps     []*types.Struct // one of each struct type of a map field place (see place)
	fieldIdx       map[fieldKey]uint32
	messageDepths  map[uint32]int // message type: how deep its fields are stated
	constIdx       map[string]uint32
	stringIdx      map[string]uint32
	calleeIdx      map[calleeKey]uint32

	// concrete holds the named types, by type key, that a type or a callee
	// receiver of this package can be: the left side of the implements
	// relation. noted is the set of type table entries already looked at.
	concrete map[string]concreteType
	noted    map[uint32]bool

	// targets and endpoints wait for Resolve: a callee can be a function of
	// another package, and an entry point is known after the functions.
	targets   []pendingSite
	endpoints map[string][]*flowirpb.Endpoint

	funcIdx map[string]int // iid to index in pb.Functions

	// Analysed and None count the functions by body state. Duplicates counts
	// the functions that an earlier function with the same iid and the same
	// content stands for; Conflicts counts those with the same iid and another
	// content, which are dropped.
	// TextFree states FACT_TEXT_FREE_TYPES and text_free_types on output.
	TextFree bool
	// IfaceMethods states FACT_IFACE_METHODS and iface_methods on output.
	IfaceMethods bool
	// Printf, when not nil, maps the printf-like functions to the index of
	// their format parameter (receiver not counted). A variadic element that
	// such a call prints only as its type name (%T) or address (%p) is stored
	// through a DERIVE_TYPE_NAME / DERIVE_ADDRESS step, and the file states
	// FACT_FORMAT_VERBS.
	Printf map[*types.Func]int
	// MapKeyTests states CONST_TEST_MAP_KEYS tests: map membership on a map
	// whose keys are all made from constants, but not all constants.
	MapKeyTests bool
	// MapFieldGroups proves the key set of a map field together with every
	// other map field that the same new map is stored into: the key set of
	// each is the union over the group (see groupKeys). Without it, a map
	// stored into two fields has no known key set.
	MapFieldGroups bool
	// ClosedSources states FACT_CLOSED_SOURCES: the endpoints of this file
	// list the closed parts of their source parameters (Endpoint.closed), so
	// an endpoint without them has none.
	ClosedSources bool
	// Panics, when not nil, states the way of a value from a panic to the
	// recover that gets it (see panics.go).
	Panics *Panics
	// Library, when not nil, states the calls of the methods of the program
	// that library functions make (see libcalls.go).
	Library *LibraryCalls
	// Requests states FACT_REQUESTS: the contracts of HTTP calls and of Kafka
	// calls, and the parts of the requests on both sides (see requests.go).
	Requests bool
	// Topics, with Requests, knows the topics of the callbacks for messages.
	Topics *flow.TopicIndex
	// Senders, with Requests, knows what the functions send for their callers
	// (see senders.go).
	Senders *Senders
	// API, when not nil, knows the gRPC methods that a call goes to.
	API *grpcapi.Index
	// Interceptors: a gRPC server interceptor is an entry point of its own (see
	// interceptors.go).
	Interceptors bool
	// HasRecord reports whether a function has a record of its own. When it is
	// set, a library function that is used as a value gets one too (see
	// valueIID), and a call of a package variable that always holds one
	// function is a call of this function.
	HasRecord func(*ssa.Function) bool
	// LibraryValues counts these records, LibraryFailed says which ones could
	// not be made.
	LibraryValues int
	LibraryFailed []string
	library       []libraryValue
	libraryIdx    map[*ssa.Function]int // into library
	// StepOrder states FACT_ORDER: the blocks of each function, and the place
	// of each call between the steps.
	StepOrder bool
	// Checks states FACT_CHECKS, with StepOrder: what the branches of a
	// function tell, and how it can end.
	Checks bool
	// Characters gives a byte and a rune the class of a text (see isCharacter).
	Characters bool
	// RemoteSites states FACT_REMOTE_SITES: Site.remote on each site that
	// goes to another service through a generated client (SiteCallee.Remote).
	RemoteSites bool
	// RemoteSiteCount counts the sites given Site.remote.
	RemoteSiteCount int

	Analysed, None        int
	Duplicates, Conflicts int
	// ConflictSymbols holds the symbol of each Conflicts function: the
	// functions that compete for an iid with another content.
	ConflictSymbols []string
	// Dep marks the Flow IR of dependency functions (--flow-ir-deps). Its
	// functions count towards the callee iids of other packages only when
	// their body is analysed: a call site then links to a body, never to a
	// record that says BODY_NONE (which would change nothing for the reader —
	// the callee name still decides — but would turn an empty callee iid into
	// a non-empty one).
	Dep bool
	// DeadBlocks counts the blocks that the compiler IR proves cannot run:
	// they give no nodes, steps or sites.
	DeadBlocks int
}

type pendingSite struct {
	site    *flowirpb.Site
	targets []pendingTarget
}

type pendingTarget struct {
	iid    []byte
	symbol uint32 // index into strings
	recv   uint32 // index into types
}

type calleeKey struct {
	iid    string
	symbol uint32
	recv   uint32
}

type concreteType struct {
	idx   uint32 // its entry in the type table
	named *types.Named
}

type fieldKey struct {
	owner uint32
	name  string
}

// NewPackage starts the Flow IR of the package file with the given key.
func NewPackage(key, frontendVersion string) *Package {
	return &Package{
		pb: &flowirpb.FlowPackage{
			Manifest: &flowirpb.Manifest{
				SchemaVersion:   SchemaVersion,
				Frontend:        "go",
				FrontendVersion: frontendVersion,
				Facts:           append([]flowirpb.FactKind(nil), Facts...),
			},
			Package: key,
			Types:   []string{""},
			Consts:  []string{""},
			Strings: []string{""},
			Callees: []*flowirpb.Callee{{}},
		},
		typeIdx:        map[string]uint32{"": 0},
		typeOf:         map[uint32]types.Type{},
		originOf:       map[uint32]types.Type{},
		mapKeys:        map[any]*keySet{},
		fixedLists:     map[*ssa.Global]*fixedList{},
		presentGlobals: map[*ssa.Global][]*ssa.Const{},
		pkgFuncs:       map[*ssa.Package][]*ssa.Function{},
		errors:         map[*ssa.Global]bool{},
		fieldIdx:       map[fieldKey]uint32{},
		messageDepths:  map[uint32]int{},
		constIdx:       map[string]uint32{"": 0},
		stringIdx:      map[string]uint32{"": 0},
		calleeIdx:      map[calleeKey]uint32{},
		concrete:       map[string]concreteType{},
		noted:          map[uint32]bool{},
		funcIdx:        map[string]int{},
	}
}

// AddEndpoint states that outside callers enter the function with this iid
// through the given parameters (numbered as NODE_PARAM). An empty list is a
// valid entry — the handler is an entry from outside even when it takes no
// request parameter (a client-stream gRPC handler, say). The same entry given
// twice counts once.
func (p *Package) AddEndpoint(iid []byte, kind, contract string, params []uint32) {
	p.addEndpoint(iid, &flowirpb.Endpoint{Kind: p.str(kind), Contract: p.str(contract), Params: append([]uint32(nil), params...)})
}

// Closed is a part of a source parameter that can only hold a value of a
// closed set: parameter Param (numbered as NODE_PARAM), reached by Steps.
type Closed struct {
	Param uint32
	Steps []ClosedStep
}

// ClosedStep is field Field of struct type Owner, a slice or array element
// (Elem), or the value behind a pointer to a value that is not a struct
// (Deref). A pointer to a struct is followed without a step.
type ClosedStep struct {
	Owner types.Type
	Field int
	Elem  bool
	Deref bool
}

// AddClosedEndpoint is AddEndpoint with the closed parts of the parameters,
// as fn (the function entered) sees their types; field steps name the same
// field entries as field reads in fn. A part whose steps cannot be written is
// left out.
func (p *Package) AddClosedEndpoint(fn *ssa.Function, iid []byte, kind, contract string, params []uint32, closed []Closed, args []Argument) {
	p.messages(fn, fn.Signature)
	e := &flowirpb.Endpoint{Kind: p.str(kind), Contract: p.str(contract), Params: append([]uint32(nil), params...)}
	for _, c := range closed {
		cp := &flowirpb.ClosedPath{Param: c.Param}
		ok := true
		for _, s := range c.Steps {
			switch {
			case s.Elem:
				cp.Path = append(cp.Path, cElem())
			case s.Deref:
				cp.Path = append(cp.Path, cDeref())
			default:
				st, isStruct := s.Owner.Underlying().(*types.Struct)
				if !isStruct || s.Field < 0 || s.Field >= st.NumFields() {
					ok = false
					break
				}
				owner := p.typeEntry(fn, s.Owner)
				cp.Path = append(cp.Path, cField(p.field(owner, st.Field(s.Field).Name(), wireName(st.Field(s.Field), st.Tag(s.Field)))))
			}
		}
		if ok {
			e.Closed = append(e.Closed, cp)
		}
	}
	if p.Requests {
		e.Requests = p.argumentParts(fn, args)
	}
	sort.Slice(e.Closed, func(i, j int) bool {
		a, b := e.Closed[i], e.Closed[j]
		if a.Param != b.Param {
			return a.Param < b.Param
		}
		return string(detBytes(a)) < string(detBytes(b))
	})
	p.addEndpoint(iid, e)
}

func detBytes(m proto.Message) []byte {
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	return b
}

func (p *Package) addEndpoint(iid []byte, e *flowirpb.Endpoint) {
	if p.endpoints == nil {
		p.endpoints = map[string][]*flowirpb.Endpoint{}
	}
	k := IID(iid)
	for _, o := range p.endpoints[k] {
		if proto.Equal(o, e) {
			return
		}
	}
	p.endpoints[k] = append(p.endpoints[k], e)
}

// Resolve completes the facts that need every function of the run: it gives
// each call target the iid of its function, or "" when no package in pkgs has
// a function record for it, and puts each endpoint on its function. Call it
// once all functions are added, before Marshal.
func (p *Package) Resolve(pkgs ...*Package) {
	known := map[string]bool{}
	for _, q := range pkgs {
		for _, f := range q.pb.Functions {
			if q.Dep && f.Body != flowirpb.BodyState_BODY_ANALYSED {
				continue
			}
			known[f.Iid] = true
		}
	}
	for _, ps := range p.targets {
		for _, t := range ps.targets {
			id := IID(t.iid)
			if !known[id] {
				id = ""
			}
			ps.site.Targets = append(ps.site.Targets, p.callee(id, t.symbol, t.recv))
		}
	}
	p.targets = nil
	for _, f := range p.pb.Functions {
		eps := p.endpoints[f.Iid]
		sort.Slice(eps, func(i, j int) bool { return p.endpointLess(eps[i], eps[j]) })
		f.Endpoints = eps
	}
}

// AddImplements states, for each named type with methods that this package
// uses (a node has the type, or a call has it as receiver), which of the given
// interfaces it satisfies. The caller gives the interfaces that are declared
// outside the analysed scope; an interface with no method, a generic one and a
// constraint are left out here. Call it once, after all functions are added.
func (p *Package) AddImplements(ifaces []*types.Named) {
	var us []*types.Named
	for _, n := range ifaces {
		if it, ok := n.Underlying().(*types.Interface); ok && it.NumMethods() > 0 && it.IsMethodSet() && n.TypeParams().Len() == 0 {
			us = append(us, n)
		}
	}
	keys := make([]string, 0, len(p.concrete))
	for k := range p.concrete {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	cs := make([]*types.Named, len(keys))
	for i, k := range keys {
		cs[i] = p.concrete[k].named
	}
	p.pb.Implements = nil
	for _, pr := range satisfaction.Match(cs, us) {
		p.pb.Implements = append(p.pb.Implements, &flowirpb.Implements{
			Type:  p.concrete[pr.TypeKey].idx,
			Iface: p.str(pr.IfaceKey),
		})
	}
}

func (p *Package) endpointLess(a, b *flowirpb.Endpoint) bool {
	if ka, kb := p.pb.Strings[a.Kind], p.pb.Strings[b.Kind]; ka != kb {
		return ka < kb
	}
	if ca, cb := p.pb.Strings[a.Contract], p.pb.Strings[b.Contract]; ca != cb {
		return ca < cb
	}
	if pa, pb := fmt.Sprint(a.Params), fmt.Sprint(b.Params); pa != pb {
		return pa < pb
	}
	return string(detBytes(a)) < string(detBytes(b))
}

// Marshal is the deterministic wire form.
func (p *Package) Marshal() ([]byte, error) {
	p.setTextFree()
	p.setIfaceMethods()
	if p.ClosedSources {
		p.addFact(flowirpb.FactKind_FACT_CLOSED_SOURCES)
	}
	if p.StepOrder {
		p.addFact(flowirpb.FactKind_FACT_ORDER)
	}
	if p.StepOrder && p.Checks {
		p.addFact(flowirpb.FactKind_FACT_CHECKS)
	}
	if p.Requests {
		p.addFact(flowirpb.FactKind_FACT_REQUESTS)
	}
	if p.RemoteSites {
		p.addFact(flowirpb.FactKind_FACT_REMOTE_SITES)
	}
	if p.Printf != nil {
		p.addFact(flowirpb.FactKind_FACT_FORMAT_VERBS)
	}
	return proto.MarshalOptions{Deterministic: true}.Marshal(p.pb)
}

// Proto is the message built so far.
func (p *Package) Proto() *flowirpb.FlowPackage {
	p.setTextFree()
	p.setIfaceMethods()
	if p.ClosedSources {
		p.addFact(flowirpb.FactKind_FACT_CLOSED_SOURCES)
	}
	if p.StepOrder {
		p.addFact(flowirpb.FactKind_FACT_ORDER)
	}
	if p.StepOrder && p.Checks {
		p.addFact(flowirpb.FactKind_FACT_CHECKS)
	}
	if p.Requests {
		p.addFact(flowirpb.FactKind_FACT_REQUESTS)
	}
	if p.RemoteSites {
		p.addFact(flowirpb.FactKind_FACT_REMOTE_SITES)
	}
	if p.Printf != nil {
		p.addFact(flowirpb.FactKind_FACT_FORMAT_VERBS)
	}
	return p.pb
}

// setTextFree states which type table entries name a type whose values can
// hold no text (see textFree), as a sorted list of indices, when TextFree is
// set: an engine that does not know FACT_TEXT_FREE_TYPES refuses the file.
func (p *Package) setTextFree() {
	if !p.TextFree {
		return
	}
	if !hasFactKind(p.pb.Manifest, flowirpb.FactKind_FACT_TEXT_FREE_TYPES) {
		p.pb.Manifest.Facts = append(p.pb.Manifest.Facts, flowirpb.FactKind_FACT_TEXT_FREE_TYPES)
	}
	var out []uint32
	for i, t := range p.typeOf {
		if textFree(t) && !(p.Characters && holdsCharacters(t)) {
			out = append(out, i)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a] < out[b] })
	p.pb.TextFreeTypes = out
}

// setIfaceMethods states, when IfaceMethods is set, the method set of every
// type table entry that is an interface with at least one method (embedded
// interfaces flattened; a type parameter is not an interface type here): the
// name of each method and its signature in the identity form
// (hash.SignatureString: full package paths, aliases resolved, parameter names
// dropped), sorted by that text; the entries sorted by type index.
func (p *Package) setIfaceMethods() {
	if !p.IfaceMethods {
		return
	}
	p.addFact(flowirpb.FactKind_FACT_IFACE_METHODS)
	var out []*flowirpb.IfaceMethods
	for i := uint32(1); i < uint32(len(p.pb.Types)); i++ {
		t := p.typeOf[i]
		if t == nil {
			t = p.originOf[i]
		}
		if t == nil {
			continue
		}
		if _, ok := types.Unalias(t).(*types.TypeParam); ok {
			continue
		}
		iface, ok := t.Underlying().(*types.Interface)
		if !ok || iface.NumMethods() == 0 {
			continue
		}
		ms := make([]string, 0, iface.NumMethods())
		for j := 0; j < iface.NumMethods(); j++ {
			m := iface.Method(j)
			sig, _ := m.Type().(*types.Signature)
			if sig == nil {
				continue
			}
			ms = append(ms, m.Name()+strings.TrimPrefix(hash.SignatureString(sig), "func"))
		}
		sort.Strings(ms)
		e := &flowirpb.IfaceMethods{Type: i}
		for _, m := range ms {
			e.Methods = append(e.Methods, p.str(m))
		}
		out = append(out, e)
	}
	p.pb.IfaceMethods = out
}

// addFact states a fact kind in the manifest. FACT_CONST_TESTS enters it with
// the first constant test: the kind says "tests are stated here".
func (p *Package) addFact(k flowirpb.FactKind) {
	if !hasFactKind(p.pb.Manifest, k) {
		p.pb.Manifest.Facts = append(p.pb.Manifest.Facts, k)
	}
}

func hasFactKind(m *flowirpb.Manifest, k flowirpb.FactKind) bool {
	for _, f := range m.GetFacts() {
		if f == k {
			return true
		}
	}
	return false
}

// typeEntry is the type table entry of t, written as seen from fn; the first
// Go type written under a string is the one its text_free_types bit is about.
func (p *Package) typeEntry(fn *ssa.Function, t types.Type) uint32 {
	t = named(t)
	i := p.typ(typeString(fn, t))
	if _, ok := p.typeOf[i]; !ok && t != nil {
		p.typeOf[i] = t
	}
	return i
}

// named is the type that an alias stands for, also behind a pointer. A struct
// with two names is one struct, and its fields are the same fields.
func named(t types.Type) types.Type {
	if t == nil {
		return nil
	}
	t = types.Unalias(t)
	if p, ok := t.(*types.Pointer); ok {
		if e := named(p.Elem()); e != p.Elem() {
			return types.NewPointer(e)
		}
	}
	return t
}

func (p *Package) typ(s string) uint32 {
	if i, ok := p.typeIdx[s]; ok {
		return i
	}
	i := uint32(len(p.pb.Types))
	p.pb.Types = append(p.pb.Types, s)
	p.typeIdx[s] = i
	return i
}

// str is the index of s in the string table.
func (p *Package) str(s string) uint32 {
	if i, ok := p.stringIdx[s]; ok {
		return i
	}
	i := uint32(len(p.pb.Strings))
	p.pb.Strings = append(p.pb.Strings, s)
	p.stringIdx[s] = i
	return i
}

// callee is the index of a callee entry; equal entries are one.
func (p *Package) callee(iid string, symbol, recv uint32) uint32 {
	k := calleeKey{iid, symbol, recv}
	if i, ok := p.calleeIdx[k]; ok {
		return i
	}
	i := uint32(len(p.pb.Callees))
	p.pb.Callees = append(p.pb.Callees, &flowirpb.Callee{Iid: iid, Symbol: symbol, ReceiverType: recv})
	p.calleeIdx[k] = i
	return i
}

func (p *Package) konst(s string) uint32 {
	if i, ok := p.constIdx[s]; ok {
		return i
	}
	i := uint32(len(p.pb.Consts))
	p.pb.Consts = append(p.pb.Consts, s)
	p.constIdx[s] = i
	return i
}

func (p *Package) field(owner uint32, name, wire string) uint32 {
	k := fieldKey{owner, name}
	if i, ok := p.fieldIdx[k]; ok {
		return i
	}
	i := uint32(len(p.pb.Fields))
	p.pb.Fields = append(p.pb.Fields, &flowirpb.FieldDef{OwnerType: owner, Name: name, Wire: wire})
	p.fieldIdx[k] = i
	return i
}

// IID is the string form of a function iid in Flow IR.
func IID(b []byte) string { return fmt.Sprintf("%x", b) }

// wireName is the identity a field has on the wire: its protobuf field number
// or, failing that, its JSON key, or its name in a form, a query, a path or a
// header. "json:" without a key means that JSON leaves
// the field out. An embedded struct is not left out: JSON shows its fields.
func wireName(f *types.Var, tag string) string {
	st := reflect.StructTag(tag)
	if pb := st.Get("protobuf"); pb != "" {
		parts := strings.Split(pb, ",")
		if len(parts) > 1 {
			if n, err := strconv.Atoi(parts[1]); err == nil && n >= 0 {
				return "pb:" + parts[1]
			}
		}
	}
	js := st.Get("json")
	if js == "-" || !f.Exported() && !f.Embedded() {
		return "json:"
	}
	if name := strings.Split(js, ",")[0]; name != "" {
		return "json:" + name
	}
	if name := otherTag(st); name != "" && js == "" {
		return "json:" + name
	}
	return ""
}

var errorType = types.Universe.Lookup("error").Type()

// classify is the type class of t, by go/types. A type the frontend cannot
// place is opaque.
func classify(t types.Type) flowirpb.TypeClass {
	if t == nil {
		return flowirpb.TypeClass_TYPE_OPAQUE
	}
	if types.Identical(t, errorType) {
		return flowirpb.TypeClass_TYPE_ERROR
	}
	if n, ok := t.(*types.Named); ok {
		if o := n.Obj(); o != nil && o.Pkg() != nil && o.Pkg().Path() == "context" && o.Name() == "Context" {
			return flowirpb.TypeClass_TYPE_CONTEXT
		}
	}
	switch u := t.Underlying().(type) {
	case *types.Basic:
		switch {
		case u.Info()&types.IsString != 0:
			return flowirpb.TypeClass_TYPE_STRING
		case u.Info()&types.IsBoolean != 0:
			return flowirpb.TypeClass_TYPE_BOOL
		case u.Info()&types.IsNumeric != 0:
			return flowirpb.TypeClass_TYPE_NUMBER
		}
		return flowirpb.TypeClass_TYPE_OPAQUE
	case *types.Struct:
		return flowirpb.TypeClass_TYPE_STRUCT
	case *types.Slice:
		if b, ok := u.Elem().Underlying().(*types.Basic); ok && b.Kind() == types.Byte {
			return flowirpb.TypeClass_TYPE_BYTES
		}
		return flowirpb.TypeClass_TYPE_COLLECTION
	case *types.Array, *types.Chan:
		return flowirpb.TypeClass_TYPE_COLLECTION
	case *types.Map:
		return flowirpb.TypeClass_TYPE_MAP
	case *types.Signature:
		return flowirpb.TypeClass_TYPE_FUNCTION
	case *types.Interface:
		return flowirpb.TypeClass_TYPE_INTERFACE
	case *types.Pointer:
		if _, ok := u.Elem().Underlying().(*types.Struct); ok {
			return flowirpb.TypeClass_TYPE_STRUCT_POINTER
		}
		return flowirpb.TypeClass_TYPE_POINTER
	}
	return flowirpb.TypeClass_TYPE_OPAQUE
}

// classOf is the type class of t in the facts.
func (p *Package) classOf(t types.Type) flowirpb.TypeClass {
	if p.Characters && isCharacter(t) {
		return flowirpb.TypeClass_TYPE_STRING
	}
	return classify(t)
}

// ptrRecord reports whether t is a pointer to a record (see isRecord): such a
// value is an object, and its copies are the same object.
func ptrRecord(t types.Type) bool {
	if t == nil {
		return false
	}
	p, ok := t.Underlying().(*types.Pointer)
	return ok && isRecord(p.Elem())
}

// isRecord reports whether a value of type t is made of parts that have their
// own address: a struct or an array.
func isRecord(t types.Type) bool {
	if t == nil {
		return false
	}
	switch t.Underlying().(type) {
	case *types.Struct, *types.Array:
		return true
	}
	return false
}

// elemOf is the pointee type of a pointer type, nil for any other type.
func elemOf(t types.Type) types.Type {
	if t == nil {
		return nil
	}
	if p, ok := t.Underlying().(*types.Pointer); ok {
		return p.Elem()
	}
	return nil
}

func isStruct(t types.Type) bool {
	if t == nil {
		return false
	}
	_, ok := t.Underlying().(*types.Struct)
	return ok
}

func typeString(fn *ssa.Function, t types.Type) string {
	if t == nil {
		return ""
	}
	return hash.TypeStringIn(fn, t)
}

// receiver is the type table entry for the receiver type of a method callee:
// the concrete type, without the pointer star.
func (p *Package) receiver(fn *ssa.Function, t types.Type) uint32 {
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	idx := p.typeEntry(fn, t)
	p.noteConcrete(fn, idx, t)
	return idx
}

// noteConcrete remembers t, the type that has entry idx in the type table, as a
// left side of the implements relation when it is a named type with methods.
// A pointer to such a type stands for the type, which gets its own entry.
func (p *Package) noteConcrete(fn *ssa.Function, idx uint32, t types.Type) {
	if p.noted[idx] {
		return
	}
	p.noted[idx] = true
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	n, ok := t.(*types.Named)
	if !ok || n.TypeParams().Len() > n.TypeArgs().Len() {
		return
	}
	if _, isIface := n.Underlying().(*types.Interface); isIface {
		return
	}
	if types.NewMethodSet(types.NewPointer(n)).Len() == 0 {
		return
	}
	k := satisfaction.TypeKey(n)
	if _, ok := p.concrete[k]; !ok {
		p.concrete[k] = concreteType{idx: p.typeEntry(fn, n), named: n}
	}
}
