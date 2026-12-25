// Package reports is the report (S28, docs/ADR_0031_THE_REPORT.md): a versioned document that says what to ask of one dataset, which of it the
// reader chooses, and how the answer is shown. It holds no row, no value of the data and no right. The package validates a report against its
// own shape (Validate) and against its dataset (Check), resolves its parameters into the query a person's own request would be (Resolve), and
// defines the store the two storages implement (Store).
package reports

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"idp.local/reporting/layouts"
	r "idp.local/reporting/reporting"
)

// Schema is the one schema version a report speaks.
const Schema = "1.0"

// The bounds of a report (ADR 0031 decisions 1, 2 and 7).
const (
	MaxBytes            = 128 << 10
	MaxPresentations    = 8
	MaxParameters       = r.MaxQueryFilters + 2 // every filter a query may carry, the companies and the date
	MaxFormats          = 8
	MaxNameBytes        = 120
	MaxFolderBytes      = 120
	MaxDescriptionRunes = 400
	MaxLabelRunes       = 64
	MaxHelpRunes        = 200
	MaxCompanies        = 100
)

// Document is one version of a report. Everything a query needs is a parameter or fixed: the companies and the as-of date always one of the
// two, a filter one of the two or absent. What is fixed is the author's convenience and never a restriction: a reader who may query the
// dataset can ask for the rest.
type Document struct {
	Schema        string          `json:"schema_version"`
	Name          string          `json:"name"`
	Description   string          `json:"description,omitempty"`
	Folder        string          `json:"folder,omitempty"`
	Binding       layouts.Binding `json:"binding"`
	Parameters    []Parameter     `json:"parameters,omitempty"`
	Fixed         Fixed           `json:"fixed"`
	Sort          []r.Sort        `json:"sort,omitempty"`
	Presentations []Presentation  `json:"presentations"`
	Formats       []string        `json:"export_formats,omitempty"`
}

// Parameter is one value of the query that the reader chooses. Required says that a run must have a value for it, the reader's or the
// default. A default is what the page starts with and what a run without the parameter takes; a reader clears an optional one by giving
// no value.
type Parameter struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Help     string `json:"help,omitempty"`
	Required bool   `json:"required,omitempty"`
	Target   Target `json:"target"`
	Default  *Value `json:"default,omitempty"`
}

// Target is what a parameter names: the companies, the as-of date, or one filter the dataset publishes (its field and operator).
type Target struct {
	Kind     string `json:"kind"`
	Field    string `json:"field,omitempty"`
	Operator string `json:"operator,omitempty"`
}

// The kinds of a target.
const (
	TargetCompanies = "companies"
	TargetAsOf      = "as_of"
	TargetFilter    = "filter"
)

// Value is a literal or a relative date, exactly one of the two. A literal is the texts a filter's value is made of (reporting.FilterValues):
// one for a scalar operator and the as-of date, one or more for `in` and the companies, two for `between`.
type Value struct {
	Values   []string `json:"values,omitempty"`
	Relative string   `json:"relative,omitempty"`
}

// Fixed is what the author decided. Companies and AsOf are absent when a parameter chooses them.
type Fixed struct {
	Companies []string      `json:"company_ids,omitempty"`
	AsOf      *Value        `json:"as_of,omitempty"`
	Filters   []FixedFilter `json:"filters,omitempty"`
}

// FixedFilter is a filter of every run of the report. Value is absent for the operators that take none (null and not_null).
type FixedFilter struct {
	Field    string `json:"field"`
	Operator string `json:"operator"`
	Value    *Value `json:"value,omitempty"`
}

// Presentation is one way a run is shown: the table, whose columns the report carries itself, a document template pinned by id and
// version, of the same space as the report, or a summary of the rows (S30-B).
type Presentation struct {
	Kind     string       `json:"kind"`
	Label    string       `json:"label,omitempty"`
	Table    *Table       `json:"table,omitempty"`
	Template *TemplateRef `json:"template,omitempty"`
	Summary  *Grouped     `json:"summary,omitempty"`
	// Print says that readers may print the document, without a number and without the preview's banner (S32-A, ADR 0034 decision 2).
	Print bool `json:"print,omitempty"`
}

// The kinds of a presentation.
const (
	KindTable    = "table"
	KindDocument = "document"
	KindSummary  = "summary"
)

// Table is what a layout 1.1 says of a table (ADR 0024), inside the report.
type Table struct {
	Title     string             `json:"title,omitempty"`
	Footnote  string             `json:"footnote,omitempty"`
	Columns   []layouts.Column   `json:"columns"`
	Subtotals *layouts.Subtotals `json:"subtotals,omitempty"`
	Marks     []layouts.Mark     `json:"marks,omitempty"`
}

// TemplateRef pins a document template's version.
type TemplateRef struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}

// Layout is the report's table as the layout document it is equal to, so that one set of rules holds both; false for a report without one.
func (d Document) Layout() (layouts.Document, bool) {
	for _, p := range d.Presentations {
		if p.Kind == KindTable && p.Table != nil {
			t := p.Table
			return layouts.Document{Schema: layouts.Schema11, Binding: d.Binding, Title: t.Title, Footnote: t.Footnote, Columns: t.Columns, Subtotals: t.Subtotals, Marks: t.Marks}, true
		}
	}
	return layouts.Document{}, false
}

// The reasons a report or a run of one is refused (Detail.Reason). They and the place are names, never a value of the data or of a filter.
const (
	ReasonShape         = "SHAPE"           // the entry is not whole: a name, a label, an id or a count outside its bounds
	ReasonNotPublished  = "NOT_PUBLISHED"   // the dataset does not publish the field, the operator, the direction or the column
	ReasonNotCovered    = "NOT_COVERED"     // the companies, the date or a filter the dataset requires is neither a parameter nor fixed
	ReasonTwice         = "TWICE"           // two entries decide the same thing
	ReasonValue         = "VALUE"           // a value is not well formed for what it is given for
	ReasonRequired      = "REQUIRED"        // a run has no value for a required parameter
	ReasonUnknown       = "UNKNOWN"         // a run names a parameter the report does not have
	ReasonTemplate      = "TEMPLATE"        // a pinned template version is not there, or is bound to another dataset
	ReasonFormat        = "FORMAT"          // the deployment does not make the export format
	ReasonTableDoesNot  = "TABLE"           // the table does not fit the dataset
	ReasonDatasetAbsent = "DATASET_ABSENT"  // the reader's catalogue does not hold the dataset version
	ReasonNotPrinted    = "NOT_PRINTED"     // the report does not say that the presentation may be printed, or its template cannot be
	ReasonNotADimension = "NOT_A_DIMENSION" // a summary's groups are of a column that is no dimension of the dataset
	ReasonNotADate      = "NOT_A_DATE"      // a summary's period is of a column that holds no dates
	ReasonNotSummed     = "NOT_SUMMED"      // a summary adds a metric whose source does not say that it may be added
	ReasonSuperseded    = "SUPERSEDED"      // another version was published since the reader was shown the one to run
)

// Detail says why and where: the reason and the entry, as a path of the document (`parameters.period`, `fixed.filters.1`,
// `presentations.0`, `sort.0`).
type Detail struct {
	Reason string `json:"reason"`
	Entry  string `json:"entry,omitempty"`
}

// Refusal is a refusal with its detail; it wraps the sentinel that decides the code of the answer.
type Refusal struct {
	Detail Detail
	err    error
}

func (e *Refusal) Unwrap() error { return e.err }
func (e *Refusal) Error() string {
	return e.Detail.Reason + " at " + e.Detail.Entry + ": " + e.err.Error()
}

// Refuse gives a sentinel the detail.
func Refuse(err error, reason, entry string) error {
	return &Refusal{Detail: Detail{Reason: reason, Entry: entry}, err: err}
}

// DetailOf is the detail of the first refusal in err's chain.
func DetailOf(err error) (Detail, bool) {
	var refusal *Refusal
	if errors.As(err, &refusal) {
		return refusal.Detail, true
	}
	return Detail{}, false
}

var parameterID = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// ValidParameterID says whether a text is the id of a parameter: a letter, then letters, digits and underscores, at most 32.
func ValidParameterID(id string) bool { return parameterID.MatchString(id) }

// printed says whether s is one line a person reads, of at most max characters and not blank.
func printed(s string, max int) bool { return r.Literal(s, max) && strings.TrimSpace(s) != "" }

func validRef(ref r.Ref) bool {
	return ref.ID != "" && len(ref.ID) <= 128 && ref.Version != "" && len(ref.Version) <= 128
}

// Validate holds a report to its own shape (ErrInvalid otherwise, with a Detail; ErrBudget over 128 KiB): everything that can be judged
// without the dataset. What needs the dataset is Check.
func Validate(d Document) error {
	b, e := json.Marshal(d)
	if e != nil || len(b) > MaxBytes {
		return r.ErrBudget
	}
	bad := func(entry string) error { return Refuse(r.ErrInvalid, ReasonShape, entry) }
	switch {
	case d.Schema != Schema:
		return bad("schema_version")
	case !r.ValidScheduleName(d.Name):
		return bad("name")
	case d.Folder != "" && (len(d.Folder) > MaxFolderBytes || !r.ValidScheduleName(d.Folder)):
		return bad("folder")
	case d.Description != "" && !printed(d.Description, MaxDescriptionRunes):
		return bad("description")
	case d.Binding.Integration == "" || len(d.Binding.Integration) > 128 || !validRef(d.Binding.Dataset):
		return bad("binding")
	case len(d.Parameters) > MaxParameters:
		return bad("parameters")
	case len(d.Fixed.Filters) > r.MaxQueryFilters:
		return bad("fixed.filters")
	case len(d.Sort) > r.MaxQuerySortKeys:
		return bad("sort")
	case len(d.Presentations) == 0 || len(d.Presentations) > MaxPresentations:
		return bad("presentations")
	case len(d.Formats) > MaxFormats:
		return bad("export_formats")
	}
	ids, decided := map[string]bool{}, map[Target]bool{}
	for i, p := range d.Parameters {
		at := "parameters." + p.ID
		if !ValidParameterID(p.ID) || ids[p.ID] {
			return bad(fmt.Sprintf("parameters.%d", i))
		}
		ids[p.ID] = true
		if !printed(p.Label, MaxLabelRunes) || p.Help != "" && !printed(p.Help, MaxHelpRunes) {
			return bad(at)
		}
		switch p.Target.Kind {
		case TargetCompanies, TargetAsOf:
			// A query always needs them, so a reader cannot leave them out.
			if p.Target.Field != "" || p.Target.Operator != "" || !p.Required {
				return bad(at)
			}
		case TargetFilter:
			if p.Target.Field == "" || len(p.Target.Field) > 128 || !slices.Contains(r.FilterOperators, p.Target.Operator) || r.TakesNoValue(p.Target.Operator) {
				return bad(at)
			}
		default:
			return bad(at)
		}
		if decided[p.Target] {
			return Refuse(r.ErrInvalid, ReasonTwice, at)
		}
		decided[p.Target] = true
		if p.Default != nil {
			if e = p.Target.shape(*p.Default); e != nil {
				return Refuse(r.ErrInvalid, ReasonValue, at)
			}
		}
	}
	for _, c := range []struct {
		kind, entry string
		fixed       bool
	}{{TargetCompanies, "fixed.company_ids", d.Fixed.Companies != nil}, {TargetAsOf, "fixed.as_of", d.Fixed.AsOf != nil}} {
		switch asked := decided[Target{Kind: c.kind}]; {
		case asked && c.fixed:
			return Refuse(r.ErrInvalid, ReasonTwice, c.entry)
		case !asked && !c.fixed:
			return Refuse(r.ErrInvalid, ReasonNotCovered, c.entry)
		}
	}
	if d.Fixed.Companies != nil && (Target{Kind: TargetCompanies}).shape(Value{Values: d.Fixed.Companies}) != nil {
		return Refuse(r.ErrInvalid, ReasonValue, "fixed.company_ids")
	}
	if d.Fixed.AsOf != nil && (Target{Kind: TargetAsOf}).shape(*d.Fixed.AsOf) != nil {
		return Refuse(r.ErrInvalid, ReasonValue, "fixed.as_of")
	}
	for i, f := range d.Fixed.Filters {
		at := fmt.Sprintf("fixed.filters.%d", i)
		t := Target{Kind: TargetFilter, Field: f.Field, Operator: f.Operator}
		if f.Field == "" || len(f.Field) > 128 || !slices.Contains(r.FilterOperators, f.Operator) || (f.Value == nil) != r.TakesNoValue(f.Operator) {
			return bad(at)
		}
		if decided[t] {
			return Refuse(r.ErrInvalid, ReasonTwice, at)
		}
		decided[t] = true
		if f.Value != nil && t.shape(*f.Value) != nil {
			return Refuse(r.ErrInvalid, ReasonValue, at)
		}
	}
	sorted := map[string]bool{}
	for i, s := range d.Sort {
		if s.Field == "" || len(s.Field) > 128 || sorted[s.Field] || !slices.Contains(r.SortDirections, s.Direction) {
			return bad(fmt.Sprintf("sort.%d", i))
		}
		sorted[s.Field] = true
	}
	tables, summaries := 0, 0
	for i, p := range d.Presentations {
		at := fmt.Sprintf("presentations.%d", i)
		if p.Label != "" && !printed(p.Label, MaxLabelRunes) {
			return bad(at)
		}
		switch p.Kind {
		case KindTable:
			if tables++; tables > 1 || p.Table == nil || p.Template != nil || p.Summary != nil || p.Print {
				return bad(at)
			}
		case KindDocument:
			// A document is offered by its name, so it has one.
			if p.Table != nil || p.Summary != nil || p.Template == nil || p.Label == "" || !layouts.ValidID(p.Template.ID) || p.Template.Version < 1 {
				return bad(at)
			}
		case KindSummary:
			// Its label is what stands above it, on the page and on the sheet.
			if summaries++; p.Table != nil || p.Template != nil || p.Print || p.Summary == nil || p.Label == "" {
				return bad(at)
			}
			if e = p.Summary.validate(p.Label); e != nil {
				return refusedSummary(e, r.ErrInvalid, at)
			}
		default:
			return bad(at)
		}
	}
	if l, ok := d.Layout(); ok {
		if e = layouts.Validate(l); e != nil {
			return &Refusal{Detail: Detail{Reason: ReasonTableDoesNot, Entry: "presentations"}, err: e}
		}
	}
	formats := map[string]bool{}
	for _, f := range d.Formats {
		if !r.ValidExportFormat(f) || formats[f] {
			return bad("export_formats")
		}
		formats[f] = true
	}
	// An export is of the summaries and the table: a report without either offers none.
	if len(d.Formats) > 0 && tables == 0 && summaries == 0 {
		return bad("export_formats")
	}
	return nil
}

// shape holds a value to what the target takes, as far as that can be said without the dataset: one of a literal and a relative date, a
// relative date of the closed set where one is meant, and the number of texts of the operator, each within the bound of any filter value.
func (t Target) shape(v Value) error {
	if (len(v.Values) == 0) == (v.Relative == "") {
		return r.ErrInvalid
	}
	if v.Relative != "" {
		if !t.takes(v.Relative) {
			return r.ErrInvalid
		}
		return nil
	}
	low, high := 1, 1
	switch {
	case t.Kind == TargetCompanies:
		high = MaxCompanies
	case t.Operator == r.OpIn:
		high = r.MaxInValues
	case t.Operator == r.OpBetween:
		low, high = 2, 2
	}
	if len(v.Values) < low || len(v.Values) > high {
		return r.ErrInvalid
	}
	seen := map[string]bool{}
	for _, s := range v.Values {
		if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > r.MaxFilterValueChars {
			return r.ErrInvalid
		}
		if t.Kind == TargetCompanies && (len(s) > 128 || seen[s]) {
			return r.ErrInvalid
		}
		seen[s] = true
	}
	if t.Kind == TargetAsOf && !validDate(v.Values[0]) {
		return r.ErrInvalid
	}
	return nil
}
