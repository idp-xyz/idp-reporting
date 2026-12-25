package issuance_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"idp.local/reporting/doctemplates"
	"idp.local/reporting/issuance"
	r "idp.local/reporting/reporting"
)

// Prints (S32-A, ADR 0034): the issuer binds the documents a print job froze and has them drawn as one file, with no number of the product.

type stackRenderer struct {
	fakeRenderer
	docs   []doctemplates.BoundDocument
	images map[string][]byte
	stamps []string
}

func (f *stackRenderer) PrintDocuments(_ context.Context, _ doctemplates.Document, docs []doctemplates.BoundDocument, _ []byte, images map[string][]byte, stamp string, at time.Time) ([]byte, int, error) {
	f.docs, f.images, f.at, f.stamps = docs, images, at, append(f.stamps, stamp)
	return f.out, f.pages, f.err
}

func printRequest(t *testing.T, d doctemplates.Document, documents ...int) r.PrintRequest {
	t.Helper()
	frozen, e := doctemplates.Canonical(d)
	if e != nil {
		t.Fatal(e)
	}
	snap := groupSnapshot()
	return r.PrintRequest{Owner: snap.Owner, Snapshot: snap, Stamp: "PRINTED 2026-12-24 14:03:11 +08:00 - x", At: issuedAt,
		Print: r.DocumentPrint{TemplateID: strings.Repeat("c", 32), TemplateVersion: 1, Template: string(frozen), Documents: documents}}
}

func TestIssuerPrintsTheDocumentsOfAJob(t *testing.T) {
	store, e := doctemplates.Open(filepath.Join(t.TempDir(), "templates"))
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	renderer := &stackRenderer{fakeRenderer: fakeRenderer{out: []byte("%PDF-1.7 printed"), pages: 2}}
	issuer, e := issuance.New(store, nil, renderer)
	if e != nil {
		t.Fatal(e)
	}
	// The template is not in the store, let alone published there: what is printed is what the job froze.
	out, e := issuer.Print(t.Context(), printRequest(t, bandedDocument("customer"), 0, 1))
	if e != nil || string(out.PDF) != "%PDF-1.7 printed" || out.Pages != 2 {
		t.Fatalf("%+v %v", out, e)
	}
	got := ""
	for _, doc := range renderer.docs {
		got += fmt.Sprintf("%s %d rows %s; ", doc.Values["e1"], len(doc.Table.Rows), doc.Values["e2"])
	}
	if got != "甲 2 rows 4.00; 乙 2 rows 6.50; " || renderer.stamps[0] != "PRINTED 2026-12-24 14:03:11 +08:00 - x" || !renderer.at.Equal(issuedAt) || renderer.images != nil {
		t.Errorf("%s %q %v", got, renderer.stamps, renderer.at)
	}
	if _, e = issuer.Print(t.Context(), printRequest(t, bandedDocument("customer"), 1)); e != nil || len(renderer.docs) != 1 || renderer.docs[0].Values["e1"] != "乙" {
		t.Errorf("the second document alone: %v", e)
	}
	if renderer.calls != 0 || renderer.checks != 0 {
		t.Error("a print was issued or checked as an issue")
	}

	// What is refused is refused before the renderer is asked.
	number := bandedDocument("customer")
	number.Schema = doctemplates.SchemaCoded
	number.Bands.PageHeader.Elements = append(number.Bands.PageHeader.Elements, doctemplates.Item{ID: "e9", Type: "text", Source: "issue_number", X: 110, Y: 2, Width: 60, Height: 8, FontSize: 8, Align: "left"})
	inconsistent := bandedDocument()
	inconsistent.Bands.PageHeader.Elements[0] = bandedDocument("customer").Bands.PageHeader.Elements[0]
	change := func(f func(*r.PrintRequest)) r.PrintRequest {
		v := printRequest(t, bandedDocument("customer"), 0, 1)
		f(&v)
		return v
	}
	asked := len(renderer.stamps)
	for name, c := range map[string]struct {
		req  r.PrintRequest
		want error
	}{
		"a document the run has not":    {printRequest(t, bandedDocument("customer"), 0, 2), r.ErrIntegrity},
		"no document":                   {printRequest(t, bandedDocument("customer")), r.ErrInvalid},
		"no stamp":                      {change(func(v *r.PrintRequest) { v.Stamp = "" }), r.ErrInvalid},
		"no time":                       {change(func(v *r.PrintRequest) { v.At = time.Time{} }), r.ErrInvalid},
		"a template that is none":       {change(func(v *r.PrintRequest) { v.Print.Template = "{" }), r.ErrIntegrity},
		"a template that was rewritten": {change(func(v *r.PrintRequest) { v.Print.Template = notCanonical(t, v.Print.Template) }), r.ErrIntegrity},
		"a template with the number":    {printRequest(t, number, 0), r.ErrUnsupported},
		"a template of schema 1.x":      {printRequest(t, document(), 0), r.ErrUnsupported},
		"a template of another dataset": {change(func(v *r.PrintRequest) { v.Snapshot.Query.Dataset.Version = "2" }), r.ErrDenied},
		"a document of two customers":   {printRequest(t, inconsistent, 0), r.ErrUnsupported},
	} {
		if _, e := issuer.Print(t.Context(), c.req); !errors.Is(e, c.want) {
			t.Errorf("%s: %v, want %v", name, e, c.want)
		}
	}
	if len(renderer.stamps) != asked {
		t.Error("the renderer was asked for a print that is refused")
	}
	renderer.out = []byte("not a PDF")
	if _, e := issuer.Print(t.Context(), printRequest(t, bandedDocument("customer"), 0)); !errors.Is(e, r.ErrIntegrity) {
		t.Errorf("what is no PDF: %v", e)
	}
	renderer.err = r.ErrBudget
	if _, e := issuer.Print(t.Context(), printRequest(t, bandedDocument("customer"), 0)); !errors.Is(e, r.ErrBudget) {
		t.Errorf("the renderer's refusal: %v", e)
	}
	plain, _ := issuance.New(store, nil, &fakeRenderer{})
	if _, e := plain.Print(t.Context(), printRequest(t, bandedDocument("customer"), 0)); !errors.Is(e, r.ErrUnsupported) {
		t.Errorf("a renderer that prints nothing: %v", e)
	}
}

// The pictures of the template are the owner's, asked for again when the print is made.
func TestIssuerPrintsWithTheOwnersPictures(t *testing.T) {
	snap := groupSnapshot()
	assets, e := doctemplates.OpenAssets(filepath.Join(t.TempDir(), "assets"))
	if e != nil {
		t.Fatal(e)
	}
	defer assets.Close()
	stored, e := assets.Images.Put(t.Context(), snap.Owner.Identity, doctemplates.Binding{Integration: "i", Dataset: r.Ref{ID: "d", Version: "1"}}, logo(t))
	if e != nil {
		t.Fatal(e)
	}
	store, e := doctemplates.Open(filepath.Join(t.TempDir(), "templates"))
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	ref := stored.Ref()
	d := bandedDocument("customer")
	d.Schema = doctemplates.SchemaCoded
	d.Bands.PageHeader.Elements = append(d.Bands.PageHeader.Elements, doctemplates.Item{ID: "e5", Type: "image", X: 150, Y: 0, Width: 20, Height: 10, Image: &ref})
	renderer := &stackRenderer{fakeRenderer: fakeRenderer{out: []byte("%PDF-1.7 printed"), pages: 1}}
	issuer, _ := issuance.New(store, assets, renderer)
	req := printRequest(t, d, 0)
	if _, e = issuer.Print(t.Context(), req); e != nil || len(renderer.images["e5"]) == 0 {
		t.Fatalf("%v, %d pictures", e, len(renderer.images))
	}
	req.Owner.Identity.Subject = "somebody-else"
	if _, e = issuer.Print(t.Context(), req); !errors.Is(e, r.ErrNotFound) {
		t.Errorf("another person's picture: %v", e)
	}
	without, _ := issuance.New(store, nil, renderer)
	if _, e = without.Print(t.Context(), printRequest(t, d, 0)); !errors.Is(e, r.ErrUnsupported) {
		t.Errorf("without a store of pictures: %v", e)
	}
}
