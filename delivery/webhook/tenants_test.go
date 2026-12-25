package webhook_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"idp.local/reporting/delivery/webhook"
	r "idp.local/reporting/reporting"
)

func secretOf(name string) []byte { return []byte(strings.Repeat(name+"-", 40)[:40]) }

// tenantReceiver is one endpoint of a test: the tenants named in the bodies it was sent, and how many it could not verify with its own secret.
type tenantReceiver struct {
	*httptest.Server
	mu     sync.Mutex
	bodies []string
	bad    int
}

func newTenantReceiver(t *testing.T, secret []byte, status int) *tenantReceiver {
	v := &tenantReceiver{}
	v.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		v.mu.Lock()
		defer v.mu.Unlock()
		v.bodies = append(v.bodies, string(b))
		if !webhook.Verify(secret, b, req.Header.Get(webhook.SignatureHeader)) {
			v.bad++
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(v.Close)
	return v
}

func (v *tenantReceiver) seen() (int, int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.bodies), v.bad
}

func (v *tenantReceiver) hook(t *testing.T, secret []byte) *webhook.Webhook {
	t.Helper()
	w, e := webhook.New(webhook.Config{URL: v.URL, Secret: secret, LoopbackHTTP: true})
	if e != nil {
		t.Fatal(e)
	}
	return w
}

// S16-C: a tenant's notifications go to its own endpoint, signed with its own secret, and to no other, also when that endpoint refuses them; the
// others go to the deployment's endpoint, and nowhere without one. A tenant is matched exactly.
func TestANotificationGoesToTheEndpointOfItsTenantAlone(t *testing.T) {
	const delivered, server = r.DeliveryOutcomeDelivered, r.DeliveryOutcomeServerError
	for _, withDefault := range []bool{true, false} {
		a, b, rest := newTenantReceiver(t, secretOf("a"), 204), newTenantReceiver(t, secretOf("b"), 500), newTenantReceiver(t, secretOf("rest"), 204)
		var fallback *webhook.Webhook
		if withDefault {
			fallback = rest.hook(t, secretOf("rest"))
		}
		v, e := webhook.NewByTenant(fallback, map[string]*webhook.Webhook{"a": a.hook(t, secretOf("a")), "b": b.hook(t, secretOf("b"))})
		if e != nil || v.Tenants() != 2 {
			t.Fatal(e)
		}
		want := map[string][4]int{ // what a, b and the deployment's endpoint have been sent in all, after the tenant's
			"a": {1, 0, 0, 204}, "b": {1, 1, 0, 500}, "A": {1, 1, 1, 204}, "a ": {1, 1, 2, 204}, "": {1, 1, 3, 204}, "other": {1, 1, 4, 204}}
		for _, tenant := range []string{"a", "b", "A", "a ", "", "other"} {
			n := notification()
			n.Tenant = tenant
			own := tenant == "a" || tenant == "b"
			kind, result := webhook.EndpointDefault, r.DeliveryResult{Outcome: delivered, Status: 204}
			switch {
			case tenant == "b":
				kind, result = webhook.EndpointTenant, r.DeliveryResult{Outcome: server, Status: 500}
			case own:
				kind = webhook.EndpointTenant
			case !withDefault:
				kind, result = "", r.DeliveryResult{Outcome: r.DeliveryOutcomeRejected}
			}
			if got := v.EndpointKind(tenant); got != kind || v.DeliversTo(tenant) != (own || withDefault) {
				t.Errorf("tenant %q (default %t): %q %t", tenant, withDefault, got, v.DeliversTo(tenant))
			}
			if got := v.Deliver(context.Background(), n); got != result {
				t.Errorf("tenant %q (default %t): %+v, want %+v", tenant, withDefault, got, result)
			}
			sent := want[tenant]
			if !withDefault {
				sent[2] = 0
			}
			for k, x := range []*tenantReceiver{a, b, rest} {
				if got, bad := x.seen(); got != sent[k] || bad != 0 {
					t.Fatalf("after tenant %q (default %t), endpoint %d was sent %d (%d not signed with its secret), want %d", tenant, withDefault, k, got, bad, sent[k])
				}
			}
		}
	}
}

// A composition without an endpoint, of more than 64 tenants, of a tenant without a name or an endpoint, or in which one receiver could sign as
// another's is refused with one text that names none of them.
func TestACompositionByTenantIsRefused(t *testing.T) {
	hook := func(secret string) *webhook.Webhook {
		w, e := webhook.New(webhook.Config{URL: "https://hooks.example/hidden", Secret: secretOf(secret)})
		if e != nil {
			t.Fatal(e)
		}
		return w
	}
	many := map[string]*webhook.Webhook{}
	for n := range webhook.MaxTenants {
		many[fmt.Sprint("t", n)] = hook(fmt.Sprint("hidden-", n))
	}
	if _, e := webhook.NewByTenant(hook("rest"), many); e != nil {
		t.Fatalf("%d tenants: %v", len(many), e)
	}
	many["one-more"] = hook("one-more")
	same := hook("same")
	for name, c := range map[string]struct {
		fallback *webhook.Webhook
		tenants  map[string]*webhook.Webhook
	}{
		"nothing":                               {},
		"too many":                              {nil, many},
		"no name":                               {nil, map[string]*webhook.Webhook{"": hook("a")}},
		"no endpoint":                           {hook("rest"), map[string]*webhook.Webhook{"hidden": nil}},
		"two tenants with a secret":             {nil, map[string]*webhook.Webhook{"hidden": hook("a"), "b": hook("a")}},
		"a tenant with the deployment's secret": {hook("a"), map[string]*webhook.Webhook{"hidden": hook("a")}},
		"one endpoint for two":                  {nil, map[string]*webhook.Webhook{"hidden": same, "b": same}},
	} {
		if v, e := webhook.NewByTenant(c.fallback, c.tenants); !errors.Is(e, webhook.ErrTenants) || v != nil || strings.Contains(e.Error(), "hidden") {
			t.Errorf("%s: %v", name, e)
		}
	}
	if v, e := webhook.NewByTenant(hook("rest"), nil); e != nil || !v.DeliversTo("anyone") || v.Tenants() != 0 {
		t.Errorf("the deployment's endpoint alone: %v", e)
	}
}

// The name of the variable that holds a tenant's secret: the prefix and 1 to 32 upper-case letters, digits or underscores.
func TestTheNameOfATenantsSecret(t *testing.T) {
	const prefix = "REPORTING_WEBHOOK_SECRET_"
	for name, want := range map[string]bool{
		prefix + "ACME": true, prefix + "A": true, prefix + "ACME_2": true, prefix + "0": true, prefix + strings.Repeat("A", 32): true,
		"REPORTING_WEBHOOK_SECRET": false, prefix: false, prefix + strings.Repeat("A", 33): false, prefix + "acme": false, prefix + "A-B": false,
		prefix + "A\n": false, "X" + prefix + "A": false, "REPORTING_STORE_DSN": false, "": false,
	} {
		if got := webhook.ValidSecretEnv(name); got != want {
			t.Errorf("%q: %t", name, got)
		}
	}
}
