package doctemplates

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	r "idp.local/reporting/reporting"
)

// Templates that people fill in (ADR 0041): a 2.x template that declares its own fields instead of naming a dataset's columns. Nobody's data is
// read for it: somebody types the values, and the document is laid out by the code that lays out every other one. What was typed becomes a
// snapshot of the template's own fields, as a sample's rows do (samples.go), so that sums, wrapping, pages and refusals are the same.

// FillBinding is what such a template has in the place of a dataset. No product may be named so (server/config.go), and no snapshot is of it, so
// nothing that needs a product takes such a template: not a query, not a report, not an official issue.
var FillBinding = Binding{Integration: "~fill", Dataset: r.Ref{ID: "fill", Version: "1"}}

// The bounds of a fill-in template and of what is filled in.
const (
	MaxFillFields    = 128
	MaxFillOptions   = 100
	MaxFillText      = 1000 // characters of a value
	MaxFillLine      = 256  // characters of a value on one line, and the default
	MaxFillDigits    = 28   // digits of a number, those after the point included
	MaxFillRows      = 500  // rows of one document
	MaxFillDocuments = 100  // documents filled in and put out at once
	fillSampleRows   = 2
)

// The types of a field, and where it is asked for: once in a document, or in every row of its table.
const (
	FillInteger = "integer"
	FillDecimal = "decimal"
	FillDate    = "date"
	FillChoice  = "choice"
)

// FillField is something a person is asked for.
type FillField struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Type  string `json:"type"`  // text, integer, decimal, date, choice
	Scope string `json:"scope"` // document, row
	// Required is asked when the document is put out; what is saved on the way may lack it.
	Required  bool     `json:"required,omitempty"`
	MaxLength int      `json:"max_length,omitempty"` // of a text; 0 is MaxFillLine, or MaxFillText for one of several lines
	Multiline bool     `json:"multiline,omitempty"`
	Scale     int      `json:"scale,omitempty"`   // digits after the point of a decimal
	Options   []string `json:"options,omitempty"` // of a choice
	Sum       bool     `json:"sum,omitempty"`     // a number of a row that the table adds up
	// Product makes a decimal of two other numbers, and nobody is asked for it: the amount of a quantity and a price. It is rounded half away
	// from zero to the scale.
	Product []string `json:"product,omitempty"`
	Sample  string   `json:"sample,omitempty"` // what the designer's preview shows
}

// Why a value is not taken. A FillProblem names the place and never the value.
const (
	FillMissing      = "MISSING"
	FillNotNumber    = "NOT_A_NUMBER"
	FillTooPrecise   = "TOO_MANY_DECIMALS"
	FillNotDate      = "NOT_A_DATE"
	FillNotOption    = "NOT_AN_OPTION"
	FillTooLong      = "TOO_LONG"
	FillNotPrintable = "NOT_PRINTABLE"
	FillUnknown      = "UNKNOWN_FIELD"
	FillNoRows       = "NO_ROWS"
	FillTooManyRows  = "TOO_MANY_ROWS"
)

// FillProblem is one thing wrong with what was filled in.
type FillProblem struct {
	Document int    `json:"document"`
	Row      *int   `json:"row,omitempty"`
	Field    string `json:"field,omitempty"`
	Reason   string `json:"reason"`
}

// FillRefusal refuses what was filled in, with everything that is wrong at once.
type FillRefusal struct{ Problems []FillProblem }

func (e *FillRefusal) Error() string { return r.ErrUnsupported.Error() }
func (e *FillRefusal) Unwrap() error { return r.ErrUnsupported }

// InDocument is a refusal of one of several documents that were filled in together: which one, from 0.
type InDocument struct {
	Document int
	Err      error
}

func (e *InDocument) Error() string { return e.Err.Error() }
func (e *InDocument) Unwrap() error { return e.Err }

// maxFillProblems is how many are named: a table pasted into the wrong columns is wrong everywhere.
const maxFillProblems = 100

// FillDocument is what somebody typed for one document: the values by field id, and the rows of its table. An empty text is no value.
type FillDocument struct {
	Values map[string]string   `json:"values"`
	Rows   []map[string]string `json:"rows,omitempty"`
}

var fillID = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,39}$`)

// FilledIn reports a template that people fill in.
func (d Document) FilledIn() bool { return d.Binding.Integration == FillBinding.Integration }

func (d Document) fillField(id string) (FillField, bool) {
	i := slices.IndexFunc(d.Fields, func(f FillField) bool { return f.ID == id })
	if i < 0 {
		return FillField{}, false
	}
	return d.Fields[i], true
}

func (f FillField) number() bool { return f.Type == FillInteger || f.Type == FillDecimal }

// limit is the most characters of a text field.
func (f FillField) limit() int {
	switch {
	case f.MaxLength > 0:
		return f.MaxLength
	case f.Multiline:
		return MaxFillText
	}
	return MaxFillLine
}

// validateFill checks what a fill-in template adds to a 2.x document that is valid otherwise: its fields, and that it shows nothing else.
func validateFill(d Document) error {
	if d.Binding != FillBinding || !d.Banded() || d.Group != nil || len(d.Fields) < 1 || len(d.Fields) > MaxFillFields {
		return r.ErrInvalid
	}
	ids, labels := map[string]bool{}, map[string]bool{}
	for _, f := range d.Fields {
		if !fillID.MatchString(f.ID) || ids[f.ID] || !oneLine(f.Label, MaxLabelRunes) || labels[f.Label] || f.check() != nil {
			return r.ErrInvalid
		}
		ids[f.ID], labels[f.Label] = true, true
	}
	for _, f := range d.Fields {
		for _, id := range f.Product {
			// Of two numbers somebody types, in the same row or once in the document.
			if of, ok := d.fillField(id); !ok || !of.number() || of.Product != nil || f.Scope == ScopeDocument && of.Scope != ScopeDocument {
				return r.ErrInvalid
			}
		}
	}
	for _, bi := range d.Items() {
		it := bi.Item
		if it.Source == SourceIssueNumber || it.Instant != "" || slices.ContainsFunc(it.Columns, func(c ItemColumn) bool { return c.Instant != "" }) {
			return r.ErrInvalid // it has no number from a product, and no field of instants
		}
		for _, id := range itemFieldRefs(it) {
			f, ok := d.fillField(id)
			if !ok || it.Source == SourceGroupSum && !f.Sum || it.Source == SourceField && it.Type != TypeTable && f.Scope != ScopeDocument {
				return r.ErrInvalid
			}
		}
	}
	return nil
}

// check is what a field has to be by itself.
func (f FillField) check() error {
	ok := f.Scope == ScopeDocument || f.Scope == ScopeRow
	switch f.Type {
	case "text", FillInteger, FillDecimal, FillDate, FillChoice:
	default:
		ok = false
	}
	ok = ok && (f.Type == "text" || f.MaxLength == 0 && !f.Multiline) && f.MaxLength >= 0 && f.MaxLength <= MaxFillText && (f.Multiline || f.MaxLength <= MaxFillLine) &&
		(f.Type == FillDecimal || f.Scale == 0 && f.Product == nil) && f.Scale >= 0 && f.Scale <= 6 && (!f.Sum || f.number() && f.Scope == ScopeRow) &&
		(f.Type == FillChoice) == (len(f.Options) > 0) && len(f.Options) <= MaxFillOptions
	seen := map[string]bool{}
	for _, o := range f.Options {
		ok = ok && oneLine(o, MaxLabelRunes) && !seen[o]
		seen[o] = true
	}
	if f.Product != nil {
		ok = ok && len(f.Product) == 2 && f.Product[0] != f.Product[1] && !f.Required && f.Sample == ""
	}
	if !ok {
		return r.ErrInvalid
	}
	if _, reason := f.value(f.Sample); reason != "" {
		return r.ErrInvalid
	}
	return nil
}

// value is what a text somebody typed is for the field, as it is printed and added; "" when there is none. reason says why it is not taken.
func (f FillField) value(text string) (value, reason string) {
	if !utf8.ValidString(text) {
		return "", FillNotPrintable
	}
	if f.Multiline {
		text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	}
	if strings.TrimSpace(text) == "" {
		return "", ""
	}
	switch f.Type {
	case FillInteger, FillDecimal:
		if !exactNumber.MatchString(text) {
			return "", FillNotNumber
		}
		whole, frac, _ := strings.Cut(strings.TrimPrefix(text, "-"), ".")
		if f.Type == FillInteger && strings.Contains(text, ".") || len(frac) > f.Scale {
			return "", FillTooPrecise
		}
		if len(whole)+f.Scale > MaxFillDigits {
			return "", FillTooLong
		}
		if f.Scale > 0 {
			if frac == "" {
				text += "."
			}
			text += strings.Repeat("0", f.Scale-len(frac))
		}
		return text, ""
	case FillDate:
		if t, e := time.Parse(time.DateOnly, text); e != nil || t.Year() < 1 {
			return "", FillNotDate
		}
		return text, ""
	case FillChoice:
		if !slices.Contains(f.Options, text) {
			return "", FillNotOption
		}
		return text, ""
	}
	for _, c := range text {
		if (c < 32 && (c != '\n' || !f.Multiline)) || c == 0x7F {
			return "", FillNotPrintable
		}
	}
	if utf8.RuneCountInString(text) > f.limit() {
		return "", FillTooLong
	}
	return text, ""
}

// FillIn is the document that what was typed makes of the template, ready to be laid out. at is its place among those filled in together, which
// its problems name. A required field that has no value is a problem of a complete document alone: a preview prints nothing there.
func FillIn(d Document, doc FillDocument, at int, complete bool) (BoundDocument, error) {
	if e := Validate(d); e != nil {
		return BoundDocument{}, e
	}
	if !d.FilledIn() {
		return BoundDocument{}, r.ErrInvalid
	}
	var problems []FillProblem
	wrong := func(row *int, field, reason string) {
		if len(problems) < maxFillProblems {
			problems = append(problems, FillProblem{Document: at, Row: row, Field: field, Reason: reason})
		}
	}
	read := func(row *int, scope string, given map[string]string) map[string]string {
		out := map[string]string{}
		for _, f := range d.Fields {
			if f.Scope != scope || f.Product != nil {
				continue
			}
			v, reason := f.value(given[f.ID])
			if reason == "" && v == "" && f.Required && complete {
				reason = FillMissing
			}
			if reason != "" {
				wrong(row, f.ID, reason)
				continue
			}
			out[f.ID] = v
		}
		for _, id := range slices.Sorted(maps.Keys(given)) {
			if f, ok := d.fillField(id); !ok || f.Scope != scope || f.Product != nil {
				if !fillID.MatchString(id) {
					id = ""
				}
				wrong(row, id, FillUnknown)
			}
		}
		return out
	}
	head := read(nil, ScopeDocument, doc.Values)
	d.multiply(ScopeDocument, head)
	rows := []map[string]string{head}
	switch {
	case len(doc.Rows) > MaxFillRows:
		wrong(nil, "", FillTooManyRows)
	case d.Form() && len(doc.Rows) > 0:
		wrong(nil, "", FillTooManyRows)
	case !d.Form() && len(doc.Rows) == 0:
		if complete {
			wrong(nil, "", FillNoRows)
		}
	case !d.Form():
		rows = make([]map[string]string, len(doc.Rows))
		for i, given := range doc.Rows {
			row := read(&i, ScopeRow, given)
			maps.Copy(row, head)
			d.multiply(ScopeRow, row)
			rows[i] = row
		}
	}
	if len(problems) > 0 {
		return BoundDocument{}, &FillRefusal{Problems: problems}
	}
	snap := d.fillSnapshot(rows)
	group, e := GroupOf(d, snap, 0)
	if e != nil {
		return BoundDocument{}, e
	}
	return BindDocument(d, snap, group)
}

// multiply adds the products of a scope to the values; one of which a factor has no value has none.
func (d Document) multiply(scope string, values map[string]string) {
	for _, f := range d.Fields {
		if f.Scope != scope || f.Product == nil {
			continue
		}
		a, b := values[f.Product[0]], values[f.Product[1]]
		if a == "" || b == "" {
			values[f.ID] = ""
			continue
		}
		values[f.ID] = product(a, b, f.Scale)
	}
}

// product multiplies two exact decimals and rounds half away from zero to the scale.
func product(a, b string, scale int) string {
	fraction := func(v string) int { _, f, _ := strings.Cut(v, "."); return len(f) }
	fa, fb := fraction(a), fraction(b)
	n := new(big.Int).Mul(scaledInt(a, fa), scaledInt(b, fb))
	negative := n.Sign() < 0
	n.Abs(n)
	if drop := fa + fb - scale; drop > 0 {
		unit := pow10(drop)
		n.Add(n, new(big.Int).Rsh(unit, 1)) // a power of ten is even
		n.Quo(n, unit)
	} else {
		n.Mul(n, pow10(-drop))
	}
	if negative {
		n.Neg(n)
	}
	sum := decimalSum{scale: scale, frac: scale}
	sum.sum.Set(n)
	return sum.String()
}

// fillSnapshot is the rows as a frozen read of the template's own fields would have them. Every field may be without a value.
func (d Document) fillSnapshot(rows []map[string]string) r.Snapshot {
	snap := r.Snapshot{ID: "fill", Owner: r.Owner{Integration: FillBinding.Integration}}
	snap.Query = r.QuerySpec{Integration: FillBinding.Integration, Dataset: FillBinding.Dataset}
	snap.Result.Totals = map[string]r.Cell{}
	for _, f := range d.Fields {
		c := r.Column{ID: f.ID, Label: f.Label, Type: "string", Scale: f.Scale, Nullable: true}
		if f.number() || f.Type == FillDate {
			c.Type = f.Type
		}
		if f.Sum {
			c.Aggregation = r.AggregateSum
			snap.Query.Metrics = append(snap.Query.Metrics, r.Ref{ID: f.ID, Version: "1"})
		} else {
			snap.Query.Dimensions = append(snap.Query.Dimensions, f.ID)
		}
		snap.Result.Columns = append(snap.Result.Columns, c)
	}
	for _, row := range rows {
		cells := make([]r.Cell, len(d.Fields))
		for i, f := range d.Fields {
			cells[i] = r.NoValue()
			if v := row[f.ID]; v != "" {
				cells[i] = r.Text(v)
			}
		}
		snap.Result.Rows = append(snap.Result.Rows, cells)
	}
	return snap
}

// FillSample is the document of the fields' samples, for the designer's preview.
func FillSample(d Document) FillDocument {
	out, row := FillDocument{Values: map[string]string{}}, map[string]string{}
	for _, f := range d.Fields {
		if f.Sample == "" {
			continue
		}
		if f.Scope == ScopeRow {
			row[f.ID] = f.Sample
		} else {
			out.Values[f.ID] = f.Sample
		}
	}
	if !d.Form() {
		for range fillSampleRows {
			out.Rows = append(out.Rows, row)
		}
	}
	return out
}

// FillIn makes a template that people fill in of a sample: its fields are the sample's slots, and what the sample shows is what their previews
// show. No dataset is needed.
func (s Sample) FillIn(name string) (Document, error) {
	d, e := copyDocument(s.Document)
	if e != nil {
		return Document{}, e
	}
	d.Binding, d.Name, d.Group = FillBinding, name, nil
	wrapped := map[string]bool{}
	for _, bi := range d.Items() {
		if bi.Item.Wrap && bi.Item.Source == SourceField {
			wrapped[bi.Item.Field] = true
		}
	}
	labels := map[string]bool{}
	for _, slot := range s.Fields {
		f := FillField{ID: slot.ID, Label: slot.Label, Type: slot.Type, Scope: slot.Scope, Scale: slot.Scale, Sum: slot.Metric, Multiline: slot.Type == "text" && wrapped[slot.ID], Sample: s.Rows[0][slot.ID]}
		if d.Form() {
			f.Scope, f.Sum = ScopeDocument, false // the sample makes a document of each of its rows
		}
		if v, reason := f.value(f.Sample); reason != "" {
			f.Sample = ""
		} else {
			f.Sample = v
		}
		for n := 2; labels[f.Label]; n++ {
			f.Label = fmt.Sprintf("%s %d", slot.Label, n)
		}
		labels[f.Label] = true
		d.Fields = append(d.Fields, f)
	}
	return d, Validate(d)
}

// BindFields makes a template of a dataset of one that people fill in, the layout as it is: each field becomes the column it is mapped to, as a
// sample's slots do in a copy.
func (d Document) BindFields(binding Binding, name string, mapping map[string]FieldMapping) (Document, error) {
	if !d.FilledIn() {
		return Document{}, r.ErrInvalid
	}
	s := Sample{Document: d}
	for _, f := range d.Fields {
		s.Fields = append(s.Fields, SampleField{ID: f.ID, Label: f.Label})
	}
	return s.Bind(binding, name, mapping)
}

// copyDocument is a deep copy through the document's own form.
func copyDocument(d Document) (Document, error) {
	raw, e := json.Marshal(d)
	if e != nil {
		return Document{}, e
	}
	var out Document
	e = json.Unmarshal(raw, &out)
	return out, e
}

// UnmarshalJSON reads a document that was filled in: its values are there, if only empty.
func (d *FillDocument) UnmarshalJSON(data []byte) error {
	type wire FillDocument
	var value wire
	if e := r.DecodeStrict(bytes.NewReader(data), &value); e != nil {
		return e
	}
	if value.Values == nil {
		return r.ErrInvalid
	}
	*d = FillDocument(value)
	return nil
}

// Storable says whether a document that was filled in is small enough and plain enough to be kept, whatever is wrong with it for its template.
func (d FillDocument) Storable() bool {
	plain := func(values map[string]string) bool {
		if len(values) > MaxFillFields {
			return false
		}
		for id, v := range values {
			// PostgreSQL's jsonb has no NUL.
			if !fillID.MatchString(id) || !utf8.ValidString(v) || strings.ContainsRune(v, 0) || utf8.RuneCountInString(v) > MaxFillText {
				return false
			}
		}
		return true
	}
	return plain(d.Values) && len(d.Rows) <= MaxFillRows && !slices.ContainsFunc(d.Rows, func(row map[string]string) bool { return !plain(row) })
}
