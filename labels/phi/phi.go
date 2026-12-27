// Package phi talks to PHI, the printing product, for the labels designed here (ADR 0035 decision 9, ADR 0038): what it prints, how a label
// will look, which printers there are, that a label is to be printed, and what came of it. The rules are the webhook deliverer's: https (plain http only to a loopback IP address, for
// tests), no redirect followed, every answer bounded, and nothing of the address, the key, the label or the answer in a log. PHI's words for
// a refusal are the one part of an answer that is returned, because they name the element a designer has to change.
package phi

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"idp.local/reporting/delivery/webhook"
	"idp.local/reporting/labels"
	r "idp.local/reporting/reporting"
)

// The bounds.
const (
	DefaultTimeout = 10 * time.Second
	// MaxTimeout is as long as somebody can be left waiting at a button.
	MaxTimeout  = 30 * time.Second
	maxKeyBytes = 1024

	maxErrorBytes        = 64 << 10
	maxCapabilitiesBytes = 256 << 10
	maxPictureBytes      = 8 << 20
	maxPrintersBytes     = 4 << 20
	// A job comes back with the values it was given.
	maxJobBytes  = 1 << 20
	maxJobsBytes = 4 << 20

	// jobsAsked is how many of a label's prints are looked at.
	jobsAsked = 20
	// MaxSites is the most sites of a tenant.
	MaxSites = 100
	// maxName bounds a name of PHI's, of a printer, a computer or a site. One that is longer is not one it gave.
	maxName = 200
)

// user is who PHI's own audit names for what this platform does. No role goes with it: drawing and printing need none at PHI, and this
// platform has no business with anything there that does. It is not a person: whom PHI knows is PHI's, and who published a label is in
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
	Tenants      map[string]Tenant // by this platform's
	// Transport replaces the client's transport (tests: a server with a certificate of its own).
	Transport http.RoundTripper
}

// Tenant is what a tenant of this platform's is in PHI. Without a site it can design labels and have them drawn, and print none.
type Tenant struct {
	Name  string
	Sites []string
}

// Client is a labels.Gateway.
type Client struct {
	base    string
	key     string
	tenants map[string]Tenant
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

// ValidSite says whether s may be PHI's name of a site.
func ValidSite(s string) bool {
	return s != "" && len(s) <= maxName && utf8.ValidString(s) && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, unicode.IsControl)
}

// New checks the configuration.
func New(c Config) (*Client, error) {
	if c.Timeout == 0 {
		c.Timeout = DefaultTimeout
	}
	if !ValidURL(c.URL, c.LoopbackHTTP) || !header(c.Key, maxKeyBytes) || c.Timeout < time.Second || c.Timeout > MaxTimeout || len(c.Tenants) == 0 {
		return nil, ErrConfig
	}
	tenants := map[string]Tenant{}
	for own, theirs := range c.Tenants {
		if own == "" || !ValidTenant(theirs.Name) || len(theirs.Sites) > MaxSites || slices.ContainsFunc(theirs.Sites, func(s string) bool { return !ValidSite(s) }) {
			return nil, ErrConfig
		}
		tenants[own] = Tenant{theirs.Name, slices.Clone(theirs.Sites)}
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
func (c *Client) Serves(tenant string) bool { return c.tenants[tenant].Name != "" }

// Prints implements labels.Gateway.
func (c *Client) Prints(tenant string) bool { return len(c.tenants[tenant].Sites) > 0 }

// answer is what PHI said, as far as limit reaches.
type answer struct {
	status int
	media  string
	body   []byte
}

// do sends one request. The error is the tenant's, or an outage: an answer that came is returned whatever its status.
func (c *Client) do(ctx context.Context, tenant, method, path string, in any, limit int) (answer, error) {
	theirs := c.tenants[tenant].Name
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
		return labels.Capabilities{}, a.list(nil)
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

// Printers implements labels.Gateway.
func (c *Client) Printers(ctx context.Context, tenant string) ([]labels.Printer, error) {
	if e := c.mayPrint(tenant); e != nil {
		return nil, e
	}
	a, e := c.do(ctx, tenant, http.MethodGet, "/v1/printers", nil, maxPrintersBytes)
	if e != nil {
		return nil, e
	}
	var list []struct {
		Printer  string `json:"printer_id"`
		Device   string `json:"device_id"`
		Site     string `json:"site_id"`
		Status   string `json:"device_status"`
		Name     string `json:"display_name"`
		Language string `json:"label_language"`
	}
	if e = a.list(&list); e != nil {
		return nil, e
	}
	out := []labels.Printer{}
	for _, v := range list {
		if !slices.Contains(c.tenants[tenant].Sites, v.Site) {
			continue
		}
		if !name(v.Printer) || !name(v.Device) || len(v.Language) > 20 {
			return nil, &labels.Outage{Code: labels.CodeAnswer}
		}
		if v.Name = labels.PlainReason(v.Name); v.Name == "" {
			v.Name = v.Printer
		}
		out = append(out, labels.Printer{Device: v.Device, Queue: v.Printer, Name: v.Name, Site: v.Site, Online: v.Status == "online" || v.Status == "degraded", Language: v.Language})
	}
	slices.SortFunc(out, func(a, b labels.Printer) int {
		return cmp.Or(strings.Compare(a.Site, b.Site), strings.Compare(a.Name, b.Name), strings.Compare(a.Device, b.Device), strings.Compare(a.Queue, b.Queue))
	})
	return out, nil
}

// mayPrint is the refusal of a tenant that has no PHI, or no site there.
func (c *Client) mayPrint(tenant string) error {
	if !c.Serves(tenant) {
		return labels.NoPHI()
	}
	if !c.Prints(tenant) {
		return labels.NoSites()
	}
	return nil
}

func name(s string) bool { return s != "" && len(s) <= maxName && utf8.ValidString(s) }

// list reads an answer that is a list. PHI writes an empty one as null too. A list is not refused on a label's account: another status than
// 200 is no answer to the question.
func (a answer) list(into any) error {
	if a.status != http.StatusOK {
		var outage *labels.Outage
		if e := a.failure(); errors.As(e, &outage) {
			return e
		}
		return &labels.Outage{Code: labels.CodeAnswer}
	}
	if json.Unmarshal(a.body, into) != nil {
		return &labels.Outage{Code: labels.CodeAnswer}
	}
	return nil
}

// job is what is read of a job of PHI's.
type job struct {
	ID      string    `json:"id"`
	Key     string    `json:"idempotency_key"`
	Stage   string    `json:"stage"`
	Copies  int       `json:"copies"`
	Created time.Time `json:"created_at"`
	Target  struct {
		Device  string `json:"device_id"`
		Printer string `json:"printer_id"`
	} `json:"target"`
	Execution struct {
		Hold string `json:"hold_reason"`
	} `json:"execution"`
}

// word says whether s is a code as PHI writes them, "" included when it may be.
func word(s string, empty bool) bool {
	return (s != "" || empty) && len(s) <= 64 && !strings.ContainsFunc(s, func(c rune) bool { return (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' })
}

func (j job) read() (labels.Job, bool) {
	ok := header(j.ID, 64) && word(j.Stage, false) && word(j.Execution.Hold, true) && len(j.Target.Device) <= maxName && len(j.Target.Printer) <= maxName
	return labels.Job{ID: j.ID, Stage: j.Stage, Hold: j.Execution.Hold, Copies: j.Copies, Device: j.Target.Device, Printer: j.Target.Printer, At: j.Created.UTC()}, ok
}

// Print implements labels.Gateway. The job that comes back has to be the one that was asked for: a page of a proxy has a 2xx too, and
// somebody would wait at the printer for a label that nobody prints.
func (c *Client) Print(ctx context.Context, tenant string, o labels.Order) (labels.Job, error) {
	if e := c.mayPrint(tenant); e != nil {
		return labels.Job{}, e
	}
	if !slices.Contains(c.tenants[tenant].Sites, o.Printer.Site) {
		return labels.Job{}, r.ErrInvalid
	}
	values := o.Values
	if values == nil {
		values = map[string]string{}
	}
	in := map[string]any{
		"idempotency_key": o.Key, "job_type": "label", "copies": o.Copies,
		"target":       map[string]string{"site_id": o.Printer.Site, "device_id": o.Printer.Device, "printer_id": o.Printer.Queue},
		"business_ref": map[string]string{"type": "label", "id": o.Reference},
		"label":        map[string]any{"source": o.Publication.Source, "compiler_version": o.Publication.CompilerVersion, "schema_json": o.Publication.Schema},
		"parameters":   values,
	}
	if o.Language != "" {
		in["options"] = map[string]string{"output_format": o.Language}
	}
	a, e := c.do(ctx, tenant, http.MethodPost, "/v1/jobs", in, maxJobBytes)
	if e != nil {
		return labels.Job{}, e
	}
	if a.status != http.StatusAccepted {
		return labels.Job{}, a.failure()
	}
	var j job
	if json.Unmarshal(a.body, &j) != nil || j.Key != o.Key {
		return labels.Job{}, &labels.Outage{Code: labels.CodeAnswer}
	}
	v, ok := j.read()
	if !ok {
		return labels.Job{}, &labels.Outage{Code: labels.CodeAnswer}
	}
	return v, nil
}

// Jobs implements labels.Gateway. PHI looks for a text anywhere in a job's names; only a key that begins with the label's is one of ours.
func (c *Client) Jobs(ctx context.Context, tenant, label string) ([]labels.Job, error) {
	if e := c.mayPrint(tenant); e != nil {
		return nil, e
	}
	prefix := labels.PrintsOf(label)
	a, e := c.do(ctx, tenant, http.MethodGet, "/v1/jobs?limit="+strconv.Itoa(jobsAsked)+"&q="+url.QueryEscape(prefix), nil, maxJobsBytes)
	if e != nil {
		return nil, e
	}
	var list []job
	if e = a.list(&list); e != nil {
		return nil, e
	}
	out := []labels.Job{}
	for _, j := range list {
		if !strings.HasPrefix(j.Key, prefix) {
			continue
		}
		v, ok := j.read()
		if !ok {
			return nil, &labels.Outage{Code: labels.CodeAnswer}
		}
		out = append(out, v)
	}
	return out, nil
}
