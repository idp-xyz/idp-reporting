package labels_test

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"idp.local/reporting/labels"
	r "idp.local/reporting/reporting"
)

func read(t *testing.T, name string) []byte {
	t.Helper()
	b, e := os.ReadFile("testdata/" + name)
	if e != nil {
		t.Fatal(e)
	}
	return b
}

func decode(t *testing.T, name string) labels.Template {
	t.Helper()
	l, e := labels.Decode(read(t, name))
	if e != nil {
		t.Fatalf("%s: %v", name, e)
	}
	return l
}

// small is a template of one field of each type and one text, for the cases to change.
const small = `{"schema_version":"1.0","kind":"label","width":50,"height":30,"dpi":203,
"fields":[{"name":"sku","label":"SKU","type":"text","required":true,"max_length":10,"sample":"A1"},
{"name":"note","label":"Note","type":"text","max_length":10},
{"name":"qty","label":"Quantity","type":"integer","required":true,"max_length":4,"sample":"12"},
{"name":"kg","label":"Weight","type":"decimal","max_length":6},
{"name":"day","label":"Day","type":"date"}],
"elements":[{"id":"e1","type":"text","x":1,"y":1,"width":20,"height":5,"field":"sku","font_size":10}]}`

func TestCanonicalIsTheSameBytesAndReadsBack(t *testing.T) {
	for _, name := range []string{"carton.json", "shelf.json"} {
		first, e := labels.Canonical(decode(t, name))
		if e != nil {
			t.Fatal(e)
		}
		again, e := labels.Decode(first)
		if e != nil {
			t.Fatalf("%s: the canonical form does not read back: %v", name, e)
		}
		second, _ := labels.Canonical(again)
		if string(first) != string(second) {
			t.Fatalf("%s: %s\n%s", name, first, second)
		}
	}
	// A setting written with the value it has when it is absent is the same template.
	plain, _ := labels.Decode([]byte(small))
	zeroed, e := labels.Decode([]byte(strings.Replace(small, `"font_size":10`, `"font_size":10,"rotation":0,"bold":false,"align":""`, 1)))
	if e != nil {
		t.Fatal(e)
	}
	a, _ := labels.Canonical(plain)
	b, _ := labels.Canonical(zeroed)
	if string(a) != string(b) {
		t.Fatalf("%s\n%s", a, b)
	}
}

func TestLengthsAreExactTenths(t *testing.T) {
	for in, want := range map[string]string{"0": "0", "12": "12", "12.5": "12.5", "12.0": "12", "0.1": "0.1", "1000": "1000", "-12.5": "-12.5", "-0.5": "-0.5", "-12": "-12", "-0": "0"} {
		var m labels.MM
		if e := json.Unmarshal([]byte(in), &m); e != nil {
			t.Fatalf("%s: %v", in, e)
		}
		if out, _ := json.Marshal(m); string(out) != want {
			t.Fatalf("%s became %s", in, out)
		}
	}
	for _, in := range []string{"12.55", "0.30000000000000004", "--1", "-", "1e1", "01", `"12"`, "true", "123456"} {
		var m labels.MM
		if e := json.Unmarshal([]byte(in), &m); e == nil {
			t.Fatalf("%s was read as %s", in, m)
		}
	}
}

// A text that runs up the left edge, or along the top, begins beside the label before it is turned.
func TestATurnedBoxMayBeginBesideTheLabel(t *testing.T) {
	const element = `{"id":"e1","type":"text","x":1,"y":1,"width":20,"height":5,"field":"sku","font_size":10}`
	for _, place := range []string{`"x":-7.5,"y":12.5,"width":20,"height":5,"rotation":90`, `"x":-7.5,"y":12.5,"width":20,"height":5,"rotation":270`, `"x":7.5,"y":-7.5,"width":5,"height":20,"rotation":90`} {
		in := strings.Replace(small, element, `{"id":"e1","type":"text",`+place+`,"field":"sku","font_size":10}`, 1)
		v, e := labels.Decode([]byte(in))
		if e != nil {
			t.Errorf("%s: %v", place, e)
			continue
		}
		if b, e := labels.Canonical(v); e != nil || !strings.Contains(string(b), place) {
			t.Errorf("%s became %s %v", place, b, e)
		}
	}
}

// Each case changes small in one place. The detail names the place and never a value.
func TestWhatIsRefusedAndWhere(t *testing.T) {
	const element = `{"id":"e1","type":"text","x":1,"y":1,"width":20,"height":5,"field":"sku","font_size":10}`
	with := func(el string) [2]string { return [2]string{element, el} }
	for name, c := range map[string]struct {
		change [2]string
		want   labels.Detail
	}{
		"a field named like an expression": {[2]string{`"name":"note"`, `"name":"note.text"`}, labels.Detail{Reason: "FIELD_NAME"}},
		"two fields that differ in case":   {[2]string{`"name":"note"`, `"name":"SKU"`}, labels.Detail{Reason: "DUPLICATE", Field: "SKU"}},
		"a text without a bound":           {[2]string{`"max_length":10,"sample":"A1"`, `"sample":"A1"`}, labels.Detail{Reason: "LENGTH", Field: "sku"}},
		"a number too long to compare":     {[2]string{`"max_length":4`, `"max_length":16`}, labels.Detail{Reason: "LENGTH", Field: "qty"}},
		"a date with a bound":              {[2]string{`"type":"date"`, `"type":"date","max_length":10`}, labels.Detail{Reason: "LENGTH", Field: "day"}},
		"a required field without sample":  {[2]string{`,"sample":"A1"`, ``}, labels.Detail{Reason: "SAMPLE", Field: "sku"}},
		"a sample longer than its field":   {[2]string{`"sample":"A1"`, `"sample":"ABCDEFGHIJK"`}, labels.Detail{Reason: "SAMPLE", Field: "sku"}},
		"a sample of another type":         {[2]string{`"sample":"12"`, `"sample":"12.0"`}, labels.Detail{Reason: "SAMPLE", Field: "qty"}},
		"a day no month has":               {[2]string{`"type":"date"`, `"type":"date","sample":"2027-02-30"`}, labels.Detail{Reason: "SAMPLE", Field: "day"}},
		"an unknown type":                  {[2]string{`"type":"date"`, `"type":"time"`}, labels.Detail{Reason: "SHAPE", Field: "day"}},

		"off the right edge":                {with(`{"id":"e1","type":"line","x":31,"y":1,"width":19.1,"height":1}`), labels.Detail{Reason: "OUTSIDE", Element: "e1"}},
		"off the edge only once turned":     {with(`{"id":"e1","type":"text","x":1,"y":11,"width":30,"height":10,"rotation":90,"field":"sku","font_size":10}`), labels.Detail{Reason: "OUTSIDE", Element: "e1"}},
		"left of the label":                 {with(`{"id":"e1","type":"text","x":-0.1,"y":1,"width":20,"height":5,"field":"sku","font_size":10}`), labels.Detail{Reason: "OUTSIDE", Element: "e1"}},
		"left of the label once turned":     {with(`{"id":"e1","type":"text","x":-7.6,"y":12,"width":20,"height":5,"rotation":90,"field":"sku","font_size":10}`), labels.Detail{Reason: "OUTSIDE", Element: "e1"}},
		"a box of less than nothing":        {with(`{"id":"e1","type":"line","x":5,"y":1,"width":-4,"height":1}`), labels.Detail{Reason: "SHAPE", Element: "e1"}},
		"between quarter turns":             {with(`{"id":"e1","type":"text","x":1,"y":1,"width":20,"height":5,"rotation":45,"field":"sku","font_size":10}`), labels.Detail{Reason: "ROTATION", Element: "e1"}},
		"a turned line":                     {with(`{"id":"e1","type":"line","x":1,"y":1,"width":5,"height":5,"rotation":90}`), labels.Detail{Reason: "SHAPE", Element: "e1"}},
		"a text taller than its box":        {with(`{"id":"e1","type":"text","x":1,"y":1,"width":20,"height":3.5,"field":"sku","font_size":10}`), labels.Detail{Reason: "DOES_NOT_FIT", Element: "e1"}},
		"two lines in the box of one":       {with(`{"id":"e1","type":"text","x":1,"y":1,"width":20,"height":5,"text":"a\nb","font_size":10}`), labels.Detail{Reason: "DOES_NOT_FIT", Element: "e1"}},
		"both a text and a field":           {with(`{"id":"e1","type":"text","x":1,"y":1,"width":20,"height":5,"text":"a","field":"sku","font_size":10}`), labels.Detail{Reason: "CONTENT", Element: "e1"}},
		"neither":                           {with(`{"id":"e1","type":"text","x":1,"y":1,"width":20,"height":5,"font_size":10}`), labels.Detail{Reason: "CONTENT", Element: "e1"}},
		"a tab, which PHI would drop":       {with(`{"id":"e1","type":"text","x":1,"y":1,"width":20,"height":5,"text":"a\tb","font_size":10}`), labels.Detail{Reason: "CONTENT", Element: "e1"}},
		"a line break in a bar code":        {with(`{"id":"e1","type":"barcode","x":1,"y":1,"width":20,"height":5,"text":"a\nb","symbology":"code128"}`), labels.Detail{Reason: "CONTENT", Element: "e1"}},
		"a placeholder":                     {with(`{"id":"e1","type":"text","x":1,"y":1,"width":20,"height":5,"text":"{{sku}}","font_size":10}`), labels.Detail{Reason: "PLACEHOLDER", Element: "e1"}},
		"a field nobody declared":           {with(`{"id":"e1","type":"text","x":1,"y":1,"width":20,"height":5,"field":"Sku","font_size":10}`), labels.Detail{Reason: "UNKNOWN_FIELD", Element: "e1", Field: "Sku"}},
		"error correction of a Data Matrix": {with(`{"id":"e1","type":"matrix","x":1,"y":1,"width":20,"height":20,"field":"sku","symbology":"datamatrix","ecc":"M"}`), labels.Detail{Reason: "SHAPE", Element: "e1"}},
		"an outline that fills its box":     {with(`{"id":"e1","type":"rect","x":1,"y":1,"width":20,"height":2,"border":1.1}`), labels.Detail{Reason: "SHAPE", Element: "e1"}},
		"an image that is none":             {with(`{"id":"e1","type":"image","x":1,"y":1,"width":20,"height":20}`), labels.Detail{Reason: "CONTENT", Element: "e1"}},
		"the same id twice":                 {with(element + "," + element), labels.Detail{Reason: "DUPLICATE", Element: "e1"}},
	} {
		in := strings.Replace(small, c.change[0], c.change[1], 1)
		if in == small {
			t.Fatalf("%s: the case changes nothing", name)
		}
		_, e := labels.Decode([]byte(in))
		got, ok := labels.DetailOf(e)
		if !errors.Is(e, r.ErrInvalid) || !ok || got != c.want {
			t.Errorf("%s: %v (%+v)", name, e, got)
		}
	}
}

// PHI would answer each of these without a word, and wrongly: it compares 12.5 and 12.50 as texts and reads a date as no number.
func TestAConditionThatCouldNeverBeRightIsRefused(t *testing.T) {
	for when, ok := range map[string]bool{
		`{"field":"sku","operator":"eq","value":"A1"}`:          true,
		`{"field":"note","operator":"not_empty"}`:               true,
		`{"field":"qty","operator":"gte","value":"10"}`:         true,
		`{"field":"kg","operator":"gt","value":"12.5"}`:         true,
		`{"field":"day","operator":"ne","value":"2027-01-31"}`:  true,
		`{"field":"kg","operator":"eq","value":"12.5"}`:         false,
		`{"field":"day","operator":"gt","value":"2027-01-31"}`:  false,
		`{"field":"sku","operator":"gt","value":"5"}`:           false,
		`{"field":"sku","operator":"in","value":"A,B"}`:         false,
		`{"field":"sku","operator":"empty"}`:                    false, // required: it never is
		`{"field":"note","operator":"empty","value":"x"}`:       false,
		`{"field":"note","operator":"eq"}`:                      false,
		`{"field":"qty","operator":"eq","value":"012"}`:         false,
		`{"field":"qty","operator":"lt","value":"12345"}`:       false, // longer than the field
		`{"field":"sku","operator":"eq","value":"ABCDEFGHIJK"}`: false,
	} {
		in := strings.Replace(small, `"font_size":10`, `"font_size":10,"when":`+when, 1)
		_, e := labels.Decode([]byte(in))
		if d, _ := labels.DetailOf(e); ok != (e == nil) || !ok && d.Reason != "CONDITION" {
			t.Errorf("%s: %v", when, e)
		}
	}
}

func TestTheClosedForm(t *testing.T) {
	for name, change := range map[string][2]string{
		"an unknown key":        {`"dpi":203`, `"dpi":203,"dataset":"x"`},
		"a document's kind":     {`"kind":"label"`, `"kind":"document"`},
		"another schema":        {`"schema_version":"1.0"`, `"schema_version":"2.0"`},
		"a null":                {`"font_size":10`, `"font_size":10,"when":null`},
		"a hundredth of a mm":   {`"width":50`, `"width":50.05`},
		"smaller than a label":  {`"width":50`, `"width":4.9`},
		"larger than any label": {`"width":50`, `"width":1000.1`},
		"a name of two lines":   {`"kind":"label"`, `"kind":"label","name":"a\nb"`},
	} {
		if _, e := labels.Decode([]byte(strings.Replace(small, change[0], change[1], 1))); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("%s: %v", name, e)
		}
	}
	many := strings.Repeat(`{"id":"e1","type":"line","x":1,"y":1,"width":5,"height":1},`, labels.MaxElements+1)
	if _, e := labels.Decode([]byte(strings.Replace(small, `"elements":[`, `"elements":[`+many, 1))); !errors.Is(e, r.ErrBudget) {
		t.Errorf("more elements than allowed: %v", e)
	}
}
