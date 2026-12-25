package sourcetest

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sync"
	"time"

	r "idp.local/reporting/reporting"
)

// Tokens is a product's authorization server as far as the platform meets it (ADR 0029, S27-A): a token endpoint for one client by the
// client credentials grant, and Valid, by which the reference source verifies what the platform then presents (Options.Accept). A real
// product verifies issuer, audience, signature and expiry; here a token is valid while it is remembered and has not expired.
type Tokens struct {
	ClientID, ClientSecret string
	Scope, Audience        string        // what the request must ask for; "" is a request that does not name it
	Lifetime               time.Duration // 0 is an hour
	Now                    func() time.Time

	mu     sync.Mutex
	issued map[string]time.Time
	asked  int
}

func (t *Tokens) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

// ServeHTTP answers a request of RFC 6749 section 4.4 whose client authenticates by HTTP Basic, both parts form-encoded (section 2.3.1).
func (t *Tokens) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.asked++
	refuse := func(status int, code string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
	}
	id, secret, ok := req.BasicAuth()
	id, e1 := url.QueryUnescape(id)
	secret, e2 := url.QueryUnescape(secret)
	if !ok || e1 != nil || e2 != nil || id != t.ClientID || secret != t.ClientSecret {
		refuse(http.StatusUnauthorized, "invalid_client")
		return
	}
	want := url.Values{"grant_type": {"client_credentials"}}
	if t.Scope != "" {
		want.Set("scope", t.Scope)
	}
	if t.Audience != "" {
		want.Set("audience", t.Audience)
	}
	if req.Method != http.MethodPost || req.URL.RawQuery != "" || req.ParseForm() != nil || req.PostForm.Encode() != want.Encode() {
		refuse(http.StatusBadRequest, "invalid_request")
		return
	}
	lifetime := t.Lifetime
	if lifetime == 0 {
		lifetime = time.Hour
	}
	if t.issued == nil {
		t.issued = map[string]time.Time{}
	}
	token := "ACCESS-" + r.NewID()
	t.issued[token] = t.now().Add(lifetime)
	w.Header().Set("Content-Type", "application/json;charset=UTF-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": token, "token_type": "Bearer", "expires_in": int(lifetime / time.Second), "scope": t.Scope})
}

// Valid says whether the token was issued, has not expired and was not revoked.
func (t *Tokens) Valid(token string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	until, ok := t.issued[token]
	return ok && t.now().Before(until)
}

// Revoke makes every token issued so far invalid.
func (t *Tokens) Revoke() { t.mu.Lock(); defer t.mu.Unlock(); clear(t.issued) }

// Asked is how many requests the endpoint has had, refused ones included.
func (t *Tokens) Asked() int { t.mu.Lock(); defer t.mu.Unlock(); return t.asked }

// Issued are the tokens given out and not revoked.
func (t *Tokens) Issued() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []string
	for token := range t.issued {
		out = append(out, token)
	}
	return out
}
