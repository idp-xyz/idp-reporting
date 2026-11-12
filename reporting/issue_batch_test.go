package reporting_test

// The label of a batch and the snapshot a plan of issues is made from (S24-B, docs/S24B_SCOPE.md, docs/ADR_0025_ISSUE_OPERATIONS.md
// decisions 7 to 10). A batch is many ordinary issues: the label is kept on the job and bound by its key, shown in the issue's views
// and nowhere else, and nothing of it reaches the source product. A job without a label is exactly what it was.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/export/xlsx"
	r "idp.local/reporting/reporting"
)

// Two labels of the platform's id form, as a client makes them.
const (
	batchOne = "0123456789abcdef0123456789abcdef"
	batchTwo = "fedcba9876543210fedcba9876543210"
)

// labelled is the input of an issue of the finance snapshot's row under a label.
func (v *issueEnv) labelled(row int, batch string) r.IssueInput {
	in := v.input(row)
	in.Batch = batch
	return in
}

// An issue job without a label is the bytes it was before labels existed, under the request hash it had: the literals were written by
// the code before this slice (the same values, encoded on main at 9e09866), not derived from this code. A labelled job is the same
// bytes with its label after them, under a hash that binds the label: the hash of the request without it, and the label, digested
// together.
func TestAnIssueJobWithoutALabelIsEncodedAndHashedAsBefore(t *testing.T) {
	const (
		ownerWas    = `{"Tenant":"t","Issuer":"i","Subject":"s","Integration":"n"}`
		queryWas    = `{"schema_version":"1.0","integration_id":"n","dataset":{"id":"d","version":"1"},"company_ids":["c"],"metrics":[{"id":"m","version":"1"}],"dimensions":["x"],"filters":[{"field":"x","operator":"eq","value":"v"}],"sort":[],"as_of":"2026-11-11","timezone":"UTC","page":{"limit":50}}`
		preparedWas = `{"Context":{"Owner":` + ownerWas + `,"SourceTenant":"st"},"Ref":"r","ScopeHandle":"h","QueryHash":"q","Dataset":{"id":"d","version":"1"},"Companies":["c"],"Timezone":"UTC","CurrencyPolicy":null,"Watermark":"w","ExpiresAt":"2026-11-11T07:40:00.123456789Z"}`
		rowHashWas  = "791334f8d2e76403b413eef142df382cc4803ba3a818c8fe437325459a353fec"
		grpHashWas  = "833352d56d346abadfaaba1b5f9538b6da5d427937eb1a690af10a416a31f0d0"
		headWas     = `"Kind":"issue","State":"queued","Key":"k","RequestHash":"`
		midWas      = `","Query":` + queryWas + `,"Prepared":` + preparedWas + `,"Columns":null,"SnapshotID":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","Format":"pdf","ArtifactID":"","ErrorCode":"","Generation":0,"LeaseUntil":"0001-01-01T00:00:00Z","TemplateID":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","TemplateVersion":3,"TemplateSHA256":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",`
		rowTailWas  = `"Template":"{\"a\":1}","RowIndex":2`
		grpTailWas  = `"TemplateSpace":"team","Template":"{\"a\":1}","Group":{"Fields":["x"],"Key":["v\u003c\u0026\u003e\u2028"],"Rows":[0,2],"RowsSHA256":"dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"}`
		rowViewWas  = `{"template_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","template_version":3,"template_sha256":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc","row_index":2}`
		grpViewWas  = `{"number":"AR-000001","template_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","template_version":3,"template_sha256":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc","group":{"fields":["x"],"key":["v\u003c\u0026\u003e\u2028"],"row_count":2,"rows_sha256":"dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"}}`
	)
	owner := r.Owner{Identity: r.Identity{Tenant: "t", Issuer: "i", Subject: "s"}, Integration: "n"}
	read := time.Date(2026, 11, 11, 7, 40, 0, 123456789, time.UTC)
	query := r.QuerySpec{SchemaVersion: "1.0", Integration: "n", Dataset: r.Ref{ID: "d", Version: "1"}, Companies: []string{"c"}, Metrics: []r.Ref{{ID: "m", Version: "1"}}, Dimensions: []string{"x"},
		Filters: []r.Filter{{Field: "x", Operator: "eq", Value: "v"}}, Sort: []r.Sort{}, AsOf: "2026-11-11", Timezone: "UTC", Page: r.PageSpec{Limit: 50}}
	prepared := r.PreparedRead{Context: r.SourceContext{Owner: owner, SourceTenant: "st"}, Ref: "r", ScopeHandle: "h", QueryHash: "q", Dataset: r.Ref{ID: "d", Version: "1"}, Companies: []string{"c"}, Timezone: "UTC", Watermark: "w", ExpiresAt: read}
	tid, sid, sum := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 64)
	group := r.IssueGroup{Fields: []string{"x"}, Key: []string{"v<&>\u2028"}, Rows: []int{0, 2}, RowsSHA256: strings.Repeat("d", 64)}
	rowHash, grpHash := r.IssueRequestHash(tid, 3, sum, sid, 2), r.IssueGroupRequestHash(tid, 3, sum, sid, group)
	if rowHash != rowHashWas || grpHash != grpHashWas {
		t.Fatalf("the request hashes of an issue without a label changed: %s %s", rowHash, grpHash)
	}
	// Without a label the hash of a batch's request is the request's own, for a row and for a group.
	if r.IssueBatchRequestHash(rowHashWas, "") != rowHashWas || r.IssueBatchRequestHash(grpHashWas, "") != grpHashWas {
		t.Fatal("a request without a label is hashed otherwise than it was")
	}
	rowJob := r.Job{ID: "j3", Owner: owner, Kind: "issue", State: "queued", Key: "k", RequestHash: rowHash, Query: query, Prepared: prepared, SnapshotID: sid, Format: "pdf", TemplateID: tid, TemplateVersion: 3, TemplateSHA256: sum, Template: `{"a":1}`, RowIndex: 2}
	grpJob := r.Job{ID: "j4", Owner: owner, Kind: "issue", State: "queued", Key: "k", RequestHash: grpHash, Query: query, Prepared: prepared, SnapshotID: sid, Format: "pdf", TemplateID: tid, TemplateVersion: 3, TemplateSHA256: sum, TemplateSpace: "team", Template: `{"a":1}`, Group: &group}
	rowWas := `{"ID":"j3","Owner":` + ownerWas + `,` + headWas + rowHashWas + midWas + rowTailWas + `}`
	grpWas := `{"ID":"j4","Owner":` + ownerWas + `,` + headWas + grpHashWas + midWas + grpTailWas + `}`
	for name, c := range map[string]struct {
		v   any
		was string
	}{"a row job": {rowJob, rowWas}, "a group job": {grpJob, grpWas}} {
		if b, e := json.Marshal(c.v); e != nil || string(b) != c.was {
			t.Errorf("%s without a label is encoded as\n%s\nand was\n%s (%v)", name, b, c.was, e)
		}
	}
	// The label, when there is one: after everything the job had, and bound by a hash that is the digest of the request's hash and
	// the label together, written out here and digested from the text.
	digestOf := func(text string) string { sum := sha256.Sum256([]byte(text)); return hex.EncodeToString(sum[:]) }
	for name, c := range map[string]struct {
		job           r.Job
		hashWas, tail string
		id            string
	}{"a row job": {rowJob, rowHashWas, rowTailWas, "j3"}, "a group job": {grpJob, grpHashWas, grpTailWas, "j4"}} {
		want := digestOf(`{"Request":"` + c.hashWas + `","Batch":"` + batchOne + `"}`)
		if got := r.IssueBatchRequestHash(c.hashWas, batchOne); got != want || got == c.hashWas || got == r.IssueBatchRequestHash(c.hashWas, batchTwo) {
			t.Errorf("%s: the hash of the labelled request is %s, want %s", name, got, want)
		}
		c.job.Batch, c.job.RequestHash = batchOne, want
		wantJSON := `{"ID":"` + c.id + `","Owner":` + ownerWas + `,` + headWas + want + midWas + c.tail + `,"Batch":"` + batchOne + `"}`
		if b, e := json.Marshal(c.job); e != nil || string(b) != wantJSON {
			t.Errorf("%s with a label is encoded as\n%s\nwant\n%s (%v)", name, b, wantJSON, e)
		}
	}
	// What an issue says of itself in its views is what it said, with the label after the row or the group when it has one.
	row := 2
	rowView := r.IssueSummary{TemplateID: tid, TemplateVersion: 3, TemplateSHA256: sum, RowIndex: &row}
	grpView := r.IssueSummary{Number: "AR-000001", TemplateID: tid, TemplateVersion: 3, TemplateSHA256: sum, Group: group.View()}
	if b, _ := json.Marshal(rowView); string(b) != rowViewWas {
		t.Errorf("the summary of a row issue without a label is\n%s\nand was\n%s", b, rowViewWas)
	}
	if b, _ := json.Marshal(grpView); string(b) != grpViewWas {
		t.Errorf("the summary of a group issue without a label is\n%s\nand was\n%s", b, grpViewWas)
	}
	rowView.Batch = batchOne
	if b, _ := json.Marshal(rowView); string(b) != strings.TrimSuffix(rowViewWas, "}")+`,"batch":"`+batchOne+`"}` {
		t.Errorf("the summary of a labelled row issue is %s", b)
	}
}

// A label is an id of the platform's form and nothing else, and only an issue job carries one: what a store admits (ValidateAdmission)
// and what the service takes.
func TestALabelIsAnIdAndOnlyAnIssueJobCarriesOne(t *testing.T) {
	ctx := context.Background()
	for label, want := range map[string]bool{
		batchOne: true, strings.Repeat("0", 32): true, strings.Repeat("f", 32): true,
		"": false, strings.ToUpper(batchOne): false, batchOne[:31]: false, batchOne + "0": false, strings.Repeat("g", 32): false,
		" " + batchOne[1:]: false, "0123456789abcdef-123456789abcdef0": false, "batch-2026-11": false, strings.Repeat("0", 31) + "\n": false,
	} {
		if r.ValidBatch(label) != want {
			t.Errorf("ValidBatch(%q) is %v", label, !want)
		}
	}
	v := newIssueEnv(t, envOpts{})
	// The service refuses a label that is none before it reads anything; nothing is admitted.
	for _, bad := range []string{strings.ToUpper(batchOne), batchOne[:31], batchOne + "0", "batch-2026-11", strings.Repeat("g", 32)} {
		if _, e := v.s.SubmitIssue(ctx, v.p, v.labelled(1, bad), "bad"); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("a label of another form (%d characters) was taken: %v", len(bad), e)
		}
	}
	if list, e := v.s.Issues(ctx, v.p, 10); e != nil || len(list) != 0 {
		t.Fatal("a refused label admitted a job", list, e)
	}
	// What a store admits: the labelled job as the service made it; not that job under the hash of the request without its label, or
	// of another label; not a label of another form; and no label on a job of another kind.
	j, e := v.s.SubmitIssue(ctx, v.p, v.labelled(1, batchOne), "labelled")
	if e != nil {
		t.Fatal(e)
	}
	stored := v.stored(j.ID)
	plain := r.IssueRequestHash(stored.TemplateID, stored.TemplateVersion, stored.TemplateSHA256, stored.SnapshotID, 1)
	if stored.Batch != batchOne || stored.RequestHash != r.IssueBatchRequestHash(plain, batchOne) || stored.RequestHash == plain || r.ValidateAdmission(stored) != nil {
		t.Fatalf("the stored job: label %q, hash %s (%v)", stored.Batch, stored.RequestHash, r.ValidateAdmission(stored))
	}
	for name, change := range map[string]func(*r.Job){
		"the hash of the request without the label": func(j *r.Job) { j.RequestHash = plain },
		"the hash of another label":                 func(j *r.Job) { j.RequestHash = r.IssueBatchRequestHash(plain, batchTwo) },
		"another label under the job's hash":        func(j *r.Job) { j.Batch = batchTwo },
		"no label under the labelled hash":          func(j *r.Job) { j.Batch = "" },
		"a label in upper case":                     func(j *r.Job) { j.Batch = strings.ToUpper(batchOne) },
		"a label of 31 characters":                  func(j *r.Job) { j.Batch = batchOne[:31] },
		"a label that is words":                     func(j *r.Job) { j.Batch = "the november statements" },
	} {
		bad := stored
		bad.ID, bad.Key = r.NewID(), "other "+name
		change(&bad)
		if e := r.ValidateAdmission(bad); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("%s: ValidateAdmission says %v", name, e)
		}
		if _, e := v.repo.Admit(ctx, bad, r.Quotas{}); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("%s: the store admitted it (%v)", name, e)
		}
	}
	snapshotJob, e := v.s.SubmitSnapshot(ctx, v.p, snapshotQuery2(), "a freeze")
	if e != nil {
		t.Fatal(e)
	}
	exportJob, e := v.s.SubmitExport(ctx, v.p, v.snapshot, "an export")
	if e != nil {
		t.Fatal(e)
	}
	for name, id := range map[string]string{"a snapshot job": snapshotJob.ID, "an export job": exportJob.ID} {
		other := v.stored(id)
		if e := r.ValidateAdmission(other); e != nil {
			t.Fatal(name, e)
		}
		other.ID, other.Key, other.Batch = r.NewID(), "labelled "+name, batchOne
		if e := r.ValidateAdmission(other); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("%s with a label: ValidateAdmission says %v", name, e)
		}
		if _, e := v.repo.Admit(ctx, other, r.Quotas{}); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("%s with a label was admitted (%v)", name, e)
		}
		// Reduced, it is refused with a label too.
		reduced := r.ReduceJob(v.stored(id))
		reduced.Batch = batchOne
		if e := r.ValidateReduced(reduced); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("%s reduced with a label: %v", name, e)
		}
	}
	// Retention keeps the label: the reduced job is the labelled job without its frozen read, and no other label fits its hash.
	reduced := r.ReduceJob(stored)
	if reduced.Batch != batchOne || r.ValidateReduced(reduced) != nil {
		t.Fatalf("the reduced job: %q %v", reduced.Batch, r.ValidateReduced(reduced))
	}
	for _, other := range []string{"", batchTwo} {
		bad := reduced
		bad.Batch = other
		if e := r.ValidateReduced(bad); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("a reduced job whose label became %q: %v", other, e)
		}
	}
}

// The label is kept on the job, bound by the job's key (a replay with another label, or with none, is a conflict, both ways), shown
// in the issue's views, before and after the job ran and after retention, and in no other view; the record, the file and everything the
// product is asked are what they are without it.
func TestTheLabelIsBoundByTheKeyShownInTheIssuesViewsAndNeverReachesTheProduct(t *testing.T) {
	ctx := context.Background()
	v := newIssueEnv(t, envOpts{})
	j, e := v.s.SubmitIssue(ctx, v.p, v.labelled(1, batchOne), "k1")
	if e != nil || j.Issue == nil || j.Issue.Batch != batchOne || j.State != "queued" || j.Issue.Number != "" {
		t.Fatalf("the admitted job: %+v %+v %v", j, j.Issue, e)
	}
	// The replay is the job; another label under the key, or none, is another request.
	if again, e := v.s.SubmitIssue(ctx, v.p, v.labelled(1, batchOne), "k1"); e != nil || again.ID != j.ID || again.Issue.Batch != batchOne {
		t.Fatal(again, e)
	}
	if _, e := v.s.SubmitIssue(ctx, v.p, v.labelled(1, batchTwo), "k1"); !errors.Is(e, r.ErrConflict) {
		t.Fatal("the key of a labelled job replayed with another label:", e)
	}
	if _, e := v.s.SubmitIssue(ctx, v.p, v.input(1), "k1"); !errors.Is(e, r.ErrConflict) {
		t.Fatal("the key of a labelled job replayed without a label:", e)
	}
	// And the other way round: a job without a label is not given one by a replay.
	plain := v.submit(1, "k0")
	if plain.Issue.Batch != "" {
		t.Fatalf("a job without a label shows %q", plain.Issue.Batch)
	}
	if _, e := v.s.SubmitIssue(ctx, v.p, v.labelled(1, batchOne), "k0"); !errors.Is(e, r.ErrConflict) {
		t.Fatal("the key of a job without a label replayed with one:", e)
	}
	if again, e := v.s.SubmitIssue(ctx, v.p, v.input(1), "k0"); e != nil || again.ID != plain.ID {
		t.Fatal(again, e)
	}
	// The same document under two keys of one batch is two jobs: a label does not make documents unique.
	twin, e := v.s.SubmitIssue(ctx, v.p, v.labelled(1, batchOne), "k2")
	if e != nil || twin.ID == j.ID {
		t.Fatal(twin, e)
	}
	// The worker issues the three. What the product was asked about the labelled jobs is what it was asked about the one without a
	// label, job id apart: nothing it receives says the label.
	for range 3 {
		if ran, e := v.run(); !ran || e != nil {
			t.Fatal(ran, e)
		}
	}
	if len(v.finance.intents) != 3 || len(v.finance.confirmed) != 3 {
		t.Fatalf("the product was asked to prepare %d documents and confirm %d", len(v.finance.intents), len(v.finance.confirmed))
	}
	byJob := map[string]r.IssueIntent{}
	for _, intent := range v.finance.intents {
		byJob[intent.JobID] = intent
	}
	labelledIntent, plainIntent := byJob[j.ID], byJob[plain.ID]
	labelledIntent.JobID = plainIntent.JobID
	if a, b := r.Digest(labelledIntent), r.Digest(plainIntent); a != b {
		t.Fatal("the product was asked something else about the labelled job than about the same issue without a label")
	}
	asked, _ := json.Marshal([]any{v.finance.intents, v.finance.prepared, v.finance.confirmed, v.finance.receipts})
	if strings.Contains(string(asked), batchOne) || strings.Contains(strings.ToLower(string(asked)), "batch") {
		t.Fatalf("something the product was asked or answered says the label: %s", asked)
	}
	// Every view of the issue shows the label: the job, the replay, the cancel's answer, the record's view, the listings.
	done := v.job(j.ID)
	if done.State != "succeeded" || done.Issue.Batch != batchOne || done.Issue.Number == "" {
		t.Fatalf("the job: %+v %+v", done, done.Issue)
	}
	if again, e := v.s.SubmitIssue(ctx, v.p, v.labelled(1, batchOne), "k1"); e != nil || again.Issue.Batch != batchOne || again.Issue.Number != done.Issue.Number {
		t.Fatal(again, e)
	}
	if c, e := v.s.Cancel(ctx, v.p, j.ID); e != nil || c.Issue.Batch != batchOne {
		t.Fatal(c, e)
	}
	view, e := v.s.Issue(ctx, v.p, j.ID)
	if e != nil || view.Batch != batchOne || view.Number != done.Issue.Number {
		t.Fatalf("%+v %v", view, e)
	}
	if b, _ := json.Marshal(view); !strings.Contains(string(b), `"row_index":1,"batch":"`+batchOne+`"`) {
		t.Fatalf("the issue's view in JSON: %s", b)
	}
	list, e := v.s.Issues(ctx, v.p, 10)
	if e != nil || len(list) != 3 || list[0].ID != twin.ID || list[0].Batch != batchOne || list[1].ID != plain.ID || list[1].Batch != "" || list[2].ID != j.ID || list[2].Batch != batchOne {
		t.Fatalf("the listing: %+v %v", list, e)
	}
	jobs, e := v.s.Jobs(ctx, v.p, r.JobListing{Limit: 10, Kind: "issue"})
	if e != nil || len(jobs) != 3 || jobs[0].Issue.Batch != batchOne || jobs[1].Issue.Batch != "" || jobs[2].Issue.Batch != batchOne {
		t.Fatalf("the jobs: %+v %v", jobs, e)
	}
	// A job without a label says nothing of one, and neither does any other kind of job: no key at all. (The two are cancelled
	// again, so that nothing waits on the snapshot when retention comes for it below.)
	freeze, e := v.s.SubmitSnapshot(ctx, v.p, snapshotQuery2(), "a freeze")
	if e != nil {
		t.Fatal(e)
	}
	export, e := v.s.SubmitExport(ctx, v.p, v.snapshot, "an export")
	if e != nil {
		t.Fatal(e)
	}
	for name, shown := range map[string]any{"an issue without a label": v.job(plain.ID), "a snapshot job": freeze, "an export job": export} {
		if b, _ := json.Marshal(shown); strings.Contains(string(b), "batch") {
			t.Errorf("%s says something of a batch: %s", name, b)
		}
	}
	for _, id := range []string{freeze.ID, export.ID} {
		if c, e := v.s.Cancel(ctx, v.p, id); e != nil || c.State != "cancelled" {
			t.Fatal(c, e)
		}
	}
	// The record and the file are those of the issue without a label: neither holds the label.
	rec, e := v.repo.Issue(ctx, v.p.Identity, j.ID)
	if e != nil {
		t.Fatal(e)
	}
	file, e := v.repo.Artifact(ctx, v.p.Identity, rec.ArtifactID)
	if e != nil {
		t.Fatal(e)
	}
	for name, kept := range map[string]any{"the issue record": rec, "the issued file's row": file} {
		if b, _ := json.Marshal(kept); strings.Contains(string(b), batchOne) || strings.Contains(string(b), "Batch") {
			t.Errorf("%s holds the label: %s", name, b)
		}
	}
	// After the read has expired and retention has taken the file and reduced the job, the label is still the job's, and still shown.
	v.clock.Advance(contractsim.DefaultReadLifetime + productSkew + 2*time.Minute)
	if res, e := v.s.Sweep(ctx, r.SweepOptions{Grace: time.Minute}); e != nil || res.Jobs < 3 {
		t.Fatalf("the sweep: %+v %v", res, e)
	}
	if kept := v.stored(j.ID); !kept.Reduced || kept.Batch != batchOne {
		t.Fatalf("the reduced job: reduced %v, label %q", kept.Reduced, kept.Batch)
	}
	if after := v.job(j.ID); !after.Expired || after.Issue.Batch != batchOne || after.Issue.Number != done.Issue.Number {
		t.Fatalf("the job after retention: %+v %+v", after, after.Issue)
	}
	if after, e := v.s.Issue(ctx, v.p, j.ID); e != nil || !after.Expired || after.Batch != batchOne {
		t.Fatalf("%+v %v", after, e)
	}
	if page, e := v.s.IssuesPage(ctx, v.p, r.IssueListing{Limit: 10, Batch: batchOne}); e != nil || len(page) != 2 || page[0].ID != twin.ID || page[1].ID != j.ID {
		t.Fatalf("the batch after retention: %+v %v", page, e)
	}
}

// IssuesPage lists the issues of one label, in every state, newest first, in pages that start after the last issue of the page before;
// the caller's own alone: another identity that used the same label sees its own issues and none of the caller's. Without a label and a
// cursor it is the listing Issues was.
func TestIssuesPageListsABatchInEveryStateInPagesForItsIdentityAlone(t *testing.T) {
	ctx := context.Background()
	v := newIssueEnv(t, envOpts{})
	ids := func(list []r.IssueView) string {
		out := []string{}
		for _, i := range list {
			out = append(out, i.ID)
		}
		return strings.Join(out, " ")
	}
	// Five issues under the first label, in every state a job has; two under the second; two without a label.
	succeeded, e := v.s.SubmitIssue(ctx, v.p, v.labelled(0, batchOne), "a")
	if e != nil {
		t.Fatal(e)
	}
	if ran, e := v.run(); !ran || e != nil {
		t.Fatal(ran, e)
	}
	failed, e := v.s.SubmitIssue(ctx, v.p, v.labelled(1, batchOne), "b")
	if e != nil {
		t.Fatal(e)
	}
	v.issuer.checkErr = r.ErrUnsupported
	if _, e := v.run(); !errors.Is(e, r.ErrUnsupported) {
		t.Fatal(e)
	}
	v.issuer.checkErr = nil
	other1 := v.submit(2, "c")
	cancelled, e := v.s.SubmitIssue(ctx, v.p, v.labelled(2, batchOne), "d")
	if e != nil {
		t.Fatal(e)
	}
	if c, e := v.s.Cancel(ctx, v.p, cancelled.ID); e != nil || c.State != "cancelled" {
		t.Fatal(c, e)
	}
	second1, e := v.s.SubmitIssue(ctx, v.p, v.labelled(0, batchTwo), "e")
	if e != nil {
		t.Fatal(e)
	}
	running, e := v.s.SubmitIssue(ctx, v.p, v.labelled(0, batchOne), "f")
	if e != nil {
		t.Fatal(e)
	}
	// The oldest queued job is the plain one, then the second label's; the fourth claim is the one that stays running.
	for _, want := range []string{other1.ID, second1.ID} {
		c, e := v.repo.Claim(ctx, time.Minute)
		if e != nil || c == nil || c.Job.ID != want {
			t.Fatal(c, e)
		}
		if e = v.repo.Fail(ctx, *c, "EXECUTION_FAILED"); e != nil {
			t.Fatal(e)
		}
	}
	if c, e := v.repo.Claim(ctx, time.Minute); e != nil || c == nil || c.Job.ID != running.ID {
		t.Fatal(c, e)
	}
	queued, e := v.s.SubmitIssue(ctx, v.p, v.labelled(1, batchOne), "g")
	if e != nil {
		t.Fatal(e)
	}
	other2 := v.submit(1, "h")
	second2, e := v.s.SubmitIssue(ctx, v.p, v.labelled(1, batchTwo), "i")
	if e != nil {
		t.Fatal(e)
	}
	// The whole listing is what it was: nine issues, newest first.
	all, e := v.s.Issues(ctx, v.p, 100)
	if want := strings.Join([]string{second2.ID, other2.ID, queued.ID, running.ID, second1.ID, cancelled.ID, other1.ID, failed.ID, succeeded.ID}, " "); e != nil || ids(all) != want {
		t.Fatalf("the listing: %s (%v)\nwant %s", ids(all), e, want)
	}
	if same, e := v.s.IssuesPage(ctx, v.p, r.IssueListing{Limit: 100}); e != nil || ids(same) != ids(all) {
		t.Fatal("a page without a label or a cursor is not the listing", ids(same), e)
	}
	// The first label's: five, in every state, newest first.
	first, e := v.s.IssuesPage(ctx, v.p, r.IssueListing{Limit: 100, Batch: batchOne})
	if want := strings.Join([]string{queued.ID, running.ID, cancelled.ID, failed.ID, succeeded.ID}, " "); e != nil || ids(first) != want {
		t.Fatalf("the first batch: %s (%v)\nwant %s", ids(first), e, want)
	}
	states := []string{}
	for _, i := range first {
		states = append(states, i.State)
		if i.Batch != batchOne {
			t.Errorf("an entry of the batch shows the label %q", i.Batch)
		}
	}
	if got := strings.Join(states, " "); got != "queued running cancelled failed succeeded" || first[4].Number == "" || first[3].ErrorCode != "UNSUPPORTED_COMBINATION" {
		t.Fatalf("the states of the batch: %s; %+v", got, first)
	}
	if two, e := v.s.IssuesPage(ctx, v.p, r.IssueListing{Limit: 100, Batch: batchTwo}); e != nil || ids(two) != second2.ID+" "+second1.ID {
		t.Fatalf("the second batch: %s (%v)", ids(two), e)
	}
	// In pages of two: each starts after the last issue of the one before, and the page after the last is empty.
	page1, e := v.s.IssuesPage(ctx, v.p, r.IssueListing{Limit: 2, Batch: batchOne})
	if e != nil || ids(page1) != queued.ID+" "+running.ID {
		t.Fatal(ids(page1), e)
	}
	page2, e := v.s.IssuesPage(ctx, v.p, r.IssueListing{Limit: 2, Batch: batchOne, Before: page1[1].ID})
	if e != nil || ids(page2) != cancelled.ID+" "+failed.ID {
		t.Fatal(ids(page2), e)
	}
	page3, e := v.s.IssuesPage(ctx, v.p, r.IssueListing{Limit: 2, Batch: batchOne, Before: page2[1].ID})
	if e != nil || ids(page3) != succeeded.ID {
		t.Fatal(ids(page3), e)
	}
	if page4, e := v.s.IssuesPage(ctx, v.p, r.IssueListing{Limit: 2, Batch: batchOne, Before: page3[0].ID}); e != nil || len(page4) != 0 {
		t.Fatal(ids(page4), e)
	}
	// The cursor is any job of the caller's: an issue of another batch, or of none, pages the batch from where that job stands.
	if after, e := v.s.IssuesPage(ctx, v.p, r.IssueListing{Limit: 10, Batch: batchOne, Before: second1.ID}); e != nil || ids(after) != cancelled.ID+" "+failed.ID+" "+succeeded.ID {
		t.Fatal(ids(after), e)
	}
	// The cursor without a label pages the whole listing.
	if rest, e := v.s.IssuesPage(ctx, v.p, r.IssueListing{Limit: 3, Before: running.ID}); e != nil || ids(rest) != second1.ID+" "+cancelled.ID+" "+other1.ID {
		t.Fatal(ids(rest), e)
	}
	// A label nobody used and a cursor that is no job of the caller's give an empty page; what is not an id is refused.
	if none, e := v.s.IssuesPage(ctx, v.p, r.IssueListing{Limit: 10, Batch: strings.Repeat("9", 32)}); e != nil || none == nil || len(none) != 0 {
		t.Fatal(none, e)
	}
	if none, e := v.s.IssuesPage(ctx, v.p, r.IssueListing{Limit: 10, Batch: batchOne, Before: strings.Repeat("9", 32)}); e != nil || len(none) != 0 {
		t.Fatal(none, e)
	}
	for name, bad := range map[string]r.IssueListing{
		"a label in upper case": {Limit: 10, Batch: strings.ToUpper(batchOne)}, "a label that is words": {Limit: 10, Batch: "november"},
		"a cursor that is no id": {Limit: 10, Before: "x"}, "no limit": {Batch: batchOne}, "a limit over the listing's": {Limit: r.MaxIssueListing + 1, Batch: batchOne},
	} {
		if _, e := v.s.IssuesPage(ctx, v.p, bad); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("%s: %v", name, e)
		}
	}
	// Another identity used the same label for its own issue: each lists its own under it, and neither the other's.
	stranger := v.p
	stranger.Subject = "a_colleague"
	owner := contractsim.DemoOwner(stranger, contractsim.FinanceIntegration)
	v.finance.Grant(owner, contractsim.DefaultGrant())
	frozen, e := v.s.SubmitSnapshot(ctx, stranger, contractsim.FinancialQuery(), "theirs")
	if e != nil {
		t.Fatal(e)
	}
	// The job the caller left running keeps its lease; the worker takes the caller's three queued issues, then the colleague's freeze.
	for range 4 {
		if ran, e := v.run(); !ran || e != nil {
			t.Fatal(ran, e)
		}
	}
	theirSnapshot, e := v.s.Job(ctx, stranger, frozen.ID)
	if e != nil || theirSnapshot.SnapshotID == "" {
		t.Fatal(theirSnapshot, e)
	}
	theirs, e := v.s.SubmitIssue(ctx, stranger, r.IssueInput{TemplateID: templateID, TemplateVersion: 3, Template: []byte(template), SnapshotID: theirSnapshot.SnapshotID, Batch: batchOne}, "a")
	if e != nil {
		t.Fatal(e)
	}
	if list, e := v.s.IssuesPage(ctx, stranger, r.IssueListing{Limit: 100, Batch: batchOne}); e != nil || ids(list) != theirs.ID {
		t.Fatalf("the colleague's batch: %s (%v)", ids(list), e)
	}
	if list, e := v.s.IssuesPage(ctx, v.p, r.IssueListing{Limit: 100, Batch: batchOne}); e != nil || len(list) != 5 || strings.Contains(ids(list), theirs.ID) {
		t.Fatalf("the caller's batch after a colleague used the label: %s (%v)", ids(list), e)
	}
	// The colleague's cursor is not the caller's job: an empty page, not the colleague's position in the caller's batch.
	if list, e := v.s.IssuesPage(ctx, v.p, r.IssueListing{Limit: 100, Batch: batchOne, Before: theirs.ID}); e != nil || len(list) != 0 {
		t.Fatal(ids(list), e)
	}
	// A principal that holds no product lists nothing; one that is no identity is refused.
	none := v.p
	none.Integrations = nil
	if list, e := v.s.IssuesPage(ctx, none, r.IssueListing{Limit: 10, Batch: batchOne}); e != nil || len(list) != 0 {
		t.Fatal(list, e)
	}
	if _, e := v.s.IssuesPage(ctx, r.Principal{}, r.IssueListing{Limit: 10, Batch: batchOne}); !errors.Is(e, r.ErrNotFound) {
		t.Fatal(e)
	}
}

// askedSource is a product whose source calls are counted by name: what a plan's snapshot asks of it.
type askedSource struct {
	*product
	mu    sync.Mutex
	calls map[string]int
}

func (a *askedSource) count(name string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.calls == nil {
		a.calls = map[string]int{}
	}
	a.calls[name]++
}
func (a *askedSource) DescribeCatalog(ctx context.Context, sc r.SourceContext) ([]r.Dataset, error) {
	a.count("DescribeCatalog")
	return a.product.DescribeCatalog(ctx, sc)
}
func (a *askedSource) PrepareRead(ctx context.Context, sc r.SourceContext, q r.QuerySpec, hash string) (r.PreparedRead, error) {
	a.count("PrepareRead")
	return a.product.PrepareRead(ctx, sc, q, hash)
}
func (a *askedSource) ReadPage(ctx context.Context, sc r.SourceContext, p r.PreparedRead, cursor string, limit int) (r.SourcePage, error) {
	a.count("ReadPage")
	return a.product.ReadPage(ctx, sc, p, cursor, limit)
}
func (a *askedSource) AuthorizeCurrent(ctx context.Context, sc r.SourceContext, p r.PreparedRead) error {
	a.count("AuthorizeCurrent")
	return a.product.AuthorizeCurrent(ctx, sc, p)
}
func (a *askedSource) PrepareDocument(ctx context.Context, sc r.SourceContext, in r.IssueIntent) (r.IssueReservation, error) {
	a.count("PrepareDocument")
	return a.product.PrepareDocument(ctx, sc, in)
}

// IssuableSnapshot is the snapshot a plan is made from: it refuses what SubmitIssue refuses before it looks at a row or a group, with
// SubmitIssue's own error in each case, asks the source for the snapshot's authorization once and for nothing else, and writes nothing.
func TestIssuableSnapshotRefusesWhatAnIssueWouldAndAsksTheSourceOnce(t *testing.T) {
	ctx := context.Background()
	// same says that the plan's snapshot and an issue of row 0 are refused alike, and with what.
	same := func(t *testing.T, s *r.Service, p r.Principal, snapshot string, groups bool, want error) {
		t.Helper()
		_, planErr := s.IssuableSnapshot(ctx, p, snapshot, groups)
		_, issueErr := s.SubmitIssue(ctx, p, r.IssueInput{TemplateID: templateID, TemplateVersion: 3, Template: []byte(template), SnapshotID: snapshot}, r.NewID())
		if !errors.Is(planErr, want) {
			t.Fatalf("the plan's snapshot: %v, want %v", planErr, want)
		}
		if !groups && !errors.Is(issueErr, want) {
			t.Fatalf("an issue is refused with %v where the plan's snapshot is refused with %v", issueErr, want)
		}
	}
	t.Run("the snapshot, and one question to the source", func(t *testing.T) {
		v := newIssueEnv(t, envOpts{})
		asked := &askedSource{product: v.finance}
		s, e := r.NewService(r.Config{Repository: v.repo, Connections: []r.Connection{{Tenant: v.p.Tenant, Integration: contractsim.FinanceIntegration, SourceTenant: "tenant_a", Adapter: asked}}, CursorKey: []byte("01234567890123456789012345678901"), Writer: xlsx.Writer{}, Formats: map[string]r.WorkbookWriter{"pdf": fakePDF{}}, Issuer: v.issuer, Now: v.clock.Now})
		if e != nil {
			t.Fatal(e)
		}
		before, e := v.repo.Jobs(ctx, v.p.Identity, r.JobListing{Integrations: v.p.Integrations, Limit: 100})
		if e != nil {
			t.Fatal(e)
		}
		for _, groups := range []bool{false, true} {
			asked.calls = nil
			snap, e := s.IssuableSnapshot(ctx, v.p, v.snapshot, groups)
			if e != nil || snap.ID != v.snapshot || len(snap.Result.Rows) != 3 || snap.Owner != v.owner {
				t.Fatalf("groups %v: %+v %v", groups, snap.Owner, e)
			}
			if len(asked.calls) != 1 || asked.calls["AuthorizeCurrent"] != 1 {
				t.Fatalf("groups %v: the source was asked %v, want its authorization once", groups, asked.calls)
			}
		}
		// The admission of an issue asks the same question, and no other.
		asked.calls = nil
		if _, e := s.SubmitIssue(ctx, v.p, v.input(0), "one"); e != nil {
			t.Fatal(e)
		}
		if len(asked.calls) != 1 || asked.calls["AuthorizeCurrent"] != 1 {
			t.Fatalf("the admission of an issue asked the source %v", asked.calls)
		}
		// The snapshots asked for wrote nothing: the store holds the jobs it held, and the one issue admitted since.
		after, e := v.repo.Jobs(ctx, v.p.Identity, r.JobListing{Integrations: v.p.Integrations, Limit: 100})
		if e != nil || len(after) != len(before)+1 || len(v.finance.intents) != 0 {
			t.Fatalf("%d jobs before, %d after, %d intents (%v)", len(before), len(after), len(v.finance.intents), e)
		}
	})
	t.Run("who and what", func(t *testing.T) {
		v := newIssueEnv(t, envOpts{})
		same(t, v.s, v.p, "not an id", false, r.ErrNotFound)
		same(t, v.s, v.p, strings.Repeat("0", 32), false, r.ErrNotFound)
		same(t, v.s, v.p, strings.ToUpper(v.snapshot), false, r.ErrNotFound)
		stranger := v.p
		stranger.Subject = "a_colleague"
		same(t, v.s, stranger, v.snapshot, false, r.ErrNotFound)
		same(t, v.s, r.Principal{}, v.snapshot, false, r.ErrNotFound)
		// The caller no longer holds the snapshot's product.
		without := v.p
		without.Integrations = []string{contractsim.ShipmentIntegration}
		same(t, v.s, without, v.snapshot, false, r.ErrDenied)
		// The source cannot be asked, then refuses.
		v.finance.SetUnavailable(true)
		same(t, v.s, v.p, v.snapshot, false, r.ErrUnavailable)
		v.finance.SetUnavailable(false)
		v.finance.Revoke(v.owner)
		same(t, v.s, v.p, v.snapshot, false, r.ErrDenied)
	})
	t.Run("a product that cannot issue, or cannot issue groups", func(t *testing.T) {
		hidden := newIssueEnv(t, envOpts{hideAuthority: true})
		same(t, hidden.s, hidden.p, hidden.snapshot, false, r.ErrUnsupported)
		same(t, hidden.s, hidden.p, hidden.snapshot, true, r.ErrUnsupported)
		one := newIssueEnv(t, envOpts{contractOne: true})
		if _, e := one.s.IssuableSnapshot(ctx, one.p, one.snapshot, false); e != nil {
			t.Fatal("a product of contract version 1 issues rows:", e)
		}
		if _, e := one.s.IssuableSnapshot(ctx, one.p, one.snapshot, true); !errors.Is(e, r.ErrUnsupported) {
			t.Fatal("a product of contract version 1 was planned by group:", e)
		}
		// A group issue of that product is refused with the same error, as the plan by group is.
		v, snap := newGroupEnv(t, envOpts{contractOne: true})
		g := groupOf(t, snap, []string{"customer.id"}, []string{"customer_a"}, 0, 2, 4)
		if _, e := v.s.SubmitIssue(ctx, v.p, groupInput(v, snap, g), "group"); !errors.Is(e, r.ErrUnsupported) {
			t.Fatal(e)
		}
	})
	t.Run("a service that cannot issue", func(t *testing.T) {
		v := newIssueEnv(t, envOpts{})
		connections := []r.Connection{{Tenant: v.p.Tenant, Integration: contractsim.FinanceIntegration, SourceTenant: "tenant_a", Adapter: v.finance}}
		noIssuer, e := r.NewService(r.Config{Repository: v.repo, Connections: connections, CursorKey: []byte("01234567890123456789012345678901"), Writer: xlsx.Writer{}, Formats: map[string]r.WorkbookWriter{"pdf": fakePDF{}}, Now: v.clock.Now})
		if e != nil {
			t.Fatal(e)
		}
		noPDF, e := r.NewService(r.Config{Repository: v.repo, Connections: connections, CursorKey: []byte("01234567890123456789012345678901"), Writer: xlsx.Writer{}, Issuer: v.issuer, Now: v.clock.Now})
		if e != nil {
			t.Fatal(e)
		}
		for name, s := range map[string]*r.Service{"no issuer": noIssuer, "an issuer without the PDF format": noPDF} {
			// Whatever else is wrong: the service is asked first, and the snapshot is not read.
			for _, snapshot := range []string{v.snapshot, strings.Repeat("0", 32), "not an id"} {
				if _, e := s.IssuableSnapshot(ctx, v.p, snapshot, false); !errors.Is(e, r.ErrUnsupported) {
					t.Errorf("%s: %v", name, e)
				}
				if _, e := s.SubmitIssue(ctx, v.p, r.IssueInput{TemplateID: templateID, TemplateVersion: 3, Template: []byte(template), SnapshotID: snapshot}, "k"); !errors.Is(e, r.ErrUnsupported) {
					t.Errorf("%s, an issue: %v", name, e)
				}
			}
		}
	})
	t.Run("a read that has expired", func(t *testing.T) {
		// A working snapshot ends with its read: once that is over it cannot be read as it was frozen, for a plan as for an issue.
		v := newIssueEnv(t, envOpts{})
		if _, e := v.s.IssuableSnapshot(ctx, v.p, v.snapshot, false); e != nil {
			t.Fatal(e)
		}
		v.clock.Advance(contractsim.DefaultReadLifetime + productSkew + time.Second)
		same(t, v.s, v.p, v.snapshot, false, r.ErrIntegrity)
		// A snapshot that is kept beyond its read (the source vouches for the scope) is still shown, and not issued from: the product
		// checks a row against its own frozen rows, which are gone. The plan is refused as the issue is.
		w := newIssueEnv(t, envOpts{})
		w.finance.SetScopeLifetime(24 * time.Hour)
		j, e := w.s.SubmitKeptSnapshot(ctx, w.p, snapshotQuery2(), "kept")
		if e != nil {
			t.Fatal(e)
		}
		if ran, e := w.run(); !ran || e != nil {
			t.Fatal(ran, e)
		}
		kept := w.job(j.ID).SnapshotID
		if _, e := w.s.IssuableSnapshot(ctx, w.p, kept, false); e != nil {
			t.Fatal("a kept snapshot whose read lasts:", e)
		}
		w.clock.Advance(contractsim.DefaultReadLifetime + productSkew + time.Second)
		if _, e := w.s.AuthorizedSnapshot(ctx, w.p, kept); e != nil {
			t.Fatal("the kept snapshot is no longer shown:", e)
		}
		same(t, w.s, w.p, kept, false, r.ErrDenied)
		same(t, w.s, w.p, kept, true, r.ErrDenied)
	})
}
