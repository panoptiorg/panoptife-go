// Package order has functions that share an FQN: method values of one
// method taken in several places, and instances of one generic function
// made inside two generic functions whose type parameters have one name.
package order

type T struct{ n int }

func (t T) Get() int { return t.n }

func (t *T) Set(n int) { t.n = n }

func Values(t T, p *T) (func() int, func() int, func(int)) {
	f := t.Get
	g := p.Get
	h := p.Set
	return f, g, h
}

func helper[E any](x E) E { return x }

func A[E any](x E) E { return helper(x) }

func B[E any](x E) E { return helper(helper(x)) }

func Use() (int, string, int, string) {
	return A(1), A("a"), B(2), B("b")
}
