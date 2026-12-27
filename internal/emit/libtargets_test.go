package emit

import (
	"slices"
	"strings"
	"testing"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

// dynamicSites spells each interface call and call of a function value in the
// function fn: the targets by name, and whether the list is complete.
func dynamicSites(t *testing.T, fir map[string]*fpb.FlowPackage, fn string) (targets []string, closed bool) {
	t.Helper()
	p := fir["example.com/libtargets"]
	if p == nil {
		t.Fatal("no Flow IR file")
	}
	for _, f := range p.Functions {
		if p.Strings[f.Symbol] != fn {
			continue
		}
		for _, s := range f.Sites {
			if len(s.Targets) == 0 || strings.HasPrefix(p.Strings[s.Callee], "context.") {
				continue
			}
			for _, i := range s.Targets {
				targets = append(targets, p.Strings[p.Callees[i].Symbol])
			}
			closed = s.Closed
		}
	}
	slices.Sort(targets)
	return targets, closed
}

// The Flow IR names the targets of an interface call in the standard library, so
// that the rules for them count. A type of the library that never gets into the
// interface (*sql.Conn) is no target, and nor is a method of a function type. A
// call of a function value gets no names: the engine follows the value. A call
// is closed when the targets are all that the program's types can run; else the
// entry for the interface method stays.
func TestStandardLibraryTargets(t *testing.T) {
	const pkg = "example.com/libtargets."
	_, fir := runFlowIR(t, Options{RepoDir: "testdata/libtargets", ClosedDispatch: true})
	for _, c := range []struct {
		name, fn string
		want     []string
		closed   bool
	}{
		{"one library type", "(" + pkg + "store).one", []string{"(*database/sql.DB).QueryRowContext", "(" + pkg + "querier).QueryRowContext"}, false},
		{"two library types", pkg + "exec", []string{"(*database/sql.DB).ExecContext", "(*database/sql.Tx).ExecContext", "(" + pkg + "execer).ExecContext"}, false},
		{"own type and library type", pkg + "prepare", []string{"(*database/sql.DB).Prepare", "(" + pkg + "fake).Prepare"}, false},
		{"embedded library type", pkg + "ping", []string{"(*database/sql.DB).Ping", "(" + pkg + "pinger).Ping"}, false},
		{"all that can run", pkg + "prefix", []string{"(*log.Logger).SetPrefix"}, true},
		{"io.Writer", pkg + "write", []string{"(*" + pkg + "buffer).Write", "(*os.File).Write"}, false},
		{"no method of a function type", pkg + "serve", []string{"(*net/http.ServeMux).ServeHTTP", "(net/http.Handler).ServeHTTP"}, false},
		{"function value", pkg + "apply", []string{"func(...any)"}, false},
	} {
		got, closed := dynamicSites(t, fir, c.fn)
		slices.Sort(c.want)
		if !slices.Equal(got, c.want) || closed != c.closed {
			t.Errorf("%s: targets %q closed=%v, want %q closed=%v", c.name, got, closed, c.want, c.closed)
		}
	}
}
