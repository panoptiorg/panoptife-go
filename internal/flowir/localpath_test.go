package flowir

import (
	"testing"

	fpb "github.com/panoptiorg/panoptife-go/internal/flowirpb"
)

const localPathSource = `package fx

import (
	"fmt"
	"log"
	"path"
	"path/filepath"
	"strings"
)

const root = "/srv"

type store struct{ dir, last string }

func open(name string) {}

func Joined(in string) { open(filepath.Join(root, filepath.Clean("/"+in))) }

func OfField(s *store, in string) { open(path.Join(s.dir, path.Clean("/"+in))) }

func Added(in string) { open(root + path.Clean("/"+in)) }

func JoinOfRoot(in string) { open(filepath.Join(root, filepath.Join("/", in, "x"))) }

func Slashes(in string) { open(filepath.Join(root, filepath.FromSlash(path.Clean("/"+in)))) }

func NoSlash(in string) { open(path.Clean("/" + in)[1:]) }

func Trimmed(in string) { open(strings.TrimPrefix(path.Clean("/"+in), "/")) }

func Variable(in string) {
	name := path.Clean("/" + in)
	if name == "/" || strings.HasSuffix(name, ".key") {
		log.Print("no file: ", name)
		return
	}
	open(filepath.Join(root, name))
}

func Page(in string) {
	page := path.Join(path.Clean("/"+in), "index.html")
	open(path.Join(root, page))
}

func Alone(in string) { open(filepath.Clean("/" + in)) }

func JoinAlone(in string) { open(filepath.Join("/", in)) }

func First(in string) { open(filepath.Join(filepath.Clean("/"+in), "index.html")) }

func NotFromRoot(in string) { open(filepath.Join(root, filepath.Clean(in))) }

func SlashAtTheEnd(in string) { open(root + path.Clean(in+"/")) }

func Text(in string) { open(fmt.Sprintf("%s.txt", path.Clean("/"+in))) }

func TwoUses(in string) {
	name := path.Clean("/" + in)
	open(filepath.Join(root, name))
	open(name)
}

func Kept(s *store, in string) { s.last = path.Clean("/" + in) }

func Given(in string) string { return path.Clean("/" + in) }
`

func TestLocalPath(t *testing.T) {
	x := load(t, localPathSource)
	for name, want := range map[string]int{
		"Joined": 1, "OfField": 1, "Added": 1, "JoinOfRoot": 1, "Slashes": 1, "NoSlash": 1, "Trimmed": 1, "Variable": 1,
		"Page":  2, // Clean and Join
		"Alone": 0, "JoinAlone": 0, "First": 0, "NotFromRoot": 0, "SlashAtTheEnd": 0, "Text": 0, "TwoUses": 0, "Kept": 0, "Given": 0,
	} {
		v := x.fn("example.com/fx." + name)
		got := 0
		for _, st := range v.f.Steps {
			if st.How == fpb.DeriveHow_DERIVE_LOCAL_PATH {
				got++
			}
		}
		if got != want {
			t.Errorf("%s: %d steps DERIVE_LOCAL_PATH, want %d\n%s", name, got, want, Text(v.p))
		}
	}
}
