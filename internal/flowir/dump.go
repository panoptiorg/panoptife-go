package flowir

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// Read parses a Flow IR file.
func Read(blob []byte) (*fpb.FlowPackage, error) {
	p := &fpb.FlowPackage{}
	if err := proto.Unmarshal(blob, p); err != nil {
		return nil, err
	}
	return p, nil
}

// JSON is the file as indented JSON with the field names of the schema.
func JSON(p *fpb.FlowPackage) ([]byte, error) {
	return protojson.MarshalOptions{Multiline: true, Indent: "  ", UseProtoNames: true}.Marshal(p)
}

// partText writes a part of a parameter: "1.f:Recv *api.Order".
func partText(p *fpb.FlowPackage, m *fpb.MessagePart) string {
	text := strconv.Itoa(int(m.Param))
	if m.Result {
		text = "result"
	}
	for _, c := range m.Path {
		text += "." + contentText(p, c)
	}
	text += " " + p.Types[m.Type]
	if m.Place != 0 {
		text += " in " + p.Strings[m.Place]
		for _, name := range m.Names {
			text += "." + p.Strings[name]
		}
	}
	if m.Contract != 0 {
		text += " of " + p.Strings[m.Contract]
	}
	return text
}

func contentText(p *fpb.FlowPackage, c *fpb.Content) string {
	switch x := c.GetC().(type) {
	case *fpb.Content_Field:
		f := p.Fields[x.Field]
		return fmt.Sprintf("field(%s.%s)", p.Types[f.OwnerType], f.Name)
	case *fpb.Content_Element:
		return "element"
	case *fpb.Content_MapValue:
		return "map_value"
	case *fpb.Content_MapValueAt:
		return fmt.Sprintf("map_value_at(%q)", p.Consts[x.MapValueAt])
	case *fpb.Content_MapKey:
		return "map_key"
	case *fpb.Content_Deref:
		return "deref"
	case *fpb.Content_Unknown:
		return "unknown"
	case *fpb.Content_Capture:
		return fmt.Sprintf("capture(%d)", x.Capture)
	}
	return ""
}

func short(s, prefix string) string { return strings.TrimPrefix(s, prefix) }

// Text is a stable, line-per-fact rendering of the file.
func Text(p *fpb.FlowPackage) string {
	var sb strings.Builder
	m := p.Manifest
	var facts []string
	for _, f := range m.GetFacts() {
		facts = append(facts, short(f.String(), "FACT_"))
	}
	fmt.Fprintf(&sb, "package %s schema=%d frontend=%s %s facts=%s\n", p.Package, m.GetSchemaVersion(), m.GetFrontend(), m.GetFrontendVersion(), strings.Join(facts, ","))
	for _, f := range p.Functions {
		fmt.Fprintf(&sb, "function %s %s", f.Iid, short(f.Body.String(), "BODY_"))
		if f.Symbol != 0 {
			fmt.Fprintf(&sb, " %s %s:%d", p.Strings[f.Symbol], p.Strings[f.File], f.Line)
		}
		sb.WriteString("\n")
		for _, e := range f.Endpoints {
			fmt.Fprintf(&sb, "  endpoint %s %q params=%v", p.Strings[e.Kind], p.Strings[e.Contract], e.Params)
			for _, r := range e.Requests {
				fmt.Fprintf(&sb, " request=%s", partText(p, r))
			}
			if e.Answer != nil {
				fmt.Fprintf(&sb, " answer=%s", partText(p, e.Answer))
			}
			sb.WriteString("\n")
		}
		for i, n := range f.Nodes {
			fmt.Fprintf(&sb, "  node %d %s", i, short(n.Kind.String(), "NODE_"))
			switch n.Kind {
			case fpb.NodeKind_NODE_PARAM, fpb.NodeKind_NODE_RETURN:
				fmt.Fprintf(&sb, "[%d]", n.Index)
			case fpb.NodeKind_NODE_RESULT, fpb.NodeKind_NODE_ARG:
				fmt.Fprintf(&sb, "[site %d, %d]", n.Site, n.Index)
			case fpb.NodeKind_NODE_CONST:
				fmt.Fprintf(&sb, " %q", p.Consts[n.ConstText])
			case fpb.NodeKind_NODE_FUNC_REF:
				fmt.Fprintf(&sb, " %s", n.Func)
			case fpb.NodeKind_NODE_GLOBAL:
				fmt.Fprintf(&sb, " %s", n.Symbol)
			}
			fmt.Fprintf(&sb, " %s %q", short(n.TypeClass.String(), "TYPE_"), p.Types[n.Type])
			if n.Line != 0 {
				fmt.Fprintf(&sb, " %d:%d", n.Line, n.Col)
			}
			sb.WriteString("\n")
		}
		for _, s := range f.Steps {
			fmt.Fprintf(&sb, "  step %d -> %d %s", s.From, s.To, short(s.Op.String(), "OP_"))
			switch s.Op {
			case fpb.Op_OP_LOAD, fpb.Op_OP_STORE:
				fmt.Fprintf(&sb, " %s", contentText(p, s.Content))
			case fpb.Op_OP_DERIVE:
				fmt.Fprintf(&sb, " %s", short(s.How.String(), "DERIVE_"))
			}
			if g := s.Guard; g != nil && g.Test != 0 {
				fmt.Fprintf(&sb, " guard(test %d, %s)", g.Test, short(g.Outcome.String(), "OUTCOME_"))
			} else if g != nil {
				fmt.Fprintf(&sb, " guard(site %d, result %d, %s, arg %d)", g.Site, g.Result, short(g.Outcome.String(), "OUTCOME_"), g.Arg)
			}
			if s.Clear != nil {
				fmt.Fprintf(&sb, " clear %s", contentText(p, s.Clear))
			}
			if len(s.DeclTypes) > 0 {
				names := make([]string, len(s.DeclTypes))
				for i, t := range s.DeclTypes {
					names[i] = p.Types[t]
				}
				fmt.Fprintf(&sb, " decl=[%s]", strings.Join(names, ","))
			}
			if s.Line != 0 {
				fmt.Fprintf(&sb, " @%d:%d", s.Line, s.Col)
			}
			sb.WriteString("\n")
		}
		for _, s := range f.Same {
			fmt.Fprintf(&sb, "  same %d %d\n", s.A, s.B)
		}
		for i, t := range f.Tests {
			neg := ""
			if t.Negated {
				neg = " negated"
			}
			fmt.Fprintf(&sb, "  test %d %s result=%d value=%d consts=%v%s\n", i+1, short(t.Kind.String(), "CONST_TEST_"), t.Result, t.Value, t.Consts, neg)
		}
		for i, s := range f.Sites {
			fmt.Fprintf(&sb, "  site %d cgf=%d %s %s", i, s.CgfSite, short(s.Kind.String(), "SITE_"), short(s.Dispatch.String(), "DISPATCH_"))
			if s.Dispatch == fpb.Dispatch_DISPATCH_FUNC_VALUE {
				fmt.Fprintf(&sb, "(%d)", s.FuncValue)
			}
			fmt.Fprintf(&sb, " receiver=%v args=%v results=%v", s.HasReceiver, s.Args, s.Results)
			if s.Line != 0 {
				fmt.Fprintf(&sb, " %d:%d", s.Line, s.Col)
			}
			if s.Rpc != 0 {
				fmt.Fprintf(&sb, " rpc=%s", p.Strings[s.Rpc])
			}
			if s.Host != 0 {
				fmt.Fprintf(&sb, " host=%s", p.Strings[s.Host])
			}
			if s.Answer != 0 {
				fmt.Fprintf(&sb, " answer=%q", p.Types[s.Answer])
			}
			if s.Stated {
				sb.WriteString(" stated")
			}
			if s.Callee != 0 {
				fmt.Fprintf(&sb, " callee=%s", p.Strings[s.Callee])
			}
			sb.WriteString("\n")
			for _, m := range s.Request {
				fmt.Fprintf(&sb, "    request %s\n", partText(p, m))
			}
			for _, m := range s.Response {
				fmt.Fprintf(&sb, "    response %s\n", partText(p, m))
			}
			for _, ti := range s.Targets {
				t := p.Callees[ti]
				fmt.Fprintf(&sb, "    target %q %s", t.Iid, p.Strings[t.Symbol])
				if t.ReceiverType != 0 {
					fmt.Fprintf(&sb, " receiver=%s", p.Types[t.ReceiverType])
				}
				sb.WriteString("\n")
			}
		}
	}
	for _, im := range p.Implements {
		fmt.Fprintf(&sb, "implements %s %s\n", p.Types[im.Type], p.Strings[im.Iface])
	}
	for _, t := range p.TextFreeTypes {
		fmt.Fprintf(&sb, "text-free %s\n", p.Types[t])
	}
	return sb.String()
}

// Count is the number of occurrences of each fact kind in p. A kind with no
// occurrence is still listed.
func Count(p *fpb.FlowPackage) map[fpb.FactKind]int {
	c := map[fpb.FactKind]int{}
	for k := range fpb.FactKind_name {
		if k != 0 {
			c[fpb.FactKind(k)] = 0
		}
	}
	for _, f := range p.Functions {
		if f.Symbol != 0 {
			c[fpb.FactKind_FACT_FUNCTIONS]++
		}
		c[fpb.FactKind_FACT_ENDPOINTS] += len(f.Endpoints)
		for _, s := range f.Sites {
			if s.Callee != 0 || len(s.Targets) > 0 {
				c[fpb.FactKind_FACT_CALL_TARGETS]++
			}
		}
		for _, n := range f.Nodes {
			if n.TypeClass != fpb.TypeClass_TYPE_OPAQUE {
				c[fpb.FactKind_FACT_TYPES]++
			}
			if n.TypeClass == fpb.TypeClass_TYPE_STRUCT_POINTER {
				c[fpb.FactKind_FACT_STRUCT_POINTERS]++
			}
			switch n.Kind {
			case fpb.NodeKind_NODE_RESULT:
				c[fpb.FactKind_FACT_RESULT_COMPONENTS]++
			case fpb.NodeKind_NODE_CONST:
				c[fpb.FactKind_FACT_CONSTS]++
			case fpb.NodeKind_NODE_FUNC_REF:
				c[fpb.FactKind_FACT_FUNC_REFS]++
			case fpb.NodeKind_NODE_GLOBAL:
				c[fpb.FactKind_FACT_GLOBALS]++
			}
		}
		for _, s := range f.Steps {
			if s.Op == fpb.Op_OP_LOAD || s.Op == fpb.Op_OP_STORE {
				c[fpb.FactKind_FACT_STORE_LOAD]++
				if _, ok := s.Content.GetC().(*fpb.Content_MapValueAt); ok {
					c[fpb.FactKind_FACT_MAP_KEYS]++
				}
			}
			if s.Clear != nil {
				c[fpb.FactKind_FACT_CLEARS]++
			}
			if s.Guard != nil {
				c[fpb.FactKind_FACT_GUARDS]++
			}
			if len(s.DeclTypes) > 0 {
				c[fpb.FactKind_FACT_DECL_TYPES]++
			}
			if s.Line != 0 {
				c[fpb.FactKind_FACT_ACCESS_POSITIONS]++
			}
		}
		c[fpb.FactKind_FACT_CONST_TESTS] += len(f.Tests)
		c[fpb.FactKind_FACT_SAME] += len(f.Same)
	}
	c[fpb.FactKind_FACT_IMPLEMENTS] += len(p.Implements)
	c[fpb.FactKind_FACT_TEXT_FREE_TYPES] += len(p.TextFreeTypes)
	return c
}

// CountText renders Count, one kind per line in the order of the schema.
func CountText(c map[fpb.FactKind]int) string {
	var ks []int
	for k := range c {
		ks = append(ks, int(k))
	}
	sort.Ints(ks)
	var sb strings.Builder
	for _, k := range ks {
		fmt.Fprintf(&sb, "%s %d\n", short(fpb.FactKind(k).String(), "FACT_"), c[fpb.FactKind(k)])
	}
	return sb.String()
}

// Sizes is the wire size, in bytes, of each part of the file: the entries of
// the tables and, over all functions, the nodes, steps and sites. "functions"
// is what the function records hold besides those (identity, same pairs,
// endpoints), "header" the manifest and the package key. Each entry counts with its tag and length.
func Sizes(p *fpb.FlowPackage) map[string]int {
	s := map[string]int{}
	text := func(x string) int { return 1 + protowire.SizeVarint(uint64(len(x))) + len(x) }
	msg := func(m proto.Message) int {
		n := proto.Size(m)
		return 1 + protowire.SizeVarint(uint64(n)) + n
	}
	for _, x := range p.Strings {
		s["strings"] += text(x)
	}
	for _, x := range p.Types {
		s["types"] += text(x)
	}
	for _, x := range p.Consts {
		s["consts"] += text(x)
	}
	for _, x := range p.Fields {
		s["fields"] += msg(x)
	}
	for _, x := range p.Callees {
		s["callees"] += msg(x)
	}
	for _, x := range p.Implements {
		s["implements"] += msg(x)
	}
	for _, f := range p.Functions {
		inner := 0
		for _, n := range f.Nodes {
			s["nodes"] += msg(n)
			inner += msg(n)
		}
		for _, st := range f.Steps {
			s["steps"] += msg(st)
			inner += msg(st)
		}
		for _, si := range f.Sites {
			s["sites"] += msg(si)
			inner += msg(si)
		}
		s["functions"] += msg(f) - inner
	}
	s["header"] = msg(p.Manifest) + text(p.Package)
	s["total"] = proto.Size(p)
	return s
}
