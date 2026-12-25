// Package direct reads a business database the operator gave the platform a read-only account of (S31, docs/ADR_0032_DIRECT_SOURCES.md): a
// source with nobody behind it to ask. It is an adapter like any other (reporting.Adapter); what is its own is that the platform decides
// here what the source product decides elsewhere: what a dataset is (Definition), whose rows a person may read (Rights), and that a read
// stays what it was when it was made (Read).
//
// The package knows no database. A Backend reads one relation as texts; everything that makes a text a value of a dataset, orders the
// rows, adds them up, keeps them and authorizes them is here, once, for every database.
package direct

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	r "idp.local/reporting/reporting"
)

// The bounds of a definition.
const (
	MaxColumns          = 64 // the platform's own bound of a dataset
	MaxIDBytes          = 64
	MaxNameBytes        = 120
	MaxDescriptionBytes = 600
	MaxLabelBytes       = 256
	MaxUnitBytes        = 32
	MaxSourceNameBytes  = 128 // the name of a schema, a relation or a column of the source

	// MaxLargeRows is the most rows a definition may declare for a read (Definition.MaxRows), and MaxLargeCells the most cells they make: the
	// rows are held in memory once, to be ordered and added up. MaxLargeBytes bounds their texts.
	MaxLargeRows  = 100_000
	MaxLargeCells = 2_000_000
	MaxLargeBytes = 64 << 20
)

// The roles of a column.
const (
	RoleDimension = "dimension"
	RoleMetric    = "metric"
)

// How a grouped dataset makes a metric of its rows: the sum of a column's values, or how many rows there are (of a column: how many have a
// value).
const (
	FoldSum   = "sum"
	FoldCount = "count"
)

// How the business date of a dataset is compared with the date a query asks for: the rows of that day, or the rows up to and including it.
const (
	MatchOn   = "on"
	MatchUpTo = "up_to"
)

// What a source's time without a zone means: the wall clock of the dataset's timezone, or UTC.
const (
	ClockLocal = "local"
	ClockUTC   = "utc"
)

// Definition is one version of a dataset over one relation (ADR 0032 decision 4): what a person who knows the data says of it, and
// everything the platform needs to write the statement. It holds no value of the data and nobody's rights.
type Definition struct {
	// ID is the dataset's name in queries, layouts and reports; it does not change over the versions.
	ID string `json:"id"`
	// Name and Description are for the people who choose the dataset.
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Relation    Relation `json:"relation"`
	// Timezone is the calendar of the dataset's dates and the clock its instants are shown by.
	Timezone string `json:"timezone"`
	// Scope is the source column that says whose a row is: the company, the warehouse, the branch, the customer. Without it, and of a row
	// whose scope has no value, only a person who may read everything reads anything.
	Scope string `json:"scope,omitempty"`
	// AsOf is the business date of a row. Without it the dataset is the state at the moment it is read.
	AsOf *AsOf `json:"as_of,omitempty"`
	// Grouped: one row for each combination of the dimensions, its metrics made of the source's rows (Column.Fold).
	Grouped bool `json:"grouped,omitempty"`
	// Columns are the dimensions, then the metrics.
	Columns []Column       `json:"columns"`
	Filters []r.FilterSpec `json:"filters,omitempty"`
	Sorts   []r.SortSpec   `json:"sorts,omitempty"`
	// MaxRows is how many rows a read of the dataset may have, when that is more than any dataset's (S29-C, reporting.Dataset.MaxRows).
	MaxRows int `json:"max_rows,omitempty"`
}

// Relation is what a dataset is read from: a table or a view of a schema the operator allowed, or a query the operator wrote in the
// configuration, by its name. Exactly one of the two.
type Relation struct {
	Schema string `json:"schema,omitempty"`
	Name   string `json:"name,omitempty"`
	Query  string `json:"query,omitempty"`
}

// AsOf is the source column of the business date and how it is compared (MatchOn, MatchUpTo).
type AsOf struct {
	Column string `json:"column"`
	Match  string `json:"match"`
	// Clock is what the column's times mean when they carry no zone (ClockLocal, ClockUTC); empty for a date and for a time with a zone.
	Clock string `json:"clock,omitempty"`
}

// Column is one column of the dataset: what the catalogue says of it (reporting.Column) and where its values come from.
type Column struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Role        string `json:"role"`
	Type        string `json:"type"`
	Scale       int    `json:"scale,omitempty"`
	Currency    string `json:"currency,omitempty"`
	Unit        string `json:"unit,omitempty"`
	Nullable    bool   `json:"nullable,omitempty"`
	Aggregation string `json:"aggregation,omitempty"`
	// Source is the source's column. Only the count of a group's rows has none.
	Source string `json:"source,omitempty"`
	// Fold makes a metric of a grouped dataset (FoldSum, FoldCount).
	Fold string `json:"fold,omitempty"`
	// Clock is what the source's times mean when they carry no zone. CutFraction says that fractions of a second are cut off: without it a
	// time that has one does not fit, because an instant of the platform is a whole second (ADR 0028 decision 2).
	Clock       string `json:"clock,omitempty"`
	CutFraction bool   `json:"cut_fraction,omitempty"`
}

// Problem is one thing wrong with a definition, or between a definition and the source: a code of the closed set below, and the field or
// column it is about. It carries names only, never a value of the data.
type Problem struct {
	// Path is the definition's field: `columns[2].type`. Column is the dataset's column id, when the problem is of one.
	Path   string `json:"path"`
	Column string `json:"column,omitempty"`
	Code   string `json:"code"`
}

func (p Problem) Error() string {
	if p.Column != "" {
		return fmt.Sprintf("%s (%s): %s", p.Path, p.Column, p.Code)
	}
	return p.Path + ": " + p.Code
}

// The codes of a definition's own problems.
const (
	CodeID              = "INVALID_ID"
	CodeText            = "INVALID_TEXT"
	CodeRelation        = "INVALID_RELATION"
	CodeTimezone        = "INVALID_TIMEZONE"
	CodeSourceName      = "INVALID_SOURCE_NAME"
	CodeMatch           = "INVALID_MATCH"
	CodeClock           = "INVALID_CLOCK"
	CodeColumnCount     = "INVALID_COLUMN_COUNT"
	CodeColumnOrder     = "DIMENSIONS_FIRST"
	CodeColumnRole      = "INVALID_ROLE"
	CodeColumnType      = "INVALID_TYPE"
	CodeColumnTwice     = "DUPLICATE_ID"
	CodeAggregation     = "INVALID_AGGREGATION"
	CodeFold            = "INVALID_FOLD"
	CodeCut             = "INVALID_CUT_FRACTION"
	CodeNarrowing       = "INVALID_FILTERS_OR_SORTS"
	CodeMaxRows         = "INVALID_MAX_ROWS"
	CodeSchemaDenied    = "SCHEMA_NOT_ALLOWED"
	CodeQueryUnknown    = "QUERY_NOT_CONFIGURED"
	CodeRelationMissing = "RELATION_NOT_READABLE"
	CodeColumnMissing   = "COLUMN_MISSING"
	CodeTypeMismatch    = "SOURCE_TYPE_DOES_NOT_FIT"
	CodeClockNeeded     = "CLOCK_NEEDED"
	CodeClockUnneeded   = "CLOCK_NOT_NEEDED"
	CodeRequestDate     = "REQUEST_TAKES_ANOTHER_DATE" // the API's request is narrowed by a business date the dataset does not have
)

// The codes of a read that failed on the data.
const (
	CodeValueMissing = "VALUE_MISSING"      // no value in a column that is not nullable
	CodeValueMisfit  = "VALUE_DOES_NOT_FIT" // a value that is not of the declared type or scale
	CodeRowOutside   = "ROW_OUTSIDE_QUERY"  // the source returned a row the statement excludes
)

var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ValidID says whether a text is the id of a dataset or of one of its columns, or a version: 1..64 of letters, digits, `.`, `_` and `-`,
// starting with a letter or a digit.
func ValidID(s string) bool { return len(s) <= MaxIDBytes && idPattern.MatchString(s) }

// validSourceName: a name of the source, as its own catalogue spells it. It is quoted wherever it is used; what is refused here is what no
// name needs, a control character above all.
func validSourceName(s string) bool {
	return s != "" && len(s) <= MaxSourceNameBytes && utf8.ValidString(s) && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, func(c rune) bool { return c < 0x20 || c == 0x7f || c == utf8.RuneError })
}

func validLine(s string, max int) bool {
	return s != "" && len(s) <= max && utf8.ValidString(s) && strings.TrimSpace(s) != "" && !strings.ContainsFunc(s, func(c rune) bool { return c < 0x20 || c == 0x7f || c == 0xFFFE || c == 0xFFFF })
}

// Check lists everything wrong with the definition by itself, without the source: an empty list is a definition whose dataset the platform
// can run (reporting.ValidateQuery accepts a query of it).
func (d Definition) Check() []Problem {
	var out []Problem
	add := func(path, column, code string) { out = append(out, Problem{Path: path, Column: column, Code: code}) }
	if !ValidID(d.ID) {
		add("id", "", CodeID)
	}
	if !validLine(d.Name, MaxNameBytes) {
		add("name", "", CodeText)
	}
	if d.Description != "" && !validLine(d.Description, MaxDescriptionBytes) {
		add("description", "", CodeText)
	}
	named, queried := d.Relation.Schema != "" || d.Relation.Name != "", d.Relation.Query != ""
	switch {
	case named == queried,
		named && (!validSourceName(d.Relation.Schema) || !validSourceName(d.Relation.Name)),
		queried && !ValidID(d.Relation.Query):
		add("relation", "", CodeRelation)
	}
	if _, e := r.NewClock(d.Timezone); e != nil || !zonePattern.MatchString(d.Timezone) {
		add("timezone", "", CodeTimezone)
	}
	if d.Scope != "" && !validSourceName(d.Scope) {
		add("scope", "", CodeSourceName)
	}
	if a := d.AsOf; a != nil {
		if !validSourceName(a.Column) {
			add("as_of.column", "", CodeSourceName)
		}
		if a.Match != MatchOn && a.Match != MatchUpTo {
			add("as_of.match", "", CodeMatch)
		}
		if !validClock(a.Clock) {
			add("as_of.clock", "", CodeClock)
		}
	}
	if len(d.Columns) == 0 || len(d.Columns) > MaxColumns {
		add("columns", "", CodeColumnCount)
		return out
	}
	if d.MaxRows != 0 && (d.MaxRows <= r.MaxRows || d.MaxRows > MaxLargeRows || d.MaxRows*len(d.Columns) > MaxLargeCells) {
		add("max_rows", "", CodeMaxRows)
	}
	seen := map[string]bool{}
	metrics := false
	for i, c := range d.Columns {
		at := func(field string) string { return fmt.Sprintf("columns[%d].%s", i, field) }
		if !ValidID(c.ID) {
			add(at("id"), c.ID, CodeID)
		} else if seen[c.ID] {
			add(at("id"), c.ID, CodeColumnTwice)
		}
		seen[c.ID] = true
		if !validLine(c.Label, MaxLabelBytes) {
			add(at("label"), c.ID, CodeText)
		}
		if c.Currency != "" && !validLine(c.Currency, MaxUnitBytes) {
			add(at("currency"), c.ID, CodeText)
		}
		if c.Unit != "" && !validLine(c.Unit, MaxUnitBytes) {
			add(at("unit"), c.ID, CodeText)
		}
		switch c.Role {
		case RoleMetric:
			metrics = true
		case RoleDimension:
			if metrics {
				add(at("role"), c.ID, CodeColumnOrder)
			}
		default:
			add(at("role"), c.ID, CodeColumnRole)
		}
		if !validType(c) {
			add(at("type"), c.ID, CodeColumnType)
		}
		if c.Clock != "" && (c.Type != "datetime" || !validClock(c.Clock)) {
			add(at("clock"), c.ID, CodeClock)
		}
		if c.CutFraction && c.Type != "datetime" {
			add(at("cut_fraction"), c.ID, CodeCut)
		}
		switch {
		case c.Role == RoleDimension && c.Aggregation != "",
			c.Role == RoleMetric && c.Aggregation != "" && c.Aggregation != r.AggregateSum && c.Aggregation != r.AggregateNone,
			c.Role == RoleMetric && c.Aggregation == r.AggregateSum && !r.NumericColumnType(c.Type):
			add(at("aggregation"), c.ID, CodeAggregation)
		}
		if !d.validFold(c) {
			add(at("fold"), c.ID, CodeFold)
		}
		if c.Source == "" && c.Fold != FoldCount || c.Source != "" && !validSourceName(c.Source) {
			add(at("source"), c.ID, CodeSourceName)
		}
	}
	if len(out) == 0 && !runnable(d.Dataset("1")) {
		add("filters", "", CodeNarrowing)
	}
	return out
}

// validFold: a metric of a grouped dataset is a sum of numbers, or a count, which is an integer that always has a value; nothing else folds.
func (d Definition) validFold(c Column) bool {
	if !d.Grouped || c.Role != RoleMetric {
		return c.Fold == ""
	}
	switch c.Fold {
	case FoldSum:
		return r.NumericColumnType(c.Type)
	case FoldCount:
		return c.Type == "integer" && !c.Nullable
	}
	return false
}

func validClock(s string) bool { return s == "" || s == ClockLocal || s == ClockUTC }

// zonePattern is the spelling of every IANA name: the name goes to the database, which has its own list.
var zonePattern = regexp.MustCompile(`^[A-Za-z0-9_+/-]{1,64}$`)

func validType(c Column) bool {
	switch c.Type {
	case "string", "date", "datetime", "boolean", "integer":
		return c.Scale == 0
	case "decimal":
		return c.Scale >= 0 && c.Scale <= 18
	}
	return false
}

// Dataset is the catalogue's entry of the definition as the given version.
//
// A metric that is not summed has no total: nothing the platform could add says what the price or the rate of the whole is. The catalogue
// says it the way it says every absent value, by a column that may have none (ADR 0028 decision 1), so such a metric is published nullable;
// a source row without a value where the definition does not allow one still fails the read.
func (d Definition) Dataset(version string) r.Dataset {
	out := r.Dataset{Ref: r.Ref{ID: d.ID, Version: version}, Columns: []r.Column{}, Metrics: []r.Ref{}, Dimensions: []string{}, Timezone: d.Timezone, Filters: d.Filters, Sorts: d.Sorts, Name: d.Name, Description: d.Description, MaxRows: d.MaxRows}
	for _, c := range d.Columns {
		out.Columns = append(out.Columns, c.published())
		if c.Role == RoleMetric {
			out.Metrics = append(out.Metrics, r.Ref{ID: c.ID, Version: version})
		} else {
			out.Dimensions = append(out.Dimensions, c.ID)
		}
	}
	return out
}

func (c Column) published() r.Column {
	return r.Column{ID: c.ID, Label: c.Label, Type: c.Type, Scale: c.Scale, Currency: c.Currency, Unit: c.Unit, Nullable: c.Nullable || c.untotalled(), Aggregation: c.Aggregation}
}

// untotalled: a metric whose values may not be added.
func (c Column) untotalled() bool { return c.Role == RoleMetric && c.Aggregation != r.AggregateSum }

// runnable: the platform accepts a query of exactly the dataset's shape, with each required filter answered.
func runnable(d r.Dataset) bool {
	q := r.QuerySpec{SchemaVersion: "1.0", Integration: "i", Dataset: d.Ref, Companies: []string{"c"}, Metrics: d.Metrics, Dimensions: d.Dimensions, Filters: []r.Filter{}, Sort: []r.Sort{}, AsOf: "2000-01-01", Timezone: d.Timezone, Page: r.PageSpec{Limit: 1}}
	for _, f := range d.Filters {
		if !f.Required {
			continue
		}
		i := slices.IndexFunc(d.Columns, func(c r.Column) bool { return c.ID == f.Field })
		if i < 0 || len(f.Operators) == 0 {
			return false
		}
		q.Filters = append(q.Filters, probe(f, d.Columns[i]))
	}
	return r.ValidateQuery(r.Normalize(q), d) == nil
}

// probe is a filter of the spec that is well formed: what a required one is answered with to see whether the dataset can be asked at all.
func probe(f r.FilterSpec, c r.Column) r.Filter {
	value := map[string]string{"string": "x", "date": "2000-01-01", "datetime": "2000-01-01T00:00:00Z", "boolean": "true", "integer": "0", "decimal": "0"}[c.Type]
	if c.Type == "decimal" && c.Scale > 0 {
		value += "." + strings.Repeat("0", c.Scale)
	}
	if len(f.Values) > 0 {
		value = f.Values[0]
	}
	op := f.Operators[0]
	switch op {
	case r.OpNull, r.OpNotNull:
		value = ""
	case r.OpIn:
		value = `["` + jsonInner(value) + `"]`
	case r.OpBetween:
		value = `["` + jsonInner(value) + `","` + jsonInner(value) + `"]`
	}
	return r.Filter{Field: f.Field, Operator: op, Value: value}
}

// Column answers the definition's column of an id.
func (d Definition) Column(id string) (Column, bool) {
	i := slices.IndexFunc(d.Columns, func(c Column) bool { return c.ID == id })
	if i < 0 {
		return Column{}, false
	}
	return d.Columns[i], true
}

// Sources lists the source's columns the definition reads, each once.
func (d Definition) Sources() []string {
	var out []string
	add := func(s string) {
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	add(d.Scope)
	if d.AsOf != nil {
		add(d.AsOf.Column)
	}
	for _, c := range d.Columns {
		add(c.Source)
	}
	return out
}

// Digest is what the definition says, as a digest: a published version's never changes, and a read remembers the one it was made by.
func (d Definition) Digest() string { return r.Digest(d) }

// day is the first instant of a calendar day and of the next one on the dataset's calendar.
func (d Definition) day(asOf string) (from, to time.Time, err error) {
	loc, err := time.LoadLocation(d.Timezone)
	if err != nil {
		return from, to, fmt.Errorf("the timezone of a dataset: %w", r.ErrIntegrity)
	}
	t, err := time.ParseInLocation("2006-01-02", asOf, loc)
	if err != nil || t.Year() < 1 || t.Year() > 9998 {
		return from, to, r.ErrInvalid
	}
	return t, time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc), nil
}
