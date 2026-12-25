package httpsource_test

import (
	"errors"
	"reflect"
	"testing"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/adapters/httpsource"
	"idp.local/reporting/adapters/httpsource/sourcetest"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/memory"
)

// A large read over the protocol (S29-A, revision 1.6): the pages are of a thousand rows, the result is the source's to the row, and a dataset that
// declares nothing is asked for no page larger than before.
func TestALargeReadComesThroughTheProtocol(t *testing.T) {
	const n = 3210
	c := newClock()
	sim := contractsim.Lines(n, 5000)
	sim.SetClock(c.now)
	p := contractsim.DemoPrincipal()
	p.Integrations = []string{contractsim.LinesIntegration}
	owner := contractsim.DemoOwner(p, contractsim.LinesIntegration)
	sim.Grant(owner, contractsim.LinesGrant())
	a := sourcetest.Remote(t, sim, func(cfg *httpsource.Config) { cfg.Now = c.now })
	s, err := r.NewService(r.Config{Repository: memory.New(c.now), Connections: []r.Connection{{Tenant: p.Tenant, Integration: contractsim.LinesIntegration, SourceTenant: "tenant_a", Adapter: a}}, CursorKey: []byte("01234567890123456789012345678901"), Now: c.now})
	if err != nil {
		t.Fatal(err)
	}
	j, err := s.SubmitSnapshot(t.Context(), p, contractsim.LinesQuery(), "k")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.RunOne(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := sim.ReadCalls(); n != 4 {
		t.Errorf("the source was asked for %d pages, want 4", n)
	}
	if j, err = s.Job(t.Context(), p, j.ID); err != nil || j.State != "succeeded" {
		t.Fatalf("%+v %v", j, err)
	}
	page, err := s.RowsFrom(t.Context(), p, j.SnapshotID, 100, 2950)
	if err != nil || page.TotalRows != n || len(page.Rows) != 100 {
		t.Fatalf("%d of %d rows, %v", len(page.Rows), page.TotalRows, err)
	}
	for i, row := range page.Rows {
		if !reflect.DeepEqual(row, contractsim.LineAt(2950+i)) {
			t.Fatalf("row %d is another", 2950+i)
		}
	}

	small := contractsim.Lines(10, 0)
	small.Grant(owner, contractsim.LinesGrant())
	b := sourcetest.Remote(t, small)
	sc := r.SourceContext{Owner: owner, SourceTenant: "tenant_a"}
	q := r.Normalize(contractsim.LinesQuery())
	read, err := b.PrepareRead(t.Context(), sc, q, r.QueryHash(q))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.ReadPage(t.Context(), sc, read, "", 101); !errors.Is(err, r.ErrInvalid) {
		t.Errorf("a page of 101 rows of a dataset that declares nothing: %v", err)
	}
	if n := small.ReadCalls(); n != 0 {
		t.Errorf("the source was asked %d times for a page it may not be asked for", n)
	}
}
