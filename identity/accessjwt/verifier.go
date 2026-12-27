// Package accessjwt verifies the provisioned RS256 access-token profile at the
// reporting HTTP identity boundary. It does not implement login or discovery.
package accessjwt

import (
	"bytes"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/mail"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	r "idp.local/reporting/reporting"
)

const maxTokenBytes = 32 << 10

// ErrInvalidConfig deliberately contains no key, subject or configuration data.
var ErrInvalidConfig = errors.New("INVALID_ACCESS_JWT_CONFIG")

// ErrInsufficientScope identifies a verified, mapped token lacking the
// provisioned scope. Transports may recognize InsufficientScope() for RFC 6750.
var ErrInsufficientScope error = scopeDenied{}

type scopeDenied struct{}

func (scopeDenied) Error() string           { return "INSUFFICIENT_TOKEN_SCOPE" }
func (scopeDenied) Unwrap() error           { return r.ErrDenied }
func (scopeDenied) InsufficientScope() bool { return true }

// Binding is provisioned by a trusted operator, never populated from a token's
// tenant, email, role or product claims. It does not grant source business rights.
type Binding struct {
	Subject, ClientID, Tenant string
	Integrations              []string
	// Roles are the binding's roles (S12-A, ADR 0018): nil for none named (the default rights), else 1..5 distinct known names.
	Roles []string
	// Email is where the end of this person's scheduled runs is mailed (S16-B, ADR 0020's amendment): "" for none, else one address, an RFC
	// 5322 addr-spec of printable ASCII, at most MaxEmailBytes. It is the operator's, as every field here: no token claim and no route writes it.
	Email string
	// Companies are, by product, the companies the person may read of a product whose source has nobody to ask (S31-A, ADR 0032 decision 5):
	// 1..MaxCompanies ids, or EveryCompany alone. Which products need an entry is the server's to say. A product that is not in it has none.
	Companies map[string][]string
}

// EveryCompany, alone in a binding's list of companies, is every company there is and every row that names none.
const EveryCompany = "*"

// The bounds of a binding's companies of one product.
const (
	MaxCompanies    = 1000
	MaxCompanyBytes = 128
)

// The bounds of a binding's email (S16-B): one address, and the addresses one identity's bindings are mailed at together.
const (
	MaxEmailBytes = 254
	MaxEmails     = 4
)

// The profiles of an issuer's access tokens (ADR 0040): how a token says that it is one, and where its scope stands. Everything else is held to the
// same rules. ProfileRFC9068 is the standard's own and the default; ProfileHydra is what Ory Hydra signs, whose tokens cannot be told from an ID
// token by their type, so that one with the marks of an ID token is refused.
const (
	ProfileRFC9068 = "rfc9068"
	ProfileHydra   = "hydra"
)

// Config is one issuer's explicit trust and identity map. JWKS contains public
// keys obtained out of band from that issuer. No URL in a JWT is ever fetched.
type Config struct {
	Issuer, Audience, RequiredScope string
	// TokenProfile is ProfileRFC9068 ("" too) or ProfileHydra. It is the operator's; no token chooses it.
	TokenProfile     string
	JWKS             []byte
	MaxTokenLifetime time.Duration
	Bindings         []Binding
}

type subjectClient struct{ subject, clientID string }

// binding is one provisioned binding as the configuration keeps it: the principal a token of it is, and the address its runs are mailed at.
type binding struct {
	principal r.Principal
	email     string
	companies map[string][]string
}

type configuration struct {
	issuer, audience, requiredScope string
	hydra                           bool
	maxLifetime                     int64
	keys                            map[string]*rsa.PublicKey
	bindings                        map[subjectClient]binding
}

// Verifier has an immutable configuration snapshot per authentication. Its zero
// value denies all requests. Configuration replacement is atomic and local.
type Verifier struct{ current atomic.Pointer[configuration] }

func New(c Config) (*Verifier, error) {
	v := &Verifier{}
	if err := v.Replace(c); err != nil {
		return nil, err
	}
	return v, nil
}

// Replace validates the whole configuration before publishing it. Failure keeps
// the previous snapshot. Already-started authentications may finish on that
// snapshot; subsequent calls use the new keys and bindings. Empty bindings deny
// all identities. Production key acquisition and operator authorization are the
// caller's responsibility; this method is not exposed as an HTTP endpoint.
func (v *Verifier) Replace(c Config) error {
	if v == nil {
		return ErrInvalidConfig
	}
	u, err := url.Parse(c.Issuer)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(c.Issuer, "#") ||
		!text(c.Issuer, 512) || !text(c.Audience, 512) || !scopeToken(c.RequiredScope) || c.MaxTokenLifetime < time.Second || c.MaxTokenLifetime > time.Hour || c.MaxTokenLifetime%time.Second != 0 || len(c.Bindings) > 4096 ||
		c.TokenProfile != "" && c.TokenProfile != ProfileRFC9068 && c.TokenProfile != ProfileHydra {
		return ErrInvalidConfig
	}
	keys, err := publicKeys(c.JWKS)
	if err != nil {
		return ErrInvalidConfig
	}
	next := &configuration{issuer: c.Issuer, audience: c.Audience, requiredScope: c.RequiredScope, hydra: c.TokenProfile == ProfileHydra, maxLifetime: int64(c.MaxTokenLifetime / time.Second), keys: keys, bindings: make(map[subjectClient]binding)}
	for _, b := range c.Bindings {
		p := r.Principal{Identity: r.Identity{Tenant: b.Tenant, Issuer: c.Issuer, Subject: b.Subject}, Integrations: slices.Clone(b.Integrations), Roles: slices.Clone(b.Roles)}
		if b.Roles != nil && !r.ValidRoles(b.Roles) {
			return ErrInvalidConfig
		}
		if b.Email != "" && !validEmail(b.Email) {
			return ErrInvalidConfig
		}
		if b.Subject == r.TeamSubject {
			return ErrInvalidConfig // S12-C: the shared design space's subject is no person's
		}
		id := subjectClient{b.Subject, b.ClientID}
		if _, exists := next.bindings[id]; exists {
			return ErrInvalidConfig
		}
		if !text(b.Subject, 256) || !text(b.ClientID, 256) || !text(b.Tenant, 256) || !p.Identity.Valid() || len(b.Integrations) == 0 || len(b.Integrations) > 32 {
			return ErrInvalidConfig
		}
		seen := make(map[string]bool)
		for _, product := range b.Integrations {
			if !text(product, 128) || product == "*" || seen[product] {
				return ErrInvalidConfig
			}
			seen[product] = true
		}
		companies := make(map[string][]string, len(b.Companies))
		for product, list := range b.Companies {
			if !seen[product] || !validCompanies(list) {
				return ErrInvalidConfig
			}
			companies[product] = slices.Clone(list)
		}
		next.bindings[id] = binding{principal: p, email: b.Email, companies: companies}
	}
	v.current.Store(next)
	return nil
}

// validCompanies: 1..MaxCompanies distinct ids of one line, or EveryCompany alone.
func validCompanies(list []string) bool {
	if len(list) == 0 || len(list) > MaxCompanies || len(list) > 1 && slices.Contains(list, EveryCompany) {
		return false
	}
	seen := make(map[string]bool, len(list))
	for _, c := range list {
		if !text(c, MaxCompanyBytes) || seen[c] {
			return false
		}
		seen[c] = true
	}
	return true
}

// Companies answers what the bindings in force let an identity read of a product whose rows the platform reads itself (S31-A): a list of
// company ids, sorted, or EveryCompany alone. As Bound, it is of the identity whatever its client: when several bindings give it the
// product, it reads only what all of them let it. false when no binding gives the identity the product, when one that does names no
// companies of it, and when they share none.
func (v *Verifier) Companies(i r.Identity, product string) ([]string, bool) {
	if v == nil {
		return nil, false
	}
	c := v.current.Load()
	if c == nil || i.Issuer != c.issuer || !i.Valid() {
		return nil, false
	}
	out := []string{EveryCompany}
	found := false
	for _, b := range c.bindings {
		if b.principal.Identity != i || !slices.Contains(b.principal.Integrations, product) {
			continue
		}
		list := b.companies[product]
		if len(list) == 0 {
			return nil, false
		}
		found = true
		switch {
		case slices.Contains(list, EveryCompany):
		case slices.Contains(out, EveryCompany):
			out = slices.Clone(list)
		default:
			out = slices.DeleteFunc(out, func(x string) bool { return !slices.Contains(list, x) })
		}
	}
	if !found || len(out) == 0 {
		return nil, false
	}
	slices.Sort(out)
	return out, true
}

// validEmail is one address as a binding may name it: an RFC 5322 addr-spec as net/mail reads it, written bare (no display name, angle
// brackets or comment), of printable ASCII (SMTP without SMTPUTF8 carries nothing else), at most MaxEmailBytes. delivery/email.ValidAddress
// is the same rule for the addresses the mailer is configured with.
func validEmail(s string) bool {
	if s == "" || len(s) > MaxEmailBytes {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	a, err := mail.ParseAddress(s)
	return err == nil && a.Name == "" && a.Address == s
}

// Authenticate implements transport/httpapi.Authenticate without importing the
// transport. Only one Authorization Bearer header is read. Returned identities
// are copied; neither claims nor forwarded headers can expand their bindings.
func (v *Verifier) Authenticate(req *http.Request) (r.Principal, error) {
	if v == nil || req == nil || req.Context().Err() != nil {
		return r.Principal{}, r.ErrDenied
	}
	// One snapshot for the whole authentication (S04-H): a Replace that lands after this load does not change the keys, the audience or the
	// bindings this request is judged by, and one that landed before it does. That is the documented semantics of a rotation.
	c := v.current.Load()
	if c == nil {
		return r.Principal{}, r.ErrDenied
	}
	return c.authenticate(req)
}

// Bound answers the principal an identity is bound as in the configuration in force (S16-A): what a scheduled run of the identity acts as,
// with no token. An identity is the binding's tenant and subject under this issuer, whatever its client; when several bindings (one per client)
// name it, it holds only what all of them grant, the products they share and the roles they share, so that a run never holds more than any
// one of the person's own sessions would. false when no binding names it, or when the bindings share no product.
func (v *Verifier) Bound(i r.Identity) (r.Principal, bool) {
	if v == nil {
		return r.Principal{}, false
	}
	c := v.current.Load()
	if c == nil || i.Issuer != c.issuer || !i.Valid() {
		return r.Principal{}, false
	}
	var out r.Principal
	found := false
	for _, b := range c.bindings {
		p := b.principal
		if p.Identity != i {
			continue
		}
		if !found {
			out, found = r.Principal{Identity: i, Integrations: slices.Clone(p.Integrations), Roles: p.EffectiveRoles()}, true
			continue
		}
		out.Integrations = slices.DeleteFunc(out.Integrations, func(x string) bool { return !slices.Contains(p.Integrations, x) })
		out.Roles = slices.DeleteFunc(out.Roles, func(x string) bool { return !p.Has(x) })
	}
	if !found || len(out.Integrations) == 0 {
		return r.Principal{}, false
	}
	slices.Sort(out.Integrations)
	if out.Roles == nil {
		out.Roles = []string{}
	}
	return out, true
}

// Emails lists the addresses the bindings in force name for an identity (S16-B): where the end of the identity's scheduled runs is mailed.
// As Bound, it is of the identity whatever its client and of this issuer alone; the addresses are distinct and sorted, at most MaxEmails (the
// first in that order), none when no binding of the identity names one. It does not ask whether the bindings still share a product: a run
// refused for that reason is still the person's to hear of.
func (v *Verifier) Emails(i r.Identity) []string {
	if v == nil {
		return nil
	}
	c := v.current.Load()
	if c == nil || i.Issuer != c.issuer || !i.Valid() {
		return nil
	}
	var out []string
	for _, b := range c.bindings {
		if b.principal.Identity == i && b.email != "" && !slices.Contains(out, b.email) {
			out = append(out, b.email)
		}
	}
	slices.Sort(out)
	if len(out) > MaxEmails {
		out = out[:MaxEmails]
	}
	return out
}

// KeyIDs lists the kids of the issuer keys in force, sorted: nothing of the keys themselves, no modulus and no exponent. It is what an
// operator checks after a rotation, and what the server may log at start. The zero Verifier, which denies everything, trusts none.
func (v *Verifier) KeyIDs() []string {
	if v == nil {
		return nil
	}
	c := v.current.Load()
	if c == nil {
		return nil
	}
	ids := make([]string, 0, len(c.keys))
	for id := range c.keys {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// authenticate judges a request by this configuration alone.
func (c *configuration) authenticate(req *http.Request) (r.Principal, error) {
	denied := func() (r.Principal, error) { return r.Principal{}, r.ErrDenied }
	if len(req.Header.Values("Authorization")) != 1 {
		return denied()
	}
	header := req.Header.Get("Authorization")
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || len(token) == 0 || len(token) > maxTokenBytes {
		return denied()
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return denied()
	}
	head, err := segment(parts[0], 2048)
	if err != nil {
		return denied()
	}
	h, err := object(head, 3)
	if err != nil || len(h) != 3 || stringValue(h["alg"]) != "RS256" {
		return denied()
	}
	if !c.accessType(stringValue(h["typ"])) {
		return denied()
	}
	public := c.keys[stringValue(h["kid"])]
	if public == nil {
		return denied()
	}
	sig, err := segment(parts[2], 512)
	if err != nil {
		return denied()
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(public, crypto.SHA256, digest[:], sig) != nil {
		return denied()
	}
	payload, err := segment(parts[1], 24<<10)
	if err != nil {
		return denied()
	}
	claims, err := object(payload, 64)
	if err != nil {
		return denied()
	}
	if _, exists := claims["act"]; exists {
		return denied()
	}
	if _, exists := claims["cnf"]; exists {
		return denied()
	}
	if c.hydra && idToken(claims) {
		return denied()
	}
	if stringValue(claims["iss"]) != c.issuer || !audience(claims["aud"], c.audience) || !text(stringValue(claims["jti"]), 512) {
		return denied()
	}
	exp, err := date(claims["exp"])
	if err != nil {
		return denied()
	}
	iat, err := date(claims["iat"])
	now := time.Now().Unix()
	if err != nil || iat == 0 || exp <= now || iat > now || exp <= iat || exp-iat > c.maxLifetime {
		return denied()
	}
	if raw, exists := claims["nbf"]; exists {
		nbf, err := date(raw)
		if err != nil || nbf > now || nbf >= exp {
			return denied()
		}
	}
	b, exists := c.bindings[subjectClient{stringValue(claims["sub"]), stringValue(claims["client_id"])}]
	if !exists {
		return denied()
	}
	valid, allowed := c.scope(claims)
	if !valid {
		return denied()
	}
	if !allowed {
		return r.Principal{}, ErrInsufficientScope
	}
	p := b.principal
	p.Integrations = slices.Clone(p.Integrations)
	return p, nil
}

func text(s string, max int) bool {
	if s == "" || len(s) > max || !utf8.ValidString(s) || strings.TrimSpace(s) != s {
		return false
	}
	for _, ch := range s {
		if unicode.IsControl(ch) || ch == utf8.RuneError {
			return false
		}
	}
	return true
}

func segment(encoded string, max int) ([]byte, error) {
	if encoded == "" || len(encoded) > base64.RawURLEncoding.EncodedLen(max) {
		return nil, r.ErrDenied
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(b) > max || base64.RawURLEncoding.EncodeToString(b) != encoded {
		return nil, r.ErrDenied
	}
	return b, nil
}

// object rejects duplicate decoded member names, nonobjects and extra JSON roots.
// Nested extension claims are bounded by input size and never authorize access.
func object(data []byte, maxMembers int) (map[string]json.RawMessage, error) {
	if !utf8.Valid(data) {
		return nil, r.ErrDenied
	}
	d := json.NewDecoder(bytes.NewReader(data))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return nil, r.ErrDenied
	}
	out := make(map[string]json.RawMessage)
	for d.More() {
		t, err := d.Token()
		name, ok := t.(string)
		if err != nil || !ok || len(out) >= maxMembers {
			return nil, r.ErrDenied
		}
		if _, exists := out[name]; exists {
			return nil, r.ErrDenied
		}
		var raw json.RawMessage
		if d.Decode(&raw) != nil {
			return nil, r.ErrDenied
		}
		out[name] = raw
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return nil, r.ErrDenied
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return nil, r.ErrDenied
	}
	return out, nil
}

func stringValue(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

func date(raw json.RawMessage) (int64, error) {
	var n int64
	if len(raw) == 0 || raw[0] < '0' || raw[0] > '9' || json.Unmarshal(raw, &n) != nil || n < 0 {
		return 0, r.ErrDenied
	}
	return n, nil
}

func audience(raw json.RawMessage, want string) bool {
	if len(raw) == 0 {
		return false
	}
	if raw[0] == '"' {
		return stringValue(raw) == want
	}
	var values []string
	if json.Unmarshal(raw, &values) != nil || len(values) == 0 || len(values) > 16 {
		return false
	}
	seen := make(map[string]bool)
	for _, a := range values {
		if !text(a, 512) || seen[a] {
			return false
		}
		seen[a] = true
	}
	return seen[want]
}

func scopeToken(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for _, b := range []byte(s) {
		if b < 0x21 || b > 0x7e || b == '"' || b == '\\' {
			return false
		}
	}
	return true
}

// accessType: the token's type is the one the profile's issuer gives its access tokens, and no other.
func (c *configuration) accessType(typ string) bool {
	if c.hydra {
		return strings.EqualFold(typ, "JWT")
	}
	return strings.EqualFold(typ, "at+jwt") || strings.EqualFold(typ, "application/at+jwt")
}

// idToken: the claims OpenID Connect gives an ID token and nobody gives an access token. A null counts: the name is what tells them apart.
func idToken(claims map[string]json.RawMessage) bool {
	for _, name := range []string{"nonce", "at_hash", "c_hash"} {
		if _, exists := claims[name]; exists {
			return true
		}
	}
	return false
}

// scope reads the scope where the profile puts it. Hydra writes a list, scp, or the standard's text, scope, or both, as it is configured: with both,
// each has to hold what is required.
func (c *configuration) scope(claims map[string]json.RawMessage) (valid, allowed bool) {
	text, written := claims["scope"]
	if !c.hydra {
		return scope(text, c.requiredScope)
	}
	list, listed := claims["scp"]
	if !listed {
		return scope(text, c.requiredScope)
	}
	valid, allowed = scopeList(list, c.requiredScope)
	if written && valid {
		v, a := scope(text, c.requiredScope)
		valid, allowed = v, a && allowed
	}
	return valid, allowed
}

// scopeList is scope for a list of distinct scope tokens, under the same bounds.
func scopeList(raw json.RawMessage, want string) (valid, allowed bool) {
	var values []*string
	if string(raw) == "null" || json.Unmarshal(raw, &values) != nil || len(values) > 64 {
		return false, false
	}
	seen := make(map[string]bool)
	for _, v := range values {
		if v == nil || !scopeToken(*v) || seen[*v] {
			return false, false
		}
		seen[*v] = true
	}
	return true, seen[want]
}

func scope(raw json.RawMessage, want string) (valid, allowed bool) {
	if len(raw) == 0 {
		return true, false
	}
	var s string
	if string(raw) == "null" || json.Unmarshal(raw, &s) != nil || len(s) > 4096 {
		return false, false
	}
	if s == "" {
		return true, false
	}
	values := strings.Split(s, " ")
	if len(values) > 64 {
		return false, false
	}
	seen := make(map[string]bool)
	for _, v := range values {
		if !scopeToken(v) || seen[v] {
			return false, false
		}
		seen[v] = true
	}
	return true, seen[want]
}

func publicKeys(data []byte) (map[string]*rsa.PublicKey, error) {
	if len(data) == 0 || len(data) > 64<<10 {
		return nil, r.ErrDenied
	}
	root, err := object(data, 1)
	if err != nil {
		return nil, err
	}
	var entries []json.RawMessage
	if json.Unmarshal(root["keys"], &entries) != nil || len(entries) == 0 || len(entries) > 16 {
		return nil, r.ErrDenied
	}
	keys := make(map[string]*rsa.PublicKey)
	for _, entry := range entries {
		j, err := object(entry, 16)
		if err != nil {
			return nil, err
		}
		for field := range j {
			switch field {
			case "kty", "kid", "n", "e", "use", "alg", "key_ops", "x5c", "x5t", "x5t#S256":
			default:
				return nil, r.ErrDenied
			}
		}
		id := stringValue(j["kid"])
		if stringValue(j["kty"]) != "RSA" || !text(id, 128) || keys[id] != nil {
			return nil, r.ErrDenied
		}
		for name, want := range map[string]string{"use": "sig", "alg": "RS256"} {
			if raw, exists := j[name]; exists && stringValue(raw) != want {
				return nil, r.ErrDenied
			}
		}
		if raw, exists := j["key_ops"]; exists {
			var ops []string
			if json.Unmarshal(raw, &ops) != nil || len(ops) != 1 || ops[0] != "verify" {
				return nil, r.ErrDenied
			}
		}
		n, err := segment(stringValue(j["n"]), 512)
		if err != nil || len(n) == 0 || n[0] == 0 {
			return nil, r.ErrDenied
		}
		e, err := segment(stringValue(j["e"]), 3)
		if err != nil || !bytes.Equal(e, []byte{1, 0, 1}) {
			return nil, r.ErrDenied
		}
		modulus := new(big.Int).SetBytes(n)
		if modulus.BitLen() < 2048 || modulus.BitLen() > 4096 || modulus.Bit(0) != 1 {
			return nil, r.ErrDenied
		}
		keys[id] = &rsa.PublicKey{N: modulus, E: 65537}
	}
	return keys, nil
}
