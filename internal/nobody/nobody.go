// Package nobody parses the --flow-ir-no-body list: the packages and the
// functions whose body the dependency Flow IR walk must not build, emit or
// follow. The list is data; no package or function name lives in the code.
package nobody

import (
	"fmt"
	"sort"
	"strings"
)

// List is the parsed no-body list.
type List struct {
	pkgs     map[string]bool   // exact package paths
	subtrees []string          // path prefixes of "<path>/..." rules, sorted
	fns      map[string]string // normalized symbol -> the rule as written
}

// Parse reads the list text. One entry per line; blank lines and lines that
// start with # (after spaces) are comments. An entry is
//
//	package <import path>       the exact package
//	package <import path>/...   the package and everything below it
//	function <symbol>           the symbol text a Flow IR call site writes
//	                            for a call to the function; the star of a
//	                            pointer receiver is ignored, as the engine
//	                            catalog matcher does
func Parse(text string) (*List, error) {
	l := &List{pkgs: map[string]bool{}, fns: map[string]string{}}
	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		what, rest, _ := strings.Cut(line, " ")
		rest = strings.TrimSpace(rest)
		switch what {
		case "package":
			if rest == "" {
				return nil, fmt.Errorf("line %d: package entry needs an import path", i+1)
			}
			if p, ok := strings.CutSuffix(rest, "/..."); ok {
				if p == "" {
					return nil, fmt.Errorf("line %d: empty subtree", i+1)
				}
				l.subtrees = append(l.subtrees, p)
			} else {
				l.pkgs[rest] = true
			}
		case "function":
			if rest == "" {
				return nil, fmt.Errorf("line %d: function entry needs a symbol", i+1)
			}
			l.fns[unstar(rest)] = "function " + rest
		default:
			return nil, fmt.Errorf("line %d: want \"package\" or \"function\", got %q", i+1, what)
		}
	}
	sort.Strings(l.subtrees)
	return l, nil
}

// BlocksPackage reports whether the package path is on the list, and the rule
// that blocks it.
func (l *List) BlocksPackage(path string) (string, bool) {
	if l == nil {
		return "", false
	}
	if l.pkgs[path] {
		return "package " + path, true
	}
	// subtrees is sorted, so the first hit is the shortest prefix
	for _, p := range l.subtrees {
		if path == p || strings.HasPrefix(path, p+"/") {
			return "package " + p + "/...", true
		}
	}
	return "", false
}

// BlocksFunction reports whether the symbol is on the list, comparing without
// the star of a pointer receiver, and the rule that blocks it.
func (l *List) BlocksFunction(symbol string) (string, bool) {
	if l == nil {
		return "", false
	}
	rule, ok := l.fns[unstar(symbol)]
	return rule, ok
}

// unstar drops the star of a pointer receiver: `(*pkg.T).M` and `(pkg.T).M`
// are one name, as the engine catalog matcher reads them (catalog.rs
// without_receiver_star: the `*` right after the opening parenthesis).
func unstar(s string) string {
	if len(s) >= 2 && s[0] == '(' && s[1] == '*' {
		return "(" + s[2:]
	}
	return s
}
