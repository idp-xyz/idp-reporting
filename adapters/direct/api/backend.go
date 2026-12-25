// Package api asks an HTTP API for a direct source (adapters/direct, S31-E): one configured request a read, to one configured address, whose
// JSON answer is the rows. What the API was asked to narrow is narrowed again here, by the evaluator every table in hand goes through
// (direct.Select), so that a parameter the API ignores or reads otherwise shows nobody a row too many.
package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"idp.local/reporting/adapters/direct"
	r "idp.local/reporting/reporting"
)

// MaxAnswerBytes is the longest answer that is read.
const MaxAnswerBytes = 8 << 20

type backend struct {
	base     *url.URL
	client   *http.Client
	tr       *http.Transport
	header   string // the name of the key's header, empty without a key
	key      string
	requests map[string]direct.Request
	timeout  time.Duration
	slots    chan struct{}
}

var (
	_ direct.Backend   = (*backend)(nil)
	_ direct.Requester = (*backend)(nil)
)

// Open makes the backend. Nothing is asked yet. No proxy of the server's environment takes part, and no redirect is followed: the key goes to
// the address of the configuration and nowhere else.
func Open(a direct.Access) (direct.Backend, error) {
	if a.BaseURL == nil {
		return nil, r.ErrInvalid
	}
	tr := &http.Transport{TLSClientConfig: a.TLS, DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext, TLSHandshakeTimeout: 5 * time.Second,
		MaxConnsPerHost: a.MaxStatements, MaxIdleConnsPerHost: a.MaxStatements, IdleConnTimeout: 90 * time.Second, MaxResponseHeaderBytes: 64 << 10}
	if a.TLS == nil {
		tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	b := &backend{base: a.BaseURL, tr: tr, requests: a.Requests, timeout: a.StatementTimeout, slots: make(chan struct{}, a.MaxStatements)}
	b.client = &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	switch a.Auth {
	case "bearer":
		b.header, b.key = "Authorization", "Bearer "+a.Password
	case "basic":
		b.header, b.key = "Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(a.Password))
	case "header":
		b.header, b.key = a.AuthHeader, a.Password
	}
	return b, nil
}

func (b *backend) Close() { b.tr.CloseIdleConnections() }

// Check asks nothing: an API has no word for what a key may do. The platform sends the operator's requests and no other.
func (b *backend) Check(ctx context.Context) error { return ctx.Err() }

// Relations lists the operator's requests.
func (b *backend) Relations(ctx context.Context) ([]direct.SourceRelation, error) {
	out := []direct.SourceRelation{}
	for name, q := range b.requests {
		one := direct.SourceRelation{Relation: direct.Relation{Query: name}, Kind: "request", Comment: q.Comment}
		if a := q.AsOf; a != nil {
			one.AsOf = &direct.RequestDate{Column: a.Column}
			if a.Match == direct.MatchOn {
				one.AsOf.Match = a.Match
			}
		}
		out = append(out, one)
	}
	slices.SortFunc(out, func(x, y direct.SourceRelation) int { return strings.Compare(x.Query, y.Query) })
	return out, ctx.Err()
}

// Describe is what the operator declared: an API has no catalogue to ask.
func (b *backend) Describe(ctx context.Context, rel direct.Relation, names []string) ([]direct.SourceColumn, error) {
	q, ok := b.requests[rel.Query]
	if !ok {
		return nil, direct.ErrRelation
	}
	var gone direct.MissingColumns
	for _, n := range names {
		if !slices.ContainsFunc(q.Columns, func(c direct.RequestColumn) bool { return c.Name == n }) {
			gone = append(gone, n)
		}
	}
	if gone != nil {
		return nil, gone
	}
	out := []direct.SourceColumn{}
	for _, c := range q.Columns {
		if names == nil || slices.Contains(names, c.Name) {
			out = append(out, c.Describe())
		}
	}
	return out, ctx.Err()
}

// Suits: a request that is narrowed by a date answers only for a dataset whose business date is that one. For any other the API would leave out
// rows that nobody would miss.
func (b *backend) Suits(d direct.Definition) []direct.Problem {
	q := b.requests[d.Relation.Query]
	switch {
	case q.AsOf == nil:
		return nil
	case d.AsOf == nil || d.AsOf.Column != q.AsOf.Column:
		return []direct.Problem{{Path: "as_of.column", Code: direct.CodeRequestDate}}
	case q.AsOf.Match == direct.MatchOn && d.AsOf.Match != direct.MatchOn:
		return []direct.Problem{{Path: "as_of.match", Code: direct.CodeRequestDate}}
	}
	return nil
}

// Read sends the request, reads what the definition needs of every row of the person's, and answers the plan over them.
func (b *backend) Read(ctx context.Context, p direct.Plan) (direct.Rows, error) {
	q, ok := b.requests[p.Definition.Relation.Query]
	if !ok {
		return direct.Rows{}, direct.ErrRelation
	}
	if problems := b.Suits(p.Definition); len(problems) > 0 {
		return direct.Rows{}, &direct.ColumnError{Problem: problems[0], Err: direct.ErrRelation}
	}
	at := time.Now()
	rows, e := b.ask(ctx, q, p)
	if e != nil {
		return direct.Rows{}, e
	}
	needed := p.Definition.Sources()
	t := direct.Table{Relation: direct.SourceRelation{Relation: p.Definition.Relation}}
	var columns []direct.RequestColumn
	for _, c := range q.Columns {
		if slices.Contains(needed, c.Name) {
			columns, t.Columns = append(columns, c), append(t.Columns, c.Describe())
		}
	}
	if len(columns) < len(needed) {
		var gone direct.MissingColumns
		for _, n := range needed {
			if !slices.ContainsFunc(columns, func(c direct.RequestColumn) bool { return c.Name == n }) {
				gone = append(gone, n)
			}
		}
		return direct.Rows{}, gone
	}
	for _, row := range rows {
		// Whose a row is comes first: another's row, however it is made, is nothing to this read.
		if p.Scopes != nil {
			i := slices.IndexFunc(columns, func(c direct.RequestColumn) bool { return c.Name == p.Definition.Scope })
			whose, code := value(columns[i], row)
			if code != "" {
				return direct.Rows{}, misfit(p.Definition, columns[i].Name, code)
			}
			if whose == nil || !slices.Contains(p.Scopes, *whose) {
				continue
			}
		}
		values := make([]*string, len(columns))
		for i, c := range columns {
			v, code := value(c, row)
			if code != "" {
				return direct.Rows{}, misfit(p.Definition, c.Name, code)
			}
			values[i] = v
		}
		t.Rows = append(t.Rows, values)
	}
	out, e := direct.Select(p, t)
	out.At = at.UTC()
	return out, e
}

// misfit is a value of an answer that is not what the request declares, by the first column of the dataset it is in.
func misfit(d direct.Definition, source, code string) error {
	for _, c := range d.Columns {
		if c.Source == source {
			return &direct.ColumnError{Problem: direct.Problem{Column: c.ID, Code: code}, Err: direct.ErrStatement}
		}
	}
	path := "scope"
	if d.AsOf != nil && d.AsOf.Column == source {
		path = "as_of.column"
	}
	return &direct.ColumnError{Problem: direct.Problem{Path: path, Code: code}, Err: direct.ErrStatement}
}

// Try implements direct.Requester: the request for one day and every company, every declared column of every row.
func (b *backend) Try(ctx context.Context, name, day string) (int, error) {
	q, ok := b.requests[name]
	if !ok {
		return 0, direct.ErrRelation
	}
	from, e := time.Parse(time.DateOnly, day)
	if e != nil {
		return 0, r.ErrInvalid
	}
	d := direct.Definition{Timezone: "UTC"}
	if q.AsOf != nil {
		d.AsOf = &direct.AsOf{Column: q.AsOf.Column, Match: direct.MatchOn, Clock: direct.ClockUTC}
	}
	rows, e := b.ask(ctx, q, direct.Plan{Definition: d, AsOf: day, From: from, To: from.AddDate(0, 0, 1)})
	if e != nil {
		return 0, e
	}
	for _, row := range rows {
		for _, c := range q.Columns {
			if _, code := value(c, row); code != "" {
				return 0, &direct.ColumnError{Problem: direct.Problem{Column: c.Name, Code: code}, Err: direct.ErrStatement}
			}
		}
	}
	return len(rows), nil
}

// ask sends the request and answers its rows, when the answer says they are all there. Nothing of the answer is in an error.
func (b *backend) ask(ctx context.Context, q direct.Request, p direct.Plan) ([]map[string]any, error) {
	limited, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	failed := func(e error) error {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case limited.Err() != nil:
			return fmt.Errorf("the api did not answer in time: %w", direct.ErrTooSlow)
		}
		return e
	}
	select {
	case b.slots <- struct{}{}:
		defer func() { <-b.slots }()
	case <-limited.Done():
		return nil, failed(nil)
	}
	req, e := b.request(limited, q, p)
	if e != nil {
		return nil, e
	}
	resp, e := b.client.Do(req)
	if e != nil {
		return nil, failed(fmt.Errorf("the api cannot be reached: %w", r.ErrUnavailable))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		kind := r.ErrUnavailable
		switch resp.StatusCode {
		case 400, 404, 405, 406, 410, 415, 422, 301, 302, 303, 307, 308:
			kind = direct.ErrRelation // the request is not one the API knows any more
		case 401, 403:
			kind = direct.ErrRefused
		case 413, 414:
			kind = direct.ErrTooLarge // more companies than the API takes at once
		}
		return nil, fmt.Errorf("the api answered %d: %w", resp.StatusCode, kind)
	}
	body, e := io.ReadAll(io.LimitReader(resp.Body, MaxAnswerBytes+1))
	if e != nil {
		return nil, failed(fmt.Errorf("the api's answer broke off: %w", r.ErrUnavailable))
	}
	if len(body) > MaxAnswerBytes {
		return nil, direct.ErrTooLarge
	}
	return rowsOf(q, body)
}

// request writes the configured request with the parameters of the plan. Nothing of a query is ever part of the path or of a name.
func (b *backend) request(ctx context.Context, q direct.Request, p direct.Plan) (*http.Request, error) {
	ref, e := url.Parse(q.Path)
	if e != nil {
		return nil, direct.ErrRelation
	}
	to := b.base.ResolveReference(ref)
	query, body := to.Query(), map[string]any{}
	for name, v := range q.Body {
		body[name] = v
	}
	set := func(name, value string) {
		if q.Method == http.MethodPost {
			body[name] = value
			return
		}
		query.Set(name, value)
	}
	if a := q.AsOf; a != nil && p.Definition.AsOf != nil {
		if a.Date != "" {
			set(a.Date, p.AsOf)
		}
		from, to := p.From.UTC().Format(time.RFC3339), p.To.UTC().Format(time.RFC3339)
		if i := slices.IndexFunc(q.Columns, func(c direct.RequestColumn) bool { return c.Name == a.Column }); q.Columns[i].Family() == direct.FamilyTime {
			// Without an offset the day is of a clock. A day more to each side is asked for, whatever the clocks do.
			zone, e := time.LoadLocation(p.Definition.Timezone)
			if e != nil {
				return nil, direct.ErrRelation
			}
			if p.Definition.AsOf.Clock == direct.ClockUTC {
				zone = time.UTC
			}
			const wall = "2006-01-02T15:04:05"
			from, to = p.From.In(zone).AddDate(0, 0, -1).Format(wall), p.To.In(zone).AddDate(0, 0, 1).Format(wall)
		}
		if a.From != "" && p.Definition.AsOf.Match == direct.MatchOn {
			set(a.From, from)
		}
		if a.To != "" {
			set(a.To, to)
		}
	}
	if c := q.Companies; c != nil && p.Scopes != nil && p.Definition.Scope == c.Column {
		switch {
		case c.Join != "":
			set(c.Parameter, strings.Join(p.Scopes, c.Join))
		case q.Method == http.MethodPost:
			body[c.Parameter] = p.Scopes
		default:
			query[c.Parameter] = p.Scopes
		}
	}
	to.RawQuery = query.Encode()
	var content io.Reader
	if q.Method == http.MethodPost {
		text, e := json.Marshal(body)
		if e != nil {
			return nil, direct.ErrRelation
		}
		content = bytes.NewReader(text)
	}
	req, e := http.NewRequestWithContext(ctx, q.Method, to.String(), content)
	if e != nil {
		return nil, direct.ErrRelation
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "idp-reporting")
	if content != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if b.header != "" {
		req.Header.Set(b.header, b.key)
	}
	return req, nil
}

// errAnswer is an answer that is not what the request's configuration says.
var errAnswer = fmt.Errorf("the api's answer is not what its request declares: %w", direct.ErrStatement)

// ErrPartial is an answer that says it does not hold all of its rows.
var ErrPartial = errors.New("the api's answer does not hold all of its rows")

// rowsOf takes the rows out of an answer, and holds it to its own word on how many there are.
func rowsOf(q direct.Request, body []byte) ([]map[string]any, error) {
	body = bytes.TrimPrefix(body, []byte("\ufeff"))
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var answer any
	if !utf8.Valid(body) || dec.Decode(&answer) != nil { // the decoder would put a mark in the place of what is no text, and say nothing
		return nil, errAnswer
	}
	if _, e := dec.Token(); !errors.Is(e, io.EOF) {
		return nil, errAnswer
	}
	found, ok := answer, true
	if q.Rows != "" {
		found, ok = at(answer, q.Rows)
	}
	list, is := found.([]any)
	if !ok || !is {
		return nil, errAnswer
	}
	rows := make([]map[string]any, len(list))
	for i, v := range list {
		row, ok := v.(map[string]any)
		if !ok {
			return nil, errAnswer
		}
		rows[i] = row
	}
	switch {
	case q.Whole.Count != "":
		v, _ := at(answer, q.Whole.Count)
		text, ok := "", false
		switch v := v.(type) {
		case json.Number:
			text, ok = direct.JSONNumber(v.String())
		case string:
			text, ok = v, true
		}
		n, e := strconv.Atoi(text)
		if !ok || e != nil {
			return nil, errAnswer
		}
		if n != len(rows) {
			return nil, partial(n > len(rows))
		}
	case q.Whole.More != "":
		v, ok := at(answer, q.Whole.More)
		if !ok {
			return nil, errAnswer
		}
		switch v := v.(type) {
		case nil:
		case bool:
			if v {
				return nil, partial(true)
			}
		case string:
			if v != "" {
				return nil, partial(true)
			}
		case json.Number:
			if n, ok := direct.JSONNumber(v.String()); !ok || strings.Trim(n, "0.") != "" {
				return nil, partial(true)
			}
		default:
			return nil, errAnswer
		}
	}
	return rows, nil
}

// partial: rows that were left out are more than a read may have; more rows than the answer counts are an answer that contradicts itself.
func partial(more bool) error {
	if more {
		return fmt.Errorf("%w: %w", ErrPartial, direct.ErrTooLarge)
	}
	return errAnswer
}

// at is the value at a place of the answer, and whether the place is there.
func at(v any, path string) (any, bool) {
	for _, name := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		if v, ok = m[name]; !ok {
			return nil, false
		}
	}
	return v, true
}

// value is a column of a row in its raw form, nil without one, or the code of what is wrong with it.
func value(c direct.RequestColumn, row map[string]any) (*string, string) {
	v, ok := at(row, c.Path)
	if !ok || v == nil {
		switch {
		case c.Nullable:
			return nil, ""
		case !ok:
			return nil, direct.CodeColumnMissing
		}
		return nil, direct.CodeValueMissing
	}
	text, good := "", false
	switch v := v.(type) {
	case string:
		switch c.Type {
		case direct.EpochSeconds, direct.EpochMilliseconds:
			text, good = epoch(c.Type, v)
		default:
			text, good = direct.Raw(c.Family(), v)
		}
	case json.Number:
		plain, ok := direct.JSONNumber(v.String())
		switch {
		case !ok:
		case c.Type == direct.EpochSeconds || c.Type == direct.EpochMilliseconds:
			text, good = epoch(c.Type, plain)
		case c.Family() == direct.FamilyString || c.Family() == direct.FamilyInteger || c.Family() == direct.FamilyDecimal:
			text, good = direct.Raw(c.Family(), plain)
		}
	case bool:
		if c.Family() == direct.FamilyBoolean {
			text, good = strconv.FormatBool(v), true
		}
	}
	if !good {
		return nil, direct.CodeValueMisfit
	}
	return &text, ""
}

// epoch is an instant counted from 1970 in whole seconds or milliseconds.
func epoch(unit, text string) (string, bool) {
	n, e := strconv.ParseInt(text, 10, 64)
	if e != nil {
		return "", false
	}
	at := time.Unix(n, 0)
	if unit == direct.EpochMilliseconds {
		at = time.UnixMilli(n)
	}
	return at.UTC().Format("2006-01-02T15:04:05.999") + "Z", true
}
