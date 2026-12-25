package integration_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/internal/capacity"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/postgres"
)

// The label of a batch of issues in the stores (S24-B, docs/S24B_SCOPE.md, ADR 0025 decisions 7 and 9): one contract for the memory
// store and the PostgreSQL store (runContract, runRetentionContract), the bound of a batch under admissions made side by side on both
// (runBatchBound), and what only PostgreSQL has: the migration, the plans of the two statements that find jobs by a label, and the
// row-level security that keeps a label to its identity (migrate_test.go, plan_test.go, rls_test.go).

// labelledIssue is an issue job of the owner over the frozen read, for one row, under the label of a batch ("" for none), as the service
// makes one: the request its key binds includes the label. The owner need not be the snapshot's: a repository keeps what it is given
// under the owner it is given.
func labelledIssue(stored r.Snapshot, owner r.Owner, key string, row int, batch string) r.Job {
	sum := sha256.Sum256([]byte(frozenTemplate))
	templateID, digest := strings.Repeat("a", 32), hex.EncodeToString(sum[:])
	prepared := stored.Prepared
	prepared.Context.Owner = owner
	return r.Job{ID: r.NewID(), Owner: owner, Kind: "issue", State: "queued", Key: key, RequestHash: r.IssueBatchRequestHash(r.IssueRequestHash(templateID, 1, digest, stored.ID, row), batch),
		Query: stored.Query, Prepared: prepared, SnapshotID: stored.ID, Format: "pdf", TemplateID: templateID, TemplateVersion: 1, TemplateSHA256: digest, Template: frozenTemplate, RowIndex: row, Batch: batch}
}

// batchContract is what both stores do with the label of a batch (reporting.Job.Batch): an issue job keeps the label it was admitted
// with through every state; its key binds the label; the listing of an identity's jobs is narrowed by it and paged; nothing but an
// issue job carries one; and a label names nothing but the jobs that carry it, so that two identities that use the same label have a
// batch each.
func batchContract(t *testing.T, v environment) {
	ctx := context.Background()
	repo, me := v.repo, v.p.Identity
	snap := freeze(t, v, contractsim.FinancialQuery(), "snap")
	stored, e := repo.Snapshot(ctx, me, snap.SnapshotID)
	if e != nil {
		t.Fatal(e)
	}
	one, two, unused := strings.Repeat("b1", 16), strings.Repeat("b2", 16), strings.Repeat("b3", 16)
	colleague, elsewhere := stored.Owner, stored.Owner
	colleague.Subject = "a_colleague"
	elsewhere.Tenant = "another_tenant"
	admit := func(owner r.Owner, key string, row int, batch string) r.Job {
		t.Helper()
		j := labelledIssue(stored, owner, key, row, batch)
		got, e := repo.Admit(ctx, j, r.Quotas{})
		if e != nil || got.ID != j.ID || got.Batch != batch || got.State != "queued" || got.RequestHash != j.RequestHash {
			t.Fatalf("admitting %q under the label %q: %+v %v", key, batch, got, e)
		}
		return got
	}
	// In the order of admission. The colleague and the other tenant use the same label, and the same keys, as the first identity.
	a1 := admit(stored.Owner, "a1", 0, one)
	plain := admit(stored.Owner, "plain", 0, "")
	a2 := admit(stored.Owner, "a2", 1, one)
	b1 := admit(stored.Owner, "b1", 0, two)
	theirs1 := admit(colleague, "a1", 0, one)
	a3 := admit(stored.Owner, "a3", 2, one)
	theirs2 := admit(colleague, "a2", 1, one)
	foreign := admit(elsewhere, "a1", 0, one)
	both := []string{contractsim.FinanceIntegration, contractsim.ShipmentIntegration}
	// listed holds a listing to the jobs wanted, in their order, each with the label it was admitted with.
	listed := func(what string, i r.Identity, l r.JobListing, want ...r.Job) {
		t.Helper()
		if l.Integrations == nil {
			l.Integrations = both
		}
		jobs, e := repo.Jobs(ctx, i, l)
		if e != nil {
			t.Fatalf("%s: %v", what, e)
		}
		got, wanted := []string{}, []string{}
		for _, j := range jobs {
			got = append(got, j.ID)
		}
		for _, j := range want {
			wanted = append(wanted, j.ID)
		}
		if !slices.Equal(got, wanted) {
			t.Fatalf("%s: listed %v, want %v", what, got, wanted)
		}
		for n, j := range jobs {
			if j.Batch != want[n].Batch || j.Kind != "issue" {
				t.Fatalf("%s: job %d is listed as a %s job under the label %q, want %q", what, n, j.Kind, j.Batch, want[n].Batch)
			}
		}
	}
	batches := func(what string) {
		t.Helper()
		// A label lists its identity's jobs, newest first, and nobody else's.
		listed(what+": the first label", me, r.JobListing{Limit: 10, Batch: one}, a3, a2, a1)
		listed(what+": the second label", me, r.JobListing{Limit: 10, Batch: two}, b1)
		listed(what+": a label nobody used", me, r.JobListing{Limit: 10, Batch: unused})
		listed(what+": the colleague's jobs under the same label", colleague.Identity, r.JobListing{Limit: 10, Batch: one}, theirs2, theirs1)
		listed(what+": another tenant's job under the same label", elsewhere.Identity, r.JobListing{Limit: 10, Batch: one}, foreign)
		listed(what+": a label the colleague never used", colleague.Identity, r.JobListing{Limit: 10, Batch: two})
		// Narrowed further by the kind, and held to the integrations given.
		listed(what+": the label and the kind", me, r.JobListing{Limit: 10, Batch: one, Kind: "issue"}, a3, a2, a1)
		listed(what+": the label and another kind", me, r.JobListing{Limit: 10, Batch: one, Kind: "snapshot"})
		listed(what+": the label under another integration", me, r.JobListing{Integrations: []string{contractsim.ShipmentIntegration}, Limit: 10, Batch: one})
		// In pages: a batch is up to 500 jobs and a page at most 100. The cursor is any job of the identity's.
		listed(what+": the first page", me, r.JobListing{Limit: 2, Batch: one}, a3, a2)
		listed(what+": the second page", me, r.JobListing{Limit: 2, Batch: one, Before: a2.ID}, a1)
		listed(what+": the page after the last", me, r.JobListing{Limit: 2, Batch: one, Before: a1.ID})
		listed(what+": after a job without a label", me, r.JobListing{Limit: 10, Batch: one, Before: plain.ID}, a1)
		listed(what+": after a job of the other label", me, r.JobListing{Limit: 10, Batch: one, Before: b1.ID}, a2, a1)
		listed(what+": after another identity's job", me, r.JobListing{Limit: 10, Batch: one, Before: theirs1.ID})
		// Without a label the listings are what they were: every issue job, labelled or not.
		listed(what+": every issue job", me, r.JobListing{Limit: 10, Kind: "issue"}, a3, b1, a2, plain, a1)
		issues, e := repo.Issues(ctx, me, both, 10)
		if e != nil || len(issues) != 5 || issues[0].ID != a3.ID || issues[0].Batch != one || issues[1].ID != b1.ID || issues[1].Batch != two || issues[3].ID != plain.ID || issues[3].Batch != "" || issues[4].ID != a1.ID {
			t.Fatalf("%s: the issue listing: %+v %v", what, issues, e)
		}
	}
	batches("queued")
	// A label that is not an id is no label to list by.
	for _, bad := range []string{"x", strings.ToUpper(one), one + "0", one[:31], " " + one[1:]} {
		if _, e := repo.Jobs(ctx, me, r.JobListing{Integrations: both, Limit: 10, Batch: bad}); !errors.Is(e, r.ErrInvalid) {
			t.Fatalf("a listing by the label %q: %v", bad, e)
		}
	}
	// The label through the job's states: a claim hands it to the worker, and the job keeps it when it has succeeded, failed or been
	// cancelled. The claims come in the order of admission.
	claim, e := repo.Claim(ctx, time.Minute)
	if e != nil || claim == nil || claim.Job.ID != a1.ID || claim.Job.Batch != one {
		t.Fatalf("the first claim: %+v %v", claim, e)
	}
	content := []byte("%PDF-1.7 batch")
	fileSum := sha256.Sum256(content)
	artifact := r.Artifact{ID: r.NewID(), Owner: stored.Owner, SnapshotID: stored.ID, Format: "pdf", ExpiresAt: stored.Prepared.ExpiresAt, Content: content, SHA256: hex.EncodeToString(fileSum[:]), Issue: a1.ID}
	at := time.Date(2026, 11, 13, 1, 2, 3, 0, time.UTC)
	rec := r.Issue{ID: a1.ID, Owner: stored.Owner, Number: "AR-000001", TemplateID: a1.TemplateID, TemplateVersion: 1, TemplateSHA256: a1.TemplateSHA256, SnapshotID: stored.ID, SnapshotSHA256: stored.SHA256, ArtifactID: artifact.ID, SHA256: artifact.SHA256, Pages: 1,
		IssuedAt: at, ReservationRef: "res-1", ConfirmationRef: "con-1", ConfirmedAt: at.Add(time.Second)}
	rec.Stamp = r.IssueStamp(rec.Number, rec.IssuedAt, rec.ID)
	if e = repo.Publish(ctx, *claim, r.Publication{Artifact: &artifact, Issue: &rec}); e != nil {
		t.Fatal(e)
	}
	for _, next := range []r.Job{plain, a2} {
		c, e := repo.Claim(ctx, time.Minute)
		if e != nil || c == nil || c.Job.ID != next.ID || c.Job.Batch != next.Batch {
			t.Fatalf("the claim of %s: %+v %v", next.Key, c, e)
		}
		if e = repo.Fail(ctx, *c, "EXECUTION_FAILED"); e != nil {
			t.Fatal(e)
		}
	}
	if j, e := repo.Cancel(ctx, me, b1.ID); e != nil || j.State != "cancelled" || j.Batch != two {
		t.Fatalf("%+v %v", j, e)
	}
	for _, c := range []struct {
		job   r.Job
		i     r.Identity
		state string
	}{{a1, me, "succeeded"}, {plain, me, "failed"}, {a2, me, "failed"}, {b1, me, "cancelled"}, {a3, me, "queued"}, {theirs1, colleague.Identity, "queued"}, {theirs2, colleague.Identity, "queued"}, {foreign, elsewhere.Identity, "queued"}} {
		got, e := repo.Job(ctx, c.i, c.job.ID)
		if e != nil || got.State != c.state || got.Batch != c.job.Batch || got.RequestHash != c.job.RequestHash {
			t.Fatalf("the job %s read back: %+v %v; want it %s under the label %q", c.job.Key, got, e, c.state, c.job.Batch)
		}
	}
	// The same listings in every state, and narrowed by one.
	batches("in every state")
	listed("the failed job of the label", me, r.JobListing{Limit: 10, Batch: one, State: "failed"}, a2)
	listed("the queued job of the label", me, r.JobListing{Limit: 10, Batch: one, State: "queued"}, a3)
	listed("no running job of the label", me, r.JobListing{Limit: 10, Batch: one, State: "running"})
	// The key binds the label: the same request under the same label again is the job, in whatever state it is; under another label,
	// under none, or labelled where it was not, it is a conflict, and nothing changes.
	replay := func(key string, row int, batch string) (r.Job, error) {
		return repo.Admit(ctx, labelledIssue(stored, stored.Owner, key, row, batch), r.Quotas{})
	}
	if again, e := replay("a1", 0, one); e != nil || again.ID != a1.ID || again.State != "succeeded" || again.Batch != one {
		t.Fatalf("the replay of a succeeded job of the batch: %+v %v", again, e)
	}
	if again, e := replay("a3", 2, one); e != nil || again.ID != a3.ID || again.State != "queued" || again.Batch != one {
		t.Fatalf("the replay of a queued job of the batch: %+v %v", again, e)
	}
	if again, e := replay("plain", 0, ""); e != nil || again.ID != plain.ID || again.Batch != "" {
		t.Fatalf("the replay of a job without a label: %+v %v", again, e)
	}
	for name, c := range map[string]struct {
		key   string
		row   int
		batch string
	}{
		"another label under the key":                      {"a1", 0, two},
		"no label under the key of a labelled job":         {"a1", 0, ""},
		"a label under the key of a job without one":       {"plain", 0, one},
		"another row under the key and the label":          {"a1", 1, one},
		"another label under the key of the cancelled job": {"b1", 0, one},
	} {
		if _, e := replay(c.key, c.row, c.batch); !errors.Is(e, r.ErrConflict) {
			t.Errorf("%s: %v, want a conflict", name, e)
		}
	}
	// What is not a labelled issue job is not admitted: a label the job's hash does not bind, a hash that binds a label the job does
	// not carry or another one, a label that is not an id.
	hashOf := func(j r.Job, batch string) string {
		return r.IssueBatchRequestHash(r.IssueRequestHash(j.TemplateID, j.TemplateVersion, j.TemplateSHA256, j.SnapshotID, j.RowIndex), batch)
	}
	for name, change := range map[string]func(*r.Job){
		"a label the hash does not bind":           func(j *r.Job) { j.RequestHash = hashOf(*j, "") },
		"a hash that binds a label the job lacks":  func(j *r.Job) { j.Batch = "" },
		"a hash that binds another label":          func(j *r.Job) { j.Batch = two },
		"a label that is not an id":                func(j *r.Job) { j.Batch = "batch-1"; j.RequestHash = hashOf(*j, j.Batch) },
		"a label in upper case":                    func(j *r.Job) { j.Batch = strings.ToUpper(one); j.RequestHash = hashOf(*j, j.Batch) },
		"a label of 31 characters":                 func(j *r.Job) { j.Batch = one[:31]; j.RequestHash = hashOf(*j, j.Batch) },
		"a label of 33 characters":                 func(j *r.Job) { j.Batch = one + "0"; j.RequestHash = hashOf(*j, j.Batch) },
		"a label with a character that is not hex": func(j *r.Job) { j.Batch = "g" + one[1:]; j.RequestHash = hashOf(*j, j.Batch) },
	} {
		j := labelledIssue(stored, stored.Owner, "not admitted", 0, one)
		change(&j)
		if _, e := repo.Admit(ctx, j, r.Quotas{}); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("%s: %v, want it refused as invalid", name, e)
		}
	}
	// Only an issue job carries a label: a snapshot job and an export job with one are refused, and admitted without it.
	for name, j := range map[string]r.Job{
		"a snapshot job": {ID: r.NewID(), Owner: stored.Owner, Kind: "snapshot", State: "queued", Key: "a labelled snapshot", RequestHash: r.Digest(r.Normalize(stored.Query)), Query: stored.Query, Prepared: stored.Prepared},
		"an export job":  {ID: r.NewID(), Owner: stored.Owner, Kind: "export", State: "queued", Key: "a labelled export", RequestHash: r.ExportRequestHash(stored.ID, ""), Query: stored.Query, Prepared: stored.Prepared, SnapshotID: stored.ID},
	} {
		labelled := j
		labelled.Batch = one
		if _, e := repo.Admit(ctx, labelled, r.Quotas{}); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("%s with a label: %v, want it refused as invalid", name, e)
		}
		if got, e := repo.Admit(ctx, j, r.Quotas{}); e != nil || got.Batch != "" {
			t.Errorf("%s without a label (the control): %+v %v", name, got, e)
		}
	}
	// None of that changed what the labels list.
	batches("after the refusals")
	// Through the service: the views of the batch's issues, each with its label, in pages; the issue listing without a label as it
	// was; one issue and an issue job's view.
	views, e := v.s.IssuesPage(ctx, v.p, r.IssueListing{Limit: 10, Batch: one})
	if e != nil || len(views) != 3 || views[0].ID != a3.ID || views[0].State != "queued" || views[1].ID != a2.ID || views[1].State != "failed" || views[2].ID != a1.ID || views[2].State != "succeeded" || views[2].Number != "AR-000001" {
		t.Fatalf("the batch through the service: %+v %v", views, e)
	}
	for _, view := range views {
		if view.Batch != one {
			t.Fatalf("an issue of the batch is shown under the label %q", view.Batch)
		}
	}
	if page, e := v.s.IssuesPage(ctx, v.p, r.IssueListing{Limit: 2, Batch: one, Before: a2.ID}); e != nil || len(page) != 1 || page[0].ID != a1.ID {
		t.Fatalf("the second page through the service: %+v %v", page, e)
	}
	if page, e := v.s.IssuesPage(ctx, v.p, r.IssueListing{Limit: 2, Before: b1.ID}); e != nil || len(page) != 2 || page[0].ID != a2.ID || page[1].ID != plain.ID || page[1].Batch != "" {
		t.Fatalf("a page of every issue after a cursor: %+v %v", page, e)
	}
	all, e := v.s.Issues(ctx, v.p, 10)
	if e != nil || len(all) != 5 || all[0].ID != a3.ID || all[0].Batch != one || all[1].Batch != two || all[3].ID != plain.ID || all[3].Batch != "" {
		t.Fatalf("the issue listing through the service: %+v %v", all, e)
	}
	for _, c := range []r.Job{a1, plain, b1} {
		if issue, e := v.s.Issue(ctx, v.p, c.ID); e != nil || issue.Batch != c.Batch {
			t.Fatalf("the issue %s: %+v %v", c.Key, issue, e)
		}
		if view, e := v.s.Job(ctx, v.p, c.ID); e != nil || view.Issue == nil || view.Issue.Batch != c.Batch {
			t.Fatalf("the job view of %s: %+v %v", c.Key, view, e)
		}
	}
	for name, l := range map[string]r.IssueListing{"a label that is not an id": {Limit: 10, Batch: "x"}, "a cursor that is not an id": {Limit: 10, Batch: one, Before: "x"}, "no limit": {Batch: one}, "a limit over the listing's": {Limit: r.MaxIssueListing + 1, Batch: one}} {
		if _, e := v.s.IssuesPage(ctx, v.p, l); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("%s: %v", name, e)
		}
	}
	// The colleague sees its own batch under the same label, and a stranger nothing.
	other := v.p
	other.Subject = colleague.Subject
	if theirs, e := v.s.IssuesPage(ctx, other, r.IssueListing{Limit: 10, Batch: one}); e != nil || len(theirs) != 2 || theirs[0].ID != theirs2.ID || theirs[1].ID != theirs1.ID {
		t.Fatalf("the colleague's batch through the service: %+v %v", theirs, e)
	}
	other.Subject = "a_stranger"
	if none, e := v.s.IssuesPage(ctx, other, r.IssueListing{Limit: 10, Batch: one}); e != nil || len(none) != 0 {
		t.Fatalf("a stranger lists the batch: %+v %v", none, e)
	}
}

// batchRetention (both stores, with the product of each harness): a labelled issue through the service, and the retention sweep. The
// label stays on the job when the document is issued and when the sweep has removed its file and reduced its payload; the batch is
// still listed whole, in every state.
func batchRetention(t *testing.T, h *retention) {
	ctx := context.Background()
	label := strings.Repeat("c1", 16)
	snap := h.freeze("snap")
	input := func(row int, batch string) r.IssueInput {
		in := issueInput(snap.SnapshotID, row)
		in.Batch = batch
		return in
	}
	issued, e := h.s.SubmitIssue(ctx, h.p, input(0, label), "issued")
	if e != nil || issued.Issue == nil || issued.Issue.Batch != label {
		t.Fatalf("%+v %v", issued, e)
	}
	h.run()
	cancelled, e := h.s.SubmitIssue(ctx, h.p, input(1, label), "cancelled")
	if e != nil {
		t.Fatal(e)
	}
	if view, e := h.s.Cancel(ctx, h.p, cancelled.ID); e != nil || view.State != "cancelled" || view.Issue == nil || view.Issue.Batch != label {
		t.Fatalf("%+v %v", view, e)
	}
	plain, e := h.s.SubmitIssue(ctx, h.p, input(2, ""), "plain")
	if e != nil || plain.Issue == nil || plain.Issue.Batch != "" {
		t.Fatalf("%+v %v", plain, e)
	}
	h.run()
	check := func(what string, swept bool) {
		t.Helper()
		views, e := h.s.IssuesPage(ctx, h.p, r.IssueListing{Limit: 10, Batch: label})
		if e != nil || len(views) != 2 || views[0].ID != cancelled.ID || views[0].State != "cancelled" || views[0].Batch != label || views[1].ID != issued.ID || views[1].State != "succeeded" || views[1].Batch != label || views[1].Number == "" || views[1].Expired != swept {
			t.Fatalf("%s: the batch: %+v %v", what, views, e)
		}
		for id, want := range map[string]string{issued.ID: label, cancelled.ID: label, plain.ID: ""} {
			if j := h.job(id); j.Batch != want || j.Reduced != swept {
				t.Fatalf("%s: the job %s carries the label %q (reduced %v), want %q", what, id, j.Batch, j.Reduced, want)
			}
			if view, e := h.s.Job(ctx, h.p, id); e != nil || view.Issue == nil || view.Issue.Batch != want {
				t.Fatalf("%s: the view of the job %s: %+v %v", what, id, view, e)
			}
		}
	}
	check("before the sweep", false)
	h.age(readLife + time.Hour + time.Minute)
	// The files of the two documents and the snapshot go, and the payloads of the four jobs are reduced.
	if res := h.sweep(r.SweepOptions{Grace: time.Hour}); !sameCounts(res, counts(2, 1, 4)) {
		t.Fatal("the sweep:", res)
	}
	check("after the sweep", true)
}

// runBatchBound holds the bound of a batch on a store (ADR 0025 decision 9; reporting.MaxIssueBatch): with 468 issue jobs of one identity
// under a label, 64 admissions under it made side by side through the service admit exactly the 32 that are left and refuse the rest
// with ErrBatchFull, which is ErrBudget and no quota; a colleague's admissions under the same label and the identity's under another, made
// in the same moment, all pass. The batch then stays full in whatever state its jobs are, a replay of one of its keys is still its job,
// and the batch's refusal comes before a quota's. It returns the label and the identity, for what a store has beyond the contract.
func runBatchBound(t *testing.T, build func(*testing.T) *quotaWorld) (string, r.Identity) {
	ctx := context.Background()
	w := build(t)
	// Quotas that a batch of 500 queued jobs passes (the most a deployment can set for the jobs in flight): the bound under test is the
	// batch's own.
	wide := r.Quotas{JobsInFlight: 1000, AdmissionsPerHour: 100000}
	s := w.svc(wide)
	colleague := w.other("a-colleague", "")
	frozen := func(p r.Principal) string {
		t.Helper()
		j := w.mustSubmit(s, p, "snap")
		w.run(s)
		j, e := s.Job(ctx, p, j.ID)
		if e != nil || j.State != "succeeded" || j.SnapshotID == "" {
			t.Fatal(j, e)
		}
		return j.SnapshotID
	}
	mine, theirs := frozen(w.p), frozen(colleague)
	label, other := r.NewID(), r.NewID()
	input := func(snapshot, batch string, row int) r.IssueInput {
		in := issueInput(snapshot, row)
		in.Batch = batch
		return in
	}
	// The first issue of the batch through the service; the next 467 are the same job under other keys, given to the store one after
	// the other as the service gives it one.
	first, e := s.SubmitIssue(ctx, w.p, input(mine, label, 0), "batch-0")
	if e != nil || first.Issue == nil || first.Issue.Batch != label {
		t.Fatalf("%+v %v", first, e)
	}
	made, e := w.repo.Job(ctx, w.p.Identity, first.ID)
	if e != nil || made.Batch != label || made.State != "queued" {
		t.Fatalf("%+v %v", made, e)
	}
	const filled, parallel, beside = 468, 64, 8
	for i := 1; i < filled; i++ {
		j := made
		j.ID, j.Key = r.NewID(), fmt.Sprintf("batch-%d", i)
		if _, e := w.repo.Admit(ctx, j, wide); e != nil {
			t.Fatalf("the admission %d of the batch: %v", i, e)
		}
	}
	answers := struct{ mine, theirs, others []error }{make([]error, parallel), make([]error, beside), make([]error, beside)}
	start := make(chan struct{})
	var wg sync.WaitGroup
	submit := func(out []error, i int, p r.Principal, in r.IssueInput, key string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, out[i] = s.SubmitIssue(ctx, p, in, key)
		}()
	}
	for i := range answers.mine {
		submit(answers.mine, i, w.p, input(mine, label, i%3), fmt.Sprintf("parallel-%d", i))
	}
	for i := range answers.theirs {
		submit(answers.theirs, i, colleague, input(theirs, label, i%3), fmt.Sprintf("parallel-%d", i))
	}
	for i := range answers.others {
		submit(answers.others, i, w.p, input(mine, other, i%3), fmt.Sprintf("other-%d", i))
	}
	close(start)
	wg.Wait()
	admitted, full := 0, 0
	for i, e := range answers.mine {
		switch {
		case e == nil:
			admitted++
		case errors.Is(e, r.ErrBatchFull) && errors.Is(e, r.ErrBudget) && !errors.Is(e, r.ErrQuota) && r.QuotaOf(e) == "":
			full++
		default:
			t.Fatalf("the parallel admission %d under the label: %v", i, e)
		}
	}
	if admitted != r.MaxIssueBatch-filled || full != parallel-admitted {
		t.Fatalf("%d admitted and %d refused of %d parallel admissions under a label that had %d: the batch holds %d, not %d", admitted, full, parallel, filled, filled+admitted, r.MaxIssueBatch)
	}
	for name, list := range map[string][]error{"the colleague's under the same label": answers.theirs, "the identity's under another label": answers.others} {
		for i, e := range list {
			if e != nil {
				t.Fatalf("the admission %d of %s: %v", i, name, e)
			}
		}
	}
	// What the store holds under the label, read as the register reads it: in pages of the listing's most, each job once.
	batchOf := func(p r.Principal, batch string) int {
		t.Helper()
		seen := map[string]bool{}
		before := ""
		for pages := 0; ; pages++ {
			page, e := s.IssuesPage(ctx, p, r.IssueListing{Limit: r.MaxIssueListing, Batch: batch, Before: before})
			if e != nil || pages > r.MaxIssueBatch/r.MaxIssueListing {
				t.Fatalf("page %d of the batch: %v", pages, e)
			}
			if len(page) == 0 {
				return len(seen)
			}
			for _, view := range page {
				if view.Batch != batch || seen[view.ID] {
					t.Fatalf("page %d lists the issue %s under the label %q (listed before: %v)", pages, view.ID, view.Batch, seen[view.ID])
				}
				seen[view.ID] = true
			}
			before = page[len(page)-1].ID
		}
	}
	if n := batchOf(w.p, label); n != r.MaxIssueBatch {
		t.Fatalf("the batch lists %d issues, want %d", n, r.MaxIssueBatch)
	}
	if n, m := batchOf(colleague, label), batchOf(w.p, other); n != beside || m != beside {
		t.Fatalf("the colleague's batch lists %d issues and the other label %d, want %d each", n, m, beside)
	}
	// Full stays full: one more is refused; a replay of a key of the batch is its job; a job of the batch that is cancelled still
	// counts (a label groups the jobs admitted under it, in every state); another label and no label are not concerned.
	full501 := func(what string, with *r.Service) {
		t.Helper()
		if _, e := with.SubmitIssue(ctx, w.p, input(mine, label, 0), "one-more"); !errors.Is(e, r.ErrBatchFull) || !errors.Is(e, r.ErrBudget) || errors.Is(e, r.ErrQuota) {
			t.Fatalf("%s: the 501st issue of the batch: %v", what, e)
		}
	}
	full501("after the parallel admissions", s)
	if again, e := s.SubmitIssue(ctx, w.p, input(mine, label, 0), "batch-0"); e != nil || again.ID != first.ID {
		t.Fatalf("the replay of a key of a full batch: %+v %v", again, e)
	}
	if view, e := s.Cancel(ctx, w.p, first.ID); e != nil || view.State != "cancelled" {
		t.Fatal(view, e)
	}
	full501("after a job of the batch was cancelled", s)
	if _, e := s.SubmitIssue(ctx, w.p, input(mine, other, 0), "other-more"); e != nil {
		t.Fatal("an issue under another label, beside a full batch:", e)
	}
	if _, e := s.SubmitIssue(ctx, w.p, input(mine, "", 0), "plain"); e != nil {
		t.Fatal("an issue without a label, beside a full batch:", e)
	}
	if _, e := s.SubmitIssue(ctx, colleague, input(theirs, label, 0), "one-more"); e != nil {
		t.Fatal("the colleague's issue under the label, whose own batch is not full:", e)
	}
	// The batch's refusal is not a quota's and comes before one: with the jobs in flight at their limit, the full batch is still
	// BUDGET_EXCEEDED (waiting does not help it), another label is the quota's refusal, and a replay is still the job.
	narrow := w.svc(r.Quotas{JobsInFlight: 1})
	full501("with the quota of the jobs in flight reached", narrow)
	_, e = narrow.SubmitIssue(ctx, w.p, input(mine, other, 0), "other-refused")
	refused(t, e, r.QuotaJobsInFlight)
	if again, e := narrow.SubmitIssue(ctx, w.p, input(mine, label, 1), "parallel-1"); (e == nil) != (answers.mine[1] == nil) || (e == nil && again.State != "queued") || (e != nil && !errors.Is(e, r.ErrBatchFull)) {
		t.Fatalf("the replay of a parallel admission answers %+v %v; the admission had answered %v", again, e, answers.mine[1])
	}
	if n := batchOf(w.p, label); n != r.MaxIssueBatch {
		t.Fatalf("after the refusals the batch lists %d issues, want %d", n, r.MaxIssueBatch)
	}
	return label, w.p.Identity
}

// TestMemoryBatchBound is the bound of a batch on the memory store; the PostgreSQL store's runs inside TestDurablePostgresContract.
func TestMemoryBatchBound(t *testing.T) { runBatchBound(t, newQuotaMemory) }

// durableBatches is the bound of a batch on PostgreSQL (TestDurablePostgresContract/batches): the contract's, with the identity's
// admission lock under real concurrency, and then what the table says: exactly 500 rows of the identity under the label, every
// labelled row an issue job whose column is its payload's label.
func durableBatches(t *testing.T) {
	label, who := runBatchBound(t, newQuotaDurable)
	admin := fixtureAdmin(t)
	if n := count(t, admin, "SELECT count(*) FROM reporting_s01.jobs WHERE batch=$1 AND tenant=$2 AND issuer=$3 AND subject=$4", label, who.Tenant, who.Issuer, who.Subject); n != r.MaxIssueBatch {
		t.Fatalf("the table holds %d jobs of the identity under the label, want %d", n, r.MaxIssueBatch)
	}
	if n := count(t, admin, "SELECT count(*) FROM reporting_s01.jobs WHERE batch IS DISTINCT FROM data->>'Batch'"); n != 0 {
		t.Fatalf("%d jobs whose column is not their payload's label", n)
	}
	if n := count(t, admin, "SELECT count(*) FROM reporting_s01.jobs WHERE batch IS NOT NULL AND kind <> 'issue'"); n != 0 {
		t.Fatalf("%d labelled jobs that are no issue jobs", n)
	}
	// The colleague's eight and the one after, under the same label: theirs, counted apart.
	if n := count(t, admin, "SELECT count(*) FROM reporting_s01.jobs WHERE batch=$1", label); n != r.MaxIssueBatch+9 {
		t.Fatalf("the table holds %d jobs under the label, want the identity's %d and the colleague's 9", n, r.MaxIssueBatch)
	}
	// A column that is not its payload's label would count a job into another batch than the one its key binds: the job is corrupt.
	var id string
	if e := admin.QueryRow(t.Context(), "SELECT id FROM reporting_s01.jobs WHERE batch=$1 AND subject=$2 ORDER BY id LIMIT 1", label, who.Subject).Scan(&id); e != nil {
		t.Fatal(e)
	}
	store, e := postgres.Open(t.Context(), os.Getenv("REPORTING_S01_TEST_DSN"), true)
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	relabel := func(to string) {
		t.Helper()
		if _, e := admin.Exec(t.Context(), "UPDATE reporting_s01.jobs SET batch=$2 WHERE id=$1", id, to); e != nil {
			t.Fatal(e)
		}
	}
	relabel(r.NewID())
	if _, e := store.Job(t.Context(), who, id); !errors.Is(e, r.ErrIntegrity) {
		t.Errorf("a job whose column names another batch: %v", e)
	}
	relabel(label)
	if j, e := store.Job(t.Context(), who, id); e != nil || j.Batch != label {
		t.Errorf("the job with its own label again: %+v %v", j, e)
	}
}

// batches (S24-B): as the application role, a label says nothing of another identity's jobs. A, B (the same tenant) and C (another
// tenant) each admit issues under the same label. The statements that count and read a label's jobs, with their identity predicates
// removed, answer each context its own jobs and no others, and a connection without a context none; the store's own count, asked under
// one identity's context with another identity's name, counts nothing; through the store and the service each identity lists its own.
// The jobs are cancelled at the end, so that the queue is as the next checks expect it.
func (w *rlsWorld) batches(t *testing.T) {
	ctx := context.Background()
	label := strings.Repeat("ba", 16)
	admitted := map[string][]string{}
	want := map[string]int{"A": 2, "B": 1, "C": 1}
	for _, k := range w.who {
		for i := 0; i < want[k]; i++ {
			in := issueInput(w.snapshot[k], i)
			in.Batch = label
			j, e := w.s.SubmitIssue(ctx, w.p[k], in, fmt.Sprintf("batch-%d", i))
			if e != nil || j.Issue == nil || j.Issue.Batch != label {
				t.Fatalf("%s admits an issue under the label: %+v %v", k, j, e)
			}
			// Newest first, as the listings answer.
			admitted[k] = append([]string{j.ID}, admitted[k]...)
		}
	}
	countSQL, rowsSQL := postgres.UnscopedBatchQueriesForTests()
	for _, sql := range []string{countSQL, rowsSQL} {
		if strings.Contains(sql, "tenant=") || strings.Contains(sql, "issuer=") || strings.Contains(sql, "subject=") {
			t.Fatal("the statement still names an identity:", sql)
		}
	}
	ids := func(q interface {
		Query(context.Context, string, ...any) (pgx.Rows, error)
	}) []string {
		t.Helper()
		rows, e := q.Query(ctx, "SELECT q.id FROM ("+rowsSQL+") q ORDER BY q.id", label)
		if e != nil {
			t.Fatal(e)
		}
		defer rows.Close()
		out := []string{}
		for rows.Next() {
			var id string
			if e = rows.Scan(&id); e != nil {
				t.Fatal(e)
			}
			out = append(out, id)
		}
		if rows.Err() != nil {
			t.Fatal(rows.Err())
		}
		return out
	}
	sorted := func(list []string) []string { out := slices.Clone(list); slices.Sort(out); return out }
	// The mistake on purpose: no identity predicate, and each context still counts and reads its own jobs under the label.
	for _, k := range w.who {
		inTx(t, w.app, settingsOf(w.identity(k)), func(tx pgx.Tx) {
			if n := count(t, tx, countSQL, label); n != want[k] {
				t.Errorf("the context %s counts %d jobs under the label with no identity predicate, want its own %d", k, n, want[k])
			}
			if got := ids(tx); !slices.Equal(got, sorted(admitted[k])) {
				t.Errorf("the context %s reads the jobs %v under the label with no identity predicate, want its own %v", k, got, sorted(admitted[k]))
			}
		})
	}
	// Without a context, or with one that is not whole, the label has no jobs: for the application role and for the sweep role.
	a, b := w.identity("A"), w.identity("B")
	for name, settings := range map[string][][2]string{"nothing set": nil, "tenant and issuer only": {{"reporting.tenant", a.Tenant}, {"reporting.issuer", a.Issuer}}} {
		for role, pool := range map[string]*pgxpool.Pool{"application role": w.app, "sweep role": w.sweep} {
			inTx(t, pool, settings, func(tx pgx.Tx) {
				if n := count(t, tx, countSQL, label); n != 0 {
					t.Errorf("%s, %s: %d jobs counted under the label", role, name, n)
				}
			})
		}
	}
	// The same statements as the superuser, whom no policy stops: the four jobs of the three identities. This is what a context would
	// see without the policies.
	if n := count(t, w.admin, countSQL, label); n != 4 {
		t.Fatalf("the superuser counts %d jobs under the label, want the 4 of the three identities", n)
	}
	if got := ids(w.admin); len(got) != 4 {
		t.Fatalf("the superuser reads %v", got)
	}
	// The store's own count of an admission, asked under one context with another identity's name: nothing. A context cannot learn
	// whether somebody else uses a label, or how full the batch is.
	statements := postgres.BatchStatementsForTests(label)
	if len(statements) != 2 || statements[0].Name != "batch count" || statements[1].Name != "batch listing" {
		t.Fatalf("%+v", statements)
	}
	for _, c := range []struct {
		context, named string
		want           int
	}{{"A", "A", 2}, {"B", "B", 1}, {"C", "C", 1}, {"B", "A", 0}, {"A", "B", 0}, {"C", "A", 0}, {"A", "C", 0}} {
		inTx(t, w.app, settingsOf(w.identity(c.context)), func(tx pgx.Tx) {
			if n := count(t, tx, statements[0].SQL, statements[0].Args(w.identity(c.named), nil)...); n != c.want {
				t.Errorf("the context %s counts %d jobs of %s under the label, want %d", c.context, n, c.named, c.want)
			}
			n := count(t, tx, "SELECT count(*) FROM ("+statements[1].SQL+") q", statements[1].Args(w.identity(c.named), []string{contractsim.FinanceIntegration})...)
			if n != c.want {
				t.Errorf("the context %s lists %d jobs of %s under the label, want %d", c.context, n, c.named, c.want)
			}
		})
	}
	// Through the store and the service: each identity lists its own jobs under the label, newest first, and another identity's job is
	// no cursor of its listing.
	listed := func(what string, k string) {
		t.Helper()
		jobs, e := w.store.Jobs(ctx, w.identity(k), r.JobListing{Integrations: []string{contractsim.FinanceIntegration}, Limit: 10, Batch: label})
		if e != nil || len(jobs) != want[k] {
			t.Fatalf("%s: %s lists %d jobs under the label through the store (%v), want %d", what, k, len(jobs), e, want[k])
		}
		views, e := w.s.IssuesPage(ctx, w.p[k], r.IssueListing{Limit: 10, Batch: label})
		if e != nil || len(views) != want[k] {
			t.Fatalf("%s: %s lists %d issues under the label through the service (%v), want %d", what, k, len(views), e, want[k])
		}
		for n, id := range admitted[k] {
			if jobs[n].ID != id || jobs[n].Batch != label || views[n].ID != id || views[n].Batch != label {
				t.Fatalf("%s: %s lists the job %s and the issue %s at %d, want %s", what, k, jobs[n].ID, views[n].ID, n, id)
			}
		}
	}
	for _, k := range w.who {
		listed("queued", k)
		for _, o := range w.others(k) {
			if page, e := w.store.Jobs(ctx, w.identity(k), r.JobListing{Integrations: []string{contractsim.FinanceIntegration}, Limit: 10, Batch: label, Before: admitted[o][0]}); e != nil || len(page) != 0 {
				t.Errorf("%s pages the label after a job of %s: %d jobs, %v", k, o, len(page), e)
			}
			if _, e := w.s.Issue(ctx, w.p[k], admitted[o][0]); !errors.Is(e, r.ErrNotFound) {
				t.Errorf("%s reads an issue of %s by its id: %v", k, o, e)
			}
		}
	}
	// B, of A's tenant, cannot count itself into A's batch either: its own admission under the label is its own job.
	if n := count(t, w.admin, "SELECT count(*) FROM reporting_s01.jobs WHERE batch=$1 AND subject=$2", label, b.Subject); n != 1 {
		t.Fatalf("B has %d jobs under the label", n)
	}
	// Cancelled, the jobs are still the batch's (every state is listed), and the queue is empty again.
	for _, k := range w.who {
		for _, id := range admitted[k] {
			if view, e := w.s.Cancel(ctx, w.p[k], id); e != nil || view.State != "cancelled" {
				t.Fatalf("%s cancels its job of the batch: %+v %v", k, view, e)
			}
		}
		listed("cancelled", k)
	}
	if n := count(t, w.admin, "SELECT count(*) FROM reporting_s01.jobs WHERE state IN ('queued','running')"); n != 0 {
		t.Fatalf("%d jobs are left in flight", n)
	}
}

// migrationIssueBatches qualifies the step issue_batches (TestPostgresMigrations): a store at the version before it upgrades with its
// rows and gets the column, its check and the partial index, with the committed catalog, and nothing else changes; the column holds an id
// on an issue job and nothing else; a store that had the step and went down comes up with the labels its payloads kept; down gives back
// exactly the catalog before and changes no row, and is refused while a labelled job exists unless the loss is accepted. Then the same
// round trip around jobs the store itself admitted: after it the store reads them, lists the batch and counts it.
func migrationIssueBatches(t *testing.T, admin *pgxpool.Pool) {
	ctx := context.Background()
	v, known := stepNamed(t, "issue_batches")
	if v < 2 {
		t.Fatal("issue_batches is the first step")
	}
	restoreFixture(t, admin)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, e := admin.Exec(ctx, sql, args...); e != nil {
			t.Fatal(sql, e)
		}
	}
	current := func() int { t.Helper(); return must(postgres.Status(ctx, admin)).Current() }
	dropSchema(t, admin)
	if e := postgres.Up(ctx, admin, v-1, "test"); e != nil {
		t.Fatal(e)
	}
	if e := postgres.InitProfile(ctx, admin, postgres.ProfileFixture); e != nil {
		t.Fatal(e)
	}
	before := catalog(t, admin)
	if before != committedCatalog(t, v-1, before, false) {
		t.Fatalf("the store at version %d does not have its committed catalog", v-1)
	}
	// Rows the step must carry over as they are. A store that never had the step has no payload with the key; one that had it and
	// went down has payloads that kept their labels, and the step fills the column from them: an issue job with a label, one without,
	// a snapshot job, and three payloads whose label the column must not take (not an id; an id in upper case; an id on a job that is
	// no issue job).
	one, two := strings.Repeat("1a", 16), strings.Repeat("2b", 16)
	job := func(id, kind, data string) {
		t.Helper()
		exec(`INSERT INTO reporting_s01.jobs(id,tenant,integration,issuer,subject,kind,state,idem_key,request_hash,source_expires_at,data,data_sha256)
VALUES($1,'t','i','x','y',$2,'queued',$1,'h',now(),$3::jsonb,encode(sha256(convert_to($3::jsonb::text,'UTF8')),'hex'))`, id, kind, data)
	}
	job("labelled-1", "issue", `{"ID":"labelled-1","Batch":"`+one+`"}`)
	job("labelled-2", "issue", `{"ID":"labelled-2","Batch":"`+one+`"}`)
	job("labelled-3", "issue", `{"ID":"labelled-3","Batch":"`+two+`"}`)
	job("plain", "issue", `{"ID":"plain"}`)
	job("a-snapshot", "snapshot", `{"ID":"a-snapshot"}`)
	job("not-an-id", "issue", `{"ID":"not-an-id","Batch":"batch-1"}`)
	job("upper-case", "issue", `{"ID":"upper-case","Batch":"`+strings.ToUpper(one)+`"}`)
	job("no-issue", "snapshot", `{"ID":"no-issue","Batch":"`+one+`"}`)
	job("not-a-string", "issue", `{"ID":"not-a-string","Batch":{"x":1}}`)
	rows := func() string {
		t.Helper()
		var d string
		if e := admin.QueryRow(ctx, `SELECT md5(string_agg(id || '|' || kind || '|' || state || '|' || data::text || '|' || data_sha256 || '|' || created_at::text, ';' ORDER BY id)) FROM reporting_s01.jobs`).Scan(&d); e != nil {
			t.Fatal(e)
		}
		return d
	}
	carried := rows()
	st := must(postgres.Status(ctx, admin))
	if st.Current() != v-1 || len(st.Pending) != postgres.LatestVersion()-(v-1) || st.Pending[0] != v {
		t.Fatalf("%+v", st)
	}
	if plan, e := postgres.Plan(st, v, postgres.Upward); e != nil || len(plan) != 1 || plan[0] != fmt.Sprintf("up   %03d issue_batches", v) {
		t.Fatal(plan, e)
	}
	// The step alone.
	if e := postgres.Up(ctx, admin, v, "test"); e != nil {
		t.Fatal(e)
	}
	st = must(postgres.Status(ctx, admin))
	if st.Current() != v || len(st.Pending) != postgres.LatestVersion()-v || len(st.Problems) != 0 || st.Applied[v-1].Checksum != known[v-1].Checksum || st.Applied[v-1].Name != "issue_batches" {
		t.Fatalf("%+v", st)
	}
	at := catalog(t, admin)
	if at != committedCatalog(t, v, at, true) {
		t.Fatalf("the catalog at version %d differs from its committed catalog:\n%s", v, at)
	}
	// The three lines the step adds, and nothing else: no line of the catalog before is gone, and no other line is new.
	added := ""
	for _, line := range strings.Split(at, "\n") {
		if !strings.Contains(before, line+"\n") {
			added += line + "\n"
		}
	}
	for _, line := range strings.Split(before, "\n") {
		if !strings.Contains(at, line+"\n") {
			t.Errorf("the step took the line %q", line)
		}
	}
	lines := strings.Split(strings.TrimSuffix(added, "\n"), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "column jobs.batch ") || !strings.HasSuffix(lines[0], " text null=YES default=") ||
		lines[1] != "constraint reporting_s01.jobs jobs_batch_check CHECK (((batch IS NULL) OR ((kind = 'issue'::text) AND (batch ~ '^[0-9a-f]{32}$'::text))))" ||
		lines[2] != "index jobs jobs_identity_batch CREATE INDEX jobs_identity_batch ON reporting_s01.jobs USING btree (tenant, issuer, subject, batch, created_at DESC, id DESC) WHERE (batch IS NOT NULL)" {
		t.Fatalf("the step added:\n%s", added)
	}
	// No row changed, and the column holds the labels of the payloads that have one an issue job may carry.
	if rows() != carried || count(t, admin, "SELECT count(*) FROM reporting_s01.jobs") != 9 {
		t.Fatal("the upgrade changed or lost rows")
	}
	labels := func() string {
		t.Helper()
		var s string
		if e := admin.QueryRow(ctx, `SELECT coalesce(string_agg(id || '=' || batch, ',' ORDER BY id COLLATE "C"), '') FROM reporting_s01.jobs WHERE batch IS NOT NULL`).Scan(&s); e != nil {
			t.Fatal(e)
		}
		return s
	}
	filled := "labelled-1=" + one + ",labelled-2=" + one + ",labelled-3=" + two
	if got := labels(); got != filled {
		t.Fatalf("the column holds %q, want %q", got, filled)
	}
	// The index holds the labelled jobs and no others.
	var predicate, held string
	if e := admin.QueryRow(ctx, `SELECT pg_get_expr(x.indpred, x.indrelid) FROM pg_index x JOIN pg_class c ON c.oid=x.indexrelid JOIN pg_namespace n ON n.oid=c.relnamespace
WHERE n.nspname='reporting_s01' AND c.relname='jobs_identity_batch'`).Scan(&predicate); e != nil || predicate == "" {
		t.Fatal("the index of the labels has no predicate:", e)
	}
	if e := admin.QueryRow(ctx, `SELECT coalesce(string_agg(id, ',' ORDER BY id COLLATE "C"), '') FROM reporting_s01.jobs WHERE `+predicate).Scan(&held); e != nil || held != "labelled-1,labelled-2,labelled-3" {
		t.Fatalf("the index of the labels holds %q (%v)", held, e)
	}
	// What the column may say, as the table's owner, whom no policy stops: an id, on an issue job.
	for name, c := range map[string]struct{ id, batch, state string }{
		"an id on an issue job":                  {"plain", one, ""},
		"another id on a labelled job":           {"labelled-3", one, ""},
		"an id on a snapshot job":                {"a-snapshot", one, "23514"},
		"a label that is not an id":              {"plain", "batch-1", "23514"},
		"an id in upper case":                    {"plain", strings.ToUpper(one), "23514"},
		"31 characters":                          {"plain", one[:31], "23514"},
		"33 characters":                          {"plain", one + "0", "23514"},
		"an id and a newline":                    {"plain", one + "\n", "23514"},
		"the empty label":                        {"plain", "", "23514"},
		"a character that is not hexadecimal":    {"plain", "g" + one[1:], "23514"},
		"an id on a job that is no issue, again": {"no-issue", two, "23514"},
	} {
		tx, e := admin.Begin(ctx)
		if e != nil {
			t.Fatal(e)
		}
		_, e = tx.Exec(ctx, "UPDATE reporting_s01.jobs SET batch=$2 WHERE id=$1", c.id, c.batch)
		if sqlState(e) != c.state {
			t.Errorf("%s: %v, want SQLSTATE %q", name, e, c.state)
		}
		_ = tx.Rollback(ctx)
	}
	if _, e := admin.Exec(ctx, "UPDATE reporting_s01.jobs SET kind='snapshot' WHERE id='labelled-1'"); sqlState(e) != "23514" {
		t.Fatalf("a labelled job made a snapshot job: %v", e)
	}
	// Down: refused while a labelled job exists, with what an older binary would do with it; the store stays where it is.
	e := postgres.Down(ctx, admin, v-1, "test", false)
	if !errors.Is(e, r.ErrDenied) || !strings.Contains(e.Error(), "the use of 3 issue jobs that carry the label of a batch") || !strings.Contains(e.Error(), "--accept-data-loss") || !strings.Contains(e.Error(), fmt.Sprintf("migration %03d down", v)) {
		t.Fatalf("down with labelled jobs: %v", e)
	}
	if current() != v || catalog(t, admin) != at || labels() != filled {
		t.Fatal("a refused down changed the store")
	}
	// Accepted: the catalog of the version before, byte for byte, and every row as it was: the payloads keep their labels.
	if e := postgres.Down(ctx, admin, v-1, "test", true); e != nil {
		t.Fatal(e)
	}
	if catalog(t, admin) != before || rows() != carried {
		t.Fatal("the accepted down did not give back the catalog of the version before, or changed a row")
	}
	// Up again: the labels are back in the column, from the payloads.
	if e := postgres.Up(ctx, admin, v, "test"); e != nil {
		t.Fatal(e)
	}
	if catalog(t, admin) != at || labels() != filled || rows() != carried {
		t.Fatalf("after down and up the catalog differs, or the column holds %q", labels())
	}
	// Without a labelled job the down needs no acceptance.
	exec("UPDATE reporting_s01.jobs SET batch=NULL")
	if e := postgres.Down(ctx, admin, v-1, "test", false); e != nil {
		t.Fatal("a down with no labelled job needs no acceptance:", e)
	}
	if catalog(t, admin) != before {
		t.Fatal("down does not give back the catalog of the version before")
	}
	// The same round trip around jobs the store itself admitted, at the latest version: two under one label, one under another, one
	// without. The payloads are the store's own, so this is the key the step reads.
	dropSchema(t, admin)
	if e := postgres.Up(ctx, admin, 0, "test"); e != nil {
		t.Fatal(e)
	}
	if e := postgres.InitProfile(ctx, admin, postgres.ProfileFixture); e != nil {
		t.Fatal(e)
	}
	d := newDurable(t)
	me := d.p.Identity
	snap := durableFreeze(t, d, contractsim.FinancialQuery(), "snap")
	stored, e := d.repo.Snapshot(ctx, me, snap.SnapshotID)
	if e != nil {
		t.Fatal(e)
	}
	var admitted []r.Job
	for i, batch := range []string{one, one, two, ""} {
		j, e := d.repo.Admit(ctx, labelledIssue(stored, stored.Owner, fmt.Sprintf("issue-%d", i), i%3, batch), r.Quotas{})
		if e != nil || j.Batch != batch {
			t.Fatalf("%+v %v", j, e)
		}
		admitted = append(admitted, j)
	}
	carried = rows()
	if e := postgres.Down(ctx, admin, v-1, "test", false); !errors.Is(e, r.ErrDenied) || !strings.Contains(e.Error(), "the use of 3 issue jobs that carry the label of a batch") {
		t.Fatalf("down with the store's own labelled jobs: %v", e)
	}
	if e := postgres.Down(ctx, admin, v-1, "test", true); e != nil {
		t.Fatal(e)
	}
	if rows() != carried || count(t, admin, "SELECT count(*) FROM reporting_s01.jobs WHERE data->>'Batch' IS NOT NULL") != 3 {
		t.Fatal("the down changed a payload")
	}
	if e := postgres.Up(ctx, admin, 0, "test"); e != nil {
		t.Fatal(e)
	}
	if rows() != carried || count(t, admin, "SELECT count(*) FROM reporting_s01.jobs WHERE batch IS DISTINCT FROM data->>'Batch'") != 0 || count(t, admin, "SELECT count(*) FROM reporting_s01.jobs WHERE batch IS NOT NULL") != 3 {
		t.Fatal("after down and up the column is not the payloads' labels")
	}
	// A store opened on the upgraded schema reads every job with its label, lists the batch and counts it.
	again, e := postgres.Open(ctx, os.Getenv("REPORTING_S01_TEST_DSN"), true)
	if e != nil {
		t.Fatal(e)
	}
	defer again.Close()
	for _, j := range admitted {
		got, e := again.Job(ctx, me, j.ID)
		if e != nil || got.Batch != j.Batch || got.RequestHash != j.RequestHash {
			t.Fatalf("the job %s after down and up: %+v %v", j.Key, got, e)
		}
	}
	listed, e := again.Jobs(ctx, me, r.JobListing{Integrations: []string{contractsim.FinanceIntegration}, Limit: 10, Batch: one})
	if e != nil || len(listed) != 2 || listed[0].ID != admitted[1].ID || listed[1].ID != admitted[0].ID {
		t.Fatalf("the batch after down and up: %+v %v", listed, e)
	}
	statements := postgres.BatchStatementsForTests(one)
	if n := count(t, admin, statements[0].SQL, statements[0].Args(me, nil)...); n != 2 {
		t.Fatalf("the store counts %d jobs under the label after down and up, want 2", n)
	}
	if replayed, e := again.Admit(ctx, labelledIssue(stored, stored.Owner, "issue-0", 0, one), r.Quotas{}); e != nil || replayed.ID != admitted[0].ID {
		t.Fatalf("the replay of a labelled job after down and up: %+v %v", replayed, e)
	}
}

// batchPlans holds the two statements that find jobs by a label (the count of an admission and the listing of a batch) to the index
// of the step issue_batches, as the application role under an identity's context, where the row-level policies add their predicates
// (capacityPlans has seeded 30,000 jobs of 60 identities, one in five an issue job). A fifth of the issue jobs carry a label; two
// identities, a typical one and the one with the long history, have a batch of the most a batch is. Neither statement may scan the
// table, and both read jobs_identity_batch: without the index the count reads every job of the identity.
func batchPlans(t *testing.T, admin, app *pgxpool.Pool, p capacity.Profile) {
	ctx := context.Background()
	label := strings.Repeat("d1", 16)
	// A label each for a fifth of the issue jobs, by identity, so that the index holds labels of every identity.
	if _, e := admin.Exec(ctx, `UPDATE reporting_s01.jobs SET batch = md5(tenant || '/' || subject) WHERE kind='issue' AND abs(hashtext(id)) % 5 = 0`); e != nil {
		t.Fatal(e)
	}
	identities := []r.Identity{p.Identity(7), p.Identity(capacity.Hot)}
	for _, who := range identities {
		// Up to the most a batch is, of the identity's own issue jobs.
		if _, e := admin.Exec(ctx, `UPDATE reporting_s01.jobs SET batch=$1 WHERE id IN (SELECT id FROM reporting_s01.jobs WHERE kind='issue' AND tenant=$2 AND issuer=$3 AND subject=$4 ORDER BY created_at DESC LIMIT $5)`, label, who.Tenant, who.Issuer, who.Subject, r.MaxIssueBatch); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := admin.Exec(ctx, "ANALYZE reporting_s01.jobs"); e != nil {
		t.Fatal(e)
	}
	if n := count(t, admin, "SELECT count(*) FROM reporting_s01.jobs WHERE batch IS NOT NULL"); n < 1000 {
		t.Fatalf("%d labelled jobs: the seed is too small for the planner to have a choice", n)
	}
	for _, who := range identities {
		labelled := count(t, admin, "SELECT count(*) FROM reporting_s01.jobs WHERE batch=$1 AND tenant=$2 AND issuer=$3 AND subject=$4", label, who.Tenant, who.Issuer, who.Subject)
		if labelled < 10 {
			t.Fatalf("the identity %s has %d jobs under the label", who.Subject, labelled)
		}
		for _, st := range postgres.BatchStatementsForTests(label) {
			nodes := explain(t, app, who, st)
			t.Logf("%s of %s (%d jobs under the label): %s", st.Name, who.Subject, labelled, describePlan(nodes))
			found := false
			for _, n := range nodes {
				if n.Index == "jobs_identity_batch" {
					found = true
				}
				if n.Type == "Seq Scan" && n.Relation == "jobs" {
					t.Errorf("the %s of %s scans jobs sequentially: %s", st.Name, who.Subject, describePlan(nodes))
				}
			}
			if !found {
				t.Errorf("the %s of %s does not read jobs_identity_batch: %s", st.Name, who.Subject, describePlan(nodes))
			}
		}
	}
	// And the statements answer what the table holds, under the context: the count is the identity's labelled jobs.
	who := identities[0]
	tx, e := app.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(ctx)
	for _, kv := range settingsOf(who) {
		if _, e = tx.Exec(ctx, "SELECT set_config($1,$2,true)", kv[0], kv[1]); e != nil {
			t.Fatal(e)
		}
	}
	st := postgres.BatchStatementsForTests(label)[0]
	want := count(t, admin, "SELECT count(*) FROM reporting_s01.jobs WHERE batch=$1 AND tenant=$2 AND issuer=$3 AND subject=$4", label, who.Tenant, who.Issuer, who.Subject)
	if n := count(t, tx, st.SQL, st.Args(who, nil)...); n != want {
		t.Fatalf("the count answers %d under the context, the table holds %d", n, want)
	}
}
