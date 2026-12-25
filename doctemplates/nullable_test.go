package doctemplates_test

import (
	"errors"
	"slices"
	"testing"

	"idp.local/reporting/doctemplates"
	r "idp.local/reporting/reporting"
)

// The document templates over a snapshot some of whose values are absent (S26-B, ADR 0028 decision 1): the rows without a value in a
// group field are one group, a field prints nothing, a code is refused as an empty one is, a sum leaves an absent value out and prints
// nothing when every value is absent.
func TestATemplateOverAbsentValues(t *testing.T) {
	none := r.NoValue()
	s := orders(line("A", "甲", "n1", "1", "1.00"), line("", "乙", "n2", "2", "2.00"), line("A", "甲", "n3", "3", "3.00"), line("x", "丙", "n4", "4", "4.00"), line("x", "丙", "n5", "5", "5.00"))
	for i := range s.Result.Columns {
		s.Result.Columns[i].Nullable = true
	}
	s.Result.Rows[2][4] = none // an amount of A
	for _, i := range []int{3, 4} {
		s.Result.Rows[i] = []r.Cell{none, none, s.Result.Rows[i][2], s.Result.Rows[i][3], none}
	}
	d := invoice([]string{"order"})
	groups, e := doctemplates.Groups(d, s)
	if e != nil || len(groups) != 3 || !slices.Equal(groups[2].Key, []r.Cell{none}) || !slices.Equal(groups[2].Rows, []int{3, 4}) || !slices.Equal(groups[1].Key, r.Cells("")) {
		t.Fatal(groups, e)
	}
	if g, e := doctemplates.GroupByKey(d, s, []r.Cell{none}); e != nil || !slices.Equal(g.Rows, []int{3, 4}) {
		t.Errorf("the group by its null key: %v %v", g, e)
	}
	values, table, e := doctemplates.BindGroup(d, s, groups[0])
	if e != nil || values["e6"] != "1.00" || values["e7"] != "4" || table.Rows[1][2] != "" {
		t.Errorf("a group with an absent amount: %v %v %v", values, table, e)
	}
	values, table, e = doctemplates.BindGroup(d, s, groups[2])
	if e != nil || values["e1"] != "" || values["e2"] != "" || values["e6"] != "" || values["e7"] != "9" || len(table.Rows) != 2 {
		t.Errorf("the group without a value: %v %v %v", values, table, e)
	}
	// A field that has a value in one row and none in another is not one value, whatever it would print.
	mixed := s
	mixed.Result.Rows = slices.Clone(s.Result.Rows)
	mixed.Result.Rows[4] = slices.Clone(s.Result.Rows[4])
	mixed.Result.Rows[4][1] = r.Text("")
	if _, _, e := doctemplates.BindGroup(d, mixed, groups[2]); !errors.Is(e, r.ErrUnsupported) {
		t.Errorf("a field with a value beside none: %v", e)
	}
	// A code.
	coded := invoice([]string{"order"})
	coded.Schema = "2.1"
	coded.Bands.PageHeader.Elements[0] = doctemplates.Item{ID: "e1", Type: "barcode", Symbology: "code128", Source: "field", Field: "order", X: 0, Y: 0, Width: 100, Height: 8}
	if e := doctemplates.Validate(coded); e != nil {
		t.Fatal(e)
	}
	var refusal *doctemplates.Refusal
	if _, _, e := doctemplates.BindGroup(coded, s, groups[2]); !errors.As(e, &refusal) || refusal.Detail.Reason != doctemplates.ReasonNotCovered {
		t.Errorf("a code whose value is absent: %v", e)
	}
	// 1.x: a row's value, a total and a table.
	one := r.Snapshot{Owner: r.Owner{Integration: "source"}, Query: r.QuerySpec{Dataset: r.Ref{ID: "d", Version: "1"}, Dimensions: []string{"customer"}, Metrics: []r.Ref{{ID: "amount"}}},
		Result: r.Result{Columns: []r.Column{{ID: "customer", Label: "客户", Type: "string", Nullable: true}, {ID: "amount", Label: "金额", Type: "decimal", Scale: 2, Nullable: true, Aggregation: r.AggregateSum}}, Rows: [][]r.Cell{{r.Text("a"), none}}, Totals: map[string]r.Cell{"amount": none}}}
	if v, e := doctemplates.Bind(document(), one, 0); e != nil || v["n1"] != "" {
		t.Errorf("a row's absent value: %v %v", v, e)
	}
	total := document()
	total.Elements[0].Source = "total"
	if v, e := doctemplates.Bind(total, one, 0); e != nil || v["n1"] != "" {
		t.Errorf("an absent total: %v %v", v, e)
	}
	if data, e := doctemplates.BindTable(tableDocument(), one); e != nil || data.Rows[0][1] != "" || data.Totals["amount"] != "" {
		t.Errorf("a table: %v %v", data, e)
	}
}
