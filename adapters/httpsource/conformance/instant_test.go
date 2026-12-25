package conformance_test

import (
	"context"
	"crypto/x509"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/adapters/httpsource"
	"idp.local/reporting/adapters/httpsource/conformance"
	"idp.local/reporting/adapters/httpsource/sourcetest"
	r "idp.local/reporting/reporting"
)

// declares is a source whose catalog says otherwise of its columns than the simulator behind it.
type declares struct {
	r.Adapter
	columns func([]r.Column)
}

func (d declares) DescribeCatalog(ctx context.Context, sc r.SourceContext) ([]r.Dataset, error) {
	out, e := d.Adapter.DescribeCatalog(ctx, sc)
	for i := range out {
		out[i].Columns = slices.Clone(out[i].Columns)
		d.columns(out[i].Columns)
	}
	return out, e
}

func checkTransit(t *testing.T, change func(r.QuerySpec, *r.SourcePage), columns func([]r.Column)) map[string]string {
	t.Helper()
	const token = "CONFORMANCE-TOKEN-0123456789-never-shown"
	sim := contractsim.Transit()
	owner := contractsim.DemoOwner(contractsim.DemoPrincipal(), contractsim.TransitIntegration)
	sim.Grant(owner, contractsim.TransitGrant())
	var a r.Adapter = sim
	if change != nil {
		a = wrong{a, change, map[string]r.QuerySpec{}}
	}
	if columns != nil {
		a = declares{a, columns}
	}
	srv := httptest.NewTLSServer(sourcetest.New(a, sourcetest.Options{Token: token}))
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	out := map[string]string{}
	for _, x := range conformance.Run(context.Background(), conformance.Target{Config: httpsource.Config{BaseURL: srv.URL, RootCAs: pool, Token: token}, Context: r.SourceContext{Owner: owner, SourceTenant: "tenant_a"}, Query: contractsim.TransitQuery()}) {
		out[x.ID] = x.Line()
	}
	return out
}

// A source with instants, and with a metric that says it is no sum, passes every rule that applies to it: the longest hours are not the sum
// of the rows, and no rule asks them to be.
func TestTheCheckerTakesInstantsAndMetricsThatAreNoSums(t *testing.T) {
	lines := checkTransit(t, nil, nil)
	for _, id := range []string{"C1", "R1", "R3", "R4", "R14", "F1", "F2", "F3", "F4", "F5", "F6"} {
		if !strings.HasPrefix(lines[id], "PASS ") {
			t.Errorf("%s: %s", id, lines[id])
		}
	}
	// Without a declared sum there is nothing to hold the source to.
	lines = checkTransit(t, nil, func(c []r.Column) { c[5].Aggregation = "" })
	if !strings.HasPrefix(lines["R14"], "SKIP ") || !strings.HasPrefix(lines["F1"], "PASS ") {
		t.Errorf("nothing declared: %s\n%s", lines["R14"], lines["F1"])
	}
}

func TestTheCheckerFindsWhatASourceGetsWrongAboutInstantsAndSums(t *testing.T) {
	for name, c := range map[string]struct {
		rule, says string
		change     func(r.QuerySpec, *r.SourcePage)
		columns    func([]r.Column)
	}{
		"the longest hours declared as a sum": {"R14", "the total of shipment.transit_hours is not the sum", nil, func(c []r.Column) { c[6].Aggregation = r.AggregateSum }},
		"a total that is not the sum it is declared to be": {"R14", "the total of shipment.pieces is not the sum", func(_ r.QuerySpec, p *r.SourcePage) {
			p.Totals = map[string]r.Cell{"shipment.pieces": r.Text("63"), "shipment.transit_hours": p.Totals["shipment.transit_hours"]}
		}, nil},
		"the total of the whole read on a narrowed one": {"F1", "the total of shipment.pieces is not the sum", func(q r.QuerySpec, p *r.SourcePage) {
			if len(q.Filters) == 1 {
				p.Totals = map[string]r.Cell{"shipment.pieces": r.Text("62"), "shipment.transit_hours": p.Totals["shipment.transit_hours"]}
			}
		}, nil},
		"an instant with an offset": {"R3", "does not fit the dataset's columns", func(_ r.QuerySpec, p *r.SourcePage) {
			p.Rows[0] = slices.Clone(p.Rows[0])
			p.Rows[0][3] = r.Text("2026-10-24T10:30:00+08:00")
		}, nil},
		"an instant to the millisecond": {"R3", "does not fit the dataset's columns", func(_ r.QuerySpec, p *r.SourcePage) {
			p.Rows[0] = slices.Clone(p.Rows[0])
			p.Rows[0][3] = r.Text("2026-10-24T02:30:00.250Z")
		}, nil},
		"a dimension that says it is a sum": {"C1", "", nil, func(c []r.Column) { c[0].Aggregation = r.AggregateSum }},
	} {
		if line := checkTransit(t, c.change, c.columns)[c.rule]; !strings.HasPrefix(line, "FAIL ") || !strings.Contains(line, c.says) {
			t.Errorf("%s: %s", name, line)
		}
	}
}

// Behind the protocol the instants, the orders and the figures are the simulator's own; a bound is an instant, so that ten in the morning in
// Shanghai leaves out what was delivered at one.
func TestInstantsTravelAsTheyAre(t *testing.T) {
	ctx := context.Background()
	sim := contractsim.Transit()
	owner := contractsim.DemoOwner(contractsim.DemoPrincipal(), contractsim.TransitIntegration)
	sim.Grant(owner, contractsim.TransitGrant())
	sc, remote := r.SourceContext{Owner: owner, SourceTenant: "tenant_a"}, sourcetest.Remote(t, sim)
	datasets, e := remote.DescribeCatalog(ctx, sc)
	if e != nil || len(datasets) != 1 || !datasets[0].Columns[5].Summed() || datasets[0].Columns[6].Aggregation != r.AggregateNone || !datasets[0].Columns[3].Instant() {
		t.Fatal(datasets, e)
	}
	none := r.NoValue()
	for name, c := range map[string]struct {
		filter        *r.Filter
		sort          *r.Sort
		rows          string
		pieces, hours r.Cell
	}{
		"whole":                {nil, nil, "TR-1 TR-2 TR-3 TR-4 TR-5", r.Text("62"), r.Text("42.0")},
		"from ten on the 26th": {&r.Filter{Field: "shipment.delivered_at", Operator: "ge", Value: "2026-10-26T02:00:00Z"}, nil, "TR-2 TR-4", r.Text("4"), r.Text("42.0")},
		"a second before":      {&r.Filter{Field: "shipment.picked_up_at", Operator: "lt", Value: "2026-10-24T16:00:00Z"}, nil, "TR-1 TR-2", r.Text("15"), r.Text("42.0")},
		"one day of Shanghai":  {&r.Filter{Field: "shipment.picked_up_at", Operator: "between", Value: `["2026-10-24T16:00:00Z","2026-10-25T15:59:59Z"]`}, nil, "TR-3 TR-4", r.Text("41"), r.Text("25.7")},
		"on their way":         {&r.Filter{Field: "shipment.delivered_at", Operator: "null"}, nil, "TR-3 TR-5", r.Text("46"), none},
		"the first delivered":  {nil, &r.Sort{Field: "shipment.delivered_at", Direction: "asc"}, "TR-1 TR-4 TR-2 TR-3 TR-5", r.Text("62"), r.Text("42.0")},
		"the last delivered":   {nil, &r.Sort{Field: "shipment.delivered_at", Direction: "desc"}, "TR-3 TR-5 TR-2 TR-4 TR-1", r.Text("62"), r.Text("42.0")},
	} {
		q := contractsim.TransitQuery()
		if c.filter != nil {
			q.Filters = []r.Filter{*c.filter}
		}
		if c.sort != nil {
			q.Sort = []r.Sort{*c.sort}
		}
		p, e := remote.PrepareRead(ctx, sc, q, r.QueryHash(q))
		if e != nil {
			t.Fatal(name, e)
		}
		page, e := remote.ReadPage(ctx, sc, p, "", 50)
		direct, d := sim.ReadPage(ctx, sc, p, "", 50)
		if e != nil || d != nil || !reflect.DeepEqual(page.Rows, direct.Rows) || !reflect.DeepEqual(page.Totals, direct.Totals) {
			t.Fatal(name, e, d)
		}
		got := make([]string, len(page.Rows))
		for i, row := range page.Rows {
			got[i] = row[0].Text()
		}
		if strings.Join(got, " ") != c.rows || page.Totals["shipment.pieces"] != c.pieces || page.Totals["shipment.transit_hours"] != c.hours {
			t.Errorf("%s: %v %v", name, got, page.Totals)
		}
	}
}
