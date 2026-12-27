package server

import (
	"context"
	"maps"
	"net/url"
	"slices"
	"time"

	r "idp.local/reporting/reporting"
	"idp.local/reporting/transport/httpapi"
)

// adminView is the administrator's read-only view of the configuration in force (S18-B, docs/S18_SCOPE.md): the connections and bindings of the
// administrator's tenant, the digests of what is in force (the same values as the start and reload log lines), and the scheduled reports' and
// sign-in's state, and the PHI its labels go to (L2). No adapter option, secret, key or the path of the webhook or of PHI is in it.
func (s *Server) adminView(_ context.Context, tenant string) (httpapi.AdminConfiguration, error) {
	s.reloadMu.Lock()
	bindings, digest, loaded := s.issuer.bindings, s.issuer.digest, s.bindingsLoadedAt
	s.reloadMu.Unlock()
	c := &s.cfg
	v := httpapi.AdminConfiguration{
		Tenant:            tenant,
		Version:           s.version,
		StartedAt:         s.startedAt.Format(time.RFC3339),
		ConnectionsSHA256: connectionsDigest(c.Connections),
		BindingsSHA256:    digest,
		BindingsLoadedAt:  loaded.Format(time.RFC3339),
		SignIn:            c.SignIn != nil,
	}
	for n, x := range c.Connections {
		if x.Tenant == tenant {
			v.Connections = append(v.Connections, httpapi.AdminConnection{Integration: x.Integration, SourceTenant: x.SourceTenant, Adapter: x.Adapter, KeptResults: r.DeclaresKeptResults(s.connections[n].Adapter)})
		}
	}
	for _, b := range bindings {
		if b.Tenant == tenant {
			v.Bindings = append(v.Bindings, httpapi.AdminBinding{Subject: b.Subject, ClientID: b.ClientID, Integrations: slices.Clone(b.Integrations), Roles: slices.Clone(b.Roles), Companies: maps.Clone(b.Companies)})
		}
	}
	if sc := c.Schedules; sc != nil && s.schedules != nil {
		v.Schedules.Enabled = true
		v.Schedules.PerIdentity = s.schedules.Limit()
		// Where this tenant's runs are delivered, and nothing of another tenant's endpoint: not that there is one (S16-C).
		if endpoint, own := sc.Webhook.webhookFor(tenant); endpoint != "" {
			v.Schedules.Webhook, v.Schedules.WebhookOwn = true, own
			if u, err := url.Parse(endpoint); err == nil {
				v.Schedules.WebhookHost = u.Host
			}
		}
	}
	if p := c.PHI; p != nil {
		for _, t := range p.Tenants {
			if t.Tenant == tenant {
				v.PHI.Enabled, v.PHI.Tenant, v.PHI.Sites = true, t.PHITenant, t.Sites
				if u, err := url.Parse(p.URL); err == nil {
					v.PHI.Host = u.Host
				}
			}
		}
	}
	return v, nil
}
