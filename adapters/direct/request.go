package direct

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	r "idp.local/reporting/reporting"
)

// APIEngine is the engine of a connection that asks an API over HTTP (S31-E): the operator's requests take the place of a database's
// relations.
const APIEngine = "api"

// Request is one request of an API as the operator configured it: where it goes, what it says, and where in the JSON answer the rows and
// their columns are. The platform sends it as it stands; a query adds the business date and the companies, in the parameters named here, so
// that the API answers less. What is shown is decided by the platform on what came back.
type Request struct {
	Comment string `json:"comment"`
	// Method is GET, the default, or POST for an API that reads by POST.
	Method string `json:"method"`
	// Path is under the connection's base_url and may have a fixed query string.
	Path string `json:"path"`
	// Body is the fixed JSON object of a POST, without a null; the parameters are added to it.
	Body map[string]json.RawMessage `json:"body"`
	// AsOf narrows by the business date, Companies by whose the rows are.
	AsOf      *DateParameter    `json:"as_of"`
	Companies *CompanyParameter `json:"companies"`
	// Rows is where the list of rows is in the answer: names joined by dots, empty when the answer is the list.
	Rows string `json:"rows"`
	// Whole says how the platform knows that an answer holds all of its rows.
	Whole Whole `json:"whole"`
	// Columns are what a dataset may be made of.
	Columns []RequestColumn `json:"columns"`
}

// DateParameter is how a request takes the business date. A dataset over such a request has its business date in Column.
type DateParameter struct {
	Column string `json:"column"`
	// Date is the parameter of one day, YYYY-MM-DD, for a column of dates. Match says whether the API answers the rows `on` the day or `up_to` it.
	Date  string `json:"date"`
	Match string `json:"match"`
	// From and To are the parameters of the first instant wanted and of the first one no longer wanted, for a column of times.
	From string `json:"from"`
	To   string `json:"to"`
}

// CompanyParameter is how a request takes the companies: Parameter once for each of them, or once with all joined by Join; in a body a list.
// It is not sent for a person who reads everything, and the API must then answer the rows of every company.
type CompanyParameter struct {
	Column    string `json:"column"`
	Parameter string `json:"parameter"`
	Join      string `json:"join"`
}

// Whole is exactly one of: where the answer says how many rows there are; where it says whether, or where, there are more; the operator's word
// that it never leaves any out.
type Whole struct {
	Count  string `json:"count"`
	More   string `json:"more"`
	Always bool   `json:"always"`
}

// RequestColumn is a value of a row. Type is string, integer, decimal, boolean, date (YYYY-MM-DD), instant (RFC 3339 with its offset),
// epoch_seconds, epoch_milliseconds, or time (without an offset).
type RequestColumn struct {
	Name     string `json:"name"`
	Path     string `json:"path"` // names joined by dots; the name when empty
	Type     string `json:"type"`
	Comment  string `json:"comment"`
	Nullable bool   `json:"nullable"` // the value may be null or missing
}

// The types of a request's columns that are not a family's name.
const (
	EpochSeconds      = "epoch_seconds"
	EpochMilliseconds = "epoch_milliseconds"
)

// Describe is the column as a definition is held to it: an API has no catalogue, so that the operator's word stands for one.
func (c RequestColumn) Describe() SourceColumn {
	return SourceColumn{Name: c.Name, Type: c.Type, Family: c.Family(), Nullable: c.Nullable, Comment: c.Comment}
}

// Family is what the column holds.
func (c RequestColumn) Family() Family {
	switch f := Family(c.Type); f {
	case FamilyString, FamilyInteger, FamilyDecimal, FamilyBoolean, FamilyDate, FamilyTime, FamilyInstant:
		return f
	case EpochSeconds, EpochMilliseconds:
		return FamilyInstant
	}
	return FamilyOther
}

// Requester is a backend that sends requests of the operator's. It has no account that could be asked what it may do.
type Requester interface {
	// Suits says what of a definition the request it is over cannot answer.
	Suits(d Definition) []Problem
	// Try sends a request once, for the day, and answers how many rows came back that every declared column could be read from.
	Try(ctx context.Context, name, day string) (int, error)
}

// Requests are the names of the operator's requests, none for a source that is a database.
func (s *Source) Requests() []string {
	if _, ok := s.backend.(Requester); !ok {
		return nil
	}
	return slices.Clone(s.queries)
}

// TryRequest sends a request once for the operator who configured it.
func (s *Source) TryRequest(ctx context.Context, name, day string) (int, error) {
	b, ok := s.backend.(Requester)
	if !ok || !slices.Contains(s.queries, name) {
		return 0, ErrRelation
	}
	return b.Try(ctx, name, day)
}

// The bounds of an API connection's options.
const (
	MaxRequests       = 100
	MaxRequestBody    = 16 << 10
	MaxRequestColumns = 256
	MaxPathDepth      = 8
)

var (
	headerName    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,63}$`)
	parameterName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.\-\[\]]{0,63}$`)
	// ownHeaders are written by the platform or by HTTP itself: a key in one of them would not arrive.
	ownHeaders = []string{"Accept", "Accept-Encoding", "Connection", "Content-Length", "Content-Type", "Host", "Te", "Trailer", "Transfer-Encoding", "Upgrade", "User-Agent"}
)

// answerPath is a place in a JSON answer: 1..MaxPathDepth names joined by dots.
func answerPath(s string) bool {
	parts := strings.Split(s, ".")
	return len(s) <= 256 && len(parts) <= MaxPathDepth && !slices.ContainsFunc(parts, func(p string) bool { return !validSourceName(p) })
}

// api reads the options of an API connection.
func (o Options) api(getenv func(string) string) (Access, error) {
	refuse := func(field, rule string) (Access, error) { return Access{}, errConfig(field, rule) }
	if o.Host != "" || o.Port != 0 || o.Database != "" || o.User != "" || len(o.Schemas) > 0 || len(o.Queries) > 0 {
		return refuse("host, port, database, user, schemas, queries", "are of a database and not of an api")
	}
	base, err := url.Parse(o.BaseURL)
	if err != nil || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || !strings.HasSuffix(base.Path, "/") || base.Opaque != "" {
		return refuse("base_url", "must be an https URL that ends with a slash, without a name, a password, a query or a fragment")
	}
	ip := net.ParseIP(base.Hostname())
	if o.LoopbackPlaintext && (base.Scheme != "http" || ip == nil || !ip.IsLoopback()) {
		return refuse("loopback_plaintext", "is only for an http URL of a loopback IP address")
	}
	if !o.LoopbackPlaintext && base.Scheme != "https" {
		return refuse("base_url", "must be an https URL that ends with a slash, without a name, a password, a query or a fragment")
	}
	a := Access{BaseURL: base, Auth: o.Auth, AuthHeader: o.AuthHeader, Requests: map[string]Request{}}
	switch o.Auth {
	case "bearer", "basic", "header":
		if !envName.MatchString(o.AuthEnv) {
			return refuse("auth_env", "must be the name of the environment variable (A-Z, 0-9, _) that holds the API's key")
		}
		if a.Password = getenv(o.AuthEnv); a.Password == "" {
			return refuse("auth_env", "names an environment variable that is not set")
		}
		if strings.ContainsFunc(a.Password, func(c rune) bool { return c < ' ' || c > '~' }) {
			return refuse("auth_env", "names an environment variable whose value no header can carry")
		}
	case "none":
		if o.AuthEnv != "" {
			return refuse("auth_env", "has no meaning with auth none")
		}
	default:
		return refuse("auth", "must be bearer, basic, header or none")
	}
	if (o.Auth == "header") != (o.AuthHeader != "") || o.AuthHeader != "" && (!headerName.MatchString(o.AuthHeader) || slices.Contains(ownHeaders, http.CanonicalHeaderKey(o.AuthHeader))) {
		return refuse("auth_header", "must be the name of the key's header with auth header, and empty without")
	}
	if a.TLS, err = o.tls(base.Hostname()); err != nil {
		return Access{}, err
	}
	if len(o.Requests) == 0 || len(o.Requests) > MaxRequests {
		return refuse("requests", "must be 1..100 requests by name")
	}
	for name, text := range o.Requests {
		if !ValidID(name) {
			return refuse("requests", "must be named by letters, digits, dots, underscores or hyphens")
		}
		// Each is decoded by itself: DecodeStrict does not look for unknown fields inside a map, and a misspelt as_of must not pass for none.
		var q Request
		if r.DecodeStrict(bytes.NewReader(text), &q) != nil {
			return refuse("requests: "+name, "must be one object of the documented fields")
		}
		if field, rule := q.check(base); field != "" {
			return refuse("requests: "+name+": "+field, rule)
		}
		a.Requests[name] = q
	}
	if c := o.Companies; c != nil {
		if q, ok := a.Requests[c.Relation.Query]; ok {
			d, columns := c.definition(), []SourceColumn{}
			d.Scope = c.ID
			for _, x := range q.Columns {
				columns = append(columns, x.Describe())
			}
			if q.AsOf != nil || len(FitTypes(d, columns)) > 0 {
				return refuse("companies", "must be over a request that has both columns, an id of texts or integers, and takes no business date")
			}
		}
	}
	err = o.bounds(&a)
	return a, err
}

// check answers the field of a request that is wrong and its rule.
func (q *Request) check(base *url.URL) (field, rule string) {
	if q.Method == "" {
		q.Method = "GET"
	}
	if q.Method != "GET" && q.Method != "POST" {
		return "method", "must be GET or POST"
	}
	ref, err := url.Parse(q.Path)
	if err != nil || ref.IsAbs() || ref.Host != "" || ref.User != nil || ref.Fragment != "" || strings.HasPrefix(q.Path, "/") || strings.ContainsAny(q.Path, "\\\r\n") || slices.Contains(strings.Split(ref.Path, "/"), "..") {
		return "path", "must be a path under base_url, without a slash before it"
	}
	if to := base.ResolveReference(ref); to.Host != base.Host || to.Scheme != base.Scheme || !strings.HasPrefix(to.Path, base.Path) {
		return "path", "must be a path under base_url, without a slash before it"
	}
	if q.Method == "GET" && q.Body != nil {
		return "body", "is only for POST"
	}
	if b, err := json.Marshal(q.Body); err != nil || len(b) > MaxRequestBody {
		return "body", "must be a JSON object of at most 16 KiB"
	}
	if q.Rows != "" && !answerPath(q.Rows) {
		return "rows", "must be names joined by dots, or empty when the answer is the list"
	}
	said := 0
	for _, x := range []bool{q.Whole.Count != "", q.Whole.More != "", q.Whole.Always} {
		if x {
			said++
		}
	}
	if said != 1 || q.Whole.Count != "" && !answerPath(q.Whole.Count) || q.Whole.More != "" && !answerPath(q.Whole.More) {
		return "whole", "must be one of count, more (names joined by dots) and always: how an answer says that no row is left out"
	}
	if q.Rows == "" && !q.Whole.Always {
		return "whole", "can only be always when the answer is the list itself"
	}
	if len(q.Columns) == 0 || len(q.Columns) > MaxRequestColumns {
		return "columns", "must be 1..256 columns"
	}
	families := map[string]Family{}
	for i := range q.Columns {
		c := &q.Columns[i]
		if c.Path == "" {
			c.Path = c.Name
		}
		if !validSourceName(c.Name) || families[c.Name] != "" || !answerPath(c.Path) {
			return "columns", "must each have a name of its own and a path of names joined by dots"
		}
		if families[c.Name] = c.Family(); families[c.Name] == FamilyOther {
			return "columns", "must be of the types string, integer, decimal, boolean, date, instant, epoch_seconds, epoch_milliseconds or time"
		}
	}
	used := map[string]bool{}
	for name := range ref.Query() {
		used[name] = true
	}
	if q.Method == "POST" {
		used = map[string]bool{}
		for name := range q.Body {
			used[name] = true
		}
	}
	parameter := func(name string) bool {
		ok := parameterName.MatchString(name) && !used[name]
		used[name] = true
		return ok
	}
	if a := q.AsOf; a != nil {
		switch families[a.Column] {
		case FamilyDate:
			if a.From != "" || a.To != "" || !parameter(a.Date) || a.Match != MatchOn && a.Match != MatchUpTo {
				return "as_of", "must have, for a column of dates, a parameter `date` of its own and match on or up_to"
			}
		case FamilyInstant, FamilyTime:
			if a.Date != "" || a.Match != "" || a.From == "" && a.To == "" || a.From != "" && !parameter(a.From) || a.To != "" && !parameter(a.To) {
				return "as_of", "must have, for a column of times, parameters `from` and `to`, or one of them, of their own"
			}
		default:
			return "as_of", "must name a column of dates or times"
		}
	}
	if c := q.Companies; c != nil {
		if f := families[c.Column]; f != FamilyString && f != FamilyInteger {
			return "companies", "must name a column of texts or integers"
		}
		if !parameter(c.Parameter) || len(c.Join) > 4 || strings.ContainsFunc(c.Join, func(x rune) bool { return x < ' ' || x > '~' }) {
			return "companies", "must have a parameter of its own, and join of at most 4 characters"
		}
	}
	return "", ""
}
