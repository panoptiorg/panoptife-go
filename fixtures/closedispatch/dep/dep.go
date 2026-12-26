// Package dep is a dependency module: Pool is made in user code, conn only
// in dependency code.
package dep

type Pool struct{ q string }

func NewPool() *Pool { return &Pool{} }

func (p *Pool) Query(s string) string { return p.q + s }

type Querier interface{ Query(string) string }

type conn struct{}

func (conn) Query(s string) string { return s }

// Open gives a Querier whose type is made here, out of the caller's sight.
func Open() Querier { return conn{} }

type Lister struct{}

func (Lister) List(s string) string { return s }

// Exec is a method that only *Pool has.
func (p *Pool) Exec(s string) string { return p.q + s }

// Inner and Wrap: Wrap gets Show from an embedded interface value.
type Inner interface{ Show(string) string }

type Wrap struct{ Inner }

// Mark is Wrap's own method: shown alone does not implement Mark + Show.
func (Wrap) Mark() {}

type shown struct{}

func (shown) Show(s string) string { return s }

func NewWrap() Wrap { return Wrap{shown{}} }
