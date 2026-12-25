package labels_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"idp.local/reporting/doctemplates"
	"idp.local/reporting/labels"
	r "idp.local/reporting/reporting"
)

// update writes the publications of testdata anew. scripts/check_labels_phi.py holds them to a running PHI Control; run it after an update.
var update = flag.Bool("update", false, "rewrite testdata/*.publication.json")

// phi is an answer of PHI cut down to what the cases need. "plessey" stands for a code that only one kind of printer has.
const phi = `{"source_format":"phi-node-ir","compiler_version":"phi-node-ir/v1","unit":"0.01mm","dpi":[203,300,600],"rotations":[0,90,180,270],
"output_formats":["zpl","tspl"],"min_module_mm":0.16,"max_image_bytes":2097152,
"node_types":[{"type":"text","output_formats":["zpl","tspl"]},{"type":"barcode","output_formats":["zpl","tspl"]},{"type":"qr","output_formats":["zpl","tspl"]},
{"type":"image","output_formats":["zpl","tspl"]},{"type":"line","output_formats":["zpl","tspl"]},{"type":"rect","output_formats":["zpl","tspl"]},{"type":"group","output_formats":["zpl","tspl"]}],
"symbologies":[{"id":"code128","aliases":["code_128"],"kind":"linear","data":"printable ASCII","quiet_zone_modules":10,"output_formats":["zpl","tspl"]},
{"id":"gs1-128","kind":"linear","output_formats":["zpl","tspl"]},{"id":"code39","kind":"linear","output_formats":["zpl","tspl"]},
{"id":"ean13","kind":"linear","output_formats":["zpl","tspl"]},{"id":"plessey","kind":"linear","output_formats":["zpl"]},
{"id":"qrcode","kind":"matrix","output_formats":["zpl","tspl"]},{"id":"datamatrix","kind":"matrix","output_formats":["zpl","tspl"]}]}`

func capabilities(t *testing.T, change ...string) labels.Capabilities {
	t.Helper()
	c, e := labels.DecodeCapabilities([]byte(strings.NewReplacer(change...).Replace(phi)))
	if e != nil {
		t.Fatal(e)
	}
	return c
}

func mark(doctemplates.ImageRef) ([]byte, error) { return os.ReadFile("testdata/mark.png") }

func small1(t *testing.T, change ...string) labels.Template {
	t.Helper()
	l, e := labels.Decode([]byte(strings.NewReplacer(change...).Replace(small)))
	if e != nil {
		t.Fatal(e)
	}
	return l
}

// The whole of what PHI is sent, for a carton label with every element there is and a shelf label at another resolution.
func TestPublicationsOfTheSamples(t *testing.T) {
	type publication struct {
		Source          string            `json:"source"`
		Checksum        string            `json:"source_checksum"`
		CompilerVersion string            `json:"compiler_version"`
		Schema          json.RawMessage   `json:"schema_json"`
		Parameters      map[string]string `json:"parameters"`
	}
	for _, name := range []string{"carton", "shelf"} {
		l := decode(t, name+".json")
		p, e := labels.Convert(l, capabilities(t), mark)
		if e != nil {
			t.Fatalf("%s: %v", name, e)
		}
		sum := sha256.Sum256([]byte(p.Source))
		if p.Checksum != "sha256:"+hex.EncodeToString(sum[:]) {
			t.Fatalf("%s: the checksum is not of the source", name)
		}
		var got bytes.Buffer
		enc := json.NewEncoder(&got)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if e := enc.Encode(publication{p.Source, p.Checksum, p.CompilerVersion, p.Schema, l.SampleParameters()}); e != nil {
			t.Fatal(e)
		}
		file := "testdata/" + name + ".publication.json"
		if *update {
			if e := os.WriteFile(file, got.Bytes(), 0o644); e != nil {
				t.Fatal(e)
			}
		}
		if want := read(t, name+".publication.json"); !bytes.Equal(got.Bytes(), want) {
			t.Fatalf("%s is no longer what PHI was sent:\n%s", name, got.Bytes())
		}
	}
}

// Written out by hand: the unit of PHI is a hundredth of a millimetre, a bound element carries no sample, and the order of the keys is fixed
// because the checksum covers them.
func TestAnElementBecomesANode(t *testing.T) {
	const element = `{"id":"e1","type":"text","x":1,"y":1,"width":20,"height":5,"field":"sku","font_size":10}`
	for in, want := range map[string]string{
		element: `{"id":"e1","type":"text","x":100,"y":100,"w":2000,"h":500,"style":{"fontSize":10},"binding":{"path":"sku","required":true}}`,
		`{"id":"e1","type":"text","x":1.5,"y":1,"width":20,"height":5,"text":"<A&B>","font_size":10,"bold":true,"align":"center"}`: `{"id":"e1","type":"text","x":150,"y":100,"w":2000,"h":500,"content":"<A&B>","style":{"fontSize":10,"fontWeight":"bold","textAlign":"center"}}`,
		`{"id":"e1","type":"rect","x":0,"y":0,"width":50,"height":30,"border":0.3}`:                                                `{"id":"e1","type":"rect","x":0,"y":0,"w":5000,"h":3000,"style":{"borderWidth":0.8504}}`,
		`{"id":"e1","type":"barcode","x":1,"y":1,"width":40,"height":8,"field":"sku","symbology":"code128"}`:                       `{"id":"e1","type":"barcode","x":100,"y":100,"w":4000,"h":800,"style":{"symbology":"code128","include_text":false},"binding":{"path":"sku","required":true}}`,
		// An optional value: a text of nothing is nothing, a bar code of nothing would have PHI refuse the whole print.
		`{"id":"e1","type":"text","x":1,"y":1,"width":20,"height":5,"field":"note","font_size":10}`:                                                                       `{"id":"e1","type":"text","x":100,"y":100,"w":2000,"h":500,"style":{"fontSize":10},"binding":{"path":"note"}}`,
		`{"id":"e1","type":"barcode","x":1,"y":1,"width":40,"height":8,"field":"note","symbology":"code128"}`:                                                             `{"id":"e1","type":"barcode","x":100,"y":100,"w":4000,"h":800,"style":{"symbology":"code128","include_text":false},"binding":{"path":"note"},"visibility_condition":{"field":"note","operator":"not_empty"}}`,
		`{"id":"e1","type":"matrix","x":1,"y":1,"width":20,"height":20,"field":"note","symbology":"qrcode","when":{"field":"note","operator":"not_empty"}}`:               `{"id":"e1","type":"qr","x":100,"y":100,"w":2000,"h":2000,"style":{"symbology":"qrcode"},"binding":{"path":"note"},"visibility_condition":{"field":"note","operator":"not_empty"}}`,
		`{"id":"e1","type":"matrix","x":1,"y":1,"width":20,"height":20,"field":"note","symbology":"qrcode","ecc":"H","when":{"field":"qty","operator":"gt","value":"1"}}`: `{"id":"e1-present","type":"group","x":0,"y":0,"w":5000,"h":3000,"visibility_condition":{"field":"note","operator":"not_empty"},"children":[{"id":"e1","type":"qr","x":100,"y":100,"w":2000,"h":2000,"style":{"symbology":"qrcode","ecc_level":"H"},"binding":{"path":"note"},"visibility_condition":{"field":"qty","operator":"gt","value":"1"}}]}`,
	} {
		p, e := labels.Convert(small1(t, element, in), capabilities(t), nil)
		if e != nil {
			t.Errorf("%s: %v", in, e)
			continue
		}
		if want := `{"root_nodes":[` + want + `],"width":5000,"height":3000,"dpi":203}`; p.Source != want {
			t.Errorf("%s became\n%s\nand not\n%s", in, p.Source, want)
		}
	}
}

func TestWhatPhiDoesNotPrintIsRefused(t *testing.T) {
	const element = `{"id":"e1","type":"text","x":1,"y":1,"width":20,"height":5,"field":"sku","font_size":10}`
	barcode := func(symbology string) string {
		return `{"id":"e1","type":"barcode","x":1,"y":1,"width":40,"height":8,"field":"sku","symbology":"` + symbology + `"}`
	}
	turned := `{"id":"e1","type":"text","x":1,"y":1,"width":20,"height":5,"rotation":180,"field":"sku","font_size":10}`
	grouped := `{"id":"e1","type":"barcode","x":1,"y":1,"width":40,"height":8,"field":"note","symbology":"code128","when":{"field":"qty","operator":"gt","value":"1"}}`
	both := `"output_formats":["zpl","tspl"]}`
	for name, c := range map[string]struct {
		template, phi []string
		element       string
	}{
		"a resolution":                        {[]string{`"dpi":203`, `"dpi":250`}, nil, ""},
		"a symbology nobody has":              {[]string{element, barcode("pdf417")}, nil, "e1"},
		"a symbology one kind of printer has": {[]string{element, barcode("plessey")}, nil, "e1"},
		"another name of a symbology":         {[]string{element, barcode("ean128")}, []string{`{"id":"gs1-128",`, `{"id":"gs1-128","aliases":["ean128"],`}, "e1"},
		"a matrix code as a bar code":         {[]string{element, barcode("qrcode")}, nil, "e1"},
		"an element one kind of printer has":  {nil, []string{`{"type":"text",` + both, `{"type":"text","output_formats":["zpl"]}`}, "e1"},
		"a rotation":                          {[]string{element, turned}, []string{`"rotations":[0,90,180,270]`, `"rotations":[0,90]`}, "e1"},
		"a condition within a condition":      {[]string{element, grouped}, []string{`{"type":"group",` + both, `{"type":"table",` + both}, "e1"},
	} {
		_, e := labels.Convert(small1(t, c.template...), capabilities(t, c.phi...), nil)
		if d, _ := labels.DetailOf(e); !errors.Is(e, r.ErrUnsupported) || d != (labels.Detail{Reason: "NOT_PRINTED", Element: c.element}) {
			t.Errorf("%s: %v (%+v)", name, e, d)
		}
	}
	var offered []string
	for _, s := range capabilities(t).Offers(labels.ElementBarcode) {
		offered = append(offered, s.ID)
	}
	if !slices.Equal(offered, []string{"code128", "gs1-128", "code39", "ean13"}) {
		t.Errorf("offered: %v", offered)
	}
}

func TestAnotherVersionOfPhiIsRefused(t *testing.T) {
	for _, change := range [][2]string{
		{`"compiler_version":"phi-node-ir/v1"`, `"compiler_version":"phi-node-ir/v2"`},
		{`"unit":"0.01mm"`, `"unit":"dot"`},
		{`"source_format":"phi-node-ir"`, `"source_format":"zpl"`},
		{`"output_formats":["zpl","tspl"],"min_module_mm"`, `"output_formats":[],"min_module_mm"`},
	} {
		_, e := labels.DecodeCapabilities([]byte(strings.Replace(phi, change[0], change[1], 1)))
		if d, _ := labels.DetailOf(e); !errors.Is(e, r.ErrUnsupported) || d.Reason != "PHI_INCOMPATIBLE" {
			t.Errorf("%s: %v", change[1], e)
		}
	}
	if _, e := labels.DecodeCapabilities([]byte("<html>")); !errors.Is(e, r.ErrInvalid) {
		t.Errorf("no answer of PHI: %v", e)
	}
}

func TestTheImageIsTheOneTheTemplateNames(t *testing.T) {
	l := decode(t, "carton.json")
	png, _ := mark(doctemplates.ImageRef{})
	for name, c := range map[string]struct {
		images labels.ImageSource
		phi    []string
	}{
		"deleted":               {func(doctemplates.ImageRef) ([]byte, error) { return nil, r.ErrNotFound }, nil},
		"other bytes":           {func(doctemplates.ImageRef) ([]byte, error) { return append(bytes.Clone(png), 0), nil }, nil},
		"no store":              {nil, nil},
		"larger than PHI takes": {mark, []string{`"max_image_bytes":2097152`, `"max_image_bytes":76`}},
	} {
		_, e := labels.Convert(l, capabilities(t, c.phi...), c.images)
		if d, _ := labels.DetailOf(e); !errors.Is(e, r.ErrUnsupported) || d != (labels.Detail{Reason: "IMAGE", Element: "e4"}) {
			t.Errorf("%s: %v (%+v)", name, e, d)
		}
	}
	// A store that does not answer says nothing about the template.
	if _, e := labels.Convert(l, capabilities(t), func(doctemplates.ImageRef) ([]byte, error) { return nil, r.ErrUnavailable }); !errors.Is(e, r.ErrUnavailable) {
		t.Errorf("%v", e)
	}
}

// What PHI enforces on every print, read from the schema it is sent.
func TestTheSchemaTakesWhatTheFieldsDeclare(t *testing.T) {
	p, e := labels.Convert(small1(t), capabilities(t), nil)
	if e != nil {
		t.Fatal(e)
	}
	var schema struct {
		Type       string   `json:"type"`
		Additional *bool    `json:"additionalProperties"`
		Required   []string `json:"required"`
		Properties map[string]struct {
			Title, Type, Format, Pattern string
			MaxLength                    int
		} `json:"properties"`
	}
	if e := json.Unmarshal(p.Schema, &schema); e != nil {
		t.Fatal(e)
	}
	if schema.Type != "object" || schema.Additional == nil || *schema.Additional || !slices.Equal(schema.Required, []string{"sku", "qty"}) || len(schema.Properties) != 5 {
		t.Fatalf("%s", p.Schema)
	}
	if !strings.Contains(string(p.Schema), `"properties":{"sku":`) || strings.Index(string(p.Schema), `"note":`) > strings.Index(string(p.Schema), `"qty":`) {
		t.Errorf("the fields are not in their declared order: %s", p.Schema)
	}
	for name, c := range map[string]struct {
		title, format string
		max           int
		takes, not    []string
	}{
		"sku":  {"SKU", "", 10, []string{"A1", " A", "上海"}, []string{"", "  ", "A\tB", "A\nB"}},
		"note": {"Note", "", 10, []string{"", "A1", " "}, []string{"A\x00", "A\x7f"}},
		"qty":  {"Quantity", "", 4, []string{"0", "12", "-3"}, []string{"", "12.0", "012", "1e3", "-0", "+1", "1,000", "１"}},
		"kg":   {"Weight", "", 6, []string{"", "12.50", "0.5", "-0.25", "7"}, []string{".5", "5.", "1.2.3", "1e3", "07.5", "12,5"}},
		"day":  {"Day", "", 0, []string{"", "2027-02-28"}, []string{"2027-13-01", "2027-1-1", "28.02.2027", "2027-02-28T00:00:00Z"}},
	} {
		f := schema.Properties[name]
		if f.Title != c.title || f.Type != "string" || f.Format != c.format || f.MaxLength != c.max {
			t.Errorf("%s: %+v", name, f)
		}
		re := regexp.MustCompile(f.Pattern)
		for _, v := range c.takes {
			if !re.MatchString(v) {
				t.Errorf("%s does not take %q", name, v)
			}
		}
		for _, v := range c.not {
			if re.MatchString(v) {
				t.Errorf("%s takes %q", name, v)
			}
		}
	}
	// PHI enforces the format, and an empty text is no date.
	if want := `"day":{"title":"Day","type":"string","pattern":"^(|[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01]))$","anyOf":[{"maxLength":0},{"format":"date"}]}`; !strings.Contains(string(p.Schema), want) {
		t.Errorf("an optional date: %s", p.Schema)
	}
	p, e = labels.Convert(small1(t, `"type":"date"`, `"type":"date","required":true,"sample":"2027-02-28"`), capabilities(t), nil)
	if want := `"day":{"title":"Day","type":"string","format":"date","pattern":"^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])$"}`; e != nil || !strings.Contains(string(p.Schema), want) {
		t.Errorf("a required date: %v %s", e, p.Schema)
	}
	if got := small1(t).SampleParameters(); len(got) != 2 || got["sku"] != "A1" || got["qty"] != "12" {
		t.Errorf("samples: %v", got)
	}
}
