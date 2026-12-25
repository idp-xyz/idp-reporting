package direct

import (
	"context"
	"math/big"
	"slices"
	"strings"
	"time"

	r "idp.local/reporting/reporting"
)

// Table is a relation whose rows the platform has in hand: an answered request, a file, a demonstration. The values are the raw forms fit
// reads; a FamilyTime column holds YYYY-MM-DDTHH:MM:SS with an optional fraction, without the Z.
type Table struct {
	Relation SourceRelation
	Columns  []SourceColumn
	Rows     [][]*string
}

// Select answers a plan over the rows of a table, as a database answers its statement: narrowed to the companies and the business date,
// filtered, grouped, at most p.Limit rows, in no order. What a statement would leave to the engine it leaves too: a value that does not
// fit is in the answer as it is, and stops the read there. A row whose filtered value does not fit is kept for the same reason, so that it
// is found and not passed over.
func Select(p Plan, t Table) (Rows, error) {
	d := p.Definition
	if problems := FitTypes(d, t.Columns); len(problems) > 0 {
		return Rows{}, &ColumnError{Problem: problems[0], Err: ErrRelation}
	}
	loc, e := time.LoadLocation(d.Timezone)
	if e != nil {
		return Rows{}, ErrRelation
	}
	at, family := map[string]int{}, map[string]Family{}
	for i, c := range t.Columns {
		at[c.Name], family[c.Name] = i, c.Family
	}
	raw := func(row []*string, source, clock string) *string {
		v := row[at[source]]
		if v == nil || family[source] != FamilyTime {
			return v
		}
		zone := loc
		if clock == ClockUTC {
			zone = time.UTC
		}
		body, fraction, _ := strings.Cut(*v, ".")
		wall, e := time.Parse("2006-01-02T15:04:05", body)
		if e != nil {
			return v // fits nothing
		}
		text := OnClock(wall, zone).UTC().Format("2006-01-02T15:04:05")
		if fraction != "" {
			text += "." + fraction
		}
		text += "Z"
		return &text
	}
	dated := func(row []*string) bool {
		if d.AsOf == nil {
			return true
		}
		v := raw(row, d.AsOf.Column, d.AsOf.Clock)
		if v == nil {
			return false
		}
		if family[d.AsOf.Column] == FamilyDate {
			return *v == p.AsOf || d.AsOf.Match == MatchUpTo && *v < p.AsOf
		}
		t, e := time.Parse(time.RFC3339Nano, *v)
		return e == nil && t.Before(p.To) && (d.AsOf.Match == MatchUpTo || !t.Before(p.From))
	}
	// passes says whether a cell of the column passes the filters on it.
	passes := func(c Column, v *string) (bool, error) {
		for _, f := range p.Filters {
			if f.Field != c.ID {
				continue
			}
			cell, code := fit(c, v)
			if code != "" {
				return true, nil
			}
			if ok, e := r.MatchesFilter(c.published(), f, cell); e != nil || !ok {
				return false, e
			}
		}
		return true, nil
	}
	out := Rows{Rows: [][]*string{}}
	groups, keys := map[string]*group{}, []string{}
	for _, row := range t.Rows {
		if len(row) != len(t.Columns) {
			return Rows{}, ErrStatement
		}
		if p.Scopes != nil && (row[at[d.Scope]] == nil || !slices.Contains(p.Scopes, *row[at[d.Scope]])) || !dated(row) {
			continue
		}
		values, kept := make([]*string, len(d.Columns)), true
		for i, c := range d.Columns {
			if c.Fold == FoldCount && c.Source == "" {
				continue
			}
			values[i] = raw(row, c.Source, c.Clock)
			if c.Fold != "" {
				continue
			}
			ok, e := passes(c, values[i])
			if e != nil {
				return Rows{}, e
			}
			kept = kept && ok
		}
		if !kept {
			continue
		}
		if d.Grouped {
			key := groupKey(d, values)
			g := groups[key]
			if g == nil {
				g = &group{values: values, sums: make([]*big.Int, len(d.Columns)), counts: make([]int64, len(d.Columns))}
				groups[key] = g
				keys = append(keys, key)
			}
			if wrong := g.add(d, values); wrong != "" {
				out.Misfit = wrong
			}
			continue
		}
		if len(out.Rows) == p.Limit {
			return out, nil
		}
		out.Rows = append(out.Rows, values)
		if d.Scope != "" {
			out.Scopes = append(out.Scopes, row[at[d.Scope]])
		}
	}
	for _, key := range keys {
		g, kept := groups[key], true
		values := g.row(d)
		for i, c := range d.Columns {
			if c.Fold == "" {
				continue
			}
			ok, e := passes(c, values[i])
			if e != nil {
				return Rows{}, e
			}
			kept = kept && ok
		}
		if kept && len(out.Rows) < p.Limit {
			out.Rows = append(out.Rows, values)
		}
	}
	return out, nil
}

// OnClock is the instant at which a clock of the zone shows the wall time (given as if it were UTC). Of a time the clock shows twice, when it
// is set back, it is the second; a time the clock skips is read as if it had not been set forward yet: both are the later instant, as
// PostgreSQL has it and the backend of MySQL works it out. The choice of time.Date is not specified.
func OnClock(wall time.Time, zone *time.Location) time.Time {
	at := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), wall.Nanosecond(), zone)
	start, end := at.ZoneBounds()
	for _, change := range []time.Time{start, end} {
		if change.IsZero() {
			continue
		}
		_, before := change.Add(-time.Second).Zone()
		_, after := change.Zone()
		low, high := time.Duration(min(before, after))*time.Second, time.Duration(max(before, after))*time.Second
		if later := wall.Add(-low); !later.Before(change) && wall.Add(-high).Before(change) {
			return later
		}
	}
	return at
}

// group is the rows of one combination of the dimensions.
type group struct {
	values []*string
	sums   []*big.Int // in units of the column's scale; nil while no value was added
	counts []int64
}

// groupKey tells the combinations apart as the reader sees them: by the values that are shown.
func groupKey(d Definition, values []*string) string {
	var b strings.Builder
	for i, c := range d.Columns {
		if c.Fold != "" {
			continue
		}
		if values[i] == nil {
			b.WriteString("-;")
			continue
		}
		text := *values[i]
		if cell, code := fit(c, values[i]); code == "" {
			text, _ = cell.Value()
		}
		b.WriteString(r.Digest(text))
	}
	return b.String()
}

// add adds a row to the group and answers the column of a value that cannot be added.
func (g *group) add(d Definition, values []*string) string {
	wrong := ""
	for i, c := range d.Columns {
		switch {
		case c.Fold == FoldCount && (c.Source == "" || values[i] != nil):
			g.counts[i]++
		case c.Fold == FoldSum:
			cell, code := fit(c, values[i])
			if code != "" {
				wrong = c.ID
				continue
			}
			text, ok := cell.Value()
			if !ok {
				continue
			}
			n, _ := new(big.Int).SetString(strings.ReplaceAll(text, ".", ""), 10)
			if g.sums[i] == nil {
				g.sums[i] = new(big.Int)
			}
			g.sums[i].Add(g.sums[i], n)
		}
	}
	return wrong
}

func (g *group) row(d Definition) []*string {
	out := make([]*string, len(d.Columns))
	for i, c := range d.Columns {
		switch {
		case c.Fold == "":
			out[i] = g.values[i]
		case c.Fold == FoldCount:
			text := big.NewInt(g.counts[i]).String()
			out[i] = &text
		case g.sums[i] != nil:
			text := scaled(g.sums[i], c.Scale)
			out[i] = &text
		}
	}
	return out
}

// Tables is a backend over tables in hand. DataClass is what their rows are (reporting.ClassedAdapter), empty for a source's own.
type Tables struct {
	List  []Table
	Class string
	Now   func() time.Time
}

var _ Backend = (*Tables)(nil)

// DataClass overrides the source's (Source.DataClass).
func (b *Tables) DataClass() string { return b.Class }

func (b *Tables) Check(ctx context.Context) error { return ctx.Err() }
func (b *Tables) Close()                          {}

func (b *Tables) find(rel Relation) (Table, error) {
	i := slices.IndexFunc(b.List, func(t Table) bool { return t.Relation.Relation == rel })
	if i < 0 {
		return Table{}, ErrRelation
	}
	return b.List[i], nil
}

// Relations implements Backend.
func (b *Tables) Relations(ctx context.Context) ([]SourceRelation, error) {
	out := []SourceRelation{}
	for _, t := range b.List {
		out = append(out, t.Relation)
	}
	return out, ctx.Err()
}

// Describe implements Backend.
func (b *Tables) Describe(ctx context.Context, rel Relation, names []string) ([]SourceColumn, error) {
	t, e := b.find(rel)
	if e != nil {
		return nil, e
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	return Named(t.Columns, names)
}

// Named are the columns of the names, all of them for nil: what Backend.Describe answers of a table in hand.
func Named(all []SourceColumn, names []string) ([]SourceColumn, error) {
	if names == nil {
		return slices.Clone(all), nil
	}
	var gone MissingColumns
	for _, n := range names {
		if !slices.ContainsFunc(all, func(c SourceColumn) bool { return c.Name == n }) {
			gone = append(gone, n)
		}
	}
	if gone != nil {
		return nil, gone
	}
	return slices.DeleteFunc(slices.Clone(all), func(c SourceColumn) bool { return !slices.Contains(names, c.Name) }), nil
}

// Read implements Backend.
func (b *Tables) Read(ctx context.Context, p Plan) (Rows, error) {
	t, e := b.find(p.Definition.Relation)
	if e != nil {
		return Rows{}, e
	}
	if e = ctx.Err(); e != nil {
		return Rows{}, e
	}
	out, e := Select(p, t)
	out.At = time.Now()
	if b.Now != nil {
		out.At = b.Now()
	}
	return out, e
}
