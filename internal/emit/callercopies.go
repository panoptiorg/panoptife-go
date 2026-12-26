package emit

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"golang.org/x/tools/go/ssa"

	"github.com/panoptiorg/panoptife-go/internal/flowir"
	"github.com/panoptiorg/panoptife-go/internal/hash"
	"github.com/panoptiorg/panoptife-go/internal/loader"
	"github.com/panoptiorg/panoptife-go/internal/special"
)

// flowRecord is a function of the scope and what its Flow IR record needs.
type flowRecord struct {
	pkg       *flowir.Package
	fn        *ssa.Function
	info      flowir.FuncInfo
	sites     map[ssa.CallInstruction]uint32
	generated bool
}

// ReadNames gives the names of the built-in list and of the files, one name on
// each line: a package or a function of a library that only reads what its
// arguments lead to (special.Program.Reads). Text after # is a comment.
func ReadNames(builtin string, files []string) (map[string]bool, error) {
	texts := []string{builtin}
	for _, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		texts = append(texts, string(text))
	}
	names := map[string]bool{}
	for _, text := range texts {
		for line := range strings.Lines(text) {
			line, _, _ = strings.Cut(line, "#")
			if line = strings.TrimSpace(line); line != "" {
				names[line] = true
			}
		}
	}
	return names, nil
}

// ReadLibraryCalls reads the built-in list and the files with the calls that
// library functions make to methods of their arguments
// (flowir.ParseLibraryCalls).
func ReadLibraryCalls(builtin string, files []string) (*flowir.LibraryCalls, error) {
	var all strings.Builder
	all.WriteString(builtin)
	all.WriteByte('\n')
	for _, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		if _, err := flowir.ParseLibraryCalls(string(text)); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		all.Write(text)
		all.WriteByte('\n')
	}
	return flowir.ParseLibraryCalls(all.String())
}

// A function gets up to copiesPerFunction copies. It gets more only when these
// copies, together with those of the functions with many copies that it calls,
// make the program at most a tenth bigger, or have at most copiesSize
// instructions.
const (
	copiesPerFunction = 16
	copiesSize        = 40000
)

// writeCallerCopies writes the Flow IR record of each function, and one more
// record for each set of callers whose arguments switch off a part of the
// function or say which method an interface call in it runs (see package
// special). A call with such arguments has the copy as its target, and a
// function literal that its maker configures in this way names the copy. A copy
// has the symbol, the file and the line of the function, and an own iid. The
// result gives the iids of the copies of each function whose record for all
// callers nothing uses: an entry from outside goes to them.
func writeCallerCopies(ld *loader.Loaded, records []flowRecord, iidOf flowir.IIDFunc, o Options) map[*ssa.Function][][]byte {
	byFn := make(map[*ssa.Function]*flowRecord, len(records))
	prog := special.Program{PerFunction: copiesPerFunction, Total: 1000 + len(records)/2, Keys: o.KeyCopies, Reads: o.Reads, Passive: ld.PassivePackages(o.MockPaths)}
	for _, q := range ld.InitPkgs {
		prog.Packages = append(prog.Packages, q.Pkg)
	}
	instructions := 0
	for i := range records {
		r := &records[i]
		if byFn[r.fn] == nil {
			byFn[r.fn] = r
			prog.Funcs = append(prog.Funcs, r.fn)
			for _, b := range r.fn.Blocks {
				instructions += len(b.Instrs)
			}
		}
	}
	prog.Size = max(copiesSize, instructions/10)
	// onlyThese: the targets are every method of the whole program that the
	// call can run. The record of the call says this only for a call with a
	// target in a library.
	only := map[ssa.CallInstruction]bool{}
	onlyThese := func(fn *ssa.Function, ci ssa.CallInstruction, targets []flowir.CallTarget) bool {
		if !ci.Common().IsInvoke() || len(targets) == 0 {
			return false
		}
		is, ok := only[ci]
		if !ok {
			fns := make([]*ssa.Function, 0, len(targets))
			for _, t := range targets {
				if t.Fn != nil {
					fns = append(fns, t.Fn)
				}
			}
			is = ld.Universe.Closed(ci.Common(), fn, funcPkg(fn), fns)
			only[ci] = is
		}
		return is
	}
	prog.Targets = func(fn *ssa.Function, ci ssa.CallInstruction) ([]*ssa.Function, bool) {
		r := byFn[fn]
		if r == nil {
			return nil, false
		}
		id, ok := r.sites[ci]
		if !ok {
			return nil, false
		}
		call := r.info.Calls[id]
		out := make([]*ssa.Function, len(call.Targets))
		for i, t := range call.Targets {
			if byFn[t.Fn] != nil {
				out[i] = t.Fn
			}
		}
		return out, call.Closed || ci.Common().StaticCallee() != nil && len(out) == 1 || onlyThese(fn, ci, call.Targets)
	}
	prog.Generated = func(fn *ssa.Function) bool { return byFn[fn].generated }
	if o.PanicValues {
		panics := flowir.FindPanics(prog.Funcs, func(fn *ssa.Function, ci ssa.CallInstruction) []*ssa.Function {
			targets, _ := prog.Targets(fn, ci)
			return targets
		})
		for i := range records {
			records[i].pkg.Panics = panics
		}
		fmt.Fprintf(os.Stderr, "panic-values: %d function(s) can end with a panic that carries data\n", panics.Len())
	}
	if o.LibraryCalls != nil {
		prog.Objects = o.LibraryCalls.Objects
	}
	all, copies, stats := special.Find(prog)
	write := func(c *special.Copy) {
		r := byFn[c.Fn]
		info := r.info
		if c.ID != "" {
			info.IID = copyIID(info.IID, c.ID)
		}
		if len(c.Calls)+len(c.Only) > 0 {
			info.Calls = maps.Clone(info.Calls)
		}
		for ci, fn := range c.Only {
			id := r.sites[ci]
			call := info.Calls[id]
			one := flowir.CallTarget{IID: iidOf(fn), Symbol: hash.FQN(fn), Fn: fn}
			if recv := fn.Signature.Recv(); recv != nil {
				one.Recv = recv.Type()
			}
			call.Targets, call.Closed = []flowir.CallTarget{one}, true
			info.Calls[id] = call
		}
		for ci, ts := range c.Calls {
			id := r.sites[ci]
			call := info.Calls[id]
			call.Targets = slices.Clone(call.Targets)
			for i, t := range ts {
				if t != nil {
					call.Targets[i].IID = copyIID(call.Targets[i].IID, t.ID)
				}
			}
			info.Calls[id] = call
		}
		part := flowir.Part{Taken: c.Taken, Keys: c.Keys, Types: c.Types, OnlyCopies: c.OnlyCopies}
		for mc, t := range c.Closures {
			if part.Closures == nil {
				part.Closures = map[*ssa.MakeClosure][]byte{}
			}
			part.Closures[mc] = copyIID(iidOf(t.Fn), t.ID)
		}
		if why := r.pkg.AddPart(c.Fn, info, r.sites, iidOf, part); why != "" {
			fmt.Fprintf(os.Stderr, "flowir: BODY_NONE %s: %s\n", info.Symbol, why)
		}
	}
	entered := map[*ssa.Function][][]byte{}
	for _, c := range all {
		write(c)
		if c.OnlyCopies {
			entered[c.Fn] = nil
		}
	}
	for _, c := range copies {
		write(c)
		if of, ok := entered[c.Fn]; ok {
			entered[c.Fn] = append(of, copyIID(byFn[c.Fn].info.IID, c.ID))
		}
	}
	fmt.Fprintf(os.Stderr, "caller-copies: %d function(s) have %d more record(s), %d call(s) go to them; a limit kept %d call(s) on the record for all callers; %d interface call(s) run one known method\n",
		stats.Functions, stats.Copies, stats.Calls, stats.Limited, stats.Methods)
	return entered
}

// copyIID is the iid of a copy of the function iid.
func copyIID(iid []byte, id string) []byte {
	h := sha256.New()
	h.Write(iid)
	h.Write([]byte("caller-copy\x00"))
	h.Write([]byte(id))
	return h.Sum(nil)
}
