package api_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"idp.local/reporting/adapters/direct"
	"idp.local/reporting/adapters/direct/directtest"
	r "idp.local/reporting/reporting"
)

// asked is a request as the API saw it.
type asked struct {
	line, body string
	header     http.Header
}

// movesOf is a request over goods moved, and the dataset of it: whose, the day, the instant and the wall clock of the move, and how many.
func movesOf(change func(*direct.Request)) (direct.Request, direct.Definition) {
	q := direct.Request{Path: "moves", Rows: "items", Whole: direct.Whole{Always: true}, Columns: []direct.RequestColumn{{Name: "site", Type: "string", Nullable: true}, {Name: "id", Type: "string"},
		{Name: "day", Type: "date", Nullable: true}, {Name: "at", Type: "instant", Nullable: true}, {Name: "wall", Type: "time", Nullable: true}, {Name: "n", Type: "integer"}, {Name: "amount", Type: "decimal", Nullable: true}}}
	if change != nil {
		change(&q)
	}
	return q, direct.Definition{ID: "moves", Name: "moves", Relation: direct.Relation{Query: "moves"}, Timezone: "Asia/Shanghai", Scope: "site", Columns: []direct.Column{
		{ID: "id", Label: "id", Role: "dimension", Type: "string", Source: "id"},
		{ID: "n", Label: "n", Role: "metric", Type: "integer", Source: "n", Aggregation: "sum"},
		{ID: "amount", Label: "amount", Role: "metric", Type: "decimal", Scale: 2, Source: "amount", Nullable: true, Aggregation: "sum"},
	}}
}

// answering is a world whose API answers every request with the handler, and what it was asked.
func answering(t *testing.T, q direct.Request, h http.HandlerFunc) (*directtest.World, func() []asked) {
	t.Helper()
	var mu sync.Mutex
	var seen []asked
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		mu.Lock()
		seen = append(seen, asked{req.Method + " " + req.URL.RequestURI(), string(b), req.Header.Clone()})
		mu.Unlock()
		h(w, req)
	}))
	t.Cleanup(srv.Close)
	w := (&directtest.World{T: t, Schema: "none", Password: testKey, Engines: engines, Requests: map[string]direct.Request{"moves": q},
		Connect: direct.Options{Engine: direct.APIEngine, BaseURL: srv.URL + "/erp/v2/", Auth: "bearer"}}).Prepare()
	w.Rights["two"] = direct.Rights{Companies: []string{"1000", "1100"}}
	return w, func() []asked { mu.Lock(); defer mu.Unlock(); return slices.Clone(seen) }
}

func says(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }
}

// What the API is asked is the operator's request and, in the parameters the operator named, the day and the companies: nothing else of a query.
func TestWhatAnAPIIsAsked(t *testing.T) {
	company := &direct.CompanyParameter{Column: "site", Parameter: "site"}
	day := direct.AsOf{Column: "day", Match: "on"}
	for name, c := range map[string]struct {
		change    func(*direct.Request)
		as        *direct.AsOf
		companies []string
		line      string
		body      string
	}{
		"as it stands": {func(q *direct.Request) { q.Path = "moves/list?status=posted&size=5000" }, nil, []string{"1000"}, "GET /erp/v2/moves/list?size=5000&status=posted", ""},
		"a day and two companies": {func(q *direct.Request) {
			q.Path, q.AsOf, q.Companies = "moves?size=5000", &direct.DateParameter{Column: "day", Date: "bizDate", Match: "on"}, company
		}, &day, []string{"1000", "1100"}, "GET /erp/v2/moves?bizDate=2026-12-24&site=1000&site=1100&size=5000", ""},
		"the companies joined": {func(q *direct.Request) {
			q.Companies = &direct.CompanyParameter{Column: "site", Parameter: "sites", Join: ","}
		}, nil, []string{"1000", "1100"}, "GET /erp/v2/moves?sites=1000%2C1100", ""},
		"everything": {func(q *direct.Request) { q.Companies = company }, nil, []string{"*"}, "GET /erp/v2/moves", ""},
		// Who reads everything is asked for without the parameter, and not with an empty one, which an API may take for nobody.
		"everything, joined": {func(q *direct.Request) {
			q.Companies = &direct.CompanyParameter{Column: "site", Parameter: "sites", Join: ","}
		}, nil, []string{"*"}, "GET /erp/v2/moves", ""},
		"everything, in a body": {func(q *direct.Request) { q.Method, q.Companies = "POST", company }, nil, []string{"*"}, "POST /erp/v2/moves", `{}`},
		// The day in Shanghai begins at 16:00 UTC of the day before.
		"instants": {func(q *direct.Request) { q.AsOf = &direct.DateParameter{Column: "at", From: "from", To: "to"} }, &direct.AsOf{Column: "at", Match: "on"}, []string{"1000"},
			"GET /erp/v2/moves?from=2026-12-23T16%3A00%3A00Z&to=2026-12-24T16%3A00%3A00Z", ""},
		"instants up to": {func(q *direct.Request) { q.AsOf = &direct.DateParameter{Column: "at", From: "from", To: "to"} }, &direct.AsOf{Column: "at", Match: "up_to"}, []string{"1000"},
			"GET /erp/v2/moves?to=2026-12-24T16%3A00%3A00Z", ""},
		// A wall clock: a day more on each side, whatever the clocks do.
		"wall times": {func(q *direct.Request) { q.AsOf = &direct.DateParameter{Column: "wall", From: "from", To: "to"} }, &direct.AsOf{Column: "wall", Match: "on", Clock: "local"}, []string{"1000"},
			"GET /erp/v2/moves?from=2026-12-23T00%3A00%3A00&to=2026-12-26T00%3A00%3A00", ""},
		"wall times of UTC": {func(q *direct.Request) { q.AsOf = &direct.DateParameter{Column: "wall", To: "to"} }, &direct.AsOf{Column: "wall", Match: "on", Clock: "utc"}, []string{"1000"},
			"GET /erp/v2/moves?to=2026-12-25T16%3A00%3A00", ""},
		"a body": {func(q *direct.Request) {
			q.Method, q.Path, q.AsOf, q.Companies = "POST", "moves/search?v=2", &direct.DateParameter{Column: "day", Date: "day", Match: "on"}, company
			q.Body = map[string]json.RawMessage{"kinds": json.RawMessage(`["in","out"]`), "after": json.RawMessage(`9007199254740993`)}
		}, &day, []string{"1000"}, "POST /erp/v2/moves/search?v=2", `{"after":9007199254740993,"day":"2026-12-24","kinds":["in","out"],"site":["1000"]}`},
		"a body, joined": {func(q *direct.Request) {
			q.Method, q.Companies = "POST", &direct.CompanyParameter{Column: "site", Parameter: "site", Join: "|"}
		}, nil, []string{"1000", "1100"}, "POST /erp/v2/moves", `{"site":"1000|1100"}`},
		"an empty body": {func(q *direct.Request) { q.Method = "POST" }, nil, []string{"1000"}, "POST /erp/v2/moves", `{}`},
	} {
		t.Run(name, func(t *testing.T) {
			q, d := movesOf(c.change)
			d.AsOf = c.as
			// A filter of the reader's is the platform's business and is not sent.
			d.Filters = []r.FilterSpec{{Field: "id", Operators: []string{"eq"}}}
			w, seen := answering(t, q, says(`{"items":[]}`))
			s, subject := w.Source(d), "two"
			if c.companies[0] == "*" {
				subject = "all"
			}
			spec := directtest.Query(d, c.companies...)
			spec.Filters = []r.Filter{{Field: "id", Operator: "eq", Value: "SECRET"}}
			if _, e := directtest.Ask(s, subject, d, spec); e != nil {
				t.Fatal(e, w.Fails)
			}
			got := seen()
			if len(got) != 1 || got[0].line != c.line || got[0].body != c.body {
				t.Fatalf("asked %+v\nwant  %s %s", got, c.line, c.body)
			}
			if h := got[0].header; h.Get("Accept") != "application/json" || h.Get("Authorization") != "Bearer "+testKey || (h.Get("Content-Type") == "application/json") != (c.body != "") {
				t.Errorf("headers %v", h)
			}
		})
	}
}

// The key is sent in the one way the operator named, and where the address says and nowhere else: a redirect is not followed.
func TestTheKeyGoesToTheAPIAndNowhereElse(t *testing.T) {
	q, d := movesOf(nil)
	for name, c := range map[string]struct {
		change       func(*direct.Options)
		header, want string
	}{
		"bearer":      {func(o *direct.Options) {}, "Authorization", "Bearer " + testKey},
		"basic":       {func(o *direct.Options) { o.Auth = "basic" }, "Authorization", "Basic QVBJLUtFWS1acTctbmV2ZXItc2hvd24="},
		"in a header": {func(o *direct.Options) { o.Auth, o.AuthHeader = "header", "X-Api-Key" }, "X-Api-Key", testKey},
		"none":        {func(o *direct.Options) { o.Auth, o.AuthEnv = "none", "" }, "Authorization", ""},
	} {
		w, seen := answering(t, q, says(`{"items":[]}`))
		w.Configure = c.change
		if _, e := directtest.Ask(w.Source(d), "two", d, directtest.Query(d, "1000")); e != nil {
			t.Fatal(name, e)
		}
		got := seen()[0]
		if got.header.Get(c.header) != c.want {
			t.Errorf("%s: %q", name, got.header.Get(c.header))
		}
		n := 0
		for _, values := range got.header {
			n += strings.Count(strings.Join(values, " "), testKey)
		}
		if strings.Contains(got.line+got.body, testKey) || n > 1 {
			t.Errorf("%s: the key is elsewhere too: %+v", name, got)
		}
	}
	var reached atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { reached.Add(1); _, _ = io.WriteString(w, `{"items":[]}`) }))
	defer other.Close()
	for _, status := range []int{301, 302, 303, 307, 308} {
		w, _ := answering(t, q, func(w http.ResponseWriter, req *http.Request) { http.Redirect(w, req, other.URL, status) })
		if _, e := directtest.Ask(w.Source(d), "two", d, directtest.Query(d, "1000")); !errors.Is(e, r.ErrIntegrity) || w.Fails[0].Code != direct.CodeRelationMissing {
			t.Errorf("%d: %v %+v", status, e, w.Fails)
		}
	}
	if reached.Load() != 0 {
		t.Error("a redirect was followed")
	}
}

const good = `{"site":"1000","id":"a","day":"2026-12-24","at":"2026-12-24T08:00:00+08:00","wall":"2026-12-24T08:00:00","n":3,"amount":"1.50"}`

// An answer is the rows its request declares, all of them, or the read fails: with a code for the operator, and nothing of the answer anywhere.
func TestAnAnswerIsAllThatWasDeclaredOrNothing(t *testing.T) {
	counted := func(q *direct.Request) { q.Whole = direct.Whole{Count: "page.total"} }
	more := func(q *direct.Request) { q.Whole = direct.Whole{More: "next"} }
	bare := func(q *direct.Request) { q.Rows = "" }
	row := func(change string) string {
		m := map[string]json.RawMessage{}
		if e := errors.Join(json.Unmarshal([]byte(good), &m), json.Unmarshal([]byte(change), &m)); e != nil {
			t.Fatal(e)
		}
		for k, v := range m {
			if string(v) == `"(gone)"` {
				delete(m, k)
			}
		}
		b, _ := json.Marshal(m)
		return `{"items":[` + good + `,` + string(b) + `]}`
	}
	fine := map[string]struct {
		change func(*direct.Request)
		body   string
		rows   int
	}{
		"one row":                      {nil, `{"items":[` + good + `]}`, 1},
		"no row":                       {nil, `{"items":[]}`, 0},
		"a list":                       {bare, `[` + good + `]`, 1},
		"a mark before it":             {nil, "\ufeff" + `{"items":[]}` + "\n", 0},
		"as many as it counts":         {counted, `{"items":[` + good + `],"page":{"total":1}}`, 1},
		"a count in a text":            {counted, `{"items":[` + good + `],"page":{"total":"1"}}`, 1},
		"a count of a float":           {counted, `{"items":[` + good + `],"page":{"total":1e0}}`, 1},
		"no more":                      {more, `{"items":[` + good + `],"next":false}`, 1},
		"nothing after":                {more, `{"items":[` + good + `],"next":null}`, 1},
		"an empty link":                {more, `{"items":[` + good + `],"next":""}`, 1},
		"zero more":                    {more, `{"items":[` + good + `],"next":0}`, 1},
		"a value nobody asked for":     {nil, row(`{"zzz":{"deep":[1,2]}}`), 2},
		"no amount":                    {nil, row(`{"amount":null}`), 2},
		"no amount and no name for it": {nil, row(`{"amount":"(gone)"}`), 2},
		"an amount with an exponent":   {nil, row(`{"amount":25e-1}`), 2},
		// Another company's row is nothing to this read, however broken.
		"another's row that is broken": {nil, row(`{"site":"1200","n":"many","amount":[]}`), 1},
		"a row of nobody":              {nil, row(`{"site":null,"n":"many"}`), 1},
	}
	for name, c := range fine {
		q, d := movesOf(c.change)
		w, _ := answering(t, q, says(c.body))
		got, e := directtest.Ask(w.Source(d), "two", d, directtest.Query(d, "1000"))
		if e != nil || len(got.Rows) != c.rows {
			t.Errorf("%s: %d rows, want %d (%v %+v)", name, len(got.Rows), c.rows, e, w.Fails)
		}
	}
	statement := func(change func(*direct.Request), body string) broken {
		return broken{change, says(body), r.ErrIntegrity, direct.CodeStatement, ""}
	}
	value := func(change, code, column string) broken {
		return broken{nil, says(row(change)), r.ErrIntegrity, code, column}
	}
	status := func(n int, public error, code string) broken {
		return broken{nil, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, good, n) }, public, code, ""}
	}
	partial := func(change func(*direct.Request), body string) broken {
		return broken{change, says(body), r.ErrBudget, direct.CodeTooManyRows, ""}
	}
	for name, c := range map[string]broken{
		"a page for people":          statement(nil, `<html>sign in 7788</html>`),
		"nothing":                    statement(nil, ``),
		"half an answer":             statement(nil, `{"items":[`+good+`,`),
		"two answers":                statement(nil, `{"items":[]}{"items":[]}`),
		"no text":                    statement(nil, "{\"items\":[{\"site\":\"1000\",\"id\":\"\xff\",\"n\":1}]}"),
		"no list":                    statement(nil, `{"data":[`+good+`]}`),
		"no list there":              statement(nil, `{"items":{"0":`+good+`}}`),
		"no list at all":             statement(bare, `{"items":[]}`),
		"an error said with 200":     statement(nil, `{"code":500,"message":"7788","items":null}`),
		"rows that are lists":        statement(nil, `{"items":[["1000","a"]]}`),
		"no count":                   statement(counted, `{"items":[`+good+`],"page":{}}`),
		"a count that is none":       statement(counted, `{"items":[`+good+`],"page":{"total":"many"}}`),
		"a count that is absent":     statement(counted, `{"items":[`+good+`],"page":{"total":null}}`),
		"fewer counted than there":   statement(counted, `{"items":[`+good+`],"page":{"total":0}}`),
		"more counted than there":    partial(counted, `{"items":[`+good+`],"page":{"total":2}}`),
		"not said whether more":      statement(more, `{"items":[`+good+`]}`),
		"said in an unknown way":     statement(more, `{"items":[`+good+`],"next":{"page":2}}`),
		"more":                       partial(more, `{"items":[`+good+`],"next":true}`),
		"a link to more":             partial(more, `{"items":[`+good+`],"next":"/moves?page=2"}`),
		"a page after this":          partial(more, `{"items":[`+good+`],"next":2}`),
		"no id":                      value(`{"id":null}`, direct.CodeValueMissing, "id"),
		"no name for the id":         value(`{"id":"(gone)"}`, direct.CodeColumnMissing, "id"),
		"a number that is a word":    value(`{"n":"many"}`, direct.CodeValueMisfit, "n"),
		"a part of a piece":          value(`{"n":1.5}`, direct.CodeValueMisfit, "n"),
		"a number for people":        value(`{"amount":"1,234.50"}`, direct.CodeValueMisfit, "amount"),
		"a digit too many":           value(`{"amount":0.005}`, direct.CodeValueMisfit, "amount"),
		"a yes for a number":         value(`{"n":true}`, direct.CodeValueMisfit, "n"),
		"a list for a text":          value(`{"id":["a"]}`, direct.CodeValueMisfit, "id"),
		"a number out of all bounds": value(`{"n":1e400}`, direct.CodeValueMisfit, "n"),
		"a company that is a list":   value(`{"site":["1000"]}`, direct.CodeValueMisfit, ""),
		"the key is refused":         status(401, r.ErrUnavailable, direct.CodeRefused),
		"the key is not enough":      status(403, r.ErrUnavailable, direct.CodeRefused),
		"no such request":            status(404, r.ErrIntegrity, direct.CodeRelationMissing),
		"a request it cannot read":   status(400, r.ErrIntegrity, direct.CodeRelationMissing),
		"too many companies":         status(414, r.ErrBudget, direct.CodeTooManyRows),
		"too many requests":          status(429, r.ErrUnavailable, direct.CodeUnavailable),
		"a failure of its own":       status(500, r.ErrUnavailable, direct.CodeUnavailable),
		"another success":            status(206, r.ErrUnavailable, direct.CodeUnavailable),
		"it breaks off": {nil, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "1000")
			_, _ = io.WriteString(w, `{"items":[`)
		}, r.ErrUnavailable, direct.CodeUnavailable, ""},
		"more than is read": {nil, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"items":[],"pad":"`+strings.Repeat("x", 8<<20)+`"}`)
		}, r.ErrBudget, direct.CodeTooManyRows, ""},
		"an answer without an end": {nil, func(w http.ResponseWriter, req *http.Request) {
			// The read stops at its bound: were it to go on, it would end by its time and say so.
			for req.Context().Err() == nil {
				if _, e := io.WriteString(w, strings.Repeat(" ", 1<<20)); e != nil {
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
		}, r.ErrBudget, direct.CodeTooManyRows, ""},
		"more than is read, packed": {nil, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			z := gzip.NewWriter(w)
			_, _ = z.Write(bytes.Repeat([]byte(" "), 64<<20))
			_ = z.Close()
		}, r.ErrBudget, direct.CodeTooManyRows, ""},
	} {
		q, d := movesOf(c.change)
		w, _ := answering(t, q, c.answer)
		_, e := directtest.Ask(w.Source(d), "two", d, directtest.Query(d, "1000"))
		if !errors.Is(e, c.public) || len(w.Fails) != 1 || w.Fails[0].Code != c.code || w.Fails[0].Column != c.column {
			t.Errorf("%s: %v %+v, want %v %s %q", name, e, w.Fails, c.public, c.code, c.column)
			continue
		}
		for _, secret := range []string{testKey, "7788", "127.0.0.1", "moves", "1,234", "many"} {
			if strings.Contains(e.Error(), secret) {
				t.Errorf("%s: the error says %q: %v", name, secret, e)
			}
		}
	}
	// A thousand rows are a result, one more is not.
	for n, want := range map[int]error{1000: nil, 1001: r.ErrBudget} {
		q, d := movesOf(nil)
		w, _ := answering(t, q, says(`{"items":[`+strings.TrimSuffix(strings.Repeat(good+",", n), ",")+`]}`))
		if got, e := directtest.Ask(w.Source(d), "two", d, directtest.Query(d, "1000")); !errors.Is(e, want) || e == nil && len(got.Rows) != n {
			t.Errorf("%d rows: %v", n, e)
		}
	}
}

type broken struct {
	change       func(*direct.Request)
	answer       http.HandlerFunc
	public       error
	code, column string
}

// The business date is the platform's, whatever the API makes of its parameter: one that narrows as it is asked and one that does not care
// give the same rows, over a day of 25 hours in New York. A dataset by another date than the request's is refused before anything is asked.
func TestTheBusinessDateOfARequest(t *testing.T) {
	type move struct{ id, day, at, wall string }
	moves := []move{
		{"a", "2026-10-31", "2026-10-31T03:59:59Z", "2026-10-30T23:59:59"},
		{"b", "2026-10-31", "2026-10-31T04:00:00Z", "2026-10-31T00:00:00"},
		{"c", "2026-11-01", "2026-11-01T03:59:59Z", "2026-10-31T23:59:59"},
		{"d", "2026-11-01", "2026-11-01T04:00:00Z", "2026-11-01T00:00:00"},
		{"e", "2026-11-01", "2026-11-01T06:30:00Z", "2026-11-01T01:30:00"},
		{"f", "2026-11-02", "2026-11-02T04:59:59Z", "2026-11-01T23:59:59"},
		{"g", "2026-11-02", "2026-11-02T05:00:00Z", "2026-11-02T00:00:00"},
	}
	for name, c := range map[string]struct {
		parameter direct.DateParameter
		as        direct.AsOf
		want      map[string]string
	}{
		"a day":            {direct.DateParameter{Column: "day", Date: "date", Match: "on"}, direct.AsOf{Column: "day", Match: "on"}, map[string]string{"2026-10-31": "ab", "2026-11-01": "cde", "2026-11-03": ""}},
		"up to a day":      {direct.DateParameter{Column: "day", Date: "date", Match: "up_to"}, direct.AsOf{Column: "day", Match: "up_to"}, map[string]string{"2026-10-31": "ab", "2026-11-01": "abcde"}},
		"a day of up to":   {direct.DateParameter{Column: "day", Date: "date", Match: "up_to"}, direct.AsOf{Column: "day", Match: "on"}, map[string]string{"2026-10-31": "ab", "2026-11-01": "cde"}},
		"instants":         {direct.DateParameter{Column: "at", From: "from", To: "to"}, direct.AsOf{Column: "at", Match: "on"}, map[string]string{"2026-10-30": "a", "2026-10-31": "bc", "2026-11-01": "def", "2026-11-02": "g"}},
		"instants up to":   {direct.DateParameter{Column: "at", From: "from", To: "to"}, direct.AsOf{Column: "at", Match: "up_to"}, map[string]string{"2026-10-31": "abc", "2026-11-01": "abcdef"}},
		"wall times":       {direct.DateParameter{Column: "wall", From: "from", To: "to"}, direct.AsOf{Column: "wall", Match: "on", Clock: "local"}, map[string]string{"2026-10-30": "a", "2026-10-31": "bc", "2026-11-01": "def", "2026-11-02": "g"}},
		"wall times, UTC":  {direct.DateParameter{Column: "wall", From: "from"}, direct.AsOf{Column: "wall", Match: "on", Clock: "utc"}, map[string]string{"2026-10-30": "ab", "2026-10-31": "cde", "2026-11-01": "fg"}},
		"wall times up to": {direct.DateParameter{Column: "wall", To: "to"}, direct.AsOf{Column: "wall", Match: "up_to", Clock: "local"}, map[string]string{"2026-10-31": "abc"}},
	} {
		for _, obedient := range []bool{true, false} {
			q, d := movesOf(func(q *direct.Request) { q.AsOf = &c.parameter })
			d.Timezone, d.AsOf = "America/New_York", &c.as
			// The API's own reading of its parameters, written without the platform's.
			w, _ := answering(t, q, func(w http.ResponseWriter, req *http.Request) {
				items, p := []map[string]any{}, req.URL.Query()
				for _, m := range moves {
					keep := true
					switch c.parameter.Column {
					case "day":
						keep = m.day == p.Get("date") || c.parameter.Match == "up_to" && m.day < p.Get("date")
					case "at": // both end in Z and are of one length
						keep = m.at >= p.Get("from") && (p.Get("to") == "" || m.at < p.Get("to"))
					case "wall":
						keep = m.wall >= p.Get("from") && (p.Get("to") == "" || m.wall < p.Get("to"))
					}
					if keep || !obedient {
						items = append(items, map[string]any{"site": "1000", "id": m.id, "day": m.day, "at": m.at, "wall": m.wall, "n": 1})
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
			})
			s := w.Source(d)
			for day, want := range c.want {
				spec := directtest.Query(d, "1000")
				spec.AsOf = day
				got, e := directtest.Ask(s, "two", d, spec)
				have := ""
				for _, row := range got.Rows {
					have += directtest.Text(row[0])
				}
				if e != nil || have != want {
					t.Errorf("%s (obedient %v) on %s: %q, want %q (%v)", name, obedient, day, have, want, e)
				}
			}
		}
	}

	by := func(column, match string) func(*direct.Request) {
		return func(q *direct.Request) { q.AsOf = &direct.DateParameter{Column: column, Date: "date", Match: match} }
	}
	for name, c := range map[string]struct {
		change func(*direct.Request)
		as     *direct.AsOf
		path   string
	}{
		"no date":        {by("day", "on"), nil, "as_of.column"},
		"another column": {by("day", "on"), &direct.AsOf{Column: "at", Match: "on"}, "as_of.column"},
		"up to, of on":   {by("day", "on"), &direct.AsOf{Column: "day", Match: "up_to"}, "as_of.match"},
	} {
		q, d := movesOf(c.change)
		d.AsOf = c.as
		w, seen := answering(t, q, says(`{"items":[]}`))
		s := w.Source(d)
		if problems, e := s.Fit(context.Background(), d); e != nil || len(problems) != 1 || problems[0] != (direct.Problem{Path: c.path, Code: "REQUEST_TAKES_ANOTHER_DATE"}) {
			t.Errorf("%s: %+v %v", name, problems, e)
		}
		if _, e := directtest.Ask(s, "two", d, directtest.Query(d, "1000")); !errors.Is(e, r.ErrIntegrity) || w.Fails[0].Code != direct.CodeRequestDate || len(seen()) != 0 {
			t.Errorf("%s: %v %+v, asked %d times", name, e, w.Fails, len(seen()))
		}
	}
}

// Times as programs count them, and a company that is a number.
func TestInstantsThatAreCountedAndCompaniesThatAreNumbers(t *testing.T) {
	q := direct.Request{Path: "x", Whole: direct.Whole{Always: true}, Columns: []direct.RequestColumn{{Name: "site", Type: "integer"}, {Name: "s", Type: "epoch_seconds"}, {Name: "ms", Type: "epoch_milliseconds", Nullable: true}}}
	d := direct.Definition{ID: "moves", Name: "moves", Relation: direct.Relation{Query: "moves"}, Timezone: "Asia/Shanghai", Scope: "site", AsOf: &direct.AsOf{Column: "s", Match: "on"}, Columns: []direct.Column{
		{ID: "s", Label: "s", Role: "dimension", Type: "datetime", Source: "s"}, {ID: "ms", Label: "ms", Role: "dimension", Type: "datetime", Source: "ms", Nullable: true, CutFraction: true},
		{ID: "n", Label: "n", Role: "metric", Type: "integer", Source: "site"}}}
	// 1798041600 is 2026-12-23T16:00:00Z, the first second of the 24th in Shanghai.
	w, _ := answering(t, q, says(`[{"site":1000,"s":1798041600,"ms":1798041600999},{"site":1000.0,"s":"1798041601"},{"site":"1000","s":1798041599},{"site":1e3,"s":1.798041602e9,"ms":-1},{"site":1200,"s":1798041600}]`))
	got, e := directtest.Ask(w.Source(d), "two", d, directtest.Query(d, "1000"))
	if e != nil {
		t.Fatal(e, w.Fails)
	}
	directtest.Same(t, "counted", directtest.Texts(got.Rows), []string{"2026-12-23T16:00:00Z|2026-12-23T16:00:00Z|1000", "2026-12-23T16:00:01Z|∅|1000", "2026-12-23T16:00:02Z|1969-12-31T23:59:59Z|1000"})
	for _, bad := range []string{`1.5`, `"soon"`, `99999999999999999999`, `true`, `253402300800`} { // the last is the year 10000
		w, _ := answering(t, q, says(`[{"site":1000,"s":1798041600,"ms":0},{"site":1000,"s":1798041600,"ms":`+bad+`000}]`))
		if bad == `"soon"` || bad == `true` || bad == `1.5` {
			w, _ = answering(t, q, says(`[{"site":1000,"s":1798041600,"ms":`+bad+`}]`))
		}
		if _, e := directtest.Ask(w.Source(d), "two", d, directtest.Query(d, "1000")); !errors.Is(e, r.ErrIntegrity) || w.Fails[0].Code != direct.CodeValueMisfit || w.Fails[0].Column != "ms" {
			t.Errorf("%s: %v %+v", bad, e, w.Fails)
		}
	}
}

// The API has its time and its number of requests at once, and a reader who leaves is not waited for.
func TestTheBoundsOfAnAPI(t *testing.T) {
	q, d := movesOf(nil)
	w, _ := answering(t, q, func(_ http.ResponseWriter, req *http.Request) {
		select {
		case <-req.Context().Done():
		case <-time.After(5 * time.Second):
		}
	})
	w.Configure = func(o *direct.Options) { o.StatementTimeout = 1 }
	s, from := w.Source(d), time.Now()
	if _, e := directtest.Ask(s, "two", d, directtest.Query(d, "1000")); !errors.Is(e, r.ErrUnavailable) || w.Fails[0].Code != direct.CodeTooSlow || time.Since(from) > 3*time.Second {
		t.Errorf("a slow answer: %v %+v after %v", e, w.Fails, time.Since(from))
	}
	ctx, leave := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer leave()
	spec := directtest.Query(d, "1000")
	from = time.Now()
	if _, e := s.PrepareRead(ctx, directtest.ContextOf("two"), spec, r.QueryHash(spec)); !errors.Is(e, context.DeadlineExceeded) || time.Since(from) > 900*time.Millisecond {
		t.Errorf("a reader who left: %v after %v", e, time.Since(from))
	}

	var now, most atomic.Int32
	w, seen := answering(t, q, func(w http.ResponseWriter, _ *http.Request) {
		n := now.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		now.Add(-1)
		_, _ = io.WriteString(w, `{"items":[`+good+`]}`)
	})
	w.Configure = func(o *direct.Options) { o.MaxStatements = 2 }
	s = w.Source(d)
	var wg sync.WaitGroup
	failed := atomic.Int32{}
	for range 12 {
		wg.Go(func() {
			if _, e := s.PrepareRead(context.Background(), directtest.ContextOf("two"), spec, r.QueryHash(spec)); e != nil {
				failed.Add(1)
			}
		})
	}
	wg.Wait()
	if most.Load() != 2 || failed.Load() != 0 || len(seen()) != 12 {
		t.Errorf("%d at once, %d failed, %d asked", most.Load(), failed.Load(), len(seen()))
	}
}

// The certificate is verified, by the operator's CA when one is named, and the key is not sent to who cannot show one.
func TestTheKeyNeedsTLS(t *testing.T) {
	var reached atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Add(1)
		_, _ = io.WriteString(w, `{"items":[`+good+`]}`)
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	defer srv.Close()
	ca := t.TempDir() + "/ca.pem"
	if e := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); e != nil {
		t.Fatal(e)
	}
	q, d := movesOf(nil)
	for _, file := range []string{"", ca} { // in this order: nothing has been reached when the first is refused
		ok := file != ""
		w, _ := answering(t, q, says(""))
		w.Configure = func(o *direct.Options) { o.BaseURL, o.LoopbackPlaintext, o.CAFile = srv.URL+"/", false, file }
		_, e := directtest.Ask(w.Source(d), "two", d, directtest.Query(d, "1000"))
		if ok != (e == nil) || !ok && (!errors.Is(e, r.ErrUnavailable) || reached.Load() != 0) {
			t.Errorf("CA %v: %v, reached %d", ok, e, reached.Load())
		}
	}
	if reached.Load() != 1 {
		t.Errorf("reached %d times", reached.Load())
	}
}

// What a definition may be made over is what the operator declared, and a request that is tried says how many rows it has, or what is wrong.
func TestTheRequestsOfAConnection(t *testing.T) {
	q, d := movesOf(func(q *direct.Request) { q.Comment = "发货\n每行一次" })
	var body atomic.Pointer[string]
	set := func(s string) { body.Store(&s) }
	set(`{"items":[` + good + `]}`)
	w, seen := answering(t, q, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, *body.Load()) })
	s, ctx := w.Source(d), context.Background()
	if list, e := s.Relations(ctx); e != nil || len(list) != 1 || list[0].Query != "moves" || list[0].Kind != "request" || list[0].Comment != "发货\n每行一次" || list[0].AsOf != nil {
		t.Errorf("%+v %v", list, e)
	}
	// The page is told which business date a dataset must have, and whether it may be up to the day.
	for as, want := range map[direct.DateParameter]direct.RequestDate{
		{Column: "day", Date: "d", Match: "on"}: {Column: "day", Match: "on"}, {Column: "day", Date: "d", Match: "up_to"}: {Column: "day"}, {Column: "at", From: "f", To: "t"}: {Column: "at"},
	} {
		dated, _ := movesOf(func(q *direct.Request) { q.AsOf = &as })
		w, _ := answering(t, dated, says(""))
		if list, e := w.Source(d).Relations(ctx); e != nil || list[0].AsOf == nil || *list[0].AsOf != want {
			t.Errorf("%+v: %+v %v", as, list, e)
		}
	}
	if columns, e := s.Describe(ctx, direct.Relation{Query: "moves"}); e != nil || len(columns) != 7 || columns[3] != (direct.SourceColumn{Name: "at", Type: "instant", Family: direct.FamilyInstant, Nullable: true}) {
		t.Errorf("%+v %v", columns, e)
	}
	for _, rel := range []direct.Relation{{Query: "others"}, {Schema: "none", Name: "moves"}} {
		if _, e := s.Describe(ctx, rel); !errors.Is(e, direct.ErrRelation) {
			t.Errorf("%+v: %v", rel, e)
		}
	}
	gone := d
	gone.Columns = slices.Clone(d.Columns)
	gone.Columns[0].Source, gone.Columns[1].Type = "nothing", "date"
	if problems, e := s.Fit(ctx, gone); e != nil || len(problems) != 1 || problems[0] != (direct.Problem{Path: "columns[0].source", Column: "id", Code: direct.CodeColumnMissing}) {
		t.Errorf("%+v %v", problems, e)
	}
	if len(seen()) != 0 || s.Check(ctx) != nil || !slices.Equal(s.Requests(), []string{"moves"}) {
		t.Error("the api was asked about itself")
	}
	if n, e := s.TryRequest(ctx, "moves", "2026-12-24"); n != 1 || e != nil {
		t.Error(n, e)
	}
	// Every declared column is tried, whether a dataset has it or not, of every company's rows.
	set(`{"items":[` + good + `,` + strings.Replace(strings.Replace(good, "1000", "1200", 1), `"2026-12-24"`, `"24.12.2026"`, 1) + `]}`)
	_, e := s.TryRequest(ctx, "moves", "2026-12-24")
	if code, column := direct.CodeOf(e); code != "VALUE_DOES_NOT_FIT" || column != "day" {
		t.Error(code, column)
	}
	for _, name := range []string{"others", ""} {
		if _, e := s.TryRequest(ctx, name, "2026-12-24"); !errors.Is(e, direct.ErrRelation) {
			t.Error(name, e)
		}
	}
}
