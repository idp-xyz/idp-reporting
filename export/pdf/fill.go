package pdf

import (
	"context"
	"encoding/json"

	"idp.local/reporting/doctemplates"
	r "idp.local/reporting/reporting"
)

// Documents that people filled in (ADR 0041), laid out by the code that lays out every other one, with a line at the foot of every page, below
// what a template may use, that says so: nothing of them was read from a product, and nobody checked them.

// FillMark is that line. The templates are Chinese, English or both, and so is it.
const FillMark = "人工填写，未经系统核对 / Entered by hand, not verified"

// The mark's size and the space from the end of the template's region to its baseline, in points: on a sheet and on a label.
const (
	fillMarkSize      = 7.0
	fillMarkDrop      = 5 * mm
	fillMarkLabelSize = 5.0
	fillMarkLabelDrop = 3 * mm
)

// FillDocuments renders the documents, one behind the other, as one file, and says how many pages it has. A preview has the banner of every
// preview; the others have the mark alone, and what stands in the strip of a printed sheet shows. A refusal of one document names it
// (doctemplates.InDocument).
func (w *Writer) FillDocuments(ctx context.Context, d doctemplates.Document, docs []doctemplates.BoundDocument, background []byte, images map[string][]byte, preview bool) ([]byte, int, error) {
	p, err := w.fillPages(ctx, d, docs, background, images, preview)
	if err != nil {
		return nil, 0, err
	}
	// Somebody waits for it, so it takes a preview's slot: the exports always find one of their own.
	out, err := w.renderDocument(ctx, p, background, w.previews, w.cfg.Now())
	if err != nil {
		return nil, 0, err
	}
	return out, len(p.Pages), nil
}

// pictureWidth is about how many pixels a page is wide in a picture of it.
const pictureWidth = 900

// FillPicture is a PNG picture of one page of the preview of a document, as somebody sees it while filling it in: the page FillDocuments would
// give, from 1. It answers which page it is, the last one when there are fewer, and how many there are.
func (w *Writer) FillPicture(ctx context.Context, d doctemplates.Document, doc doctemplates.BoundDocument, background []byte, images map[string][]byte, at int) (png []byte, shown, pages int, err error) {
	if at < 1 {
		return nil, 0, 0, r.ErrInvalid
	}
	p, err := w.fillPages(ctx, d, []doctemplates.BoundDocument{doc}, background, images, true)
	if err != nil {
		return nil, 0, 0, err
	}
	pages = len(p.Pages)
	shown = min(at, pages)
	p.Pages = p.Pages[shown-1 : shown]
	pre, _ := d.PagePreset()
	p.PPI = min(max(int(pictureWidth*25.4/pre.Width), 100), 220)
	png, err = w.renderDocument(ctx, p, background, w.previews, w.cfg.Now())
	return png, shown, pages, err
}

func (w *Writer) fillPages(ctx context.Context, d doctemplates.Document, docs []doctemplates.BoundDocument, background []byte, images map[string][]byte, preview bool) (*page, error) {
	if !d.FilledIn() || len(docs) == 0 || len(docs) > doctemplates.MaxFillDocuments {
		return nil, r.ErrInvalid
	}
	m := newPlainMeasurer(w.fonts)
	c, lay := coded{mode: numberIssue, images: images}, issueLayoutWith
	if preview {
		c.mode, lay = numberPreview, layOutWith
	}
	p, err := joinPages(ctx, len(docs), func(n int) (*page, int, error) {
		p, err := lay(d, docs[n].Values, background, docs[n].Table, m, c)
		if err != nil {
			return nil, 0, &doctemplates.InDocument{Document: n, Err: err}
		}
		b, err := json.Marshal(p.Pages)
		return p, len(b), err
	})
	if err != nil {
		return nil, err
	}
	pre, _ := d.PagePreset()
	size, drop := fillMarkSize, fillMarkDrop
	if pre.Height-pre.Bottom < 10 {
		size, drop = fillMarkLabelSize, fillMarkLabelDrop
	}
	width, err := m.width(FillMark, size, false)
	if err != nil {
		return nil, err
	}
	for k := range p.Pages {
		p.Pages[k].Texts = append(p.Pages[k].Texts, glyph{X: pre.Left * mm, Baseline: pre.Bottom*mm + drop, Size: size, Width: width, Text: FillMark})
	}
	if !preview {
		p.Title, p.Banner = "Filled-in documents", banner{Size: bannerSize, Fill: stampFill}
	}
	return p, nil
}
