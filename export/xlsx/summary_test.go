package xlsx_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"idp.local/reporting/export/xlsx"
	r "idp.local/reporting/reporting"
)

// The sheets of a report's summaries (S30-C). What a sheet has to say of the four rows of the ledger is worked out by hand.

func ledgerSummaries() []r.PresentedSummary {
	year := r.GroupBy{Field: "year"}
	return []r.PresentedSummary{
		{Title: "客户/年份: 金额", Footnote: "金额含税。", Summary: r.Summary{Rows: []r.GroupBy{{Field: "customer"}}, Across: &year, Metrics: []string{"amount"}}, Labels: []string{"客户名称", ""}, Metrics: []r.PresentedMetric{{}}, Chart: r.ChartBar},
		{Title: "明细数", Summary: r.Summary{Rows: []r.GroupBy{year, {Field: "customer"}}, Metrics: []string{"count"}}, Labels: []string{"", ""}, Metrics: []r.PresentedMetric{{Label: "笔"}}, Count: "行数"},
		{Title: "Data", Summary: r.Summary{Rows: []r.GroupBy{{Field: "customer"}}, Top: 1, Order: &r.SummaryOrder{By: r.OrderByCount, Direction: "desc"}}, Labels: []string{""}, Count: "行数", Chart: r.ChartPie},
	}
}

func textOf(t *testing.T, f *excelize.File, sheet string) string {
	t.Helper()
	rows, e := f.GetRows(sheet)
	if e != nil {
		t.Fatal(e)
	}
	var b strings.Builder
	for _, row := range rows {
		b.WriteString(strings.Join(row, " | ") + "\n")
	}
	return b.String()
}

func TestTheSheetsOfTheSummaries(t *testing.T) {
	s, p := ledger(), ledgerPresentation()
	p.Summaries = ledgerSummaries()
	small, e := xlsx.Writer{}.WritePresented(context.Background(), s, p)
	if e != nil {
		t.Fatal(e)
	}
	f := open(t, small)
	if got, want := f.GetSheetList(), []string{"客户_年份_ 金额", "明细数", "Data (2)", "Data", "Totals", "Metadata"}; !slices.Equal(got, want) || f.GetActiveSheetIndex() != 0 {
		t.Fatalf("the sheets: %q, on %d", got, f.GetActiveSheetIndex())
	}
	for sheet, want := range map[string]string{
		"客户_年份_ 金额": `客户/年份: 金额
按 客户名称 汇总，横向按 年份；数字是 金额（CNY）。共 4 行。

客户名称 | 2025 | 2026 | 合计
=SUM(A1) | 0.00 |  | 0.00
乙 |  | -0.24 | -0.24
甲 | 9,007,199,254,740,993.01 | 100.25 | 9,007,199,254,741,093.26
合计 | 9,007,199,254,740,993.01 | 100.01 | 9,007,199,254,741,093.02

金额含税。
`,
		"明细数": `明细数
按 年份、客户 汇总。共 4 行。

年份 | 客户 | 笔 | 行数
2025 | =SUM(A1) | 1 | 1
2025 | 甲 | 9,007,199,254,740,993 | 1
2025 | 小计 | 9,007,199,254,740,994 | 2
2026 | 乙 | 0 | 1
2026 | 甲 | 3 | 1
2026 | 小计 | 3 | 2
合计 |  | 9,007,199,254,740,997 | 4
`,
		"Data (2)": `Data
按 客户 汇总。共 4 行。

客户 | 行数
甲 | 2
其余 2 项 | 2
合计 | 4
`,
	} {
		if got := textOf(t, f, sheet); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", sheet, got, want)
		}
	}
	// A figure that survives a float64 is a number, one that does not is a text, and nothing is a formula.
	for ref, want := range map[string]excelize.CellType{"C6": excelize.CellTypeUnset, "B7": excelize.CellTypeSharedString} {
		if got, e := f.GetCellType("客户_年份_ 金额", ref); e != nil || got != want {
			t.Errorf("%s is of type %v, not %v (%v)", ref, got, want, e)
		}
	}
	if formula, _ := f.GetCellFormula("客户_年份_ 金额", "A5"); formula != "" {
		t.Errorf("a customer's name became the formula %s", formula)
	}
	metadata := textOf(t, f, "Metadata")
	for _, want := range []string{"summary_1 | 客户_年份_ 金额 | rows | customer | across | year | metrics | amount\n", "summary_2 | 明细数 | rows | year, customer | across |  | metrics | count\n", "summary_3 | Data (2) | rows | customer"} {
		if !strings.Contains(metadata, want) {
			t.Errorf("the metadata do not have %q:\n%s", want, metadata)
		}
	}
	// The charts are over the cells of their own sheet.
	for part, want := range map[string][]string{
		"xl/charts/chart1.xml": {"<c:barChart>", "'客户_年份_ 金额'!$A$5:$A$7", "'客户_年份_ 金额'!$B$5:$B$7", "'客户_年份_ 金额'!$C$5:$C$7"},
		"xl/charts/chart2.xml": {"<c:pieChart>", "'Data (2)'!$A$5:$A$6", "'Data (2)'!$B$5:$B$6"},
	} {
		got := strings.ReplaceAll(strings.ReplaceAll(partOf(t, small, part), "&#39;", "'"), "<barChart>", "<c:barChart>")
		got = strings.ReplaceAll(got, "<pieChart>", "<c:pieChart>")
		for _, text := range want {
			if !strings.Contains(got, text) {
				t.Errorf("%s does not have %s:\n%.600s", part, text, got)
			}
		}
		if strings.Contains(got, "$D$5") {
			t.Errorf("%s draws the total beside its parts", part)
		}
	}
	for range 5 {
		if again, e := (xlsx.Writer{}).WritePresented(context.Background(), s, p); e != nil || !bytes.Equal(again, small) {
			t.Fatalf("the same workbook is other bytes (%v)", e)
		}
	}
	// Without summaries the workbook is the one it was (its Data sheet is the one there is now).
	plain, _ := xlsx.Writer{}.WritePresented(context.Background(), s, ledgerPresentation())
	if a, b := textOf(t, open(t, plain), "Data"), textOf(t, f, "Data"); a != b {
		t.Errorf("the rows are\n%s\nand were\n%s", b, a)
	}
}

// A chart of a wide cross-tab draws the first twelve groups across; the sheet has all of them.
func TestTheChartOfAWideCrossTab(t *testing.T) {
	s := ledger()
	s.Result.Rows = nil
	for i := range 14 {
		s.Result.Rows = append(s.Result.Rows, r.Cells("甲", fmt.Sprint(2001+i), "1.00", "1"))
	}
	s.Result.Totals = r.CellTotals(map[string]string{"amount": "14.00", "count": "14"})
	b, e := xlsx.Writer{}.WritePresented(context.Background(), s, r.Presentation{Title: "x", Summaries: ledgerSummaries()[:1]})
	if e != nil {
		t.Fatal(e)
	}
	chart := partOf(t, b, "xl/charts/chart1.xml")
	if n := strings.Count(chart, "<c:ser>") + strings.Count(chart, "<ser>"); n != 12 || !strings.Contains(chart, "$M$5") || strings.Contains(chart, "$N$5") {
		t.Errorf("%d series:\n%.800s", n, chart)
	}
	f := open(t, b)
	if got, _ := f.GetCellValue(f.GetSheetName(0), "O4"); got != "2014" {
		t.Errorf("the last heading across is %q", got)
	}
}

// The workbook of a large result has the sheets that the same rows make when they are few, and every part once.
func TestTheSummariesOfALargeResultAreThoseOfASmallOne(t *testing.T) {
	s := ledger()
	slices.SortStableFunc(s.Result.Rows, func(a, b []r.Cell) int { return strings.Compare(a[0].Text(), b[0].Text()) })
	with := ledgerPresentation()
	with.Summaries = ledgerSummaries()
	plain := with.Clone()
	plain.Summaries = plain.Summaries[1:2] // no chart
	alone := r.Presentation{Title: "只有汇总", Summaries: ledgerSummaries()}
	for name, p := range map[string]r.Presentation{"with charts": with, "without": plain, "without rows": alone} {
		small, e := xlsx.Writer{}.WritePresented(context.Background(), s, p)
		if e != nil {
			t.Fatal(name, e)
		}
		a, b := open(t, small), open(t, writeLarge(t, s, &p, 2))
		if !slices.Equal(a.GetSheetList(), b.GetSheetList()) || slices.Contains(b.GetSheetList(), "Data") != (len(p.Columns) > 0) {
			t.Errorf("%s: %q and %q", name, a.GetSheetList(), b.GetSheetList())
		}
		for _, sheet := range a.GetSheetList() {
			if x, y := textOf(t, a, sheet), textOf(t, b, sheet); x != y {
				t.Errorf("%s, %s:\n%s\nand\n%s", name, sheet, x, y)
			}
		}
		large := writeLarge(t, s, &p, 3)
		for i := range strings.Count(partOf(t, small, "[Content_Types].xml"), "/xl/charts/chart") {
			part := fmt.Sprintf("xl/charts/chart%d.xml", i+1)
			if partOf(t, small, part) != partOf(t, large, part) {
				t.Errorf("%s: %s is another", name, part)
			}
		}
		if partOf(t, small, "[Content_Types].xml") != partOf(t, large, "[Content_Types].xml") {
			t.Errorf("%s: other parts are listed", name)
		}
	}
}

func TestSummariesThatCannotBeWritten(t *testing.T) {
	s, p := ledger(), ledgerPresentation()
	slices.SortStableFunc(s.Result.Rows, func(a, b []r.Cell) int { return strings.Compare(a[0].Text(), b[0].Text()) })
	p.Summaries = ledgerSummaries()
	s.Result.Totals["amount"] = r.Text("1.00") // not what the rows add up to
	if _, e := (xlsx.Writer{}).WritePresented(context.Background(), s, p); !errors.Is(e, r.ErrIntegrity) {
		t.Errorf("groups that are not the total: %v", e)
	}
	bare, rows := parted(s, 2)
	if e := (xlsx.Writer{}).WriteLarge(context.Background(), &bytes.Buffer{}, bare, &p, rows); !errors.Is(e, r.ErrIntegrity) {
		t.Errorf("groups that are not the total, large: %v", e)
	}
	other := ledger()
	other.Result.Columns[2].Aggregation = r.AggregateNone
	if _, e := (xlsx.Writer{}).WritePresented(context.Background(), other, p); !errors.Is(e, r.ErrIntegrity) {
		t.Errorf("a frozen summary of what may not be added: %v", e)
	}
	broken := func(yield func([][]r.Cell, error) bool) { yield(nil, r.ErrUnavailable) }
	for _, columns := range [][]r.PresentedColumn{p.Columns, nil} {
		p := p.Clone()
		if p.Columns = columns; columns == nil {
			p.SubtotalBy, p.Marks = "", nil
		}
		if e := (xlsx.Writer{}).WriteLarge(context.Background(), &bytes.Buffer{}, bare, &p, iter.Seq2[[][]r.Cell, error](broken)); !errors.Is(e, r.ErrUnavailable) {
			t.Errorf("rows that do not come: %v", e)
		}
	}
}

// The names of sheets are those a spreadsheet takes, each its own.
func TestTheNamesOfTheSheets(t *testing.T) {
	long := strings.Repeat("客", 40)
	s, p := ledger(), r.Presentation{Title: "x"}
	for _, title := range []string{long, long, "a[b]*?", "'quoted'", "totals", "TOTALS", strings.Repeat("🚚", 20), "History", "' '"} {
		p.Summaries = append(p.Summaries, r.PresentedSummary{Title: title, Summary: r.Summary{Rows: []r.GroupBy{{Field: "year"}}}, Labels: []string{""}, Count: "行数"})
	}
	b, e := xlsx.Writer{}.WritePresented(context.Background(), s, p)
	if e != nil {
		t.Fatal(e)
	}
	want := []string{strings.Repeat("客", 31), strings.Repeat("客", 27) + " (2)", "a_b___", "quoted", "totals (2)", "TOTALS (3)", strings.Repeat("🚚", 15), "History (2)", "Summary", "Totals", "Metadata"}
	if got := open(t, b).GetSheetList(); !slices.Equal(got, want) {
		t.Errorf("%q\nwant %q", got, want)
	}
}
