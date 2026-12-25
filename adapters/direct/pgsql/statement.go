package pgsql

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"idp.local/reporting/adapters/direct"
	r "idp.local/reporting/reporting"
)

// statement writes the one SELECT of a plan. Every identifier in it is a name of the definition that the source's own catalogue was just
// found to have, quoted; every value is a bound parameter; the texts of the operator's own queries are the only SQL that is not written
// here.
type statement struct {
	columns map[string]column // by the source's name
	args    []any
}

// column is a source column as the statement needs it.
type column struct {
	direct.SourceColumn
	base string // the base type's name in the source's catalogue: varchar, bpchar, int8, uuid
}

func quote(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

func (s *statement) arg(v any) string {
	s.args = append(s.args, v)
	return fmt.Sprintf("$%d", len(s.args))
}

func (s *statement) text(v string) string { return s.arg(v) + "::text" }

// from is the relation of the definition as a FROM item. The newline ends a comment an operator's query may end with.
func from(rel direct.Relation, queries map[string]string) string {
	if rel.Query != "" {
		return "(" + queries[rel.Query] + "\n) AS q"
	}
	return quote(rel.Schema) + "." + quote(rel.Name)
}

// longest is one character more than a value may have bytes: a longer text is cut to a length that cannot fit, and is not carried whole.
const longest = 4097

// build answers the statement and its arguments. The columns come first, as texts; then, for single rows of a dataset with a scope column,
// the row's scope; for groups, one boolean for each summed column that says whether a value under the sum does not fit the column.
func build(p direct.Plan, columns map[string]column, queries map[string]string) (string, []any, error) {
	s := &statement{columns: columns}
	d := p.Definition
	var out, groups, where, having []string
	var checks []string
	for _, c := range d.Columns {
		if c.Fold != "" {
			out = append(out, fold(c)+"::text")
			if check := s.misfit(c); check != "" {
				checks = append(checks, check)
			}
			continue
		}
		e := s.raw(d, c)
		out = append(out, fmt.Sprintf("left(%s, %d)", e, longest))
		groups = append(groups, e)
	}
	switch {
	case d.Grouped:
		out = append(out, checks...)
	case d.Scope != "":
		out = append(out, quote(d.Scope)+"::text")
	}
	if p.Scopes != nil {
		if d.Scope == "" {
			return "", nil, fmt.Errorf("a plan with companies needs a scope column: %w", r.ErrInvalid)
		}
		where = append(where, s.among(quote(d.Scope), columns[d.Scope], p.Scopes))
	}
	if d.AsOf != nil {
		where = append(where, s.asOf(p))
	}
	for _, f := range p.Filters {
		c, ok := d.Column(f.Field)
		if !ok {
			return "", nil, fmt.Errorf("a filter of a column the definition does not have: %w", r.ErrUnsupported)
		}
		cond, e := s.filter(d, c, f)
		if e != nil {
			return "", nil, e
		}
		if c.Fold != "" {
			having = append(having, cond)
		} else {
			where = append(where, cond)
		}
	}
	var b strings.Builder
	b.WriteString("SELECT " + strings.Join(out, ", ") + " FROM " + from(d.Relation, queries))
	if len(where) > 0 {
		b.WriteString(" WHERE " + strings.Join(where, " AND "))
	}
	if d.Grouped {
		if len(groups) > 0 {
			b.WriteString(" GROUP BY " + strings.Join(groups, ", "))
		}
		// Without a dimension there is one group even of no rows, which is not a row of the dataset.
		b.WriteString(" HAVING " + strings.Join(append([]string{"count(*) > 0"}, having...), " AND "))
	}
	b.WriteString(fmt.Sprintf(" LIMIT %d", p.Limit))
	return b.String(), s.args, nil
}

func fold(c direct.Column) string {
	switch {
	case c.Fold == direct.FoldSum:
		return "sum(" + quote(c.Source) + ")"
	case c.Source != "":
		return "count(" + quote(c.Source) + ")"
	}
	return "count(*)"
}

// misfit is a condition over a group that is true when a source value under the sum is not what the column says: none where one is needed,
// or one with digits beyond the scale, which the sum could hide.
func (s *statement) misfit(c direct.Column) string {
	if c.Fold != direct.FoldSum {
		return ""
	}
	name, wrong := quote(c.Source), []string{}
	if !c.Nullable {
		wrong = append(wrong, name+" IS NULL")
	}
	if s.columns[c.Source].Family == direct.FamilyDecimal {
		wrong = append(wrong, fmt.Sprintf("%s <> trunc(%s, %d)", name, name, c.Scale))
	}
	if len(wrong) == 0 {
		return "'f'::text"
	}
	return "CASE WHEN coalesce(bool_or(" + strings.Join(wrong, " OR ") + "), false) THEN 't' ELSE 'f' END"
}

// raw is the column's value as a text of the raw form (direct.fit). An instant is written in UTC with its fraction, unless the definition cuts
// fractions, so that groups are of what is shown; an instant no calendar year of four digits holds becomes a text that fits nothing.
func (s *statement) raw(d direct.Definition, c direct.Column) string {
	name := quote(c.Source)
	if c.Type != "datetime" {
		return name + "::text"
	}
	at := name
	if s.columns[c.Source].Family == direct.FamilyTime {
		at = "(" + name + " AT TIME ZONE " + zone(d, c.Clock) + ")"
	}
	form := `YYYY-MM-DD"T"HH24:MI:SS.US`
	if c.CutFraction {
		form = `YYYY-MM-DD"T"HH24:MI:SS`
	}
	return fmt.Sprintf(`CASE WHEN %[1]s IS NULL THEN NULL WHEN %[1]s >= '0001-01-01 00:00:00+00'::timestamptz AND %[1]s < '10000-01-01 00:00:00+00'::timestamptz THEN to_char(%[1]s AT TIME ZONE 'UTC', '%[2]s') || 'Z' ELSE 'out of range' END`, at, form)
}

// zone is the timezone a clock without a zone runs in, as a literal: the definition's timezone is a name of letters, digits and `_+/-`
// (Definition.Check), and it stands in expressions that are grouped by, which a parameter in two places would make two expressions.
func zone(d direct.Definition, clock string) string {
	if clock == direct.ClockUTC {
		return "'UTC'"
	}
	return "'" + strings.ReplaceAll(d.Timezone, "'", "''") + "'"
}

var (
	bigintPattern = regexp.MustCompile(`^(0|-?[1-9][0-9]{0,17})$`)
	uuidPattern   = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// among: the column, read as a text, is one of the values. The first condition is in the column's own type, for its index; the second
// is the whole truth: the same bytes, whatever the column's collation takes for equal.
func (s *statement) among(name string, c column, values []string) string {
	cast, fits := "", func(string) bool { return true }
	switch {
	case c.base == "text" || c.base == "varchar" || c.base == "bpchar":
		cast = c.base
	case c.base == "uuid":
		cast, fits = "uuid", uuidPattern.MatchString
	case c.Family == direct.FamilyInteger:
		cast, fits = "int8", bigintPattern.MatchString
	}
	exact := func() string {
		return fmt.Sprintf(`%s::text COLLATE "C" = ANY(%s::text[])`, name, s.arg(values))
	}
	if cast == "" {
		return exact()
	}
	own := []string{}
	for _, v := range values {
		if fits(v) {
			own = append(own, v)
		}
	}
	if len(own) == 0 {
		return "false"
	}
	return fmt.Sprintf("(%s = ANY(%s::text[]::%s[]) AND %s)", name, s.arg(own), cast, exact())
}

// asOf narrows to the plan's business date.
func (s *statement) asOf(p direct.Plan) string {
	a := p.Definition.AsOf
	name, c := quote(a.Column), s.columns[a.Column]
	if c.Family == direct.FamilyDate {
		op := "="
		if a.Match == direct.MatchUpTo {
			op = "<="
		}
		return fmt.Sprintf("%s %s %s::date", name, op, s.text(p.AsOf))
	}
	if a.Match == direct.MatchUpTo {
		return s.within(p.Definition, name, c, a.Clock, nil, &p.To)
	}
	return s.within(p.Definition, name, c, a.Clock, &p.From, &p.To)
}

// within: the instant is at or after lo and before hi, either of which may be open. Of a time without a zone the instant is computed, which
// no index knows, so the wider condition on the column itself, a day to each side, comes first.
func (s *statement) within(d direct.Definition, name string, c column, clock string, lo, hi *time.Time) string {
	var out []string
	bound := func(op string, at time.Time, margin string) {
		v := s.text(at.UTC().Format("2006-01-02T15:04:05Z")) + "::timestamptz"
		if c.Family == direct.FamilyInstant {
			out = append(out, fmt.Sprintf("%s %s %s", name, op, v))
			return
		}
		z := zone(d, clock)
		out = append(out, fmt.Sprintf("%s %s (%s AT TIME ZONE %s) %s interval '1 day'", name, op, v, z, margin), fmt.Sprintf("(%s AT TIME ZONE %s) %s %s", name, z, op, v))
	}
	if lo != nil {
		bound(">=", *lo, "-")
	}
	if hi != nil {
		bound("<", *hi, "+")
	}
	return "(" + strings.Join(out, " AND ") + ")"
}

var comparisons = map[string]string{r.OpEq: "=", r.OpNe: "<>", r.OpLt: "<", r.OpLe: "<=", r.OpGt: ">", r.OpGe: ">="}

// filter is a filter of the query as a condition, which means what reporting.MatchesFilter means.
func (s *statement) filter(d direct.Definition, c direct.Column, f r.Filter) (string, error) {
	values, e := r.FilterValues(f)
	if e != nil {
		return "", e
	}
	name := quote(c.Source)
	if c.Fold != "" {
		name = fold(c)
	}
	switch f.Operator {
	case r.OpNull:
		return name + " IS NULL", nil
	case r.OpNotNull:
		return name + " IS NOT NULL", nil
	}
	if c.Type == "datetime" {
		return s.instants(d, c, f.Operator, values)
	}
	var operand func(string) string
	switch c.Type {
	case "string":
		source := s.columns[c.Source]
		switch f.Operator {
		case r.OpEq, r.OpIn:
			return s.among(name, source, values), nil
		case r.OpPrefix:
			return fmt.Sprintf(`starts_with(%s::text COLLATE "C", %s)`, name, s.text(values[0])), nil
		case r.OpContains:
			return fmt.Sprintf(`strpos(%s::text COLLATE "C", %s) > 0`, name, s.text(values[0])), nil
		}
		name += `::text COLLATE "C"`
		operand = s.text
	case "integer", "decimal":
		whole := c.Fold == "" && s.columns[c.Source].Family == direct.FamilyInteger
		operand = func(v string) string {
			if whole && bigintPattern.MatchString(v) {
				return s.text(v) + "::int8"
			}
			return s.text(v) + "::numeric"
		}
	case "date", "boolean":
		operand = func(v string) string { return s.text(v) + "::" + c.Type }
	default:
		return "", fmt.Errorf("a filter of a type the statement does not know: %w", r.ErrUnsupported)
	}
	switch f.Operator {
	case r.OpBetween:
		return fmt.Sprintf("(%s >= %s AND %s <= %s)", name, operand(values[0]), name, operand(values[1])), nil
	case r.OpIn:
		list := make([]string, len(values))
		for i, v := range values {
			list[i] = operand(v)
		}
		return name + " IN (" + strings.Join(list, ", ") + ")", nil
	}
	op, ok := comparisons[f.Operator]
	if !ok {
		return "", fmt.Errorf("a filter of an operator the statement does not know: %w", r.ErrUnsupported)
	}
	return name + " " + op + " " + operand(values[0]), nil
}

// instants is a filter of a datetime column. The platform's instant is a whole second, so a value stands for the second it names.
func (s *statement) instants(d direct.Definition, c direct.Column, op string, values []string) (string, error) {
	at := make([]time.Time, len(values))
	for i, v := range values {
		t, ok := r.ParseInstant(v)
		if !ok {
			return "", r.ErrUnsupported
		}
		at[i] = t
	}
	in := func(lo, hi *time.Time) string {
		return s.within(d, quote(c.Source), s.columns[c.Source], c.Clock, lo, hi)
	}
	next := func(t time.Time) *time.Time { n := t.Add(time.Second); return &n }
	switch op {
	case r.OpEq, r.OpIn:
		list := make([]string, len(at))
		for i := range at {
			list[i] = in(&at[i], next(at[i]))
		}
		return "(" + strings.Join(list, " OR ") + ")", nil
	case r.OpNe:
		return "NOT " + in(&at[0], next(at[0])), nil
	case r.OpLt:
		return in(nil, &at[0]), nil
	case r.OpLe:
		return in(nil, next(at[0])), nil
	case r.OpGt:
		return in(next(at[0]), nil), nil
	case r.OpGe:
		return in(&at[0], nil), nil
	case r.OpBetween:
		return in(&at[0], next(at[1])), nil
	}
	return "", fmt.Errorf("a filter of an operator the statement does not know: %w", r.ErrUnsupported)
}
