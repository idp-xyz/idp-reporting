// Package doctemplates defines the bounded document preview contract.
package doctemplates

import (
	"bytes"
	"encoding/json"
	"fmt"
	r "idp.local/reporting/reporting"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Binding struct {
	Integration string `json:"integration_id"`
	Dataset     r.Ref  `json:"dataset"`
}
type Element struct {
	ID       string  `json:"id"`
	Source   string  `json:"source"`
	Field    string  `json:"field"`
	Text     string  `json:"text"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	Width    float64 `json:"width"`
	Height   float64 `json:"height"`
	FontSize int     `json:"font_size"`
	Align    string  `json:"align"`
}
type PrintProfile struct {
	Mode    string  `json:"mode"`
	OffsetX float64 `json:"offset_x"`
	OffsetY float64 `json:"offset_y"`
}
type Document struct {
	Schema string `json:"schema_version"`
	Kind   string `json:"kind"`
	// Name is the template's display name (S06-A): optional, at most 80 characters, one line, with nothing around it.
	// It is for people and is not part of the layout: nothing that renders or checks a document reads it.
	Name       string         `json:"name,omitempty"`
	Binding    Binding        `json:"binding"`
	Elements   []Element      `json:"elements"`
	Print      *PrintProfile  `json:"print,omitempty"`
	Background *BackgroundRef `json:"background,omitempty"`
	Table      *Table         `json:"table,omitempty"` // schema 1.3: the detail table (S03-F)
	// Schema 2.0 (S03-J) has no elements, print profile, background or table of its own: a group and bands
	// instead. A 2.0 document is written by MarshalJSON in its own closed form.
	Group *GroupSpec `json:"group,omitempty"`
	Bands *Bands     `json:"bands,omitempty"`
	// Page (S06-B) is the page preset and the overprint profile of a 2.x document; a 1.x document has none (it is A4 and
	// has Print and Background of its own).
	Page *Page `json:"page,omitempty"`
	// Fields (ADR 0041) are what a 2.x template that people fill in asks for: it has them exactly when it is bound to FillBinding.
	Fields []FillField `json:"fields,omitempty"`
}

// MarshalJSON writes a 1.x document exactly as its fields have always been written and a 2.0 document
// in its own form, without the keys of 1.x.
func (d Document) MarshalJSON() ([]byte, error) {
	if d.Banded() {
		return json.Marshal(struct {
			Schema  string      `json:"schema_version"`
			Kind    string      `json:"kind"`
			Name    string      `json:"name,omitempty"`
			Binding Binding     `json:"binding"`
			Fields  []FillField `json:"fields,omitempty"`
			Page    *Page       `json:"page,omitempty"`
			Group   *GroupSpec  `json:"group,omitempty"`
			Bands   *Bands      `json:"bands"`
		}{d.Schema, d.Kind, d.Name, d.Binding, d.Fields, d.Page, d.Group, d.Bands})
	}
	type wire Document
	return json.Marshal(wire(d))
}

// Canonical is the configuration an issue job freezes (S03-G): the validated document as the
// store marshals it, so that a later read of the same version yields the same bytes.
func Canonical(d Document) ([]byte, error) {
	if e := Validate(d); e != nil {
		return nil, e
	}
	return json.Marshal(d)
}

// MaxNameRunes is the longest template name.
const MaxNameRunes = 80

// validName says whether a template name is acceptable: empty (none), or valid UTF-8 of one to MaxNameRunes characters on one line
// without control characters and without space around it.
func validName(n string) bool {
	return n == "" || (utf8.ValidString(n) && len([]rune(n)) <= MaxNameRunes && !hasControls(n) && strings.TrimSpace(n) == n)
}

func Validate(d Document) error {
	if !validName(d.Name) {
		return r.ErrInvalid
	}
	if d.Banded() {
		if e := validateBanded(d); e != nil || !d.FilledIn() && d.Fields == nil {
			return e
		}
		return validateFill(d)
	}
	if d.FilledIn() || d.Fields != nil {
		return r.ErrInvalid
	}
	if d.Group != nil || d.Bands != nil || d.Page != nil {
		return r.ErrInvalid
	}
	b, e := json.Marshal(d)
	if e != nil || len(b) > 65536 {
		return r.ErrBudget
	}
	if (d.Schema != "1.0" && d.Schema != "1.1" && d.Schema != "1.2" && d.Schema != "1.3") || d.Kind != "document" || d.Binding.Integration == "" || len(d.Binding.Integration) > 128 || d.Binding.Dataset.ID == "" || len(d.Binding.Dataset.ID) > 128 || d.Binding.Dataset.Version == "" || len(d.Binding.Dataset.Version) > 128 || len(d.Elements) < 1 || len(d.Elements) > 24 {
		return r.ErrInvalid
	}
	if d.Schema == "1.0" && d.Print != nil {
		return r.ErrInvalid
	}
	if d.Schema != "1.0" && (d.Print == nil || (d.Print.Mode != "full" && d.Print.Mode != "variables") || !grid(d.Print.OffsetX) || !grid(d.Print.OffsetY) || math.Abs(d.Print.OffsetX) > 10 || math.Abs(d.Print.OffsetY) > 10) {
		return r.ErrInvalid
	}
	// Schema 1.2 names a background; 1.3 may; the others may not. Only 1.3 has a table.
	if (d.Schema == "1.2" && d.Background == nil) || (d.Schema != "1.2" && d.Schema != "1.3" && d.Background != nil) || (d.Background != nil && !validBackgroundRef(*d.Background)) {
		return r.ErrInvalid
	}
	if (d.Schema == "1.3") != (d.Table != nil) {
		return r.ErrInvalid
	}
	if d.Table != nil {
		if e := validateTable(*d.Table, d.Print, d.Elements); e != nil {
			return e
		}
	}
	bound := false
	ids := map[string]bool{}
	for i, v := range d.Elements {
		number, parseErr := strconv.Atoi(strings.TrimPrefix(v.ID, "n"))
		if parseErr != nil || v.ID != "n"+strconv.Itoa(number) || number < 1 || number > 24 || len(v.ID) < 1 || len(v.ID) > 32 || ids[v.ID] || v.X < 10 || v.X > 190 || v.Y < 25 || v.Y > 265 || v.Width < 10 || v.Width > 190 || v.Height < 5 || v.Height > 245 || tenths(v.X)+tenths(v.Width) > 2000 || tenths(v.Y)+tenths(v.Height) > 2700 || v.FontSize < 8 || v.FontSize > 28 || tenths(v.Height)*72 < v.FontSize*400 || (v.Align != "left" && v.Align != "center" && v.Align != "right") {
			return r.ErrInvalid
		}
		for _, n := range []float64{v.X, v.Y, v.Width, v.Height} {
			if !grid(n) || (d.Schema == "1.0" && n != math.Trunc(n)) {
				return r.ErrInvalid
			}
		}
		if v.Source != "literal" {
			bound = true
		}
		if d.Print != nil && (d.Print.Mode == "full" || v.Source != "literal") {
			x, y := tenths(v.X)+tenths(d.Print.OffsetX), tenths(v.Y)+tenths(d.Print.OffsetY)
			if x < 100 || y < 250 || x+tenths(v.Width) > 2000 || y+tenths(v.Height) > 2700 {
				return r.ErrInvalid
			}
		}
		ids[v.ID] = true
		if v.Source == "literal" {
			if v.Field != "" || !utf8.ValidString(v.Text) || len([]rune(v.Text)) > 256 || hasControls(v.Text) {
				return r.ErrInvalid
			}
		} else if v.Source == "row" || v.Source == "total" {
			if v.Field == "" || len(v.Field) > 128 || v.Text != "" {
				return r.ErrInvalid
			}
		} else {
			return r.ErrInvalid
		}
		for _, prior := range d.Elements[:i] {
			if tenths(v.X) < tenths(prior.X)+tenths(prior.Width) && tenths(prior.X) < tenths(v.X)+tenths(v.Width) && tenths(v.Y) < tenths(prior.Y)+tenths(prior.Height) && tenths(prior.Y) < tenths(v.Y)+tenths(v.Height) {
				return r.ErrInvalid
			}
		}
	}
	if d.Print != nil && d.Print.Mode == "variables" && !bound && d.Table == nil {
		return r.ErrInvalid
	}
	return nil
}

// Bind produces literal strings from an already authorized frozen snapshot, never caller values.
func Bind(d Document, s r.Snapshot, index int) (map[string]string, error) {
	if e := Validate(d); e != nil {
		return nil, e
	}
	if d.Banded() {
		return nil, fmt.Errorf("doctemplates: a 2.x document is bound by row group, not by row: %w", r.ErrUnsupported)
	}
	if d.Binding.Integration != s.Owner.Integration || d.Binding.Dataset != s.Query.Dataset {
		return nil, r.ErrDenied
	}
	if index < 0 || index >= len(s.Result.Rows) {
		return nil, r.ErrInvalid
	}
	cols := map[string]int{}
	for i, c := range s.Result.Columns {
		cols[c.ID] = i
	}
	clock, e := r.ClockFor(s.Query.Timezone, s.Result.Columns)
	if e != nil {
		return nil, e
	}
	out := map[string]string{}
	for _, v := range d.Elements {
		text := v.Text
		if v.Source != "literal" {
			col, ok := cols[v.Field]
			if !ok {
				return nil, r.ErrDenied
			}
			if v.Source == "row" {
				if col >= len(s.Result.Rows[index]) {
					return nil, r.ErrIntegrity
				}
				var e error
				if text, e = fieldText(s.Result.Rows[index][col], s.Result.Columns[col], clock, ""); e != nil {
					return nil, e
				}
			} else {
				total, ok := s.Result.Totals[v.Field]
				if !ok {
					return nil, r.ErrDenied
				}
				var e error
				if text, e = fieldText(total, s.Result.Columns[col], clock, ""); e != nil {
					return nil, e
				}
			}
		}
		// A value the preview cannot print on one line as it is.
		if !utf8.ValidString(text) || len([]rune(text)) > 256 || hasControls(text) {
			reason := ReasonNotCovered
			if utf8.ValidString(text) && len([]rune(text)) > 256 {
				reason = ReasonDoesNotFit
			}
			return nil, Refuse(r.ErrUnsupported, Detail{Reason: reason, Element: v.ID})
		}
		out[v.ID] = text
	}
	return out, nil
}

// fieldText is what a text element prints for a cell: its text as it is, nothing for an absent value, and an instant as the local time of
// the dataset's timezone in the element's form, with the timezone after it. As a day (reporting.InstantDate) it is a date and prints as
// one: no date of a document names a timezone.
func fieldText(cell r.Cell, c r.Column, clock *r.Clock, form string) (string, error) {
	v, has, e := cell.In(c)
	if e != nil || !has || !c.Instant() {
		return v, e
	}
	text, e := clock.Show(v, form)
	if e != nil || form == r.InstantDate {
		return text, e
	}
	return clock.Label(text), nil
}

func hasControls(s string) bool {
	for _, c := range s {
		if c < 32 || c == 0x7F {
			return true
		}
	}
	return false
}

func grid(n float64) bool {
	return !math.IsNaN(n) && !math.IsInf(n, 0) && math.Abs(n*10-math.Round(n*10)) < 1e-7
}
func tenths(n float64) int { return int(math.Round(n * 10)) }

// UnmarshalJSON keeps schema1.0 print-profile-free, including explicit null.
func (d *Document) UnmarshalJSON(data []byte) error {
	type wire Document
	var value wire
	if e := r.DecodeStrict(bytes.NewReader(data), &value); e != nil {
		return e
	}
	var fields map[string]json.RawMessage
	if e := json.Unmarshal(data, &fields); e != nil {
		return e
	}
	if (value.Schema == "1.0" && fields["print"] != nil) || (value.Schema != "1.2" && value.Schema != "1.3" && fields["background"] != nil) || (value.Schema != "1.3" && fields["table"] != nil) {
		return r.ErrInvalid
	}
	// Schema 2.x has none of the keys of 1.x, and 1.x none of 2.x's.
	if value.Schema == SchemaBanded || value.Schema == SchemaCoded {
		for _, k := range []string{"elements", "print", "background", "table"} {
			if fields[k] != nil {
				return r.ErrInvalid
			}
		}
	} else if fields["group"] != nil || fields["bands"] != nil || fields["page"] != nil || fields["fields"] != nil {
		return r.ErrInvalid
	}
	// An explicit null is not a page.
	if raw, present := fields["page"]; present && string(bytes.TrimSpace(raw)) == "null" {
		return r.ErrInvalid
	}
	*d = Document(value)
	return nil
}

func (p *PrintProfile) UnmarshalJSON(data []byte) error {
	type wire PrintProfile
	var value wire
	if e := r.DecodeStrict(bytes.NewReader(data), &value); e != nil {
		return e
	}
	var fields map[string]json.RawMessage
	if e := json.Unmarshal(data, &fields); e != nil {
		return e
	}
	if len(fields) != 3 || fields["mode"] == nil || fields["offset_x"] == nil || fields["offset_y"] == nil {
		return r.ErrInvalid
	}
	*p = PrintProfile(value)
	return nil
}

func (b *BackgroundRef) UnmarshalJSON(data []byte) error {
	type wire BackgroundRef
	var value wire
	if e := r.DecodeStrict(bytes.NewReader(data), &value); e != nil {
		return e
	}
	if !validBackgroundRef(BackgroundRef(value)) {
		return r.ErrInvalid
	}
	*b = BackgroundRef(value)
	return nil
}

func (p *Page) UnmarshalJSON(data []byte) error {
	type wire Page
	var value wire
	if e := r.DecodeStrict(bytes.NewReader(data), &value); e != nil {
		return e
	}
	var fields map[string]json.RawMessage
	if e := json.Unmarshal(data, &fields); e != nil || len(fields) == 0 {
		return r.ErrInvalid
	}
	// The optional keys are written only when they are set: an explicit empty or null one is not canonical.
	if (fields["preset"] != nil && value.Preset == "") || (fields["print"] != nil && value.Print == nil) {
		return r.ErrInvalid
	}
	*p = Page(value)
	return nil
}

func (p *PagePrint) UnmarshalJSON(data []byte) error {
	type wire PagePrint
	var value wire
	if e := r.DecodeStrict(bytes.NewReader(data), &value); e != nil {
		return e
	}
	var fields map[string]json.RawMessage
	if e := json.Unmarshal(data, &fields); e != nil || fields["offset_x"] == nil || fields["offset_y"] == nil || fields["variables_only"] == nil || (fields["background"] != nil && value.Background == nil) {
		return r.ErrInvalid
	}
	*p = PagePrint(value)
	return nil
}
