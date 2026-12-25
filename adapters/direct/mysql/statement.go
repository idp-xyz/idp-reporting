package mysql

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"idp.local/reporting/adapters/direct"
	r "idp.local/reporting/reporting"
)

// statement writes the one SELECT of a plan, under the same rule as PostgreSQL's (adapters/direct/pgsql): every identifier is a name the
// source's catalogue was just found to have, quoted; every value is a bound parameter; only the texts of the operator's own queries are
// not written here. Texts are compared, ordered and grouped as the bytes of their UTF-8, never by a collation, for which "a" and "A" or
// "ab" and "ab " may be equal.
type statement struct {
	columns map[string]column // by the source's name
	args    []any
}

// column is a source column as the statement needs it. charset and collation are of a text column of a table or view, empty for others.
type column struct {
	direct.SourceColumn
	charset, collation string
}

func quote(name string) string { return "`" + strings.ReplaceAll(name, "`", "``") + "`" }

func (s *statement) arg(v string) string {
	s.args = append(s.args, v)
	return "?"
}

// bytes is a value as the bytes a text column's value is compared as.
func (s *statement) bytes(v string) string { return "CAST(" + s.arg(v) + " AS BINARY)" }

// from is the relation of the definition as a FROM item. The newline ends a comment an operator's query may end with.
func from(rel direct.Relation, queries map[string]string) string {
	if rel.Query != "" {
		return "(" + queries[rel.Query] + "\n) AS q"
	}
	return quote(rel.Schema) + "." + quote(rel.Name)
}

// longest is one byte more than a value may have: a longer text is cut to a length that cannot fit, and is not carried whole.
const longest = 4097

// build answers the statement and its arguments. The columns come first; then, for single rows of a dataset with a scope column, the row's
// scope; for groups, one t or f for each summed column that says whether a value under the sum does not fit the column.
func build(p direct.Plan, columns map[string]column, queries map[string]string, zone *time.Location) (string, []any, error) {
	s := &statement{columns: columns}
	d := p.Definition
	var out, groups, checks, where, having []string
	for _, c := range d.Columns {
		if c.Fold != "" {
			out = append(out, "CAST("+fold(c)+" AS CHAR)")
			if check := s.misfit(c); check != "" {
				checks = append(checks, check)
			}
			continue
		}
		e := s.raw(d, c, zone)
		out, groups = append(out, e), append(groups, e)
	}
	switch {
	case d.Grouped:
		out = append(out, checks...)
	case d.Scope != "":
		out = append(out, s.text(d.Scope))
	}
	if p.Scopes != nil {
		if d.Scope == "" {
			return "", nil, fmt.Errorf("a plan with companies needs a scope column: %w", r.ErrInvalid)
		}
		where = append(where, s.among(d.Scope, p.Scopes))
	}
	if d.AsOf != nil {
		where = append(where, s.asOf(p, zone))
	}
	for _, f := range p.Filters {
		c, ok := d.Column(f.Field)
		if !ok {
			return "", nil, fmt.Errorf("a filter of a column the definition does not have: %w", r.ErrUnsupported)
		}
		cond, e := s.filter(c, f, zone)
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
		b.WriteString(" HAVING " + strings.Join(append([]string{"COUNT(*) > 0"}, having...), " AND "))
	}
	fmt.Fprintf(&b, " LIMIT %d", p.Limit)
	return b.String(), s.args, nil
}

func fold(c direct.Column) string {
	switch {
	case c.Fold == direct.FoldSum:
		return "SUM(" + quote(c.Source) + ")"
	case c.Source != "":
		return "COUNT(" + quote(c.Source) + ")"
	}
	return "COUNT(*)"
}

// misfit is t for a group of which a source value under the sum is not what the column says: none where one is needed, or one with digits
// beyond the scale, which the sum could hide.
func (s *statement) misfit(c direct.Column) string {
	if c.Fold != direct.FoldSum {
		return ""
	}
	name, wrong := quote(c.Source), []string{}
	if !c.Nullable {
		wrong = append(wrong, name+" IS NULL")
	}
	if s.columns[c.Source].Family == direct.FamilyDecimal {
		wrong = append(wrong, fmt.Sprintf("%s <> TRUNCATE(%s, %d)", name, name, c.Scale))
	}
	if len(wrong) == 0 {
		return "'f'"
	}
	return "IF(COALESCE(MAX(" + strings.Join(wrong, " OR ") + "), 0), 't', 'f')"
}

// text is a column that names something, whole, as bytes.
func (s *statement) text(source string) string {
	if s.columns[source].Family == direct.FamilyString {
		return "CAST(CONVERT(" + quote(source) + " USING utf8mb4) AS BINARY)"
	}
	return "CAST(CAST(" + quote(source) + " AS CHAR) AS BINARY)"
}

const (
	inSeconds = "'%Y-%m-%dT%H:%i:%s'"
	inFull    = "'%Y-%m-%dT%H:%i:%s.%f'"
	moment    = "2006-01-02 15:04:05.000000"
)

// raw is the column's value as a text of the raw form (direct.fit), save for a time, which comes without its zone (collect). Of a clock's
// time the statement groups what the clock shows; an hour that it skips is moved to where the clock shows the same instants, so that a
// group is of one instant.
func (s *statement) raw(d direct.Definition, c direct.Column, zone *time.Location) string {
	name := quote(c.Source)
	switch c.Type {
	case "string":
		return fmt.Sprintf("LEFT(%s, %d)", s.text(c.Source), longest)
	case "boolean":
		return "CASE " + name + " WHEN 1 THEN 'true' WHEN 0 THEN 'false' ELSE CAST(" + name + " + 0 AS CHAR) END"
	case "datetime":
		if d.Grouped && s.columns[c.Source].Family == direct.FamilyTime && c.Clock != direct.ClockUTC {
			if skipped := gaps(zone); len(skipped) > 0 {
				var b strings.Builder
				for _, g := range skipped {
					fmt.Fprintf(&b, " WHEN %s >= '%s' AND %s < '%s' THEN %s + INTERVAL %d SECOND", name, g.from.Format(moment), name, g.to.Format(moment), name, int(g.by/time.Second))
				}
				name = "CASE" + b.String() + " ELSE " + name + " END"
			}
		}
		form := inFull
		if c.CutFraction {
			form = inSeconds
		}
		return "DATE_FORMAT(" + name + ", " + form + ")"
	}
	return "CAST(" + name + " AS CHAR)"
}

var (
	integerPattern = regexp.MustCompile(`^-?[0-9]{1,18}$`)
	serverName     = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)
)

// among: the column, read as a text, is one of the values. The first condition is in the column's own type, for its index, and lets
// through whatever its collation takes for equal; the second is the whole truth.
func (s *statement) among(source string, values []string) string {
	c, own := s.columns[source], []string{}
	switch {
	case c.Family == direct.FamilyInteger:
		for _, v := range values {
			if integerPattern.MatchString(v) {
				own = append(own, "CAST("+s.arg(v)+" AS SIGNED)")
			}
		}
		if len(own) == 0 {
			return "FALSE"
		}
	case c.Family == direct.FamilyString && serverName.MatchString(c.charset) && serverName.MatchString(c.collation):
		// What the column's character set does not have becomes a question mark, which the second condition does not let pass.
		for _, v := range values {
			own = append(own, "CONVERT(CAST("+s.arg(v)+" AS CHAR CHARACTER SET utf8mb4) USING "+c.charset+") COLLATE "+c.collation)
		}
	}
	exact := make([]string, len(values))
	for i, v := range values {
		exact[i] = s.bytes(v)
	}
	cond := s.text(source) + " IN (" + strings.Join(exact, ", ") + ")"
	if len(own) == 0 {
		return cond
	}
	return "(" + quote(source) + " IN (" + strings.Join(own, ", ") + ") AND " + cond + ")"
}

// asOf narrows to the plan's business date.
func (s *statement) asOf(p direct.Plan, zone *time.Location) string {
	a := p.Definition.AsOf
	if s.columns[a.Column].Family == direct.FamilyDate {
		op := "="
		if a.Match == direct.MatchUpTo {
			op = "<="
		}
		return fmt.Sprintf("%s %s CAST(%s AS DATE)", quote(a.Column), op, s.arg(p.AsOf))
	}
	if a.Match == direct.MatchUpTo {
		return s.within(a.Column, a.Clock, zone, nil, &p.To)
	}
	return s.within(a.Column, a.Clock, zone, &p.From, &p.To)
}

// within: the instant is at or after lo and before hi, either of which may be open, as conditions of the column as it is. A column of
// instants is read in UTC (session).
func (s *statement) within(source, clock string, zone *time.Location, lo, hi *time.Time) string {
	if s.columns[source].Family == direct.FamilyInstant || clock == direct.ClockUTC {
		zone = time.UTC
	}
	name, any := quote(source), []string{}
	for _, v := range walls(zone, lo, hi) {
		// A bound beyond the years a column can hold bounds nothing, or everything.
		if v.to != nil && v.to.Year() < 1 || v.from != nil && v.from.Year() > 9999 {
			continue
		}
		all := []string{name + " IS NOT NULL"}
		if v.from != nil && v.from.Year() >= 1 {
			all = append(all, name+" >= CAST("+s.arg(v.from.Format(moment))+" AS DATETIME(6))")
		}
		if v.to != nil && v.to.Year() <= 9999 {
			all = append(all, name+" < CAST("+s.arg(v.to.Format(moment))+" AS DATETIME(6))")
		}
		any = append(any, strings.Join(all, " AND "))
	}
	if len(any) == 0 {
		return "FALSE"
	}
	return "(" + strings.Join(any, " OR ") + ")"
}

var comparisons = map[string]string{r.OpEq: "=", r.OpNe: "<>", r.OpLt: "<", r.OpLe: "<=", r.OpGt: ">", r.OpGe: ">="}

// maxDigits is how many digits a decimal of the server may have.
const maxDigits = 65

// filter is a filter of the query as a condition, which means what reporting.MatchesFilter means.
func (s *statement) filter(c direct.Column, f r.Filter, zone *time.Location) (string, error) {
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
	var operand func(string) string
	switch c.Type {
	case "datetime":
		return s.instants(c, f.Operator, values, zone)
	case "string":
		switch f.Operator {
		case r.OpEq, r.OpIn:
			return s.among(c.Source, values), nil
		case r.OpPrefix:
			return fmt.Sprintf("LEFT(%s, %d) = %s", s.text(c.Source), len(values[0]), s.bytes(values[0])), nil
		case r.OpContains:
			// The bytes of a character never begin within those of another, so bytes find what characters would.
			return fmt.Sprintf("LOCATE(%s, %s) > 0", s.bytes(values[0]), s.text(c.Source)), nil
		}
		name, operand = s.text(c.Source), s.bytes
	case "integer", "decimal":
		for _, v := range values {
			whole, fraction, _ := strings.Cut(strings.TrimPrefix(v, "-"), ".")
			if len(whole)+len(fraction) > maxDigits {
				return "", fmt.Errorf("a number of more digits than the database compares: %w", r.ErrUnsupported)
			}
		}
		operand = func(v string) string {
			_, fraction, _ := strings.Cut(v, ".")
			return fmt.Sprintf("CAST(%s AS DECIMAL(%d,%d))", s.arg(v), maxDigits, len(fraction))
		}
	case "date":
		operand = func(v string) string { return "CAST(" + s.arg(v) + " AS DATE)" }
	case "boolean":
		operand = func(v string) string {
			if v == "true" {
				return "1"
			}
			return "0"
		}
	default:
		return "", fmt.Errorf("a filter of a type the statement does not know: %w", r.ErrUnsupported)
	}
	switch f.Operator {
	case r.OpBetween:
		low := name + " >= " + operand(values[0])
		return "(" + low + " AND " + name + " <= " + operand(values[1]) + ")", nil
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
func (s *statement) instants(c direct.Column, op string, values []string, zone *time.Location) (string, error) {
	at := make([]time.Time, len(values))
	for i, v := range values {
		t, ok := r.ParseInstant(v)
		if !ok {
			return "", r.ErrUnsupported
		}
		at[i] = t
	}
	in := func(lo, hi *time.Time) string { return s.within(c.Source, c.Clock, zone, lo, hi) }
	next := func(t time.Time) *time.Time { n := t.Add(time.Second); return &n }
	switch op {
	case r.OpEq, r.OpIn:
		list := make([]string, len(at))
		for i := range at {
			list[i] = in(&at[i], next(at[i]))
		}
		return "(" + strings.Join(list, " OR ") + ")", nil
	case r.OpNe:
		return "(" + quote(c.Source) + " IS NOT NULL AND NOT " + in(&at[0], next(at[0])) + ")", nil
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
