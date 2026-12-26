package flow

import (
	"strings"
	"testing"

	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"

	"github.com/panoptiorg/panoptife-go/internal/hash"
	"github.com/panoptiorg/panoptife-go/internal/loader"
)

// TestTopicCallbacksTied: the bound wrappers of recHandler.handle, given as
// the callback for two topics, tie on hash.FuncLess and share one iid, so
// Callbacks gives one entry with both topics.
func TestTopicCallbacksTied(t *testing.T) {
	ld, err := loader.Load("testdata/kafkacells", "./...", false, true, false, nil)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	var fns []*ssa.Function
	for fn := range ssautil.AllFunctions(ld.Prog) {
		if len(fn.Blocks) > 0 && strings.Contains(fn.String(), "example.com/kafkacells.") {
			fns = append(fns, fn)
		}
	}
	var entries []CallbackTopics
	for _, c := range BuildTopicIndex(ld.Prog, fns).Callbacks() {
		if strings.Contains(hash.FQN(c.Fn), "recHandler).handle") {
			entries = append(entries, c)
		}
	}
	if len(entries) != 1 {
		t.Fatalf("%d entries for recHandler.handle, want 1", len(entries))
	}
	if got := strings.Join(entries[0].Topics, ","); got != "alpha,beta" {
		t.Errorf("topics %q, want alpha,beta", got)
	}
}
