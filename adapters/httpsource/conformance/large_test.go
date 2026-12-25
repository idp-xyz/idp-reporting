package conformance_test

import (
	"context"
	"crypto/x509"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/adapters/httpsource"
	"idp.local/reporting/adapters/httpsource/conformance"
	"idp.local/reporting/adapters/httpsource/sourcetest"
	r "idp.local/reporting/reporting"
)

func checkLines(t *testing.T, lines, most int, change func(r.QuerySpec, *r.SourcePage)) map[string]string {
	t.Helper()
	const token = "CONFORMANCE-TOKEN-0123456789-never-shown"
	sim := contractsim.Lines(lines, most)
	owner := contractsim.DemoOwner(contractsim.DemoPrincipal(), contractsim.LinesIntegration)
	sim.Grant(owner, contractsim.LinesGrant())
	var a r.Adapter = sim
	if change != nil {
		a = wrong{a, change, map[string]r.QuerySpec{}}
	}
	srv := httptest.NewTLSServer(sourcetest.New(a, sourcetest.Options{Token: token}))
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	out := map[string]string{}
	for _, x := range conformance.Run(context.Background(), conformance.Target{Config: httpsource.Config{BaseURL: srv.URL, RootCAs: pool, Token: token}, Context: r.SourceContext{Owner: owner, SourceTenant: "tenant_a"}, Query: contractsim.LinesQuery()}) {
		out[x.ID] = x.Line()
	}
	return out
}

// A dataset that declares max_rows (S29-A) is read whole, in pages of a thousand rows, and held to every rule a small one is; what it declares is
// what it may have.
func TestTheCheckerReadsALargeDatasetWhole(t *testing.T) {
	got := checkLines(t, 2500, 3000, nil)
	for _, id := range []string{"C1", "C2", "R1", "R3", "R4", "R5", "R6", "R14", "F1", "F2", "F3", "F4", "F5", "F6"} {
		if !strings.HasPrefix(got[id], "PASS ") {
			t.Errorf("%s: %s", id, got[id])
		}
	}
	if got = checkLines(t, 2500, 2000, nil); !strings.HasPrefix(got["R3"], "FAIL ") || !strings.Contains(got["R3"], "more than 2000 rows") {
		t.Errorf("more rows than declared: %s", got["R3"])
	}
	if got = checkLines(t, 1001, 0, nil); !strings.HasPrefix(got["R3"], "FAIL ") || !strings.Contains(got["R3"], "more than 1000 rows") {
		t.Errorf("more rows than any dataset has, and nothing declared: %s", got["R3"])
	}
	if got = checkLines(t, 10, 1000, nil); !strings.HasPrefix(got["C1"], "FAIL ") {
		t.Errorf("a declaration that is none: %s", got["C1"])
	}
	// A row that is not the read's in a later page makes the sum of the rows another than the total.
	pages := 0
	got = checkLines(t, 2500, 3000, func(_ r.QuerySpec, p *r.SourcePage) {
		if pages++; len(p.Rows) == 500 {
			p.Rows = slices.Clone(p.Rows)
			p.Rows[0] = p.Rows[1]
		}
	})
	if !strings.HasPrefix(got["R14"], "FAIL ") {
		t.Errorf("a row twice on the last page: %s", got["R14"])
	}
}
