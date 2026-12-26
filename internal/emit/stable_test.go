package emit

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/prototext"

	pb "github.com/panoptiorg/panoptife-go/internal/cgfpb"
)

// dirBytes is the names and bytes of the .pb files of dir, in name order.
func dirBytes(t *testing.T, dir string) []byte {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.pb"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no .pb file in %s", dir)
	}
	sort.Strings(files)
	var all []byte
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, filepath.Base(f)...)
		all = append(all, b...)
	}
	return all
}

// stableRuns emits repo 16 times and fails when the CGF or Flow IR bytes of
// a run differ from those of the first; check sees the first run's CGF.
func stableRuns(t *testing.T, repo string, check func(map[string]*pb.CgfPackage)) {
	t.Helper()
	var cgf0, fir0 []byte
	for i := 0; i < 16; i++ {
		o := Options{RepoDir: repo, Scope: "./...", OutDir: t.TempDir(), FlowIRDir: t.TempDir()}
		pkgs, _ := runCGF(t, o)
		c, f := dirBytes(t, o.OutDir), dirBytes(t, o.FlowIRDir)
		if i == 0 {
			cgf0, fir0 = c, f
			check(pkgs)
			continue
		}
		if !bytes.Equal(c, cgf0) {
			t.Fatalf("run %d: CGF bytes differ from run 0", i)
		}
		if !bytes.Equal(f, fir0) {
			t.Fatalf("run %d: Flow IR bytes differ from run 0", i)
		}
	}
}

// TestBoundWrappersStable: the two bound wrappers of Runner.Run share one
// iid but each has its own target. Every run must write the same CGF and
// Flow IR bytes, and the record of the wrappers lists both targets.
func TestBoundWrappersStable(t *testing.T) {
	stableRuns(t, "testdata/boundiface", func(pkgs map[string]*pb.CgfPackage) {
		var targets []string
		for _, p := range pkgs {
			for _, fn := range p.Functions {
				if strings.HasSuffix(fn.Fqn, "Run$bound") {
					for _, cs := range fn.GetFlow().GetCallsites() {
						targets = append(targets, cs.TargetFqns...)
					}
					break
				}
			}
		}
		sort.Strings(targets)
		got := strings.Join(targets, " ")
		if !strings.Contains(got, "boundiface.A).Run") || !strings.Contains(got, "boundiface.B).Run") {
			t.Fatalf("targets of the bound wrapper %q, want both A.Run and B.Run", got)
		}
	})
}

// TestTopicCallbackWrappersStable: recHandler.handle is given to EachRecord
// for the topics alpha and beta, through two bound wrappers with one iid.
// Every run must write the same bytes, and each record of the wrappers
// reads the cells of both topics.
func TestTopicCallbackWrappersStable(t *testing.T) {
	stableRuns(t, "../flow/testdata/kafkacells", func(pkgs map[string]*pb.CgfPackage) {
		n := 0
		for _, p := range pkgs {
			for _, fn := range p.Functions {
				if !strings.HasSuffix(fn.Fqn, "recHandler).handle$bound") {
					continue
				}
				n++
				txt := prototext.Format(fn.GetFlow())
				for _, want := range []string{"kafka topic alpha", "kafka topic beta"} {
					if !strings.Contains(txt, want) {
						t.Fatalf("a record of the wrapper does not read %q", want)
					}
				}
			}
		}
		if n == 0 {
			t.Fatal("no record of recHandler.handle$bound")
		}
	})
}
