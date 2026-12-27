package main

import (
	"errors"
	"net/http"
	"os"

	"idp.local/reporting/labels"
	"idp.local/reporting/labels/phi"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/transport/httpapi"
)

// phiKeyEnv holds the key of the PHI that -phi names.
const phiKeyEnv = "REPORTING_DEMO_PHI_KEY"

// withLabels mounts the labels on the demo's store. Without an address there is no PHI: nothing is drawn, published or printed.
func withLabels(next http.Handler, auth httpapi.Authenticate, repo r.Repository, tenant, address string, theirs phi.Tenant) (http.Handler, error) {
	store, ok := repo.(labels.Store)
	if !ok {
		return next, nil
	}
	parts := httpapi.LabelParts{Store: store}
	if address != "" {
		client, e := phi.New(phi.Config{URL: address, Key: os.Getenv(phiKeyEnv), LoopbackHTTP: true, Tenants: map[string]phi.Tenant{tenant: theirs}})
		if e != nil {
			return nil, errors.New("-phi, -phi-tenant, -phi-sites or the key in " + phiKeyEnv + " is refused: " + e.Error())
		}
		parts.PHI = client
	}
	return httpapi.WithLabels(next, auth, parts)
}
