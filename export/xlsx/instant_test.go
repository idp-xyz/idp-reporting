package xlsx_test

import (
	"context"
	"testing"

	"github.com/xuri/excelize/v2"
	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/export/xlsx"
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

// A column of instants is a column of date-time cells in the dataset's time, under a header that names the zone, with the exact texts beside
// it; the total of a metric that is no sum is the source's (S26-C, ADR 0028 decisions 2 and 3).
func TestAnInstantIsADateTimeCell(t *testing.T) {
	s := transit()
	s.Result.Rows[3] = append([]r.Cell{}, s.Result.Rows[3]...)
	s.Result.Rows[3][3] = r.Text("1899-12-31T00:00:00Z") // before a workbook's calendar
	p := r.Presentation{LayoutID: "0123456789abcdef0123456789abcdef", LayoutVersion: 1, SubtotalBy: "shipment.service_code", Columns: []r.PresentedColumn{
		{ID: "shipment.service_code", Align: r.AlignLeft},
		{ID: "shipment.picked_up_at", Align: r.AlignLeft},
		{ID: "shipment.delivered_at", Align: r.AlignLeft, Instant: r.InstantMinute},
		{ID: "shipment.pieces", Align: r.AlignRight},
		{ID: "shipment.transit_hours", Align: r.AlignRight},
	}}
	b, e := (xlsx.Writer{}).WritePresented(context.Background(), s, p)
	if e != nil {
		t.Fatal(e)
	}
	f := open(t, b)
	rows, e := f.GetRows("Data")
	if e != nil {
		t.Fatal(e)
	}
	want := [][]string{
		{"服务", "揽收时间（Asia/Shanghai）", "揽收时间（Asia/Shanghai）（精确）", "签收时间（Asia/Shanghai）", "签收时间（Asia/Shanghai）（精确）", "件数", "件数（精确）", "在途小时", "在途小时（精确）"},
		{"express", "2026-10-24 10:30:00", "2026-10-24T02:30:00Z", "2026-10-26 01:05", "2026-10-25T17:05:30Z", "12", "12", "38.6", "38.6"},
		{"express", "2026-10-24 23:59:59", "2026-10-24T15:59:59Z", "2026-10-26 18:00", "2026-10-26T10:00:00Z", "3", "3", "42.0", "42.0"},
		{"小计", "", "", "", "", "15", "15"},
		{"standard", "2026-10-25 00:00:00", "2026-10-24T16:00:00Z", "", "", "40", "40"},
		{"standard", "1899-12-31 08:05:43", "1899-12-31T00:00:00Z", "2026-10-26 11:00", "2026-10-26T03:00:00Z", "1", "1", "25.7", "25.7"},
		{"standard", "2026-10-26 08:10:00", "2026-10-26T00:10:00Z", "", "", "6", "6"},
		{"小计", "", "", "", "", "47", "47"},
	}
	for i := range want {
		for k, v := range want[i] {
			got := ""
			if k < len(rows[i]) {
				got = rows[i][k]
			}
			if got != v {
				t.Errorf("row %d cell %d: %q, want %q", i, k, got, v)
			}
		}
		if len(rows[i]) > len(want[i]) {
			t.Errorf("row %d has more: %q", i, rows[i])
		}
	}
	// The cell is a number of days, to the second, whatever it is shown to; the one before the calendar is a text and is counted.
	if v, _ := f.GetCellValue("Data", "D2", excelize.Options{RawCellValue: true}); len(v) < 7 || v[:7] != "46321.0" {
		t.Errorf("the raw cell: %q", v)
	}
	meta := metadata(t, f)
	if meta["inexact_cells"] != "1" || meta["timezone"] != "Asia/Shanghai" || meta["precision"] != xlsx.PrecisionNote+xlsx.InstantNote {
		t.Errorf("metadata: %v", meta)
	}
	totals, e := f.GetRows("Totals")
	if e != nil || totals[2][0] != "shipment.transit_hours" || totals[2][1] != "42.0" || totals[2][2] != "42.0" {
		t.Errorf("the totals: %v %v", totals, e)
	}
	// An instant as a metric: its total is shown as it is too.
	s = transit()
	s.Query.Dimensions, s.Query.Metrics = s.Query.Dimensions[:4], append([]r.Ref{{ID: "shipment.delivered_at", Version: "1"}}, s.Query.Metrics...)
	s.Result.Totals["shipment.delivered_at"] = r.Text("2026-10-26T10:00:00Z")
	if b, e = (xlsx.Writer{}).Write(context.Background(), s); e != nil {
		t.Fatal(e)
	}
	if totals, e = open(t, b).GetRows("Totals"); e != nil || totals[1][1] != "2026-10-26 18:00:00" || totals[1][2] != "2026-10-26T10:00:00Z" {
		t.Errorf("the total of a metric that is an instant: %v %v", totals, e)
	}
}
