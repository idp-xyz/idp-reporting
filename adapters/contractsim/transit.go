package contractsim

import r "idp.local/reporting/reporting"

const TransitIntegration = "transit-contract-demo"

// TransitQuery is the whole read of Transit's dataset.
func TransitQuery() r.QuerySpec {
	return r.QuerySpec{SchemaVersion: "1.0", Integration: TransitIntegration, Dataset: r.Ref{ID: "shipments.transit", Version: "1.0.0"}, Companies: []string{"company_demo"}, Metrics: []r.Ref{{ID: "shipment.pieces", Version: "1.0.0"}, {ID: "shipment.transit_hours", Version: "1.0.0"}}, Dimensions: []string{"shipment.no", "shipment.service_code", "shipment.destination_country", "shipment.picked_up_at", "shipment.delivered_at"}, Filters: []r.Filter{}, Sort: []r.Sort{}, AsOf: "2026-10-26", Timezone: "Asia/Shanghai", Page: r.PageSpec{Limit: 50}}
}

// TransitGrant covers every row of the company of TransitQuery but the hidden one.
func TransitGrant() Grant {
	return Grant{Companies: []string{"company_demo"}, Rows: []string{"t1", "t2", "t3", "t4", "t5"}, Timezone: "Asia/Shanghai", IssueDocuments: true}
}

// Transit is the simulator of a dataset with instants and with a metric that is no sum (S26-C, ADR 0028 decisions 2 and 3): when each
// shipment was picked up and delivered, and how many hours it took. A shipment that is on its way has neither a delivery nor hours. The
// pieces add up; the hours do not, and the source's own figure for the whole read is the longest. TR-1 is delivered on 25 October in UTC
// and on the 26th in Shanghai, the dataset's timezone; TR-2 and TR-3 are picked up on two days of Shanghai, a second apart.
//
//	shipment.no  service   country  picked_up_at          delivered_at          pieces  transit_hours
//	TR-1         express   US       2026-10-24T02:30:00Z  2026-10-25T17:05:30Z  12      38.6
//	TR-2         express   DE       2026-10-24T15:59:59Z  2026-10-26T10:00:00Z  3       42.0
//	TR-3         standard  US       2026-10-24T16:00:00Z  -                     40      -
//	TR-4         standard  GB       2026-10-25T01:20:00Z  2026-10-26T03:00:00Z  1       25.7
//	TR-5         standard  US       2026-10-26T00:10:00Z  -                     6       -
func Transit() *Simulator {
	q := TransitQuery()
	bounds := []string{r.OpGe, r.OpLe, r.OpGt, r.OpLt, r.OpBetween}
	either := []string{"asc", "desc"}
	d := r.Dataset{Ref: q.Dataset, Dimensions: q.Dimensions, Metrics: q.Metrics, Timezone: q.Timezone, Columns: []r.Column{
		{ID: "shipment.no", Label: "运单号", Type: "string"},
		{ID: "shipment.service_code", Label: "服务", Type: "string"},
		{ID: "shipment.destination_country", Label: "目的国", Type: "string"},
		{ID: "shipment.picked_up_at", Label: "揽收时间", Type: "datetime"},
		{ID: "shipment.delivered_at", Label: "签收时间", Type: "datetime", Nullable: true},
		{ID: "shipment.pieces", Label: "件数", Type: "integer", Aggregation: r.AggregateSum},
		{ID: "shipment.transit_hours", Label: "在途小时", Type: "decimal", Scale: 1, Unit: "h", Nullable: true, Aggregation: r.AggregateNone},
	},
		Filters: []r.FilterSpec{
			{Field: "shipment.service_code", Operators: []string{r.OpEq, r.OpIn}, Values: []string{"express", "standard"}},
			{Field: "shipment.destination_country", Operators: []string{r.OpEq, r.OpIn}},
			{Field: "shipment.picked_up_at", Operators: append([]string{r.OpEq, r.OpIn}, bounds...)},
			{Field: "shipment.delivered_at", Operators: append(append([]string{}, bounds...), r.OpNull, r.OpNotNull)},
			{Field: "shipment.transit_hours", Operators: []string{r.OpGe, r.OpLe, r.OpNull, r.OpNotNull}},
		},
		Sorts: []r.SortSpec{
			{Field: "shipment.picked_up_at", Directions: either},
			{Field: "shipment.delivered_at", Directions: either},
			{Field: "shipment.transit_hours", Directions: either},
		}}
	none := r.NoValue()
	row := func(key string, delivered, hours r.Cell, no, service, country, pickedUp, pieces string) Record {
		return Record{Company: "company_demo", Key: key, Values: []r.Cell{r.Text(no), r.Text(service), r.Text(country), r.Text(pickedUp), delivered, r.Text(pieces), hours}}
	}
	s := New(d, []Record{
		row("t1", r.Text("2026-10-25T17:05:30Z"), r.Text("38.6"), "TR-1", "express", "US", "2026-10-24T02:30:00Z", "12"),
		row("t2", r.Text("2026-10-26T10:00:00Z"), r.Text("42.0"), "TR-2", "express", "DE", "2026-10-24T15:59:59Z", "3"),
		row("t3", none, none, "TR-3", "standard", "US", "2026-10-24T16:00:00Z", "40"),
		row("t4", r.Text("2026-10-26T03:00:00Z"), r.Text("25.7"), "TR-4", "standard", "GB", "2026-10-25T01:20:00Z", "1"),
		row("t5", none, none, "TR-5", "standard", "US", "2026-10-26T00:10:00Z", "6"),
		row("secret", r.Text("2026-10-26T04:00:00Z"), r.Text("99.0"), "TR-HIDDEN", "express", "FR", "2026-10-22T01:00:00Z", "999"),
	})
	s.prefix = "TR"
	return s
}
