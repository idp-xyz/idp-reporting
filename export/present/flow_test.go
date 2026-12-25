package present_test

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	"idp.local/reporting/export/present"
	r "idp.local/reporting/reporting"
)

func flowed(t *testing.T, s r.Snapshot, p r.Presentation) *present.Table {
	t.Helper()
	bare := s
	bare.Result.Rows = nil
	f, e := present.NewFlow(bare, p)
	if e != nil {
		t.Fatal(e)
	}
	out := *f.Table
	for _, row := range s.Result.Rows {
		some, e := f.Add(row)
		if e != nil {
			t.Fatal(e)
		}
		out.Rows = append(out.Rows, some...)
	}
	out.Rows = append(out.Rows, f.End()...)
	return &out
}

func ordered(rows ...[]r.Cell) r.Snapshot {
	return r.Snapshot{Query: r.QuerySpec{Dimensions: []string{"group", "n"}, Metrics: []r.Ref{{ID: "amount", Version: "1"}, {ID: "highest", Version: "1"}}, Timezone: "UTC"}, Result: r.Result{
		Columns: []r.Column{{ID: "group", Label: "组", Type: "string", Nullable: true}, {ID: "n", Label: "号", Type: "integer"}, {ID: "amount", Label: "金额", Type: "decimal", Scale: 2, Nullable: true, Aggregation: r.AggregateSum}, {ID: "highest", Label: "最高", Type: "integer"}},
		Rows:    rows, Totals: map[string]r.Cell{"amount": r.Text("12.50"), "highest": r.Text("9")}}}
}

func rowOf(group r.Cell, n int, amount r.Cell) []r.Cell {
	return []r.Cell{group, r.Text(fmt.Sprint(n)), amount, r.Text(fmt.Sprint(n % 10))}
}

// Rows that come one after the other are shown as rows that are there all at once (S29-B): the same cells, the same subtotals in the same
// places, the rows without a group and the rows of the empty text as two groups.
func TestAFlowIsWhatTheTableIs(t *testing.T) {
	a, empty := r.Text("a"), r.Text("")
	s := ordered(rowOf(r.NoValue(), 1, r.Text("1.10")), rowOf(r.NoValue(), 2, r.Text("-3.00")), rowOf(empty, 3, r.NoValue()), rowOf(a, 4, r.Text("10000.05")), rowOf(a, 5, r.Text("0.95")), rowOf(r.Text("b"), 6, r.Text("2.00")))
	whole := present.Whole(s)
	grouped := whole
	grouped.Title, grouped.Footnote = "标题", "脚注"
	grouped.SubtotalBy = "group"
	grouped.Marks = []r.Mark{{Column: "amount", When: r.WhenLess, Value: "0", Mark: r.MarkBad}, {Column: "amount", When: r.WhenBlank, Mark: r.MarkNote}}
	for name, p := range map[string]r.Presentation{"whole": whole, "grouped": grouped} {
		want, e := present.Build(s, p)
		if e != nil {
			t.Fatal(e)
		}
		if got := flowed(t, s, p); !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n%+v\nwant\n%+v", name, got, want)
		}
	}
	got := flowed(t, s, grouped)
	var sums []string
	for _, row := range got.Rows {
		if row.Subtotal {
			sums = append(sums, row.Group+"="+row.Cells[2].Exact)
		}
	}
	if want := []string{"=-1.90", "=", "a=10001.00", "b=2.00"}; !reflect.DeepEqual(sums, want) {
		t.Errorf("the subtotals are %q, want %q", sums, want)
	}
	if none := flowed(t, ordered(), grouped); len(none.Rows) != 0 || none.Totals[2].Exact != "12.50" {
		t.Errorf("no rows: %+v", none)
	}
}

func TestAGroupThatComesBackEndsTheFlow(t *testing.T) {
	a, b := r.Text("a"), r.Text("b")
	s := ordered()
	p := present.Whole(s)
	p.SubtotalBy = "group"
	f, e := present.NewFlow(s, p)
	if e != nil {
		t.Fatal(e)
	}
	for i, g := range []r.Cell{a, a, b} {
		if _, e = f.Add(rowOf(g, i, r.Text("1.00"))); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = f.Add(rowOf(a, 4, r.Text("1.00"))); !errors.Is(e, r.ErrSubtotalOrder) {
		t.Errorf("a group that comes back: %v", e)
	}
	if _, e = f.Add(rowOf(b, 4, r.Text("1.00"))[1:]); !errors.Is(e, r.ErrIntegrity) {
		t.Errorf("a short row: %v", e)
	}
}
