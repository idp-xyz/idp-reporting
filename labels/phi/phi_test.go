package phi_test

import (
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"idp.local/reporting/labels"
	"idp.local/reporting/labels/phi"
	r "idp.local/reporting/reporting"
)

const (
	key  = "k-3f9d1c77e0"
	list = `{"source_format":"phi-node-ir","compiler_version":"phi-node-ir/v1","unit":"0.01mm","dpi":[203],"rotations":[0],"output_formats":["zpl"],"min_module_mm":0.16,"max_image_bytes":1024,"node_types":[],"symbologies":[]}`
)

// one is a publication; its digest was computed with sha256sum.
var one = labels.Publication{Source: `{"n":1}`, Checksum: "sha256:2bfd14f43d17fc7cea24e0917a8879b4b2f880b8baeec1b9d90fbaad655e71bd", CompilerVersion: "phi-node-ir/v1", Schema: []byte(`{"type":"object"}`)}

// serve is a PHI over TLS that answers with h, and a client of it.
func serve(t *testing.T, h http.HandlerFunc) *phi.Client {
	t.Helper()
	s := httptest.NewTLSServer(h)
	t.Cleanup(s.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if e := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}), 0o600); e != nil {
		t.Fatal(e)
	}
	c, e := phi.New(phi.Config{URL: s.URL + "/print/", Key: key, CA: ca, Tenants: map[string]phi.Tenant{"own": {Name: "theirs", Sites: []string{"site-a", "站点 B"}}}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(c.Close)
	return c
}

func says(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func refusal(code, message string) string {
	b, _ := json.Marshal(map[string]any{"error": map[string]any{"code": code, "message": message}})
	return string(b)
}

// accepted is PHI's answer to a print, with more in it than is read.
func accepted(key, stage string) string {
	b, _ := json.Marshal(jobOf(key, stage))
	return string(b)
}

func jobOf(key, stage string) map[string]any {
	return map[string]any{"id": "01JOB", "idempotency_key": key, "stage": stage, "copies": 2, "created_at": "2026-12-25T08:00:00.5+08:00", "tenant_id": "theirs",
		"target": map[string]any{"site_id": "site-a", "device_id": "pc-1", "printer_id": "Zebra"}, "parameters": map[string]any{"sku": "A"}, "execution": map[string]any{"hold_reason": ""}}
}

// order is a print of one.
var order = labels.Order{Key: "idp-reporting-label-l1-7", Reference: "箱唛 / 3", Publication: one, Values: map[string]string{"sku": "A"}, Copies: 2, Printer: labels.Printer{Device: "pc-1", Queue: "Zebra", Site: "site-a", Language: "zpl"}}

// The requests are PHI's contract: the path, the headers and the whole of the body.
func TestWhatIsSent(t *testing.T) {
	var seen *http.Request
	var body string
	answer := says(200, list)
	c := serve(t, func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		seen, body = req, string(b)
		answer(w, req)
	})
	check := func(what, method, path, want string) {
		t.Helper()
		if seen.Method != method || seen.URL.RequestURI() != path || body != want {
			t.Errorf("%s: %s %s %s", what, seen.Method, seen.URL.RequestURI(), body)
		}
		for name, value := range map[string]string{"X-API-Key": key, "X-Tenant-ID": "theirs", "X-User-ID": "idp-reporting", "X-Phi-Roles": "", "User-Agent": "idp-reporting-labels/1"} {
			if seen.Header.Get(name) != value {
				t.Errorf("%s: %s is %q", what, name, seen.Header.Get(name))
			}
		}
	}
	if v, e := c.Capabilities(t.Context(), "own"); e != nil || len(v.OutputFormats) != 1 {
		t.Fatal(v, e)
	}
	check("capabilities", "GET", "/print/v1/label-capabilities", "")
	answer = says(202, accepted(order.Key, "WAITING"))
	if j, e := c.Print(t.Context(), "own", order); e != nil || j != (labels.Job{ID: "01JOB", Stage: "WAITING", Copies: 2, Device: "pc-1", Printer: "Zebra", At: time.Date(2026, 12, 25, 0, 0, 0, 5e8, time.UTC)}) {
		t.Fatalf("%+v %v", j, e)
	}
	const whole = `{"business_ref":{"id":"箱唛 / 3","type":"label"},"copies":2,"idempotency_key":"idp-reporting-label-l1-7","job_type":"label",` +
		`"label":{"compiler_version":"phi-node-ir/v1","schema_json":{"type":"object"},"source":"{\"n\":1}"},"parameters":{"sku":"A"},"target":{"device_id":"pc-1","printer_id":"Zebra","site_id":"site-a"}}`
	check("print", "POST", "/print/v1/jobs", whole)
	said := order
	said.Language, said.Values = "tspl", nil
	if _, e := c.Print(t.Context(), "own", said); e != nil {
		t.Fatal(e)
	}
	check("print in a language that is said, without values", "POST", "/print/v1/jobs", strings.Replace(whole, `"parameters":{"sku":"A"}`, `"options":{"output_format":"tspl"},"parameters":{}`, 1))
	answer = says(200, `null`)
	if list, e := c.Jobs(t.Context(), "own", "l1"); e != nil || list == nil || len(list) != 0 {
		t.Fatalf("%v %v", list, e)
	}
	check("the prints of a label", "GET", "/print/v1/jobs?limit=20&q=idp-reporting-label-l1-", "")
	if list, e := c.Printers(t.Context(), "own"); e != nil || list == nil || len(list) != 0 {
		t.Fatalf("%v %v", list, e)
	}
	check("printers", "GET", "/print/v1/printers", "")
	const png = "\x89PNG\r\n\x1a\nrest"
	answer = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = io.WriteString(w, png)
	}
	if b, e := c.Preview(t.Context(), "own", one, map[string]string{"sku": "A"}, "zpl"); e != nil || string(b) != png {
		t.Fatalf("%q %v", b, e)
	}
	check("preview", "POST", "/print/v1/previews",
		`{"compiler_version":"phi-node-ir/v1","output_format":"zpl","parameters":{"sku":"A"},"schema_json":{"type":"object"},"source":"{\"n\":1}"}`)
	// A label without fields has no values, which is not the same as null.
	if _, e := c.Preview(t.Context(), "own", one, nil, "zpl"); e != nil || !strings.Contains(body, `"parameters":{}`) {
		t.Errorf("%s %v", body, e)
	}
}

// Whatever comes back is a success that names what was sent, a refusal in PHI's words, or an outage with a code. Nothing else is believed.
func TestWhatAnAnswerMeans(t *testing.T) {
	good := accepted(order.Key, "WAITING")
	conflict := &labels.Refused{Code: "PHI_CONFLICT", Reason: "another request"}
	refused := &labels.Refused{Code: "PHI_REFUSED", Reason: "nodes[0]: x"}
	away, denied, answer := &labels.Outage{Code: "PHI_UNAVAILABLE"}, &labels.Outage{Code: "PHI_DENIED"}, &labels.Outage{Code: "PHI_ANSWER"}
	same := func(got, want error) bool {
		var a, b *labels.Refused
		var c, d *labels.Outage
		if errors.As(want, &b) {
			return errors.As(got, &a) && *a == *b
		}
		if errors.As(want, &d) {
			return errors.As(got, &c) && *c == *d
		}
		return got == nil && want == nil
	}
	for name, c := range map[string]struct {
		status int
		body   string
		want   error
	}{
		"taken":                     {202, good, nil},
		"a stage nobody knows yet":  {202, accepted(order.Key, "RESTING_1"), nil},
		"a page of a proxy":         {202, "<html>Welcome</html>", answer},
		"nothing":                   {202, "", answer},
		"another status":            {200, good, answer},
		"another print":             {202, accepted("idp-reporting-label-l1-8", "WAITING"), answer},
		"a stage that is a text":    {202, accepted(order.Key, "<b>done</b>"), answer},
		"a conflict":                {409, refusal("JOB.IDEMPOTENCY_CONFLICT", "another request"), conflict},
		"a conflict of a proxy":     {409, "conflict", answer},
		"refused":                   {422, refusal("RENDER.SOURCE_INVALID", "nodes[0]: x"), refused},
		"malformed":                 {400, refusal("REQUEST.INVALID", "nodes[0]: x"), refused},
		"too large":                 {413, refusal("REQUEST.TOO_LARGE", "nodes[0]: x"), refused},
		"too large for a proxy":     {413, "<html></html>", answer},
		"the key":                   {401, refusal("AUTH", "who are you"), denied},
		"the role":                  {403, refusal("AUTH", "not you"), denied},
		"no such address":           {404, "404 page not found", answer},
		"not there":                 {404, refusal("JOB.NOT_FOUND", "none"), answer},
		"slow down":                 {429, refusal("RATE", "later"), away},
		"it failed":                 {500, refusal("INTERNAL", "sorry"), away},
		"the proxy's own":           {502, "Bad Gateway", away},
		"an error without an end":   {422, strings.Repeat("x", 65<<10), answer},
		"an answer without an end":  {202, `{"id":"` + strings.Repeat("x", 2<<20) + `"}`, answer},
		"a refusal of control text": {422, refusal("X", "nodes[0]: \x07x"), &labels.Refused{Code: "PHI_REFUSED", Reason: labels.PlainReason("nodes[0]: \x07x")}},
	} {
		client := serve(t, says(c.status, c.body))
		if _, e := client.Print(t.Context(), "own", order); !same(e, c.want) {
			t.Errorf("print, %s: %#v, want %#v", name, e, c.want)
		}
	}
	for name, c := range map[string]struct {
		status int
		body   string
		want   error
	}{
		"not a picture":     {200, `{"png":"no"}`, answer},
		"refused":           {422, refusal("X", "nodes[0]: x"), refused},
		"it is overwhelmed": {503, "", away},
	} {
		client := serve(t, says(c.status, c.body))
		if _, e := client.Preview(t.Context(), "own", one, nil, "zpl"); !same(e, c.want) {
			t.Errorf("preview, %s: %#v, want %#v", name, e, c.want)
		}
	}
	for name, c := range map[string]struct {
		status int
		body   string
	}{"a page": {200, "<html></html>"}, "refused": {422, refusal("X", "y")}, "not found": {404, ""}} {
		client := serve(t, says(c.status, c.body))
		if _, e := client.Capabilities(t.Context(), "own"); !same(e, answer) {
			t.Errorf("capabilities, %s: %#v", name, e)
		}
		if _, e := client.Printers(t.Context(), "own"); !same(e, answer) {
			t.Errorf("printers, %s: %#v", name, e)
		}
		if _, e := client.Jobs(t.Context(), "own", "l1"); !same(e, answer) {
			t.Errorf("prints, %s: %#v", name, e)
		}
	}
	// A PHI that speaks another version of the format is a refusal of its own, and not an outage.
	client := serve(t, says(200, strings.Replace(list, "0.01mm", "inch", 1)))
	if _, e := client.Capabilities(t.Context(), "own"); !errors.Is(e, r.ErrUnsupported) {
		t.Errorf("another unit: %v", e)
	}
}

// A tenant sees the printers of its sites and the prints of the label it asked for, whatever else PHI has.
func TestWhatIsNotTheTenantsIsLeftOut(t *testing.T) {
	printers := `[{"printer_id":"TSC","device_id":"pc-2","site_id":"站点 B","device_status":"offline","display_name":"","label_language":"tspl"},
		{"printer_id":"Zebra","device_id":"pc-1","site_id":"site-a","device_status":"online","display_name":"Door\u0007 2","label_language":""},
		{"printer_id":"Secret","device_id":"pc-9","site_id":"site-z","device_status":"online","display_name":"Secret","label_language":"zpl"},
		{"printer_id":"Lost","device_id":"pc-8","site_id":"","device_status":"unknown","display_name":"Lost","label_language":"zpl"}]`
	c := serve(t, says(200, printers))
	got, e := c.Printers(t.Context(), "own")
	want := []labels.Printer{{Device: "pc-1", Queue: "Zebra", Name: "Door 2", Site: "site-a", Online: true}, {Device: "pc-2", Queue: "TSC", Name: "TSC", Site: "站点 B", Language: "tspl"}}
	if e != nil || !slices.Equal(got, want) {
		t.Errorf("%+v %v", got, e)
	}
	other := jobOf("idp-reporting-label-l10-1", "SENT")
	quoted := jobOf("wms-idp-reporting-label-l1-1", "SENT")
	held := jobOf("idp-reporting-label-l1-1", "STOPPED")
	held["execution"] = map[string]any{"hold_reason": "RENDER_FAILED"}
	b, _ := json.Marshal([]any{other, quoted, held})
	c = serve(t, says(200, string(b)))
	if list, e := c.Jobs(t.Context(), "own", "l1"); e != nil || len(list) != 1 || list[0].Stage != "STOPPED" || list[0].Hold != "RENDER_FAILED" {
		t.Errorf("%+v %v", list, e)
	}
	// Without a site nothing is asked and nothing printed; at another site neither.
	asked := 0
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked++ }))
	defer s.Close()
	c, e = phi.New(phi.Config{URL: s.URL, Key: key, LoopbackHTTP: true, Tenants: map[string]phi.Tenant{"own": {Name: "theirs"}, "sited": {Name: "others", Sites: []string{"site-b"}}}})
	if e != nil {
		t.Fatal(e)
	}
	if !c.Serves("own") || c.Prints("own") || !c.Prints("sited") || c.Prints("stranger") {
		t.Error("who prints is not who has a site")
	}
	for tenant, reason := range map[string]string{"own": "NO_SITES", "stranger": "NO_PHI"} {
		_, e1 := c.Printers(t.Context(), tenant)
		_, e2 := c.Jobs(t.Context(), tenant, "l1")
		_, e3 := c.Print(t.Context(), tenant, order)
		for _, e := range []error{e1, e2, e3} {
			if d, ok := labels.DetailOf(e); !ok || d.Reason != reason {
				t.Errorf("%s: %v, want %s", tenant, e, reason)
			}
		}
	}
	if _, e = c.Print(t.Context(), "sited", order); !errors.Is(e, r.ErrInvalid) {
		t.Errorf("a printer at another site: %v", e)
	}
	if asked != 0 {
		t.Errorf("PHI was asked %d times", asked)
	}
}

// The key goes to the address of the deployment alone, and no error text carries the address, the key or the label.
func TestTheKeyStaysAtTheAddress(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	c := serve(t, func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, other.URL, http.StatusTemporaryRedirect)
	})
	_, e := c.Print(t.Context(), "own", order)
	var outage *labels.Outage
	if !errors.As(e, &outage) || outage.Code != "PHI_ANSWER" || elsewhere.Load() != 0 {
		t.Errorf("a redirect: %v, followed %d times", e, elsewhere.Load())
	}
	other.Close()
	gone, e := phi.New(phi.Config{URL: other.URL, Key: key, LoopbackHTTP: true, Tenants: map[string]phi.Tenant{"own": {Name: "theirs", Sites: []string{"site-a", "站点 B"}}}})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = gone.Print(t.Context(), "own", order); !errors.As(e, &outage) || outage.Code != "PHI_UNAVAILABLE" || e.Error() != "PHI_UNAVAILABLE" {
		t.Errorf("no server: %v", e)
	}
	if _, e = gone.Capabilities(t.Context(), "stranger"); !errors.Is(e, r.ErrUnsupported) || gone.Serves("stranger") || !gone.Serves("own") {
		t.Errorf("a tenant without PHI: %v", e)
	}
	// A certificate nobody vouches for is no PHI.
	s := httptest.NewTLSServer(says(200, list))
	s.Config.ErrorLog = nil
	defer s.Close()
	strange, e := phi.New(phi.Config{URL: s.URL, Key: key, Tenants: map[string]phi.Tenant{"own": {Name: "theirs", Sites: []string{"site-a", "站点 B"}}}})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = strange.Capabilities(t.Context(), "own"); !errors.As(e, &outage) || outage.Code != "PHI_UNAVAILABLE" {
		t.Errorf("an unknown certificate: %v", e)
	}
}

func TestTheConfiguration(t *testing.T) {
	good := phi.Config{URL: "https://phi.example", Key: key, Tenants: map[string]phi.Tenant{"own": {Name: "theirs", Sites: []string{"site-a", "站点 B"}}}}
	if _, e := phi.New(good); e != nil {
		t.Fatal(e)
	}
	text := filepath.Join(t.TempDir(), "ca.pem")
	if e := os.WriteFile(text, []byte("not a certificate"), 0o600); e != nil {
		t.Fatal(e)
	}
	for name, change := range map[string]func(*phi.Config){
		"no url":            func(c *phi.Config) { c.URL = "" },
		"plain http":        func(c *phi.Config) { c.URL = "http://phi.example" },
		"http, not allowed": func(c *phi.Config) { c.URL = "http://127.0.0.1:1" },
		"http to a name":    func(c *phi.Config) { c.URL, c.LoopbackHTTP = "http://localhost:1", true },
		"a query":           func(c *phi.Config) { c.URL = "https://phi.example/?a=b" },
		"an empty query":    func(c *phi.Config) { c.URL = "https://phi.example/?" },
		"a user":            func(c *phi.Config) { c.URL = "https://u:p@phi.example" },
		"no key":            func(c *phi.Config) { c.Key = "" },
		"a key of lines":    func(c *phi.Config) { c.Key = "a\r\nX-Tenant-ID: other" },
		"a long key":        func(c *phi.Config) { c.Key = strings.Repeat("k", 1025) },
		"no tenant":         func(c *phi.Config) { c.Tenants = nil },
		"a tenant of lines": func(c *phi.Config) { c.Tenants = map[string]phi.Tenant{"own": {Name: "a\nb"}} },
		"a site of lines":   func(c *phi.Config) { c.Tenants = map[string]phi.Tenant{"own": {Name: "a", Sites: []string{"a\nb"}}} },
		"a site of nothing": func(c *phi.Config) { c.Tenants = map[string]phi.Tenant{"own": {Name: "a", Sites: []string{""}}} },
		"too patient":       func(c *phi.Config) { c.Timeout = 31 * time.Second },
		"no patience":       func(c *phi.Config) { c.Timeout = time.Millisecond },
		"no authority":      func(c *phi.Config) { c.CA = text },
		"no authority file": func(c *phi.Config) { c.CA = text + ".gone" },
	} {
		c := good
		change(&c)
		if _, e := phi.New(c); !errors.Is(e, phi.ErrConfig) {
			t.Errorf("%s: %v", name, e)
		}
	}
}

// A proxy is the host's network. One in the environment of the process is not asked, as with the source products (adapters/httpsource).
func TestNoProxyOfTheEnvironment(t *testing.T) {
	asked := make(chan struct{}, 8)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked <- struct{}{}
		w.WriteHeader(502)
	}))
	defer proxy.Close()
	for _, name := range []string{"HTTPS_PROXY", "https_proxy"} {
		t.Setenv(name, proxy.URL)
	}
	c, e := phi.New(phi.Config{URL: "https://phi.invalid", Key: "k", Timeout: 2 * time.Second, Tenants: map[string]phi.Tenant{"t": {Name: "p"}}})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if _, e = c.Capabilities(t.Context(), "t"); !errors.Is(e, r.ErrUnavailable) {
		t.Errorf("no PHI at the address: %v", e)
	}
	if len(asked) != 0 {
		t.Error("the proxy of the environment was asked")
	}
}
