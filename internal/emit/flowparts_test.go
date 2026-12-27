package emit

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Flow IR is one more output: with it, each CGF file has the same bytes as
// without it, for every module that the tests of this repository have.
func TestFlowIRDoesNotChangeCGF(t *testing.T) {
	var modules []string
	for _, root := range []string{"../../fixtures", ".."} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.Name() == "go.mod" {
				modules = append(modules, filepath.Dir(path))
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(modules) == 0 {
		t.Fatal("no modules found")
	}
	for _, dir := range modules {
		if strings.HasSuffix(dir, "allbroken") {
			continue // no package of it compiles
		}
		t.Run(strings.TrimPrefix(dir, "../"), func(t *testing.T) {
			plain := t.TempDir()
			runCGF(t, Options{RepoDir: dir, OutDir: plain})
			with := Options{RepoDir: dir, OutDir: t.TempDir(), FlowIRDir: t.TempDir()}
			if err := with.EnableFlowParts(nil, nil, nil); err != nil {
				t.Fatal(err)
			}
			runCGF(t, with)
			sameFiles(t, plain, with.OutDir)
		})
	}
}

func sameFiles(t *testing.T, want, got string) {
	t.Helper()
	wantFiles, err := os.ReadDir(want)
	if err != nil {
		t.Fatal(err)
	}
	gotFiles, err := os.ReadDir(got)
	if err != nil {
		t.Fatal(err)
	}
	if len(wantFiles) != len(gotFiles) {
		t.Fatalf("%d files without the Flow IR, %d with it", len(wantFiles), len(gotFiles))
	}
	for _, f := range wantFiles {
		a, err := os.ReadFile(filepath.Join(want, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(got, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a, b) {
			t.Errorf("%s differs with the Flow IR", f.Name())
		}
	}
}

func TestEnableFlowParts(t *testing.T) {
	var all Options
	if err := all.EnableFlowParts(nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !all.ClosedDispatch || !all.Checks || !all.FlowIRHTTPStarts || all.LibraryCalls == nil || len(all.Reads) == 0 {
		t.Errorf("a part is off without a reason: %+v", all)
	}
	if all.HTTPSeedRequest || all.MapFieldGroups {
		t.Error("the parts must not switch on an option that is no part")
	}

	var some Options
	if err := some.EnableFlowParts([]string{"checks", "step-order"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if some.Checks || some.StepOrder || !some.ClosedDispatch {
		t.Errorf("want only checks and step-order off: %+v", some)
	}

	for _, c := range []struct {
		without, libraryFiles []string
		want                  string
	}{
		{without: []string{"no-such-part"}, want: `unknown part "no-such-part"`},
		{without: []string{"step-order"}, want: "checks needs step-order"},
		{without: []string{"library-calls"}, libraryFiles: []string{"own.txt"}, want: "--library-calls has no effect"},
		{libraryFiles: []string{"no-such-file.txt"}, want: "no-such-file.txt"},
	} {
		err := new(Options).EnableFlowParts(c.without, c.libraryFiles, nil)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("without %v: error %v, want %q", c.without, err, c.want)
		}
	}
}

func TestEnableFlowPartsWithDependencyBodies(t *testing.T) {
	o := Options{FlowIRDeps: true}
	if err := o.EnableFlowParts(nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if o.UnusedArgs || o.FunctionValues {
		t.Errorf("unused-args and function-values do not work with dependency bodies: %+v", o)
	}
}
