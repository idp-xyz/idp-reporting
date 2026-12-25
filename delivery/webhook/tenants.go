package webhook

import (
	"context"
	"crypto/hmac"
	"errors"
	"regexp"

	r "idp.local/reporting/reporting"
)

// An endpoint per tenant (S16-C, docs/S16C_SCOPE.md, ADR 0020's second amendment, item 1). A deployment may give a tenant a webhook endpoint
// of its own, with a signing secret of its own. A run of such a tenant is notified to that endpoint and to no other; a run of any other
// tenant goes to the deployment's endpoint when there is one, and nowhere when there is none. Nothing else of a delivery changes: the
// notification, its signature, the outcome words and the retries are those of Webhook, because each endpoint is a Webhook.

// MaxTenants bounds the tenants that have an endpoint of their own.
const MaxTenants = 64

// SecretEnvPrefix begins the name of the environment variable that carries the signing secret of a tenant's endpoint: the prefix and 1 to 32
// upper-case letters, digits or underscores. The deployment's own variable, SecretEnv, is not such a name: it has no suffix.
const SecretEnvPrefix = SecretEnv + "_"

var tenantSecretEnv = regexp.MustCompile(`^` + SecretEnvPrefix + `[A-Z0-9_]{1,32}$`)

// ValidSecretEnv says whether name may carry the signing secret of a tenant's endpoint.
func ValidSecretEnv(name string) bool { return tenantSecretEnv.MatchString(name) }

// The kinds of endpoint, as ByTenant.EndpointKind says them: the fixed words by which a log may say where an attempt went without naming an
// endpoint, a host or a tenant.
const (
	EndpointTenant  = "tenant"  // the endpoint of the notification's own tenant
	EndpointDefault = "default" // the deployment's endpoint, for the tenants that have none of their own
)

// ErrTenants is the one refusal of a composition by tenant; its text names no tenant, no endpoint and no secret.
var ErrTenants = errors.New("webhook: at least one endpoint, at most 64 tenants each named once with an endpoint of its own, and no two endpoints signing with the same secret")

// ByTenant chooses the endpoint of a notification by its tenant, matched exactly, as a token's tenant is.
type ByTenant struct {
	tenants  map[string]*Webhook
	fallback *Webhook
}

// NewByTenant composes the endpoints: fallback is the deployment's, for the tenants that are not named (nil: they have none); tenants are the
// endpoints of the tenants that have their own. It refuses (ErrTenants) a composition without any endpoint, more than MaxTenants tenants, a
// tenant without a name or without an endpoint, and two endpoints that sign with the same secret: a receiver that could sign as another
// tenant's would defeat the separation, whatever the variables that carry the secrets are called.
func NewByTenant(fallback *Webhook, tenants map[string]*Webhook) (*ByTenant, error) {
	if (fallback == nil && len(tenants) == 0) || len(tenants) > MaxTenants {
		return nil, ErrTenants
	}
	all := make([]*Webhook, 0, len(tenants)+1)
	if fallback != nil {
		all = append(all, fallback)
	}
	own := make(map[string]*Webhook, len(tenants))
	for tenant, w := range tenants {
		if tenant == "" || w == nil {
			return nil, ErrTenants
		}
		for _, other := range all {
			if other == w || hmac.Equal(other.secret, w.secret) {
				return nil, ErrTenants
			}
		}
		all = append(all, w)
		own[tenant] = w
	}
	return &ByTenant{tenants: own, fallback: fallback}, nil
}

// endpoint is where the tenant's notifications go: its own endpoint, else the deployment's, else nil.
func (b *ByTenant) endpoint(tenant string) *Webhook {
	if w, ok := b.tenants[tenant]; ok {
		return w
	}
	return b.fallback
}

// DeliversTo implements reporting.TenantDeliverer: whether the tenant's notifications have an endpoint.
func (b *ByTenant) DeliversTo(tenant string) bool { return b.endpoint(tenant) != nil }

// EndpointKind says which kind of endpoint takes the tenant's notifications: EndpointTenant, EndpointDefault, or "" when it has none.
func (b *ByTenant) EndpointKind(tenant string) string {
	switch _, own := b.tenants[tenant]; {
	case own:
		return EndpointTenant
	case b.fallback != nil:
		return EndpointDefault
	}
	return ""
}

// Tenants is how many tenants have an endpoint of their own.
func (b *ByTenant) Tenants() int { return len(b.tenants) }

// Deliver implements reporting.Deliverer: one attempt at the endpoint of the notification's tenant, and at no other. A notification of a
// tenant without an endpoint is sent nowhere and answered rejected, which is not tried again; the scheduler does not ask for it (DeliversTo).
func (b *ByTenant) Deliver(ctx context.Context, n r.Notification) r.DeliveryResult {
	w := b.endpoint(n.Tenant)
	if w == nil {
		return r.DeliveryResult{Outcome: r.DeliveryOutcomeRejected}
	}
	return w.Deliver(ctx, n)
}

var _ r.TenantDeliverer = (*ByTenant)(nil)
