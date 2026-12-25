package issuance

import (
	"bytes"
	"context"
	"strings"
	"time"

	"idp.local/reporting/doctemplates"
	r "idp.local/reporting/reporting"
)

// PrintRenderer is the part of the renderer that draws the documents of a print as one file: export/pdf.Writer.PrintDocuments. The last two
// arguments are the stamp of the print and its time.
type PrintRenderer interface {
	PrintDocuments(context.Context, doctemplates.Document, []doctemplates.BoundDocument, []byte, map[string][]byte, string, time.Time) ([]byte, int, error)
}

// Print makes the file of a print job (S32-A, ADR 0034): the documents that the job froze, by their places, of the run it froze, through the
// template it froze. Whether the report still allows it was asked when the job was admitted, as with an export through a layout; the
// background and the images are asked for again, as the owner's. One document that cannot be bound or laid out refuses the print.
func (i *Issuer) Print(ctx context.Context, req r.PrintRequest) (r.IssueResult, error) {
	renderer, ok := i.renderer.(PrintRenderer)
	if !ok {
		return r.IssueResult{}, r.ErrUnsupported
	}
	if !r.ValidPrintSelection(req.Print.Documents) || req.Stamp == "" || req.At.IsZero() {
		return r.IssueResult{}, r.ErrInvalid
	}
	var d doctemplates.Document
	if e := r.DecodeStrict(strings.NewReader(req.Print.Template), &d); e != nil {
		return r.IssueResult{}, r.ErrIntegrity
	}
	if frozen, e := doctemplates.Canonical(d); e != nil {
		return r.IssueResult{}, e
	} else if string(frozen) != req.Print.Template {
		return r.IssueResult{}, r.ErrIntegrity
	}
	if e := doctemplates.Printable(d); e != nil {
		return r.IssueResult{}, e
	}
	all, e := doctemplates.Documents(d, req.Snapshot)
	if e != nil {
		return r.IssueResult{}, e
	}
	docs := make([]doctemplates.BoundDocument, 0, len(req.Print.Documents))
	for _, n := range req.Print.Documents {
		if e := ctx.Err(); e != nil {
			return r.IssueResult{}, e
		}
		if n >= len(all) {
			return r.IssueResult{}, r.ErrIntegrity // the snapshot is frozen: it has what it had when the job was admitted
		}
		doc, e := doctemplates.BindDocument(d, req.Snapshot, all[n])
		if e != nil {
			return r.IssueResult{}, e
		}
		docs = append(docs, doc)
	}
	background, e := i.resolveBackground(req.Owner.Identity, d)
	if e != nil {
		return r.IssueResult{}, e
	}
	var images map[string][]byte
	if d.Coded() {
		if images, e = i.resolveImages(req.Owner.Identity, d); e != nil {
			return r.IssueResult{}, e
		}
	}
	pdf, pages, e := renderer.PrintDocuments(ctx, d, docs, background, images, req.Stamp, req.At)
	if e != nil {
		return r.IssueResult{}, e
	}
	if len(pdf) < 8 || !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		return r.IssueResult{}, r.ErrIntegrity
	}
	return r.IssueResult{PDF: pdf, Pages: pages}, nil
}

var _ r.Printer = (*Issuer)(nil)
