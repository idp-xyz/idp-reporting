package pdf

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"idp.local/reporting/doctemplates"
	r "idp.local/reporting/reporting"
)

// Prints (S32-A, ADR 0034): several documents of one template in one file, each laid out as it is by itself.

var printedAt = time.Date(2026, 12, 24, 6, 3, 11, 0, time.UTC)

const printStamp = "PRINTED 2026-12-24 14:03:11 +08:00 - 77777777777777777777777777777777"

// boundAll binds every document of the snapshot, as a print does.
func boundAll(t *testing.T, d doctemplates.Document, s r.Snapshot) []doctemplates.BoundDocument {
	t.Helper()
	groups, err := doctemplates.Documents(d, s)
	if err != nil {
		t.Fatal(err)
	}
	var out []doctemplates.BoundDocument
	for _, g := range groups {
		doc, err := doctemplates.BindDocument(d, s, g)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, doc)
	}
	return out
}

func pageText(p pageData) string {
	var b strings.Builder
	for _, g := range p.Texts {
		b.WriteString(g.Text)
	}
	return b.String()
}

func TestTypstPrintsDocumentsOneBehindTheOther(t *testing.T) {
	w := typstWriter(t, nil)
	var rows [][]string
	for i := range 45 {
		rows = append(rows, invoiceLine("INV-1", "华东贸易有限公司", "上海", fmt.Sprintf("物料 %02d", i), 1, "1.00", "1"))
	}
	rows = append(rows, invoiceLine("INV-2", "Smith & Sons", "Leeds", "one", 2, "2.50", "1"), invoiceLine("INV-3", "南方", "广州", "two", 3, "3.00", "1"), invoiceLine("INV-3", "南方", "广州", "three", 3, "4.00", "1"))
	d := invoiceTemplate()
	docs := boundAll(t, d, invoiceSnapshot(rows))
	if len(docs) != 3 {
		t.Fatalf("%d documents", len(docs))
	}
	out, pages, err := w.PrintDocuments(t.Context(), d, docs, nil, nil, printStamp, printedAt)
	if err != nil {
		t.Fatal(err)
	}
	// Each document has the pages it has alone, numbered by themselves, and its own values.
	var alone []pageData
	each := []int{}
	size := 0
	for _, doc := range docs {
		n, bytes, err := w.MeasureDocument(t.Context(), d, doc, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		p, err := layOut(d, doc.Values, nil, doc.Table, newPlainMeasurer(w.fonts))
		if err != nil || len(p.Pages) != n {
			t.Fatal(err, n)
		}
		alone, each, size = append(alone, p.Pages...), append(each, n), size+bytes
	}
	if each[0] < 2 || each[1] != 1 || each[2] != 1 || pages != each[0]+2 || len(pageSizes(t, out)) != pages {
		t.Fatalf("%d pages in the file, %d said, %v measured", len(pageSizes(t, out)), pages, each)
	}
	p, err := w.printPage(t.Context(), d, docs, nil, nil, printStamp)
	if err != nil || len(p.Pages) != len(alone) {
		t.Fatal(err)
	}
	for i := range alone {
		if got, want := pageText(p.Pages[i]), pageText(alone[i]); got != want {
			t.Errorf("page %d says %s\nalone it says %s", i+1, got, want)
		}
	}
	for i, want := range map[int]string{0: fmt.Sprintf("第 1 页 / 共 %d 页", each[0]), pages - 2: "第 1 页 / 共 1 页", pages - 1: "第 1 页 / 共 1 页"} {
		if !strings.Contains(pageText(p.Pages[i]), want) {
			t.Errorf("page %d is not %s", i+1, want)
		}
	}
	if !strings.Contains(pageText(p.Pages[pages-2]), "INV-2") || strings.Contains(pageText(p.Pages[pages-2]), "INV-3") || !strings.Contains(pageText(p.Pages[pages-1]), "7.00") {
		t.Error("a document has another's values")
	}
	// The strip has the stamp in place of the preview's banner, on every page: the banner is the page's own frame.
	if p.Banner.Text != printStamp || p.Banner.Fill == bannerFill || p.Banner.Extra != nil || p.Title != "Printed documents" {
		t.Errorf("%+v %q", p.Banner, p.Title)
	}
	if size > MaxPrintSize || size < 1000 {
		t.Errorf("the documents are %d bytes", size)
	}
	// The same print is the same file, whatever the clock of the writer says; its time is the file's.
	later := typstWriter(t, func(c *Config) { c.Now = func() time.Time { return created.Add(48 * time.Hour) } })
	again, _, err := later.PrintDocuments(t.Context(), d, docs, nil, nil, printStamp, printedAt)
	if err != nil || !bytes.Equal(out, again) || !bytes.Contains(out, infoCreation(printedAt)) {
		t.Errorf("the same print differs: %v", err)
	}
	// A selection is the documents asked for in their order.
	_, two, err := w.PrintDocuments(t.Context(), d, docs[1:], nil, nil, printStamp, printedAt)
	if err != nil || two != 2 {
		t.Errorf("%d pages, %v", two, err)
	}
}

// A print must not fail on its stamp once it was planned: the widest one there can be fits every preset's strip and is drawn.
func TestTypstTheWidestStampOfAPrintFitsEveryPresetsStrip(t *testing.T) {
	w := typstWriter(t, nil)
	m := newPlainMeasurer(w.fonts)
	for _, pre := range doctemplates.Presets {
		s := pre.Strip
		stamp := fmt.Sprintf("PRINTED %[1]s%[1]s%[1]s%[1]s-%[1]s%[1]s-%[1]s%[1]s %[1]s%[1]s:%[1]s%[1]s:%[1]s%[1]s +%[1]s%[1]s:%[1]s%[1]s - %[2]s", widestOf(t, m, "0123456789", s.StampSize), strings.Repeat(widestOf(t, m, "0123456789abcdef", s.StampSize), 32))
		if len(stamp) != len(printStamp) {
			t.Fatal(stamp)
		}
		lines := stampLines(stamp, s.StampLines)
		for _, l := range lines {
			width, err := m.width(l, s.StampSize, false)
			if err != nil || width > s.Width*mm-fitMargin {
				t.Errorf("%s: %.2f pt of %.2f pt: %v", pre.ID, width, s.Width*mm, err)
			}
		}
		if bottom := s.Y*mm + ascent*s.StampSize + float64(len(lines)-1)*stampLead*s.StampSize + descent*s.StampSize; bottom > (s.Y+s.Height)*mm+1e-6 || math.IsNaN(bottom) {
			t.Errorf("%s: the lines run past the strip", pre.ID)
		}
		d := presetTemplate(pre)
		out, _, err := w.PrintDocuments(t.Context(), d, boundAll(t, d, presetRows(3)), nil, nil, stamp, printedAt)
		if err != nil {
			t.Errorf("%s: %v", pre.ID, err)
			continue
		}
		requirePageSize(t, "print", out, pre)
	}
}

// Codes and pictures are drawn for each document from its own values, and a picture is given to Typst once.
func TestTypstPrintsLabelsWithCodesAndAPicture(t *testing.T) {
	w := typstWriter(t, nil)
	logo := logoPNG(t, 120, 60)
	d := coded21(doctemplates.Bands{PageHeader: fixedBand(60, textItem("e1", "field", "item", 0, 0, 100, 7, 10, "left"), barcodeItem("e2", "field", "order", 0, 10, 100, 20, true, 8), qrItem("e3", "field", "order", 110, 10, 30, "M"), imageItem("e4", 150, 10, 30, 15, logo))})
	if !d.Form() || !d.Coded() {
		t.Fatal("the label is no form with codes")
	}
	var rows [][]string
	for i := range 3 {
		rows = append(rows, invoiceLine(fmt.Sprintf("BOX-%d", i), "c", "a", fmt.Sprintf("carton %d", i), 1, "1.00", "1"))
	}
	docs := boundAll(t, d, invoiceSnapshot(rows))
	images := map[string][]byte{"e4": logo}
	out, pages, err := w.PrintDocuments(t.Context(), d, docs, nil, images, printStamp, printedAt)
	if err != nil || pages != 3 || len(pageSizes(t, out)) != 3 {
		t.Fatal(pages, err)
	}
	p, err := w.printPage(t.Context(), d, docs, nil, images, printStamp)
	if err != nil || len(p.Media) != 1 {
		t.Fatalf("%d files of pictures, %v", len(p.Media), err)
	}
	for i, pg := range p.Pages {
		if len(pg.Images) != 1 || len(pg.Bars) == 0 || !strings.Contains(pageText(pg), fmt.Sprintf("carton %d", i)) || !strings.Contains(pageText(pg), fmt.Sprintf("BOX-%d", i)) {
			t.Errorf("page %d: %d pictures, %d bars, %s", i+1, len(pg.Images), len(pg.Bars), pageText(pg))
		}
		if i > 0 && slices.Equal(pg.Bars, p.Pages[i-1].Bars) {
			t.Errorf("page %d has the codes of the page before", i+1)
		}
	}
	// A template that shows the product's number is not printed: a print has none.
	numbered := coded21(doctemplates.Bands{PageHeader: fixedBand(20, numberText("e1", 0, 0, 100, 7, 10, "left"))})
	_, _, err = w.PrintDocuments(t.Context(), numbered, docs, nil, nil, printStamp, printedAt)
	if detail, _ := doctemplates.DetailOf(err); !errors.Is(err, r.ErrUnsupported) || detail.Reason != doctemplates.ReasonIssueNumber || detail.Element != "e1" {
		t.Errorf("a template with the issue number: %v", err)
	}
	if _, _, err = w.MeasureDocument(t.Context(), numbered, docs[0], nil, nil); !errors.Is(err, r.ErrUnsupported) {
		t.Errorf("measured: %v", err)
	}
}

func TestTypstWhatAPrintRefuses(t *testing.T) {
	w := typstWriter(t, nil)
	d := invoiceTemplate()
	one := boundAll(t, d, invoiceSnapshot([][]string{invoiceLine("INV-1", "c", "a", "x", 1, "1.00", "1")}))
	wide := boundAll(t, d, invoiceSnapshot([][]string{invoiceLine(strings.Repeat("W", 60), "c", "a", "x", 1, "1.00", "1")}))
	_, _, alone := w.MeasureDocument(t.Context(), d, wide[0], nil, nil)
	if detail, ok := doctemplates.DetailOf(alone); !errors.Is(alone, r.ErrUnsupported) || !ok || detail.Reason != doctemplates.ReasonDoesNotFit || detail.Element != "e6" {
		t.Fatalf("a value that does not fit: %v", alone)
	}
	many := func(n int, doc doctemplates.BoundDocument) []doctemplates.BoundDocument {
		return slices.Repeat([]doctemplates.BoundDocument{doc}, n)
	}
	// What a file may be is reached by the size with full pages, and by the pages with small ones.
	var full [][]string
	for i := range 80 {
		full = append(full, invoiceLine("L", "c", "a", strings.Repeat("长", 20)+fmt.Sprint(i), 1, "1.00", "1"))
	}
	large := boundAll(t, d, invoiceSnapshot(full))[0]
	label, ok := doctemplates.PresetByID(doctemplates.PresetLabel150x100)
	if !ok {
		t.Fatal("no label")
	}
	small := presetTemplate(label)
	pages := boundAll(t, small, presetRows(24))[0]
	largePages, largeSize, err := w.MeasureDocument(t.Context(), d, large, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	smallPages, smallSize, err := w.MeasureDocument(t.Context(), small, pages, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	tooLarge, tooMany := MaxPrintSize/largeSize+1, r.MaxPrintPages/smallPages+1
	if tooLarge*largePages > r.MaxPrintPages || tooMany*smallSize > MaxPrintSize || max(tooLarge, tooMany) > r.MaxPrintDocuments {
		t.Fatalf("%d of %d pages and %d bytes, %d of %d pages and %d bytes: the two limits are not told apart", tooLarge, largePages, largeSize, tooMany, smallPages, smallSize)
	}
	if _, err := w.printPage(t.Context(), d, many(tooLarge-1, large), nil, nil, printStamp); err != nil {
		t.Errorf("a print just under the size: %v", err)
	}
	if _, err := w.printPage(t.Context(), small, many(tooMany-1, pages), nil, nil, printStamp); err != nil {
		t.Errorf("a print just under the pages: %v", err)
	}
	if _, _, err := w.PrintDocuments(t.Context(), small, many(tooMany, pages), nil, nil, printStamp, printedAt); !errors.Is(err, r.ErrBudget) {
		t.Errorf("a print of too many pages: %v", err)
	}
	for name, c := range map[string]struct {
		docs  []doctemplates.BoundDocument
		stamp string
		at    time.Time
		want  error
	}{
		"no document":                 {nil, printStamp, printedAt, r.ErrInvalid},
		"more documents than a print": {many(r.MaxPrintDocuments+1, one[0]), printStamp, printedAt, r.ErrInvalid},
		"one that does not fit":       {append(slices.Clone(one), wide[0]), printStamp, printedAt, r.ErrUnsupported},
		"too much for one file":       {many(tooLarge, large), printStamp, printedAt, r.ErrBudget},
		"the stamp of an issue":       {one, issueStamp("AR-1", printedAt, strings.Repeat("7", 32)), printedAt, r.ErrInvalid},
		"no stamp":                    {one, "", printedAt, r.ErrInvalid},
		"a stamp that does not fit":   {one, "PRINTED " + strings.Repeat("W", 110), printedAt, r.ErrUnsupported},
		"a time that is not whole":    {one, printStamp, printedAt.Add(time.Millisecond), r.ErrInvalid},
	} {
		if out, _, err := w.PrintDocuments(t.Context(), d, c.docs, nil, nil, c.stamp, c.at); !errors.Is(err, c.want) || out != nil {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// The largest print there can be is drawn within the renderer's time and half of its memory and fits an artifact, so that a plan within the limits makes a
// file: the heaviest samples of the pack, as often as a print takes them. REPORTING_PRINTS_ALL=1 does so with every sample that is printed; the
// numbers logged are those of docs/CAPACITY.md "Prints".
func TestTypstTheLargestPrintOfASampleIsAFile(t *testing.T) {
	w := typstWriter(t, func(c *Config) { c.MemoryBytes = 1 << 30 }) // half of what a render has
	all, err := doctemplates.Samples()
	if err != nil {
		t.Fatal(err)
	}
	every, tried := os.Getenv("REPORTING_PRINTS_ALL") == "1", 0
	for _, s := range all {
		if doctemplates.Printable(s.Document) != nil || !every && !slices.Contains([]string{"bol", "proforma", "wms_carton_label"}, s.Kind) {
			continue
		}
		snap := s.Snapshot()
		doc := boundAll(t, s.Document, snap)[0]
		pages, size, err := w.MeasureDocument(t.Context(), s.Document, doc, nil, nil)
		if err != nil {
			t.Errorf("%s: %v", s.Kind, err)
			continue
		}
		n := min(r.MaxPrintDocuments, r.MaxPrintPages/pages, MaxPrintSize/size)
		start := time.Now()
		out, printed, err := w.PrintDocuments(t.Context(), s.Document, slices.Repeat([]doctemplates.BoundDocument{doc}, n), nil, nil, printStamp, printedAt)
		took := time.Since(start)
		if err != nil || printed != n*pages || len(out) > r.MaxArtifactBytes {
			t.Errorf("%s: %d documents of %d pages, %d bytes each: %d pages, a file of %d bytes, %v", s.Kind, n, pages, size, printed, len(out), err)
		}
		t.Logf("%-28s %4d documents %5d pages %6d bytes each %6.2f MiB laid out %6.2f MiB of PDF %8v", s.Kind, n, printed, size, float64(n*size)/(1<<20), float64(len(out))/(1<<20), took.Round(10*time.Millisecond))
		tried++
	}
	if tried < 3 {
		t.Errorf("%d samples were tried", tried)
	}
}
