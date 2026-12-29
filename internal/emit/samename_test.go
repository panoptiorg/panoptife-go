package emit

import "testing"

// Two variants of a generic function can have type arguments with the same name, one an
// interface and one a pointer. A call of a function value in one of them then has the
// targets of both, and a pointer is not followed into the target of the other variant.
func TestCopiesWithVariantsOfTheSameName(t *testing.T) {
	_, fir := runFlowIR(t, Options{RepoDir: "testdata/samename", CallerCopies: true})
	for _, name := range []string{"kept", "changed"} {
		if fir["example.com/samename/"+name] == nil {
			t.Errorf("no Flow IR file for %s", name)
		}
	}
}
