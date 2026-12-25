package contractsim

import r "idp.local/reporting/reporting"

const SparseIntegration = "sparse-contract-demo"

// SparseQuery is the whole read of Sparse's dataset.
func SparseQuery() r.QuerySpec {
	return r.QuerySpec{SchemaVersion: "1.0", Integration: SparseIntegration, Dataset: r.Ref{ID: "receivables.promises", Version: "1.0.0"}, Companies: []string{"company_demo"}, Metrics: []r.Ref{{ID: "promise.amount", Version: "1.0.0"}, {ID: "promise.calls", Version: "1.0.0"}}, Dimensions: []string{"document.no", "customer.region", "promise.date"}, Filters: []r.Filter{}, Sort: []r.Sort{}, AsOf: "2026-10-26", Timezone: "Asia/Shanghai", Page: r.PageSpec{Limit: 50}}
}

// SparseGrant covers every row of the company of SparseQuery.
func SparseGrant() Grant {
	return Grant{Companies: []string{"company_demo"}, Rows: []string{"p1", "p2", "p3", "p4", "p5"}, Timezone: "Asia/Shanghai", IssueDocuments: true}
}

// Sparse is the simulator of a dataset some of whose values are absent (S26-B, ADR 0028 decision 1): what customers promised to pay. A
// document may have no region (which is not the empty region of p3), no promised date and no promised amount; every document has a number
// and a count of calls. It declares `null` and `not_null` beside the other operators, and a sort on a nullable column of each kind. The
// demo does not serve it; the tests of every layer that meets an absent value read it.
//
//	document.no  customer.region  promise.date  promise.amount  promise.calls
//	INV-1        east             2026-11-05    100.25          2
//	INV-2        -                -             -               0
//	INV-3        (empty)          2026-11-01    0.00            1
//	INV-4        east             -             9007199254740893.00  3
//	INV-5        -                2026-11-09    -               1
func Sparse() *Simulator {
	q := SparseQuery()
	none := r.NoValue()
	d := r.Dataset{Ref: q.Dataset, Dimensions: q.Dimensions, Metrics: q.Metrics, Timezone: q.Timezone, Columns: []r.Column{
		{ID: "document.no", Label: "单据号", Type: "string"},
		{ID: "customer.region", Label: "区域", Type: "string", Nullable: true},
		{ID: "promise.date", Label: "承诺日期", Type: "date", Nullable: true},
		{ID: "promise.amount", Label: "承诺金额", Type: "decimal", Scale: 2, Currency: "CNY", Nullable: true, Aggregation: r.AggregateSum},
		{ID: "promise.calls", Label: "催收次数", Type: "integer", Aggregation: r.AggregateSum},
	},
		Filters: []r.FilterSpec{
			{Field: "customer.region", Operators: []string{r.OpEq, r.OpNe, r.OpIn, r.OpNull, r.OpNotNull}},
			{Field: "promise.date", Operators: []string{r.OpGe, r.OpLe, r.OpBetween, r.OpNull, r.OpNotNull}},
			{Field: "promise.amount", Operators: []string{r.OpNe, r.OpGe, r.OpNull, r.OpNotNull}},
		},
		Sorts: []r.SortSpec{
			{Field: "customer.region", Directions: []string{"asc", "desc"}},
			{Field: "promise.date", Directions: []string{"asc", "desc"}},
			{Field: "promise.amount", Directions: []string{"asc", "desc"}},
		}}
	s := New(d, []Record{
		{Company: "company_demo", Key: "p1", Values: r.Cells("INV-1", "east", "2026-11-05", "100.25", "2")},
		{Company: "company_demo", Key: "p2", Values: []r.Cell{r.Text("INV-2"), none, none, none, r.Text("0")}},
		{Company: "company_demo", Key: "p3", Values: r.Cells("INV-3", "", "2026-11-01", "0.00", "1")},
		{Company: "company_demo", Key: "p4", Values: []r.Cell{r.Text("INV-4"), r.Text("east"), none, r.Text("9007199254740893.00"), r.Text("3")}},
		{Company: "company_demo", Key: "p5", Values: []r.Cell{r.Text("INV-5"), none, r.Text("2026-11-09"), none, r.Text("1")}},
	})
	s.prefix = "PR"
	return s
}
