package emit

import (
	"fmt"
	"slices"
	"strings"

	"github.com/panoptiorg/panoptife-go/internal/builtinlists"
)

// flowPart is one part of the Flow IR that can be switched off.
type flowPart struct {
	name string
	// needs is the part without which this one cannot work, or "".
	needs string
	on    func(o *Options)
}

var flowParts = []flowPart{
	{name: "caller-copies", on: func(o *Options) { o.CallerCopies = true }},
	{name: "characters", on: func(o *Options) { o.Characters = true }},
	{name: "checks", needs: "step-order", on: func(o *Options) { o.Checks = true }},
	{name: "closed-dispatch", on: func(o *Options) { o.ClosedDispatch = true }},
	{name: "closed-sources", on: func(o *Options) { o.ClosedSources = true }},
	{name: "format-verbs", on: func(o *Options) { o.FormatVerbs = true }},
	{name: "function-values", on: func(o *Options) { o.FunctionValues = true }},
	{name: "http-starts", on: func(o *Options) { o.FlowIRHTTPStarts = true }},
	{name: "interceptors", on: func(o *Options) { o.Interceptors = true }},
	{name: "key-copies", needs: "caller-copies", on: func(o *Options) { o.KeyCopies = true }},
	{name: "library-calls", on: func(*Options) {}},
	{name: "map-key-tests", on: func(o *Options) { o.MapKeyTests = true }},
	{name: "panic-values", needs: "caller-copies", on: func(o *Options) { o.PanicValues = true }},
	{name: "reads", needs: "caller-copies", on: func(*Options) {}},
	{name: "remote-sites", needs: "closed-dispatch", on: func(o *Options) { o.RemoteSites = true }},
	{name: "requests", on: func(o *Options) { o.Requests = true }},
	{name: "step-order", on: func(o *Options) { o.StepOrder = true }},
	{name: "text-free-types", on: func(o *Options) { o.TextFreeTypes = true }},
	{name: "unused-args", on: func(o *Options) { o.UnusedArgs = true }},
}

// FlowPartNames lists the parts of the Flow IR that can be switched off.
func FlowPartNames() []string {
	names := make([]string, len(flowParts))
	for i, p := range flowParts {
		names[i] = p.name
	}
	return names
}

// EnableFlowParts switches on every part of the Flow IR that is not in without.
// libraryFiles and readsFiles add to the built-in lists. With FlowIRDeps, the
// parts that do not work with it stay off.
func (o *Options) EnableFlowParts(without, libraryFiles, readsFiles []string) error {
	off := map[string]bool{}
	for _, name := range without {
		if !slices.Contains(FlowPartNames(), name) {
			return fmt.Errorf("--flow-ir-without: unknown part %q; the parts are %s", name, strings.Join(FlowPartNames(), ", "))
		}
		off[name] = true
	}
	for _, p := range flowParts {
		if !off[p.name] && off[p.needs] {
			return fmt.Errorf("--flow-ir-without: the part %s needs %s; switch off %s too", p.name, p.needs, p.name)
		}
	}
	if off["library-calls"] && len(libraryFiles) > 0 {
		return fmt.Errorf("--library-calls has no effect: --flow-ir-without switches off library-calls")
	}
	if off["reads"] && len(readsFiles) > 0 {
		return fmt.Errorf("--reads has no effect: --flow-ir-without switches off reads")
	}
	if o.FlowIRDeps {
		off["unused-args"], off["function-values"] = true, true
	}
	for _, p := range flowParts {
		if !off[p.name] {
			p.on(o)
		}
	}
	var err error
	if !off["library-calls"] {
		if o.LibraryCalls, err = ReadLibraryCalls(builtinlists.LibraryCalls, libraryFiles); err != nil {
			return fmt.Errorf("--library-calls: %w", err)
		}
	}
	if !off["reads"] {
		if o.Reads, err = ReadNames(builtinlists.Reads, readsFiles); err != nil {
			return fmt.Errorf("--reads: %w", err)
		}
	}
	return nil
}
