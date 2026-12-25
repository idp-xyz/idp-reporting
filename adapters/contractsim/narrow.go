package contractsim

import (
	r "idp.local/reporting/reporting"
	"slices"
)

// narrow applies a query's published filters and sort to the authorized rows of a frozen fixture version, in memory, as a source product
// applies them in its own transaction (S20-A, ADR 0023 decision 4): it keeps the rows that satisfy every filter (a conjunction) and orders
// them by the sort keys, stably, so that the order is the same on every page of a read and ties keep the fixture's order. A value is data
// compared by the column's type (reporting.MatchesFilter and reporting.CompareCells: exact for integers and decimals, text for dates and
// strings, a cell without a value matched by `null` alone and sorted after every value), never a text that is interpreted; the query has been validated against the dataset's declaration (reporting.ValidateQuery) before this is reached,
// so an operator this does not know is a declaration the platform would have refused: it is answered as unsupported, not applied.
func narrow(d r.Dataset, q r.QuerySpec, rows [][]r.Cell) ([][]r.Cell, error) {
	index := map[string]int{}
	for i, c := range d.Columns {
		index[c.ID] = i
	}
	out := make([][]r.Cell, 0, len(rows))
	for _, row := range rows {
		keep := true
		for _, f := range q.Filters {
			i, ok := index[f.Field]
			if !ok || i >= len(row) {
				return nil, r.ErrUnsupported
			}
			matched, e := r.MatchesFilter(d.Columns[i], f, row[i])
			if e != nil {
				return nil, e
			}
			if !matched {
				keep = false
				break
			}
		}
		if keep {
			out = append(out, row)
		}
	}
	for _, s := range q.Sort {
		if _, ok := index[s.Field]; !ok || (s.Direction != "asc" && s.Direction != "desc") {
			return nil, r.ErrUnsupported
		}
	}
	if len(q.Sort) > 0 {
		slices.SortStableFunc(out, func(a, b []r.Cell) int {
			for _, s := range q.Sort {
				i := index[s.Field]
				c := r.CompareCells(d.Columns[i], a[i], b[i])
				if s.Direction == "desc" {
					c = -c
				}
				if c != 0 {
					return c
				}
			}
			return 0
		})
	}
	return out, nil
}
