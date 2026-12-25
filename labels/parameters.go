package labels

import (
	"bytes"
	"encoding/json"
	"regexp"
	"time"
	"unicode/utf8"
)

// The pattern of each type, for a required value and for one that may be empty. PHI enforces them on every print, and accepts uses the very
// same ones for a sample and for the value of a condition, so that what the designer sees accepted is what the floor can send. They are
// written in what ECMA-262 (JSON Schema) and Go have in common.
//
// A number is a text of digits, as everywhere on this platform: PHI prints a value as it was written, and a business system that writes the
// number 12 as 12.0 would otherwise get a label that says 12.0 and a bar code that scans perfectly.
//
// A text has no control characters: PHI drops them from a text without a word.
var patterns = map[string]struct{ required, optional string }{
	TypeText:    {`^[^\x00-\x1f\x7f]*[^\x00-\x20\x7f][^\x00-\x1f\x7f]*$`, `^[^\x00-\x1f\x7f]*$`},
	TypeInteger: {`^(0|-?[1-9][0-9]*)$`, `^(|0|-?[1-9][0-9]*)$`},
	TypeDecimal: {`^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`, `^(|-?(0|[1-9][0-9]*)(\.[0-9]+)?)$`},
	TypeDate:    {`^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])$`, `^(|[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01]))$`},
}

var compiled = func() map[string]*regexp.Regexp {
	out := map[string]*regexp.Regexp{}
	for _, p := range patterns {
		out[p.required], out[p.optional] = regexp.MustCompile(p.required), regexp.MustCompile(p.optional)
	}
	return out
}()

func (f Field) pattern() string {
	if f.Required {
		return patterns[f.Type].required
	}
	return patterns[f.Type].optional
}

// accepts says whether PHI would take v as the value of the field.
func (f Field) accepts(v string) bool {
	if f.Type == TypeDate && v != "" {
		if _, e := time.Parse(time.DateOnly, v); e != nil {
			return false // 30 February has the form of a date
		}
	}
	return utf8.ValidString(v) && (f.MaxLength == 0 || utf8.RuneCountInString(v) <= f.MaxLength) && compiled[f.pattern()].MatchString(v)
}

// property is the JSON Schema of one field.
type property struct {
	Title     string `json:"title"`
	Type      string `json:"type"`
	Format    string `json:"format,omitempty"`
	MaxLength int    `json:"maxLength,omitempty"`
	Pattern   string `json:"pattern"`
	AnyOf     []any  `json:"anyOf,omitempty"`
}

// emptyOrDate is the calendar check of an optional date. PHI enforces the format, and an empty text is no date: with the format alone, a
// business system could send an empty value for every optional field except the dates.
var emptyOrDate = []any{
	struct {
		MaxLength int `json:"maxLength"`
	}{0},
	struct {
		Format string `json:"format"`
	}{"date"},
}

// properties writes the fields in their declared order, which a map would lose.
type properties []Field

func (p properties) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, f := range p {
		if i > 0 {
			b.WriteByte(',')
		}
		v := property{Title: f.Label, Type: "string", MaxLength: f.MaxLength, Pattern: f.pattern()}
		switch {
		case f.Type == TypeDate && f.Required:
			v.Format = "date"
		case f.Type == TypeDate:
			v.AnyOf = emptyOrDate
		}
		body, e := marshal(v)
		if e != nil {
			return nil, e
		}
		b.WriteString(`"` + f.Name + `":`)
		b.Write(body)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// parameterSchema is what PHI holds every print to (JSON Schema 2020-12). It comes from the declared fields and from nothing else.
//
// A value nobody declared is refused: a business system that writes batchno for batch_no would otherwise get labels without a batch number,
// and nobody would hear of it.
func parameterSchema(fields []Field) (json.RawMessage, error) {
	required := []string{}
	for _, f := range fields {
		if f.Required {
			required = append(required, f.Name)
		}
	}
	return marshal(struct {
		Type                 string     `json:"type"`
		AdditionalProperties bool       `json:"additionalProperties"`
		Required             []string   `json:"required"`
		Properties           properties `json:"properties"`
	}{"object", false, required, fields})
}

// SampleParameters are the values the preview is drawn with: the sample of every field that has one.
func (t Template) SampleParameters() map[string]string {
	out := map[string]string{}
	for _, f := range t.Fields {
		if f.Sample != "" {
			out[f.Name] = f.Sample
		}
	}
	return out
}
