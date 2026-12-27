package model

// report stands for a logger.
func report(format string, args ...any) {}

// LabelCodes maps each label to a code. The default only runs for a value
// that is none of the constants: a decoded label is then the zero value.
func LabelCodes(ls []Label) []int {
	var out []int
	for _, l := range ls {
		switch l {
		case LabelA:
			out = append(out, 1)
		case LabelB:
			out = append(out, 2)
		default:
			report("unknown label %s", l.String())
		}
	}
	return out
}

// OccupationCode reads a map that has every constant as a key: a miss only
// happens for a value that is none of them.
func OccupationCode(o Occupation) int {
	to := map[Occupation]int{OccupationEmployee: 1, OccupationRetired: 2}
	v, ok := to[o]
	if !ok {
		report("unknown occupation %v", o)
		return 0
	}
	return v
}

// LooseCode switches over all constants of Loose, whose IsValid accepts a
// value that is not a constant: no closed set, so no test.
func LooseCode(l Loose) int {
	switch l {
	case LooseA:
		return 1
	default:
		report("unknown loose %s", string(l))
	}
	return 0
}
