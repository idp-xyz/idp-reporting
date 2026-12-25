package httpsource

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"idp.local/reporting/adapters/httpsource/protocol"
)

const (
	maxTokenAnswer   = 64 << 10
	maxAccessToken   = 8192
	maxTokenLifetime = 86400 // seconds
	// maxTokenMargin is how long before its expiry a token is no longer used; of a short-lived one, a tenth of its lifetime.
	maxTokenMargin = time.Minute
)

// ClientCredentials is how a connection obtains the bearer it sends (ADR 0029 decision 1, S27-A): the OAuth 2.0 client credentials grant
// (RFC 6749 section 4.4) at the token endpoint of the product's authorization server, where the platform is a registered client. The
// request to the source is what it is with a fixed credential. The secret goes to the token endpoint only, the token to the source only.
type ClientCredentials struct {
	// TokenURL is the token endpoint: https:// without user, query or fragment; http:// only to a loopback IP address with the
	// connection's LoopbackHTTP.
	TokenURL string
	ClientID string
	// ClientSecret authenticates the client by HTTP Basic (client_secret_basic).
	ClientSecret string
	Scope        string // optional: the scopes asked for, separated by single spaces
	Audience     string // optional: the audience asked for, a parameter some authorization servers need
	// RootCAs, when set, replaces the system's roots for the token endpoint's certificate (Config.RootCAs is the source's).
	RootCAs *x509.CertPool
}

// tokenSource holds a connection's access token, in memory only, and asks for the next one when it is needed.
type tokenSource struct {
	url, id, secret string // the client's id and secret as HTTP Basic carries them
	form            string
	timeout         time.Duration
	now             func() time.Time
	client          *http.Client
	tr              *http.Transport

	mu     sync.Mutex
	token  string
	until  time.Time // the token is used before this time
	asking *asking
}

// asking is one request to the token endpoint and everybody who waits for it. The fields are read after done is closed.
type asking struct {
	done   chan struct{}
	token  string
	reason string // why there is no token, in fixed words; "" when there is one
}

func newTokenSource(c ClientCredentials, loopback bool, timeout time.Duration, now func() time.Time) (*tokenSource, error) {
	u, err := endpoint("token_url", c.TokenURL, loopback)
	if err != nil {
		return nil, err
	}
	if !protocol.Printable(c.ClientID, 256) {
		return nil, errConfig("client_id", "must be 1..256 printable characters without a space")
	}
	if !protocol.Printable(c.ClientSecret, 4096) {
		return nil, errConfig("client_secret_env", "names a secret that is not 1..4096 printable characters without a space")
	}
	form := url.Values{"grant_type": {"client_credentials"}}
	if c.Scope != "" {
		for _, s := range strings.Split(c.Scope, " ") {
			if !protocol.Printable(s, 1024) || len(c.Scope) > 1024 || strings.ContainsAny(s, `"\`) {
				return nil, errConfig("token_scope", "must be scopes of printable characters separated by single spaces, at most 1024 characters")
			}
		}
		form.Set("scope", c.Scope)
	}
	if c.Audience != "" {
		if !protocol.Printable(c.Audience, 1024) {
			return nil, errConfig("token_audience", "must be 1..1024 printable characters without a space")
		}
		form.Set("audience", c.Audience)
	}
	tr := transport(timeout, c.RootCAs, nil)
	// Both parts are form-encoded before HTTP Basic encodes them (RFC 6749 section 2.3.1).
	return &tokenSource{url: u.String(), id: url.QueryEscape(c.ClientID), secret: url.QueryEscape(c.ClientSecret), form: form.Encode(), timeout: timeout, now: now, client: clientOf(tr), tr: tr}, nil
}

// bearer is the token to send now: the kept one while it may be used, or the answer of one request to the token endpoint, which everybody
// who needs a token at that time waits for. It causes at most one request. The reason, in fixed words, says why there is no token.
func (s *tokenSource) bearer(ctx context.Context) (token, reason string) {
	s.mu.Lock()
	if s.token != "" && s.now().Before(s.until) {
		defer s.mu.Unlock()
		return s.token, ""
	}
	a := s.asking
	if a == nil {
		a = &asking{done: make(chan struct{})}
		s.asking = a
		// The request is nobody's own: it does not end because the person who happened to be first went away.
		go s.ask(a)
	}
	s.mu.Unlock()
	select {
	case <-a.done:
		return a.token, a.reason
	case <-ctx.Done():
		return "", "no access token arrived in time"
	}
}

func (s *tokenSource) ask(a *asking) {
	asked := s.now() // the lifetime counts from before the request: the token is never thought to live longer than it does
	var lifetime time.Duration
	a.token, lifetime, a.reason = s.fetch()
	s.mu.Lock()
	if a.reason == "" {
		s.token, s.until = a.token, asked.Add(lifetime-min(maxTokenMargin, lifetime/10))
	}
	s.asking = nil
	s.mu.Unlock()
	close(a.done)
}

// drop forgets the token the source refused, unless a newer one has taken its place.
func (s *tokenSource) drop(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token == token {
		s.token = ""
	}
}

// fetch sends one request. What is not a 200 with a bearer token and its lifetime is no token; the reason holds nothing of the answer but
// its status.
func (s *tokenSource) fetch() (token string, lifetime time.Duration, reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, strings.NewReader(s.form))
	if err != nil {
		return "", 0, "the request for an access token cannot be made"
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.SetBasicAuth(s.id, s.secret)
	resp, err := s.client.Do(req)
	if err != nil {
		return "", 0, "the token endpoint did not answer in time or could not be reached"
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Sprintf("the token endpoint answered status %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenAnswer+1))
	if err != nil {
		return "", 0, "the token endpoint's answer did not arrive whole in time"
	}
	// A map, not a struct: encoding/json would take a field spelled in another case. What else the answer holds is not looked at.
	var answer map[string]json.RawMessage
	if len(b) > maxTokenAnswer || !isJSON(resp.Header.Get("Content-Type")) || json.Unmarshal(b, &answer) != nil {
		return "", 0, "the token endpoint's answer is not one JSON object of at most 64 KiB"
	}
	var kind string
	seconds, err := strconv.ParseInt(string(answer["expires_in"]), 10, 64)
	if json.Unmarshal(answer["access_token"], &token) != nil || !protocol.Printable(token, maxAccessToken) ||
		json.Unmarshal(answer["token_type"], &kind) != nil || !strings.EqualFold(kind, "Bearer") ||
		err != nil || seconds < 1 || seconds > maxTokenLifetime {
		return "", 0, "the token endpoint's answer has no bearer token with a lifetime of 1..86400 seconds"
	}
	return token, time.Duration(seconds) * time.Second, ""
}
