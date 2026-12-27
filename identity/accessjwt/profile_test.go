package accessjwt_test

import (
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"idp.local/reporting/identity/accessjwt"
)

// hydraClaims is what Ory Hydra v26.2.0 puts in an access token by its defaults, as read from one it signed on 2026-12-27.
func hydraClaims() map[string]any {
	now := time.Now().Unix()
	return map[string]any{"aud": []string{"https://reporting.example.invalid"}, "client_id": "web-a", "exp": now + 540, "ext": map[string]any{}, "iat": now - 60,
		"iss": issuer, "jti": "83fa542f-7da1-4766-b19f-85551f92f3d0", "nbf": now - 60, "scp": []string{"openid", "reporting.read"}, "sub": "subject-a"}
}

func signAs(t *testing.T, k *rsa.PrivateKey, typ string, c map[string]any) string {
	t.Helper()
	payload, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "key-1", "typ": typ})
	return signRaw(t, k, header, payload)
}

func hydra(t *testing.T, k *rsa.PrivateKey) *accessjwt.Verifier {
	t.Helper()
	c := config(t, k)
	c.TokenProfile = accessjwt.ProfileHydra
	v, err := accessjwt.New(c)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// ADR 0040: the operator names the form of the issuer's tokens, and only that form is read.
func TestHydraProfileReadsHydraTokensAndNoOther(t *testing.T) {
	k := key(t)
	h := hydra(t, k)
	p, err := authenticate(h, signAs(t, k, "JWT", hydraClaims()))
	if err != nil || p.Tenant != "platform-a" || p.Subject != "subject-a" || p.Issuer != issuer {
		t.Fatalf("a token of Hydra's is refused: %+v %v", p, err)
	}
	for name, change := range map[string]func(map[string]any){
		"the scope as text":   func(c map[string]any) { delete(c, "scp"); c["scope"] = "openid reporting.read" },
		"the scope both ways": func(c map[string]any) { c["scope"] = "openid reporting.read" },
		"what the login adds to tokens": func(c map[string]any) {
			c["tenant_id"] = "attacker"
			c["roles"] = []string{"administrator"}
			c["acr"] = "mfa"
			c["auth_time"] = 1
		},
	} {
		c := hydraClaims()
		change(c)
		if p, err := authenticate(h, signAs(t, k, "JWT", c)); err != nil || p.Tenant != "platform-a" || len(p.Roles) != 0 {
			t.Errorf("%s: %+v %v", name, p, err)
		}
	}
	requireDenied(t, h, sign(t, k, claims()))
	requireDenied(t, h, signAs(t, k, "at+jwt", hydraClaims()))
	requireDenied(t, h, signAs(t, k, "", hydraClaims()))
	// Without the profile nothing has changed: neither the type nor the list is an access token's.
	for _, profile := range []string{"", accessjwt.ProfileRFC9068} {
		c := config(t, k)
		c.TokenProfile = profile
		v, err := accessjwt.New(c)
		if err != nil {
			t.Fatal(err)
		}
		requireDenied(t, v, signAs(t, k, "JWT", hydraClaims()))
		requireDenied(t, v, signAs(t, k, "JWT", claims()))
		if _, err := authenticate(v, signAs(t, k, "at+jwt", hydraClaims())); !errors.Is(err, accessjwt.ErrInsufficientScope) {
			t.Errorf("profile %q reads a list of scopes: %v", profile, err)
		}
		if _, err := authenticate(v, sign(t, k, claims())); err != nil {
			t.Errorf("profile %q refuses the standard's token: %v", profile, err)
		}
	}
	for _, profile := range []string{"Hydra", "jwt", "any", " hydra"} {
		c := config(t, k)
		c.TokenProfile = profile
		if _, err := accessjwt.New(c); err == nil {
			t.Errorf("profile %q is accepted", profile)
		}
	}
}

// Hydra types an ID token as it types an access token. What an ID token carries, or lacks, refuses it even where its audience were right.
func TestHydraProfileRefusesAnIDToken(t *testing.T) {
	k := key(t)
	h := hydra(t, k)
	now := time.Now().Unix()
	id := func() map[string]any {
		return map[string]any{"iss": issuer, "sub": "subject-a", "aud": []string{"https://reporting.example.invalid"}, "iat": now - 60, "exp": now + 540, "auth_time": now - 61,
			"rat": now - 61, "jti": "id-token", "sid": "session"}
	}
	requireDenied(t, h, signAs(t, k, "JWT", id()))
	for _, name := range []string{"nonce", "at_hash", "c_hash"} {
		for _, value := range []any{"value", nil} {
			c := hydraClaims()
			c[name] = value
			requireDenied(t, h, signAs(t, k, "JWT", c))
		}
	}
}

func TestHydraProfileHoldsTheScopeToTheSameRules(t *testing.T) {
	k := key(t)
	h := hydra(t, k)
	many := make([]string, 65)
	for n := range many {
		many[n] = "s" + string(rune('A'+n%26)) + string(rune('a'+n/26))
	}
	many[0] = "reporting.read"
	for name, change := range map[string]func(map[string]any){
		"a null list":              func(c map[string]any) { c["scp"] = nil },
		"a text for a list":        func(c map[string]any) { c["scp"] = "reporting.read" },
		"a null in the list":       func(c map[string]any) { c["scp"] = []any{"reporting.read", nil} },
		"a number in the list":     func(c map[string]any) { c["scp"] = []any{"reporting.read", 1} },
		"a scope twice":            func(c map[string]any) { c["scp"] = []string{"reporting.read", "reporting.read"} },
		"two scopes in one":        func(c map[string]any) { c["scp"] = []string{"openid reporting.read"} },
		"an empty scope":           func(c map[string]any) { c["scp"] = []string{"reporting.read", ""} },
		"more than sixty-four":     func(c map[string]any) { c["scp"] = many },
		"a list and a list of two": func(c map[string]any) { c["scope"] = []string{"reporting.read"} },
		"a list and a null":        func(c map[string]any) { c["scope"] = nil },
	} {
		c := hydraClaims()
		change(c)
		t.Run(name, func(t *testing.T) { requireDenied(t, h, signAs(t, k, "JWT", c)) })
	}
	for name, change := range map[string]func(map[string]any){
		"no scope at all":       func(c map[string]any) { delete(c, "scp") },
		"an empty list":         func(c map[string]any) { c["scp"] = []string{} },
		"another scope":         func(c map[string]any) { c["scp"] = []string{"reporting.reader"} },
		"the list alone has it": func(c map[string]any) { c["scope"] = "openid" },
		"the text alone has it": func(c map[string]any) { c["scp"] = []string{"openid"}; c["scope"] = "reporting.read" },
		"in capitals":           func(c map[string]any) { c["scp"] = []string{"REPORTING.READ"} },
		"the list and no words": func(c map[string]any) { c["scope"] = "" },
	} {
		c := hydraClaims()
		change(c)
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "https://reporting.example.invalid/api/reporting/v1/catalog", nil)
			req.Header.Set("Authorization", "Bearer "+signAs(t, k, "JWT", c))
			if p, err := h.Authenticate(req); !errors.Is(err, accessjwt.ErrInsufficientScope) || p.Tenant != "" {
				t.Fatalf("%+v %v", p, err)
			}
		})
	}
}
