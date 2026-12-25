package doctemplates_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"idp.local/reporting/doctemplates"
	r "idp.local/reporting/reporting"
)

// Prints (S32-A, ADR 0034): which templates are printed, and what documents a run is under one.

func TestWhichTemplatesArePrinted(t *testing.T) {
	number := func(typ string) doctemplates.Item {
		switch typ {
		case doctemplates.TypeBarcode:
			return doctemplates.Item{ID: "e9", Type: typ, Source: doctemplates.SourceIssueNumber, X: 100, Y: 0, Width: 80, Height: 15, Symbology: doctemplates.SymbologyCode128}
		case doctemplates.TypeQRCode:
			return doctemplates.Item{ID: "e9", Type: typ, Source: doctemplates.SourceIssueNumber, X: 100, Y: 0, Size: 25, ECC: "M"}
		}
		return doctemplates.Item{ID: "e9", Type: typ, Source: doctemplates.SourceIssueNumber, X: 100, Y: 0, Width: 60, Height: 8, FontSize: 10, Align: "left"}
	}
	for name, d := range map[string]doctemplates.Document{"an invoice": invoice([]string{"order"}), "a document of all rows": invoice(nil), "a form of a group": formOf([]string{"order"}), "a form of a row": formOf(nil)} {
		if e := doctemplates.Printable(d); e != nil {
			t.Errorf("%s: %v", name, e)
		}
	}
	for _, typ := range []string{doctemplates.TypeText, doctemplates.TypeBarcode, doctemplates.TypeQRCode} {
		for band, put := range map[string]func(*doctemplates.Bands){
			"page_header": func(b *doctemplates.Bands) { b.PageHeader.Elements = append(b.PageHeader.Elements, number(typ)) },
			"document_footer": func(b *doctemplates.Bands) {
				b.DocumentFooter.Elements = append(b.DocumentFooter.Elements, number(typ))
			},
		} {
			d := invoice([]string{"order"})
			d.Schema = doctemplates.SchemaCoded
			put(d.Bands)
			e := doctemplates.Printable(d)
			if detail, ok := doctemplates.DetailOf(e); !errors.Is(e, r.ErrUnsupported) || !ok || detail != (doctemplates.Detail{Reason: "ISSUE_NUMBER", Band: band, Element: "e9"}) {
				t.Errorf("a %s of the number in the %s: %v", typ, band, e)
			}
		}
	}
	if e := doctemplates.Printable(doctemplates.Document{Schema: "1.3", Kind: "document"}); !errors.Is(e, r.ErrUnsupported) {
		t.Errorf("a template of schema 1.x: %v", e)
	}
}

func TestTheDocumentsOfARun(t *testing.T) {
	s := orders(line("A", "x", "n1", "1", "1.00"), line("B", "y", "n2", "2", "2.00"), line("A", "x", "n3", "3", "3.00"), line("C", "x", "n4", "4", "4.00"))
	for name, c := range map[string]struct {
		d    doctemplates.Document
		rows [][]int
		sums []string
	}{
		"by order, each at its first row": {invoice([]string{"order"}), [][]int{{0, 2}, {1}, {3}}, []string{"4.00", "2.00", "4.00"}},
		"a form of each row":              {formOf(nil), [][]int{{0}, {1}, {2}, {3}}, nil},
		"a form of each order":            {formOf([]string{"order"}), [][]int{{0, 2}, {1}, {3}}, nil},
	} {
		docs, e := doctemplates.Documents(c.d, s)
		if e != nil || len(docs) != len(c.rows) {
			t.Fatalf("%s: %d documents, %v", name, len(docs), e)
		}
		for i, g := range docs {
			if !slices.Equal(g.Rows, c.rows[i]) {
				t.Errorf("%s: document %d is rows %v, want %v", name, i, g.Rows, c.rows[i])
			}
			bound, e := doctemplates.BindDocument(c.d, s, g)
			if e != nil || bound.Values["e1"] != s.Result.Rows[c.rows[i][0]][0].Text() {
				t.Errorf("%s: document %d: %v %v", name, i, bound.Values, e)
			}
			if c.sums != nil && (bound.Values["e6"] != c.sums[i] || len(bound.Table.Rows) != len(c.rows[i])) {
				t.Errorf("%s: document %d: the sum is %s of %d rows, want %s", name, i, bound.Values["e6"], len(bound.Table.Rows), c.sums[i])
			}
		}
	}
	// A run without rows is no document, also under a template that makes one of all its rows.
	for name, d := range map[string]doctemplates.Document{"by order": invoice([]string{"order"}), "of all rows": invoice(nil), "of each row": formOf(nil)} {
		if docs, e := doctemplates.Documents(d, orders()); e != nil || len(docs) != 0 {
			t.Errorf("a run without rows, %s: %d documents, %v", name, len(docs), e)
		}
	}
	// What differs within one document is that document's refusal.
	s.Result.Rows[2][1] = r.Cells("z")[0]
	docs, e := doctemplates.Documents(invoice([]string{"order"}), s)
	if e != nil {
		t.Fatal(e)
	}
	_, e = doctemplates.BindDocument(invoice([]string{"order"}), s, docs[0])
	if detail, _ := doctemplates.DetailOf(e); !errors.Is(e, r.ErrUnsupported) || detail.Reason != doctemplates.ReasonInconsistentGroup || strings.Contains(e.Error(), "z") {
		t.Errorf("a document of two customers: %v", e)
	}
	if _, e = doctemplates.BindDocument(invoice([]string{"order"}), s, docs[1]); e != nil {
		t.Errorf("the document beside it: %v", e)
	}
}

// A document has at most as many rows as a small result has, however large the run is.
func TestADocumentOfMoreRowsThanASmallResultIsNotPrinted(t *testing.T) {
	var rows [][]string
	for range r.MaxRows + 1 {
		rows = append(rows, line("A", "x", "n", "1", "1.00"))
	}
	rows = append(rows, line("B", "x", "n", "1", "1.00"))
	s := orders(rows...)
	d := invoice([]string{"order"})
	docs, e := doctemplates.Documents(d, s)
	if e != nil || len(docs) != 2 {
		t.Fatalf("%d documents, %v", len(docs), e)
	}
	if _, e = doctemplates.BindDocument(d, s, docs[0]); !errors.Is(e, r.ErrTooLarge) {
		t.Errorf("a document of %d rows: %v", len(docs[0].Rows), e)
	}
	if _, e = doctemplates.BindDocument(d, s, docs[1]); e != nil {
		t.Errorf("the document beside it: %v", e)
	}
}
