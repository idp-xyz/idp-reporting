package present_test

import (
	"testing"

	"idp.local/reporting/export/present"
	r "idp.local/reporting/reporting"
)

// sparse is a frozen snapshot some of whose values are absent (S26-B, ADR 0028 decision 1).
func sparse() r.Snapshot {
	none := r.NoValue()
	return r.Snapshot{
		Query: r.QuerySpec{Dimensions: []string{"region", "year"}, Metrics: []r.Ref{{ID: "amount", Version: "1"}}},
		Result: r.Result{
			Columns: []r.Column{{ID: "region", Label: "区域", Type: "string", Nullable: true}, {ID: "year", Label: "年", Type: "integer", Nullable: true}, {ID: "amount", Label: "金额", Type: "decimal", Scale: 2, Nullable: true, Aggregation: r.AggregateSum}},
			Rows:    [][]r.Cell{{none, r.Text("2026"), none}, {r.Text(""), none, r.Text("0.00")}, {r.Text("east"), r.Text("2025"), r.Text("1234.50")}, {none, none, none}, {r.Text("east"), none, none}},
			Totals:  map[string]r.Cell{"amount": r.Text("1234.50")},
		},
	}
}

// An absent value prints nothing, makes a group of its own that is not the empty text's, is left out of a subtotal, and is what a blank
// mark finds on a nullable column of any type. A subtotal whose values are all absent has no value: it is not a zero.
func TestAbsentValuesArePresentedAsNothing(t *testing.T) {
	p := present.Whole(sparse())
	p.SubtotalBy = "region"
	p.Marks = []r.Mark{{Column: "amount", When: r.WhenBlank, Mark: r.MarkWarn}, {Column: "amount", When: r.WhenNotEqual, Value: "0", Mark: r.MarkGood}, {Column: "region", When: r.WhenBlank, Mark: r.MarkNote}}
	table, e := present.Build(sparse(), p)
	if e != nil {
		t.Fatal(e)
	}
	type line struct{ region, year, amount, marks string }
	var got []line
	for _, row := range table.Rows {
		got = append(got, line{row.Cells[0].Text, row.Cells[1].Text, row.Cells[2].Text, row.Cells[0].Mark + "/" + row.Cells[2].Mark})
	}
	want := []line{
		{"", "2026", "", "note/warn"}, {"", "", "", "note/warn"}, {"小计", "", "", "/"},
		{"", "", "0.00", "note/"}, {"小计", "", "0.00", "/"},
		{"east", "2025", "1,234.50", "/good"}, {"east", "", "", "/warn"}, {"小计", "", "1,234.50", "/"},
	}
	if len(got) != len(want) {
		t.Fatalf("%d rows: %v", len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d: %+v, want %+v", i, got[i], want[i])
		}
	}
	// A total without a value is an empty cell of the total row, which is there.
	s := sparse()
	s.Result.Totals["amount"] = r.NoValue()
	if table, e = present.Build(s, present.Whole(s)); e != nil || len(table.Totals) != 3 || table.Totals[0].Text != present.TotalLabel || table.Totals[2] != (present.Cell{}) {
		t.Errorf("a total without a value: %+v %v", table, e)
	}
	// A blank mark on a number that is always there does not fit.
	s = sparse()
	s.Result.Columns[2].Nullable = false
	if e := p.Fits(s.Result.Columns, s.Query.Dimensions); e == nil {
		t.Error("a blank mark fits a numeric column that is not nullable")
	}
}

// The scope says the two operators in words, without a value.
func TestTheScopeSaysNullInWords(t *testing.T) {
	s := sparse()
	s.Query.Filters = []r.Filter{{Field: "amount", Operator: r.OpNotNull}, {Field: "region", Operator: r.OpNull}}
	scope, e := present.ScopeOf(s)
	if e != nil || len(scope.Filters) != 2 {
		t.Fatal(scope, e)
	}
	for i, want := range [][2]string{{"金额 有值", "金额 has a value"}, {"区域 没有值", "区域 has no value"}} {
		if f := scope.Filters[i]; f.Chinese() != want[0] || f.English() != want[1] || f.Value != "" {
			t.Errorf("%s / %s", f.Chinese(), f.English())
		}
	}
}
