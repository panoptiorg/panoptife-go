// Package boundiface takes two method values of one interface method, on
// values of two dynamic types: each makes its own bound wrapper, with its
// own dispatch target.
package boundiface

type Runner interface{ Run(s string) }

type A struct{}

func (A) Run(s string) {}

type B struct{}

func (B) Run(s string) {}

func FA() func(string) {
	var r Runner = A{}
	return r.Run
}

func FB() func(string) {
	var r Runner = B{}
	return r.Run
}
