package pdf

import (
	"errors"
	"slices"
	"testing"

	"idp.local/reporting/doctemplates"
	"idp.local/reporting/export/present"
	r "idp.local/reporting/reporting"
)

// The PDF prints nothing for an absent value, in the plain table and through a presentation (S26-B, ADR 0028 decision 1).
func TestAnAbsentValueIsPrintedAsNothing(t *testing.T) {
	s := table(2, 1, []string{"甲", "乙", "100.25"}, []string{"丙", "丁", "-0.24"})
	for j := range s.Result.Columns {
		s.Result.Columns[j].Nullable = true
		s.Result.Rows[1][j] = r.NoValue()
	}
	s.Result.Totals["m0"] = r.NoValue()
	plain, e := plainTable(s)
	if e != nil {
		t.Fatal(e)
	}
	presented, e := presentedTable(s, present.Whole(s))
	if e != nil {
		t.Fatal(e)
	}
	for name, shown := range map[string]*shown{"plain": plain, "presented": presented} {
		if !slices.Equal(shown.rows[1], []string{"", "", ""}) || shown.totalRow[2] != "" || shown.rows[0][2] != "100.25" {
			t.Errorf("%s: %q, total %q", name, shown.rows, shown.totalRow)
		}
	}
	if _, e := build(s, fakeMetrics(), created); e != nil {
		t.Error(e)
	}
}

// A document's table: the carried sums leave an absent amount out, print nothing while every amount so far is absent, and agree with the
// snapshot's total, which has no value when none of its amounts has. A zero in the place of that total is another total.
func TestADocumentTableSumsWhatIsThere(t *testing.T) {
	data := func(total string, amounts ...string) *doctemplates.TableData {
		d := &doctemplates.TableData{Columns: []r.Column{{ID: "customer", Label: "客户", Type: "string"}, {ID: "amount", Label: "金额", Type: "decimal", Scale: 2, Nullable: true, Aggregation: r.AggregateSum}}, Metric: []bool{false, true}, Totals: map[string]string{"amount": total}}
		for _, v := range amounts {
			d.Rows = append(d.Rows, []string{"甲", v})
		}
		return d
	}
	spec := tableSpec{size: 10, full: true, left: 10 * mm, top: 60 * mm, width: 190, height: 100, columns: []specColumn{{field: "customer", width: 90}, {field: "amount", width: 100}}}
	for name, c := range map[string]struct {
		data *doctemplates.TableData
		want []string
		zero string
		err  error
	}{
		"some":                     {data("1234.50", "", "1234.50", ""), []string{"", "1,234.50", "1,234.50"}, "", nil},
		"none":                     {data("", "", ""), []string{"", ""}, "", nil},
		"no rows, no total":        {data(""), []string{}, "", nil},
		"no rows, a zero":          {data("0.00"), []string{}, "", nil},
		"none, and a zero":         {data("0.00", "", ""), nil, "", r.ErrIntegrity},
		"some, and no total":       {data("", "1.00", ""), nil, "", r.ErrIntegrity},
		"a zero that is there":     {data("0.00", "0.00", ""), []string{"0.00", "0.00"}, "", nil},
		"a total that is not them": {data("2.00", "1.00", ""), nil, "", r.ErrIntegrity},
	} {
		_, running, zero, e := newTableLayout(spec, c.data, fakeMetrics())
		if !errors.Is(e, c.err) || (c.err == nil && e != nil) {
			t.Errorf("%s: %v, want %v", name, e, c.err)
			continue
		}
		if e != nil {
			continue
		}
		got := []string{}
		for _, row := range running {
			got = append(got, row[1])
		}
		if !slices.Equal(got, c.want) || zero[1] != c.zero {
			t.Errorf("%s: running %q, zero %q", name, got, zero[1])
		}
	}
}
