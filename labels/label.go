// Package labels is the label template (ADR 0035): what a label looks like and which values it needs, designed here and printed by PHI.
//
// It is its own kind of template and not a preset of doctemplates: it has no dataset, no group, no banner and no stamp, because its values
// come with each print, from a person or from the warehouse system, and not from a report. Validate holds a template to its own shape.
// Convert (publication.go) turns a valid one into what PHI is sent, held to what PHI says it prints. A Store keeps labels in versions and
// with each publication what it was turned into, which goes to PHI with every print (print.go). The one place that talks to PHI is the package phi.
package labels

import (
	"bytes"
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"idp.local/reporting/doctemplates"
	r "idp.local/reporting/reporting"
)

// Schema is the one schema version a label template speaks, Kind what tells it from a document template.
const (
	Schema = "1.0"
	Kind   = "label"
)

// The bounds of a label template. The size of a label is bounded here only against nonsense; whether PHI can print it is PHI's to say.
const (
	MaxBytes      = 128 << 10
	MaxElements   = 100
	MaxFields     = 50
	MaxLabelRunes = 40
	MaxTextLength = 500
	// MaxNumberLength is the most characters of an integer or a decimal. PHI compares numbers as 64-bit floats, which hold 15 digits
	// exactly; a longer "number" is an identifier (an SSCC, a tracking number) and belongs in a text field, which also keeps its zeros.
	MaxNumberLength = 15
	MaxFontSize     = 144

	minSide MM = 50
	maxSide MM = 10000
)

// MM is a length in tenths of a millimetre, written in JSON as millimetres with at most one decimal. It is never a float: the same
// template must always convert to the same bytes, whose checksum is what PHI tells one version from another by. Only the place of an element
// that is turned can be negative (Element).
type MM int

var mmPattern = regexp.MustCompile(`^-?(0|[1-9][0-9]{0,4})(\.[0-9])?$`)

func (m MM) String() string {
	sign, n := "", int(m)
	if n < 0 {
		sign, n = "-", -n
	}
	if n%10 == 0 {
		return sign + strconv.Itoa(n/10)
	}
	return sign + strconv.Itoa(n/10) + "." + strconv.Itoa(n%10)
}

func (m MM) MarshalJSON() ([]byte, error) { return []byte(m.String()), nil }

func (m *MM) UnmarshalJSON(data []byte) error {
	if !mmPattern.Match(data) {
		return r.ErrInvalid
	}
	whole, tenth, _ := strings.Cut(string(data), ".")
	n, _ := strconv.Atoi(whole + (tenth + "0")[:1])
	*m = MM(n)
	return nil
}

// Template is one version of a label template.
type Template struct {
	Schema string `json:"schema_version"`
	Kind   string `json:"kind"`
	Name   string `json:"name,omitempty"`
	Width  MM     `json:"width"`
	Height MM     `json:"height"`
	// DPI is the resolution the label is designed for. Which ones exist is PHI's to say (Convert).
	DPI      int       `json:"dpi"`
	Fields   []Field   `json:"fields"`
	Elements []Element `json:"elements"`
}

// The types of a field.
const (
	TypeText    = "text"
	TypeInteger = "integer"
	TypeDecimal = "decimal"
	TypeDate    = "date"
)

// Field is a value the label needs when it is printed. The business system, PHI's portal or its integration runtime sends it under Name.
type Field struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Type     string `json:"type"`
	Required bool   `json:"required,omitempty"`
	// MaxLength is the most characters of a value. A date has none: its form fixes it.
	MaxLength int `json:"max_length,omitempty"`
	// Sample is what the canvas and the preview show. The designer types it; it is never copied from a snapshot, and it is not sent to PHI
	// with the template. Only an optional field may be without one.
	Sample string `json:"sample,omitempty"`
}

// The types of an element.
const (
	ElementText    = "text"
	ElementBarcode = "barcode" // a linear code
	ElementMatrix  = "matrix"  // a two-dimensional code
	ElementImage   = "image"
	ElementLine    = "line"
	ElementRect    = "rect"
)

// Element is one thing on the label. X, Y, Width and Height are its box before it is turned; Rotation turns it clockwise about the centre
// of that box. What must lie on the label is the turned box: a long text that runs up the left edge begins left of the label before it is
// turned, and its X is negative. A text or a code shows either Text, which is fixed, or the value of Field.
type Element struct {
	ID       string     `json:"id"`
	Type     string     `json:"type"`
	X        MM         `json:"x"`
	Y        MM         `json:"y"`
	Width    MM         `json:"width"`
	Height   MM         `json:"height"`
	Rotation int        `json:"rotation,omitempty"`
	When     *Condition `json:"when,omitempty"`

	Text  string `json:"text,omitempty"`
	Field string `json:"field,omitempty"`

	// Of a text.
	FontSize int    `json:"font_size,omitempty"` // points
	Bold     bool   `json:"bold,omitempty"`
	Align    string `json:"align,omitempty"` // also of a barcode
	// Of a code. Symbology is a name of PHI's capability list; there is no second list here.
	Symbology     string `json:"symbology,omitempty"`
	HumanReadable bool   `json:"human_readable,omitempty"` // of a barcode: its content is printed below the bars
	ECC           string `json:"ecc,omitempty"`            // of a QR code
	// Of a rectangle: the thickness of its outline.
	Border MM                     `json:"border,omitempty"`
	Image  *doctemplates.ImageRef `json:"image,omitempty"`
}

// The operators of a condition.
const (
	OpEqual          = "eq"
	OpNotEqual       = "ne"
	OpGreater        = "gt"
	OpGreaterOrEqual = "gte"
	OpLess           = "lt"
	OpLessOrEqual    = "lte"
	OpEmpty          = "empty"
	OpNotEmpty       = "not_empty"
)

// Condition prints its element only when it holds for the values of the print.
type Condition struct {
	Field    string `json:"field"`
	Operator string `json:"operator"`
	Value    string `json:"value,omitempty"`
}

// operators says what each type can be compared by. What is missing would be answered wrongly by PHI and without a word: it compares
// 12.5 and 12.50 as texts, so decimals have no equality, and it reads a date as no number, so that "after" would never be true.
var operators = map[string][]string{
	TypeText:    {OpEqual, OpNotEqual, OpEmpty, OpNotEmpty},
	TypeInteger: {OpEqual, OpNotEqual, OpGreater, OpGreaterOrEqual, OpLess, OpLessOrEqual, OpEmpty, OpNotEmpty},
	TypeDecimal: {OpGreater, OpGreaterOrEqual, OpLess, OpLessOrEqual, OpEmpty, OpNotEmpty},
	TypeDate:    {OpEqual, OpNotEqual, OpEmpty, OpNotEmpty},
}

var (
	fieldNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,39}$`)
	elementIDPattern = regexp.MustCompile(`^e([1-9][0-9]{0,3})$`)
	symbologyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
)

// Decode reads a template in its closed form (no unknown key, no duplicate, no null) and validates it.
func Decode(data []byte) (Template, error) {
	if len(data) > MaxBytes {
		return Template{}, r.ErrBudget
	}
	var t Template
	if e := r.DecodeStrict(bytes.NewReader(data), &t); e != nil {
		return Template{}, e
	}
	if e := Validate(t); e != nil {
		return Template{}, e
	}
	return t, nil
}

// Canonical is the template as it is stored and compared: the same template is always the same bytes.
func Canonical(t Template) ([]byte, error) {
	if e := Validate(t); e != nil {
		return nil, e
	}
	if t.Fields == nil {
		t.Fields = []Field{}
	}
	return marshal(t)
}

// marshal writes JSON without the escapes that are only of use inside HTML.
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if e := enc.Encode(v); e != nil {
		return nil, e
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// Validate holds a template to its own shape: everything that can be said without PHI. A refusal wraps ErrInvalid and names the element or
// the field (DetailOf).
func Validate(t Template) error {
	if t.Schema != Schema || t.Kind != Kind || t.Width < minSide || t.Width > maxSide || t.Height < minSide || t.Height > maxSide || t.DPI < 1 {
		return r.ErrInvalid
	}
	if t.Name != "" && !oneLine(t.Name, doctemplates.MaxNameRunes) {
		return r.ErrInvalid
	}
	if len(t.Fields) > MaxFields || len(t.Elements) > MaxElements {
		return r.ErrBudget
	}
	if len(t.Elements) == 0 {
		return r.ErrInvalid
	}
	fields := map[string]Field{}
	for _, f := range t.Fields {
		if e := validateField(f); e != nil {
			return e
		}
		// Names that differ only in case would be told apart by PHI and by nobody who types them.
		key := strings.ToLower(f.Name)
		if _, taken := fields[key]; taken {
			return refuse(Detail{Reason: ReasonDuplicate, Field: f.Name})
		}
		fields[key] = f
	}
	byName := func(name string) (Field, bool) {
		f, ok := fields[strings.ToLower(name)]
		return f, ok && f.Name == name
	}
	ids := map[string]bool{}
	for _, el := range t.Elements {
		if !elementIDPattern.MatchString(el.ID) {
			return refuse(Detail{Reason: ReasonShape})
		}
		if ids[el.ID] {
			return refuse(Detail{Reason: ReasonDuplicate, Element: el.ID})
		}
		ids[el.ID] = true
		if e := validateElement(t, el, byName); e != nil {
			return e
		}
	}
	if b, e := marshal(t); e != nil || len(b) > MaxBytes {
		return r.ErrBudget
	}
	return nil
}

func validateField(f Field) error {
	if !fieldNamePattern.MatchString(f.Name) {
		return refuse(Detail{Reason: ReasonFieldName})
	}
	bad := func(reason string) error { return refuse(Detail{Reason: reason, Field: f.Name}) }
	if !oneLine(f.Label, MaxLabelRunes) {
		return bad(ReasonShape)
	}
	switch f.Type {
	case TypeText:
		if f.MaxLength < 1 || f.MaxLength > MaxTextLength {
			return bad(ReasonLength)
		}
	case TypeInteger, TypeDecimal:
		if f.MaxLength < 1 || f.MaxLength > MaxNumberLength {
			return bad(ReasonLength)
		}
	case TypeDate:
		if f.MaxLength != 0 {
			return bad(ReasonLength)
		}
	default:
		return bad(ReasonShape)
	}
	if !f.accepts(f.Sample) {
		return bad(ReasonSample)
	}
	return nil
}

func validateElement(t Template, el Element, field func(string) (Field, bool)) error {
	bad := func(reason string) error { return refuse(Detail{Reason: reason, Element: el.ID}) }

	// What an element of its type has no use for must be absent, so that a template never carries a setting that does nothing.
	rest := el
	rest.ID, rest.Type, rest.X, rest.Y, rest.Width, rest.Height, rest.When = "", "", 0, 0, 0, 0, nil
	switch el.Type {
	case ElementText:
		rest.Rotation, rest.Text, rest.Field, rest.FontSize, rest.Bold, rest.Align = 0, "", "", 0, false, ""
	case ElementBarcode:
		rest.Rotation, rest.Text, rest.Field, rest.Align, rest.Symbology, rest.HumanReadable = 0, "", "", "", "", false
	case ElementMatrix:
		rest.Rotation, rest.Text, rest.Field, rest.Symbology, rest.ECC = 0, "", "", "", ""
	case ElementImage:
		rest.Rotation, rest.Image = 0, nil
	case ElementRect:
		rest.Border = 0
	case ElementLine:
	default:
		return bad(ReasonShape)
	}
	if rest != (Element{}) {
		return bad(ReasonShape)
	}

	if el.Width < 1 || el.Height < 1 {
		return bad(ReasonShape)
	}
	switch el.Rotation {
	case 0, 90, 180, 270:
	default:
		return bad(ReasonRotation)
	}
	if !inside(t, el) {
		return bad(ReasonOutside)
	}

	switch el.Type {
	case ElementText, ElementBarcode, ElementMatrix:
		if (el.Text == "") == (el.Field == "") {
			return bad(ReasonContent)
		}
		if el.Field != "" {
			if _, ok := field(el.Field); !ok {
				return refuse(Detail{Reason: ReasonUnknownField, Element: el.ID, Field: el.Field})
			}
		} else if e := validateFixed(el); e != nil {
			return e
		}
	}
	switch el.Type {
	case ElementText:
		if el.FontSize < 4 || el.FontSize > MaxFontSize || !validAlign(el.Align) {
			return bad(ReasonShape)
		}
		if !textFits(el) {
			return bad(ReasonDoesNotFit)
		}
	case ElementBarcode, ElementMatrix:
		if !symbologyPattern.MatchString(el.Symbology) || !validAlign(el.Align) {
			return bad(ReasonShape)
		}
		if el.ECC != "" && (el.Symbology != "qrcode" || !slices.Contains([]string{"L", "M", "Q", "H"}, el.ECC)) {
			return bad(ReasonShape)
		}
	case ElementImage:
		if el.Image == nil {
			return bad(ReasonContent)
		}
	case ElementRect:
		if el.Border < 1 || 2*el.Border > min(el.Width, el.Height) {
			return bad(ReasonShape)
		}
	}
	return validateCondition(el, field)
}

func validateFixed(el Element) error {
	bad := func(reason string) error { return refuse(Detail{Reason: reason, Element: el.ID}) }
	if !utf8.ValidString(el.Text) || utf8.RuneCountInString(el.Text) > MaxTextLength || strings.TrimSpace(el.Text) == "" {
		return bad(ReasonContent)
	}
	for _, c := range el.Text {
		// A fixed text may have several lines. PHI drops any other control character without a word.
		if (c < 0x20 || c == 0x7F) && (c != '\n' || el.Type != ElementText) {
			return bad(ReasonContent)
		}
	}
	// PHI has no placeholders: this would be printed as it stands.
	if strings.Contains(el.Text, "{{") {
		return bad(ReasonPlaceholder)
	}
	return nil
}

func validateCondition(el Element, field func(string) (Field, bool)) error {
	if el.When == nil {
		return nil
	}
	bad := func(reason string) error {
		return refuse(Detail{Reason: reason, Element: el.ID, Field: el.When.Field})
	}
	f, ok := field(el.When.Field)
	if !ok {
		return bad(ReasonUnknownField)
	}
	if !slices.Contains(operators[f.Type], el.When.Operator) {
		return bad(ReasonCondition)
	}
	if el.When.Operator == OpEmpty || el.When.Operator == OpNotEmpty {
		// A required field is never empty: the element would always print, or never.
		if f.Required || el.When.Value != "" {
			return bad(ReasonCondition)
		}
		return nil
	}
	// A value the field can never have would decide the condition once and for all.
	if el.When.Value == "" || !f.accepts(el.When.Value) {
		return bad(ReasonCondition)
	}
	return nil
}

// inside says whether the turned box lies on the label. Everything is doubled, because the centre of a box may lie on half a tenth.
func inside(t Template, el Element) bool {
	w, h := el.Width, el.Height
	if el.Rotation == 90 || el.Rotation == 270 {
		w, h = h, w
	}
	left, top := 2*el.X+el.Width-w, 2*el.Y+el.Height-h
	return left >= 0 && top >= 0 && left+2*w <= 2*t.Width && top+2*h <= 2*t.Height
}

// textFits says whether the lines of a text are as tall as its box at most. PHI sets lines 1.2 text heights apart and does not wrap or cut:
// what is too tall runs into its neighbour. How wide a text is depends on the value and on the printer's own font, and is what the preview
// is for.
func textFits(el Element) bool {
	lines := 1 + strings.Count(el.Text, "\n")
	// height/10 mm >= size × (1 + 1.2 (lines−1)) × 25.4/72 mm, in whole numbers.
	return int(el.Height)*720 >= el.FontSize*(10+12*(lines-1))*254
}

func validAlign(a string) bool { return a == "" || a == "left" || a == "center" || a == "right" }

func oneLine(s string, maxRunes int) bool {
	return s != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= maxRunes && strings.TrimSpace(s) == s &&
		!strings.ContainsFunc(s, func(c rune) bool { return c < 0x20 || (c >= 0x7F && c < 0xA0) || c == 0x2028 || c == 0x2029 })
}

// points is a length in points (1/72 inch), as PHI takes the outline of a rectangle, to four decimals.
func (m MM) points() json.Number {
	return json.Number(strconv.FormatFloat(math.Round(float64(m)*72/254*10000)/10000, 'f', -1, 64))
}
