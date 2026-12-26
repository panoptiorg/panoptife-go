package dep

type T struct{ F string }

func (t T) Get() string { return t.F }

type P struct{ F string }

func (p *P) Get() string { return p.F }
