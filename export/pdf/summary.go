package pdf

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"iter"

	"idp.local/reporting/export/present"
	r "idp.local/reporting/reporting"
)

// The summaries of a report (S30-C, ADR 0036 decision 8) stand before its rows. Of a large result the file is of them alone: a million rows are
// for a workbook.

const (
	summarySize = 10.5
	rowsHeading = "明细"
	// rowsElsewhere ends the meta line of a file that leaves out the rows its report shows.
	rowsElsewhere = " · 只含汇总，逐行明细在工作簿里"
)

// summary is one of them as the template draws it: its name, what it is of, and its table, in parts when it is wider than the page.
type summary struct {
	Heading  any         `json:"heading"`
	Note     any         `json:"note"`
	Parts    []laidTable `json:"parts"`
	Footnote any         `json:"footnote,omitempty"`
}

// summariesOnly is what stands around the summaries of a file without rows.
func summariesOnly(s r.Snapshot, p r.Presentation) *shown {
	t := &shown{heading: printable(s.Query.Dataset.ID), footnote: printable(p.Footnote)}
	if s.Report != nil {
		t.meta = fmt.Sprintf(" · 报表 %s@%d", s.Report.ID, s.Report.Version)
	}
	if s.Result.Large() {
		t.meta += rowsElsewhere
	}
	if p.Title != "" {
		t.heading = printable(p.Title)
	}
	return t
}

// groupedTable is the table of a summary.
func groupedTable(g present.Grouping) *shown {
	t := &shown{heading: printable(g.Title), footnote: printable(g.Footnote), meta: printable(g.Caption)}
	for _, c := range g.Columns {
		t.header, t.numeric, t.align = append(t.header, printable(c.Header())), append(t.numeric, c.Numeric()), append(t.align, c.Align)
	}
	texts := func(cells []present.Cell) []string {
		out := make([]string, len(cells))
		for k, c := range cells {
			out[k] = printable(c.Text)
		}
		return out
	}
	for _, row := range g.Rows {
		t.rows, t.bold = append(t.rows, texts(row.Cells)), append(t.bold, row.Subtotal)
	}
	t.totalRow = texts(g.Totals)
	return t
}

// summary lays the table of a summary out in the width there is. A cross-tab that is wider than that is parted between two groups across, and
// every part has the groups of the rows again: a figure is read beside what it is of, and none is left out.
func (t *shown) summary(m *measurer, avail float64, g present.Grouping) (summary, error) {
	var out summary
	var err error
	if out.Heading, err = m.segment(t.heading, summarySize, true, avail); err != nil {
		return out, err
	}
	if out.Note, err = m.segment(t.meta, metaSize, false, avail); err != nil {
		return out, err
	}
	if t.footnote != "" {
		if out.Footnote, err = m.segment(t.footnote, metaSize, false, avail); err != nil {
			return out, err
		}
	}
	natural, least, err := t.extents(m)
	if err != nil {
		return out, err
	}
	natural = clampAll(natural, minColumn)
	keys := sum(natural[:g.Keys])
	for from := g.Keys; from < len(t.header); {
		to, width := from, keys
		for to < len(t.header) && (to == from || width+sum(natural[to:to+g.Width]) <= avail) {
			width += sum(natural[to : to+g.Width])
			to += g.Width
		}
		pick := func(v []float64) []float64 { return append(append([]float64{}, v[:g.Keys]...), v[from:to]...) }
		widths, err := fit(pick(natural), pick(least), avail)
		if err != nil {
			return out, err
		}
		part, err := t.part(g.Keys, from, to).lay(m, widths)
		if err != nil {
			return out, err
		}
		out.Parts = append(out.Parts, part)
		from = to
	}
	return out, nil
}

// part is the table with the columns of the groups and those between from and to.
func (t *shown) part(keys, from, to int) *shown {
	if from == keys && to == len(t.header) {
		return t
	}
	pick := func(v []string) []string { return append(append([]string{}, v[:keys]...), v[from:to]...) }
	out := &shown{header: pick(t.header), align: pick(t.align), bold: t.bold, totalRow: pick(t.totalRow)}
	out.numeric = append(append(out.numeric, t.numeric[:keys]...), t.numeric[from:to]...)
	for _, row := range t.rows {
		out.rows = append(out.rows, pick(row))
	}
	return out
}

// SummariesOnly implements reporting.SummaryFile.
func (w *Writer) SummariesOnly() {}

// WriteLarge implements reporting.LargeWriter: the summaries of a large result, without its rows.
func (w *Writer) WriteLarge(ctx context.Context, out io.Writer, s r.Snapshot, p *r.Presentation, rows iter.Seq2[[][]r.Cell, error]) error {
	if p == nil || len(p.Summaries) == 0 {
		return r.ErrTooLarge
	}
	summaries, err := present.NewSummaries(s, *p)
	if err != nil {
		return err
	}
	for some, err := range rows {
		if err == nil {
			err = summaries.Add(some)
		}
		if err != nil {
			return err
		}
	}
	alone := p.Clone()
	alone.Columns, alone.SubtotalBy, alone.Marks = nil, "", nil
	file, err := w.present(ctx, s, &alone, summaries)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, bytes.NewReader(file))
	return err
}

var _ r.SummaryFile = (*Writer)(nil)
