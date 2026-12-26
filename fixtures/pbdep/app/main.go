package main

import (
	"fmt"

	"example.com/pbdep/lib"
)

// The String method of Date is called through an interface first.
func text(s fmt.Stringer) string { return s.String() }

func use(d *lib.Date, c *lib.Count, p *lib.Plain) {
	fmt.Println(d.GetYear(), d.GetNote(), d.GetYear())
	fmt.Println(d.GetLabel(), c.GetN(), p.GetX(), lib.Helper("x"))
	fmt.Println(d.String(), c.String(), lib.Kind(1).String(), lib.Mood(1).String())
}

func card(c *lib.Card) {
	fmt.Println(c.GetPan(), c.GetDay(), c.GetCvv(), c.GetPhone(), c.GetEmail())
	fmt.Println(lib.Kind(1).Number(), lib.Kind(1).Enum(), lib.Mood(1).Number())
}

type numbered interface{ GetNumber() string }

func number(m numbered) string { return m.GetNumber() }

func older(m *lib.Older) { fmt.Println(m.GetName(), m.GetN(), m.String()) }

func main() {
	older(&lib.Older{})
	use(&lib.Date{}, &lib.Count{}, &lib.Plain{})
	fmt.Println(number(&lib.Order{}), text(&lib.Date{}))
	card(&lib.Card{})
}
