package present_test

import (
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/export/present"
	r "idp.local/reporting/reporting"
)

// transit is a frozen snapshot of the simulator's shipments in transit (S26-C): two columns of instants, a metric that is a sum and one that is
// not, whose total the source gave (the longest).
func transit() r.Snapshot {
	q := contractsim.TransitQuery()
	f := contractsim.Transit().Fixture()
	s := r.Snapshot{Owner: r.Owner{Integration: q.Integration}, Query: q, Result: r.Result{Columns: f.Dataset.Columns, Totals: r.CellTotals(map[string]string{"shipment.pieces": "62", "shipment.transit_hours": "42.0"}), Evidence: r.Evidence{DataClass: r.DataClassSimulator}, Completeness: "complete"}}
	for _, record := range f.Records {
		if record.Key != "secret" {
			s.Result.Rows = append(s.Result.Rows, record.Values)
		}
	}
	return s
}

// Instants are shown as Shanghai's time under a header that names the zone, whichever label it has; the exact text stays beside. A subtotal
// adds the pieces and nothing of the hours, whose total is the source's.
func TestInstantsAndMetricsThatAreNoSums(t *testing.T) {
	s := transit()
	p := r.Presentation{SubtotalBy: "shipment.service_code", Columns: []r.PresentedColumn{
		{ID: "shipment.transit_hours", Align: r.AlignRight},
		{ID: "shipment.service_code", Align: r.AlignLeft},
		{ID: "shipment.picked_up_at", Align: r.AlignLeft, Instant: r.InstantMinute},
		{ID: "shipment.delivered_at", Label: "签收", Align: r.AlignLeft},
		{ID: "shipment.pieces", Align: r.AlignRight},
	}}
	table, e := present.Build(s, p)
	if e != nil {
		t.Fatal(e)
	}
	for k, want := range []string{"在途小时", "服务", "揽收时间（Asia/Shanghai）", "签收（Asia/Shanghai）", "件数"} {
		if got := table.Columns[k].Header(); got != want {
			t.Errorf("header %d: %q, want %q", k, got, want)
		}
	}
	want := [][5]string{
		{"38.6", "express", "2026-10-24 10:30", "2026-10-26 01:05:30", "12"},
		{"42.0", "express", "2026-10-24 23:59", "2026-10-26 18:00:00", "3"},
		{"", "小计", "", "", "15"},
		{"", "standard", "2026-10-25 00:00", "", "40"},
		{"25.7", "standard", "2026-10-25 09:20", "2026-10-26 11:00:00", "1"},
		{"", "standard", "2026-10-26 08:10", "", "6"},
		{"", "小计", "", "", "47"},
	}
	if len(table.Rows) != len(want) {
		t.Fatalf("%d rows", len(table.Rows))
	}
	for i, row := range table.Rows {
		for k, cell := range row.Cells {
			if cell.Text != want[i][k] {
				t.Errorf("row %d column %d: %q, want %q", i, k, cell.Text, want[i][k])
			}
		}
	}
	if c := table.Rows[0].Cells[3]; c.Exact != "2026-10-25T17:05:30Z" {
		t.Errorf("the exact text: %q", c.Exact)
	}
	if c := table.Rows[2].Cells[0]; c != (present.Cell{}) {
		t.Errorf("a subtotal of a metric that is no sum: %+v", c)
	}
	if table.Totals[0].Text != "42.0" || table.Totals[4].Text != "62" || table.Totals[1].Text != present.TotalLabel {
		t.Errorf("the totals are the source's: %+v", table.Totals)
	}
	// Two instants of one minute are two groups: the rows are grouped by the frozen texts, not by what is shown.
	p = r.Presentation{SubtotalBy: "shipment.picked_up_at", Columns: []r.PresentedColumn{{ID: "shipment.picked_up_at", Align: r.AlignLeft, Instant: r.InstantDate}, {ID: "shipment.pieces", Align: r.AlignRight}}}
	if table, e = present.Build(s, p); e != nil || len(table.Rows) != 10 || table.Rows[0].Cells[0].Text != "2026-10-24" || table.Rows[2].Cells[0].Text != "2026-10-24" {
		t.Errorf("grouped by an instant: %v %v", table, e)
	}
	// A text that is no instant is a store that does not agree with itself.
	s.Result.Rows[0] = append([]r.Cell{}, s.Result.Rows[0]...)
	s.Result.Rows[0][3] = r.Text("2026-10-24 10:30")
	if _, e = present.Build(s, p); e == nil {
		t.Error("a malformed instant is printed")
	}
}

// The words of a filter on an instant say Shanghai's time, and name the zone; the exact value stays the query's.
func TestTheScopeSaysAnInstantInTheDatasetsZone(t *testing.T) {
	s := transit()
	s.Query.Filters = []r.Filter{
		{Field: "shipment.delivered_at", Operator: r.OpGe, Value: "2026-10-26T02:00:00Z"},
		{Field: "shipment.picked_up_at", Operator: r.OpBetween, Value: `["2026-10-23T16:00:00Z","2026-10-24T15:59:59Z"]`},
	}
	scope, e := present.ScopeOf(s)
	if e != nil {
		t.Fatal(e)
	}
	for i, want := range [][3]string{
		{"签收时间（Asia/Shanghai） 不小于 2026-10-26 10:00:00", "签收时间（Asia/Shanghai） is greater than or equal to 2026-10-26 10:00:00", "2026-10-26T02:00:00Z"},
		{"揽收时间（Asia/Shanghai） 介于 2026-10-24 00:00:00 和 2026-10-24 23:59:59 之间", "揽收时间（Asia/Shanghai） is between 2026-10-24 00:00:00 and 2026-10-24 23:59:59", `["2026-10-23T16:00:00Z","2026-10-24T15:59:59Z"]`},
	} {
		if f := scope.Filters[i]; f.Chinese() != want[0] || f.English() != want[1] || f.Value != want[2] {
			t.Errorf("filter %d: %q, %q, %q", i, f.Chinese(), f.English(), f.Value)
		}
	}
}

// A workbook's date-time cell holds the local time to the second, over the calendar a workbook has.
func TestAnInstantIsASerialNumberWhereAWorkbookHasOne(t *testing.T) {
	at := func(v string) time.Time { x, _ := time.Parse("2006-01-02 15:04:05", v); return x }
	for v, want := range map[string]float64{"1900-03-01 00:00:00": 61, "2026-10-26 00:00:00": 46321, "2026-10-26 18:00:00": 46321.75, "9999-12-31 00:00:00": 2958465} {
		if got, ok := present.ExcelInstant(at(v)); !ok || got != want {
			t.Errorf("%s is %v (%v), want %v", v, got, ok, want)
		}
	}
	for _, v := range []string{"1900-02-28 23:59:59", "0001-01-01 00:00:00"} {
		if _, ok := present.ExcelInstant(at(v)); ok {
			t.Errorf("%s is not a day a workbook counts", v)
		}
	}
	if _, ok := present.ExcelInstant(at("9999-12-31 23:59:59").Add(time.Second)); ok {
		t.Error("the year 10000")
	}
}
