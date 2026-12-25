package pdf

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"idp.local/reporting/export/present"
	r "idp.local/reporting/reporting"
)

// sales is a ledger of three regions by month, whose metrics may be added: the amount of region i in month m is 1000(i+1)+m and 0.50.
func sales(months int) (r.Snapshot, int, int) {
	var rows [][]string
	total, regions := 0, []string{"华东", "华南", "西北"}
	for i, region := range regions {
		for m := 1; m <= months; m++ {
			amount := 1000*(i+1) + m
			total += amount
			rows = append(rows, []string{region, fmt.Sprintf("%04d-%02d-15", 2025+(m-1)/12, (m-1)%12+1), fmt.Sprintf("%d.50", amount), "2.00"})
		}
	}
	s := table(2, 2, rows...)
	s.Result.Columns[0].Label, s.Result.Columns[1].Label, s.Result.Columns[1].Type = "大区", "发货日期", "date"
	s.Result.Columns[2].Aggregation, s.Result.Columns[3].Aggregation = r.AggregateSum, r.AggregateSum
	s.Result.Totals = r.CellTotals(map[string]string{"m0": fmt.Sprintf("%d.%02d", total+len(rows)/2, len(rows)%2*50), "m1": fmt.Sprintf("%d.00", 2*len(rows))})
	return s, total, len(rows)
}

func crossTab() r.PresentedSummary {
	return r.PresentedSummary{Title: "大区按月", Footnote: "金额不含税。", Summary: r.Summary{Rows: []r.GroupBy{{Field: "d0"}}, Across: &r.GroupBy{Field: "d1", By: r.PeriodMonth}, Metrics: []string{"m0"}}, Labels: []string{"", "月份"}, Metrics: []r.PresentedMetric{{}}}
}

func groupingsOf(t *testing.T, s r.Snapshot, p r.Presentation) []present.Grouping {
	t.Helper()
	of, err := present.NewSummaries(s, p)
	if err == nil {
		err = of.Add(s.Result.Rows)
	}
	if err != nil {
		t.Fatal(err)
	}
	groupings, err := of.Groupings(r.SummaryPages)
	if err != nil {
		t.Fatal(err)
	}
	return groupings
}

func flat(cells []any) []string {
	out := make([]string, len(cells))
	for i, c := range cells {
		out[i] = flatten(c)
	}
	return out
}

// A cross-tab wider than the page is parted between two months. Every part begins with the regions and has every line, and together the parts
// have every month once, in order, and the total at the end.
func TestAWideCrossTabIsParted(t *testing.T) {
	s, _, _ := sales(24)
	p := presentation()
	p.Columns, p.SubtotalBy, p.Marks = []r.PresentedColumn{{ID: "d0", Align: r.AlignLeft}, {ID: "m0", Align: r.AlignRight}}, "", nil
	p.Summaries = []r.PresentedSummary{crossTab()}
	d, err := buildTable(s, &p, groupingsOf(t, s, p), fakeMetrics(), created)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Summaries) != 1 || !d.Landscape || d.RowsHeading != "明细" || len(d.Rows) != 72 {
		t.Fatalf("%d summaries, landscape %v, heading %q, %d rows", len(d.Summaries), d.Landscape, d.RowsHeading, len(d.Rows))
	}
	one := d.Summaries[0]
	if one.Heading != "大区按月" || flatten(one.Note) != "按 大区 汇总，横向按 月份（按月）；数字是 金额0（CNY）。共 72 行。" || one.Footnote != "金额不含税。" || len(one.Parts) < 2 {
		t.Fatalf("heading %v, note %q, footnote %v, %d parts", one.Heading, one.Note, one.Footnote, len(one.Parts))
	}
	var months, first []string
	for i, part := range one.Parts {
		if width := sum(part.Widths); width > a4Long-2*marginX+0.01 {
			t.Errorf("part %d is %.2f points wide", i, width)
		}
		header := flat(part.Header)
		if header[0] != "大区" || len(part.Rows) != 3 || part.TotalRow == nil || len(part.Widths) != len(header) || len(part.Align) != len(header) {
			t.Fatalf("part %d: header %v, %d rows, total %v", i, header, len(part.Rows), part.TotalRow)
		}
		for j, region := range []string{"华东", "华南", "西北"} {
			if flatten(part.Rows[j][0]) != region || len(part.Rows[j]) != len(header) {
				t.Errorf("part %d, line %d: %v", i, j, flat(part.Rows[j]))
			}
		}
		months, first = append(months, header[1:]...), append(first, flat(part.Rows[0])[1:]...)
	}
	want, figures, sum := []string{}, []string{}, 0
	for m := 1; m <= 24; m++ {
		want = append(want, fmt.Sprintf("%d-%02d", 2025+(m-1)/12, (m-1)%12+1))
		figures = append(figures, fmt.Sprintf("1,%03d.50", m))
		sum += 1000 + m
	}
	// 24 times 0.50 is 12.
	want, figures = append(want, "合计"), append(figures, present.GroupDigits(fmt.Sprint(sum+12))+".00")
	if !slices.Equal(months, want) || !slices.Equal(first, figures) {
		t.Errorf("the parts have\n%v\n%v\nwant\n%v\n%v", months, first, want, figures)
	}
	// A narrow one is one part.
	few, _, _ := sales(3)
	if d, err = buildTable(few, &p, groupingsOf(t, few, p), fakeMetrics(), created); err != nil || len(d.Summaries[0].Parts) != 1 || d.Landscape {
		t.Errorf("three months: %d parts, landscape %v (%v)", len(d.Summaries[0].Parts), d.Landscape, err)
	}
}

func TestAFileOfSummariesAlone(t *testing.T) {
	s, _, _ := sales(3)
	p := r.Presentation{Title: "发货汇总", Footnote: "口径见手册。", Summaries: []r.PresentedSummary{
		{Title: "按大区、月份", Summary: r.Summary{Rows: []r.GroupBy{{Field: "d0"}, {Field: "d1", By: r.PeriodMonth}}, Metrics: []string{"m1"}}, Labels: []string{"", ""}, Metrics: []r.PresentedMetric{{Label: "件数"}}, Count: "行数"},
	}}
	d, err := buildTable(s, &p, groupingsOf(t, s, p), fakeMetrics(), created)
	if err != nil {
		t.Fatal(err)
	}
	if d.Header != nil || d.Empty || d.RowsHeading != "" || d.Heading != "发货汇总" || d.Footnote != "口径见手册。" || d.TotalRow != nil || d.TotalList != nil || strings.Contains(flatten(d.Meta), "只含汇总") {
		t.Fatalf("%+v", d)
	}
	part := d.Summaries[0].Parts[0]
	var got []string
	for _, row := range part.Rows {
		got = append(got, strings.Join(flat(row), "|"))
	}
	want := []string{"华东|2025-01|2.00|1", "华东|2025-02|2.00|1", "华东|2025-03|2.00|1", "华东|小计|6.00|3", "华南|2025-01|2.00|1", "华南|2025-02|2.00|1", "华南|2025-03|2.00|1", "华南|小计|6.00|3", "西北|2025-01|2.00|1", "西北|2025-02|2.00|1", "西北|2025-03|2.00|1", "西北|小计|6.00|3"}
	if !slices.Equal(got, want) || !slices.Equal(part.SubtotalRows, []int{3, 7, 11}) || !slices.Equal(flat(part.TotalRow), []string{"合计", "", "18.00", "9"}) {
		t.Errorf("%q\nsubtotals %v, total %v", got, part.SubtotalRows, part.TotalRow)
	}
	// Text the fonts do not have is refused wherever it stands in a summary.
	for name, change := range map[string]func(*r.PresentedSummary){
		"title":    func(v *r.PresentedSummary) { v.Title = "☃" },
		"footnote": func(v *r.PresentedSummary) { v.Footnote = "☃" },
		"key":      func(v *r.PresentedSummary) { v.Labels[1] = "☃" },
		"figure":   func(v *r.PresentedSummary) { v.Metrics[0].Label = "☃" },
	} {
		p := p.Clone()
		change(&p.Summaries[0])
		if _, err := buildTable(s, &p, groupingsOf(t, s, p), fakeMetrics('☃'), created); !errors.Is(err, r.ErrUnsupported) {
			t.Errorf("a %s the fonts do not have: %v", name, err)
		}
	}
}
