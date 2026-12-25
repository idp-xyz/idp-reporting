package httpapi_test

// The label of a batch over HTTP (S24-B, docs/S24B_SCOPE.md, docs/ADR_0025_ISSUE_OPERATIONS.md decision 9): POST /issues takes an
// optional `batch`, an id the client makes; the job keeps it, the Idempotency-Key binds it, the views of the issue show it, and GET
// /issues?batch=<id> lists the batch's issues of the caller. At most 500 issue jobs of one identity carry one label. It is a label and
// nothing else: an issue without it is the request and the answer it was.

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	r "idp.local/reporting/reporting"
)

const (
	labelOne = "0123456789abcdef0123456789abcdef"
	labelTwo = "fedcba9876543210fedcba9876543210"
)

// labelled asks for the issue of a row of the environment's template under a label and a key, through h.
func (c *planHTTP) labelled(row int, batch any, key string) *httptest.ResponseRecorder {
	b, _ := json.Marshal(map[string]any{"template_id": c.template, "version": 1, "snapshot_id": c.snapshot, "row_index": row, "batch": batch})
	return requestWithKey(c.api, "POST", apiBase+"/issues", b, key)
}

// listed is GET /issues with the query, decoded: the ids, newest first, and the entries.
func (c *planHTTP) listed(query string) ([]string, []map[string]any) {
	c.t.Helper()
	w := request(c.api, "GET", apiBase+"/issues"+query, nil, true)
	var entries []map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &entries) != nil || entries == nil {
		c.t.Fatalf("GET /issues%s: %d %s", query, w.Code, w.Body.String())
	}
	ids := []string{}
	for _, entry := range entries {
		ids = append(ids, entry["issue_id"].(string))
	}
	return ids, entries
}

// jobOf decodes a job view and returns its id and its issue summary.
func jobOf(t *testing.T, w *httptest.ResponseRecorder, status int) (string, map[string]any) {
	t.Helper()
	var view map[string]any
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &view) != nil {
		t.Fatalf("%d %s, want %d", w.Code, w.Body.String(), status)
	}
	issue, _ := view["issue"].(map[string]any)
	if issue == nil {
		t.Fatalf("no issue summary: %s", w.Body.String())
	}
	return view["job_id"].(string), issue
}

// The label is taken at admission, bound by the key both ways, and shown wherever the issue is shown, before and after the job ran;
// a request without a label, and its answers, say nothing of one; a label that is not an id is no request.
func TestTheBatchLabelIsBoundByTheKeyAndShownInTheIssuesViews(t *testing.T) {
	c := newPlanHTTP(t, nil, nil)
	c.publish()
	w := c.labelled(1, labelOne, "k1")
	id, issue := jobOf(t, w, 202)
	if issue["batch"] != labelOne || issue["row_index"] != 1.0 || w.Header().Get("Location") != apiBase+"/jobs/"+id {
		t.Fatalf("the admitted job: %s", w.Body.String())
	}
	// The label is the last thing the summary says of the admitted job, after its row.
	if !strings.Contains(w.Body.String(), `"row_index":1,"batch":"`+labelOne+`"}`) {
		t.Fatalf("the summary of the admitted job: %s", w.Body.String())
	}
	// The same request under the key is the job; the key with another label, or with none, is another request under a used key.
	if again, _ := jobOf(t, c.labelled(1, labelOne, "k1"), 202); again != id {
		t.Fatal("the replay is another job")
	}
	refused(t, "the key with another label", c.labelled(1, labelTwo, "k1"), 409, "IDEMPOTENCY_CONFLICT")
	refused(t, "the key without the label", c.issue(c.template, map[string]any{"row_index": 1}, "k1"), 409, "IDEMPOTENCY_CONFLICT")
	// A job without a label says nothing of one, and is not given one by a replay.
	plain := c.issue(c.template, map[string]any{"row_index": 1}, "k0")
	plainID, _ := jobOf(t, plain, 202)
	if strings.Contains(plain.Body.String(), "batch") {
		t.Fatalf("a job without a label says something of a batch: %s", plain.Body.String())
	}
	refused(t, "the key of a job without a label, with one", c.labelled(1, labelOne, "k0"), 409, "IDEMPOTENCY_CONFLICT")
	// A label that is present is an id of the platform's form: anything else is no request, and admits nothing.
	for name, bad := range map[string]any{
		"empty": "", "in upper case": strings.ToUpper(labelOne), "of 31 characters": labelOne[:31], "of 33 characters": labelOne + "0", "not hexadecimal": strings.Repeat("g", 32),
		"words": "the november statements", "with a space before it": " " + labelOne[1:], "a number": 12345, "a list": []string{labelOne}, "an object": map[string]string{"id": labelOne}, "true": true,
	} {
		refused(t, "a label "+name, c.labelled(2, bad, "bad "+name), 400, "INVALID_REQUEST")
	}
	if w := requestWithKey(c.api, "POST", apiBase+"/issues", []byte(`{"template_id":"`+c.template+`","version":1,"snapshot_id":"`+c.snapshot+`","row_index":2,"batch":null}`), "null"); w.Code != 400 {
		t.Fatal("a label that is null:", w.Code, w.Body.String())
	}
	if ids, _ := c.listed("?limit=100"); len(ids) != 2 {
		t.Fatalf("a refused label admitted a job: %v", ids)
	}
	// Every view of the issue shows the label: the job, the record's route, the listings.
	shows := func(what string, body string, label string) {
		t.Helper()
		if label == "" && strings.Contains(body, "batch") {
			t.Fatalf("%s says something of a batch: %s", what, body)
		}
		if label != "" && strings.Count(body, `"batch":"`+label+`"`) != 1 {
			t.Fatalf("%s does not show the label once: %s", what, body)
		}
	}
	everyView := func(when string) {
		t.Helper()
		for what, path := range map[string]string{"GET /jobs/{id}": "/jobs/", "GET /issues/{id}": "/issues/"} {
			shows(what+" "+when, request(c.api, "GET", apiBase+path+id, nil, true).Body.String(), labelOne)
			shows(what+" of the job without a label "+when, request(c.api, "GET", apiBase+path+plainID, nil, true).Body.String(), "")
		}
		for _, path := range []string{"/issues?limit=10", "/jobs?kind=issue&limit=10"} {
			body := request(c.api, "GET", apiBase+path, nil, true).Body.String()
			shows("GET "+path+" "+when, body, labelOne)
		}
		shows("the replay "+when, c.labelled(1, labelOne, "k1").Body.String(), labelOne)
	}
	everyView("while the job is queued")
	// The worker issues both: the views show the label beside the product's number.
	for range 2 {
		if _, e := c.service.RunOne(t.Context()); e != nil {
			t.Fatal(e)
		}
	}
	everyView("after the job succeeded")
	var done r.IssueView
	if w := request(c.api, "GET", apiBase+"/issues/"+id, nil, true); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &done) != nil || done.State != "succeeded" || done.Batch != labelOne || done.Number != "AR-000001" || done.RowIndex == nil || *done.RowIndex != 1 {
		t.Fatalf("the issued document: %d %s", w.Code, w.Body.String())
	}
	// What the product holds for the job knows nothing of the label, and neither does the file's name.
	theirs, held := c.source.IssueRecord(id)
	if b, _ := json.Marshal(theirs); !held || strings.Contains(string(b), labelOne) {
		t.Fatalf("the product's record of the job: %s", b)
	}
	if w := request(c.api, "GET", apiBase+"/artifacts/"+done.ArtifactID+"/content", nil, true); w.Code != 200 || strings.Contains(w.Header().Get("Content-Disposition")+w.Body.String(), labelOne) {
		t.Fatal("the issued file says the label:", w.Code, w.Header())
	}
	// The shared space's issue takes the label the same way.
	team := r.TeamOf(c.p.Identity)
	shared, e := c.store.SaveAs(team, "the saver", "", 0, savedTemplate("customer.id"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = c.store.PublishAs(team, "an approver", shared.ID, "publish", 1, 0); e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(map[string]any{"template_id": shared.ID, "version": 1, "snapshot_id": c.snapshot, "row_index": 0, "batch": labelTwo})
	if _, issue := jobOf(t, requestWithKey(c.api, "POST", apiBase+"/team/issues", b, "team"), 202); issue["batch"] != labelTwo {
		t.Fatalf("the shared space's issue: %v", issue)
	}
	if ids, entries := c.listed("?batch=" + labelTwo); len(ids) != 1 || entries[0]["batch"] != labelTwo || entries[0]["template_id"] != shared.ID {
		t.Fatalf("the second batch: %v", entries)
	}
}

// GET /issues?batch=<id> lists the issues the caller admitted under the label, in every state, newest first, at most `limit` of them,
// and `before` starts the page after an issue; another identity lists nothing of it; a query that is not one is 400.
func TestTheIssueListingIsNarrowedByABatchAndPagedForItsIdentityAlone(t *testing.T) {
	c := newPlanHTTP(t, nil, nil)
	c.publish()
	admit := func(row int, batch any, key string) string {
		t.Helper()
		var w *httptest.ResponseRecorder
		if batch == nil {
			w = c.issue(c.template, map[string]any{"row_index": row}, key)
		} else {
			w = c.labelled(row, batch, key)
		}
		id, _ := jobOf(t, w, 202)
		return id
	}
	a := admit(0, labelOne, "a")
	other := admit(1, nil, "o")
	b := admit(1, labelOne, "b")
	second := admit(2, labelTwo, "s")
	d := admit(2, labelOne, "d")
	// The first is issued, the second of the batch cancelled: three states in one batch.
	if _, e := c.service.RunOne(t.Context()); e != nil {
		t.Fatal(e)
	}
	if w := request(c.api, "POST", apiBase+"/jobs/"+b+"/cancel", nil, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	same := func(what string, got []string, want ...string) {
		t.Helper()
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Fatalf("%s: %v, want %v", what, got, want)
		}
	}
	ids, entries := c.listed("?batch=" + labelOne)
	same("the batch", ids, d, b, a)
	for i, want := range []string{"queued", "cancelled", "succeeded"} {
		if entries[i]["state"] != want || entries[i]["batch"] != labelOne {
			t.Fatalf("entry %d of the batch: %v", i, entries[i])
		}
	}
	if entries[2]["number"] != "AR-000001" || entries[0]["number"] != nil {
		t.Fatalf("the numbers of the batch: %v", entries)
	}
	ids, _ = c.listed("?batch=" + labelTwo)
	same("the second batch", ids, second)
	ids, entries = c.listed("")
	same("the whole listing", ids, d, second, b, other, a)
	if _, has := entries[3]["batch"]; has || entries[1]["batch"] != labelTwo {
		t.Fatalf("the labels of the whole listing: %v", entries)
	}
	// The limit is the listing's, and the cursor starts a page after an issue of the caller's.
	ids, _ = c.listed("?batch=" + labelOne + "&limit=2")
	same("the first page of two", ids, d, b)
	ids, _ = c.listed("?limit=2&before=" + b + "&batch=" + labelOne)
	same("the second page of two", ids, a)
	ids, _ = c.listed("?batch=" + labelOne + "&before=" + a)
	same("the page after the last", ids)
	ids, _ = c.listed("?batch=" + labelOne + "&before=" + second)
	same("the batch after an issue of another batch", ids, b, a)
	ids, _ = c.listed("?before=" + b)
	same("the whole listing after an issue", ids, other, a)
	ids, _ = c.listed("?limit=1&before=" + d)
	same("one issue after the newest", ids, second)
	// A label nobody used, and a cursor that is no job of the caller's: an empty page.
	ids, _ = c.listed("?batch=" + strings.Repeat("9", 32))
	same("a label nobody used", ids)
	ids, _ = c.listed("?batch=" + labelOne + "&before=" + strings.Repeat("9", 32))
	same("a cursor that is no job", ids)
	// What is not a query of the listing is 400.
	for _, query := range []string{
		"?batch=", "?batch=november", "?batch=" + strings.ToUpper(labelOne), "?batch=" + labelOne[:31], "?batch=" + labelOne + "&batch=" + labelTwo,
		"?before=", "?before=x", "?before=" + strings.ToUpper(a), "?before=" + a + "&before=" + b,
		"?batch=" + labelOne + "&limit=0", "?batch=" + labelOne + "&limit=101", "?batch=" + labelOne + "&limit=x", "?batch=" + labelOne + "&limit=",
		"?batch=" + labelOne + "&state=queued", "?label=" + labelOne, "?batch=" + labelOne + "&other=1",
	} {
		refused(t, "GET /issues"+query, request(c.api, "GET", apiBase+"/issues"+query, nil, true), 400, "INVALID_REQUEST")
	}
	// The label is the issues' listing's filter and nobody else's: the listing of the jobs does not take it.
	refused(t, "GET /jobs?batch=", request(c.api, "GET", apiBase+"/jobs?batch="+labelOne, nil, true), 400, "INVALID_REQUEST")
	// Another identity lists nothing under the label, whatever cursor it sends, and reads none of the batch's issues.
	c.subject = "other"
	for _, query := range []string{"?batch=" + labelOne, "?batch=" + labelOne + "&before=" + d, "?batch=" + labelTwo, ""} {
		ids, _ = c.listed(query)
		same("another identity's GET /issues"+query, ids)
	}
	if w := request(c.api, "GET", apiBase+"/issues/"+a, nil, true); w.Code != 404 {
		t.Fatal("another identity reads an issue of the batch:", w.Code)
	}
	c.subject = ""
	// A viewer reads the batch: the listing is a read, as it always was.
	c.roles = []string{r.RoleViewer}
	ids, _ = c.listed("?batch=" + labelOne)
	same("a viewer's listing of the batch", ids, d, b, a)
}

// At most 500 issue jobs of one identity carry one label: the next admission under it is 413 BUDGET_EXCEEDED and nothing else, a
// replay of a key of the batch is still the job, and the batch is read in pages. The quotas are what they are for a batch: an identity
// with 500 jobs waiting is refused its next admission by them, under another label or none.
func TestTheFiveHundredAndFirstIssueOfABatchIsRefusedAndTheQuotasAreNotRelaxed(t *testing.T) {
	c := newPlanHTTP(t, nil, nil)
	c.publish()
	ctx := t.Context()
	first, _ := jobOf(t, c.labelled(0, labelOne, "first"), 202)
	// 499 more under the label, admitted through the store as the service admits them, with quotas that let a batch through: the
	// service of this test has the default quotas, which no batch of 500 passes.
	stored, e := c.repo.Job(ctx, c.p.Identity, first)
	if e != nil || stored.Batch != labelOne {
		t.Fatal(stored.Batch, e)
	}
	wide := r.Quotas{JobsInFlight: 1000, AdmissionsPerHour: 100000}
	for i := range 499 {
		j := stored
		j.ID, j.Key = r.NewID(), fmt.Sprintf("fill-%d", i)
		if _, e := c.repo.Admit(ctx, j, wide); e != nil {
			t.Fatal(i, e)
		}
	}
	// The 501st, by the route: refused with the code and nothing else; it is not a quota's refusal, and waiting does not help it.
	w := c.labelled(1, labelOne, "the 501st")
	refused(t, "the 501st issue of a batch", w, 413, "BUDGET_EXCEEDED")
	if w.Header().Get("Retry-After") != "" || w.Header().Get("Location") != "" {
		t.Fatalf("the refusal of a full batch: %v", w.Header())
	}
	refused(t, "the 501st again", c.labelled(1, labelOne, "the 501st"), 413, "BUDGET_EXCEEDED")
	// A replay of a key of the batch is the job it names, however full the batch is.
	if again, _ := jobOf(t, c.labelled(0, labelOne, "first"), 202); again != first {
		t.Fatal("the replay of a job of a full batch is another job")
	}
	// The identity has 500 jobs waiting. Its quotas are not relaxed for a batch: the next admission, under another label or none, is
	// the quota's refusal, which says to wait.
	for name, w := range map[string]*httptest.ResponseRecorder{"under another label": c.labelled(1, labelTwo, "another"), "without a label": c.issue(c.template, map[string]any{"row_index": 1}, "none")} {
		if w.Code != 429 || strings.TrimSpace(w.Body.String()) != `{"error":"QUOTA_EXCEEDED","quota":"jobs_in_flight"}` || w.Header().Get("Retry-After") != "60" {
			t.Fatalf("an admission %s with 500 jobs waiting: %d %s", name, w.Code, w.Body.String())
		}
	}
	// The batch is read in pages of at most 100, each starting after the last issue of the one before: 500 issues, each once.
	seen := map[string]bool{}
	before := ""
	for page := range 6 {
		ids, entries := c.listed("?batch=" + labelOne + "&limit=100" + before)
		if page == 5 {
			if len(ids) != 0 {
				t.Fatalf("a sixth page of %d", len(ids))
			}
			break
		}
		if len(ids) != 100 {
			t.Fatalf("page %d has %d issues", page, len(ids))
		}
		for i, id := range ids {
			if seen[id] || entries[i]["batch"] != labelOne || entries[i]["state"] != "queued" {
				t.Fatalf("page %d, entry %d: %v", page, i, entries[i])
			}
			seen[id] = true
		}
		before = "&before=" + ids[99]
	}
	if len(seen) != 500 || !seen[first] {
		t.Fatalf("%d issues of the batch were listed", len(seen))
	}
	if w := request(c.api, "GET", apiBase+"/issues?batch="+labelOne+"&limit=500", nil, true); w.Code != 400 {
		t.Fatal("a page of 500:", w.Code)
	}
}
