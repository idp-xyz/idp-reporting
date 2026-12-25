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

// wrong is a source over the simulator that answers the reads of one query otherwise.
type wrong struct {
	r.Adapter
	change func(q r.QuerySpec, page *r.SourcePage)
	asked  map[string]r.QuerySpec
}

func (w wrong) PrepareRead(ctx context.Context, sc r.SourceContext, q r.QuerySpec, hash string) (r.PreparedRead, error) {
	p, e := w.Adapter.PrepareRead(ctx, sc, q, hash)
	w.asked[p.Ref] = q
	return p, e
}
func (w wrong) ReadPage(ctx context.Context, sc r.SourceContext, p r.PreparedRead, cursor string, limit int) (r.SourcePage, error) {
	page, e := w.Adapter.ReadPage(ctx, sc, p, cursor, limit)
	if e == nil {
		page.Rows = slices.Clone(page.Rows)
		w.change(w.asked[p.Ref], &page)
	}
	return page, e
}

func checkSparse(t *testing.T, change func(r.QuerySpec, *r.SourcePage)) map[string]string {
	t.Helper()
	const token = "CONFORMANCE-TOKEN-0123456789-never-shown"
	sim := contractsim.Sparse()
	owner := contractsim.DemoOwner(contractsim.DemoPrincipal(), contractsim.SparseIntegration)
	sim.Grant(owner, contractsim.SparseGrant())
	var a r.Adapter = sim
	if change != nil {
		a = wrong{sim, change, map[string]r.QuerySpec{}}
	}
	srv := httptest.NewTLSServer(sourcetest.New(a, sourcetest.Options{Token: token}))
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	out := map[string]string{}
	for _, x := range conformance.Run(context.Background(), conformance.Target{Config: httpsource.Config{BaseURL: srv.URL, RootCAs: pool, Token: token}, Context: r.SourceContext{Owner: owner, SourceTenant: "tenant_a"}, Query: contractsim.SparseQuery()}) {
		out[x.ID] = x.Line()
	}
	return out
}

// A source whose values may be absent passes every rule that applies to it: null in its rows and a total, the two operators, null last in
// an ascending sort and first in a descending one, sums that leave an absent value out.
func TestTheCheckerTakesAbsentValues(t *testing.T) {
	lines := checkSparse(t, nil)
	for _, id := range []string{"C1", "R1", "R3", "R4", "F1", "F2", "F3", "F4", "F5", "F6"} {
		if !strings.HasPrefix(lines[id], "PASS ") {
			t.Errorf("%s: %s", id, lines[id])
		}
	}
}

// And each mistake a source makes with them is found by the rule that names it.
func TestTheCheckerFindsWhatASourceGetsWrongAboutAbsentValues(t *testing.T) {
	without := func(rows [][]r.Cell, i int) []r.Cell {
		for _, row := range rows {
			if row[i].IsNull() {
				return row
			}
		}
		return nil
	}
	is := func(q r.QuerySpec, field, op string) bool {
		return len(q.Filters) == 1 && q.Filters[0].Field == field && q.Filters[0].Operator == op
	}
	var absent []r.Cell
	for name, c := range map[string]struct {
		rule, says string
		change     func(r.QuerySpec, *r.SourcePage)
	}{
		"ne answers the rows without a value": {"F1", "a row does not satisfy the filter", func(q r.QuerySpec, p *r.SourcePage) {
			if len(q.Filters) == 0 && absent == nil {
				absent = without(p.Rows, 1)
			}
			if is(q, "customer.region", r.OpNe) {
				p.Rows = append(p.Rows, absent)
			}
		}},
		"null leaves a row out": {"F1", "not all the rows of the whole scope", func(q r.QuerySpec, p *r.SourcePage) {
			if is(q, "customer.region", r.OpNull) {
				p.Rows = p.Rows[1:]
			}
		}},
		"a sum of absent values is a zero": {"F1", "the total of promise.amount is not the sum", func(q r.QuerySpec, p *r.SourcePage) {
			if is(q, "promise.amount", r.OpNull) {
				p.Totals = map[string]r.Cell{"promise.amount": r.Text("0.00"), "promise.calls": p.Totals["promise.calls"]}
			}
		}},
		"null comes first in asc": {"F2", "two rows are out of order", func(q r.QuerySpec, p *r.SourcePage) {
			if len(q.Sort) == 1 && q.Sort[0].Direction == "asc" {
				slices.Reverse(p.Rows)
			}
		}},
		"a null where the column always has a value": {"R3", "does not fit the dataset's columns", func(_ r.QuerySpec, p *r.SourcePage) {
			p.Rows[0] = slices.Clone(p.Rows[0])
			p.Rows[0][0] = r.NoValue()
		}},
	} {
		if line := checkSparse(t, c.change)[c.rule]; !strings.HasPrefix(line, "FAIL ") || !strings.Contains(line, c.says) {
			t.Errorf("%s: %s", name, line)
		}
	}
}

// Behind the protocol the rows, the totals and the orders are the simulator's own, null for null.
func TestAbsentValuesTravelAsTheyAre(t *testing.T) {
	ctx := context.Background()
	sim := contractsim.Sparse()
	owner := contractsim.DemoOwner(contractsim.DemoPrincipal(), contractsim.SparseIntegration)
	sim.Grant(owner, contractsim.SparseGrant())
	sc, remote := r.SourceContext{Owner: owner, SourceTenant: "tenant_a"}, sourcetest.Remote(t, sim)
	regions := func(rows [][]r.Cell) string {
		out := ""
		for _, row := range rows {
			out += row[0].Text() + " "
		}
		return strings.TrimSpace(out)
	}
	none := r.NoValue()
	for _, c := range []struct {
		filter *r.Filter
		sort   *r.Sort
		rows   string
		amount r.Cell
	}{
		{nil, nil, "INV-1 INV-2 INV-3 INV-4 INV-5", r.Text("9007199254740993.25")},
		{&r.Filter{Field: "customer.region", Operator: "null"}, nil, "INV-2 INV-5", none},
		{&r.Filter{Field: "customer.region", Operator: "not_null"}, nil, "INV-1 INV-3 INV-4", r.Text("9007199254740993.25")},
		{&r.Filter{Field: "customer.region", Operator: "ne", Value: "east"}, nil, "INV-3", r.Text("0.00")},
		{&r.Filter{Field: "promise.amount", Operator: "null"}, nil, "INV-2 INV-5", none},
		{nil, &r.Sort{Field: "promise.date", Direction: "asc"}, "INV-3 INV-1 INV-5 INV-2 INV-4", r.Text("9007199254740993.25")},
		{nil, &r.Sort{Field: "promise.date", Direction: "desc"}, "INV-2 INV-4 INV-5 INV-1 INV-3", r.Text("9007199254740993.25")},
		{nil, &r.Sort{Field: "customer.region", Direction: "asc"}, "INV-3 INV-1 INV-4 INV-2 INV-5", r.Text("9007199254740993.25")},
	} {
		q := contractsim.SparseQuery()
		if c.filter != nil {
			q.Filters = []r.Filter{*c.filter}
		}
		if c.sort != nil {
			q.Sort = []r.Sort{*c.sort}
		}
		p, e := remote.PrepareRead(ctx, sc, q, r.QueryHash(q))
		if e != nil {
			t.Fatal(c.filter, c.sort, e)
		}
		page, e := remote.ReadPage(ctx, sc, p, "", 50)
		direct, d := sim.ReadPage(ctx, sc, p, "", 50)
		if e != nil || d != nil || !reflect.DeepEqual(page.Rows, direct.Rows) || !reflect.DeepEqual(page.Totals, direct.Totals) {
			t.Fatal(c.filter, c.sort, e, d)
		}
		if regions(page.Rows) != c.rows || page.Totals["promise.amount"] != c.amount {
			t.Errorf("%v %v: %s, total %v; want %s, %v", c.filter, c.sort, regions(page.Rows), page.Totals["promise.amount"], c.rows, c.amount)
		}
	}
}
