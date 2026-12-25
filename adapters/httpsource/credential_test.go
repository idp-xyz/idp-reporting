package httpsource_test

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/adapters/httpsource"
	"idp.local/reporting/adapters/httpsource/sourcetest"
	r "idp.local/reporting/reporting"
)

// The client's id and secret hold what HTTP Basic and a form would each read as something else.
const (
	testClientID     = "report:ing+client/Zq7"
	testClientSecret = "CLIENT-SECRET-Zq7&=%+never:shown"
)

// tokenRig is a product that verifies the tokens of its own authorization server, both on loopback TLS servers with a certificate each,
// and the platform's adapter of it.
type tokenRig struct {
	tokens   *sourcetest.Tokens
	endpoint *httptest.Server
	src      *httptest.Server
	adapter  r.Adapter
	sc       r.SourceContext
	requests atomic.Int32 // what the source received
	config   httpsource.Config

	mu     sync.Mutex
	change http.HandlerFunc
}

// set answers for the token endpoint from now on; nil is the endpoint itself.
func (g *tokenRig) set(h http.HandlerFunc) { g.mu.Lock(); defer g.mu.Unlock(); g.change = h }

func newTokenRig(t *testing.T, configure ...func(*httpsource.Config, *sourcetest.Tokens)) *tokenRig {
	t.Helper()
	g := &tokenRig{tokens: &sourcetest.Tokens{ClientID: testClientID, ClientSecret: testClientSecret}}
	g.endpoint = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		g.mu.Lock()
		change := g.change
		g.mu.Unlock()
		if change != nil {
			change(w, req)
			return
		}
		g.tokens.ServeHTTP(w, req)
	}))
	t.Cleanup(g.endpoint.Close)
	sim := contractsim.Financial()
	owner := contractsim.DemoOwner(contractsim.DemoPrincipal(), contractsim.FinanceIntegration)
	sim.Grant(owner, contractsim.DefaultGrant())
	g.sc = r.SourceContext{Owner: owner, SourceTenant: "tenant_a"}
	g.src = httptest.NewTLSServer(sourcetest.New(sim, sourcetest.Options{Accept: g.tokens.Valid, Observe: func(*http.Request) { g.requests.Add(1) }}))
	t.Cleanup(g.src.Close)
	g.config = httpsource.Config{BaseURL: g.src.URL, RootCAs: poolOf(g.src), Credentials: &httpsource.ClientCredentials{TokenURL: g.endpoint.URL + "/oauth2/token", ClientID: testClientID, ClientSecret: testClientSecret, RootCAs: poolOf(g.endpoint)}}
	for _, f := range configure {
		f(&g.config, g.tokens)
	}
	a, err := httpsource.New(g.config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.(interface{ Close() }).Close)
	g.adapter = a
	return g
}

func (g *tokenRig) catalog() error { _, err := g.adapter.DescribeCatalog(ctx, g.sc); return err }

// hidden fails when the error shows where the token comes from, whose it is, or a secret.
func (g *tokenRig) hidden(t *testing.T, err error, markers ...string) {
	t.Helper()
	noLeak(t, err, g.src, append(markers, g.endpoint.URL, strings.TrimPrefix(g.endpoint.URL, "https://"), testClientID, testClientSecret, "CLIENT-SECRET", "ACCESS-")...)
}

func TestAConnectionObtainsItsBearerAsAClient(t *testing.T) {
	var seen *http.Request
	g := newTokenRig(t, func(c *httpsource.Config, s *sourcetest.Tokens) {
		c.Credentials.Scope, c.Credentials.Audience = "reporting.read reporting.issue", "https://product.example/api"
		s.Scope, s.Audience = c.Credentials.Scope, c.Credentials.Audience
	})
	g.set(func(w http.ResponseWriter, req *http.Request) { seen = req.Clone(ctx); g.tokens.ServeHTTP(w, req) })
	q, hash := query()
	p, err := g.adapter.PrepareRead(ctx, g.sc, q, hash)
	if err != nil {
		t.Fatal(err)
	}
	if err = g.adapter.AuthorizeCurrent(ctx, g.sc, p); err != nil {
		t.Fatal(err)
	}
	if page, err := g.adapter.ReadPage(ctx, g.sc, p, "", 50); err != nil || len(page.Rows) != 3 {
		t.Fatal(page, err)
	}
	// One token serves them all.
	if g.tokens.Asked() != 1 {
		t.Fatalf("the token endpoint was asked %d times", g.tokens.Asked())
	}
	if seen.Method != "POST" || seen.URL.Path != "/oauth2/token" || seen.URL.RawQuery != "" || seen.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || seen.Header.Get("Accept") != "application/json" {
		t.Fatalf("%s %s %v", seen.Method, seen.URL, seen.Header)
	}
	// The id and the secret form-encoded, then base64: echo -n 'report%3Aing%2Bclient%2FZq7:CLIENT-SECRET-Zq7%26%3D%25%2Bnever%3Ashown' | base64 -w0
	if got := seen.Header.Get("Authorization"); got != "Basic cmVwb3J0JTNBaW5nJTJCY2xpZW50JTJGWnE3OkNMSUVOVC1TRUNSRVQtWnE3JTI2JTNEJTI1JTJCbmV2ZXIlM0FzaG93bg==" {
		t.Fatal(got)
	}
}

// The token is used until a minute before its expiry, or a tenth of its lifetime before when that is less.
func TestATokenIsRenewedBeforeItExpires(t *testing.T) {
	for _, c := range []struct{ lifetime, last, next time.Duration }{
		{time.Hour, 3539 * time.Second, 3540 * time.Second},
		{600 * time.Second, 539 * time.Second, 540 * time.Second},
		{100 * time.Second, 89 * time.Second, 90 * time.Second},
		{time.Second, 899 * time.Millisecond, 900 * time.Millisecond},
	} {
		var mu sync.Mutex
		start := time.Now()
		at := start
		now := func() time.Time { mu.Lock(); defer mu.Unlock(); return at }
		set := func(d time.Duration) { mu.Lock(); defer mu.Unlock(); at = start.Add(d) }
		g := newTokenRig(t, func(c2 *httpsource.Config, s *sourcetest.Tokens) { c2.Now, s.Now, s.Lifetime = now, now, c.lifetime })
		for _, step := range []struct {
			at    time.Duration
			asked int
		}{{0, 1}, {c.last, 1}, {c.next, 2}, {c.next + c.last, 2}, {c.next + c.next, 3}} {
			set(step.at)
			if err := g.catalog(); err != nil {
				t.Fatalf("%v at %v: %v", c.lifetime, step.at, err)
			}
			if g.tokens.Asked() != step.asked {
				t.Fatalf("%v at %v: asked %d times, want %d", c.lifetime, step.at, g.tokens.Asked(), step.asked)
			}
		}
	}
}

// An answer that was long on its way does not lengthen the token's life: it counts from before the request.
func TestALifetimeCountsFromBeforeTheRequest(t *testing.T) {
	var mu sync.Mutex
	start := time.Now()
	at := start
	now := func() time.Time { mu.Lock(); defer mu.Unlock(); return at }
	set := func(d time.Duration) { mu.Lock(); defer mu.Unlock(); at = start.Add(d) }
	g := newTokenRig(t, func(c *httpsource.Config, s *sourcetest.Tokens) { c.Now, s.Now, s.Lifetime = now, now, 100*time.Second })
	g.set(func(w http.ResponseWriter, req *http.Request) { set(30 * time.Second); g.tokens.ServeHTTP(w, req) })
	if err := g.catalog(); err != nil {
		t.Fatal(err)
	}
	g.set(nil)
	for _, step := range []struct {
		at    time.Duration
		asked int
	}{{89 * time.Second, 1}, {90 * time.Second, 2}} {
		set(step.at)
		if err := g.catalog(); err != nil || g.tokens.Asked() != step.asked {
			t.Fatalf("at %v: %v, asked %d times, want %d", step.at, err, g.tokens.Asked(), step.asked)
		}
	}
}

// One request at a time for a connection; whoever needs a token meanwhile waits for its answer, and it does not end with the person who
// happened to be first.
func TestOneRequestForATokenAtATime(t *testing.T) {
	g := newTokenRig(t)
	arrived, release := make(chan struct{}, 64), make(chan struct{})
	g.set(func(w http.ResponseWriter, req *http.Request) {
		arrived <- struct{}{}
		<-release
		g.tokens.ServeHTTP(w, req)
	})
	first, leave := context.WithCancel(ctx)
	gone := make(chan error, 1)
	go func() { _, err := g.adapter.DescribeCatalog(first, g.sc); gone <- err }()
	<-arrived
	errs := make(chan error, 32)
	for range 32 {
		go func() { errs <- g.catalog() }()
	}
	leave()
	if err := <-gone; !errors.Is(err, context.Canceled) {
		t.Fatalf("the one who left: %v", err)
	}
	time.Sleep(50 * time.Millisecond) // the others are waiting, or will find the token
	close(release)
	for range 32 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if g.tokens.Asked() != 1 || len(arrived) != 0 {
		t.Fatalf("the token endpoint was asked %d times", g.tokens.Asked())
	}
}

func TestATokenThatCannotBeObtainedIsAnUnavailableSource(t *testing.T) {
	const marker = "ANSWER-Zq7"
	g := newTokenRig(t)
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	answer := func(status int, contentType, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", contentType)
			w.Header().Set("Location", other.URL+"/"+marker)
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}
	}
	ok := func(body string) http.HandlerFunc { return answer(200, "application/json", body) }
	const good = `{"access_token":"` + marker + `","token_type":"Bearer","expires_in":3600}`
	for name, h := range map[string]http.HandlerFunc{
		"a refused client":               answer(401, "application/json", `{"error":"`+marker+`"}`),
		"a refused request":              answer(400, "application/json", `{"error":"invalid_scope","error_description":"`+marker+`"}`),
		"a server's error":               answer(500, "text/html", marker),
		"a redirect":                     answer(302, "text/html", marker),
		"a redirect that keeps the body": answer(307, "application/json", good),
		"another success":                answer(201, "application/json", good),
		"another content type":           answer(200, "text/html", good),
		"no content type":                answer(200, "", good),
		"another charset":                answer(200, "application/json; charset=latin1", good),
		"not JSON":                       ok(marker),
		"an array":                       ok(`[` + good + `]`),
		"null":                           ok(`null`),
		"two objects":                    ok(good + good),
		"over 64 KiB":                    ok(strings.TrimSuffix(good, "}") + `,"x":"` + strings.Repeat("a", 64<<10) + `"}`),
		"over 64 KiB, of spaces":         ok(good + strings.Repeat(" ", 64<<10)),
		"no token":                       ok(`{"token_type":"Bearer","expires_in":3600}`),
		"a token spelled otherwise":      ok(`{"Access_Token":"` + marker + `","token_type":"Bearer","expires_in":3600}`),
		"an empty token":                 ok(`{"access_token":"","token_type":"Bearer","expires_in":3600}`),
		"a token that is a number":       ok(`{"access_token":7,"token_type":"Bearer","expires_in":3600}`),
		"a token with a line break":      ok(`{"access_token":"` + marker + `\r\nX: y","token_type":"Bearer","expires_in":3600}`),
		"a token of 8193 characters":     ok(`{"access_token":"` + strings.Repeat("a", 8193) + `","token_type":"Bearer","expires_in":3600}`),
		"no type":                        ok(`{"access_token":"` + marker + `","expires_in":3600}`),
		"another type":                   ok(`{"access_token":"` + marker + `","token_type":"DPoP","expires_in":3600}`),
		"no lifetime":                    ok(`{"access_token":"` + marker + `","token_type":"Bearer"}`),
		"a lifetime of null":             ok(`{"access_token":"` + marker + `","token_type":"Bearer","expires_in":null}`),
		"a lifetime of 0":                ok(`{"access_token":"` + marker + `","token_type":"Bearer","expires_in":0}`),
		"a negative lifetime":            ok(`{"access_token":"` + marker + `","token_type":"Bearer","expires_in":-3600}`),
		"a lifetime over a day":          ok(`{"access_token":"` + marker + `","token_type":"Bearer","expires_in":86401}`),
		"a lifetime that is text":        ok(`{"access_token":"` + marker + `","token_type":"Bearer","expires_in":"3600"}`),
		"a lifetime with a fraction":     ok(`{"access_token":"` + marker + `","token_type":"Bearer","expires_in":3600.5}`),
	} {
		var asked atomic.Int32
		g.set(func(w http.ResponseWriter, req *http.Request) { asked.Add(1); h(w, req) })
		err := g.catalog()
		want(t, err, r.ErrUnavailable, name)
		g.hidden(t, err, marker)
		if asked.Load() != 1 || g.requests.Load() != 0 || elsewhere.Load() != 0 {
			t.Fatalf("%s: the token endpoint was asked %d times, the source %d, another host %d", name, asked.Load(), g.requests.Load(), elsewhere.Load())
		}
	}
	// What an authorization server may add or spell differently is taken, up to the bounds; and a failure is not remembered.
	for name, body := range map[string]string{
		"a lower-case type":          `{"access_token":"T","token_type":"bearer","expires_in":1}`,
		"more fields":                `{"scope":"x","refresh_token":"y","access_token":"T","token_type":"BEARER","expires_in":86400,"ext":{"a":[null]}}`,
		"a token of 8192 characters": `{"access_token":"` + strings.Repeat("a", 8192) + `","token_type":"Bearer","expires_in":60}`,
	} {
		g := newTokenRig(t)
		g.set(answer(503, "text/plain", ""))
		want(t, g.catalog(), r.ErrUnavailable, name)
		g.set(ok(body))
		// The reference source did not issue this token and answers 401: the request was sent.
		if err := g.catalog(); g.requests.Load() != 1 {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// Each case has a product of its own: a caller who comes while a request for a token is ending gets that request's answer.
func TestATokenEndpointThatIsSlow(t *testing.T) {
	// The server notices that the platform has gone once the request's body is read.
	hang := func(req *http.Request) { _, _ = io.Copy(io.Discard, req.Body); <-req.Context().Done() }
	for name, h := range map[string]http.HandlerFunc{
		"no answer": func(_ http.ResponseWriter, req *http.Request) { hang(req) },
		"half an answer": func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"`))
			w.(http.Flusher).Flush()
			hang(req)
		},
	} {
		g := newTokenRig(t, func(c *httpsource.Config, _ *sourcetest.Tokens) { c.Timeout = 200 * time.Millisecond })
		g.set(h)
		began := time.Now()
		err := g.catalog()
		want(t, err, r.ErrUnavailable, name)
		g.hidden(t, err)
		if took := time.Since(began); took < 150*time.Millisecond || g.requests.Load() != 0 {
			t.Fatalf("%s: after %v, the source received %d requests", name, took, g.requests.Load())
		}
		// The request for a token has ended too, and the next one is answered.
		g.set(nil)
		deadline := time.Now().Add(10 * time.Second)
		for err = g.catalog(); err != nil && time.Now().Before(deadline); err = g.catalog() {
		}
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	// The caller's own end is the caller's.
	g := newTokenRig(t)
	release := make(chan struct{})
	defer close(release)
	g.set(func(http.ResponseWriter, *http.Request) { <-release })
	cctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	_, err := g.adapter.DescribeCatalog(cctx, g.sc)
	want(t, err, context.DeadlineExceeded, "the caller's deadline")
}

// While the token is good the endpoint is not needed; without it, a closed one is an unavailable source.
func TestATokenEndpointThatIsAway(t *testing.T) {
	g := newTokenRig(t)
	if err := g.catalog(); err != nil {
		t.Fatal(err)
	}
	g.endpoint.Close()
	if err := g.catalog(); err != nil {
		t.Fatal(err)
	}
	g.tokens.Revoke()
	want(t, g.catalog(), r.ErrUnavailable, "a revoked token")
	err := g.catalog()
	want(t, err, r.ErrUnavailable, "a closed endpoint")
	g.hidden(t, err)
	if n := g.requests.Load(); n != 3 {
		t.Fatalf("the source received %d requests, want the two that were served and the refused one", n)
	}
}

// A 401 is an unavailable source and drops the token; the request is not repeated, and the next one brings a new token.
func TestARefusedTokenIsDropped(t *testing.T) {
	g := newTokenRig(t)
	if err := g.catalog(); err != nil {
		t.Fatal(err)
	}
	g.tokens.Revoke()
	err := g.catalog()
	want(t, err, r.ErrUnavailable, "a revoked token")
	g.hidden(t, err)
	if g.requests.Load() != 2 || g.tokens.Asked() != 1 {
		t.Fatalf("the source received %d requests, the token endpoint %d", g.requests.Load(), g.tokens.Asked())
	}
	if err := g.catalog(); err != nil || g.tokens.Asked() != 2 {
		t.Fatal(err, g.tokens.Asked())
	}
	// Another refusal is about the person, not the platform: the token stays.
	stranger := g.sc
	stranger.Owner.Subject = "nobody"
	_, err = g.adapter.DescribeCatalog(ctx, stranger)
	want(t, err, r.ErrDenied, "an unknown subject")
	if err := g.catalog(); err != nil || g.tokens.Asked() != 2 {
		t.Fatal(err, g.tokens.Asked())
	}
}

// The token endpoint's certificate is held to its own CA, the source's to the source's.
func TestEachHostHasItsOwnRoots(t *testing.T) {
	g := newTokenRig(t, func(c *httpsource.Config, _ *sourcetest.Tokens) { c.Credentials.RootCAs = nil })
	want(t, g.catalog(), r.ErrUnavailable, "a token endpoint the system's roots do not vouch for")
	if g.tokens.Asked() != 0 || g.requests.Load() != 0 {
		t.Fatal("a request went out")
	}
}

func TestTheOptionsOfAClientAreCheckedAndNeverShown(t *testing.T) {
	g := newTokenRig(t)
	dir := t.TempDir()
	ca := func(name string, srv *httptest.Server) string {
		f := filepath.Join(dir, name)
		if err := os.WriteFile(f, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o644); err != nil {
			t.Fatal(err)
		}
		return f
	}
	env := map[string]string{"CLIENT_SECRET": testClientSecret, "SOURCE_AUTH": testToken, "SPACED": "SECRET-PW with a space"}
	getenv := func(n string) string { return env[n] }
	options := func(change map[string]any) json.RawMessage {
		o := map[string]any{"base_url": g.src.URL, "ca_file": ca("source.pem", g.src), "token_url": g.endpoint.URL + "/token", "client_id": testClientID, "client_secret_env": "CLIENT_SECRET", "token_ca_file": ca("tokens.pem", g.endpoint)}
		for k, v := range change {
			if o[k] = v; v == nil {
				delete(o, k)
			}
		}
		b, _ := json.Marshal(o)
		return b
	}
	a, err := httpsource.Factory(options(nil), getenv)
	if err != nil {
		t.Fatal(err)
	}
	defer a.(interface{ Close() }).Close()
	if _, err = a.DescribeCatalog(ctx, g.sc); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		change map[string]any
		field  string
	}{
		"both ways":                        {map[string]any{"auth_env": "SOURCE_AUTH"}, "auth_env, token_url"},
		"no endpoint":                      {map[string]any{"token_url": nil}, "token_url, client_id, client_secret_env"},
		"no client":                        {map[string]any{"client_id": nil}, "token_url, client_id, client_secret_env"},
		"no secret":                        {map[string]any{"client_secret_env": nil}, "token_url, client_id, client_secret_env"},
		"a scope alone":                    {map[string]any{"token_url": nil, "client_id": nil, "client_secret_env": nil, "token_ca_file": nil, "token_scope": "a"}, "token_url, client_id, client_secret_env"},
		"a secret that is not set":         {map[string]any{"client_secret_env": "UNSET"}, "client_secret_env"},
		"a secret in place of its name":    {map[string]any{"client_secret_env": "SECRET-PW"}, "client_secret_env"},
		"a secret with a space":            {map[string]any{"client_secret_env": "SPACED"}, "client_secret_env"},
		"a client with a space":            {map[string]any{"client_id": "SECRET-PW x"}, "client_id"},
		"a client of 257 characters":       {map[string]any{"client_id": strings.Repeat("a", 257)}, "client_id"},
		"plain http to a host":             {map[string]any{"token_url": "http://SECRET-PW.example.test/token", "loopback_http": true}, "token_url"},
		"plain http to loopback, unasked":  {map[string]any{"token_url": "http://127.0.0.1:9/token"}, "token_url"},
		"a user in the URL":                {map[string]any{"token_url": "https://u:SECRET-PW@idp.example.test/token"}, "token_url"},
		"a query":                          {map[string]any{"token_url": "https://idp.example.test/token?k=SECRET-PW"}, "token_url"},
		"a fragment":                       {map[string]any{"token_url": "https://idp.example.test/token#SECRET-PW"}, "token_url"},
		"a scope with two spaces":          {map[string]any{"token_scope": "SECRET-PW  b"}, "token_scope"},
		"a scope with a quotation mark":    {map[string]any{"token_scope": `SECRET-PW"`}, "token_scope"},
		"scopes over 1024 characters":      {map[string]any{"token_scope": strings.Repeat("ab ", 341) + "abc"}, "token_scope"},
		"an audience with a space":         {map[string]any{"token_audience": "SECRET-PW b"}, "token_audience"},
		"a CA that is not there":           {map[string]any{"token_ca_file": "/nonexistent/SECRET-PW.pem"}, "token_ca_file"},
		"an option that does not exist":    {map[string]any{"client_secret": "SECRET-PW"}, "options"},
		"a scope for a fixed bearer alone": {map[string]any{"auth_env": "SOURCE_AUTH", "token_url": nil, "client_id": nil, "client_secret_env": nil, "token_ca_file": nil, "token_scope": "a"}, "auth_env, token_url"},
	} {
		_, err := httpsource.Factory(options(c.change), getenv)
		if err == nil || !strings.HasPrefix(err.Error(), "httpsource: "+c.field+" ") {
			t.Fatalf("%s: %v", name, err)
		}
		for _, bad := range []string{"SECRET-PW", testClientSecret, testClientID, testToken, "example.test", dir} {
			if strings.Contains(err.Error(), bad) {
				t.Fatalf("%s: the error shows %q: %v", name, bad, err)
			}
		}
	}
	// As Go values too: a connection has one bearer.
	both := g.config
	both.Token = testToken
	if _, err := httpsource.New(both); err == nil {
		t.Fatal("two bearers")
	}
	// Both hosts on plain HTTP, where the connection allows a loopback address.
	plain := httptest.NewServer(g.tokens)
	defer plain.Close()
	b, err := httpsource.Factory(options(map[string]any{"token_url": plain.URL, "token_ca_file": nil, "loopback_http": true, "token_scope": strings.Repeat("ab ", 341) + "a"}), getenv)
	if err != nil {
		t.Fatal(err)
	}
	b.(interface{ Close() }).Close()
}

// A client certificate goes to the source, whatever the bearer; the token endpoint is not shown one.
func TestAClientCertificateAccompaniesAToken(t *testing.T) {
	k := newPKI(t)
	tokens := &sourcetest.Tokens{ClientID: testClientID, ClientSecret: testClientSecret}
	sim := contractsim.Financial()
	owner := contractsim.DemoOwner(contractsim.DemoPrincipal(), contractsim.FinanceIntegration)
	sim.Grant(owner, contractsim.DefaultGrant())
	var shown atomic.Int32
	src := serverOf(t, k, sourcetest.New(sim, sourcetest.Options{Accept: tokens.Valid, RequireClientCertificate: true}))
	endpoint := serverOf(t, k, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		shown.Add(int32(len(req.TLS.PeerCertificates)))
		tokens.ServeHTTP(w, req)
	}))
	b, _ := json.Marshal(map[string]any{"base_url": src.URL, "ca_file": k.caFile, "client_cert_file": k.clientCertFile, "client_key_file": k.clientKeyFile, "token_url": endpoint.URL, "client_id": testClientID, "client_secret_env": "S", "token_ca_file": k.caFile})
	a, err := httpsource.Factory(b, func(string) string { return testClientSecret })
	if err != nil {
		t.Fatal(err)
	}
	defer a.(interface{ Close() }).Close()
	if _, err := a.DescribeCatalog(ctx, r.SourceContext{Owner: owner, SourceTenant: "tenant_a"}); err != nil {
		t.Fatal(err)
	}
	if tokens.Asked() != 1 || shown.Load() != 0 {
		t.Fatalf("asked %d times, shown %d certificates", tokens.Asked(), shown.Load())
	}
}
