// Package phi talks to PHI, the printing product, for the labels designed here (ADR 0035 decision 9): what it prints, how a label will look,
// and that a version is published or withdrawn. The rules are the webhook deliverer's: https (plain http only to a loopback IP address, for
// tests), no redirect followed, every answer bounded, and nothing of the address, the key, the label or the answer in a log. PHI's words for
// a refusal are the one part of an answer that is returned, because they name the element a designer has to change.
package phi

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"idp.local/reporting/delivery/webhook"
	"idp.local/reporting/labels"
	r "idp.local/reporting/reporting"
)

// The bounds.
const (
	DefaultTimeout = 10 * time.Second
	// MaxTimeout leaves room under labels.SenderLease for a request that takes all of it.
	MaxTimeout  = 30 * time.Second
	maxKeyBytes = 1024

	maxErrorBytes        = 64 << 10
	maxCapabilitiesBytes = 256 << 10
	maxPictureBytes      = 8 << 20
	// PHI answers a publication with the version it stored, source included, which JSON makes longer.
	maxVersionBytes = 2*labels.MaxSourceBytes + 1<<20
)

// user is who PHI's own audit names for what this platform does. It is not a person: whom PHI knows is PHI's, and who published a label is in
// this platform's record.
const user = "idp-reporting"

// ErrConfig is the one refusal of a configuration; its text names no value.
var ErrConfig = errors.New("phi: the url (https without user information, query or fragment, or http to a loopback IP address with loopback_http), the key (1 to 1024 printable ASCII characters), the ca_file, the timeout (1 to 30 seconds) or the tenants are refused")

// Config is the connection to one PHI.
type Config struct {
	URL          string
	Key          string
	CA           string // a PEM file of the authorities PHI's certificate may come from; empty: the system's
	Timeout      time.Duration
	LoopbackHTTP bool
	Tenants      map[string]string // PHI's tenant by this platform's
	// Transport replaces the client's transport (tests: a server with a certificate of its own).
	Transport http.RoundTripper
}

// Client is a labels.Gateway.
type Client struct {
	base    string
	key     string
	tenants map[string]string
	client  *http.Client
}

var _ labels.Gateway = (*Client)(nil)

// ValidURL says whether u may be PHI's address.
func ValidURL(u string, loopbackHTTP bool) bool {
	return webhook.ValidURL(u, loopbackHTTP) && !strings.Contains(u, "?")
}

// header says whether s can stand in a header as it is.
func header(s string, most int) bool {
	return s != "" && len(s) <= most && !strings.ContainsFunc(s, func(c rune) bool { return c < 0x21 || c > 0x7e })
}

// ValidTenant says whether s may be PHI's name of a tenant.
func ValidTenant(s string) bool { return header(s, 128) }

// New checks the configuration.
func New(c Config) (*Client, error) {
	if c.Timeout == 0 {
		c.Timeout = DefaultTimeout
	}
	if !ValidURL(c.URL, c.LoopbackHTTP) || !header(c.Key, maxKeyBytes) || c.Timeout < time.Second || c.Timeout > MaxTimeout || len(c.Tenants) == 0 {
		return nil, ErrConfig
	}
	tenants := map[string]string{}
	for own, theirs := range c.Tenants {
		if own == "" || !ValidTenant(theirs) {
			return nil, ErrConfig
		}
		tenants[own] = theirs
	}
	transport := c.Transport
	if transport == nil {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.MaxIdleConns, t.MaxIdleConnsPerHost = 4, 4
		t.Proxy = nil // a proxy is the host's network, not an environment variable the process inherits
		if c.CA != "" {
			pem, e := os.ReadFile(c.CA)
			pool := x509.NewCertPool()
			if e != nil || !pool.AppendCertsFromPEM(pem) {
				return nil, ErrConfig
			}
			t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}
		}
		transport = t
	}
	return &Client{base: strings.TrimRight(c.URL, "/"), key: c.Key, tenants: tenants, client: &http.Client{
		Transport: transport,
		Timeout:   c.Timeout,
		// The key goes to the address the deployment named and to no other.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// Close lets go of the idle connections.
func (c *Client) Close() { c.client.CloseIdleConnections() }

// Serves implements labels.Gateway.
func (c *Client) Serves(tenant string) bool { return c.tenants[tenant] != "" }

// answer is what PHI said, as far as limit reaches.
type answer struct {
	status int
	media  string
	body   []byte
}

// do sends one request. The error is the tenant's, or an outage: an answer that came is returned whatever its status.
func (c *Client) do(ctx context.Context, tenant, method, path string, in any, limit int) (answer, error) {
	theirs := c.tenants[tenant]
	if theirs == "" {
		return answer{}, labels.NoPHI()
	}
	var body io.Reader
	if in != nil {
		b, e := json.Marshal(in)
		if e != nil {
			return answer{}, r.ErrInvalid
		}
		body = bytes.NewReader(b)
	}
	req, e := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if e != nil {
		return answer{}, &labels.Outage{Code: labels.CodeAnswer}
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", "idp-reporting-labels/1")
	req.Header.Set("X-API-Key", c.key)
	req.Header.Set("X-Tenant-ID", theirs)
	req.Header.Set("X-User-ID", user)
	req.Header.Set("X-Phi-Roles", "designer")
	res, e := c.client.Do(req)
	if e != nil {
		// The error's text carries the address.
		return answer{}, &labels.Outage{Code: labels.CodeUnavailable}
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		limit = maxErrorBytes
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, int64(limit)+1))
	if e != nil {
		return answer{}, &labels.Outage{Code: labels.CodeUnavailable}
	}
	if len(b) > limit {
		return answer{}, &labels.Outage{Code: labels.CodeAnswer}
	}
	media, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	return answer{status: res.StatusCode, media: strings.TrimSpace(media), body: b}, nil
}

// refusal reads PHI's error. A 4xx without one is not PHI's: a proxy, or another service at the address, has said nothing about a label.
func (a answer) refusal() (code, message string, ok bool) {
	var v struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(a.body, &v) != nil || v.Error.Code == "" {
		return "", "", false
	}
	return v.Error.Code, labels.PlainReason(v.Error.Message), true
}

// failure is what an answer other than the one wanted means.
func (a answer) failure() error {
	switch {
	case a.status == http.StatusUnauthorized || a.status == http.StatusForbidden:
		return &labels.Outage{Code: labels.CodeDenied}
	case a.status >= 500 || a.status == http.StatusRequestTimeout || a.status == http.StatusTooManyRequests:
		return &labels.Outage{Code: labels.CodeUnavailable}
	}
	_, message, ok := a.refusal()
	switch {
	case !ok:
	case a.status == http.StatusConflict:
		return &labels.Refused{Code: labels.CodeConflict, Reason: message}
	case a.status == http.StatusBadRequest || a.status == http.StatusUnprocessableEntity || a.status == http.StatusRequestEntityTooLarge:
		return &labels.Refused{Code: labels.CodeRefused, Reason: message}
	}
	return &labels.Outage{Code: labels.CodeAnswer}
}

// Capabilities implements labels.Gateway.
func (c *Client) Capabilities(ctx context.Context, tenant string) (labels.Capabilities, error) {
	a, e := c.do(ctx, tenant, http.MethodGet, "/v1/label-capabilities", nil, maxCapabilitiesBytes)
	if e != nil {
		return labels.Capabilities{}, e
	}
	if a.status != http.StatusOK {
		// A list is not refused on a label's account: whatever this was, it was no answer to the question.
		var outage *labels.Outage
		if e = a.failure(); errors.As(e, &outage) {
			return labels.Capabilities{}, e
		}
		return labels.Capabilities{}, &labels.Outage{Code: labels.CodeAnswer}
	}
	v, e := labels.DecodeCapabilities(a.body)
	if _, incompatible := labels.DetailOf(e); e != nil && !incompatible {
		return labels.Capabilities{}, &labels.Outage{Code: labels.CodeAnswer}
	}
	return v, e
}

// Preview implements labels.Gateway.
func (c *Client) Preview(ctx context.Context, tenant string, p labels.Publication, values map[string]string, format string) ([]byte, error) {
	if values == nil {
		values = map[string]string{}
	}
	a, e := c.do(ctx, tenant, http.MethodPost, "/v1/previews", map[string]any{
		"source": p.Source, "compiler_version": p.CompilerVersion, "schema_json": p.Schema, "parameters": values, "output_format": format,
	}, maxPictureBytes)
	if e != nil {
		return nil, e
	}
	if a.status != http.StatusOK {
		return nil, a.failure()
	}
	if a.media != "image/png" || !bytes.HasPrefix(a.body, []byte("\x89PNG\r\n\x1a\n")) {
		return nil, &labels.Outage{Code: labels.CodeAnswer}
	}
	return a.body, nil
}

func versionPath(id string, version int) string {
	return "/v1/templates/" + url.PathEscape(id) + "/versions/" + strconv.Itoa(version)
}

// stored is what PHI says it has.
type stored struct {
	Template string `json:"template_id"`
	Version  int    `json:"version"`
	Status   string `json:"status"`
	Checksum string `json:"source_checksum"`
}

// Publish implements labels.Gateway. A 2xx is not enough: a page of a proxy has that too, and the label would then be shown as printable.
func (c *Client) Publish(ctx context.Context, tenant, id string, version int, name string, p labels.Publication) error {
	a, e := c.do(ctx, tenant, http.MethodPut, versionPath(id, version), map[string]any{
		"name": name, "source_format": labels.SourceFormat, "source": p.Source, "source_checksum": p.Checksum,
		"compiler_version": p.CompilerVersion, "profile": "L", "schema_json": p.Schema,
	}, maxVersionBytes)
	if e != nil {
		return e
	}
	if a.status != http.StatusOK && a.status != http.StatusCreated {
		return a.failure()
	}
	var v stored
	if json.Unmarshal(a.body, &v) != nil || v != (stored{id, version, "published", p.Checksum}) {
		return &labels.Outage{Code: labels.CodeAnswer}
	}
	return nil
}

// Withdraw implements labels.Gateway.
func (c *Client) Withdraw(ctx context.Context, tenant, id string, version int) (bool, error) {
	a, e := c.do(ctx, tenant, http.MethodPost, versionPath(id, version)+"/withdraw", nil, maxVersionBytes)
	if e != nil {
		return false, e
	}
	if a.status == http.StatusNotFound {
		// Only PHI's own "not found" says that there is nothing to withdraw. A wrong address answers 404 as well.
		if code, _, ok := a.refusal(); ok && code == "RENDER.TEMPLATE_NOT_FOUND" {
			return false, nil
		}
	}
	if a.status != http.StatusOK {
		return false, a.failure()
	}
	var v stored
	if json.Unmarshal(a.body, &v) != nil || v.Template != id || v.Version != version || v.Status != "withdrawn" {
		return false, &labels.Outage{Code: labels.CodeAnswer}
	}
	return true, nil
}
