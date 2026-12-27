package resolver

import (
	"log"

	"example.com/gqlenum/model"
)

// buildLabels maps each label to a code; an unknown label is logged.
func buildLabels(labels []model.Label) []int {
	var out []int
	for _, l := range labels {
		switch l {
		case model.LabelA:
			out = append(out, 1)
		case model.LabelB:
			out = append(out, 2)
		default:
			log.Printf("unknown label %s", l.String())
		}
	}
	return out
}

var occupations = map[model.Occupation]int{
	model.OccupationEmployee: 1,
	model.OccupationRetired:  2,
}

// occupationCode looks the occupation up; a miss is logged.
func occupationCode(in model.Occupation) int {
	v, ok := occupations[in]
	if !ok {
		log.Printf("unknown occupation %v", in)
		return 0
	}
	return v
}

// buildNotes has the shape of buildLabels, on strings that are not an enum.
func buildNotes(notes []model.Plain) []int {
	var out []int
	for _, n := range notes {
		switch n {
		case "x":
			out = append(out, 1)
		default:
			log.Printf("unknown note %s", n.String())
		}
	}
	return out
}
