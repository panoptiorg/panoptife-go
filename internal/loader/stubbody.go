package loader

import (
	"go/types"
	"sync"
	"time"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
)

// stubBodies is a second SSA program that holds the bodies of the packages
// with a generated gRPC client stub file. The scope often leaves those
// packages out, so the main program has no body for their functions. The
// second program is used only to read a stub's body: nothing built in it
// reaches the call graph or the emitted output.
type stubBodies struct {
	once sync.Once
	prog *ssa.Program
	// withBody are the packages of prog that were created from syntax
	withBody map[*types.Package]*ssa.Package
	// built holds a build per package; took is the time spent
	mu    sync.Mutex
	built map[*types.Package]*stubBuild
	took  time.Duration
}

// stubBuild is the build of one package of the second program. ok is false
// when the build panicked: then none of the package's bodies is used.
type stubBuild struct {
	once sync.Once
	ok   bool
}

// StubBuilds is the number of stub packages that StubBody built outside
// the main program, and the time it spent.
func (l *Loaded) StubBuilds() (int, time.Duration) {
	l.stubs.mu.Lock()
	defer l.stubs.mu.Unlock()
	return len(l.stubs.built), l.stubs.took
}

// StubBody is the SSA function of f with its body: the one of the main
// program when it has a body there, otherwise the one of a second program
// that has the bodies of the packages with a generated gRPC client stub file.
// Nil when neither has a body.
func (l *Loaded) StubBody(f *types.Func) *ssa.Function {
	if fn := l.Prog.FuncValue(f); fn != nil && fn.Blocks != nil {
		return fn
	}
	if f.Pkg() == nil || len(l.pkgs) == 0 {
		return nil
	}
	sb := &l.stubs
	sb.once.Do(func() { l.createStubProgram() })
	sp := sb.withBody[f.Pkg()]
	if sp == nil {
		return nil
	}
	sb.mu.Lock()
	b := sb.built[sp.Pkg]
	if b == nil {
		b = &stubBuild{}
		sb.built[sp.Pkg] = b
	}
	sb.mu.Unlock()
	b.once.Do(func() {
		start := time.Now()
		defer func() {
			if recover() != nil {
				b.ok = false // a body that may be half built is not used
			}
			sb.mu.Lock()
			sb.took += time.Since(start)
			sb.mu.Unlock()
		}()
		sp.Build()
		b.ok = true
	})
	if !b.ok {
		return nil
	}
	fn := sb.prog.FuncValue(f)
	if fn == nil || fn.Blocks == nil {
		return nil
	}
	return fn
}

// createStubProgram creates the second program over the import closure of
// the packages with a gRPC client stub file. Those packages are created from
// syntax, so their bodies can be built; the others only from types.
func (l *Loaded) createStubProgram() {
	sb := &l.stubs
	sb.prog = ssa.NewProgram(l.Prog.Fset, ssa.InstantiateGenerics)
	sb.withBody = map[*types.Package]*ssa.Package{}
	sb.built = map[*types.Package]*stubBuild{}
	var stubPkgs []*packages.Package
	packages.Visit(l.pkgs, nil, func(p *packages.Package) {
		if p.Types == nil || p.TypesInfo == nil || len(p.Syntax) == 0 {
			return
		}
		for _, f := range p.Syntax {
			if l.grpcStubs[p.Fset.Position(f.Package).Filename] {
				stubPkgs = append(stubPkgs, p)
				return
			}
		}
	})
	if len(stubPkgs) == 0 {
		return
	}
	stub := map[*packages.Package]bool{}
	for _, p := range stubPkgs {
		stub[p] = true
	}
	packages.Visit(stubPkgs, nil, func(p *packages.Package) {
		if p.Types == nil {
			return
		}
		if stub[p] {
			sb.withBody[p.Types] = sb.prog.CreatePackage(p.Types, p.Syntax, p.TypesInfo, true)
			return
		}
		sb.prog.CreatePackage(p.Types, nil, nil, true)
	})
}
