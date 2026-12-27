package pdf

import (
	"bytes"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"idp.local/reporting/doctemplates"
	r "idp.local/reporting/reporting"
)

// filledSample is a sample of the pack as a template that people fill in, with its own values as what they typed.
func filledSample(t *testing.T, kind string) (doctemplates.Document, doctemplates.BoundDocument) {
	t.Helper()
	all, err := doctemplates.Samples()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range all {
		if s.Kind != kind {
			continue
		}
		d, err := s.FillIn(s.Name)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := doctemplates.FillIn(d, doctemplates.FillSample(d), 0, true)
		if err != nil {
			t.Fatal(err)
		}
		return d, doc
	}
	t.Fatalf("no sample %s", kind)
	return doctemplates.Document{}, doctemplates.BoundDocument{}
}

// checkFilled holds two copies of a document in one file to what every filled-in document has.
func checkFilled(t *testing.T, w *Writer, name string, d doctemplates.Document, doc doctemplates.BoundDocument) {
	t.Helper()
	out, pages, err := w.FillDocuments(t.Context(), d, []doctemplates.BoundDocument{doc, doc}, nil, nil, false)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if n := len(pageSizes(t, out)); n != pages || pages < 2 {
		t.Errorf("%s: %d pages, %d said", name, n, pages)
	}
	if dir := os.Getenv("REPORTING_FILL_EVIDENCE"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, name+".pdf"), out, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p, err := w.fillPages(t.Context(), d, []doctemplates.BoundDocument{doc, doc}, nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	pre, _ := d.PagePreset()
	for k, page := range p.Pages {
		mark := page.Texts[len(page.Texts)-1]
		if mark.Text != FillMark || strings.Count(pageText(page), FillMark) != 1 {
			t.Errorf("%s: page %d ends with %q", name, k+1, mark.Text)
		}
		// Below what the template may use, inside the page with 2 mm to spare, and not wider than the bands.
		if top, end := mark.Baseline-ascent*mark.Size, mark.Baseline+descent*mark.Size; top < pre.Bottom*mm || end > (pre.Height-2)*mm || mark.Width > pre.BandWidth()*mm {
			t.Errorf("%s: the mark is at %.1f to %.1f pt of %.1f, %.1f wide", name, top, end, pre.Height*mm, mark.Width)
		}
	}
	if p.Banner.Text != "" || p.Banner.Width != 0 || p.Banner.Height != 0 || p.Title != "Filled-in documents" {
		t.Errorf("%s: %+v %q", name, p.Banner, p.Title)
	}
	if p, err = w.fillPages(t.Context(), d, []doctemplates.BoundDocument{doc}, nil, nil, true); err != nil || p.Banner.Text != bannerText || p.Pages[0].Texts[len(p.Pages[0].Texts)-1].Text != FillMark {
		t.Errorf("%s: a preview: %v", name, err)
	}
}

func TestTypstFilledInDocumentsSaySoOnEveryPage(t *testing.T) {
	w := typstWriter(t, nil)
	all, err := doctemplates.Samples()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, s := range all {
		if seen[s.Preset()] {
			continue
		}
		seen[s.Preset()] = true
		d, doc := filledSample(t, s.Kind)
		checkFilled(t, w, s.Kind, d, doc)
	}
	// The pages no sample has: one line of text on each.
	for _, pre := range doctemplates.Presets {
		if seen[pre.ID] {
			continue
		}
		d := doctemplates.Document{Schema: "2.0", Kind: "document", Name: "x", Binding: doctemplates.FillBinding, Page: &doctemplates.Page{Preset: pre.ID},
			Fields: []doctemplates.FillField{{ID: "a", Label: "a", Type: "text", Scope: doctemplates.ScopeDocument, Sample: "x"}},
			Bands: &doctemplates.Bands{DocumentHeader: &doctemplates.Band{Height: 10, Elements: []doctemplates.Item{
				{ID: "e1", Type: doctemplates.TypeText, Source: doctemplates.SourceField, Field: "a", Width: 40, Height: 8, FontSize: 10, Align: "left"}}}}}
		doc, err := doctemplates.FillIn(d, doctemplates.FillSample(d), 0, true)
		if err != nil {
			t.Fatal(pre.ID, err)
		}
		checkFilled(t, w, pre.ID, d, doc)
	}
}

func TestFilledInDocumentsAreRefusedByTheirPlace(t *testing.T) {
	w := typstWriter(t, nil)
	d, good := filledSample(t, "commercial")
	bad := good
	bad.Values = map[string]string{}
	for id, v := range good.Values {
		bad.Values[id] = v
	}
	for _, bi := range d.Items() {
		if bi.Item.Type == doctemplates.TypeText && bi.Item.Source == doctemplates.SourceField && !bi.Item.Wrap {
			bad.Values[bi.Item.ID] = strings.Repeat("很长的内容", 40)
			break
		}
	}
	_, _, err := w.FillDocuments(t.Context(), d, []doctemplates.BoundDocument{good, bad, good}, nil, nil, false)
	var at *doctemplates.InDocument
	if !errors.As(err, &at) || at.Document != 1 || !errors.Is(err, r.ErrUnsupported) || strings.Contains(err.Error(), "很长") {
		t.Errorf("%v", err)
	}
	if detail, ok := doctemplates.DetailOf(err); !ok || detail.Element == "" {
		t.Errorf("it does not say which element: %+v", detail)
	}
	if _, _, err = w.FillDocuments(t.Context(), d, nil, nil, nil, false); !errors.Is(err, r.ErrInvalid) {
		t.Error("no document:", err)
	}
	if _, _, err = w.FillDocuments(t.Context(), d, make([]doctemplates.BoundDocument, doctemplates.MaxFillDocuments+1), nil, nil, false); !errors.Is(err, r.ErrInvalid) {
		t.Error("too many documents:", err)
	}
	other := invoiceTemplate()
	if _, _, err = w.FillDocuments(t.Context(), other, []doctemplates.BoundDocument{good}, nil, nil, false); !errors.Is(err, r.ErrInvalid) {
		t.Error("a template of a dataset:", err)
	}
}

func TestAPictureShowsOnePageOfThePreview(t *testing.T) {
	w := typstWriter(t, nil)
	d, doc := filledSample(t, "commercial")
	for range 60 {
		doc.Table.Rows = append(doc.Table.Rows, doc.Table.Rows[0])
	}
	_, all, err := w.FillDocuments(t.Context(), d, []doctemplates.BoundDocument{doc}, nil, nil, true)
	if err != nil || all < 2 {
		t.Fatal(all, err)
	}
	var first []byte
	for at, want := range map[int]int{1: 1, 2: 2, 99: all} {
		got, shown, pages, err := w.FillPicture(t.Context(), d, doc, nil, nil, at)
		if err != nil || shown != want || pages != all {
			t.Fatal(at, shown, pages, err)
		}
		c, err := png.DecodeConfig(bytes.NewReader(got))
		if err != nil || c.Width < 800 || c.Width > 1000 || c.Height*210 < c.Width*296 || c.Height*210 > c.Width*298 {
			t.Errorf("page %d: %+v %v", at, c, err)
		}
		if first == nil {
			first = got
		} else if bytes.Equal(first, got) {
			t.Error("two pages have one picture")
		}
	}
	if _, _, _, err = w.FillPicture(t.Context(), d, doc, nil, nil, 0); !errors.Is(err, r.ErrInvalid) {
		t.Error(err)
	}
}
