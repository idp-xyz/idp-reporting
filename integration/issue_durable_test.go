package integration_test

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5/pgxpool"
	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/adapters/contractsim/pgsource"
	"idp.local/reporting/export/xlsx"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/postgres"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakePDFWriter struct{}

func (fakePDFWriter) Write(context.Context, r.Snapshot) ([]byte, error) {
	return []byte("%PDF-1.7 x"), nil
}

// stampIssuer answers with a PDF carrying the stamp and the issue time, from its request alone as
// the real issuer does (the same request gives the same bytes); it never touches a template store.
type stampIssuer struct {
	mu       sync.Mutex
	calls    int
	err      error  // Issue fails with it, after the product reserved a number
	checkErr error  // Check fails with it, before the product is asked
	hook     func() // runs inside the call: the world changes while the document renders
}

func (f *stampIssuer) Check(context.Context, r.Job, r.Snapshot) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.checkErr
}

func (f *stampIssuer) Issue(_ context.Context, req r.IssueRequest) (r.IssueResult, error) {
	f.mu.Lock()
	f.calls++
	err, hook := f.err, f.hook
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	if err != nil {
		return r.IssueResult{}, err
	}
	return r.IssueResult{PDF: []byte("%PDF-1.7\n" + req.Stamp + "\n" + req.At.Format(time.RFC3339) + "\n%%EOF"), Pages: 3}, nil
}

func issueDurableService(t *testing.T, v durableEnv, issuer r.Issuer) *r.Service {
	t.Helper()
	return issueDurableServiceOn(t, v, v.repo, issuer)
}

// issueDurableServiceOn is the service over another repository, one that wraps the store; the
// durable source implements the document authority of both integrations.
func issueDurableServiceOn(t *testing.T, v durableEnv, repo r.Repository, issuer r.Issuer) *r.Service {
	t.Helper()
	return issueDurableServiceAs(t, v, repo, issuer, v.source)
}

// issueDurableServiceAs is the service over a repository and an adapter of the test's own, which wrap the
// store and the durable source.
func issueDurableServiceAs(t *testing.T, v durableEnv, repo r.Repository, issuer r.Issuer, adapter r.Adapter) *r.Service {
	t.Helper()
	connections := []r.Connection{}
	for _, id := range []string{contractsim.FinanceIntegration, contractsim.ShipmentIntegration} {
		connections = append(connections, r.Connection{Tenant: v.p.Tenant, Integration: id, SourceTenant: "tenant_a", Adapter: adapter})
	}
	s, e := r.NewService(r.Config{Repository: repo, Connections: connections, CursorKey: []byte("01234567890123456789012345678901"), Writer: xlsx.Writer{}, Formats: map[string]r.WorkbookWriter{"pdf": fakePDFWriter{}}, Issuer: issuer})
	if e != nil {
		t.Fatal(e)
	}
	return s
}

const frozenTemplate = `{"schema_version":"1.0","kind":"document","binding":{"integration_id":"i","dataset":{"id":"d","version":"1"}},"elements":[]}`

func issueInput(snapshot string, row int) r.IssueInput {
	return r.IssueInput{TemplateID: strings.Repeat("a", 32), TemplateVersion: 1, Template: []byte(frozenTemplate), SnapshotID: snapshot, RowIndex: row}
}

// shortLease claims with a lease of two seconds whatever the worker asks for, and makes its first
// publications outlast it: a worker that lost its lease for real, to the store's own clock.
type shortLease struct {
	r.Repository
	mu   sync.Mutex
	slow int
}

func (w *shortLease) Claim(ctx context.Context, _ time.Duration) (*r.Claim, error) {
	return w.Repository.Claim(ctx, 2*time.Second)
}
func (w *shortLease) Publish(ctx context.Context, c r.Claim, p r.Publication) error {
	w.mu.Lock()
	slow := w.slow > 0
	if slow {
		w.slow--
	}
	w.mu.Unlock()
	if slow {
		time.Sleep(2200 * time.Millisecond)
	}
	return w.Repository.Publish(ctx, c, p)
}

// watchedProduct wraps the durable source as the product of a test: it tells what the platform's store holds
// for the job when the void arrives, can lose the answer to a confirmation after the product confirmed, and
// can stop the worker as the void is about to be delivered (runtime.Goexit stands for a crash).
type watchedProduct struct {
	*pgsource.Source
	mu          sync.Mutex
	loseConfirm bool
	crashAtVoid bool
	atVoid      func(jobID string)
	voids       []string
}

func (w *watchedProduct) ConfirmIssue(ctx context.Context, sc r.SourceContext, c r.IssueConfirmation) (r.IssueReceipt, error) {
	rc, e := w.Source.ConfirmIssue(ctx, sc, c)
	w.mu.Lock()
	lose := w.loseConfirm
	w.mu.Unlock()
	if e == nil && lose {
		return r.IssueReceipt{}, r.ErrUnavailable
	}
	return rc, e
}

func (w *watchedProduct) VoidIssue(ctx context.Context, sc r.SourceContext, jobID, reason string) error {
	w.mu.Lock()
	w.voids = append(w.voids, jobID)
	hook, crash := w.atVoid, w.crashAtVoid
	w.mu.Unlock()
	if hook != nil {
		hook(jobID)
	}
	if crash {
		runtime.Goexit()
	}
	return w.Source.VoidIssue(ctx, sc, jobID, reason)
}

// recordedFailures wraps the store: it keeps the codes of the failures recorded and resolved, and can delay
// a failure past the lease the claim was given (the slow worker of the reviewer's scenario).
type recordedFailures struct {
	r.Repository
	mu       sync.Mutex
	fails    []string
	resolves []string
	delay    time.Duration
}

func (w *recordedFailures) Fail(ctx context.Context, c r.Claim, code string) error {
	w.mu.Lock()
	w.fails = append(w.fails, code)
	delay := w.delay
	w.mu.Unlock()
	time.Sleep(delay)
	return w.Repository.Fail(ctx, c, code)
}

func (w *recordedFailures) ResolveFailure(ctx context.Context, c r.Claim, code string) error {
	w.mu.Lock()
	w.resolves = append(w.resolves, code)
	w.mu.Unlock()
	return w.Repository.ResolveFailure(ctx, c, code)
}

// expireBeforePublish lets the snapshot's source read run out, by the store's own clock, between the
// worker's last source check and the publication: it sets the job's source expiry one second into the
// past through the test's admin connection and then publishes for real. The claim keeps its lease.
type expireBeforePublish struct {
	r.Repository
	admin *pgxpool.Pool
}

func (w *expireBeforePublish) Publish(ctx context.Context, c r.Claim, p r.Publication) error {
	if _, e := w.admin.Exec(ctx, `UPDATE reporting_s01.jobs SET source_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, c.Job.ID); e != nil {
		return e
	}
	return w.Repository.Publish(ctx, c, p)
}

// productRecord is what the durable source holds for a job, by the job id.
func productRecord(t *testing.T, v durableEnv, id string) (contractsim.IssueRecord, bool) {
	t.Helper()
	rec, ok, e := v.source.IssueRecord(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	return rec, ok
}

// TestDurablePostgresIssues covers the issue kind on the PostgreSQL fixture under the source
// product's authority (S03-H), with the durable simulator as the product: its numbers per
// integration, the record with its two references, the void of a failed job and what happens when
// it cannot be delivered, a lost lease, cancellation, the listing, the v2→v4 fixture upgrade and
// tampering.
func TestDurablePostgresIssues(t *testing.T) {
	if os.Getenv("REPORTING_S01_TEST_DSN") == "" || os.Getenv("REPORTING_S01_SOURCE_DSN") == "" {
		if os.Getenv("REPORTING_S01_REQUIRE_PG") == "1" {
			t.Fatal("required platform/source PostgreSQL DSNs missing")
		}
		t.Skip("durable PostgreSQL gate not run: two isolated DB DSNs required")
	}
	ctx := context.Background()
	t.Run("numbers_records_and_listing", func(t *testing.T) {
		v := newDurable(t)
		issuer := &stampIssuer{}
		s := issueDurableService(t, v, issuer)
		snap := durableFreeze(t, durableEnv{s: s, repo: v.repo, source: v.source, p: v.p}, contractsim.FinancialQuery(), "snap")
		first, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 0), "one")
		// The job has no number: the product gives it when the worker prepares the document.
		if e != nil || first.Issue == nil || first.Issue.Number != "" {
			t.Fatal(first, e)
		}
		if _, held := productRecord(t, v, first.ID); held {
			t.Fatal("admission reached the product")
		}
		// A replay returns the same job; another input under the same key conflicts.
		if again, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 0), "one"); e != nil || again.ID != first.ID {
			t.Fatal(again, e)
		}
		if _, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 1), "one"); !errors.Is(e, r.ErrConflict) {
			t.Fatal("conflicting replay admitted", e)
		}
		second, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 1), "two")
		if e != nil {
			t.Fatal(e)
		}
		// A queued job is cancelled; it never reached the product and holds no number.
		if c, e := s.Cancel(ctx, v.p, second.ID); e != nil || c.State != "cancelled" || c.Issue.Number != "" {
			t.Fatal(c, e)
		}
		third, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 2), "three")
		if e != nil {
			t.Fatal(e)
		}
		// The worker issues the first job: the product's number, the file confirmed by its digest,
		// artifact and record in one transaction.
		if _, e = s.RunOne(ctx); e != nil {
			t.Fatal(e)
		}
		done, e := s.Job(ctx, v.p, first.ID)
		if e != nil || done.State != "succeeded" || done.ArtifactID == "" || done.Issue.Number != "AR-000001" {
			t.Fatal(done, e)
		}
		rec, e := v.repo.Issue(ctx, v.p.Identity, first.ID)
		if e != nil || rec.Number != "AR-000001" || rec.ArtifactID != done.ArtifactID || rec.Pages != 3 || rec.Stamp != r.IssueStamp("AR-000001", rec.IssuedAt, first.ID) || rec.IssuedAt.IsZero() || rec.ReservationRef == "" || rec.ConfirmationRef == "" || rec.ConfirmedAt.Before(rec.IssuedAt) {
			t.Fatalf("%+v %v", rec, e)
		}
		a, e := s.Download(ctx, v.p, done.ArtifactID)
		if e != nil || a.Issue != first.ID || a.SHA256 != rec.SHA256 || !strings.Contains(string(a.Content), rec.Stamp) {
			t.Fatal(a.Issue, e)
		}
		theirs, held := productRecord(t, v, first.ID)
		if !held || theirs.State != contractsim.IssueConfirmed || theirs.Number != "AR-000001" || theirs.SHA256 != a.SHA256 || theirs.Pages != 3 || theirs.Ref != rec.ReservationRef || theirs.ConfirmationRef != rec.ConfirmationRef || !theirs.ConfirmedAt.Equal(rec.ConfirmedAt) || !theirs.IssuedAt.Equal(rec.IssuedAt) {
			t.Fatalf("the product's record %+v against ours %+v", theirs, rec)
		}
		view, e := s.Issue(ctx, v.p, first.ID)
		if e != nil || view.Number != "AR-000001" || view.SHA256 != rec.SHA256 || view.Pages != 3 || view.IssuedAt != rec.IssuedAt.UTC().Format(time.RFC3339) || view.ReservationRef != rec.ReservationRef || view.ConfirmationRef != rec.ConfirmationRef || view.ConfirmedAt != rec.ConfirmedAt.UTC().Format(time.RFC3339) {
			t.Fatalf("%+v %v", view, e)
		}
		// The third job fails on the issuer's word, after the product reserved AR-000002 for it: the
		// reservation is voided under the job's error code, the job shows no number.
		issuer.mu.Lock()
		issuer.err = r.ErrUnpublished
		issuer.mu.Unlock()
		if _, e = s.RunOne(ctx); !errors.Is(e, r.ErrUnpublished) {
			t.Fatal(e)
		}
		voided, held := productRecord(t, v, third.ID)
		if !held || voided.State != contractsim.IssueVoid || voided.Reason != "TEMPLATE_NOT_PUBLISHED" || voided.Number != "AR-000002" {
			t.Fatalf("the product's record of the failed job: %+v %v", voided, held)
		}
		if _, held := productRecord(t, v, second.ID); held {
			t.Fatal("the cancelled job reached the product")
		}
		// A voided number stays voided: the next document is AR-000003. Another integration is
		// another product with its own numbers: SH-000001.
		issuer.mu.Lock()
		issuer.err = nil
		issuer.mu.Unlock()
		shipment := durableFreeze(t, durableEnv{s: s, repo: v.repo, source: v.source, p: v.p}, contractsim.ShipmentQuery(), "ship")
		fourth, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 0), "four")
		if e != nil {
			t.Fatal(e)
		}
		shipped, e := s.SubmitIssue(ctx, v.p, issueInput(shipment.SnapshotID, 0), "ship-issue")
		if e != nil {
			t.Fatal(e)
		}
		for range 2 {
			if _, e = s.RunOne(ctx); e != nil {
				t.Fatal(e)
			}
		}
		if got, e := s.Job(ctx, v.p, fourth.ID); e != nil || got.State != "succeeded" || got.Issue.Number != "AR-000003" {
			t.Fatalf("%+v %v", got, e)
		}
		if got, e := s.Job(ctx, v.p, shipped.ID); e != nil || got.State != "succeeded" || got.Issue.Number != "SH-000001" {
			t.Fatalf("%+v %v", got, e)
		}
		list, e := s.Issues(ctx, v.p, 10)
		if e != nil || len(list) != 5 || list[0].ID != shipped.ID || list[0].Number != "SH-000001" || list[1].ID != fourth.ID || list[1].Number != "AR-000003" || list[2].ID != third.ID || list[2].State != "failed" || list[2].ErrorCode != "TEMPLATE_NOT_PUBLISHED" || list[2].Number != "" || list[3].ID != second.ID || list[3].State != "cancelled" || list[3].Number != "" || list[4].ID != first.ID || list[4].Number != "AR-000001" || list[4].SHA256 != rec.SHA256 {
			t.Fatalf("%+v %v", list, e)
		}
		if list, e = s.Issues(ctx, v.p, 2); e != nil || len(list) != 2 || list[0].ID != shipped.ID {
			t.Fatalf("%+v %v", list, e)
		}
		// Another identity sees none of it.
		stranger := v.p
		stranger.Subject = "stranger"
		if list, e = s.Issues(ctx, stranger, 10); e != nil || len(list) != 0 {
			t.Fatal(list, e)
		}
		if _, e = v.repo.Issue(ctx, stranger.Identity, first.ID); !errors.Is(e, r.ErrNotFound) {
			t.Fatal("record visible to another subject", e)
		}
		// The listing is filtered by the principal's integrations before the limit: a shipment
		// issue does not push a finance issue off a page of one.
		finance := v.p
		finance.Integrations = []string{contractsim.FinanceIntegration}
		if list, e = s.Issues(ctx, finance, 1); e != nil || len(list) != 1 || list[0].ID != fourth.ID {
			t.Fatalf("%+v %v", list, e)
		}
		if list, e = s.Issues(ctx, v.p, 1); e != nil || len(list) != 1 || list[0].ID != shipped.ID || list[0].State != "succeeded" || list[0].Number != "SH-000001" {
			t.Fatalf("%+v %v", list, e)
		}
		// An export artifact is not an issue and never gets a number.
		ex := durableExport(t, durableEnv{s: s, repo: v.repo, source: v.source, p: v.p}, snap.SnapshotID, "export")
		if ex.Issue != nil {
			t.Fatal(ex)
		}
		if _, e = s.Issue(ctx, v.p, ex.ID); !errors.Is(e, r.ErrNotFound) {
			t.Fatal("export read as an issue", e)
		}
	})
	t.Run("concurrent_workers_take_distinct_consecutive_numbers_from_the_product", func(t *testing.T) {
		v := newDurable(t)
		s := issueDurableService(t, v, &stampIssuer{})
		snap := durableFreeze(t, durableEnv{s: s, repo: v.repo, source: v.source, p: v.p}, contractsim.FinancialQuery(), "snap")
		const n = 6
		ids := make([]string, n)
		for i := range n {
			j, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, i%3), "key-"+string(rune('a'+i)))
			if e != nil {
				t.Fatal(e)
			}
			ids[i] = j.ID
		}
		errs := make([]error, n)
		var wg sync.WaitGroup
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					ran, e := s.RunOne(ctx)
					if e != nil {
						errs[i] = e
						return
					}
					if !ran {
						return
					}
				}
			}()
		}
		wg.Wait()
		seen := map[string]bool{}
		for i := range n {
			if errs[i] != nil {
				t.Fatalf("worker %d: %v", i, errs[i])
			}
			got, e := s.Job(ctx, v.p, ids[i])
			if e != nil || got.State != "succeeded" || got.Issue.Number < "AR-000001" || got.Issue.Number > "AR-000006" || seen[got.Issue.Number] {
				t.Fatalf("job %d: %+v %v (seen %v)", i, got, e, seen)
			}
			seen[got.Issue.Number] = true
			if rec, held := productRecord(t, v, ids[i]); !held || rec.State != contractsim.IssueConfirmed || rec.Number != got.Issue.Number {
				t.Fatalf("the product's record of job %d: %+v %v", i, rec, held)
			}
		}
	})
	// A failed job voids at the product when the worker reached it (or an earlier attempt may
	// have), and calls nothing when it fails before; a void that cannot be delivered is
	// ISSUE_UNRECONCILED, with the reservation left at the product to be found by the job id.
	t.Run("failure_voids_at_the_product_and_unreconciled_when_it_cannot", func(t *testing.T) {
		v := newDurable(t)
		issuer := &stampIssuer{}
		s := issueDurableService(t, v, issuer)
		env := durableEnv{s: s, repo: v.repo, source: v.source, p: v.p}
		snap := durableFreeze(t, env, contractsim.FinancialQuery(), "snap")
		sc := sourceContext(v.p, contractsim.FinanceIntegration)
		// Before the product: the grant is revoked, the first attempt fails at the source check and
		// calls nothing at the product, which holds nothing for the job.
		before, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 0), "before")
		if e != nil {
			t.Fatal(e)
		}
		if e = v.source.Revoke(ctx, sc); e != nil {
			t.Fatal(e)
		}
		if _, e = s.RunOne(ctx); !errors.Is(e, r.ErrDenied) {
			t.Fatal(e)
		}
		if st, e := v.repo.Job(ctx, v.p.Identity, before.ID); e != nil || st.State != "failed" || st.ErrorCode != "AUTH_SCOPE_DENIED" || st.Generation != 1 {
			t.Fatalf("%+v %v", st, e)
		}
		if rec, held := productRecord(t, v, before.ID); held {
			t.Fatalf("the product holds %+v for a job that failed before reaching it", rec)
		}
		if e = v.source.SetGrant(ctx, sc, contractsim.DefaultGrant()); e != nil { // EnsureGrant would leave it revoked
			t.Fatal(e)
		}
		// The product refuses (its approval switch): AUTH_SCOPE_DENIED, nothing reserved, no number
		// used.
		if e = v.source.SetIssueRefused(ctx, contractsim.FinanceIntegration, "tenant_a", true); e != nil {
			t.Fatal(e)
		}
		refused, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 0), "refused")
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.RunOne(ctx); !errors.Is(e, r.ErrDenied) {
			t.Fatal(e)
		}
		if st, e := v.repo.Job(ctx, v.p.Identity, refused.ID); e != nil || st.State != "failed" || st.ErrorCode != "AUTH_SCOPE_DENIED" {
			t.Fatalf("%+v %v", st, e)
		}
		if rec, held := productRecord(t, v, refused.ID); held && rec.State != contractsim.IssueVoid {
			t.Fatalf("the product holds %+v for a refused job", rec)
		}
		if e = v.source.SetIssueRefused(ctx, contractsim.FinanceIntegration, "tenant_a", false); e != nil {
			t.Fatal(e)
		}
		// The issuer's check refuses (the template was withdrawn while the job waited): before the
		// product is asked, so nothing is reserved or voided and no number is spent.
		issuer.mu.Lock()
		issuer.checkErr = r.ErrUnpublished
		issuer.mu.Unlock()
		checked, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 0), "checked")
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.RunOne(ctx); !errors.Is(e, r.ErrUnpublished) {
			t.Fatal(e)
		}
		if st, e := v.repo.Job(ctx, v.p.Identity, checked.ID); e != nil || st.State != "failed" || st.ErrorCode != "TEMPLATE_NOT_PUBLISHED" || st.Generation != 1 {
			t.Fatalf("%+v %v", st, e)
		}
		if rec, held := productRecord(t, v, checked.ID); held {
			t.Fatalf("the product holds %+v for a job its issuer's check refused", rec)
		}
		issuer.mu.Lock()
		issuer.checkErr = nil
		issuer.mu.Unlock()
		// After the product: the render fails; the product voids what it reserved (AR-000001, the
		// first number given out: none was spent above) with the code as the reason.
		issuer.mu.Lock()
		issuer.err = r.ErrUnpublished
		issuer.mu.Unlock()
		after, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 1), "after")
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.RunOne(ctx); !errors.Is(e, r.ErrUnpublished) {
			t.Fatal(e)
		}
		if st, e := v.repo.Job(ctx, v.p.Identity, after.ID); e != nil || st.State != "failed" || st.ErrorCode != "TEMPLATE_NOT_PUBLISHED" {
			t.Fatalf("%+v %v", st, e)
		}
		if rec, held := productRecord(t, v, after.ID); !held || rec.State != contractsim.IssueVoid || rec.Reason != "TEMPLATE_NOT_PUBLISHED" || rec.Number != "AR-000001" {
			t.Fatalf("the product's record of the failed job: %+v %v", rec, held)
		}
		// The source goes unavailable while the document renders: the confirmation fails and so does
		// the void, so the job is ISSUE_UNRECONCILED and the product still holds the reservation.
		issuer.mu.Lock()
		issuer.err = nil
		issuer.hook = func() {
			if e := v.source.SetUnavailable(ctx, contractsim.FinanceIntegration, "tenant_a", true); e != nil {
				t.Error(e)
			}
		}
		issuer.mu.Unlock()
		stuck, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 2), "stuck")
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.RunOne(ctx); !errors.Is(e, r.ErrUnreconciled) {
			t.Fatal(e)
		}
		issuer.mu.Lock()
		issuer.hook = nil
		issuer.mu.Unlock()
		if e = v.source.SetUnavailable(ctx, contractsim.FinanceIntegration, "tenant_a", false); e != nil {
			t.Fatal(e)
		}
		if st, e := v.repo.Job(ctx, v.p.Identity, stuck.ID); e != nil || st.State != "failed" || st.ErrorCode != "ISSUE_UNRECONCILED" {
			t.Fatalf("%+v %v", st, e)
		}
		if rec, held := productRecord(t, v, stuck.ID); !held || rec.State != contractsim.IssueReserved || rec.Number != "AR-000002" {
			t.Fatalf("the reservation the product keeps for the unreconciled job: %+v %v", rec, held)
		}
		if got, e := s.Issue(ctx, v.p, stuck.ID); e != nil || got.State != "failed" || got.ErrorCode != "ISSUE_UNRECONCILED" || got.Number != "" {
			t.Fatalf("%+v %v", got, e)
		}
		// A second-generation claim voids even when it fails before reaching the product: a worker
		// took the job and vanished, an earlier attempt may have reserved. The source is unavailable
		// then, so this void cannot be delivered either.
		late, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 0), "late")
		if e != nil {
			t.Fatal(e)
		}
		crashed, e := v.repo.Claim(ctx, time.Second)
		if e != nil || crashed == nil || crashed.Job.ID != late.ID || crashed.Job.Generation != 1 {
			t.Fatal(crashed, e)
		}
		time.Sleep(1100 * time.Millisecond)
		if e = v.source.SetUnavailable(ctx, contractsim.FinanceIntegration, "tenant_a", true); e != nil {
			t.Fatal(e)
		}
		if _, e = s.RunOne(ctx); !errors.Is(e, r.ErrUnreconciled) || !errors.Is(e, r.ErrUnavailable) {
			t.Fatal(e)
		}
		if e = v.source.SetUnavailable(ctx, contractsim.FinanceIntegration, "tenant_a", false); e != nil {
			t.Fatal(e)
		}
		if st, e := v.repo.Job(ctx, v.p.Identity, late.ID); e != nil || st.State != "failed" || st.ErrorCode != "ISSUE_UNRECONCILED" || st.Generation != 2 {
			t.Fatalf("%+v %v", st, e)
		}
	})
	// A worker whose lease ends for real (the store's clock) while it publishes loses the job without
	// voiding anything: the next claim reuses the product's reservation, renders the same bytes,
	// has them confirmed again (idempotently) and publishes.
	t.Run("lost_lease_does_not_void_and_the_next_claim_confirms_again", func(t *testing.T) {
		v := newDurable(t)
		issuer := &stampIssuer{}
		wrapper := &shortLease{Repository: v.repo}
		s := issueDurableServiceOn(t, v, wrapper, issuer)
		snap := durableFreeze(t, durableEnv{s: s, repo: v.repo, source: v.source, p: v.p}, contractsim.FinancialQuery(), "snap")
		j, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 1), "one")
		if e != nil {
			t.Fatal(e)
		}
		wrapper.slow = 1
		if ran, e := s.RunOne(ctx); !ran || !errors.Is(e, r.ErrLease) {
			t.Fatal(ran, e)
		}
		if st, e := v.repo.Job(ctx, v.p.Identity, j.ID); e != nil || st.State != "running" || st.Generation != 1 {
			t.Fatalf("a lost lease finished or failed the job: %+v %v", st, e)
		}
		confirmed, held := productRecord(t, v, j.ID)
		if !held || confirmed.State != contractsim.IssueConfirmed || confirmed.Number != "AR-000001" {
			t.Fatalf("the first worker's file was confirmed and must stay so: %+v %v", confirmed, held)
		}
		if ran, e := s.RunOne(ctx); !ran || e != nil {
			t.Fatal(ran, e)
		}
		st, e := v.repo.Job(ctx, v.p.Identity, j.ID)
		if e != nil || st.State != "succeeded" || st.Generation != 2 {
			t.Fatalf("%+v %v", st, e)
		}
		rec, e := v.repo.Issue(ctx, v.p.Identity, j.ID)
		after, held := productRecord(t, v, j.ID)
		if e != nil || !held || after.State != contractsim.IssueConfirmed || after.Number != "AR-000001" || after.Ref != confirmed.Ref || after.ConfirmationRef != confirmed.ConfirmationRef || rec.Number != "AR-000001" || rec.ReservationRef != confirmed.Ref || rec.ConfirmationRef != confirmed.ConfirmationRef || !rec.ConfirmedAt.Equal(confirmed.ConfirmedAt) {
			t.Fatalf("%+v %+v %v", rec, after, e)
		}
		a, e := s.Download(ctx, v.p, st.ArtifactID)
		if e != nil || a.SHA256 != after.SHA256 {
			t.Fatal("the file confirmed is not the file published", e)
		}
		// No number was spent on the second claim.
		next, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 2), "two")
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.RunOne(ctx); e != nil {
			t.Fatal(e)
		}
		if got, e := s.Job(ctx, v.p, next.ID); e != nil || got.Issue.Number != "AR-000002" {
			t.Fatalf("%+v %v", got, e)
		}
	})
	// The snapshot's source read runs out by the store's clock after the worker's last check and before
	// the publication, while the lease is good: the claim has lost nothing, so the publication is
	// denied (as in the memory store) and not answered "lease lost". The worker then voids what the
	// product confirmed and fails the job AUTH_SCOPE_DENIED, with no record on the platform.
	t.Run("an_expired_source_at_publication_is_denied_and_voided_not_a_lost_lease", func(t *testing.T) {
		v := newDurable(t)
		admin, e := pgxpool.New(ctx, os.Getenv("REPORTING_S01_TEST_DSN"))
		if e != nil {
			t.Fatal("platform fixture admin unavailable")
		}
		defer admin.Close()
		snap := durableFreeze(t, v, contractsim.FinancialQuery(), "snap") // frozen through the plain service
		s := issueDurableServiceOn(t, v, &expireBeforePublish{Repository: v.repo, admin: admin}, &stampIssuer{})
		j, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 1), "one")
		if e != nil {
			t.Fatal(e)
		}
		if ran, e := s.RunOne(ctx); !ran || !errors.Is(e, r.ErrDenied) || errors.Is(e, r.ErrLease) {
			t.Fatal(ran, e)
		}
		if st, e := v.repo.Job(ctx, v.p.Identity, j.ID); e != nil || st.State != "failed" || st.ErrorCode != "AUTH_SCOPE_DENIED" || st.Generation != 1 || st.ArtifactID != "" {
			t.Fatalf("the job: %+v %v; want failed with AUTH_SCOPE_DENIED", st, e)
		}
		if _, e := v.repo.Issue(ctx, v.p.Identity, j.ID); !errors.Is(e, r.ErrNotFound) {
			t.Fatal("a record exists for a job that failed", e)
		}
		var assets int
		if e := admin.QueryRow(ctx, `SELECT count(*) FROM reporting_s01.assets WHERE kind IN ('artifact','issue')`).Scan(&assets); e != nil || assets != 0 {
			t.Fatalf("the failed publication left %d assets behind: %v", assets, e)
		}
		if rec, held := productRecord(t, v, j.ID); !held || rec.State != contractsim.IssueVoid || rec.Reason != "AUTH_SCOPE_DENIED" || rec.Number != "AR-000001" || rec.SHA256 == "" {
			t.Fatalf("the product's record of the job: %+v %v; want the confirmed file voided", rec, held)
		}
	})
	// When the lease is lost for real and the source read has expired too, the lease is what was lost:
	// another worker may hold the job, so nothing is voided and the job is not failed.
	t.Run("a_lost_lease_wins_over_an_expired_source", func(t *testing.T) {
		v := newDurable(t)
		admin, e := pgxpool.New(ctx, os.Getenv("REPORTING_S01_TEST_DSN"))
		if e != nil {
			t.Fatal("platform fixture admin unavailable")
		}
		defer admin.Close()
		snap := durableFreeze(t, v, contractsim.FinancialQuery(), "snap") // frozen through the plain service
		slow := &shortLease{Repository: v.repo}
		s := issueDurableServiceOn(t, v, &expireBeforePublish{Repository: slow, admin: admin}, &stampIssuer{})
		j, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 1), "one")
		if e != nil {
			t.Fatal(e)
		}
		slow.slow = 1 // only the issue's publication outlasts its lease
		if ran, e := s.RunOne(ctx); !ran || !errors.Is(e, r.ErrLease) || errors.Is(e, r.ErrDenied) {
			t.Fatal(ran, e)
		}
		if st, e := v.repo.Job(ctx, v.p.Identity, j.ID); e != nil || st.State != "running" || st.Generation != 1 {
			t.Fatalf("a lost lease finished or failed the job: %+v %v", st, e)
		}
		if rec, held := productRecord(t, v, j.ID); !held || rec.State != contractsim.IssueConfirmed {
			t.Fatalf("a lost lease voided at the product: %+v %v", rec, held)
		}
	})
	// The failure is recorded before the void is asked for, and resolved to the job's own code after it
	// succeeded; a worker that vanishes between the two leaves the job ISSUE_UNRECONCILED, with the product
	// still holding the reservation, and nobody claims the job again.
	t.Run("failure_is_recorded_before_the_void_and_resolved_after_and_a_crash_between_leaves_it_unreconciled", func(t *testing.T) {
		v := newDurable(t)
		issuer := &stampIssuer{err: r.ErrUnpublished}
		product := &watchedProduct{Source: v.source}
		store := &recordedFailures{Repository: v.repo}
		s := issueDurableServiceAs(t, v, store, issuer, product)
		snap := durableFreeze(t, durableEnv{s: s, repo: v.repo, source: v.source, p: v.p}, contractsim.FinancialQuery(), "snap")
		j, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 0), "one")
		if e != nil {
			t.Fatal(e)
		}
		var atVoid r.Job
		product.atVoid = func(id string) {
			st, e := v.repo.Job(ctx, v.p.Identity, id)
			if e != nil {
				t.Error(e)
			}
			atVoid = st
		}
		if _, e = s.RunOne(ctx); !errors.Is(e, r.ErrUnpublished) || errors.Is(e, r.ErrUnreconciled) {
			t.Fatal(e)
		}
		if atVoid.State != "failed" || atVoid.ErrorCode != "ISSUE_UNRECONCILED" || atVoid.Generation != 1 {
			t.Fatalf("when the product was told to void, the job was %+v; want failed, ISSUE_UNRECONCILED", atVoid)
		}
		if st, e := v.repo.Job(ctx, v.p.Identity, j.ID); e != nil || st.State != "failed" || st.ErrorCode != "TEMPLATE_NOT_PUBLISHED" || st.Generation != 1 || !st.LeaseUntil.IsZero() {
			t.Fatalf("the void succeeded and the job is %+v %v; want failed with its own code", st, e)
		}
		if len(store.fails) != 1 || store.fails[0] != "ISSUE_UNRECONCILED" || len(store.resolves) != 1 || store.resolves[0] != "TEMPLATE_NOT_PUBLISHED" {
			t.Fatalf("failed with %v, resolved to %v", store.fails, store.resolves)
		}
		if rec, held := productRecord(t, v, j.ID); !held || rec.State != contractsim.IssueVoid || rec.Reason != "TEMPLATE_NOT_PUBLISHED" {
			t.Fatalf("the product's record: %+v %v", rec, held)
		}
		// The worker vanishes once the failure is recorded.
		crashed, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 1), "two")
		if e != nil {
			t.Fatal(e)
		}
		product.mu.Lock()
		product.atVoid, product.crashAtVoid = nil, true
		product.mu.Unlock()
		finished := make(chan bool, 1)
		go func() {
			ok := false
			defer func() { finished <- ok }()
			_, _ = s.RunOne(ctx)
			ok = true
		}()
		if <-finished {
			t.Fatal("the worker survived the crash")
		}
		if st, e := v.repo.Job(ctx, v.p.Identity, crashed.ID); e != nil || st.State != "failed" || st.ErrorCode != "ISSUE_UNRECONCILED" || st.Generation != 1 {
			t.Fatalf("%+v %v; want failed, ISSUE_UNRECONCILED", st, e)
		}
		if rec, held := productRecord(t, v, crashed.ID); !held || rec.State != contractsim.IssueReserved {
			t.Fatalf("the reservation the product keeps for the job: %+v %v", rec, held)
		}
		product.mu.Lock()
		product.crashAtVoid = false
		product.mu.Unlock()
		if ran, e := s.RunOne(ctx); ran || e != nil {
			t.Fatal("a failed job was claimed again", ran, e)
		}
	})
	// The reviewer's scenario, on the store's own clock: the product confirmed but its answer was lost, and the
	// worker is slow, so its failure is recorded after its lease ran out. The store refuses it (nothing is
	// voided), the next worker claims the job, has the confirmation answered again and publishes: the
	// number that was published is never voided.
	t.Run("a_failure_recorded_after_the_lease_never_voids_a_published_number", func(t *testing.T) {
		v := newDurable(t)
		product := &watchedProduct{Source: v.source, loseConfirm: true}
		store := &recordedFailures{Repository: &shortLease{Repository: v.repo}, delay: 2200 * time.Millisecond}
		s := issueDurableServiceAs(t, v, store, &stampIssuer{}, product)
		snap := durableFreeze(t, durableEnv{s: s, repo: v.repo, source: v.source, p: v.p}, contractsim.FinancialQuery(), "snap")
		j, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 1), "one")
		if e != nil {
			t.Fatal(e)
		}
		if ran, e := s.RunOne(ctx); !ran || !errors.Is(e, r.ErrUnavailable) || errors.Is(e, r.ErrUnreconciled) {
			t.Fatal(ran, e)
		}
		if len(product.voids) != 0 {
			t.Fatalf("a failure that was recorded after the lease was voided: %v", product.voids)
		}
		if st, e := v.repo.Job(ctx, v.p.Identity, j.ID); e != nil || st.State != "running" || st.Generation != 1 || st.ErrorCode != "" {
			t.Fatalf("%+v %v; want it left to its lease", st, e)
		}
		confirmed, held := productRecord(t, v, j.ID)
		if !held || confirmed.State != contractsim.IssueConfirmed {
			t.Fatalf("%+v %v", confirmed, held)
		}
		// Worker 2.
		product.mu.Lock()
		product.loseConfirm = false
		product.mu.Unlock()
		store.mu.Lock()
		store.delay = 0
		store.mu.Unlock()
		if ran, e := s.RunOne(ctx); !ran || e != nil {
			t.Fatal(ran, e)
		}
		st, e := v.repo.Job(ctx, v.p.Identity, j.ID)
		if e != nil || st.State != "succeeded" || st.Generation != 2 {
			t.Fatalf("%+v %v", st, e)
		}
		after, held := productRecord(t, v, j.ID)
		a, e := s.Download(ctx, v.p, st.ArtifactID)
		if e != nil || !held || after.State != contractsim.IssueConfirmed || after.Number != "AR-000001" || after.SHA256 != a.SHA256 || after.ConfirmationRef != confirmed.ConfirmationRef || len(product.voids) != 0 {
			t.Fatalf("the product's record %+v (held %v), the file %v, voids %v", after, held, e, product.voids)
		}
	})
	// An issue job is cancelled only while queued; a running one is returned unchanged, with its
	// lease. Another kind is cancelled while running, as before.
	t.Run("a_running_issue_job_is_not_cancelled", func(t *testing.T) {
		v := newDurable(t)
		s := issueDurableService(t, v, &stampIssuer{})
		snap := durableFreeze(t, durableEnv{s: s, repo: v.repo, source: v.source, p: v.p}, contractsim.FinancialQuery(), "snap")
		queued, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 0), "queued")
		if e != nil {
			t.Fatal(e)
		}
		if c, e := s.Cancel(ctx, v.p, queued.ID); e != nil || c.State != "cancelled" {
			t.Fatal(c, e)
		}
		running, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 1), "running")
		if e != nil {
			t.Fatal(e)
		}
		claim, e := v.repo.Claim(ctx, time.Minute)
		if e != nil || claim == nil || claim.Job.ID != running.ID {
			t.Fatal(claim, e)
		}
		c, e := s.Cancel(ctx, v.p, running.ID)
		if e != nil || c.State != "running" || c.Kind != "issue" {
			t.Fatal("a running issue job was cancelled", c, e)
		}
		if st, e := v.repo.Job(ctx, v.p.Identity, running.ID); e != nil || st.State != "running" || st.Generation != 1 || st.LeaseUntil.IsZero() {
			t.Fatalf("%+v %v", st, e)
		}
		other, e := s.SubmitSnapshot(ctx, v.p, contractsim.ShipmentQuery(), "other")
		if e != nil {
			t.Fatal(e)
		}
		if claim, e = v.repo.Claim(ctx, time.Minute); e != nil || claim == nil || claim.Job.ID != other.ID {
			t.Fatal(claim, e)
		}
		if c, e = s.Cancel(ctx, v.p, other.ID); e != nil || c.State != "cancelled" {
			t.Fatal("a running snapshot job was not cancelled", c, e)
		}
	})
	// A ledger at version 2 (an S04-A database taken down to 2): the upgrade keeps an export
	// artifact and adds the issue kind. The pre-ledger v2 database is the migrate test's legacy case.
	t.Run("fixture_v2_upgrade_adds_issues_and_keeps_assets", func(t *testing.T) {
		v := newDurable(t)
		s := issueDurableService(t, v, &stampIssuer{})
		env := durableEnv{s: s, repo: v.repo, source: v.source, p: v.p}
		snap := durableFreeze(t, env, contractsim.FinancialQuery(), "snap")
		ex := durableExport(t, env, snap.SnapshotID, "export")
		before, e := s.Download(ctx, v.p, ex.ArtifactID)
		if e != nil {
			t.Fatal(e)
		}
		v.repo.Close()
		p := fixtureAdmin(t)
		// What 005, 006 (S04-B) and 007 (S04-C: the policies) added goes too: the upgrade backfills the expiry column from the payloads, and the download after it
		// is what checks that the backfilled column equals the payload's expiry as the store wrote it.
		if _, e = p.Exec(ctx, `DELETE FROM reporting_s01.schema_migrations WHERE version>2;
DROP POLICY identity ON reporting_s01.jobs; DROP POLICY worker ON reporting_s01.jobs; DROP POLICY identity ON reporting_s01.assets; DROP POLICY worker ON reporting_s01.assets;
ALTER TABLE reporting_s01.jobs DISABLE ROW LEVEL SECURITY; ALTER TABLE reporting_s01.assets DISABLE ROW LEVEL SECURITY;
ALTER TABLE reporting_s01.jobs DROP COLUMN IF EXISTS batch;DROP TABLE IF EXISTS reporting_s01.fills;DROP TABLE IF EXISTS reporting_s01.label_images;DROP TABLE IF EXISTS reporting_s01.label_messages;DROP TABLE IF EXISTS reporting_s01.label_releases;DROP TABLE IF EXISTS reporting_s01.label_versions;DROP TABLE IF EXISTS reporting_s01.labels;DROP TABLE IF EXISTS reporting_s01.erasures;DROP TABLE IF EXISTS reporting_s01.asset_parts;DROP TABLE IF EXISTS reporting_s01.file_releases;DROP TABLE IF EXISTS reporting_s01.file_versions;DROP TABLE IF EXISTS reporting_s01.files;DROP TABLE IF EXISTS reporting_s01.dataset_releases;DROP TABLE IF EXISTS reporting_s01.dataset_versions;DROP TABLE IF EXISTS reporting_s01.datasets;DROP TABLE IF EXISTS reporting_s01.direct_reads;DROP TABLE IF EXISTS reporting_s01.report_releases;DROP TABLE IF EXISTS reporting_s01.report_versions;DROP TABLE IF EXISTS reporting_s01.reports;DROP TABLE IF EXISTS reporting_s01.issue_cancellations;DROP TABLE IF EXISTS reporting_s01.schedule_runs;DROP TABLE IF EXISTS reporting_s01.schedules;DROP TABLE IF EXISTS reporting_s01.audit_events;DROP TABLE IF EXISTS reporting_s01.designs;DROP TABLE reporting_s01.sweeps;
DROP INDEX reporting_s01.assets_expires_at;
ALTER TABLE reporting_s01.assets DROP COLUMN expires_at;
ALTER TABLE reporting_s01.jobs DROP CONSTRAINT jobs_kind_check;
ALTER TABLE reporting_s01.jobs ADD CONSTRAINT jobs_kind_check CHECK(kind IN ('snapshot','export'));
ALTER TABLE reporting_s01.assets DROP CONSTRAINT assets_kind_check;
ALTER TABLE reporting_s01.assets ADD CONSTRAINT assets_kind_check CHECK(kind IN ('snapshot','artifact'));
UPDATE reporting_s01.profile SET version=2 WHERE singleton;`); e != nil {
			t.Fatal(e)
		}
		bad, e := postgres.Open(ctx, os.Getenv("REPORTING_S01_TEST_DSN"), false)
		if bad != nil {
			bad.Close()
		}
		mustError(t, e, r.ErrDenied)
		reopened, e := postgres.Open(ctx, os.Getenv("REPORTING_S01_TEST_DSN"), true)
		if e != nil {
			t.Fatal(e)
		}
		defer reopened.Close()
		v.repo = reopened
		s = issueDurableService(t, v, &stampIssuer{})
		after, e := s.Download(ctx, v.p, ex.ArtifactID)
		if e != nil || after.SHA256 != before.SHA256 {
			t.Fatal(e)
		}
		j, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 0), "one")
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.RunOne(ctx); e != nil {
			t.Fatal(e)
		}
		if rec, e := reopened.Issue(ctx, v.p.Identity, j.ID); e != nil || rec.Number != "AR-000001" {
			t.Fatal(rec, e)
		}
	})
	t.Run("tampered_record_or_job_is_integrity_failure", func(t *testing.T) {
		v := newDurable(t)
		s := issueDurableService(t, v, &stampIssuer{})
		env := durableEnv{s: s, repo: v.repo, source: v.source, p: v.p}
		snap := durableFreeze(t, env, contractsim.FinancialQuery(), "snap")
		j, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 0), "one")
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.RunOne(ctx); e != nil {
			t.Fatal(e)
		}
		if _, e = s.Issue(ctx, v.p, j.ID); e != nil {
			t.Fatal(e)
		}
		p := fixtureAdmin(t)
		// The record's number changed with its digest recomputed: the stamp no longer matches.
		for _, sql := range []string{`UPDATE reporting_s01.assets SET data=jsonb_set(data,'{Number}','"AR-000007"') WHERE id=$1 AND kind='issue'`, `UPDATE reporting_s01.assets SET data_sha256=encode(sha256(convert_to(data::text,'UTF8')),'hex') WHERE id=$1 AND kind='issue'`} {
			if _, e = p.Exec(ctx, sql, j.ID); e != nil {
				t.Fatal(e)
			}
		}
		_, e = s.Issue(ctx, v.p, j.ID)
		mustError(t, e, r.ErrIntegrity)
		// The record restored but naming another row: consistent with its own stamp, yet not
		// with the job, which the service cross-checks.
		for _, sql := range []string{`UPDATE reporting_s01.assets SET data=jsonb_set(jsonb_set(data,'{Number}','"AR-000001"'),'{RowIndex}','5') WHERE id=$1 AND kind='issue'`, `UPDATE reporting_s01.assets SET data_sha256=encode(sha256(convert_to(data::text,'UTF8')),'hex') WHERE id=$1 AND kind='issue'`} {
			if _, e = p.Exec(ctx, sql, j.ID); e != nil {
				t.Fatal(e)
			}
		}
		_, e = s.Issue(ctx, v.p, j.ID)
		mustError(t, e, r.ErrIntegrity)
		// The job's frozen template changed with the payload digest recomputed, but without the template's own
		// digest, which the request hash and the job's fields bind: the stored job is corrupt.
		for _, sql := range []string{`UPDATE reporting_s01.jobs SET data=jsonb_set(data,'{Template}',to_jsonb('{"schema_version":"1.1"}'::text)) WHERE id=$1`, `UPDATE reporting_s01.jobs SET data_sha256=encode(sha256(convert_to(data::text,'UTF8')),'hex') WHERE id=$1`} {
			if _, e = p.Exec(ctx, sql, j.ID); e != nil {
				t.Fatal(e)
			}
		}
		_, e = v.repo.Job(ctx, v.p.Identity, j.ID)
		mustError(t, e, r.ErrIntegrity)
		_, e = s.Job(ctx, v.p, j.ID)
		mustError(t, e, r.ErrIntegrity)
		_, e = s.Issues(ctx, v.p, 10)
		mustError(t, e, r.ErrIntegrity)
		// Restored (the same text, the digest recomputed again), the job reads again.
		for _, sql := range []string{`UPDATE reporting_s01.jobs SET data=jsonb_set(data,'{Template}',to_jsonb($2::text)) WHERE id=$1`, `UPDATE reporting_s01.jobs SET data_sha256=encode(sha256(convert_to(data::text,'UTF8')),'hex') WHERE id=$1`} {
			args := []any{j.ID}
			if strings.Contains(sql, "$2") {
				args = append(args, frozenTemplate)
			}
			if _, e = p.Exec(ctx, sql, args...); e != nil {
				t.Fatal(e)
			}
		}
		if _, e = v.repo.Job(ctx, v.p.Identity, j.ID); e != nil {
			t.Fatal("the restored job does not read:", e)
		}
		// The row index changed without the payload digest recomputed: the stored job is corrupt.
		if _, e = p.Exec(ctx, `UPDATE reporting_s01.jobs SET data=jsonb_set(data,'{RowIndex}','2') WHERE id=$1`, j.ID); e != nil {
			t.Fatal(e)
		}
		_, e = v.repo.Job(ctx, v.p.Identity, j.ID)
		mustError(t, e, r.ErrIntegrity)
		_, e = s.Job(ctx, v.p, j.ID)
		mustError(t, e, r.ErrIntegrity)
		_, e = s.Issues(ctx, v.p, 10)
		mustError(t, e, r.ErrIntegrity)
	})
	t.Run("download_requires_the_record_to_name_the_artifact", func(t *testing.T) {
		v := newDurable(t)
		s := issueDurableService(t, v, &stampIssuer{})
		env := durableEnv{s: s, repo: v.repo, source: v.source, p: v.p}
		snap := durableFreeze(t, env, contractsim.FinancialQuery(), "snap")
		j, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 0), "one")
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.RunOne(ctx); e != nil {
			t.Fatal(e)
		}
		done, e := s.Job(ctx, v.p, j.ID)
		if e != nil {
			t.Fatal(e)
		}
		// The artifact rewritten consistently (content, digest and row digest): it is no longer
		// the PDF the record names, so it is not served as issued.
		p := fixtureAdmin(t)
		for _, sql := range []string{`UPDATE reporting_s01.assets SET data=jsonb_set(jsonb_set(data,'{Content}',to_jsonb(encode('%PDF-1.7 other','base64'))),'{SHA256}',to_jsonb(encode(sha256('%PDF-1.7 other'::bytea),'hex'))) WHERE id=$1 AND kind='artifact'`, `UPDATE reporting_s01.assets SET data_sha256=encode(sha256(convert_to(data::text,'UTF8')),'hex') WHERE id=$1 AND kind='artifact'`} {
			if _, e = p.Exec(ctx, sql, done.ArtifactID); e != nil {
				t.Fatal(e)
			}
		}
		_, e = s.Download(ctx, v.p, done.ArtifactID)
		mustError(t, e, r.ErrIntegrity)
		_, e = s.Job(ctx, v.p, j.ID)
		mustError(t, e, r.ErrIntegrity)
		// The artifact rewritten consistently and no longer claiming the record: it downloads
		// as an export would, but the issue job's view, which checks both directions, refuses.
		for _, sql := range []string{`UPDATE reporting_s01.assets SET data=data - 'Issue' WHERE id=$1 AND kind='artifact'`, `UPDATE reporting_s01.assets SET data_sha256=encode(sha256(convert_to(data::text,'UTF8')),'hex') WHERE id=$1 AND kind='artifact'`} {
			if _, e = p.Exec(ctx, sql, done.ArtifactID); e != nil {
				t.Fatal(e)
			}
		}
		_, e = s.Job(ctx, v.p, j.ID)
		mustError(t, e, r.ErrIntegrity)
	})
	t.Run("missing_record_of_a_succeeded_job_is_integrity_failure", func(t *testing.T) {
		v := newDurable(t)
		s := issueDurableService(t, v, &stampIssuer{})
		env := durableEnv{s: s, repo: v.repo, source: v.source, p: v.p}
		snap := durableFreeze(t, env, contractsim.FinancialQuery(), "snap")
		j, e := s.SubmitIssue(ctx, v.p, issueInput(snap.SnapshotID, 0), "one")
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.RunOne(ctx); e != nil {
			t.Fatal(e)
		}
		done, e := s.Job(ctx, v.p, j.ID)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = fixtureAdmin(t).Exec(ctx, `DELETE FROM reporting_s01.assets WHERE id=$1 AND kind='issue'`, j.ID); e != nil {
			t.Fatal(e)
		}
		for name, read := range map[string]func() error{
			"record":   func() error { _, e := s.Issue(ctx, v.p, j.ID); return e },
			"listing":  func() error { _, e := s.Issues(ctx, v.p, 10); return e },
			"job":      func() error { _, e := s.Job(ctx, v.p, j.ID); return e },
			"download": func() error { _, e := s.Download(ctx, v.p, done.ArtifactID); return e },
		} {
			if e := read(); !errors.Is(e, r.ErrIntegrity) {
				t.Errorf("%s with the record missing: %v; want integrity failure", name, e)
			}
		}
	})
	// Issue by group (S03-K), in issue_group_durable_test.go.
	t.Run("issue_by_group", durableGroupIssues)
	t.Run("restore_against_a_product_that_confirmed_after_the_backup", func(t *testing.T) { restoreIssue(t, newDurable(t)) })
}
