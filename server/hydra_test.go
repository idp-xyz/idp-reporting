package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"idp.local/reporting/identity/accessjwt"
	"idp.local/reporting/identity/signin"
)

// ADR 0040: the operator names the form of the issuer's tokens; a word that is none of them, or an audience that an ID token would have, stops the start.
func TestConfigTokenProfile(t *testing.T) {
	const secret = "TOPSECRET-value-Zq7"
	with := func(profile any, change func(d map[string]any)) []byte {
		d := validDoc()
		d["issuer"].(map[string]any)["token_profile"] = profile
		d["sign_in"] = signInDoc()
		if change != nil {
			change(d)
		}
		return encode(t, d)
	}
	for profile, audience := range map[string]string{"": "", "rfc9068": "", "hydra": "reporting"} {
		c, err := ParseConfig(with(profile, nil))
		if err != nil {
			t.Fatalf("%q: %v", profile, err)
		}
		if got := c.SignInClient("").Audience; got != audience {
			t.Errorf("%q asks for the audience %q", profile, got)
		}
		c.SignIn = nil
		if c.SignInClient("") != nil {
			t.Errorf("%q: a sign-in without a section", profile)
		}
	}
	sameAsClient := func(d map[string]any) { d["issuer"].(map[string]any)["audience"] = "reporting-console" }
	if _, err := ParseConfig(with("rfc9068", sameAsClient)); err != nil {
		t.Errorf("the standard's type tells an ID token apart: %v", err)
	}
	for name, doc := range map[string][]byte{
		"another word":             with(secret, nil),
		"another case":             with("Hydra", nil),
		"a list":                   with([]string{"hydra"}, nil),
		"the client's audience":    with("hydra", sameAsClient),
		"an audience of two words": with("hydra", func(d map[string]any) { d["issuer"].(map[string]any)["audience"] = "reporting " + secret }),
	} {
		_, err := ParseConfig(doc)
		var ce *ConfigError
		if !errors.As(err, &ce) || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "reporting-console") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A server whose issuer is Hydra: the console is told which audience to ask for, the token that comes back opens a session, and what Hydra signs for
// somebody else, or without the scope, does not. A server without the profile takes none of it.
func TestServerWithHydraTokens(t *testing.T) {
	w := newWorld(t)
	good := mint(t, w.keys[0], claims{Hydra: true, Scope: "openid " + testScope})
	var answer atomic.Value
	answer.Store(good)
	provider := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(rw).Encode(map[string]any{"access_token": answer.Load(), "token_type": "bearer", "expires_in": 300})
	}))
	defer provider.Close()
	w.cfg.Issuer.TokenProfile = accessjwt.ProfileHydra
	w.cfg.SignIn = &SignInConfig{AuthorizationEndpoint: provider.URL + "/oauth2/auth", TokenEndpoint: provider.URL + "/oauth2/token", ClientID: testClient, RedirectURI: "https://reporting.example/console/", Scope: "openid " + testScope, LoopbackHTTP: true}
	s := startWorld(t, w)
	var public signin.Public
	if status, _, body := s.do(t, "GET", "/api/reporting/v1/sign-in", "", nil); status != 200 || json.Unmarshal(body, &public) != nil || public.Audience != testAudience {
		t.Fatalf("%d %s", status, body)
	}
	exchange := func(code string) (int, string) {
		status, _, body := s.do(t, "POST", "/api/reporting/v1/sign-in/token", "", map[string]string{"code": code, "code_verifier": strings.Repeat("v", 43), "nonce": strings.Repeat("n", 22)})
		return status, strings.TrimSpace(string(body))
	}
	if status, body := exchange("code-1"); status != 200 || !strings.Contains(body, good) {
		t.Fatalf("%d %s", status, body)
	}
	if status, _, body := s.do(t, "GET", "/api/reporting/v1/session", good, nil); status != 200 {
		t.Fatalf("the token does not open a session: %d %s", status, body)
	}
	answer.Store(mint(t, w.keys[0], claims{Hydra: true, Aud: "another-api"}))
	if status, body := exchange("code-2"); status != 403 || body != `{"error":"SIGN_IN_TOKEN_REFUSED"}` {
		t.Errorf("a token for the login page's default audience: %d %s", status, body)
	}
	for name, c := range map[string]struct {
		claims claims
		status int
	}{
		"the standard's form": {claims{}, 401}, "another client": {claims{Hydra: true, Client: "other"}, 401}, "without the scope": {claims{Hydra: true, Scope: "openid"}, 403}, "expired": {claims{Hydra: true, Expired: true}, 401},
	} {
		if status, _, _ := s.do(t, "GET", "/api/reporting/v1/session", mint(t, w.keys[0], c.claims), nil); status != c.status {
			t.Errorf("%s: %d", name, status)
		}
	}
	plain := newWorld(t)
	p := startWorld(t, plain)
	if status, _, _ := p.do(t, "GET", "/api/reporting/v1/session", mint(t, plain.keys[0], claims{Hydra: true}), nil); status != 401 {
		t.Errorf("without the profile: %d", status)
	}
}
