package doctemplates_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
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

// waybill is a 2.1 template of the shipments in transit, grouped by the shipment (or by the given fields).
func waybill(group ...string) doctemplates.Document {
	d := doctemplates.Document{Schema: "2.1", Kind: "document", Binding: doctemplates.Binding{Integration: contractsim.TransitIntegration, Dataset: r.Ref{ID: "shipments.transit", Version: "1.0.0"}}, Bands: &doctemplates.Bands{
		PageHeader: band(60, textOf("e1", "field", "shipment.no", false, 0), textOf("e2", "field", "shipment.picked_up_at", false, 9), textOf("e3", "field", "shipment.delivered_at", false, 18), textOf("e4", "field", "shipment.picked_up_at", false, 27),
			doctemplates.Item{ID: "e5", Type: "barcode", Symbology: "code128", Source: "field", Field: "shipment.picked_up_at", X: 0, Y: 40, Width: 120, Height: 10}),
		Detail: &doctemplates.DetailBand{Elements: []doctemplates.Item{{ID: "e6", Type: "table", X: 0, Width: 190, FontSize: 10, Columns: []doctemplates.ItemColumn{{Field: "shipment.no", Width: 30}, {Field: "shipment.picked_up_at", Width: 50, Instant: "date"}, {Field: "shipment.delivered_at", Width: 50}, {Field: "shipment.pieces", Width: 30}, {Field: "shipment.transit_hours", Width: 30}}}}},
	}}
	d.Bands.PageHeader.Elements[2].Instant = "minute"
	d.Bands.PageHeader.Elements[3].Instant = "date"
	if group != nil {
		d.Group = &doctemplates.GroupSpec{Fields: group}
	}
	return d
}

// A document prints an instant in the dataset's time with the zone after it, as a day without one, nothing for an absent one; a code encodes
// the exact text; a table's cells are the local times and its total row carries the source's figure of a metric that is no sum, where the
// document is the whole read.
func TestADocumentPrintsInstants(t *testing.T) {
	s := transit()
	d := waybill("shipment.no")
	groups, e := doctemplates.Groups(d, s)
	if e != nil || len(groups) != 5 {
		t.Fatal(groups, e)
	}
	values, table, e := doctemplates.BindGroup(d, s, groups[0])
	if e != nil || !reflect.DeepEqual(values, map[string]string{"e1": "TR-1", "e2": "2026-10-24 10:30:00（Asia/Shanghai）", "e3": "2026-10-26 01:05（Asia/Shanghai）", "e4": "2026-10-24", "e5": "2026-10-24T02:30:00Z"}) {
		t.Errorf("%v %v", values, e)
	}
	if !slices.Equal(table.Rows[0], []string{"TR-1", "2026-10-24", "2026-10-26 01:05:30", "12", "38.6"}) || table.Clock.Zone() != "Asia/Shanghai" || len(table.Totals) != 0 {
		t.Errorf("the table: %+v", table)
	}
	if values, table, e = doctemplates.BindGroup(d, s, groups[2]); e != nil || values["e3"] != "" || table.Rows[0][2] != "" || table.Rows[0][4] != "" {
		t.Errorf("an absent instant: %v %v %v", values, table, e)
	}
	// The one group of a template without a group is the whole read, whose figure the source gave; the pieces are the layout's to add.
	whole := waybill()
	whole.Bands.PageHeader = nil
	if groups, e = doctemplates.Groups(whole, s); e != nil {
		t.Fatal(e)
	}
	if _, table, e = doctemplates.BindGroup(whole, s, groups[0]); e != nil || !reflect.DeepEqual(table.Totals, map[string]string{"shipment.transit_hours": "42.0"}) {
		t.Errorf("the whole read: %v %v", table, e)
	}
	// 1.x: to the second, with the zone, for a row and for a total.
	one := doctemplates.Document{Schema: "1.0", Kind: "document", Binding: d.Binding, Elements: []doctemplates.Element{{ID: "n1", Source: "row", Field: "shipment.delivered_at", X: 20, Y: 30, Width: 100, Height: 10, FontSize: 10, Align: "left"}}}
	if values, e = doctemplates.Bind(one, s, 0); e != nil || values["n1"] != "2026-10-26 01:05:30（Asia/Shanghai）" {
		t.Errorf("1.x: %v %v", values, e)
	}
	if values, e = doctemplates.Bind(one, s, 2); e != nil || values["n1"] != "" {
		t.Errorf("1.x, an absent instant: %v %v", values, e)
	}
}

// Only a metric its source declares a sum is summed: a group sum of another is refused, and says why and where.
func TestAGroupSumNeedsADeclaredSum(t *testing.T) {
	s := transit()
	d := waybill("shipment.service_code")
	d.Bands.PageHeader = nil
	d.Bands.DocumentFooter = band(20, textOf("e8", "group_sum", "shipment.pieces", false, 0), textOf("e9", "group_sum", "shipment.transit_hours", false, 9))
	groups, e := doctemplates.Groups(d, s)
	if e != nil {
		t.Fatal(e)
	}
	_, _, e = doctemplates.BindGroup(d, s, groups[0])
	var refusal *doctemplates.Refusal
	if !errors.Is(e, r.ErrUnsupported) || !errors.As(e, &refusal) || refusal.Detail != (doctemplates.Detail{Reason: "NOT_SUMMED", Band: "document_footer", Element: "e9", Column: "shipment.transit_hours"}) {
		t.Errorf("%v", e)
	}
	d.Bands.DocumentFooter.Elements = d.Bands.DocumentFooter.Elements[:1]
	if values, _, e := doctemplates.BindGroup(d, s, groups[0]); e != nil || values["e8"] != "15" {
		t.Errorf("the pieces: %v %v", values, e)
	}
	// A metric that declares nothing is not summed either.
	s.Result.Columns = slices.Clone(s.Result.Columns)
	s.Result.Columns[5].Aggregation = ""
	if _, _, e := doctemplates.BindGroup(d, s, groups[0]); !errors.As(e, &refusal) || refusal.Detail.Element != "e8" {
		t.Errorf("a metric that declares nothing: %v", e)
	}
}

// The key `datetime` of a text and of a table's column: optional, closed, on a field, and only for a column that holds instants.
func TestTheFormOfAnInstantInATemplate(t *testing.T) {
	d := waybill("shipment.no")
	b, e := json.Marshal(d)
	if e != nil {
		t.Fatal(e)
	}
	var again doctemplates.Document
	if e := json.Unmarshal(b, &again); e != nil || !reflect.DeepEqual(again, d) || doctemplates.Validate(again) != nil {
		t.Fatalf("the round trip: %v\n%s", e, b)
	}
	for name, change := range map[string]func(*doctemplates.Document){
		"an unknown form": func(d *doctemplates.Document) { d.Bands.PageHeader.Elements[2].Instant = "hour" },
		"a form on a literal": func(d *doctemplates.Document) {
			d.Bands.PageHeader.Elements[2] = textOf("e3", "literal", "x", false, 18)
			d.Bands.PageHeader.Elements[2].Instant = "date"
		},
		"an unknown form, a column": func(d *doctemplates.Document) { d.Bands.Detail.Elements[0].Columns[1].Instant = "hour" },
	} {
		bad := waybill("shipment.no")
		change(&bad)
		if e := doctemplates.Validate(bad); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("%s: %v", name, e)
		}
	}
	for _, text := range []string{
		`{"id":"e1","type":"text","source":"field","text":"","field":"a","wrap":false,"x":0,"y":0,"width":20,"height":8,"font_size":10,"align":"left","bold":false,"datetime":""}`,
		`{"id":"e1","type":"line","x1":0,"y1":0,"x2":5,"y2":0,"stroke":1,"datetime":"date"}`,
	} {
		var it doctemplates.Item
		if e := json.Unmarshal([]byte(text), &it); e == nil {
			t.Errorf("read: %s", text)
		}
	}
	var column doctemplates.ItemColumn
	if e := json.Unmarshal([]byte(`{"field":"a","width":20,"datetime":""}`), &column); e == nil {
		t.Error("an empty form of a column is read")
	}
	s := transit()
	for name, change := range map[string]func(*doctemplates.Document){
		"a text":   func(d *doctemplates.Document) { d.Bands.PageHeader.Elements[0].Instant = "date" },
		"a column": func(d *doctemplates.Document) { d.Bands.Detail.Elements[0].Columns[0].Instant = "date" },
	} {
		bad := waybill("shipment.no")
		change(&bad)
		groups, e := doctemplates.Groups(bad, s)
		if e != nil {
			t.Fatal(e)
		}
		if _, _, e := doctemplates.BindGroup(bad, s, groups[0]); !errors.Is(e, r.ErrUnsupported) {
			t.Errorf("%s of another type: %v", name, e)
		}
	}
}
