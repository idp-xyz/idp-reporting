package files

import (
	"slices"

	"idp.local/reporting/adapters/direct"
	r "idp.local/reporting/reporting"
)

// Look is what a person compares two versions by: how many rows, and of each column how many cells have a value and what they add up to.
type Look struct {
	Rows    int          `json:"rows"`
	Columns []LookColumn `json:"columns"`
}

// LookColumn is one column of a Look. Total is the exact sum of a column of numbers, absent for every other.
type LookColumn struct {
	Name   string        `json:"name"`
	Type   string        `json:"type"`
	Family direct.Family `json:"family"`
	Filled int           `json:"filled"`
	Total  string        `json:"total,omitempty"`
}

// LookAt sums a content up.
func LookAt(c direct.FileContent) Look {
	out := Look{Rows: len(c.Rows), Columns: []LookColumn{}}
	for i, k := range c.Columns {
		v := LookColumn{Name: k.Name, Type: k.Type, Family: k.Family, Total: Total(c, i)}
		for _, row := range c.Rows {
			if row[i] != nil {
				v.Filled++
			}
		}
		out.Columns = append(out.Columns, v)
	}
	return out
}

// Change is which rows a version has that the one in force has not, and the other way round. A row that was changed is in both: a table has no key
// the platform knows of.
type Change struct {
	Added       int         `json:"added"`
	Removed     int         `json:"removed"`
	AddedRows   [][]*string `json:"added_rows"` // the first of them, in the order of the table
	RemovedRows [][]*string `json:"removed_rows"`
}

// MaxChangeRows is how many rows of each kind a Change shows.
const MaxChangeRows = 50

// Compare is the change from one content to another; false when they do not have the same columns in the same order.
func Compare(from, to direct.FileContent) (Change, bool) {
	if !slices.EqualFunc(from.Columns, to.Columns, func(a, b direct.SourceColumn) bool { return a.Name == b.Name }) {
		return Change{}, false
	}
	only := func(rows, others [][]*string) (int, [][]*string) {
		held := map[string]int{}
		for _, row := range others {
			held[r.Digest(row)]++
		}
		n, first := 0, [][]*string{}
		for _, row := range rows {
			key := r.Digest(row)
			if held[key] > 0 {
				held[key]--
				continue
			}
			if n++; len(first) < MaxChangeRows {
				first = append(first, row)
			}
		}
		return n, first
	}
	var out Change
	out.Added, out.AddedRows = only(to.Rows, from.Rows)
	out.Removed, out.RemovedRows = only(from.Rows, to.Rows)
	return out, true
}
