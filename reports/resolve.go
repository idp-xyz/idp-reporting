package reports

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"idp.local/reporting/layouts"
	r "idp.local/reporting/reporting"
)

// The relative dates (ADR 0031 decision 2): a day, for the as-of date and a filter that compares with one value, and a period, for a
// `between`. Each is said on the calendar of the dataset's timezone at the moment of the run.
const (
	Today        = "today"
	Yesterday    = "yesterday"
	MonthStart   = "month_start"    // the first day of this month
	LastMonthEnd = "last_month_end" // the last day of the month before

	ThisMonth  = "this_month" // its first day to its last
	LastMonth  = "last_month"
	Last7Days  = "last_7_days"  // today and the 6 days before
	Last30Days = "last_30_days" // today and the 29 days before
	ThisYear   = "this_year"
)

var (
	relativeDays    = []string{Today, Yesterday, MonthStart, LastMonthEnd}
	relativePeriods = []string{ThisMonth, LastMonth, Last7Days, Last30Days, ThisYear}
)

func validDate(v string) bool {
	_, e := time.Parse(time.DateOnly, v)
	return e == nil
}

// takes says whether the target can be given the relative date at all: a day for the as-of date and an operator with one value, a period for
// a `between`. Whether the field holds dates is Check's.
func (t Target) takes(relative string) bool {
	switch {
	case t.Kind == TargetAsOf:
		return slices.Contains(relativeDays, relative)
	case t.Kind != TargetFilter:
		return false
	case t.Operator == r.OpBetween:
		return slices.Contains(relativePeriods, relative)
	case slices.Contains([]string{r.OpEq, r.OpNe, r.OpLt, r.OpLe, r.OpGt, r.OpGe}, t.Operator):
		return slices.Contains(relativeDays, relative)
	}
	return false
}

// days is the first and the last day a relative date names on the calendar day today; the same day twice for one that names a day.
func days(relative string, today time.Time) (first, last time.Time) {
	y, m, d := today.Date()
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	switch relative {
	case Yesterday:
		return day(y, m, d-1), day(y, m, d-1)
	case MonthStart:
		return day(y, m, 1), day(y, m, 1)
	case LastMonthEnd:
		return day(y, m, 0), day(y, m, 0)
	case ThisMonth:
		return day(y, m, 1), day(y, m+1, 0)
	case LastMonth:
		return day(y, m-1, 1), day(y, m, 0)
	case Last7Days:
		return day(y, m, d-6), day(y, m, d)
	case Last30Days:
		return day(y, m, d-29), day(y, m, d)
	case ThisYear:
		return day(y, 1, 1), day(y, 12, 31)
	}
	return day(y, m, d), day(y, m, d)
}

// startOf is the first instant of a calendar day in a zone. It is midnight, except where the zone's clocks skip midnight (then it is the
// moment they were set forward) or show it twice (then it is the first of the two).
func startOf(day time.Time, loc *time.Location) time.Time {
	y, m, d := day.Date()
	on := func(t time.Time) bool { ty, tm, td := t.Date(); return ty == y && tm == m && td == d }
	t := time.Date(y, m, d, 0, 0, 0, 0, loc)
	if !on(t) {
		_, end := t.ZoneBounds()
		return end
	}
	start, _ := t.ZoneBounds()
	if start.IsZero() {
		return t
	}
	_, offset := t.Zone()
	_, before := start.Add(-time.Second).Zone()
	if back := before - offset; back > 0 {
		if earlier := t.Add(-time.Duration(back) * time.Second); earlier.Before(start) && on(earlier) {
			return earlier
		}
	}
	return t
}

// texts is a relative date as the texts of a filter's value on the column: days for a `date` column; instants for a `datetime` one, where the
// day a comparison names is whole: `le today` reaches its last second, `gt today` begins after it.
func texts(relative, operator string, c r.Column, now time.Time, loc *time.Location) []string {
	first, last := days(relative, now.In(loc))
	from, to := first.Format(time.DateOnly), last.Format(time.DateOnly)
	if c.Instant() {
		const instant = "2006-01-02T15:04:05Z"
		from = startOf(first, loc).UTC().Format(instant)
		to = startOf(last.AddDate(0, 0, 1), loc).Add(-time.Second).UTC().Format(instant)
	}
	switch operator {
	case r.OpBetween:
		return []string{from, to}
	case r.OpLe, r.OpGt:
		return []string{to}
	}
	return []string{from}
}

// fits holds a value to the column and the declaration it is given for: each text well formed for the column and of the closed list where the
// field has one, a `between` in order, a relative date on a column of dates only (and never `eq` or `ne` on one of instants, which would
// name one second of the day).
func (t Target) fits(v Value, spec r.FilterSpec, c r.Column) bool {
	if t.shape(v) != nil {
		return false
	}
	if v.Relative != "" {
		return c.Type == "date" || c.Instant() && t.Operator != r.OpEq && t.Operator != r.OpNe
	}
	closed := len(spec.Values) > 0 && (t.Operator == r.OpEq || t.Operator == r.OpNe || t.Operator == r.OpIn)
	for _, s := range v.Values {
		if !r.ValidFilterValue(s, c) || closed && !slices.Contains(spec.Values, s) {
			return false
		}
	}
	return t.Operator != r.OpBetween || r.CompareValues(c, v.Values[0], v.Values[1]) <= 0
}

// published is the declaration and the column of a filter's field, when the dataset publishes the operator for it.
func published(d r.Dataset, field, operator string) (r.FilterSpec, r.Column, bool) {
	i := slices.IndexFunc(d.Filters, func(f r.FilterSpec) bool { return f.Field == field })
	j := slices.IndexFunc(d.Columns, func(c r.Column) bool { return c.ID == field })
	if i < 0 || j < 0 || !slices.Contains(d.Filters[i].Operators, operator) {
		return r.FilterSpec{}, r.Column{}, false
	}
	return d.Filters[i], d.Columns[j], true
}

// Check holds a valid report to the dataset it is bound to (ErrInvalid with a Detail otherwise): every filter and sort key one the dataset
// publishes, every default and fixed value well formed for its column, every filter the dataset requires decided once by a required
// parameter or a fixed value, and the table one that fits. What passes is a report whose run can be refused for the reader's values and
// rights only.
func Check(d Document, set r.Dataset) error {
	if set.Ref != d.Binding.Dataset {
		return Refuse(r.ErrDenied, ReasonDatasetAbsent, "binding")
	}
	count, always := map[string]int{}, map[string]bool{}
	for _, p := range d.Parameters {
		at := "parameters." + p.ID
		if p.Target.Kind != TargetFilter {
			continue
		}
		spec, c, ok := published(set, p.Target.Field, p.Target.Operator)
		if !ok {
			return Refuse(r.ErrInvalid, ReasonNotPublished, at)
		}
		if p.Default != nil && !p.Target.fits(*p.Default, spec, c) {
			return Refuse(r.ErrInvalid, ReasonValue, at)
		}
		count[p.Target.Field]++
		always[p.Target.Field] = p.Required
	}
	for i, f := range d.Fixed.Filters {
		at := fmt.Sprintf("fixed.filters.%d", i)
		spec, c, ok := published(set, f.Field, f.Operator)
		if !ok {
			return Refuse(r.ErrInvalid, ReasonNotPublished, at)
		}
		if f.Value != nil && !(Target{Kind: TargetFilter, Field: f.Field, Operator: f.Operator}).fits(*f.Value, spec, c) {
			return Refuse(r.ErrInvalid, ReasonValue, at)
		}
		count[f.Field]++
		always[f.Field] = true
	}
	for _, spec := range set.Filters {
		if spec.Required && (count[spec.Field] != 1 || !always[spec.Field]) {
			return Refuse(r.ErrInvalid, ReasonNotCovered, "filters."+spec.Field)
		}
	}
	for i, s := range d.Sort {
		if !slices.ContainsFunc(set.Sorts, func(o r.SortSpec) bool { return o.Field == s.Field && slices.Contains(o.Directions, s.Direction) }) {
			return Refuse(r.ErrInvalid, ReasonNotPublished, fmt.Sprintf("sort.%d", i))
		}
	}
	if l, ok := d.Layout(); ok {
		// A column the dataset does not have is a mistake in the report and not a right the author lacks: the dataset is one they may read.
		if e := layouts.Check(l, set.Columns, set.Dimensions); e != nil {
			return Refuse(r.ErrInvalid, ReasonTableDoesNot, "presentations")
		}
	}
	for i, p := range d.Presentations {
		if p.Summary == nil {
			continue
		}
		if e := p.Summary.Presented(p.Label).Summary.Fits(set.Columns, set.Dimensions); e != nil {
			return refusedSummary(e, r.ErrInvalid, fmt.Sprintf("presentations.%d", i))
		}
	}
	return nil
}

// Argument is a reader's value for one parameter of a run: Value's two forms, or neither, which clears an optional parameter.
type Argument struct {
	ID       string   `json:"id"`
	Values   []string `json:"values,omitempty"`
	Relative string   `json:"relative,omitempty"`
}

// Resolve makes the query of a run: the report's fixed values and, for each parameter, the reader's argument or else its default, relative
// dates taken at now in the dataset's timezone. It answers the query and the arguments as they were resolved (every parameter that has a
// value, in the report's order, literal), which the run keeps. The report must have passed Check against the dataset, whose filters it
// is resolved by. A refusal says which parameter; the query is one the platform then validates like any other (ValidateQuery), so a report
// can ask nothing a query cannot.
func Resolve(d Document, set r.Dataset, arguments []Argument, now time.Time) (r.QuerySpec, []Argument, error) {
	none := func(e error) (r.QuerySpec, []Argument, error) { return r.QuerySpec{}, nil, e }
	loc, e := time.LoadLocation(set.Timezone)
	if e != nil {
		return none(r.ErrIntegrity)
	}
	given := map[string]Argument{}
	for _, a := range arguments {
		if _, twice := given[a.ID]; twice || !slices.ContainsFunc(d.Parameters, func(p Parameter) bool { return p.ID == a.ID }) {
			entry := "parameters"
			if ValidParameterID(a.ID) {
				entry += "." + a.ID
			}
			return none(Refuse(r.ErrInvalid, ReasonUnknown, entry))
		}
		given[a.ID] = a
	}
	q := r.QuerySpec{SchemaVersion: "1.0", Integration: d.Binding.Integration, Dataset: set.Ref, Metrics: slices.Clone(set.Metrics), Dimensions: slices.Clone(set.Dimensions),
		CurrencyPolicy: set.CurrencyPolicy, Timezone: set.Timezone, Sort: slices.Clone(d.Sort), Page: r.PageSpec{Limit: 100}}
	// apply gives a target its value, and answers the texts it became.
	apply := func(t Target, v Value, entry string) ([]string, error) {
		wrong := Refuse(r.ErrInvalid, ReasonValue, entry)
		if t.shape(v) != nil {
			return nil, wrong
		}
		switch t.Kind {
		case TargetCompanies:
			q.Companies = slices.Clone(v.Values)
			return q.Companies, nil
		case TargetAsOf:
			if v.Relative != "" {
				first, _ := days(v.Relative, now.In(loc))
				v.Values = []string{first.Format(time.DateOnly)}
			}
			q.AsOf = v.Values[0]
			return v.Values, nil
		}
		spec, c, ok := published(set, t.Field, t.Operator)
		if !ok {
			return nil, Refuse(r.ErrUnsupported, ReasonNotPublished, entry)
		}
		if !t.fits(v, spec, c) {
			return nil, wrong
		}
		values := v.Values
		if v.Relative != "" {
			values = texts(v.Relative, t.Operator, c, now, loc)
		}
		text := values[0]
		if t.Operator == r.OpIn || t.Operator == r.OpBetween {
			b, e := json.Marshal(values)
			if e != nil {
				return nil, wrong
			}
			text = string(b)
		}
		q.Filters = append(q.Filters, r.Filter{Field: t.Field, Operator: t.Operator, Value: text})
		return values, nil
	}
	if d.Fixed.Companies != nil {
		if _, e = apply(Target{Kind: TargetCompanies}, Value{Values: d.Fixed.Companies}, "fixed.company_ids"); e != nil {
			return none(e)
		}
	}
	if d.Fixed.AsOf != nil {
		if _, e = apply(Target{Kind: TargetAsOf}, *d.Fixed.AsOf, "fixed.as_of"); e != nil {
			return none(e)
		}
	}
	for i, f := range d.Fixed.Filters {
		if f.Value == nil {
			q.Filters = append(q.Filters, r.Filter{Field: f.Field, Operator: f.Operator})
			continue
		}
		if _, e = apply(Target{Kind: TargetFilter, Field: f.Field, Operator: f.Operator}, *f.Value, fmt.Sprintf("fixed.filters.%d", i)); e != nil {
			return none(e)
		}
	}
	resolved := []Argument{}
	for _, p := range d.Parameters {
		entry := "parameters." + p.ID
		v := Value{}
		if a, ok := given[p.ID]; ok {
			v = Value{Values: a.Values, Relative: a.Relative}
		} else if p.Default != nil {
			v = *p.Default
		}
		if len(v.Values) == 0 && v.Relative == "" {
			if p.Required {
				return none(Refuse(r.ErrInvalid, ReasonRequired, entry))
			}
			continue
		}
		values, e := apply(p.Target, v, entry)
		if e != nil {
			return none(e)
		}
		resolved = append(resolved, Argument{ID: p.ID, Values: slices.Clone(values)})
	}
	return r.Normalize(q), resolved, nil
}

// Defaults is what a run at now takes for each parameter that has a default, in the report's order and literal: what a page fills its form
// with, so that a reader sees the days a relative date means. The report must have passed Check against the dataset.
func Defaults(d Document, set r.Dataset, now time.Time) ([]Argument, error) {
	loc, e := time.LoadLocation(set.Timezone)
	if e != nil {
		return nil, r.ErrIntegrity
	}
	out := []Argument{}
	for _, p := range d.Parameters {
		if p.Default == nil {
			continue
		}
		values := slices.Clone(p.Default.Values)
		switch relative := p.Default.Relative; {
		case relative == "":
		case p.Target.Kind == TargetAsOf:
			first, _ := days(relative, now.In(loc))
			values = []string{first.Format(time.DateOnly)}
		default:
			_, c, ok := published(set, p.Target.Field, p.Target.Operator)
			if !ok {
				return nil, Refuse(r.ErrUnsupported, ReasonNotPublished, "parameters."+p.ID)
			}
			values = texts(relative, p.Target.Operator, c, now, loc)
		}
		out = append(out, Argument{ID: p.ID, Values: values})
	}
	return out, nil
}
