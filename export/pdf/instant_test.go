package pdf

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/doctemplates"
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

// The PDF prints instants in the dataset's time under a header that names the zone, with a layout and without one (S26-C).
func TestInstantsInAnExport(t *testing.T) {
	s := transit()
	plain, e := plainTable(s)
	if e != nil {
		t.Fatal(e)
	}
	if plain.header[3] != "揽收时间（Asia/Shanghai）" || !slices.Equal(plain.rows[0], []string{"TR-1", "express", "US", "2026-10-24 10:30:00", "2026-10-26 01:05:30", "12", "38.6"}) || plain.rows[2][4] != "" || plain.numeric[3] {
		t.Errorf("plain: %q %q", plain.header, plain.rows[0])
	}
	if !slices.Equal(plain.totalRow, []string{"合计", "", "", "", "", "62", "42.0"}) {
		t.Errorf("the total row: %q", plain.totalRow)
	}
	shown, e := presentedTable(s, r.Presentation{Columns: []r.PresentedColumn{{ID: "shipment.no", Align: r.AlignLeft}, {ID: "shipment.delivered_at", Label: "签收", Align: r.AlignLeft, Instant: r.InstantDate}, {ID: "shipment.picked_up_at", Align: r.AlignLeft, Instant: r.InstantMinute}}})
	if e != nil {
		t.Fatal(e)
	}
	if !slices.Equal(shown.header, []string{"运单号", "签收（Asia/Shanghai）", "揽收时间（Asia/Shanghai）"}) || !slices.Equal(shown.rows[0], []string{"TR-1", "2026-10-26", "2026-10-24 10:30"}) {
		t.Errorf("presented: %q %q", shown.header, shown.rows[0])
	}
	if _, e := build(s, fakeMetrics(), created); e != nil {
		t.Error(e)
	}
}

// A document's table carries and adds the metrics their source declares sums, and no other: its total row says the source's own figure of a
// metric that is not one, where there is one, and it is not held to the sum of the rows.
func TestADocumentTableAddsOnlyDeclaredSums(t *testing.T) {
	data := &doctemplates.TableData{Columns: []r.Column{{ID: "no", Label: "运单号", Type: "string"}, {ID: "pieces", Label: "件数", Type: "integer", Aggregation: r.AggregateSum}, {ID: "rate", Label: "单价", Type: "decimal", Scale: 2, Aggregation: r.AggregateNone}, {ID: "legacy", Label: "旧指标", Type: "integer"}},
		Metric: []bool{false, true, true, true}, Totals: map[string]string{"pieces": "4000", "rate": "1234.50"}}
	for i := 0; i < 40; i++ {
		data.Rows = append(data.Rows, []string{"TR", "100", "7.25", "5"})
	}
	spec := tableSpec{size: 10, full: true, left: 10 * mm, top: 60 * mm, width: 190, height: 100, columns: []specColumn{{field: "no", width: 60}, {field: "pieces", width: 40}, {field: "rate", width: 50}, {field: "legacy", width: 40}}}
	lay, running, zero, e := newTableLayout(spec, data, fakeMetrics())
	if e != nil {
		t.Fatal(e)
	}
	if !slices.Equal(running[39], []string{"", "4,000", "", ""}) || !slices.Equal(zero, []string{"", "0", "", ""}) {
		t.Errorf("the carried sums: %q, from %q", running[39], zero)
	}
	p := &page{Pages: []pageData{newPage(nil)}}
	if e := lay.paginate(p, running, zero); e != nil {
		t.Fatal(e)
	}
	if len(p.Pages) < 2 {
		t.Fatalf("%d pages", len(p.Pages))
	}
	bold := func(pg pageData) string {
		var out []string
		for _, g := range pg.Texts {
			if g.Bold {
				out = append(out, g.Text)
			}
		}
		return strings.Join(out, " ")
	}
	first, last := bold(p.Pages[0]), bold(p.Pages[len(p.Pages)-1])
	if strings.Contains(first, "1,234.50") || !strings.HasSuffix(last, "合计 4,000 1,234.50") {
		t.Errorf("the first page's bold texts %q, the last page's %q", first, last)
	}
	// The same figure for a metric that declares to be a sum is an integrity failure, as it was.
	data.Columns[2].Aggregation = r.AggregateSum
	if _, _, _, e := newTableLayout(spec, data, fakeMetrics()); !errors.Is(e, r.ErrIntegrity) {
		t.Errorf("a declared sum that does not add up: %v", e)
	}
	// A column of instants names the zone in its header, under the template's own label too.
	clock, _ := r.NewClock("Asia/Shanghai")
	at := &doctemplates.TableData{Columns: []r.Column{{ID: "no", Label: "运单号", Type: "string"}, {ID: "at", Label: "签收时间", Type: "datetime"}}, Metric: []bool{false, false}, Totals: map[string]string{}, Clock: clock, Rows: [][]string{{"TR-1", "2026-10-26 01:05:30"}}}
	for label, want := range map[string]string{"": "签收时间（Asia/Shanghai）", "签收": "签收（Asia/Shanghai）"} {
		lay, _, _, e := newTableLayout(tableSpec{size: 10, full: true, width: 190, height: 100, columns: []specColumn{{field: "no", width: 60}, {field: "at", width: 130, label: label}}}, at, fakeMetrics())
		if e != nil || lay.columns[1].label != want {
			t.Errorf("the header with the label %q: %v", label, e)
		}
	}
}
