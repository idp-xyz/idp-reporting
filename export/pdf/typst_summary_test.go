//go:build linux

package pdf

import (
	"bytes"
	"context"
	"errors"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	r "idp.local/reporting/reporting"
)

func keepPDF(t *testing.T, name string, pdf []byte) {
	t.Helper()
	if dir := os.Getenv("REPORTING_PDF_EVIDENCE"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, name+".pdf"), pdf, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// The real renderer: a small result with its rows, a large one without them, the same bytes every time, and what is refused.
func TestTypstPrintsSummaries(t *testing.T) {
	w := typstWriter(t, nil)
	ctx := context.Background()
	s, _, _ := sales(24)
	p := presentation()
	p.Columns, p.SubtotalBy, p.Marks = []r.PresentedColumn{{ID: "d0", Align: r.AlignLeft}, {ID: "d1", Align: r.AlignLeft}, {ID: "m0", Align: r.AlignRight}}, "", nil
	p.Summaries = []r.PresentedSummary{crossTab(), {Title: "按大区", Summary: r.Summary{Rows: []r.GroupBy{{Field: "d0"}}, Metrics: []string{"m0", "m1"}}, Labels: []string{""}, Metrics: []r.PresentedMetric{{}, {Label: "件数"}}, Count: "行数"}}
	small, err := w.WritePresented(ctx, s, p)
	if err != nil || !bytes.HasPrefix(small, []byte("%PDF-")) {
		t.Fatal(err)
	}
	if again, err := w.WritePresented(ctx, s, p); err != nil || !bytes.Equal(again, small) {
		t.Errorf("two renders with the same clock differ (%v)", err)
	}
	large := s
	large.Result.Rows, large.Result.Parts = [][]r.Cell{}, []r.PartRef{{Rows: len(s.Result.Rows), Bytes: 1, SHA256: strings.Repeat("0", 64)}}
	rows := func(yield func([][]r.Cell, error) bool) {
		for some := range slices.Chunk(s.Result.Rows, 7) {
			if !yield(some, nil) {
				return
			}
		}
	}
	write := func(p *r.Presentation, rows iter.Seq2[[][]r.Cell, error]) ([]byte, error) {
		var out bytes.Buffer
		err := w.WriteLarge(ctx, &out, large, p, rows)
		return out.Bytes(), err
	}
	alone, err := write(&p, rows)
	if err != nil || !bytes.HasPrefix(alone, []byte("%PDF-")) || bytes.Equal(alone, small) {
		t.Fatal(err)
	}
	keepPDF(t, "summaries", small)
	keepPDF(t, "summaries_large", alone)
	without := p.Clone()
	without.Summaries = nil
	for name, p := range map[string]*r.Presentation{"no presentation": nil, "no summary": &without} {
		if out, err := write(p, rows); !errors.Is(err, r.ErrTooLarge) || len(out) > 0 {
			t.Errorf("a large result with %s: %d bytes, %v", name, len(out), err)
		}
	}
	if out, err := write(&p, func(yield func([][]r.Cell, error) bool) { yield(nil, r.ErrUnavailable) }); !errors.Is(err, r.ErrUnavailable) || len(out) > 0 {
		t.Errorf("rows that do not come: %d bytes, %v", len(out), err)
	}
	// Rows that are not all there do not add up to the source's total.
	if out, err := write(&p, func(yield func([][]r.Cell, error) bool) { yield(s.Result.Rows[:70], nil) }); !errors.Is(err, r.ErrIntegrity) || len(out) > 0 {
		t.Errorf("rows that are missing: %d bytes, %v", len(out), err)
	}
}
