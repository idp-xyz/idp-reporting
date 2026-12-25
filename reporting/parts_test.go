package reporting_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/export/xlsx"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/memory"
)

// Large results (S29-A, ADR 0033) in the core, on the memory store: what a line has to be is said by contractsim.LineAt, never by the source.

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// source is a source of lines whose pages a test can shorten, slow down or hold.
type source struct {
	*contractsim.LineSource
	most   int                                    // rows of a page at most, when not 0
	before func(ctx context.Context, n int) error // called before the n-th page of the test
	after  func(n int, page *r.SourcePage)        // called with the n-th page before it is answered
	mu     sync.Mutex
	pages  int
	limits []int
}

func (s *source) ReadPage(ctx context.Context, sc r.SourceContext, p r.PreparedRead, cursor string, limit int) (r.SourcePage, error) {
	s.mu.Lock()
	n := s.pages
	s.pages++
	s.limits = append(s.limits, limit)
	s.mu.Unlock()
	if s.before != nil {
		if e := s.before(ctx, n); e != nil {
			return r.SourcePage{}, e
		}
	}
	if s.most > 0 {
		limit = min(limit, s.most)
	}
	page, e := s.LineSource.ReadPage(ctx, sc, p, cursor, limit)
	if e == nil && s.after != nil {
		s.after(n, &page)
	}
	return page, e
}

type large struct {
	*r.Service
	t      *testing.T
	p      r.Principal
	clock  *clock
	store  *memory.Store
	source *source
}

func newLarge(t *testing.T, lines, most int, change func(*r.Config)) *large {
	t.Helper()
	l := &large{t: t, p: contractsim.DemoPrincipal(), clock: &clock{t: time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)}, source: &source{LineSource: contractsim.Lines(lines, most)}}
	l.p.Integrations = []string{contractsim.LinesIntegration}
	l.source.SetClock(l.clock.now)
	l.source.Grant(contractsim.DemoOwner(l.p, contractsim.LinesIntegration), contractsim.LinesGrant())
	l.store = memory.New(l.clock.now)
	c := r.Config{Repository: l.store, Connections: []r.Connection{{Tenant: l.p.Tenant, Integration: contractsim.LinesIntegration, SourceTenant: "tenant_a", Adapter: l.source}}, CursorKey: []byte("01234567890123456789012345678901"), Writer: xlsx.Writer{}, Now: l.clock.now}
	if change != nil {
		change(&c)
	}
	s, e := r.NewService(c)
	if e != nil {
		t.Fatal(e)
	}
	l.Service = s
	return l
}

// freeze runs one snapshot job to its end and gives its view.
func (l *large) freeze(q r.QuerySpec, key string) r.JobView {
	l.t.Helper()
	j, e := l.SubmitSnapshot(l.t.Context(), l.p, q, key)
	if e != nil {
		l.t.Fatal(e)
	}
	_, _ = l.RunOne(l.t.Context())
	if j, e = l.Job(l.t.Context(), l.p, j.ID); e != nil {
		l.t.Fatal(e)
	}
	return j
}

func lines(from, to int) [][]r.Cell {
	out := [][]r.Cell{}
	for n := from; n < to; n++ {
		out = append(out, contractsim.LineAt(n))
	}
	return out
}

// sums adds the metrics of the first n lines by big integers of their digits.
func sums(n int) map[string]r.Cell {
	out := map[string]r.Cell{}
	for i, c := range []struct {
		id    string
		scale int
	}{{"line.pieces", 0}, {"line.weight_kg", 3}, {"line.charge", 2}} {
		total := new(big.Int)
		for k := range n {
			v, _ := new(big.Int).SetString(strings.ReplaceAll(contractsim.LineAt(k)[4+i].Text(), ".", ""), 10)
			total.Add(total, v)
		}
		text := total.String()
		if c.scale > 0 {
			text = text[:len(text)-c.scale] + "." + text[len(text)-c.scale:]
		}
		out[c.id] = r.Text(text)
	}
	return out
}

func TestALargeResultIsReadPageByPage(t *testing.T) {
	const n = 2345
	l := newLarge(t, n, 5000, nil)
	l.source.most = 700 // a page may have fewer rows than were asked for, and parts are of a thousand all the same
	j := l.freeze(contractsim.LinesQuery(), "whole")
	if j.State != "succeeded" {
		t.Fatalf("%+v", j)
	}
	if want := []int{1000, 1000, 1000, 1000}; !slices.Equal(l.source.limits, want) {
		t.Errorf("the source was asked for %v rows, want %v", l.source.limits, want)
	}
	total := sums(n)
	for _, w := range []struct{ from, limit, end int }{{0, 50, 50}, {950, 100, 1050}, {999, 1, 1000}, {1000, 1, 1001}, {1999, 100, 2099}, {2300, 100, n}, {n - 1, 1, n}, {n, 10, n}} {
		page, e := l.RowsFrom(t.Context(), l.p, j.SnapshotID, w.limit, w.from)
		if e != nil {
			t.Fatalf("from %d: %v", w.from, e)
		}
		if !reflect.DeepEqual(page.Rows, lines(w.from, w.end)) {
			t.Errorf("from %d: other rows", w.from)
		}
		if page.TotalRows != n || page.From != w.from || page.Completeness != "page" || !reflect.DeepEqual(page.Totals, total) || (page.NextCursor == "") != (w.end == n) {
			t.Errorf("from %d: %d rows in all, from %d, %s, %v, next %q", w.from, page.TotalRows, page.From, page.Completeness, page.Totals, page.NextCursor)
		}
		if b, _ := json.Marshal(page); strings.Contains(string(b), `"parts"`) || strings.Contains(string(b), "sha256") {
			t.Errorf("a page tells of the parts: %s", b)
		}
	}
	var all [][]r.Cell
	for cursor, more := "", true; more; {
		page, e := l.Rows(t.Context(), l.p, j.SnapshotID, 100, cursor)
		if e != nil {
			t.Fatal(e)
		}
		all, cursor = append(all, page.Rows...), page.NextCursor
		more = cursor != ""
	}
	if !reflect.DeepEqual(all, lines(0, n)) {
		t.Errorf("page after page gives %d rows, or others", len(all))
	}
	for _, from := range []int{-1, n + 1} {
		if _, e := l.RowsFrom(t.Context(), l.p, j.SnapshotID, 10, from); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("from %d: %v", from, e)
		}
	}
	// Another person has neither the snapshot nor its parts.
	other := l.p
	other.Subject = "somebody-else"
	if _, e := l.RowsFrom(t.Context(), other, j.SnapshotID, 10, 0); !errors.Is(e, r.ErrNotFound) {
		t.Errorf("another person's page: %v", e)
	}
	if _, e := l.store.Part(t.Context(), other.Identity, j.SnapshotID, 0); !errors.Is(e, r.ErrNotFound) {
		t.Errorf("another person's part: %v", e)
	}
}

func TestNothingTakesALargeResultForAnEmptyOne(t *testing.T) {
	l := newLarge(t, 1001, 5000, nil)
	j := l.freeze(contractsim.LinesQuery(), "whole")
	if _, e := l.AuthorizedSnapshot(t.Context(), l.p, j.SnapshotID); !errors.Is(e, r.ErrTooLarge) {
		t.Errorf("a renderer gets %v", e)
	}
}

// Neither a document nor a plan of documents is made of a large result (S24-B, ADR 0033): both say that it is too large, and nothing is admitted.
func TestNoDocumentIsIssuedFromALargeResult(t *testing.T) {
	l := newLarge(t, 1001, 5000, func(c *r.Config) {
		c.Issuer = &fakeIssuer{}
		c.Formats = map[string]r.WorkbookWriter{"pdf": xlsx.Writer{}}
	})
	j := l.freeze(contractsim.LinesQuery(), "whole")
	for _, groups := range []bool{false, true} {
		if _, e := l.IssuableSnapshot(t.Context(), l.p, j.SnapshotID, groups); !errors.Is(e, r.ErrTooLarge) {
			t.Errorf("a plan (groups %v): %v", groups, e)
		}
	}
	in := r.IssueInput{TemplateID: r.NewID(), TemplateVersion: 1, Template: []byte("{}"), SnapshotID: j.SnapshotID}
	if _, e := l.SubmitIssue(t.Context(), l.p, in, "issue"); !errors.Is(e, r.ErrTooLarge) {
		t.Errorf("an issue: %v", e)
	}
	if jobs, e := l.Jobs(t.Context(), l.p, r.JobListing{Limit: 10, Kind: "issue"}); e != nil || len(jobs) != 0 {
		t.Errorf("%v %v", jobs, e)
	}
}

func TestASmallAnswerOfALargeDatasetIsASmallResult(t *testing.T) {
	q := contractsim.LinesQuery()
	q.Filters = []r.Filter{{Field: "line.no", Operator: r.OpPrefix, Value: "SL-0000"}} // 999 of them: SL-0000001 to SL-0000999
	l, plain := newLarge(t, 3000, 5000, nil), newLarge(t, 3000, 0, nil)
	j, k := l.freeze(q, "few"), plain.freeze(q, "few")
	a, e := l.AuthorizedSnapshot(t.Context(), l.p, j.SnapshotID)
	b, e2 := plain.AuthorizedSnapshot(t.Context(), plain.p, k.SnapshotID)
	if e != nil || e2 != nil {
		t.Fatal(e, e2)
	}
	a.Result.Evidence.SourceRef, b.Result.Evidence.SourceRef = "", ""
	if x, y := r.Digest(a.Result), r.Digest(b.Result); x != y || len(a.Result.Rows) != 999 {
		t.Errorf("%d rows: the result is not the one of a dataset without a large read", len(a.Result.Rows))
	}
	if n := l.store.StoredParts(); n != 0 {
		t.Errorf("%d parts were stored for a small result", n)
	}
	// A thousand rows are a small result still, one more is not.
	for n, parts := range map[int]int{1000: 0, 1001: 2} {
		l := newLarge(t, n, 5000, nil)
		if j := l.freeze(contractsim.LinesQuery(), "k"); j.State != "succeeded" || l.store.StoredParts() != parts {
			t.Errorf("%d lines: %s with %d parts, want %d", n, j.State, l.store.StoredParts(), parts)
		}
	}
	// And a read without a row.
	none := contractsim.LinesQuery()
	none.Filters = []r.Filter{{Field: "line.no", Operator: r.OpEq, Value: "SL-9999999"}}
	if j := l.freeze(none, "none"); j.State != "succeeded" {
		t.Errorf("no rows: %+v", j)
	} else if page, e := l.Rows(t.Context(), l.p, j.SnapshotID, 10, ""); e != nil || page.TotalRows != 0 || page.Completeness != "complete" {
		t.Errorf("no rows: %+v %v", page, e)
	}
}

func TestALargeReadEndsAtWhatItsDatasetDeclares(t *testing.T) {
	for _, c := range []struct {
		lines, most int
		state, code string
	}{{1500, 1500, "succeeded", ""}, {1501, 1500, "failed", "BUDGET_EXCEEDED"}, {1001, 0, "failed", "BUDGET_EXCEEDED"}} {
		l := newLarge(t, c.lines, c.most, nil)
		if j := l.freeze(contractsim.LinesQuery(), "k"); j.State != c.state || j.ErrorCode != c.code {
			t.Errorf("%d lines of at most %d: %s %s", c.lines, c.most, j.State, j.ErrorCode)
		}
	}
	// It ends there: a source that has more is not asked for more.
	l := newLarge(t, 50000, 1500, nil)
	if j := l.freeze(contractsim.LinesQuery(), "k"); j.ErrorCode != "BUDGET_EXCEEDED" || len(l.source.limits) != 2 {
		t.Errorf("50000 lines of at most 1500: %s after %d pages", j.ErrorCode, len(l.source.limits))
	}
	for _, most := range []int{-1, 1, 1000, r.MaxLargeRows + 1} {
		l := newLarge(t, 1, most, nil)
		if _, e := l.SubmitSnapshot(t.Context(), l.p, contractsim.LinesQuery(), "k"); !errors.Is(e, r.ErrIntegrity) {
			t.Errorf("a dataset that declares %d: %v", most, e)
		}
	}
}

func TestALargeReadThatIsNotOneReadIsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		change func(l *large, n int, page *r.SourcePage)
		code   string
	}{
		"nothing": {func(*large, int, *r.SourcePage) {}, ""},
		"a cursor that comes again": {func() func(*large, int, *r.SourcePage) {
			first := ""
			return func(_ *large, n int, page *r.SourcePage) {
				if n == 0 {
					first = page.NextCursor
				} else {
					page.NextCursor = first
				}
			}
		}(), "INTEGRITY_FAILURE"},
		"other totals on a later page": {func(_ *large, n int, page *r.SourcePage) {
			if n == 1 {
				page.Totals = sums(7)
			}
		}, "INTEGRITY_FAILURE"},
		"a page without rows that says there are more": {func(_ *large, n int, page *r.SourcePage) {
			if n == 1 {
				page.Rows = nil
			}
		}, "INTEGRITY_FAILURE"},
		"a right that is taken away once the last page was answered": {func(l *large, n int, _ *r.SourcePage) {
			if n == 2 {
				l.source.Grant(contractsim.DemoOwner(l.p, contractsim.LinesIntegration), contractsim.Grant{})
			}
		}, "AUTH_SCOPE_DENIED"},
	} {
		l := newLarge(t, 2500, 5000, nil)
		l.source.after = func(n int, page *r.SourcePage) { c.change(l, n, page) }
		j, e := l.SubmitSnapshot(t.Context(), l.p, contractsim.LinesQuery(), "k")
		if e != nil {
			t.Fatal(e)
		}
		_, _ = l.RunOne(t.Context())
		// Without the right nobody is told of the job either.
		l.source.Grant(contractsim.DemoOwner(l.p, contractsim.LinesIntegration), contractsim.LinesGrant())
		if j, e = l.Job(t.Context(), l.p, j.ID); e != nil || j.ErrorCode != c.code || (j.SnapshotID == "") != (c.code != "") {
			t.Errorf("%s: %+v %v", name, j, e)
		}
	}
}

func TestAPreviewOfALargeDatasetReadsNoMoreThanItShows(t *testing.T) {
	l := newLarge(t, 50000, 100000, nil)
	q := contractsim.LinesQuery()
	q.Page.Limit = 20
	v, e := l.Query(t.Context(), l.p, q)
	if e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(v.Rows, lines(0, 20)) || v.Completeness != "preview" || !reflect.DeepEqual(v.Totals, sums(50000)) || !slices.Equal(l.source.limits, []int{20}) {
		t.Errorf("%d rows, %s, asked %v", len(v.Rows), v.Completeness, l.source.limits)
	}
	// Short pages are put together, and a read that ends is whole.
	l.source.most, l.source.limits = 7, nil
	if v, e = l.Query(t.Context(), l.p, q); e != nil || !reflect.DeepEqual(v.Rows, lines(0, 20)) || v.Completeness != "preview" || len(l.source.limits) != 3 {
		t.Errorf("short pages: %d rows, %s, %d pages, %v", len(v.Rows), v.Completeness, len(l.source.limits), e)
	}
	q.Filters = []r.Filter{{Field: "line.no", Operator: r.OpPrefix, Value: "SL-000001"}}
	if v, e = l.Query(t.Context(), l.p, q); e != nil || !reflect.DeepEqual(v.Rows, lines(9, 19)) || v.Completeness != "complete" {
		t.Errorf("ten lines: %d rows, %s, %v", len(v.Rows), v.Completeness, e)
	}
	q.Filters, q.Page.Limit = nil, 21
	q.Filters = []r.Filter{{Field: "line.no", Operator: r.OpPrefix, Value: "SL-000001"}}
	q.Page.Limit = 10
	if v, e = l.Query(t.Context(), l.p, q); e != nil || len(v.Rows) != 10 || v.Completeness != "complete" {
		t.Errorf("as many lines as asked: %d rows, %s, %v", len(v.Rows), v.Completeness, e)
	}
}

func TestALargeJobGoesOnAsLongAsItGoesForward(t *testing.T) {
	// Every page takes 8 seconds of the store's clock and has 100 rows, so that a part takes longer than a lease.
	l := newLarge(t, 2500, 5000, nil)
	l.SetPace(time.Minute, 0)
	l.source.most = 100
	l.source.before = func(context.Context, int) error { l.clock.add(8 * time.Second); return nil }
	if j := l.freeze(contractsim.LinesQuery(), "slow"); j.State != "succeeded" {
		t.Errorf("a slow source: %+v", j)
	}
	// Without a renewal the lease runs out, and what the worker does then does not take.
	l = newLarge(t, 2500, 5000, nil)
	l.SetPace(time.Minute, time.Hour)
	l.source.most = 100
	l.source.before = func(context.Context, int) error { l.clock.add(8 * time.Second); return nil }
	if j := l.freeze(contractsim.LinesQuery(), "slow"); j.State != "running" {
		t.Errorf("without a renewal: %+v", j)
	}
	// The read is the end of it: what is not published by then never is.
	l = newLarge(t, 2500, 5000, nil)
	l.SetPace(time.Minute, 0)
	l.source.before = func(_ context.Context, n int) error { l.clock.add(8 * time.Minute); return nil }
	if _, e := l.SubmitSnapshot(t.Context(), l.p, contractsim.LinesQuery(), "late"); e != nil {
		t.Fatal(e)
	}
	if _, e := l.RunOne(t.Context()); e == nil {
		t.Error("a job was published after its read")
	}
}

func TestASourceThatStopsAnsweringLosesTheJob(t *testing.T) {
	for _, page := range []int{0, 1} {
		l := newLarge(t, 2500, 5000, nil)
		l.SetPace(50*time.Millisecond, time.Hour)
		l.source.before = func(ctx context.Context, n int) error {
			if n < page {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(5 * time.Second):
				return nil
			}
		}
		began := time.Now()
		if j := l.freeze(contractsim.LinesQuery(), "held"); j.State != "failed" || j.ErrorCode != "EXECUTION_FAILED" {
			t.Errorf("held at page %d: %+v", page, j)
		}
		if d := time.Since(began); d > 4*time.Second {
			t.Errorf("held at page %d: it took %s", page, d)
		}
	}
}

func TestACancelledLargeJobStopsAtItsNextPart(t *testing.T) {
	l := newLarge(t, 20000, 50000, nil)
	j, e := l.SubmitSnapshot(t.Context(), l.p, contractsim.LinesQuery(), "k")
	if e != nil {
		t.Fatal(e)
	}
	l.source.before = func(_ context.Context, n int) error {
		if n == 3 {
			_, e := l.Cancel(t.Context(), l.p, j.ID)
			return e
		}
		return nil
	}
	if _, e = l.RunOne(t.Context()); !errors.Is(e, r.ErrLease) {
		t.Errorf("the worker ends with %v", e)
	}
	if l.source.pages > 5 {
		t.Errorf("%d pages were read of a job that was cancelled at the fourth", l.source.pages)
	}
	if v, e := l.Job(t.Context(), l.p, j.ID); e != nil || v.State != "cancelled" || v.SnapshotID != "" {
		t.Errorf("%+v %v", v, e)
	}
	// What it left goes once the read is over, although there is no snapshot, and not before.
	if res, e := l.Sweep(t.Context(), r.SweepOptions{DryRun: true}); e != nil || res.Parts != 0 || l.store.StoredParts() == 0 {
		t.Errorf("while the read lasts: %+v %v, %d parts", res, e, l.store.StoredParts())
	}
	l.clock.add(16 * time.Minute)
	n := l.store.StoredParts()
	if res, e := l.Sweep(t.Context(), r.SweepOptions{DryRun: true}); e != nil || res.Parts != n || l.store.StoredParts() != n {
		t.Errorf("a dry run: %+v %v", res, e)
	}
	if res, e := l.Sweep(t.Context(), r.SweepOptions{}); e != nil || res.Parts != n || l.store.StoredParts() != 0 {
		t.Errorf("the sweep: %+v %v", res, e)
	}
}

func TestAWorkerStaysFreeForSmallJobs(t *testing.T) {
	l := newLarge(t, 1500, 5000, func(c *r.Config) {
		p := contractsim.DemoPrincipal()
		small := contractsim.Financial()
		small.SetClock(c.Now)
		small.Grant(contractsim.DemoOwner(p, contractsim.FinanceIntegration), contractsim.DefaultGrant())
		c.Connections = append(c.Connections, r.Connection{Tenant: p.Tenant, Integration: contractsim.FinanceIntegration, SourceTenant: "tenant_a", Adapter: small})
	})
	l.p.Integrations = append(l.p.Integrations, contractsim.FinanceIntegration)
	reading, goOn := make(chan struct{}), make(chan struct{})
	l.source.before = func(_ context.Context, n int) error {
		if n == 0 {
			close(reading)
			<-goOn
		}
		return nil
	}
	submit := func(q r.QuerySpec, key string) string {
		t.Helper()
		j, e := l.SubmitSnapshot(t.Context(), l.p, q, key)
		if e != nil {
			t.Fatal(e)
		}
		return j.ID
	}
	first, second, third := submit(contractsim.LinesQuery(), "one"), submit(contractsim.LinesQuery(), "two"), submit(contractsim.FinancialQuery(), "three")
	done := make(chan error)
	go func() { _, e := l.RunOne(t.Context()); done <- e }()
	<-reading
	state := func(id string) string {
		j, e := l.store.Job(t.Context(), l.p.Identity, id)
		if e != nil {
			t.Fatal(e)
		}
		return j.State
	}
	if ran, e := l.RunOne(t.Context()); !ran || e != nil || state(third) != "succeeded" || state(second) != "queued" {
		t.Errorf("beside a large job: ran %v, %v; the small one %s, the other large one %s", ran, e, state(third), state(second))
	}
	if ran, e := l.RunOne(t.Context()); ran || e != nil {
		t.Errorf("only a large job is left: ran %v, %v", ran, e)
	}
	close(goOn)
	if e := <-done; e != nil || state(first) != "succeeded" {
		t.Errorf("%v, %s", e, state(first))
	}
	if ran, e := l.RunOne(t.Context()); !ran || e != nil || state(second) != "succeeded" {
		t.Errorf("the place was not given back: ran %v, %v", ran, e)
	}
}

// tampered is a store that gives other bytes for a part.
type tampered struct {
	r.Repository
	change func([]byte) ([]byte, error)
}

func (s tampered) Part(ctx context.Context, i r.Identity, id string, n int) ([]byte, error) {
	b, e := s.Repository.Part(ctx, i, id, n)
	if e != nil {
		return nil, e
	}
	return s.change(b)
}

func TestAPartThatIsNotWhatTheSnapshotSaysIsNotServed(t *testing.T) {
	for name, change := range map[string]func([]byte) ([]byte, error){
		"another value": func(b []byte) ([]byte, error) { return []byte(strings.Replace(string(b), "12.34", "12.35", 1)), nil },
		"a row fewer": func(b []byte) ([]byte, error) {
			return []byte(string(b[:strings.LastIndex(string(b), ",[")]) + "]"), nil
		},
		"nothing": func([]byte) ([]byte, error) { return nil, nil },
		"gone":    func([]byte) ([]byte, error) { return nil, r.ErrNotFound },
	} {
		l := newLarge(t, 1500, 5000, func(c *r.Config) { c.Repository = tampered{c.Repository, change} })
		j := l.freeze(contractsim.LinesQuery(), "k")
		if _, e := l.Rows(t.Context(), l.p, j.SnapshotID, 10, ""); !errors.Is(e, r.ErrIntegrity) {
			t.Errorf("%s: %v", name, e)
		}
	}
}

func TestTheRowsOfLargeResultsHaveAQuota(t *testing.T) {
	l := newLarge(t, 1500, 5000, func(c *r.Config) { c.Quotas.StoredRows = 3000 })
	l.freeze(contractsim.LinesQuery(), "one")
	if j := l.freeze(contractsim.LinesQuery(), "two"); j.State != "succeeded" {
		t.Fatalf("%+v", j)
	}
	if _, e := l.SubmitSnapshot(t.Context(), l.p, contractsim.LinesQuery(), "three"); r.QuotaOf(e) != r.QuotaStoredRows {
		t.Errorf("with 3000 rows held: %v", e)
	}
	if _, e := l.SubmitSnapshot(t.Context(), l.p, contractsim.LinesQuery(), "two"); e != nil {
		t.Errorf("a replay is no new job: %v", e)
	}
	l.clock.add(16 * time.Minute)
	if _, e := l.SubmitSnapshot(t.Context(), l.p, contractsim.LinesQuery(), "three"); e != nil {
		t.Errorf("after their time: %v", e)
	}
	for _, n := range []int{-1, r.MaxStoredRows + 1} {
		if _, e := (r.Quotas{StoredRows: n}).Resolved(); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("a quota of %d: %v", n, e)
		}
	}
}

func TestTheRowsOfAKeptResultAreKeptWithIt(t *testing.T) {
	l := newLarge(t, 1500, 5000, nil)
	l.source.SetScopeLifetime(48 * time.Hour)
	j, e := l.SubmitKeptSnapshot(t.Context(), l.p, contractsim.LinesQuery(), "kept")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = l.RunOne(t.Context()); e != nil {
		t.Fatal(e)
	}
	l.clock.add(24 * time.Hour)
	if res, e := l.Sweep(t.Context(), r.SweepOptions{}); e != nil || res.Parts != 0 {
		t.Errorf("a day later: %+v %v", res, e)
	}
	if j, e = l.Job(t.Context(), l.p, j.ID); e != nil {
		t.Fatal(e)
	}
	if page, e := l.RowsFrom(t.Context(), l.p, j.SnapshotID, 100, 1400); e != nil || !reflect.DeepEqual(page.Rows, lines(1400, 1500)) {
		t.Errorf("a day later: %v", e)
	}
	l.clock.add(25 * time.Hour)
	if res, e := l.Sweep(t.Context(), r.SweepOptions{}); e != nil || res.Parts != 2 {
		t.Errorf("after its time: %+v %v", res, e)
	}
}

func TestLongRowsMakeShortPartsAndShortPages(t *testing.T) {
	// 60 KiB of each row's text, so that a part has 17 rows and a page of 100 would read six parts.
	l := newLarge(t, 0, 5000, nil)
	long := strings.Repeat("<", 4000) // six bytes each in the JSON of the store
	row := func(n int) []r.Cell {
		v := contractsim.LineAt(n)
		v[0] = r.Text(fmt.Sprintf("%05d", n) + long)
		return v
	}
	wide := &rowsOf{source: l.source, n: 300, row: row}
	s, e := r.NewService(r.Config{Repository: l.store, Connections: []r.Connection{{Tenant: l.p.Tenant, Integration: contractsim.LinesIntegration, SourceTenant: "tenant_a", Adapter: wide}}, CursorKey: []byte("01234567890123456789012345678901"), Now: l.clock.now})
	if e != nil {
		t.Fatal(e)
	}
	l.Service = s
	j := l.freeze(contractsim.LinesQuery(), "wide")
	if j.State != "succeeded" {
		t.Fatalf("%+v", j)
	}
	seen := 0
	for cursor, more := "", true; more; {
		page, e := l.Rows(t.Context(), l.p, j.SnapshotID, 100, cursor)
		if e != nil {
			t.Fatal(e)
		}
		if b, _ := json.Marshal(page.Rows); len(b) > 2*r.MaxPartBytes || len(page.Rows) == 0 || page.From != seen {
			t.Fatalf("a page of %d rows from %d (%d expected) has %d bytes", len(page.Rows), page.From, seen, len(b))
		}
		for i, got := range page.Rows {
			if !reflect.DeepEqual(got, row(seen+i)) {
				t.Fatalf("row %d is another", seen+i)
			}
		}
		seen, cursor = seen+len(page.Rows), page.NextCursor
		more = cursor != ""
	}
	if seen != 300 {
		t.Errorf("%d rows", seen)
	}
	q := contractsim.LinesQuery()
	q.Page.Limit = 100
	if v, e := l.Query(t.Context(), l.p, q); e != nil || v.Completeness != "preview" || len(v.Rows) == 0 || len(v.Rows) >= 100 {
		t.Errorf("a preview of long rows: %d, %s, %v", len(v.Rows), v.Completeness, e)
	}
}

// rowsOf is a source whose rows are a test's own, forty to a page.
type rowsOf struct {
	*source
	n   int
	row func(int) []r.Cell
}

func (s *rowsOf) ReadPage(ctx context.Context, sc r.SourceContext, p r.PreparedRead, cursor string, limit int) (r.SourcePage, error) {
	if e := s.AuthorizeCurrent(ctx, sc, p); e != nil {
		return r.SourcePage{}, e
	}
	start := 0
	if cursor != "" {
		if _, e := fmt.Sscanf(cursor, "%d", &start); e != nil {
			return r.SourcePage{}, r.ErrInvalid
		}
	}
	page := r.SourcePage{Ref: p.Ref, QueryHash: p.QueryHash, Watermark: p.Watermark, Totals: map[string]r.Cell{"line.pieces": r.Text("1"), "line.weight_kg": r.Text("1.000"), "line.charge": r.Text("1.00")}}
	for n := start; n < min(start+40, s.n); n++ {
		page.Rows = append(page.Rows, s.row(n))
	}
	if start+40 < s.n {
		page.NextCursor = fmt.Sprint(start + 40)
	}
	return page, nil
}
