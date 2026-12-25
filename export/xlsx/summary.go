package xlsx

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"

	"idp.local/reporting/export/present"
	r "idp.local/reporting/reporting"
)

// The sheets of a report's summaries (S30-C, ADR 0036 decision 8) stand before the rows, one each: the title, what the rows are grouped by,
// the headings, a row for every group with its subtotals, and the total. A figure is a number when a spreadsheet shows every digit of it, and its
// text otherwise: there is no second column of exact texts beside it, as the Data sheet has, to read the rest from. A chart is the program's own,
// over the cells of the sheet, and changes with them.
//
// A workbook whose presentation has summaries and no columns has no Data sheet.

const (
	summaryHead = 4   // the row of the headings: title, caption and an empty row before it
	chartPoints = 200 // the groups a chart shows at most, the first ones
	chartSeries = 12  // and the groups across
	// SummaryKey is the Metadata row of a summary: `summary_<i> | <sheet> | rows | <fields> | across | <field> | metrics | <metrics>`.
	SummaryKey = "summary_"
)

// openSummaries makes the sheets of the summaries, empty and in their places, so that the parts of the package are known before the first row.
func (b *book) openSummaries() error {
	taken := map[string]bool{"data": true, "totals": true, "metadata": true, "history": true}
	for _, v := range b.p.Summaries {
		name := sheetName(v.Title, taken)
		if _, e := b.f.NewSheet(name); e != nil {
			return e
		}
		if e := b.f.MoveSheet(name, "Data"); e != nil {
			return e
		}
		b.summaries = append(b.summaries, name)
	}
	if len(b.summaries) == 0 {
		return nil
	}
	if len(b.p.Columns) == 0 {
		if e := b.f.DeleteSheet("Data"); e != nil {
			return e
		}
	}
	first, e := b.f.GetSheetIndex(b.summaries[0])
	if e != nil {
		return e
	}
	b.f.SetActiveSheet(first)
	return nil
}

// sheetName is the title as the name of a sheet: at most 31 characters, none of those the format forbids, and none that is taken.
func sheetName(title string, taken map[string]bool) string {
	clean := strings.Map(func(ch rune) rune {
		if strings.ContainsRune(`:\/?*[]`, ch) {
			return '_'
		}
		return ch
	}, title)
	clean = strings.TrimSpace(strings.Trim(strings.TrimSpace(clean), "'"))
	if clean == "" {
		clean = "Summary"
	}
	cut := func(s string, n int) string {
		// The format counts UTF-16 units.
		for units := 0; ; {
			for i, ch := range s {
				if units++; ch > 0xFFFF {
					units++
				}
				if units > n {
					return strings.TrimRight(s[:i], " '")
				}
			}
			return s
		}
	}
	name := cut(clean, excelize.MaxSheetNameLength)
	for i := 2; taken[strings.ToLower(name)]; i++ {
		suffix := " (" + strconv.Itoa(i) + ")"
		name = cut(clean, excelize.MaxSheetNameLength-len(suffix)) + suffix
	}
	taken[strings.ToLower(name)] = true
	return name
}

// figure is a cell of a summary: a number or an instant when a workbook can hold it, else its text.
func (b *book) figure(c present.Column, v present.Cell, bold bool) (cell, error) {
	switch {
	case v.Exact != "" && c.Clock != nil:
		return b.instant(v.Exact, v.Text, c.Clock, c.Form, bold, "")
	case v.Exact != "" && c.Numeric() && significant(v.Exact) > spreadsheetDigits:
		b.inexact++
	case v.Exact != "" && c.Numeric():
		return b.number(v.Exact, c.Source.Scale, c.Format, bold, "")
	}
	return cell{text: v.Text, style: styleKey{bold: bold}}, nil
}

// spreadsheetDigits is how many significant digits a spreadsheet shows of a number; it shows zeros for the others.
const spreadsheetDigits = 15

func significant(exact string) int {
	digits := strings.TrimLeft(strings.Replace(strings.TrimPrefix(exact, "-"), ".", "", 1), "0")
	return len(strings.TrimRight(digits, "0"))
}

// putSummaries writes the sheets of the summaries.
func (b *book) putSummaries(groupings []present.Grouping) error {
	for i, g := range groupings {
		if e := b.summary(b.summaries[i], b.p.Summaries[i], g); e != nil {
			return e
		}
	}
	return nil
}

func (b *book) summary(sheet string, p r.PresentedSummary, g present.Grouping) error {
	for _, text := range []string{g.Title, g.Caption, g.Footnote} {
		if utf8.RuneCountInString(text) > excelize.TotalCellChars {
			return fmt.Errorf("xlsx: a text of a summary is longer than a cell holds: %w", r.ErrUnsupported)
		}
	}
	if e := b.put(sheet, "A1", cell{text: g.Title, style: styleKey{bold: true}}); e != nil {
		return e
	}
	if e := b.put(sheet, "A2", cell{text: g.Caption}); e != nil {
		return e
	}
	row := func(n int, cells []present.Cell, bold bool) error {
		if e := b.ctx.Err(); e != nil {
			return e
		}
		for k, v := range cells {
			name, e := excelize.CoordinatesToCellName(k+1, n)
			if e != nil {
				return e
			}
			shown, e := b.figure(g.Columns[k], v, bold)
			if e != nil {
				return e
			}
			if e = b.put(sheet, name, shown); e != nil {
				return e
			}
		}
		return nil
	}
	head := make([]string, len(g.Columns))
	for k, c := range g.Columns {
		head[k] = c.Header()
	}
	if e := b.putText(sheet, summaryHead, head); e != nil {
		return e
	}
	for i, line := range g.Rows {
		if e := row(summaryHead+1+i, line.Cells, line.Subtotal); e != nil {
			return e
		}
	}
	last := summaryHead + 1 + len(g.Rows)
	if e := row(last, g.Totals, true); e != nil {
		return e
	}
	if g.Footnote != "" {
		if e := b.put(sheet, "A"+strconv.Itoa(last+2), cell{text: g.Footnote}); e != nil {
			return e
		}
	}
	if e := b.dressSheet(sheet, summaryHead, len(g.Columns)); e != nil {
		return e
	}
	if p.Chart == "" || len(g.Rows) == 0 {
		return nil
	}
	return b.chart(sheet, p, g)
}

// chart draws the first metric, or the number of rows, of every group, and of a cross-tab a series for each group across.
func (b *book) chart(sheet string, p r.PresentedSummary, g present.Grouping) error {
	from, to := summaryHead+1, summaryHead+min(len(g.Rows), chartPoints)
	quoted := "'" + strings.ReplaceAll(sheet, "'", "''") + "'!"
	column := func(k int) (string, error) { return excelize.ColumnNumberToName(k + 1) }
	keys, e := column(0)
	if e != nil {
		return e
	}
	kind := map[string]excelize.ChartType{r.ChartBar: excelize.Col, r.ChartLine: excelize.Line, r.ChartPie: excelize.Pie}[p.Chart]
	drawn := []int{len(g.Columns) - g.Width} // the first figure over everything across
	if p.Summary.Across != nil {
		drawn = nil
		for k := g.Keys; k < len(g.Columns)-g.Width && len(drawn) < chartSeries; k += g.Width {
			drawn = append(drawn, k)
		}
	}
	chart := &excelize.Chart{Type: kind, Title: excelize.ChartTitle{Paragraph: []excelize.RichTextRun{{Text: g.Title}}}, Legend: excelize.ChartLegend{Position: "bottom"}, Dimension: excelize.ChartDimension{Width: 720, Height: 360}}
	if len(drawn) == 1 && p.Chart != r.ChartPie {
		chart.Legend.Position = "none"
	}
	for _, k := range drawn {
		name, e := column(k)
		if e != nil {
			return e
		}
		chart.Series = append(chart.Series, excelize.ChartSeries{
			Name:       fmt.Sprintf("%s$%s$%d", quoted, name, summaryHead),
			Categories: fmt.Sprintf("%s$%s$%d:$%s$%d", quoted, keys, from, keys, to),
			Values:     fmt.Sprintf("%s$%s$%d:$%s$%d", quoted, name, from, name, to),
		})
	}
	beside, e := excelize.CoordinatesToCellName(len(g.Columns)+2, summaryHead)
	if e != nil {
		return e
	}
	if e = b.f.AddChart(sheet, beside, chart); e != nil {
		return e
	}
	// With a drawing the library lists the kinds of pictures there could be, in another order every time. There are none, and the same
	// workbook is the same bytes.
	types := b.f.ContentTypes
	kept := types.Defaults[:0]
	for _, v := range types.Defaults {
		if v.Extension == "rels" || v.Extension == "xml" {
			kept = append(kept, v)
		}
	}
	types.Defaults = kept
	return nil
}

// summaryRows are the Metadata rows that say what each summary is of.
func (b *book) summaryRows() [][]string {
	of := func(g r.GroupBy) string {
		if g.By == "" {
			return g.Field
		}
		return g.Field + ":" + g.By
	}
	var out [][]string
	for i, v := range b.p.Summaries {
		var rows []string
		for _, g := range v.Summary.Rows {
			rows = append(rows, of(g))
		}
		across := ""
		if v.Summary.Across != nil {
			across = of(*v.Summary.Across)
		}
		out = append(out, []string{SummaryKey + strconv.Itoa(i+1), b.summaries[i], "rows", strings.Join(rows, ", "), "across", across, "metrics", strings.Join(v.Summary.Metrics, ", ")})
	}
	return out
}

// charts says whether a presentation's workbook has charts, whose parts have to be known before the rows are written.
func charts(p r.Presentation) bool {
	return slices.ContainsFunc(p.Summaries, func(v r.PresentedSummary) bool { return v.Chart != "" })
}
