package pdf

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"time"

	"idp.local/reporting/doctemplates"
	r "idp.local/reporting/reporting"
)

// Prints (S32-A, docs/ADR_0034_DAILY_PRINTING.md): many documents of one template as one file, each laid out by itself as an issued document
// is, with the stamp of the print in the strip of every page. The pages are put one behind the other and drawn by one run of Typst.

// MaxPrintSize is the most the laid-out pages of one print may be, in bytes as the renderer is given them. The time and the memory of a
// render and the size of its file follow it, whatever the template is (docs/CAPACITY.md "Prints").
const MaxPrintSize = 12 << 20

// layOutPrinted lays out one document of a print and says how large it is.
func layOutPrinted(d doctemplates.Document, doc doctemplates.BoundDocument, background []byte, images map[string][]byte, m *measurer) (*page, int, error) {
	if e := doctemplates.Printable(d); e != nil {
		return nil, 0, e
	}
	p, e := issueLayoutWith(d, doc.Values, background, doc.Table, m, coded{mode: numberIssue, images: images})
	if e != nil {
		return nil, 0, e
	}
	b, e := json.Marshal(p.Pages)
	if e != nil {
		return nil, 0, e
	}
	return p, len(b), nil
}

// MeasureDocument is the layout of one document of a print without the render: how many pages it takes and how large they are, or why it
// cannot be printed. It refuses what PrintDocuments refuses for the document alone.
func (w *Writer) MeasureDocument(ctx context.Context, d doctemplates.Document, doc doctemplates.BoundDocument, background []byte, images map[string][]byte) (pages, size int, err error) {
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	p, size, err := layOutPrinted(d, doc, background, images, newPlainMeasurer(w.fonts))
	if err != nil {
		return 0, 0, err
	}
	if size > MaxPrintSize || len(p.Pages) > r.MaxIssuePages {
		return 0, 0, fmt.Errorf("pdf: a document is larger than a print may be: %w", r.ErrBudget)
	}
	return len(p.Pages), size, nil
}

// PrintDocuments renders the documents, one behind the other, as one file, and says how many pages it has. at is its creation date. It is
// refused as a whole when one of them cannot be laid out, and when they are too many or too large for one file (ErrBudget).
func (w *Writer) PrintDocuments(ctx context.Context, d doctemplates.Document, docs []doctemplates.BoundDocument, background []byte, images map[string][]byte, stamp string, at time.Time) ([]byte, int, error) {
	if !validIssueTime(at) {
		return nil, 0, r.ErrInvalid
	}
	whole, err := w.printPage(ctx, d, docs, background, images, stamp)
	if err != nil {
		return nil, 0, err
	}
	out, err := w.renderDocument(ctx, whole, background, nil, at)
	if err != nil {
		return nil, 0, err
	}
	return out, len(whole.Pages), nil
}

// printPage lays out the pages of a print.
func (w *Writer) printPage(ctx context.Context, d doctemplates.Document, docs []doctemplates.BoundDocument, background []byte, images map[string][]byte, stamp string) (*page, error) {
	if len(docs) == 0 || len(docs) > r.MaxPrintDocuments || !strings.HasPrefix(stamp, "PRINTED ") {
		return nil, r.ErrInvalid
	}
	m := newPlainMeasurer(w.fonts)
	whole, err := joinPages(ctx, len(docs), func(n int) (*page, int, error) { return layOutPrinted(d, docs[n], background, images, m) })
	if err != nil {
		return nil, err
	}
	if err := stampPage(whole, d, stamp, m); err != nil {
		return nil, err
	}
	whole.Title = "Printed documents"
	return whole, nil
}

// joinPages puts the pages of n documents one behind the other. They are refused when one of them is, and when they are more than one file may be.
func joinPages(ctx context.Context, n int, layOut func(n int) (*page, int, error)) (*page, error) {
	var whole *page
	total := 0
	for k := range n {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p, size, err := layOut(k)
		if err != nil {
			return nil, err
		}
		if whole == nil {
			whole = p
		} else {
			whole.Pages = append(whole.Pages, p.Pages...)
			if whole.Media == nil {
				whole.Media = p.Media
			} else {
				maps.Copy(whole.Media, p.Media)
			}
		}
		if total += size; total > MaxPrintSize || len(whole.Pages) > r.MaxPrintPages || len(p.Pages) > r.MaxIssuePages {
			return nil, fmt.Errorf("pdf: the documents are more than one print may be: %w", r.ErrBudget)
		}
	}
	return whole, nil
}
