// Package model has the input types, as gqlgen generates them.
package model

import "fmt"

// Label is an enum: its decoder rejects every other value.
type Label string

const (
	LabelA Label = "A"
	LabelB Label = "B"
)

func (e Label) IsValid() bool {
	switch e {
	case LabelA, LabelB:
		return true
	}
	return false
}

func (e Label) String() string { return string(e) }

func (e *Label) UnmarshalGQL(v any) error {
	str, ok := v.(string)
	if !ok {
		return fmt.Errorf("enums must be strings")
	}
	*e = Label(str)
	if !e.IsValid() {
		return fmt.Errorf("%s is not a valid Label", str)
	}
	return nil
}

// Other is set at start: Loose accepts it too.
var Other = "C"

// Loose looks like an enum, but IsValid accepts a value that is not a
// constant.
type Loose string

const LooseA Loose = "A"

func (e Loose) IsValid() bool {
	switch e {
	case LooseA, Loose(Other):
		return true
	}
	return false
}

func (e *Loose) UnmarshalGQL(v any) error {
	str, ok := v.(string)
	if !ok {
		return fmt.Errorf("enums must be strings")
	}
	*e = Loose(str)
	if !e.IsValid() {
		return fmt.Errorf("%s is not a valid Loose", str)
	}
	return nil
}

// Occupation is an enum.
type Occupation string

const (
	OccupationEmployee Occupation = "EMPLOYEE"
	OccupationRetired  Occupation = "RETIRED"
)

func (e Occupation) IsValid() bool {
	switch e {
	case OccupationEmployee, OccupationRetired:
		return true
	}
	return false
}

func (e *Occupation) UnmarshalGQL(v any) error {
	str, ok := v.(string)
	if !ok {
		return fmt.Errorf("enums must be strings")
	}
	*e = Occupation(str)
	if !e.IsValid() {
		return fmt.Errorf("%s is not a valid Occupation", str)
	}
	return nil
}

// Plain is a string with a String method, decoded as any string: not an
// enum.
type Plain string

func (e Plain) String() string { return string(e) }

// Input is a mutation input.
type Input struct {
	Name   string  `json:"name"`
	Label  Label   `json:"label"`
	Labels []Label `json:"labels"`
	Opt    *Label  `json:"opt"`
	Loose  Loose   `json:"loose"`
	// Occupation is an enum; Notes are plain strings.
	Occupation Occupation `json:"occupation"`
	Notes      []Plain    `json:"notes"`
}

// EarlyInput is decoded by an unmarshaler that stores a field before it tests
// the error.
type EarlyInput struct {
	Label Label `json:"label"`
}
