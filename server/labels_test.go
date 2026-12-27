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
	"slices"
	"strings"
	"sync"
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

// fakePHI answers as PHI does, as far as this server asks it. It prints each key once.
type fakePHI struct {
	mu      sync.Mutex
	away    bool   // it takes a print and does not say so
	refuse  string // its words for a print
	jobs    []map[string]any
	calls   []string
	strange []string // requests without the key, the tenant or the role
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
	if req.Header.Get("X-API-Key") != testPHIKey || req.Header.Get("X-Tenant-ID") != "phi-main" || req.Header.Get("X-Phi-Roles") != "" {
		p.strange = append(p.strange, call)
	}
	fail := func(status int, code, message string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": message}})
	}
	switch {
	case call == "GET /v1/label-capabilities":
		_, _ = io.WriteString(w, `{"source_format":"phi-node-ir","compiler_version":"phi-node-ir/v1","unit":"0.01mm","dpi":[203],"rotations":[0],"output_formats":["zpl","tspl"],"max_image_bytes":1024,`+
			`"node_types":[{"type":"text","output_formats":["zpl","tspl"]},{"type":"group","output_formats":["zpl","tspl"]}],"symbologies":[]}`)
	case call == "POST /v1/previews":
		w.Header().Set("Content-Type", "image/png")
		_, _ = io.WriteString(w, "\x89PNG\r\n\x1a\n")
	case call == "GET /v1/printers":
		_, _ = io.WriteString(w, `[{"printer_id":"Zebra","device_id":"pc-1","site_id":"dc-1","device_status":"online","display_name":"Door 2","label_language":"zpl"},`+
			`{"printer_id":"Office","device_id":"pc-7","site_id":"head-office","device_status":"online","display_name":"Office","label_language":"zpl"}]`)
	case p.refuse != "" && call == "POST /v1/jobs":
		fail(422, "RENDER.SOURCE_INVALID", p.refuse)
	case call == "POST /v1/jobs":
		var in map[string]any
		_ = json.Unmarshal(body, &in)
		at := slices.IndexFunc(p.jobs, func(j map[string]any) bool { return j["idempotency_key"] == in["idempotency_key"] })
		if at < 0 {
			in["id"], in["stage"], in["created_at"], at = fmt.Sprintf("job-%d", len(p.jobs)+1), "SENT", "2026-12-25T08:00:00Z", len(p.jobs)
			p.jobs = append(p.jobs, in)
		}
		if p.away {
			w.WriteHeader(504)
			return
		}
		w.WriteHeader(202)
		_ = json.NewEncoder(w).Encode(p.jobs[at])
	case call == "GET /v1/jobs":
		_ = json.NewEncoder(w).Encode(p.jobs)
	default:
		fail(404, "ROUTE.NOT_FOUND", "no such route")
	}
}

func labelWorld(t *testing.T) (*world, *fakePHI) {
	t.Helper()
	w, p := newWorld(t), &fakePHI{}
	s := httptest.NewServer(p)
	t.Cleanup(s.Close)
	w.cfg.PHI = &PHIConfig{URL: s.URL, AuthEnv: testPHIKeyEnv, LoopbackHTTP: true, Tenants: []PHITenant{{Tenant: testTenant, PHITenant: "phi-main", Sites: []string{"dc-1"}}}}
	w.env = map[string]string{testPHIKeyEnv: testPHIKey}
	return w, p
}

// L4 in the production server: a person saves, publishes and prints. PHI hears of the label when it is printed and not before; a print whose
// answer was lost is sent again and printed once. The log says nothing of the label, its values, PHI or its key.
func TestALabelIsPrintedThroughPHI(t *testing.T) {
	w, phi := labelWorld(t)
	s := startWith(t, w, WithStoreForTests(NewMemoryStoreForTests(time.Now)))
	if start := s.log.events(t, "start")[0]; start["phi"] != true {
		t.Fatalf("%v", start)
	}
	token := mint(t, w.keys[0], claims{})
	var saved struct{ ID string }
	if code, _, body := s.do(t, "POST", labelsAPI, token, map[string]any{"id": "", "expected_version": 0, "template": testLabel()}); code != 201 || json.Unmarshal(body, &saved) != nil {
		t.Fatal(code, string(body))
	}
	if code, _, body := s.do(t, "POST", labelsAPI+"/"+saved.ID+"/release", token, map[string]any{"action": "publish", "version": 1, "expected_revision": 0}); code != 200 || !strings.Contains(string(body), `"status":"published"`) {
		t.Fatal(code, string(body))
	}
	if calls, _ := phi.seen(); strings.Join(calls, ",") != "GET /v1/label-capabilities,POST /v1/previews,POST /v1/previews" {
		t.Fatalf("a publication asks PHI for %q", calls)
	}
	printed := func(key string, want int) string {
		t.Helper()
		code, _, body := s.do(t, "POST", labelsAPI+"/"+saved.ID+"/prints", token, map[string]any{"version": 1, "values": map[string]string{"sku": "the-value"}, "copies": 2, "printer": map[string]string{"device": "pc-1", "printer": "Zebra"}}, "Idempotency-Key", key)
		if code != want {
			t.Fatal(code, string(body))
		}
		return string(body)
	}
	phi.set(true, "")
	if body := printed("one", 503); !strings.Contains(body, `"code":"PHI_UNAVAILABLE"`) {
		t.Fatal(body)
	}
	phi.set(false, "")
	if body := printed("one", 202); !strings.Contains(body, `"id":"job-1"`) || len(phi.jobs) != 1 {
		t.Fatalf("%s, and PHI has %d jobs", body, len(phi.jobs))
	}
	if body := printed("two", 202); !strings.Contains(body, `"id":"job-2"`) {
		t.Fatal(body)
	}
	phi.set(false, "nodes[0]: the words of PHI")
	if body := printed("three", 422); !strings.Contains(body, "the words of PHI") {
		t.Fatal(body)
	}
	if code, _, body := s.do(t, "GET", labelsAPI+"/"+saved.ID+"/prints", token, nil); code != 200 || strings.Count(string(body), `"stage":"SENT"`) != 2 || strings.Contains(string(body), "the-value") {
		t.Fatal(code, string(body))
	}
	if code, _, body := s.do(t, "GET", labelsAPI+"/printers", token, nil); code != 200 || !strings.Contains(string(body), "Door 2") || strings.Contains(string(body), "Office") {
		t.Fatalf("the printers of another site: %d %s", code, body)
	}
	if _, strange := phi.seen(); len(strange) != 0 {
		t.Fatalf("without its headers: %q", strange)
	}
	if text := s.log.String(); strings.Contains(text, testPHIKey) || strings.Contains(text, w.cfg.PHI.URL) || strings.Contains(text, testLabelName) || strings.Contains(text, "words of PHI") || strings.Contains(text, "the-value") {
		t.Errorf("the log carries the key, the address, the label, a value or PHI's words: %s", text)
	}
}

// Without the section the API says that this deployment has no labels.
func TestADeploymentWithoutPHIStarts(t *testing.T) {
	w := newWorld(t)
	s := startWith(t, w, WithStoreForTests(NewMemoryStoreForTests(time.Now)))
	if start := s.log.events(t, "start")[0]; start["phi"] != false {
		t.Fatalf("%v", start)
	}
	if code, _, body := s.do(t, "GET", labelsAPI, mint(t, w.keys[0], claims{}), nil); code != 200 || strings.TrimSpace(string(body)) != `{"labels":[],"phi":false,"printing":false}` {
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
		"a tenant of no source":   {func(p *PHIConfig) { p.Tenants = []PHITenant{{Tenant: "hidden", PHITenant: "a"}} }, "phi.tenants[0].tenant"},
		"a tenant twice": {func(p *PHIConfig) {
			p.Tenants = []PHITenant{{Tenant: testTenant, PHITenant: "a"}, {Tenant: testTenant, PHITenant: "b"}}
		}, "phi.tenants[1].tenant"},
		"no tenant there":     {func(p *PHIConfig) { p.Tenants = []PHITenant{{Tenant: testTenant}} }, "phi.tenants[0].phi_tenant"},
		"a site twice":        {func(p *PHIConfig) { p.Tenants[0].Sites = []string{"hidden", "hidden"} }, "phi.tenants[0].sites"},
		"a site of nothing":   {func(p *PHIConfig) { p.Tenants[0].Sites = []string{""} }, "phi.tenants[0].sites"},
		"a site of two lines": {func(p *PHIConfig) { p.Tenants[0].Sites = []string{"hidden\n"} }, "phi.tenants[0].sites"},
		"too many sites":      {func(p *PHIConfig) { p.Tenants[0].Sites = make([]string, 101) }, "phi.tenants[0].sites"},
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
	w.cfg.PHI.Tenants = []PHITenant{{Tenant: testTenant, PHITenant: "a"}, {Tenant: "second", PHITenant: "a"}}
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
	if code, text = run("check-connections"); code != 0 || !strings.Contains(text, "phi: tenant "+testTenant+": answers, and prints 0 kinds of bar code; 1 printers at its sites") {
		t.Errorf("%d %s", code, text)
	}
	w.cfg.PHI.Tenants[0].Sites = nil
	if code, text = run("check-connections"); code != 0 || !strings.Contains(text, "names no site") {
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
	if err != nil || !v.PHI.Enabled || v.PHI.Host != host || v.PHI.Tenant != "phi-main" || !slices.Equal(v.PHI.Sites, []string{"dc-1"}) {
		t.Fatalf("%+v %v", v.PHI, err)
	}
	if other, err := s.adminView(t.Context(), "another"); err != nil || other.PHI.Enabled || other.PHI.Host != "" {
		t.Fatalf("%+v %v", other.PHI, err)
	}
}
