package conformance

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"

	r "idp.local/reporting/reporting"
)

// The rules of the published filters and sorts (S20-A, ADR 0023 decision 4): for every filter the dataset declares and every operator of
// it, a well-formed filter made from the sample read's own values narrows the rows to those that satisfy it, the rows are rows of the
// whole scope and the totals agree where they are sums; for every sort and direction the rows come back ordered, the same rows with the
// same totals; a filter on an undeclared field, with an undeclared operator or with a malformed value, and a sort the dataset does not
// declare, are refused with unsupported (or invalid). An absent value (S26-B, ADR 0028 decision 1) satisfies `null` and no other
// operator, stands after every value in an ascending sort and before every value in a descending one, and is left out of a sum, which is
// itself absent when every value it would add is.
const (
	ruleFilters          = "every declared filter, with each of its operators, narrows the rows to those that satisfy it (rows of the whole scope; totals agree where they are sums)"
	ruleSorts            = "every declared sort orders the rows in each of its directions, the same rows and totals, stable across pages"
	ruleUndeclaredField  = "a filter on a field the catalog does not declare is refused (unsupported or invalid)"
	ruleUndeclaredOp     = "a filter with an operator the catalog does not declare for its field is refused (unsupported or invalid)"
	ruleMalformedValue   = "a filter with a malformed value is refused (unsupported or invalid)"
	ruleUndeclaredSort   = "a sort on a field or in a direction the catalog does not declare is refused (unsupported or invalid)"
	noFilterDeclared     = "the dataset declares no filter"
	noSortDeclared       = "the dataset declares no sort"
	wholeReadUnavailable = "the whole read could not be paged (R3)"
)

// narrowing runs the F rules. rows and totals are the whole read's (R3), paged says whether it was read whole.
func narrowing(ctx context.Context, a r.Adapter, sc r.SourceContext, q r.QuerySpec, d r.Dataset, rows [][]r.Cell, totals map[string]r.Cell, paged bool, add func(id, rule string, err error) bool, skip func(id, rule, why string)) {
	index := map[string]int{}
	for i, c := range d.Columns {
		index[c.ID] = i
	}
	switch {
	case len(d.Filters) == 0:
		skip("F1", ruleFilters, noFilterDeclared)
	case !paged:
		skip("F1", ruleFilters, wholeReadUnavailable)
	default:
		add("F1", ruleFilters, filtersObeyed(ctx, a, sc, q, d, index, rows, additiveMetrics(d, index, rows, totals)))
	}
	switch {
	case len(d.Sorts) == 0:
		skip("F2", ruleSorts, noSortDeclared)
	case !paged:
		skip("F2", ruleSorts, wholeReadUnavailable)
	default:
		add("F2", ruleSorts, sortsObeyed(ctx, a, sc, q, d, index, rows, totals))
	}
	add("F3", ruleUndeclaredField, refused(ctx, a, sc, withFilter(q, undeclaredField(d, rows))))
	if len(d.Filters) == 0 {
		skip("F4", ruleUndeclaredOp, noFilterDeclared)
		skip("F5", ruleMalformedValue, noFilterDeclared)
	} else {
		spec := d.Filters[0]
		var err error
		for _, op := range undeclaredOperators(spec) {
			if err = refused(ctx, a, sc, withFilter(q, r.Filter{Field: spec.Field, Operator: op, Value: undeclaredValue(op, sampleValue(d, index, rows, spec))})); err != nil {
				err = fmt.Errorf("operator %s: %w", op, err)
				break
			}
		}
		add("F4", ruleUndeclaredOp, err)
		add("F5", ruleMalformedValue, refused(ctx, a, sc, withFilter(q, malformed(d, index, spec))))
	}
	add("F6", ruleUndeclaredSort, refused(ctx, a, sc, withSort(q, undeclaredSort(d))))
}

// refused prepares the query and expects a refusal of what the catalog does not declare.
func refused(ctx context.Context, a r.Adapter, sc r.SourceContext, q r.QuerySpec) error {
	_, err := a.PrepareRead(ctx, sc, q, r.QueryHash(q))
	return expect(err, r.ErrUnsupported, r.ErrInvalid)
}

func withFilter(q r.QuerySpec, f r.Filter) r.QuerySpec {
	q.Filters = []r.Filter{f}
	q.Sort = []r.Sort{}
	return r.Normalize(q)
}

func withSort(q r.QuerySpec, s r.Sort) r.QuerySpec {
	q.Filters = []r.Filter{}
	q.Sort = []r.Sort{s}
	return r.Normalize(q)
}

// undeclaredField is a filter on a column the dataset declares no filter for, or, when every column is declared, on a field that does not
// exist; eq with a value of the first row when there is one.
func undeclaredField(d r.Dataset, rows [][]r.Cell) r.Filter {
	declared := map[string]bool{}
	for _, f := range d.Filters {
		declared[f.Field] = true
	}
	for i, c := range d.Columns {
		if !declared[c.ID] {
			value := "reporting-source-check"
			if len(rows) > 0 && i < len(rows[0]) && rows[0][i].Text() != "" {
				value = rows[0][i].Text()
			}
			return r.Filter{Field: c.ID, Operator: r.OpEq, Value: value}
		}
	}
	return r.Filter{Field: "reporting-source-check-" + r.NewID(), Operator: r.OpEq, Value: "reporting-source-check"}
}

// undeclaredOperators are the operators of the closed set the spec does not declare, and one outside the set.
func undeclaredOperators(spec r.FilterSpec) []string {
	var out []string
	for _, op := range r.FilterOperators {
		if !slices.Contains(spec.Operators, op) {
			out = append(out, op)
		}
	}
	return append(out, "like")
}

// undeclaredValue is the value of a filter with an operator the spec does not declare: none for `null` and `not_null`, which take none, so
// that the refusal is for the operator alone.
func undeclaredValue(op, sample string) string {
	if r.TakesNoValue(op) {
		return ""
	}
	return sample
}

// sampleValue is a value of the spec's column, from the rows (or its closed list) when there is one, so that a refusal is for the operator
// alone; a scalar, whatever the operator (an undeclared `in` is refused before its value is read).
func sampleValue(d r.Dataset, index map[string]int, rows [][]r.Cell, spec r.FilterSpec) string {
	if len(spec.Values) > 0 {
		return spec.Values[0]
	}
	i := index[spec.Field]
	for _, row := range rows {
		if v, ok := valueAt(row, i, d.Columns[i]); ok {
			return v
		}
	}
	switch d.Columns[i].Type {
	case "integer":
		return "1"
	case "decimal":
		return decimalOf(big.NewInt(1), d.Columns[i].Scale)
	case "date":
		return "2000-01-01"
	case "boolean":
		return "true"
	}
	return "reporting-source-check"
}

// valueAt is the value of a row in a column when a filter can take it: it is there and well formed (reporting.ValidFilterValue).
func valueAt(row []r.Cell, i int, c r.Column) (string, bool) {
	if i >= len(row) {
		return "", false
	}
	v, ok := row[i].Value()
	return v, ok && r.ValidFilterValue(v, c)
}

// malformed is a filter of the spec's first operator whose value is not well formed for the column: not an array for `in` and `between`,
// a value for `null` and `not_null`, which take none, not a number, a date or a boolean for those types, an empty string for a string
// column.
func malformed(d r.Dataset, index map[string]int, spec r.FilterSpec) r.Filter {
	op := spec.Operators[0]
	value := ""
	switch {
	case op == r.OpIn || op == r.OpBetween:
		value = "not-a-json-array"
	case r.TakesNoValue(op):
		value = "reporting-source-check"
	case d.Columns[index[spec.Field]].Type != "string":
		value = "not-a-" + d.Columns[index[spec.Field]].Type
	}
	return r.Filter{Field: spec.Field, Operator: op, Value: value}
}

// undeclaredSort is a sort on a column the dataset declares no sort for; else a declared field in a direction it does not declare; else a
// field that does not exist.
func undeclaredSort(d r.Dataset) r.Sort {
	declared := map[string]r.SortSpec{}
	for _, s := range d.Sorts {
		declared[s.Field] = s
	}
	for _, c := range d.Columns {
		if _, ok := declared[c.ID]; !ok {
			return r.Sort{Field: c.ID, Direction: "asc"}
		}
	}
	for _, s := range d.Sorts {
		for _, dir := range r.SortDirections {
			if !slices.Contains(s.Directions, dir) {
				return r.Sort{Field: s.Field, Direction: dir}
			}
		}
	}
	return r.Sort{Field: "reporting-source-check-" + r.NewID(), Direction: "asc"}
}

// filtersObeyed exercises every declared filter with each of its operators.
func filtersObeyed(ctx context.Context, a r.Adapter, sc r.SourceContext, q r.QuerySpec, d r.Dataset, index map[string]int, rows [][]r.Cell, additive []string) error {
	whole := multiset(rows)
	for _, spec := range d.Filters {
		i := index[spec.Field]
		c := d.Columns[i]
		for _, op := range spec.Operators {
			f, ok := sampleFilter(c, i, spec, op, rows)
			if !ok {
				continue // no value of the rows can make this filter (every cell empty or absent): nothing to exercise
			}
			narrowed := withFilter(q, f)
			p, err := a.PrepareRead(ctx, sc, narrowed, r.QueryHash(narrowed))
			if err != nil {
				return fmt.Errorf("filter %s %s was refused: %w", spec.Field, op, err)
			}
			got, totals, err := readAll(ctx, a, sc, p)
			if err != nil {
				return fmt.Errorf("filter %s %s: %w", spec.Field, op, err)
			}
			for _, row := range got {
				if len(row) <= i {
					return fail(fmt.Sprintf("filter %s %s: a row is narrower than the dataset", spec.Field, op), r.ErrIntegrity)
				}
				if ok, err := r.MatchesFilter(c, f, row[i]); err != nil || !ok {
					return fail(fmt.Sprintf("filter %s %s: a row does not satisfy the filter", spec.Field, op), r.ErrIntegrity)
				}
				if whole[key(row)] == 0 {
					return fail(fmt.Sprintf("filter %s %s: a row is not a row of the whole scope", spec.Field, op), r.ErrIntegrity)
				}
			}
			if r.TakesNoValue(op) {
				// The two operators divide the scope: each answers all of its rows, which the rows of the whole read say.
				want := 0
				for _, row := range rows {
					if ok, err := r.MatchesFilter(c, f, row[i]); err == nil && ok {
						want++
					}
				}
				if len(got) != want {
					return fail(fmt.Sprintf("filter %s %s: not all the rows of the whole scope that satisfy it", spec.Field, op), r.ErrIntegrity)
				}
			}
			if err := totalsAgree(d, index, got, totals, additive); err != nil {
				return fmt.Errorf("filter %s %s: %w", spec.Field, op, err)
			}
		}
	}
	return nil
}

// sampleFilter makes one well-formed filter of the operator from the rows' values of the column (from the closed list when the spec has
// one): eq, ne, lt, le, gt, ge on a value of the rows; in on one or two of them; between on the least and the greatest; prefix on the first
// character of a value; contains on a value; null and not_null, which take none. ok is false when no row has a value the filter can take.
func sampleFilter(c r.Column, i int, spec r.FilterSpec, op string, rows [][]r.Cell) (r.Filter, bool) {
	if r.TakesNoValue(op) {
		return r.Filter{Field: spec.Field, Operator: op}, true
	}
	var values []string
	for _, row := range rows {
		if v, ok := valueAt(row, i, c); ok && (spec.Values == nil || slices.Contains(spec.Values, v)) && !slices.Contains(values, v) {
			values = append(values, v)
		}
	}
	if len(values) == 0 && len(spec.Values) > 0 && (op == r.OpEq || op == r.OpNe || op == r.OpIn) {
		values = spec.Values[:1]
	}
	if len(values) == 0 {
		// A bound or a pattern may take any well-formed value: the rows' values of the column, closed list or not.
		for _, row := range rows {
			if v, ok := valueAt(row, i, c); ok && !slices.Contains(values, v) {
				values = append(values, v)
			}
		}
	}
	if len(values) == 0 {
		return r.Filter{}, false
	}
	f := r.Filter{Field: spec.Field, Operator: op, Value: values[0]}
	switch op {
	case r.OpIn:
		f.Value = arrayOf(values[:min(2, len(values))])
	case r.OpBetween:
		lo, hi := values[0], values[0]
		for _, v := range values[1:] {
			if r.CompareValues(c, v, lo) < 0 {
				lo = v
			}
			if r.CompareValues(c, v, hi) > 0 {
				hi = v
			}
		}
		f.Value = arrayOf([]string{lo, hi})
	case r.OpPrefix:
		f.Value = string([]rune(values[0])[:1])
	}
	return f, true
}

func arrayOf(values []string) string {
	b, _ := json.Marshal(values)
	return string(b)
}

// sortsObeyed exercises every declared sort in each of its directions.
func sortsObeyed(ctx context.Context, a r.Adapter, sc r.SourceContext, q r.QuerySpec, d r.Dataset, index map[string]int, rows [][]r.Cell, totals map[string]r.Cell) error {
	whole := multiset(rows)
	for _, spec := range d.Sorts {
		i := index[spec.Field]
		c := d.Columns[i]
		for _, dir := range spec.Directions {
			sorted := withSort(q, r.Sort{Field: spec.Field, Direction: dir})
			p, err := a.PrepareRead(ctx, sc, sorted, r.QueryHash(sorted))
			if err != nil {
				return fmt.Errorf("sort %s %s was refused: %w", spec.Field, dir, err)
			}
			got, gotTotals, err := readAll(ctx, a, sc, p)
			if err != nil {
				return fmt.Errorf("sort %s %s: %w", spec.Field, dir, err)
			}
			if len(got) != len(rows) || !maps.Equal(multiset(got), whole) || !maps.Equal(gotTotals, totals) {
				return fail(fmt.Sprintf("sort %s %s: not the same rows and totals as the unsorted read", spec.Field, dir), r.ErrIntegrity)
			}
			for n := 1; n < len(got); n++ {
				if len(got[n-1]) <= i || len(got[n]) <= i {
					return fail(fmt.Sprintf("sort %s %s: a row is narrower than the dataset", spec.Field, dir), r.ErrIntegrity)
				}
				order := r.CompareCells(c, got[n-1][i], got[n][i])
				if dir == "desc" {
					order = -order
				}
				if order > 0 {
					return fail(fmt.Sprintf("sort %s %s: two rows are out of order", spec.Field, dir), r.ErrIntegrity)
				}
			}
		}
	}
	return nil
}

// additiveMetrics are the metrics whose total of the whole read is the sum of its rows: for those, a narrowed read's total must be the sum
// of its rows. A metric whose total is not its rows' sum (an average, a count of something else) is not judged.
func additiveMetrics(d r.Dataset, index map[string]int, rows [][]r.Cell, totals map[string]r.Cell) []string {
	var out []string
	for _, m := range d.Metrics {
		c := d.Columns[index[m.ID]]
		if sum, ok := sumOf(c, index[m.ID], rows); ok && sameTotal(c, sum, totals[m.ID], rows) {
			out = append(out, m.ID)
		}
	}
	return out
}

// totalsAgree holds a narrowed read's totals to the sum of its rows for the additive metrics.
func totalsAgree(d r.Dataset, index map[string]int, rows [][]r.Cell, totals map[string]r.Cell, additive []string) error {
	for _, id := range additive {
		c := d.Columns[index[id]]
		sum, ok := sumOf(c, index[id], rows)
		if !ok || !sameTotal(c, sum, totals[id], rows) {
			return fail("the total of "+id+" is not the sum of the narrowed rows", r.ErrIntegrity)
		}
	}
	return nil
}

// sameTotal says whether a read's total is the sum of its rows. A nullable metric of a read without rows may be answered as no value, as
// SQL's SUM does, or as zero: there is nothing to add, and the platform prints neither.
func sameTotal(c r.Column, sum, total r.Cell, rows [][]r.Cell) bool {
	return sum == total || c.Nullable && len(rows) == 0 && total == r.Text(decimalOf(new(big.Int), c.Scale))
}

// sumOf is the exact sum of a column's values over the rows, written as the column writes a value: an absent value is left out, and
// where a nullable column has none the sum has none. ok is false for a column that is not an integer or a decimal, or a value that is
// not of its form.
func sumOf(c r.Column, i int, rows [][]r.Cell) (r.Cell, bool) {
	if c.Type != "integer" && c.Type != "decimal" {
		return r.Cell{}, false
	}
	total, some := new(big.Int), false
	for _, row := range rows {
		if i >= len(row) {
			return r.Cell{}, false
		}
		v, has, err := row[i].In(c)
		if err != nil {
			return r.Cell{}, false
		}
		if !has {
			continue
		}
		n, ok := new(big.Int).SetString(strings.ReplaceAll(v, ".", ""), 10)
		if !ok {
			return r.Cell{}, false
		}
		total.Add(total, n)
		some = true
	}
	if !some && c.Nullable {
		return r.NoValue(), true
	}
	return r.Text(decimalOf(total, c.Scale)), true
}

// decimalOf writes an integer of scale digits after the point as a decimal of that scale.
func decimalOf(n *big.Int, scale int) string {
	digits := new(big.Int).Abs(n).String()
	if scale > 0 {
		for len(digits) <= scale {
			digits = "0" + digits
		}
		digits = digits[:len(digits)-scale] + "." + digits[len(digits)-scale:]
	}
	if n.Sign() < 0 {
		return "-" + digits
	}
	return digits
}

func key(row []r.Cell) string { b, _ := json.Marshal(row); return string(b) }

func multiset(rows [][]r.Cell) map[string]int {
	out := map[string]int{}
	for _, row := range rows {
		out[key(row)]++
	}
	return out
}
