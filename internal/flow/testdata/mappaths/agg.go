// Package mappaths reads one field of a parameter twice: once into field 0
// of a map's key struct, once into field 0 of its value struct. The map
// then reaches the sink at field path [0] through two fields with different
// names, from the same source.
package mappaths

type row struct {
	Rate     int64
	Kind     string
	Income   int64
	Accrued  int64
	Paid     int64
	Outcome  int64
	Contract string
}

type key struct {
	Rate int64
	Type string
}

type item struct {
	AverageInterestRate int64
	Total               int64
	ProductType         string
}

func sink(ms ...map[key]*item) {}

func Agg(rows []*row) {
	m := map[key]*item{}
	for i := range rows {
		r := rows[i]
		k := key{Rate: r.Rate, Type: r.Kind}
		if _, ok := m[k]; !ok {
			m[k] = &item{AverageInterestRate: r.Rate, ProductType: r.Kind}
		}
		m[k].Total += r.Income + r.Accrued + r.Paid + r.Outcome
	}
	sink(m)
}
