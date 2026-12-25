package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/export/xlsx"
	"idp.local/reporting/layouts"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/reports"
	"idp.local/reporting/storage/memory"
	"idp.local/reporting/transport/httpapi"
)

// small is a writer of a format that takes no large result.
type small struct{}

func (small) Write(context.Context, r.Snapshot) ([]byte, error) { return []byte("%PDF"), nil }

func largeSetup(t *testing.T, lines int, change ...func(*r.Config)) (*r.Service, http.Handler, string) {
	t.Helper()
	p := contractsim.DemoPrincipal()
	p.Integrations = []string{contractsim.LinesIntegration}
	a := contractsim.Lines(lines, 5000)
	a.Grant(contractsim.DemoOwner(p, contractsim.LinesIntegration), contractsim.LinesGrant())
	c := r.Config{Repository: memory.New(time.Now), Connections: []r.Connection{{Tenant: p.Tenant, Integration: contractsim.LinesIntegration, SourceTenant: "tenant_a", Adapter: a}}, CursorKey: []byte(secret), Writer: xlsx.Writer{}, Formats: map[string]r.WorkbookWriter{"pdf": small{}}}
	for _, f := range change {
		f(&c)
	}
	s, e := r.NewService(c)
	if e != nil {
		t.Fatal(e)
	}
	auth, _ := httpapi.DemoBearer(secret, p)
	h, e := httpapi.Handler(s, auth)
	if e != nil {
		t.Fatal(e)
	}
	j, e := s.SubmitSnapshot(t.Context(), p, contractsim.LinesQuery(), "k")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.RunOne(t.Context()); e != nil {
		t.Fatal(e)
	}
	if j, e = s.Job(t.Context(), p, j.ID); e != nil || j.State != "succeeded" {
		t.Fatalf("%+v %v", j, e)
	}
	return s, h, j.SnapshotID
}

// The rows of a large result over the API (S29-A): the page begins where from says, a request that says it twice is refused, and nothing of the
// parts is told.
func TestThePagesOfALargeResult(t *testing.T) {
	_, h, id := largeSetup(t, 2100)
	rows := func(query string) (int, map[string]any, string) {
		t.Helper()
		w := request(h, "GET", "/api/reporting/v1/snapshots/"+id+"/rows"+query, nil, true)
		var body map[string]any
		if e := json.Unmarshal(w.Body.Bytes(), &body); e != nil {
			t.Fatal(e)
		}
		return w.Code, body, w.Body.String()
	}
	code, body, text := rows("?limit=2&from=1999")
	if code != 200 || body["total_row_count"] != 2100.0 || body["from"] != 1999.0 || body["completeness"] != "page" || body["next_cursor"] == "" || strings.Contains(text, "parts") || strings.Contains(text, "sha256") {
		t.Fatalf("%d %s", code, text)
	}
	if got := body["rows"].([]any); len(got) != 2 || got[0].([]any)[0] != "SL-0002000" || got[1].([]any)[0] != "SL-0002001" {
		t.Errorf("%v", got)
	}
	if code, body, text = rows("?limit=2&cursor=" + body["next_cursor"].(string)); code != 200 || body["from"] != 2001.0 {
		t.Errorf("the page after: %d %s", code, text)
	}
	if code, body, _ = rows("?from=2099"); code != 200 || len(body["rows"].([]any)) != 1 || body["next_cursor"] != nil {
		t.Errorf("the last row: %d %v", code, body)
	}
	for _, bad := range []string{"?from=-1", "?from=2101", "?from=x", "?from=", "?from=1&from=2", "?from=1&cursor=x", "?from=0&limit=101", "?offset=3"} {
		if code, body, _ := rows(bad); code != 400 || body["error"] != "INVALID_REQUEST" {
			t.Errorf("%s: %d %v", bad, code, body)
		}
	}
	w := request(h, "POST", "/api/reporting/v1/exports", []byte(`{"snapshot_id":"`+id+`","format":"pdf"}`), true)
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"RESULT_TOO_LARGE"`) {
		t.Errorf("a PDF of it: %d %s", w.Code, w.Body.String())
	}
}

// slowly is the store of a file whose parts a test looks at on their way out.
type slowly struct {
	r.Repository
	before func(n int) error
}

func (s slowly) Part(ctx context.Context, i r.Identity, id string, n int) ([]byte, error) {
	if e := s.before(n); e != nil {
		return nil, e
	}
	return s.Repository.Part(ctx, i, id, n)
}

type filled struct{ size int }

func (filled) Write(context.Context, r.Snapshot) ([]byte, error) { return []byte("PK"), nil }
func (w filled) WriteLarge(_ context.Context, out io.Writer, _ r.Snapshot, _ *r.Presentation, rows iter.Seq2[[][]r.Cell, error]) error {
	for _, e := range rows {
		if e != nil {
			return e
		}
	}
	for n := range w.size >> 20 {
		if _, e := out.Write(bytes.Repeat([]byte{byte(n)}, 1<<20)); e != nil {
			return e
		}
	}
	return nil
}

// A large file is sent part after part, as one answer with the length and the digest of all of it (S29-B).
func TestALargeFileIsSentInParts(t *testing.T) {
	const size = 9 << 20
	var fail atomic.Pointer[func(n int) error] // set here while the server of an answer that is over may still be reading
	on := func(f func(n int) error) { fail.Store(&f) }
	s, h, id := largeSetup(t, 1500, func(c *r.Config) {
		c.Writer = filled{size}
		c.Repository = slowly{c.Repository, func(n int) error {
			if f := fail.Load(); f != nil {
				return (*f)(n)
			}
			return nil
		}}
	})
	w := request(h, "POST", "/api/reporting/v1/exports", []byte(`{"snapshot_id":"`+id+`"}`), true)
	var job r.JobView
	if e := json.Unmarshal(w.Body.Bytes(), &job); e != nil || w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, e := s.RunOne(t.Context()); e != nil {
		t.Fatal(e)
	}
	w = request(h, "GET", "/api/reporting/v1/jobs/"+job.ID, nil, true)
	if e := json.Unmarshal(w.Body.Bytes(), &job); e != nil || job.State != "succeeded" {
		t.Fatal(w.Body.String())
	}
	path := "/api/reporting/v1/artifacts/" + job.ArtifactID + "/content"

	// A server that gives an answer a second: the file takes longer, and arrives.
	srv := httptest.NewUnstartedServer(h)
	srv.Config.WriteTimeout = time.Second
	srv.Start()
	defer srv.Close()
	get := func() (*http.Response, []byte, error) {
		req, e := http.NewRequest("GET", srv.URL+path, nil)
		if e != nil {
			return nil, nil, e
		}
		req.Header.Set("Authorization", "Bearer "+secret)
		resp, e := srv.Client().Do(req)
		if e != nil {
			return nil, nil, e
		}
		defer resp.Body.Close()
		b, e := io.ReadAll(resp.Body)
		return resp, b, e
	}
	on(func(int) error { time.Sleep(600 * time.Millisecond); return nil })
	resp, b, e := get()
	if e != nil || resp.StatusCode != 200 || len(b) != size || resp.ContentLength != size || resp.Header.Get("X-Content-SHA256") != r.BytesDigestForTests(b) || resp.Header.Get("Cache-Control") != "no-store" ||
		!strings.HasPrefix(resp.Header.Get("Content-Disposition"), `attachment; filename="report-`) {
		t.Fatalf("%d bytes of %v, %v", len(b), resp, e)
	}
	// A part that cannot be read ends the connection when some of the file is out, and is an answer when none is.
	on(func(n int) error {
		if n == 1 {
			return r.ErrNotFound
		}
		return nil
	})
	if _, b, e = get(); e == nil || len(b) >= size {
		t.Errorf("a file with a part missing: %d bytes, %v", len(b), e)
	}
	on(func(int) error { return r.ErrNotFound })
	if resp, b, e = get(); e != nil || resp.StatusCode != 409 || !strings.Contains(string(b), "INTEGRITY_FAILURE") || resp.Header.Get("X-Content-SHA256") != "" || resp.Header.Get("Content-Disposition") != "" {
		t.Errorf("a file without its first part: %v %s %v", resp, b, e)
	}
}

// The two ways to a file through a table, a saved layout (S23-B) and a report (S28-B), are ways to the file of a large result too: with
// subtotals only when the rows were asked for in their order, and never as a PDF.
func TestALargeResultIsExportedThroughALayoutAndThroughItsReport(t *testing.T) {
	var repo *memory.Store
	s, _, plain := largeSetup(t, 2100, func(c *r.Config) { repo = c.Repository.(*memory.Store) })
	p := contractsim.DemoPrincipal()
	p.Integrations = []string{contractsim.LinesIntegration}
	auth, _ := httpapi.DemoBearer(secret, p)
	store, e := layouts.Open(filepath.Join(t.TempDir(), "private"))
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	core, e := httpapi.Handler(s, auth, store)
	if e != nil {
		t.Fatal(e)
	}
	h, e := httpapi.WithReports(core, s, auth, repo, nil)
	if e != nil {
		t.Fatal(e)
	}
	q := contractsim.LinesQuery()
	columns := []layouts.Column{{ID: "line.booked_on", Align: "left"}, {ID: "line.charge", Align: "right"}}
	entry := saveLayout(t, h, "", 0, layouts.Document{Schema: "1.1", Binding: layouts.Binding{Integration: q.Integration, Dataset: q.Dataset}, Columns: columns, Subtotals: &layouts.Subtotals{By: "line.booked_on"}})
	if w := exportWithLayout(h, "a", plain, entry.ID, ""); w.Code != 409 || errorCodeOf(w) != "SUBTOTAL_NEEDS_ORDER" {
		t.Errorf("subtotals of rows in another order: %d %s", w.Code, w.Body.String())
	}
	if w := exportWithLayout(h, "b", plain, entry.ID, "pdf"); w.Code != 422 && errorCodeOf(w) != "RESULT_TOO_LARGE" {
		t.Errorf("a PDF: %d %s", w.Code, w.Body.String())
	}
	q.Sort = []r.Sort{{Field: "line.booked_on", Direction: "asc"}}
	b, _ := json.Marshal(q)
	w := requestWithKey(h, "POST", "/api/reporting/v1/snapshot-jobs", b, "sorted")
	var j r.JobView
	if json.Unmarshal(w.Body.Bytes(), &j) != nil || w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	sorted := finish(t, s, h, j.ID).SnapshotID
	report := reports.Document{Schema: "1.0", Name: "明细", Binding: layouts.Binding{Integration: q.Integration, Dataset: q.Dataset},
		Fixed: reports.Fixed{Companies: q.Companies, AsOf: &reports.Value{Values: []string{q.AsOf}}}, Sort: q.Sort,
		Presentations: []reports.Presentation{{Kind: "table", Table: &reports.Table{Columns: columns, Subtotals: &layouts.Subtotals{By: "line.booked_on"}}}}, Formats: []string{"xlsx"}}
	b, _ = json.Marshal(map[string]any{"id": "", "expected_version": 0, "config": report})
	var saved struct{ ID string }
	if w = requestWithKey(h, "POST", ownReports, b, "save"); w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &saved) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = requestWithKey(h, "POST", ownReports+"/"+saved.ID+"/runs", []byte(`{"version":1,"parameters":[]}`), "run"); w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &j) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	run := finish(t, s, h, j.ID).SnapshotID
	for name, export := range map[string]func() *httptest.ResponseRecorder{
		"through a layout": func() *httptest.ResponseRecorder { return exportWithLayout(h, "c", sorted, entry.ID, "") },
		"of the report": func() *httptest.ResponseRecorder {
			return requestWithKey(h, "POST", ownReports+"/"+saved.ID+"/exports", []byte(`{"snapshot_id":"`+run+`"}`), "d")
		},
	} {
		w := export()
		if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &j) != nil {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body.String())
		}
		file := request(h, "GET", "/api/reporting/v1/artifacts/"+finish(t, s, h, j.ID).ArtifactID+"/content", nil, true)
		book, e := excelize.OpenReader(bytes.NewReader(file.Body.Bytes()))
		if e != nil {
			t.Fatal(name, e)
		}
		rows, e := book.GetRows(book.GetSheetName(0))
		subtotals := 0
		for _, row := range rows {
			if len(row) > 0 && row[0] == "小计" {
				subtotals++
			}
		}
		if e != nil || len(rows) < 2100+31 || subtotals != 31 {
			t.Errorf("%s: %d rows with %d subtotals (%v)", name, len(rows), subtotals, e)
		}
	}
}
