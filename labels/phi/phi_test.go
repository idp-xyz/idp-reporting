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
	c, e := phi.New(phi.Config{URL: s.URL + "/print/", Key: key, CA: ca, Tenants: map[string]string{"own": "theirs"}})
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

func version(id string, n int, status, checksum string) string {
	b, _ := json.Marshal(map[string]any{"template_id": id, "version": n, "status": status, "source_checksum": checksum, "body_html": "more than is read"})
	return string(b)
}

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
		for name, value := range map[string]string{"X-API-Key": key, "X-Tenant-ID": "theirs", "X-User-ID": "idp-reporting", "X-Phi-Roles": "designer", "User-Agent": "idp-reporting-labels/1"} {
			if seen.Header.Get(name) != value {
				t.Errorf("%s: %s is %q", what, name, seen.Header.Get(name))
			}
		}
	}
	if v, e := c.Capabilities(t.Context(), "own"); e != nil || len(v.OutputFormats) != 1 {
		t.Fatal(v, e)
	}
	check("capabilities", "GET", "/print/v1/label-capabilities", "")
	const id = "0123456789abcdef0123456789abcdef"
	answer = says(201, version(id, 3, "published", one.Checksum))
	if e := c.Publish(t.Context(), "own", id, 3, "箱唛", one); e != nil {
		t.Fatal(e)
	}
	check("publish", "PUT", "/print/v1/templates/"+id+"/versions/3",
		`{"compiler_version":"phi-node-ir/v1","name":"箱唛","profile":"L","schema_json":{"type":"object"},"source":"{\"n\":1}","source_checksum":"`+one.Checksum+`","source_format":"phi-node-ir"}`)
	answer = says(200, version(id, 3, "withdrawn", one.Checksum))
	if had, e := c.Withdraw(t.Context(), "own", id, 3); e != nil || !had {
		t.Fatal(had, e)
	}
	check("withdraw", "POST", "/print/v1/templates/"+id+"/versions/3/withdraw", "")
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
	const id = "l1"
	good := version(id, 1, "published", one.Checksum)
	conflict := &labels.Refused{Code: "PHI_CONFLICT", Reason: "another checksum"}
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
		"new":                       {201, good, nil},
		"the same again":            {200, good, nil},
		"a page of a proxy":         {200, "<html>Welcome</html>", answer},
		"nothing":                   {200, "", answer},
		"accepted for later":        {202, good, answer},
		"another version":           {200, version(id, 2, "published", one.Checksum), answer},
		"another label":             {200, version("l2", 1, "published", one.Checksum), answer},
		"another checksum":          {200, version(id, 1, "published", "sha256:00"), answer},
		"withdrawn":                 {200, version(id, 1, "withdrawn", one.Checksum), answer},
		"a conflict":                {409, refusal("RENDER.VERSION_CONFLICT", "another checksum"), conflict},
		"a conflict of a proxy":     {409, "conflict", answer},
		"refused":                   {422, refusal("RENDER.SOURCE_INVALID", "nodes[0]: x"), refused},
		"malformed":                 {400, refusal("REQUEST.INVALID", "nodes[0]: x"), refused},
		"too large":                 {413, refusal("REQUEST.TOO_LARGE", "nodes[0]: x"), refused},
		"too large for a proxy":     {413, "<html></html>", answer},
		"the key":                   {401, refusal("AUTH", "who are you"), denied},
		"the role":                  {403, refusal("AUTH", "not you"), denied},
		"no such address":           {404, "404 page not found", answer},
		"not there":                 {404, refusal("RENDER.TEMPLATE_NOT_FOUND", "none"), answer},
		"slow down":                 {429, refusal("RATE", "later"), away},
		"it failed":                 {500, refusal("INTERNAL", "sorry"), away},
		"the proxy's own":           {502, "Bad Gateway", away},
		"an error without an end":   {422, strings.Repeat("x", 65<<10), answer},
		"an answer without an end":  {200, `{"template_id":"` + strings.Repeat("x", 9<<20) + `"}`, answer},
		"a refusal of control text": {422, refusal("X", "nodes[0]: \x07x"), &labels.Refused{Code: "PHI_REFUSED", Reason: labels.PlainReason("nodes[0]: \x07x")}},
	} {
		client := serve(t, says(c.status, c.body))
		if e := client.Publish(t.Context(), "own", id, 1, "n", one); !same(e, c.want) {
			t.Errorf("publish, %s: %#v, want %#v", name, e, c.want)
		}
	}
	withdrawn := version(id, 1, "withdrawn", one.Checksum)
	for name, c := range map[string]struct {
		status int
		body   string
		had    bool
		want   error
	}{
		"withdrawn":         {200, withdrawn, true, nil},
		"never had it":      {404, refusal("RENDER.TEMPLATE_NOT_FOUND", "none"), false, nil},
		"no such address":   {404, "404 page not found", false, answer},
		"another not found": {404, refusal("ROUTE.NOT_FOUND", "none"), false, answer},
		"still published":   {200, good, false, answer},
		"a page":            {200, "<html></html>", false, answer},
		"it failed":         {500, "", false, away},
	} {
		client := serve(t, says(c.status, c.body))
		if had, e := client.Withdraw(t.Context(), "own", id, 1); had != c.had || !same(e, c.want) {
			t.Errorf("withdraw, %s: %t %#v, want %t %#v", name, had, e, c.had, c.want)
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
	}
	// A PHI that speaks another version of the format is a refusal of its own, and not an outage.
	client := serve(t, says(200, strings.Replace(list, "0.01mm", "inch", 1)))
	if _, e := client.Capabilities(t.Context(), "own"); !errors.Is(e, r.ErrUnsupported) {
		t.Errorf("another unit: %v", e)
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
	e := c.Publish(t.Context(), "own", "l1", 1, "n", one)
	var outage *labels.Outage
	if !errors.As(e, &outage) || outage.Code != "PHI_ANSWER" || elsewhere.Load() != 0 {
		t.Errorf("a redirect: %v, followed %d times", e, elsewhere.Load())
	}
	other.Close()
	gone, e := phi.New(phi.Config{URL: other.URL, Key: key, LoopbackHTTP: true, Tenants: map[string]string{"own": "theirs"}})
	if e != nil {
		t.Fatal(e)
	}
	if e = gone.Publish(t.Context(), "own", "l1", 1, "n", one); !errors.As(e, &outage) || outage.Code != "PHI_UNAVAILABLE" || e.Error() != "PHI_UNAVAILABLE" {
		t.Errorf("no server: %v", e)
	}
	if _, e = gone.Capabilities(t.Context(), "stranger"); !errors.Is(e, r.ErrUnsupported) || gone.Serves("stranger") || !gone.Serves("own") {
		t.Errorf("a tenant without PHI: %v", e)
	}
	// A certificate nobody vouches for is no PHI.
	s := httptest.NewTLSServer(says(200, list))
	s.Config.ErrorLog = nil
	defer s.Close()
	strange, e := phi.New(phi.Config{URL: s.URL, Key: key, Tenants: map[string]string{"own": "theirs"}})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = strange.Capabilities(t.Context(), "own"); !errors.As(e, &outage) || outage.Code != "PHI_UNAVAILABLE" {
		t.Errorf("an unknown certificate: %v", e)
	}
}

func TestTheConfiguration(t *testing.T) {
	good := phi.Config{URL: "https://phi.example", Key: key, Tenants: map[string]string{"own": "theirs"}}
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
		"a tenant of lines": func(c *phi.Config) { c.Tenants = map[string]string{"own": "a\nb"} },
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
	c, e := phi.New(phi.Config{URL: "https://phi.invalid", Key: "k", Timeout: 2 * time.Second, Tenants: map[string]string{"t": "p"}})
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
