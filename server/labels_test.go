package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"idp.local/reporting/storage/objects"
)

const (
	testPHIKey    = "phi-key-7c1e0d"
	testPHIKeyEnv = "LABEL_PRINTING_KEY"
	labelsAPI     = "/api/reporting/v1/labels"
	testLabelName = "Carton of the secret customer"
)

func testLabel() map[string]any {
	return map[string]any{"schema_version": "1.0", "kind": "label", "name": testLabelName, "width": 100, "height": 50, "dpi": 203,
		"fields":   []any{map[string]any{"name": "sku", "label": "物料", "type": "text", "required": true, "max_length": 20, "sample": "A-1"}},
		"elements": []any{map[string]any{"id": "e1", "type": "text", "x": 2, "y": 2, "width": 50, "height": 10, "field": "sku", "font_size": 10}}}
}

// fakePHI answers as PHI does, as far as this server asks it, and keeps the versions it is given.
type fakePHI struct {
	mu       sync.Mutex
	away     bool // it draws, and takes no version
	refuse   string
	versions map[string]string // path -> status
	calls    []string
	strange  []string // requests without the key, the tenant or the role
}

func (p *fakePHI) set(away bool, refuse string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.away, p.refuse = away, refuse
}

func (p *fakePHI) seen() ([]string, []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	calls := p.calls
	p.calls = nil
	return calls, p.strange
}

func (p *fakePHI) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	p.mu.Lock()
	defer p.mu.Unlock()
	call := req.Method + " " + req.URL.Path
	p.calls = append(p.calls, call)
	if req.Header.Get("X-API-Key") != testPHIKey || req.Header.Get("X-Tenant-ID") != "phi-main" || req.Header.Get("X-Phi-Roles") != "designer" {
		p.strange = append(p.strange, call)
	}
	fail := func(status int, code, message string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": message}})
	}
	switch path := strings.TrimPrefix(req.URL.Path, "/v1"); {
	case call == "GET /v1/label-capabilities":
		_, _ = io.WriteString(w, `{"source_format":"phi-node-ir","compiler_version":"phi-node-ir/v1","unit":"0.01mm","dpi":[203],"rotations":[0],"output_formats":["zpl","tspl"],"max_image_bytes":1024,`+
			`"node_types":[{"type":"text","output_formats":["zpl","tspl"]},{"type":"group","output_formats":["zpl","tspl"]}],"symbologies":[]}`)
	case call == "POST /v1/previews":
		w.Header().Set("Content-Type", "image/png")
		_, _ = io.WriteString(w, "\x89PNG\r\n\x1a\n")
	case p.away:
		w.WriteHeader(503)
	case p.refuse != "" && req.Method == "PUT":
		fail(422, "RENDER.SOURCE_INVALID", p.refuse)
	case req.Method == "PUT":
		var in struct {
			Checksum string `json:"source_checksum"`
		}
		_ = json.Unmarshal(body, &in)
		p.versions[path] = in.Checksum
		p.answer(w, 201, path, "published")
	case p.versions[strings.TrimSuffix(path, "/withdraw")] != "":
		p.answer(w, 200, strings.TrimSuffix(path, "/withdraw"), "withdrawn")
	default:
		fail(404, "RENDER.TEMPLATE_NOT_FOUND", "no such template")
	}
}

func (p *fakePHI) answer(w http.ResponseWriter, status int, path, state string) {
	parts := strings.Split(path, "/") // "", templates, id, versions, n
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"template_id": parts[2], "version": json.Number(parts[4]), "status": state, "source_checksum": p.versions[path]})
}

func labelWorld(t *testing.T) (*world, *fakePHI) {
	t.Helper()
	w, p := newWorld(t), &fakePHI{versions: map[string]string{}}
	s := httptest.NewServer(p)
	t.Cleanup(s.Close)
	w.cfg.PHI = &PHIConfig{URL: s.URL, AuthEnv: testPHIKeyEnv, LoopbackHTTP: true, Tenants: []PHITenant{{Tenant: testTenant, PHITenant: "phi-main"}}}
	w.env = map[string]string{testPHIKeyEnv: testPHIKey}
	return w, p
}

// L2 in the production server: a person saves and publishes; PHI is away, so the version waits and is sent again until PHI has it; another
// version is refused in PHI's words; the first is withdrawn there too. The log says each attempt, and nothing of the label, PHI or its key.
func TestTheServerTellsPHIWhatIsPublished(t *testing.T) {
	w, phi := labelWorld(t)
	var offset atomic.Int64
	now := func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }
	w.sim.SetClock(now)
	ticks, hooks := make(chan time.Time), &Hooks{Labelled: make(chan struct{}, 1)}
	s := startWith(t, w, WithStoreForTests(NewMemoryStoreForTests(now)), WithHooksForTests(hooks), WithLabelTickerForTests(func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} }))
	if start := s.log.events(t, "start")[0]; start["phi"] != true {
		t.Fatalf("%v", start)
	}
	token := mint(t, w.keys[0], claims{})
	passed := func() {
		t.Helper()
		select {
		case <-hooks.Labelled:
		case <-time.After(10 * time.Second):
			t.Fatal("no pass of the labels' sender")
		}
	}
	status := func(id string, version int) string {
		t.Helper()
		var v struct {
			Versions []struct {
				Version int
				Status  string
				Code    string
				Reason  string
			}
		}
		if code, _, body := s.do(t, "GET", labelsAPI+"/"+id+"/release", token, nil); code != 200 || json.Unmarshal(body, &v) != nil {
			t.Fatal(code, string(body))
		}
		for _, x := range v.Versions {
			if x.Version == version {
				return strings.TrimSpace(x.Status + " " + x.Code + " " + x.Reason)
			}
		}
		return "nothing"
	}
	save := func(id string, expected int) string {
		t.Helper()
		var v struct{ ID string }
		if code, _, body := s.do(t, "POST", labelsAPI, token, map[string]any{"id": id, "expected_version": expected, "template": testLabel()}); code != 201 || json.Unmarshal(body, &v) != nil {
			t.Fatal(code, string(body))
		}
		return v.ID
	}
	release := func(id, action string, version, expected int) {
		t.Helper()
		if code, _, body := s.do(t, "POST", labelsAPI+"/"+id+"/release", token, map[string]any{"action": action, "version": version, "expected_revision": expected}); code != 200 {
			t.Fatal(code, string(body))
		}
	}
	id := save("", 0)
	phi.set(true, "")
	release(id, "publish", 1, 0)
	passed() // the release itself woke the sender
	if got := status(id, 1); got != "waiting PHI_UNAVAILABLE" {
		t.Fatal(got)
	}
	// It is not sent again before its time.
	phi.seen()
	ticks <- time.Now()
	passed()
	if calls, _ := phi.seen(); len(calls) != 0 {
		t.Fatalf("PHI is asked again at once: %q", calls)
	}
	phi.set(false, "")
	offset.Store(int64(11 * time.Second))
	ticks <- time.Now()
	passed()
	if got := status(id, 1); got != "in_phi" {
		t.Fatal(got)
	}
	path := "/v1/templates/" + id + "/versions/"
	if calls, _ := phi.seen(); strings.Join(calls, ",") != "PUT "+path+"1" {
		t.Fatalf("%q", calls)
	}
	save(id, 1)
	phi.set(false, "nodes[0]: the words of PHI")
	release(id, "publish", 2, 1)
	passed()
	if got := status(id, 2); got != "refused PHI_REFUSED nodes[0]: the words of PHI" {
		t.Fatal(got)
	}
	release(id, "withdraw", 1, 2)
	passed()
	if got := status(id, 1); got != "withdrawn" {
		t.Fatal(got)
	}
	if calls, strange := phi.seen(); calls[len(calls)-1] != "POST "+path+"1/withdraw" || len(strange) != 0 {
		t.Fatalf("%q, without its headers %q", calls, strange)
	}
	lines := s.log.events(t, "label_message")
	want := []map[string]any{
		{"version": 1.0, "action": "publish", "attempt": 1.0, "state": "waiting", "code": "PHI_UNAVAILABLE", "level": "warn"},
		{"version": 1.0, "action": "publish", "attempt": 2.0, "state": "done", "level": "info"},
		{"version": 2.0, "action": "publish", "attempt": 1.0, "state": "refused", "code": "PHI_REFUSED", "level": "warn"},
		{"version": 1.0, "action": "withdraw", "attempt": 1.0, "state": "done", "level": "info"},
	}
	if len(lines) != len(want) {
		t.Fatalf("%v", lines)
	}
	for i, l := range lines {
		for k, v := range want[i] {
			if l[k] != v {
				t.Errorf("line %d: %s is %v, want %v", i, k, l[k], v)
			}
		}
		if l["label_id"] != id {
			t.Errorf("line %d: %v", i, l)
		}
	}
	if text := s.log.String(); strings.Contains(text, testPHIKey) || strings.Contains(text, w.cfg.PHI.URL) || strings.Contains(text, testLabelName) || strings.Contains(text, "words of PHI") {
		t.Errorf("the log carries the key, the address, the label or PHI's words: %s", text)
	}
	out := string(s.metrics.write(gauges{}, "test"))
	for _, line := range []string{`reporting_label_messages_total{outcome="PHI_REFUSED"} 1`, `reporting_label_messages_total{outcome="PHI_UNAVAILABLE"} 1`, `reporting_label_messages_total{outcome="done"} 2`} {
		if !strings.Contains(out, line+"\n") {
			t.Errorf("no %s in the metrics", line)
		}
	}
}

// Without the section there is no sender, and the API says that this deployment has no labels.
func TestADeploymentWithoutPHIStarts(t *testing.T) {
	w := newWorld(t)
	s := startWith(t, w, WithStoreForTests(NewMemoryStoreForTests(time.Now)))
	if start := s.log.events(t, "start")[0]; start["phi"] != false || s.labels != nil {
		t.Fatalf("%v", start)
	}
	if code, _, body := s.do(t, "GET", labelsAPI, mint(t, w.keys[0], claims{}), nil); code != 200 || strings.TrimSpace(string(body)) != `{"labels":[],"phi":false}` {
		t.Fatal(code, string(body))
	}
}

// The phi section is refused before anything starts, and no refusal carries a value.
func TestThePHISection(t *testing.T) {
	good, _ := labelWorld(t)
	if err := good.cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		change func(*PHIConfig)
		field  string
	}{
		"plain http":              {func(p *PHIConfig) { p.URL = "http://phi.example" }, "phi.url"},
		"http without its switch": {func(p *PHIConfig) { p.LoopbackHTTP = false }, "phi.url"},
		"a query":                 {func(p *PHIConfig) { p.URL = "https://phi.example/?hidden=1" }, "phi.url"},
		"no name of a key":        {func(p *PHIConfig) { p.AuthEnv = "" }, "phi.auth_env"},
		"the key itself":          {func(p *PHIConfig) { p.AuthEnv = "phi-hidden" }, "phi.auth_env"},
		"the store's secret":      {func(p *PHIConfig) { p.AuthEnv = StoreDSNEnv }, "phi.auth_env"},
		"the bucket's secret":     {func(p *PHIConfig) { p.AuthEnv = objects.SecretKeyEnv }, "phi.auth_env"},
		"a long wait":             {func(p *PHIConfig) { p.Timeout = 31 }, "phi.timeout"},
		"a wait of less":          {func(p *PHIConfig) { p.Timeout = -1 }, "phi.timeout"},
		"an authority for http":   {func(p *PHIConfig) { p.CAFile = "/hidden.pem" }, "phi.ca_file"},
		"nobody":                  {func(p *PHIConfig) { p.Tenants = nil }, "phi.tenants"},
		"a tenant of no source":   {func(p *PHIConfig) { p.Tenants = []PHITenant{{"hidden", "a"}} }, "phi.tenants[0].tenant"},
		"a tenant twice":          {func(p *PHIConfig) { p.Tenants = []PHITenant{{testTenant, "a"}, {testTenant, "b"}} }, "phi.tenants[1].tenant"},
		"no tenant there":         {func(p *PHIConfig) { p.Tenants = []PHITenant{{testTenant, ""}} }, "phi.tenants[0].phi_tenant"},
	} {
		w, _ := labelWorld(t)
		c.change(w.cfg.PHI)
		if err := w.cfg.Validate(); err == nil || !strings.Contains(err.Error(), c.field) || strings.Contains(err.Error(), "hidden") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Two tenants of ours in one of PHI's would print each other's labels.
	w, _ := labelWorld(t)
	other := w.cfg.Connections[0]
	other.Tenant = "second"
	w.cfg.Connections = append(w.cfg.Connections, other)
	w.cfg.PHI.Tenants = []PHITenant{{testTenant, "a"}, {"second", "a"}}
	if err := w.cfg.Validate(); err == nil || !strings.Contains(err.Error(), "phi.tenants[1].phi_tenant") {
		t.Errorf("one tenant of PHI's for two: %v", err)
	}
	for name, key := range map[string]string{"not set": "", "two lines": "hidden\nX-Tenant-ID: other"} {
		w, _ := labelWorld(t)
		w.env = map[string]string{testPHIKeyEnv: key}
		_, err := Start(t.Context(), w.cfg, w.registry(), w.getenv, io.Discard, WithStoreForTests(NewMemoryStoreForTests(time.Now)))
		var se *StartError
		if !errors.As(err, &se) || se.Step != StepSecrets || !strings.Contains(se.Reason, "phi") || strings.Contains(err.Error(), "hidden") {
			t.Errorf("a key that is %s: %v", name, err)
		}
	}
}

// check-config says that labels go to PHI and asks nobody; check-connections asks PHI as each tenant.
func TestTheChecksOfPHI(t *testing.T) {
	w, phi := labelWorld(t)
	run := func(command string) (int, string) {
		var out, errs bytes.Buffer
		code := Execute(context.Background(), []string{"reporting-server", command, "-config", writeConfigFile(t, w)}, w.registry(), w.getenv, &out, &errs, nil)
		text := out.String() + errs.String()
		if strings.Contains(text, testPHIKey) || strings.Contains(text, w.cfg.PHI.URL) {
			t.Errorf("%s prints the key or the address: %s", command, text)
		}
		return code, text
	}
	code, text := run("check-config")
	if calls, _ := phi.seen(); code != 0 || len(calls) != 0 || !strings.Contains(text, "phi: labels of 1 tenants") || !strings.Contains(text, "PHI's key set") {
		t.Errorf("%d %s, asked %q", code, text, calls)
	}
	if code, text = run("check-connections"); code != 0 || !strings.Contains(text, "phi: tenant "+testTenant+": answers") {
		t.Errorf("%d %s", code, text)
	}
	w.env[testPHIKeyEnv] = ""
	if code, text = run("check-connections"); code != 1 || !strings.Contains(text, "phi.auth_env") {
		t.Errorf("%d %s", code, text)
	}
	w.env[testPHIKeyEnv] = testPHIKey + "x"
	gone := httptest.NewServer(http.NotFoundHandler())
	w.cfg.PHI.URL = gone.URL
	if code, text = run("check-connections"); code != 1 || !strings.Contains(text, "phi: tenant "+testTenant+": PHI_ANSWER") {
		t.Errorf("%d %s", code, text)
	}
	gone.Close()
	if code, text = run("check-connections"); code != 1 || !strings.Contains(text, "phi: tenant "+testTenant+": PHI_UNAVAILABLE") {
		t.Errorf("%d %s", code, text)
	}
}

// The administrator sees where the labels go: the host, and never the path or the key.
func TestTheAdministratorSeesPHI(t *testing.T) {
	w, _ := labelWorld(t)
	w.cfg.PHI.URL += "/hidden-path"
	s := startWith(t, w, WithStoreForTests(NewMemoryStoreForTests(time.Now)))
	host := strings.TrimSuffix(strings.TrimPrefix(w.cfg.PHI.URL, "http://"), "/hidden-path")
	v, err := s.adminView(t.Context(), testTenant)
	if err != nil || !v.PHI.Enabled || v.PHI.Host != host || v.PHI.Tenant != "phi-main" {
		t.Fatalf("%+v %v", v.PHI, err)
	}
	if other, err := s.adminView(t.Context(), "another"); err != nil || other.PHI.Enabled || other.PHI.Host != "" {
		t.Fatalf("%+v %v", other.PHI, err)
	}
}
