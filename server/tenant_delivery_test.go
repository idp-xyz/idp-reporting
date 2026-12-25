package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/delivery/webhook"
	r "idp.local/reporting/reporting"
)

// tenantHook is one endpoint of a test: it checks each delivery with its own secret and keeps the bodies.
type tenantHook struct {
	*httptest.Server
	mu     sync.Mutex
	bodies []r.Notification
	bad    int
}

func newTenantHook(t *testing.T, secret string) *tenantHook {
	h := &tenantHook{}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		h.mu.Lock()
		defer h.mu.Unlock()
		var n r.Notification
		if !webhook.Verify([]byte(secret), b, req.Header.Get(webhook.SignatureHeader)) || json.Unmarshal(b, &n) != nil {
			h.bad++
		}
		h.bodies = append(h.bodies, n)
		w.WriteHeader(204)
	}))
	t.Cleanup(h.Close)
	return h
}

func (h *tenantHook) received(t *testing.T) []r.Notification {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.bad != 0 {
		t.Errorf("%d deliveries are not signed with this endpoint's secret", h.bad)
	}
	return append([]r.Notification(nil), h.bodies...)
}

// tenantWorld is a world of three tenants with a person each, all of them administrators; ownSecretEnv and theirSecretEnv name the secrets of the
// first two tenants' endpoints.
const ownSecretEnv, theirSecretEnv = "REPORTING_WEBHOOK_SECRET_OWN", "REPORTING_WEBHOOK_SECRET_THEIRS"

func tenantWorld(t *testing.T) *world {
	w := newWorld(t)
	type binding struct {
		bindingJSON
		Roles []string `json:"roles"`
	}
	var bindings []binding
	for tenant, subject := range map[string]string{testTenant: testSubject, "their-tenant": "their-person", "third-tenant": "third-person"} {
		if tenant != testTenant {
			c := w.cfg.Connections[0]
			c.Tenant = tenant
			w.cfg.Connections = append(w.cfg.Connections, c)
			w.sim.Grant(r.Owner{Identity: r.Identity{Tenant: tenant, Issuer: testIssuer, Subject: subject}, Integration: w.finance}, contractsim.DefaultGrant())
		}
		bindings = append(bindings, binding{bindingJSON{subject, testClient, tenant, []string{w.finance}}, []string{"viewer", "designer", "publisher", "issuer", "administrator"}})
	}
	b, err := json.Marshal(bindings)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, w.binds, b, 0o644)
	w.env = map[string]string{webhook.SecretEnv: testWebhookSecret, ownSecretEnv: "own-secret-Zq7-0123456789abcdef0123456789", theirSecretEnv: "their-secret-Zq7-0123456789abcdef01234567"}
	return w
}

// S16-C in the production server: the runs of a tenant with an endpoint of its own are delivered there, signed with its secret, and to no other;
// the others' go to the deployment's endpoint, or nowhere when it has none. The log says which kind of endpoint an attempt went to and names none,
// and each administrator is told of their own tenant's endpoint and nothing of another's.
func TestEachTenantsRunsAreDeliveredToItsOwnEndpointAlone(t *testing.T) {
	for _, withDefault := range []bool{true, false} {
		t.Run(fmt.Sprintf("default_%t", withDefault), func(t *testing.T) {
			w := tenantWorld(t)
			own, their, rest := newTenantHook(t, w.env[ownSecretEnv]), newTenantHook(t, w.env[theirSecretEnv]), newTenantHook(t, testWebhookSecret)
			h := &WebhookConfig{Tenants: []TenantWebhookConfig{
				{Tenant: testTenant, URL: own.URL + "/own-path", SecretEnv: ownSecretEnv, LoopbackHTTP: true},
				{Tenant: "their-tenant", URL: their.URL + "/their-path", SecretEnv: theirSecretEnv, LoopbackHTTP: true, Timeout: 5}}}
			if withDefault {
				h.URL, h.LoopbackHTTP = rest.URL+"/rest-path", true
			} else {
				delete(w.env, webhook.SecretEnv) // not needed without the deployment's endpoint
			}
			w.cfg.Schedules = &SchedulesConfig{Webhook: h}
			var offset atomic.Int64
			now := func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }
			w.sim.SetClock(now)
			ticks := make(chan time.Time)
			hooks := &Hooks{Scheduled: make(chan struct{}, 1)}
			s := startWith(t, w, WithStoreForTests(NewMemoryStoreForTests(now)), WithPollIntervalForTests(5*time.Millisecond), WithHooksForTests(hooks),
				WithScheduleTickerForTests(func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} }))
			if start := s.log.events(t, "start")[0]; start["webhook"] != true || start["webhook_tenants"] != float64(2) {
				t.Fatalf("%v", start)
			}
			tick := func() {
				t.Helper()
				ticks <- time.Now()
				select {
				case <-hooks.Scheduled:
				case <-time.After(10 * time.Second):
					t.Fatal("no pass of the scheduler")
				}
			}
			next := time.Now().UTC().Truncate(time.Minute).Add(time.Minute)
			in := map[string]any{"name": "AR daily", "query": contractsim.FinancialQuery(), "recurrence": map[string]any{"frequency": "daily", "at": next.Format("15:04"), "timezone": "UTC"}}
			people := []struct {
				tenant, subject string
				hook            *tenantHook
				kind            string
			}{{testTenant, testSubject, own, "tenant"}, {"their-tenant", "their-person", their, "tenant"}, {"third-tenant", "third-person", rest, "default"}}
			ids := make([]string, len(people))
			token := func(n int) string { return mint(t, w.keys[0], claims{Sub: people[n].subject}) }
			for n := range people {
				code, _, body := s.do(t, "POST", "/api/reporting/v1/schedules", token(n), in, "Idempotency-Key", "s1")
				var v r.ScheduleView
				if code != 201 || json.Unmarshal(body, &v) != nil {
					t.Fatal(code, string(body))
				}
				ids[n] = v.ID
			}
			offset.Store(int64(time.Until(next) + time.Second))
			runs := make([]r.RunView, len(people))
			for deadline, ended := time.Now().Add(20*time.Second), false; !ended; {
				tick()
				ended = true
				for n := range people {
					var list []r.RunView
					code, _, body := s.do(t, "GET", "/api/reporting/v1/schedules/"+ids[n]+"/runs", token(n), nil)
					if code != 200 || json.Unmarshal(body, &list) != nil || len(list) != 1 {
						t.Fatal(code, string(body))
					}
					runs[n] = list[0]
					ended = ended && runs[n].State == r.RunSucceeded
				}
				if time.Now().After(deadline) {
					t.Fatalf("the runs did not end: %+v", runs)
				}
				offset.Add(int64(r.RunRecheck))
				time.Sleep(20 * time.Millisecond)
			}
			lines := map[any]map[string]any{}
			for _, l := range s.log.events(t, "delivery") {
				lines[l["run_id"]] = l
			}
			for n, p := range people {
				got, line := p.hook.received(t), lines[runs[n].ID]
				if p.hook == rest && !withDefault {
					if len(got) != 0 || line != nil || runs[n].Delivery != r.DeliveryNone {
						t.Errorf("a tenant without an endpoint: %+v %v %+v", got, line, runs[n])
					}
					continue
				}
				if len(got) != 1 || got[0].Tenant != p.tenant || got[0].Subject != p.subject || got[0].RunID != runs[n].ID || runs[n].Delivery != r.DeliveryDelivered {
					t.Errorf("tenant %s: its endpoint was sent %+v, its run is %+v", p.tenant, got, runs[n])
				}
				if line["endpoint"] != p.kind || line["outcome"] != "delivered" || line["deliverer"] != "webhook" {
					t.Errorf("tenant %s: the delivery line is %v", p.tenant, line)
				}
			}
			for _, hidden := range []string{own.URL, their.URL, rest.URL, "-path", "secret-Zq7", ownSecretEnv, "their-tenant"} {
				for _, l := range s.log.events(t, "delivery") {
					if strings.Contains(fmt.Sprint(l), hidden) {
						t.Errorf("a delivery line names %q: %v", hidden, l)
					}
				}
			}
			if log := s.log.String(); strings.Contains(log, own.URL) || strings.Contains(log, "secret-Zq7") {
				t.Error("the log names an endpoint or a secret")
			}
			// The administrator's view, of each tenant.
			for n, p := range people {
				code, _, body := s.do(t, "GET", "/api/reporting/v1/admin/configuration", token(n), nil)
				host, configured, isOwn := strings.TrimPrefix(p.hook.URL, "http://"), p.kind == "tenant" || withDefault, p.kind == "tenant"
				want := fmt.Sprintf(`"webhook":%t,"webhook_host":"%s","webhook_own":%t`, configured, host, isOwn)
				if !configured {
					want = `"webhook":false,"webhook_own":false`
				}
				if code != 200 || !strings.Contains(string(body), want) {
					t.Errorf("the view of tenant %s: %d %s, want %s", p.tenant, code, body, want)
				}
				for m, q := range people {
					if m != n && (strings.Contains(string(body), strings.TrimPrefix(q.hook.URL, "http://")) || strings.Contains(string(body), q.tenant)) {
						t.Errorf("the view of tenant %s tells of tenant %s: %s", p.tenant, q.tenant, body)
					}
				}
				if strings.Contains(string(body), "-path") || strings.Contains(string(body), "REPORTING_WEBHOOK") {
					t.Errorf("the view names a path or a variable: %s", body)
				}
			}
		})
	}
}

// Every endpoint needs its secret at the start; two endpoints may not sign with one. A refusal names the variable, and no secret, endpoint or tenant.
func TestTheEndpointsNeedTheirSecrets(t *testing.T) {
	const good = "own-secret-Zq7-0123456789abcdef0123456789"
	for name, c := range map[string]struct {
		env   map[string]string
		wants string
	}{
		"the tenant's is not set":            {map[string]string{ownSecretEnv: ""}, ownSecretEnv + " must be set"},
		"the tenant's is short":              {map[string]string{ownSecretEnv: "short-Zq7"}, ownSecretEnv + " must hold 32 to 1024 bytes"},
		"the other tenant's is not set":      {map[string]string{theirSecretEnv: ""}, theirSecretEnv + " must be set"},
		"the deployment's is not set":        {map[string]string{webhook.SecretEnv: ""}, webhook.SecretEnv + " must be set"},
		"two tenants sign with one":          {map[string]string{ownSecretEnv: good, theirSecretEnv: good}, "the same secret"},
		"a tenant signs as the deployment's": {map[string]string{ownSecretEnv: testWebhookSecret}, "the same secret"},
	} {
		w := tenantWorld(t)
		for k, v := range c.env {
			w.env[k] = v
		}
		w.cfg.Schedules = &SchedulesConfig{Webhook: &WebhookConfig{URL: "https://hooks.example/rest", Tenants: []TenantWebhookConfig{
			{Tenant: testTenant, URL: "https://hooks.example/own", SecretEnv: ownSecretEnv}, {Tenant: "their-tenant", URL: "https://hooks.example/their", SecretEnv: theirSecretEnv}}}}
		_, err := Start(t.Context(), w.cfg, w.registry(), w.getenv, io.Discard, WithStoreForTests(NewMemoryStoreForTests(time.Now)))
		var se *StartError
		if !errors.As(err, &se) || se.Step != StepSecrets || !strings.Contains(se.Reason, c.wants) || strings.Contains(err.Error(), "Zq7") || strings.Contains(err.Error(), "hooks.example") || strings.Contains(err.Error(), "their-tenant") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The section of the endpoints is refused before anything starts. No refusal carries a value, and a tenant that no connection names is refused: its
// runs would go to the deployment's endpoint.
func TestTheEndpointsOfTheTenants(t *testing.T) {
	valid := func() *WebhookConfig {
		return &WebhookConfig{Tenants: []TenantWebhookConfig{{Tenant: testTenant, URL: "https://hooks.example/own", SecretEnv: ownSecretEnv}, {Tenant: "their-tenant", URL: "https://hooks.example/own", SecretEnv: theirSecretEnv, Timeout: 30}}}
	}
	w := tenantWorld(t)
	try := func(h *WebhookConfig) error {
		cfg := w.cfg
		cfg.Schedules = &SchedulesConfig{Webhook: h}
		return cfg.Validate()
	}
	if err := try(valid()); err != nil {
		t.Fatalf("two tenants without the deployment's endpoint: %v", err)
	}
	h := valid()
	h.URL, h.Timeout = "https://hooks.example/rest", 7
	if err := try(h); err != nil {
		t.Fatalf("two tenants and the deployment's endpoint: %v", err)
	}
	for name, c := range map[string]struct {
		change func(*WebhookConfig)
		field  string
	}{
		"no endpoint at all":            {func(h *WebhookConfig) { h.Tenants = nil }, "schedules.webhook.url"},
		"a timeout of no endpoint":      {func(h *WebhookConfig) { h.Timeout = 5 }, "schedules.webhook.url"},
		"loopback of no endpoint":       {func(h *WebhookConfig) { h.LoopbackHTTP = true }, "schedules.webhook.url"},
		"plain http for the deployment": {func(h *WebhookConfig) { h.URL = "http://hidden.example/" }, "schedules.webhook.url"},
		"plain http":                    {func(h *WebhookConfig) { h.Tenants[1].URL = "http://hidden.example/" }, "schedules.webhook.tenants[1].url"},
		"plain http without the switch": {func(h *WebhookConfig) { h.Tenants[0].URL = "http://127.0.0.1/hidden" }, "schedules.webhook.tenants[0].url"},
		"no address":                    {func(h *WebhookConfig) { h.Tenants[0].URL = "" }, "schedules.webhook.tenants[0].url"},
		"the deployment's switch is not ours": {func(h *WebhookConfig) {
			h.URL, h.LoopbackHTTP, h.Tenants[0].URL = "http://127.0.0.1/", true, "http://127.0.0.1/hidden"
		}, "schedules.webhook.tenants[0].url"},
		"a long wait":               {func(h *WebhookConfig) { h.Tenants[1].Timeout = 31 }, "schedules.webhook.tenants[1].timeout"},
		"a wait of less":            {func(h *WebhookConfig) { h.Tenants[0].Timeout = -1 }, "schedules.webhook.tenants[0].timeout"},
		"a tenant of no connection": {func(h *WebhookConfig) { h.Tenants[1].Tenant = "hidden" }, "schedules.webhook.tenants[1].tenant"},
		"a tenant in another case":  {func(h *WebhookConfig) { h.Tenants[1].Tenant = "THEIR-tenant" }, "schedules.webhook.tenants[1].tenant"},
		"no tenant":                 {func(h *WebhookConfig) { h.Tenants[0].Tenant = "" }, "schedules.webhook.tenants[0].tenant"},
		"a tenant twice":            {func(h *WebhookConfig) { h.Tenants[1].Tenant = testTenant }, "schedules.webhook.tenants[1].tenant"},
		"no name of a secret":       {func(h *WebhookConfig) { h.Tenants[0].SecretEnv = "" }, "schedules.webhook.tenants[0].secret_env"},
		"the secret itself":         {func(h *WebhookConfig) { h.Tenants[0].SecretEnv = "hidden-0123456789abcdef0123456789abcdef" }, "schedules.webhook.tenants[0].secret_env"},
		"the deployment's secret":   {func(h *WebhookConfig) { h.Tenants[0].SecretEnv = webhook.SecretEnv }, "schedules.webhook.tenants[0].secret_env"},
		"the store's secret":        {func(h *WebhookConfig) { h.Tenants[0].SecretEnv = StoreDSNEnv }, "schedules.webhook.tenants[0].secret_env"},
		"a secret of two":           {func(h *WebhookConfig) { h.Tenants[1].SecretEnv = ownSecretEnv }, "schedules.webhook.tenants[1].secret_env"},
	} {
		h := valid()
		c.change(h)
		if err := try(h); err == nil || !strings.Contains(err.Error(), c.field) || strings.Contains(err.Error(), "hidden") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// At most 64.
	many := w.cfg
	many.Connections = nil
	h = &WebhookConfig{}
	for n := range webhook.MaxTenants + 1 {
		c := w.cfg.Connections[0]
		c.Tenant = fmt.Sprint("t", n)
		many.Connections = append(many.Connections, c)
		h.Tenants = append(h.Tenants, TenantWebhookConfig{Tenant: c.Tenant, URL: "https://hooks.example/", SecretEnv: fmt.Sprint(webhook.SecretEnvPrefix, n)})
	}
	many.Schedules = &SchedulesConfig{Webhook: h}
	if err := many.Validate(); err == nil || !strings.Contains(err.Error(), "at most 64") {
		t.Errorf("65 tenants: %v", err)
	}
	h.Tenants = h.Tenants[:webhook.MaxTenants]
	if err := many.Validate(); err != nil {
		t.Errorf("64 tenants: %v", err)
	}
	// The secret is never the file's, and a tenant's secret is never PHI's key.
	if _, err := ParseConfig([]byte(`{"schedules":{"webhook":{"tenants":[{"tenant":"t","secret":"hidden"}]}}}`)); err == nil || strings.Contains(err.Error(), "hidden") {
		t.Errorf("an inline secret: %v", err)
	}
	p, _ := labelWorld(t)
	p.cfg.PHI.AuthEnv = ownSecretEnv
	if err := p.cfg.Validate(); err == nil || !strings.Contains(err.Error(), "phi.auth_env") {
		t.Errorf("a tenant's webhook secret as PHI's key: %v", err)
	}
}

// The retention of the runs, in days, is what each sweep is asked for.
func TestTheRetentionOfTheRuns(t *testing.T) {
	const day = 24 * time.Hour
	w := newWorld(t)
	if o, err := w.cfg.SweepOptions().Resolved(); err != nil || o.RunRetention != 90*day {
		t.Errorf("without the section: %+v %v", o, err)
	}
	for days, want := range map[int]time.Duration{0: 90 * day, 7: 7 * day, 90: 90 * day, 3650: 3650 * day} {
		w.cfg.Schedules = &SchedulesConfig{RunRetention: days}
		w.cfg.Retention.Grace = 600
		if err := w.cfg.Validate(); err != nil {
			t.Fatal(days, err)
		}
		if o, err := w.cfg.SweepOptions().Resolved(); err != nil || o.RunRetention != want || o.Grace != 10*time.Minute {
			t.Errorf("%d days: %+v %v", days, o, err)
		}
	}
	// 213504 days is a duration that wraps around to less than a day.
	for _, days := range []int{-1, 1, 6, 3651, 213504, 1 << 40} {
		w.cfg.Schedules = &SchedulesConfig{RunRetention: days}
		if err := w.cfg.Validate(); err == nil || !strings.Contains(err.Error(), "schedules.run_retention") {
			t.Errorf("%d days: %v", days, err)
		}
	}
}

// The sweep loop of the server deletes a run that ended longer ago than the configuration keeps it, and says how many in its line.
func TestTheServersSweepDeletesTheOldRuns(t *testing.T) {
	w := newWorld(t)
	w.cfg.Schedules = &SchedulesConfig{RunRetention: 7}
	w.cfg.Retention.SweepInterval = 60
	var offset atomic.Int64
	now := func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }
	w.sim.SetClock(now)
	ticks, sweeps := make(chan time.Time), make(chan time.Time)
	hooks := &Hooks{Scheduled: make(chan struct{}, 1), Swept: make(chan struct{}, 1)}
	store := NewMemoryStoreForTests(now)
	s := startWith(t, w, WithStoreForTests(store), WithPollIntervalForTests(5*time.Millisecond), WithHooksForTests(hooks),
		WithSweepTickerForTests(func(time.Duration) (<-chan time.Time, func()) { return sweeps, func() {} }),
		WithScheduleTickerForTests(func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} }))
	token := mint(t, w.keys[0], claims{})
	run := scheduleRuns(t, s, token, &offset, ticks, hooks)
	if code, _, body := s.do(t, "DELETE", "/api/reporting/v1/schedules/"+run.ScheduleID, token, nil); code/100 != 2 {
		t.Fatal(code, string(body))
	}
	sweep := func(runs, schedules float64) {
		t.Helper()
		before := len(s.log.events(t, "sweep"))
		sweeps <- time.Now()
		<-hooks.Swept
		lines := s.log.events(t, "sweep")
		if len(lines) != before+1 || lines[before]["runs"] != runs || lines[before]["schedules"] != schedules {
			t.Fatalf("%v, want %v runs and %v schedules", lines, runs, schedules)
		}
	}
	offset.Add(int64(7*24*time.Hour - time.Hour))
	sweep(0, 0)
	offset.Add(int64(2 * time.Hour))
	sweep(1, 1)
}

// check-config counts the endpoints and says how many of their secrets are set; it names no tenant, no endpoint and no secret.
func TestCheckConfigCountsTheEndpoints(t *testing.T) {
	w := tenantWorld(t)
	w.cfg.Schedules = &SchedulesConfig{Webhook: &WebhookConfig{URL: "https://hooks.example/rest", Tenants: []TenantWebhookConfig{
		{Tenant: testTenant, URL: "https://hooks.example/own", SecretEnv: ownSecretEnv}, {Tenant: "their-tenant", URL: "https://hooks.example/their", SecretEnv: theirSecretEnv}}}}
	run := func() string {
		t.Helper()
		var out, errs bytes.Buffer
		if code := Execute(context.Background(), []string{"reporting-server", "check-config", "-config", writeConfigFile(t, w)}, w.registry(), w.getenv, &out, &errs, nil); code != 0 {
			t.Fatal(code, errs.String())
		}
		text := out.String()
		for _, hidden := range []string{"hooks.example", "Zq7", "their-tenant"} {
			if strings.Contains(text, hidden) {
				t.Errorf("check-config prints %q: %s", hidden, text)
			}
		}
		return text
	}
	if text := run(); !strings.Contains(text, "webhook: the deployment's endpoint true, tenants with an endpoint of their own: 2\n") || !strings.Contains(text, "webhook signing secrets 3 of 3 set") {
		t.Error(text)
	}
	w.env[theirSecretEnv] = ""
	if text := run(); !strings.Contains(text, "webhook signing secrets 2 of 3 set") {
		t.Error(text)
	}
	w.cfg.Schedules.Webhook.URL = ""
	if text := run(); !strings.Contains(text, "webhook: the deployment's endpoint false, tenants with an endpoint of their own: 2\n") || !strings.Contains(text, "webhook signing secrets 1 of 2 set") {
		t.Error(text)
	}
	w.cfg.Schedules = nil
	if text := run(); strings.Contains(text, "webhook") {
		t.Error(text)
	}
}
