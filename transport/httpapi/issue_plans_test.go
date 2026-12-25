package httpapi_test

// POST /issue-plans (S24-B, docs/S24B_SCOPE.md, docs/ADR_0025_ISSUE_OPERATIONS.md decision 8): the documents that a selection of a frozen
// snapshot is under a published template version, each checked as POST /issues checks the one it admits; read-only, bounded at 500
// documents, an issuer's. The plan is held to POST /issues itself: what refuses an issue refuses the plan with the same code and
// detail, and the product is asked no more than an admission asks it.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/doctemplates"
	"idp.local/reporting/export/xlsx"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/memory"
	"idp.local/reporting/transport/httpapi"
)

const (
	plansPath     = apiBase + "/issue-plans"
	teamPlansPath = apiBase + "/team/issue-plans"
)

// countedProduct is the finance simulator with every call it receives counted by name: the four of a source, the three of the document
// authority, the cancellation and the company directory. A plan may ask what the admission of an issue asks, and nothing else.
type countedProduct struct {
	*contractsim.Simulator
	mu    sync.Mutex
	calls map[string]int
}

func (p *countedProduct) count(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.calls == nil {
		p.calls = map[string]int{}
	}
	p.calls[name]++
}

// asked is what the product was asked since the last time this was read, by call; the count starts again.
func (p *countedProduct) asked() map[string]int {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.calls
	p.calls = nil
	if out == nil {
		out = map[string]int{}
	}
	return out
}

func (p *countedProduct) DescribeCatalog(ctx context.Context, sc r.SourceContext) ([]r.Dataset, error) {
	p.count("DescribeCatalog")
	return p.Simulator.DescribeCatalog(ctx, sc)
}
func (p *countedProduct) PrepareRead(ctx context.Context, sc r.SourceContext, q r.QuerySpec, hash string) (r.PreparedRead, error) {
	p.count("PrepareRead")
	return p.Simulator.PrepareRead(ctx, sc, q, hash)
}
func (p *countedProduct) ReadPage(ctx context.Context, sc r.SourceContext, read r.PreparedRead, cursor string, limit int) (r.SourcePage, error) {
	p.count("ReadPage")
	return p.Simulator.ReadPage(ctx, sc, read, cursor, limit)
}
func (p *countedProduct) AuthorizeCurrent(ctx context.Context, sc r.SourceContext, read r.PreparedRead) error {
	p.count("AuthorizeCurrent")
	return p.Simulator.AuthorizeCurrent(ctx, sc, read)
}
func (p *countedProduct) PrepareDocument(ctx context.Context, sc r.SourceContext, in r.IssueIntent) (r.IssueReservation, error) {
	p.count("PrepareDocument")
	return p.Simulator.PrepareDocument(ctx, sc, in)
}
func (p *countedProduct) ConfirmIssue(ctx context.Context, sc r.SourceContext, c r.IssueConfirmation) (r.IssueReceipt, error) {
	p.count("ConfirmIssue")
	return p.Simulator.ConfirmIssue(ctx, sc, c)
}
func (p *countedProduct) VoidIssue(ctx context.Context, sc r.SourceContext, jobID, reason string) error {
	p.count("VoidIssue")
	return p.Simulator.VoidIssue(ctx, sc, jobID, reason)
}
func (p *countedProduct) CancelDocument(ctx context.Context, sc r.SourceContext, c r.IssueCancellation) (r.IssueCancellationReceipt, error) {
	p.count("CancelDocument")
	return p.Simulator.CancelDocument(ctx, sc, c)
}
func (p *countedProduct) ListCompanies(ctx context.Context, sc r.SourceContext) (r.CompanyList, error) {
	p.count("ListCompanies")
	return p.Simulator.ListCompanies(ctx, sc)
}

// planHTTP is issueHTTP with its product counted and the API (the core and the template routes) composed again under an authenticator
// whose roles and subject the test sets: api without an audit, audited under the store's.
type planHTTP struct {
	*issueHTTP
	product *countedProduct
	api     http.Handler
	audited http.Handler
	roles   []string
	subject string
}

// newPlanHTTP makes the environment: wrap, when set, is what the service is given in place of the counted product (a product without a
// capability); now, when set, is the clock of the store, the service and the product.
func newPlanHTTP(t *testing.T, wrap func(*countedProduct) r.Adapter, now func() time.Time) *planHTTP {
	t.Helper()
	c := &planHTTP{product: &countedProduct{}}
	c.issueHTTP = newIssueHTTPAt(t, func(a r.Adapter) r.Adapter {
		c.product.Simulator = a.(*contractsim.Simulator)
		if wrap != nil {
			return wrap(c.product)
		}
		return c.product
	}, now)
	demo, _ := httpapi.DemoBearer(secret, c.p)
	auth := func(req *http.Request) (r.Principal, error) {
		p, e := demo(req)
		p.Roles = c.roles
		if c.subject != "" {
			p.Subject = c.subject
		}
		return p, e
	}
	core, e := httpapi.Handler(c.service, auth)
	if e != nil {
		t.Fatal(e)
	}
	if c.api, e = httpapi.WithDocumentTemplates(core, c.service, auth, c.store, c.renderer, nil); e != nil {
		t.Fatal(e)
	}
	c.audited = httpapi.WithAudit(c.api, c.repo)
	c.product.asked()
	return c
}

// planBody is the request of a plan of the environment's snapshot under version 1 of a template.
func (c *planHTTP) planBody(template string, selection any) map[string]any {
	return map[string]any{"template_id": template, "version": 1, "snapshot_id": c.snapshot, "select": selection}
}

// ask posts a body to a route through h, authenticated.
func (c *planHTTP) ask(h http.Handler, path string, body any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	return request(h, "POST", path, b, true)
}

// plan asks the plan of a selection of the environment's snapshot under version 1 of a template of the caller's own space.
func (c *planHTTP) plan(template string, selection any) *httptest.ResponseRecorder {
	return c.ask(c.api, plansPath, c.planBody(template, selection))
}

// issue asks for the issue of one document under version 1 of a template, under a key of its own: the members name the row or the group.
func (c *planHTTP) issue(template string, members map[string]any, key string) *httptest.ResponseRecorder {
	body := map[string]any{"template_id": template, "version": 1, "snapshot_id": c.snapshot}
	for k, v := range members {
		body[k] = v
	}
	b, _ := json.Marshal(body)
	return requestWithKey(c.api, "POST", apiBase+"/issues", b, key)
}

// wideSnapshot freezes n lines of n customers, customer_000 onwards, one line each, as the environment's snapshot; the snapshots made
// before it are no longer authorized (the grant covers other rows).
func (v *issueHTTP) wideSnapshot(n int) string {
	v.t.Helper()
	grant := contractsim.DefaultGrant()
	grant.Rows = nil
	records := make([]contractsim.Record, 0, n)
	for i := range n {
		key := fmt.Sprintf("w%d", i)
		grant.Rows = append(grant.Rows, key)
		records = append(records, contractsim.Record{Company: "company_demo", Key: key, Values: r.Cells(fmt.Sprintf("customer_%03d", i), "current", "1.00")})
	}
	return v.freezeRecords(records, grant, fmt.Sprintf("wide-%d", n))
}

// freezeRecords replaces the finance product's records, grants them and freezes them as the environment's snapshot.
func (v *issueHTTP) freezeRecords(records []contractsim.Record, grant contractsim.Grant, key string) string {
	v.t.Helper()
	v.source.ReplaceRecords(records)
	v.source.Grant(contractsim.DemoOwner(v.p, contractsim.FinanceIntegration), grant)
	ctx := context.Background()
	job, e := v.service.SubmitSnapshot(ctx, v.p, contractsim.FinancialQuery(), key)
	if e != nil {
		v.t.Fatal(e)
	}
	if _, e = v.service.RunOne(ctx); e != nil {
		v.t.Fatal(e)
	}
	if job, e = v.service.Job(ctx, v.p, job.ID); e != nil || job.SnapshotID == "" {
		v.t.Fatal(job, e)
	}
	v.snapshot = job.SnapshotID
	return job.SnapshotID
}

// publishDocument saves a template in the caller's own space, publishes its version 1 and returns its id.
func (v *issueHTTP) publishDocument(d doctemplates.Document) string {
	v.t.Helper()
	saved, e := v.store.Save(v.p.Identity, "", 0, d)
	if e != nil {
		v.t.Fatal(e)
	}
	if _, e = v.store.Publish(v.p.Identity, saved.ID, "publish", 1, 0); e != nil {
		v.t.Fatal(e)
	}
	return saved.ID
}

// publishForm publishes a form without group fields (the sample `usps`, bound to the finance dataset): one document per row.
func (v *issueHTTP) publishForm() string {
	v.t.Helper()
	sample, _, _ := doctemplates.SampleByKind("usps")
	col := func(c string) doctemplates.FieldMapping { return doctemplates.FieldMapping{Column: &c} }
	d, e := sample.Bind(doctemplates.Binding{Integration: contractsim.FinanceIntegration, Dataset: contractsim.FinancialQuery().Dataset}, "面单",
		map[string]doctemplates.FieldMapping{"recipientName": col("customer.id"), "packageCount": col("ar.open_balance"), "linearPayload": col("customer.id")})
	if e != nil || !d.Form() || d.Group != nil || !d.IssuedByRow() {
		v.t.Fatal(d.Group, e)
	}
	return v.publishDocument(d)
}

// issueUntil is the end of a plan's answer: until when its documents can be issued, in whole seconds.
var issueUntil = regexp.MustCompile(`,"issue_until":"(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ)"\}$`)

// answered fails unless the answer is 200 with exactly the plan, as the JSON it is, and the headers of an answer that made nothing.
func answered(t *testing.T, what string, w *httptest.ResponseRecorder, want string) {
	t.Helper()
	// Every plan says until when; TestAPlanNeedsTheSnapshotsReadAsAnIssueDoes holds the time itself.
	body := strings.TrimSpace(w.Body.String())
	if until := issueUntil.FindStringSubmatch(body); w.Code != 200 || until == nil || strings.Replace(body, until[0], "}", 1) != want {
		t.Fatalf("%s: %d %s\nwant 200 %s", what, w.Code, w.Body.String(), want)
	}
	if w.Header().Get("Content-Type") != "application/json; charset=utf-8" || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Location") != "" {
		t.Fatalf("%s: %v", what, w.Header())
	}
}

// refusedPlan fails unless the answer is the status with exactly the body, in the problem shape.
func refusedPlan(t *testing.T, what string, w *httptest.ResponseRecorder, status int, want string) {
	t.Helper()
	if w.Code != status || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("%s: %d %s\nwant %d %s", what, w.Code, w.Body.String(), status, want)
	}
	if w.Header().Get("Content-Type") != "application/json; charset=utf-8" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s: %v", what, w.Header())
	}
}

var everything = map[string]any{"all": true}

func rowsOf(rows ...int) map[string]any { return map[string]any{"rows": append([]int{}, rows...)} }
func groupsOf(keys ...[]string) map[string]any {
	return map[string]any{"groups": append([][]string{}, keys...)}
}

// A plan answers the documents of the selection in the snapshot's order: a row for a template issued by row (a 1.x template, a form
// without group fields), the key values and the row count of a group for a template issued by group; every document for `all`, the ones
// named for a list, in whatever order the list named them, and none for an empty list. The tenant's shared space has the same route.
func TestAPlanAnswersTheDocumentsOfASelectionInTheSnapshotsOrder(t *testing.T) {
	c := newPlanHTTP(t, nil, nil)
	c.publish() // the environment's 1.x template, issued by row, and its snapshot of three rows
	answered(t, "every row of a 1.x template", c.plan(c.template, everything), `{"total":3,"items":[{"row_index":0},{"row_index":1},{"row_index":2}]}`)
	answered(t, "two rows, in the snapshot's order whatever the list's", c.plan(c.template, rowsOf(2, 0)), `{"total":2,"items":[{"row_index":0},{"row_index":2}]}`)
	answered(t, "one row", c.plan(c.template, rowsOf(1)), `{"total":1,"items":[{"row_index":1}]}`)
	answered(t, "an empty list of rows", c.plan(c.template, rowsOf()), `{"total":0,"items":[]}`)
	// The plan is asked again and answers the same: it made nothing.
	answered(t, "the same plan again", c.plan(c.template, rowsOf(2, 0)), `{"total":2,"items":[{"row_index":0},{"row_index":2}]}`)
	// A template of the tenant's shared space is planned through the shared space's route, and only there.
	team := r.TeamOf(c.p.Identity)
	shared, e := c.store.SaveAs(team, "the saver", "", 0, savedTemplate("customer.id"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = c.store.PublishAs(team, "an approver", shared.ID, "publish", 1, 0); e != nil {
		t.Fatal(e)
	}
	answered(t, "a template of the shared space", c.ask(c.api, teamPlansPath, c.planBody(shared.ID, rowsOf(1, 2))), `{"total":2,"items":[{"row_index":1},{"row_index":2}]}`)
	refused(t, "the shared template through the caller's own route", c.plan(shared.ID, everything), 404, "NOT_FOUND")
	refused(t, "the caller's own template through the shared space's route", c.ask(c.api, teamPlansPath, c.planBody(c.template, everything)), 404, "NOT_FOUND")
	// Five lines of three customers (groupLines): customer_a is rows 0, 2 and 4, customer_b row 1, customer_c row 3.
	c.groupedSnapshot()
	answered(t, "the 1.x template over the five lines", c.plan(c.template, everything), `{"total":5,"items":[{"row_index":0},{"row_index":1},{"row_index":2},{"row_index":3},{"row_index":4}]}`)
	byCustomer := c.publishInvoice("customer.id")
	const threeCustomers = `{"total":3,"items":[{"group":["customer_a"],"row_count":3},{"group":["customer_b"],"row_count":1},{"group":["customer_c"],"row_count":1}]}`
	answered(t, "every group of a template grouped by one field", c.plan(byCustomer, everything), threeCustomers)
	answered(t, "the three groups by their keys, in another order", c.plan(byCustomer, groupsOf([]string{"customer_c"}, []string{"customer_a"}, []string{"customer_b"})), threeCustomers)
	answered(t, "two groups by their keys", c.plan(byCustomer, groupsOf([]string{"customer_c"}, []string{"customer_a"})), `{"total":2,"items":[{"group":["customer_a"],"row_count":3},{"group":["customer_c"],"row_count":1}]}`)
	answered(t, "an empty list of groups", c.plan(byCustomer, groupsOf()), `{"total":0,"items":[]}`)
	// Two group fields: the groups are ordered by their first row, not by their keys.
	byCustomerAndBucket := c.publishInvoice("customer.id", "aging.bucket")
	answered(t, "every group of a template grouped by two fields", c.plan(byCustomerAndBucket, everything),
		`{"total":4,"items":[{"group":["customer_a","current"],"row_count":2},{"group":["customer_b","1_30"],"row_count":1},{"group":["customer_a","1_30"],"row_count":1},{"group":["customer_c","current"],"row_count":1}]}`)
	answered(t, "one group of two fields", c.plan(byCustomerAndBucket, groupsOf([]string{"customer_a", "1_30"})), `{"total":1,"items":[{"group":["customer_a","1_30"],"row_count":1}]}`)
	// A template without group fields makes one document of the whole snapshot: its key is the empty list.
	whole := c.publishInvoice()
	const oneDocument = `{"total":1,"items":[{"group":[],"row_count":5}]}`
	answered(t, "every group of a template without group fields", c.plan(whole, everything), oneDocument)
	answered(t, "the whole snapshot by its empty key", c.plan(whole, groupsOf([]string{})), oneDocument)
	// A form without group fields is issued by row, as a 1.x template is.
	form := c.publishForm()
	answered(t, "every row of a form without group fields", c.plan(form, everything), `{"total":5,"items":[{"row_index":0},{"row_index":1},{"row_index":2},{"row_index":3},{"row_index":4}]}`)
	answered(t, "two rows of the form", c.plan(form, rowsOf(3, 1)), `{"total":2,"items":[{"row_index":1},{"row_index":3}]}`)
	// A list is of the template's kind: rows for a template issued by row, groups for one issued by group.
	for name, w := range map[string]*httptest.ResponseRecorder{
		"rows of a template issued by group":        c.plan(byCustomer, rowsOf(0)),
		"rows of a whole-snapshot template":         c.plan(whole, rowsOf(0)),
		"an empty list of rows of a group template": c.plan(byCustomer, rowsOf()),
		"groups of a 1.x template":                  c.plan(c.template, groupsOf([]string{"customer_a"})),
		"an empty list of groups of a 1.x template": c.plan(c.template, groupsOf()),
		"groups of a form without group fields":     c.plan(form, groupsOf([]string{})),
	} {
		refused(t, name, w, 400, "INVALID_REQUEST")
	}
	// A snapshot without rows has no document: not a row, and not the whole-snapshot group either, which an issue would not find.
	c.freezeRecords(nil, func() contractsim.Grant { g := contractsim.DefaultGrant(); g.Rows = nil; return g }(), "empty")
	for name, template := range map[string]string{"a 1.x template": c.template, "a template grouped by a field": byCustomer, "a template without group fields": whole, "a form": form} {
		answered(t, name+" over a snapshot without rows", c.plan(template, everything), `{"total":0,"items":[]}`)
	}
	refusedPlan(t, "the whole-snapshot group of a snapshot without rows, named", c.plan(whole, groupsOf([]string{})), 404, `{"error":"NOT_FOUND","item":0}`)
	if w := c.issue(whole, map[string]any{"group": []string{}}, "empty-whole"); w.Code != 404 {
		t.Fatal("the issue of the whole-snapshot group of a snapshot without rows:", w.Code, w.Body.String())
	}
}

// The first item an issue would refuse refuses the plan, with the code and the detail POST /issues answers for that document alone
// and the item's position in the selection: its place in the request's list, or in the snapshot's order for `all`. A list that names a
// document twice is refused where it does. No refusal carries a key value or a cell.
func TestAPlanIsRefusedAsTheIssueOfItsFirstFailingItemWouldBeWithItsPosition(t *testing.T) {
	c := newPlanHTTP(t, nil, nil)
	c.publish()
	leaks := []string{"customer_a", "customer_b", "customer_c", "customer_zzz", "current", "1_30", "10.00", "tab\\tbed", "tab"}
	// same says that the plan is refused with the status and body, and that the issue of that one document is refused with the same
	// code and detail (the plan's body less its item).
	same := func(what string, plan *httptest.ResponseRecorder, status int, body string, issue *httptest.ResponseRecorder) {
		t.Helper()
		refusedPlan(t, what, plan, status, body)
		for _, leak := range leaks {
			if strings.Contains(plan.Body.String(), leak) {
				t.Errorf("%s: the refusal says %q: %s", what, leak, plan.Body.String())
			}
		}
		var planned, issued map[string]any
		if json.Unmarshal(plan.Body.Bytes(), &planned) != nil || json.Unmarshal(issue.Body.Bytes(), &issued) != nil {
			t.Fatalf("%s: %s / %s", what, plan.Body.String(), issue.Body.String())
		}
		if _, has := planned["item"]; !has {
			t.Fatalf("%s: the refusal names no item: %s", what, plan.Body.String())
		}
		delete(planned, "item")
		if issue.Code != status || !reflect.DeepEqual(planned, issued) {
			t.Fatalf("%s: the issue of the document answers %d %s, the plan %d %s", what, issue.Code, issue.Body.String(), plan.Code, plan.Body.String())
		}
	}
	// Rows of a 1.x template over the three rows.
	same("a row beyond the snapshot, second of the list", c.plan(c.template, rowsOf(0, 3)), 400, `{"error":"INVALID_REQUEST","item":1}`, c.issue(c.template, map[string]any{"row_index": 3}, "beyond"))
	same("a negative row, third of the list", c.plan(c.template, rowsOf(2, 1, -1)), 400, `{"error":"INVALID_REQUEST","item":2}`, c.issue(c.template, map[string]any{"row_index": -1}, "negative"))
	refusedPlan(t, "a row named twice", c.plan(c.template, rowsOf(1, 2, 1)), 400, `{"error":"INVALID_REQUEST","item":2}`)
	refusedPlan(t, "a row beyond the snapshot named twice", c.plan(c.template, rowsOf(7, 7)), 400, `{"error":"INVALID_REQUEST","item":1}`)
	// A value one row has that the template cannot print: the row's refusal, as its preview's and its issue's, with the element.
	grant := contractsim.DefaultGrant()
	c.freezeRecords([]contractsim.Record{
		{Company: "company_demo", Key: "r1", Values: r.Cells("customer_a", "current", "10.00")},
		{Company: "company_demo", Key: "r2", Values: r.Cells("tab\tbed", "current", "20.00")},
		{Company: "company_demo", Key: "r3", Values: r.Cells("customer_c", "current", "30.00")},
	}, grant, "a value with a tab")
	byName := c.publishDocument(savedTemplate("customer.id"))
	const notCovered = `{"detail":{"reason":"NOT_COVERED","element":"n1"},"error":"UNSUPPORTED_COMBINATION","item":`
	same("a value the template cannot print, in every row's plan", c.plan(byName, everything), 422, notCovered+`1}`, c.issue(byName, map[string]any{"row_index": 1}, "tab"))
	same("the same row, first of a list", c.plan(byName, rowsOf(1, 0)), 422, notCovered+`0}`, c.issue(byName, map[string]any{"row_index": 1}, "tab-again"))
	answered(t, "the rows that print", c.plan(byName, rowsOf(0, 2)), `{"total":2,"items":[{"row_index":0},{"row_index":2}]}`)
	// A field of the template that the snapshot does not have: the binding's denial, at the first row.
	c.groupedSnapshot()
	// Groups, over the five lines of three customers.
	byCustomer := c.publishInvoice("customer.id")
	same("a key no group has, second of the list", c.plan(byCustomer, groupsOf([]string{"customer_b"}, []string{"customer_zzz"})), 404, `{"error":"NOT_FOUND","item":1}`, c.issue(byCustomer, map[string]any{"group": []string{"customer_zzz"}}, "unknown"))
	same("a key of another case", c.plan(byCustomer, groupsOf([]string{"Customer_a"})), 404, `{"error":"NOT_FOUND","item":0}`, c.issue(byCustomer, map[string]any{"group": []string{"Customer_a"}}, "case"))
	same("a key of two values for one group field, third of the list", c.plan(byCustomer, groupsOf([]string{"customer_a"}, []string{"customer_b"}, []string{"customer_c", "current"})), 400, `{"error":"INVALID_REQUEST","item":2}`, c.issue(byCustomer, map[string]any{"group": []string{"customer_c", "current"}}, "long"))
	same("a key of no value for one group field", c.plan(byCustomer, groupsOf([]string{})), 400, `{"error":"INVALID_REQUEST","item":0}`, c.issue(byCustomer, map[string]any{"group": []string{}}, "short"))
	refusedPlan(t, "a group named twice", c.plan(byCustomer, groupsOf([]string{"customer_a"}, []string{"customer_b"}, []string{"customer_a"})), 400, `{"error":"INVALID_REQUEST","item":2}`)
	refusedPlan(t, "a key no group has named twice", c.plan(byCustomer, groupsOf([]string{"customer_zzz"}, []string{"customer_zzz"})), 400, `{"error":"INVALID_REQUEST","item":1}`)
	// A group whose rows differ in a field the template prints once: the group's refusal, with the reason and the place. customer_a's
	// three lines are in two buckets (the line that differs is row 2); customer_b and customer_c have one line each.
	inconsistent := invoice("customer.id")
	inconsistent.Bands.PageHeader.Elements[0].Field = "aging.bucket"
	byCustomerPrintingTheBucket := c.publishDocument(inconsistent)
	const differs = `{"detail":{"reason":"INCONSISTENT_GROUP","band":"page_header","element":"e1","row":2,"column":"aging.bucket"},"error":"UNSUPPORTED_COMBINATION","item":`
	issueOfA := func(key string) *httptest.ResponseRecorder {
		return c.issue(byCustomerPrintingTheBucket, map[string]any{"group": []string{"customer_a"}}, key)
	}
	same("a group that differs inside, first of the snapshot's groups", c.plan(byCustomerPrintingTheBucket, everything), 422, differs+`0}`, issueOfA("differs"))
	same("the same group, last of a list", c.plan(byCustomerPrintingTheBucket, groupsOf([]string{"customer_c"}, []string{"customer_b"}, []string{"customer_a"})), 422, differs+`2}`, issueOfA("differs-again"))
	answered(t, "the groups that bind", c.plan(byCustomerPrintingTheBucket, groupsOf([]string{"customer_c"}, []string{"customer_b"})), `{"total":2,"items":[{"group":["customer_b"],"row_count":1},{"group":["customer_c"],"row_count":1}]}`)
	// The first failing item decides: an unknown key before the group that differs is the unknown key's refusal, and the other way round.
	refusedPlan(t, "an unknown key before a group that differs", c.plan(byCustomerPrintingTheBucket, groupsOf([]string{"customer_zzz"}, []string{"customer_a"})), 404, `{"error":"NOT_FOUND","item":0}`)
	refusedPlan(t, "a group that differs before an unknown key", c.plan(byCustomerPrintingTheBucket, groupsOf([]string{"customer_a"}, []string{"customer_zzz"})), 422, differs+`0}`)
	// A row of a form beyond the snapshot, as GroupOf refuses it.
	form := c.publishForm()
	same("a row of a form beyond the snapshot", c.plan(form, rowsOf(4, 5)), 400, `{"error":"INVALID_REQUEST","item":1}`, c.issue(form, map[string]any{"row_index": 5}, "form-beyond"))
	// Nothing was admitted by a plan; the issues asked for comparison were all refused too.
	if w := request(c.api, "GET", apiBase+"/issues", nil, true); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("a job was admitted: %d %s", w.Code, w.Body.String())
	}
}

// A field the template reads that the frozen snapshot does not have is the binding's denial for the first document, as for an issue; a
// field the catalog no longer allows is the template's denial, before any document.
func TestAPlanBindsEachDocumentToTheSnapshotAsAnIssueDoes(t *testing.T) {
	changing := &changingLayoutCatalog{}
	c := newPlanHTTP(t, func(p *countedProduct) r.Adapter { changing.Adapter = p; return changing }, nil)
	c.publish()
	// The catalog now lists a column that the snapshot, frozen before, does not have.
	changing.extra = "ar.ghost"
	ghost := c.publishDocument(savedTemplate("ar.ghost"))
	refusedPlan(t, "a field the snapshot lacks", c.plan(ghost, everything), 403, `{"error":"AUTH_SCOPE_DENIED","item":0}`)
	refusedPlan(t, "a field the snapshot lacks, a later row first", c.plan(ghost, rowsOf(2, 1)), 403, `{"error":"AUTH_SCOPE_DENIED","item":0}`)
	if w := c.issue(ghost, map[string]any{"row_index": 0}, "ghost"); w.Code != 403 || strings.TrimSpace(w.Body.String()) != `{"error":"AUTH_SCOPE_DENIED"}` {
		t.Fatal("the issue of a row of that template:", w.Code, w.Body.String())
	}
	// No document, nothing to bind: the plan of nothing is nothing.
	answered(t, "no row of that template", c.plan(ghost, rowsOf()), `{"total":0,"items":[]}`)
	changing.extra = ""
	// The catalog no longer allows the field the published template prints: the template is denied, whatever is selected.
	changing.allowed = "customer.id"
	for name, selection := range map[string]map[string]any{"every row": everything, "one row": rowsOf(1), "no row": rowsOf()} {
		refused(t, "a field the catalog no longer allows, "+name, c.plan(c.template, selection), 403, "AUTH_SCOPE_DENIED")
	}
	if w := c.issue(c.template, map[string]any{"row_index": 1}, "denied"); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	changing.allowed = ""
	answered(t, "allowed again", c.plan(c.template, rowsOf(1)), `{"total":1,"items":[{"row_index":1}]}`)
}

// More than 500 documents are refused with BUDGET_EXCEEDED and the count, and nothing else: a list longer than a batch before anything
// is looked up, `all` once the snapshot says how many documents it is. Exactly 500 are planned.
func TestAPlanOfMoreThanABatchIsRefusedWithTheCountAndNothingElse(t *testing.T) {
	c := newPlanHTTP(t, nil, nil)
	c.publish()
	rows := func(n int) map[string]any {
		list := make([]int, n)
		for i := range list {
			list[i] = i
		}
		return map[string]any{"rows": list}
	}
	keys := func(n int) map[string]any {
		list := make([][]string, n)
		for i := range list {
			list[i] = []string{fmt.Sprintf("customer_%03d", i)}
		}
		return map[string]any{"groups": list}
	}
	// A list of 501 against the snapshot of three rows, and against a template that is not even there: the list itself is over the
	// bound, and nothing was looked up or asked.
	c.product.asked()
	refusedPlan(t, "501 rows of a snapshot of three", c.plan(c.template, rows(501)), 413, `{"count":501,"error":"BUDGET_EXCEEDED"}`)
	refusedPlan(t, "600 rows of a template nothing has", c.plan(strings.Repeat("0", 32), rows(600)), 413, `{"count":600,"error":"BUDGET_EXCEEDED"}`)
	refusedPlan(t, "501 groups of a template nothing has", c.plan(strings.Repeat("0", 32), keys(501)), 413, `{"count":501,"error":"BUDGET_EXCEEDED"}`)
	if asked := c.product.asked(); len(asked) != 0 {
		t.Fatalf("a list over the bound reached the product: %v", asked)
	}
	// 501 lines of 501 customers: one document a row for the 1.x template, one a customer for the template grouped by customer.
	c.wideSnapshot(501)
	byCustomer := c.publishInvoice("customer.id")
	refusedPlan(t, "every row of 501", c.plan(c.template, everything), 413, `{"count":501,"error":"BUDGET_EXCEEDED"}`)
	refusedPlan(t, "every group of 501", c.plan(byCustomer, everything), 413, `{"count":501,"error":"BUDGET_EXCEEDED"}`)
	refusedPlan(t, "501 rows by their indices", c.plan(c.template, rows(501)), 413, `{"count":501,"error":"BUDGET_EXCEEDED"}`)
	refusedPlan(t, "501 groups by their keys", c.plan(byCustomer, keys(501)), 413, `{"count":501,"error":"BUDGET_EXCEEDED"}`)
	// The whole-snapshot template makes one document of the 501 lines: the bound is on documents, not on rows.
	whole := c.publishInvoice()
	answered(t, "one document of 501 lines", c.plan(whole, everything), `{"total":1,"items":[{"group":[],"row_count":501}]}`)
	// Exactly 500 by a list: planned, each checked.
	planOf := func(what string, w *httptest.ResponseRecorder) []map[string]any {
		t.Helper()
		var plan struct {
			Total int              `json:"total"`
			Items []map[string]any `json:"items"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &plan) != nil || plan.Total != 500 || len(plan.Items) != 500 {
			t.Fatalf("%s: %d %.200s", what, w.Code, w.Body.String())
		}
		return plan.Items
	}
	if items := planOf("500 rows", c.plan(c.template, rows(500))); !reflect.DeepEqual(items[0], map[string]any{"row_index": 0.0}) || !reflect.DeepEqual(items[499], map[string]any{"row_index": 499.0}) {
		t.Fatalf("500 rows: the first is %v and the last %v", items[0], items[499])
	}
	if items := planOf("500 groups", c.plan(byCustomer, keys(500))); !reflect.DeepEqual(items[0], map[string]any{"group": []any{"customer_000"}, "row_count": 1.0}) || !reflect.DeepEqual(items[499], map[string]any{"group": []any{"customer_499"}, "row_count": 1.0}) {
		t.Fatalf("500 groups: the first is %v and the last %v", items[0], items[499])
	}
	// And `all` of a snapshot of exactly 500.
	c.wideSnapshot(500)
	planOf("every row of 500", c.plan(c.template, everything))
	if items := planOf("every group of 500", c.plan(byCustomer, everything)); !reflect.DeepEqual(items[499], map[string]any{"group": []any{"customer_499"}, "row_count": 1.0}) {
		t.Fatalf("every group of 500: the last is %v", items[499])
	}
}

// What refuses an issue before its row or group is looked at refuses the plan, with the issue's code and no item: the role, the
// template (a draft, a superseded or withdrawn version, a version or a template that is not there, another identity's), the snapshot
// (another identity's, one that is not there), a product or a server that cannot issue.
func TestAPlanIsRefusedBeforeItsDocumentsAsAnIssueIsBeforeItsRow(t *testing.T) {
	c := newPlanHTTP(t, nil, nil)
	// both asks the plan of every row and the issue of row 0 with the same template, version and snapshot, and requires the same
	// refusal of both: the status and exactly the code.
	n := 0
	both := func(what string, template any, version any, snapshot string, status int, code string) {
		t.Helper()
		n++
		plan := c.ask(c.audited, plansPath, map[string]any{"template_id": template, "version": version, "snapshot_id": snapshot, "select": everything})
		refused(t, "the plan of "+what, plan, status, code)
		b, _ := json.Marshal(map[string]any{"template_id": template, "version": version, "snapshot_id": snapshot, "row_index": 0})
		refused(t, "the issue of "+what, requestWithKey(c.audited, "POST", apiBase+"/issues", b, fmt.Sprintf("both-%d", n)), status, code)
	}
	// The template: a draft, a version that is not there, an id nothing has, an id of another form.
	both("a draft", c.template, 1, c.snapshot, 409, "TEMPLATE_NOT_PUBLISHED")
	both("a version that is not there", c.template, 2, c.snapshot, 404, "NOT_FOUND")
	both("a template nothing has", strings.Repeat("0", 32), 1, c.snapshot, 404, "NOT_FOUND")
	both("a template id in upper case", strings.ToUpper(c.template), 1, c.snapshot, 400, "INVALID_REQUEST")
	both("a version that is no version", c.template, 0, c.snapshot, 400, "INVALID_REQUEST")
	c.publish()
	answered(t, "the published version", c.ask(c.audited, plansPath, c.planBody(c.template, everything)), `{"total":3,"items":[{"row_index":0},{"row_index":1},{"row_index":2}]}`)
	// A later version saved and not published is a draft; published, it supersedes the first; withdrawn, nothing is published.
	if _, e := c.store.Save(c.p.Identity, c.template, 1, savedTemplate("customer.id")); e != nil {
		t.Fatal(e)
	}
	both("a later draft", c.template, 2, c.snapshot, 409, "TEMPLATE_NOT_PUBLISHED")
	if _, e := c.store.Publish(c.p.Identity, c.template, "publish", 2, 1); e != nil {
		t.Fatal(e)
	}
	both("a superseded version", c.template, 1, c.snapshot, 409, "TEMPLATE_NOT_PUBLISHED")
	if _, e := c.store.Publish(c.p.Identity, c.template, "withdraw", 0, 2); e != nil {
		t.Fatal(e)
	}
	both("a withdrawn version", c.template, 2, c.snapshot, 409, "TEMPLATE_NOT_PUBLISHED")
	if _, e := c.store.Publish(c.p.Identity, c.template, "publish", 1, 3); e != nil {
		t.Fatal(e)
	}
	// The snapshot: one nothing has, an id of another form.
	both("a snapshot nothing has", c.template, 1, strings.Repeat("0", 32), 404, "NOT_FOUND")
	both("a snapshot id in upper case", c.template, 1, strings.ToUpper(c.snapshot), 404, "NOT_FOUND")
	both("a snapshot id that is none", c.template, 1, "", 404, "NOT_FOUND")
	// Another identity: the caller's template is not its template, and with a template of its own the caller's snapshot is not its
	// snapshot.
	c.subject = "other"
	both("another identity's template", c.template, 1, c.snapshot, 404, "NOT_FOUND")
	theirs, e := c.store.Save(r.Identity{Tenant: c.p.Tenant, Issuer: c.p.Issuer, Subject: "other"}, "", 0, savedTemplate("customer.id"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = c.store.Publish(r.Identity{Tenant: c.p.Tenant, Issuer: c.p.Issuer, Subject: "other"}, theirs.ID, "publish", 1, 0); e != nil {
		t.Fatal(e)
	}
	// The product does not know the other subject: its own template is denied by the catalog before the snapshot is looked at.
	both("a template of its own for a product that does not know it", theirs.ID, 1, c.snapshot, 403, "AUTH_SCOPE_DENIED")
	c.source.Grant(contractsim.DemoOwner(r.Principal{Identity: r.Identity{Tenant: c.p.Tenant, Issuer: c.p.Issuer, Subject: "other"}}, contractsim.FinanceIntegration), contractsim.DefaultGrant())
	both("another identity's snapshot", theirs.ID, 1, c.snapshot, 404, "NOT_FOUND")
	c.subject = ""
	both("another identity's template, by the first", theirs.ID, 1, c.snapshot, 404, "NOT_FOUND")
	// The role: a plan is an issuer's. Every other role together is refused before anything is read, and the refusal is recorded;
	// the issuer's role alone is enough.
	events := func() []string {
		t.Helper()
		all, e := c.repo.Events(t.Context(), c.p.Identity, false, r.MaxAuditListing, "")
		if e != nil {
			t.Fatal(e)
		}
		out := []string{}
		for i := len(all) - 1; i >= 0; i-- {
			out = append(out, all[i].Action+":"+all[i].ObjectKind+":"+all[i].Outcome)
		}
		return out
	}
	before := len(events())
	c.roles = []string{r.RoleViewer, r.RoleDesigner, r.RolePublisher, r.RoleAdministrator}
	refused(t, "a plan without the issuer role", c.ask(c.audited, plansPath, c.planBody(c.template, everything)), 403, "AUTH_ROLE_DENIED")
	refused(t, "a plan of the shared space without the issuer role", c.ask(c.audited, teamPlansPath, c.planBody(c.template, everything)), 403, "AUTH_ROLE_DENIED")
	if got := events()[before:]; strings.Join(got, " ") != "role.refused:route:refused role.refused:route:refused" {
		t.Fatalf("the audit of two refused roles: %v", got)
	}
	c.roles = []string{r.RoleIssuer}
	answered(t, "a plan with the issuer role alone", c.ask(c.audited, plansPath, c.planBody(c.template, rowsOf(1))), `{"total":1,"items":[{"row_index":1}]}`)
	c.roles = nil
	// Anonymous: 401, like every route, for both spaces.
	for _, path := range []string{plansPath, teamPlansPath} {
		b, _ := json.Marshal(c.planBody(c.template, everything))
		if w := request(c.api, "POST", path, b, false); w.Code != 401 || strings.Contains(w.Body.String(), "items") {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	// Only POST: the path has no other method.
	if w := request(c.api, "GET", plansPath, nil, true); w.Code != 405 {
		t.Fatal("GET /issue-plans:", w.Code, w.Body.String())
	}
}

// A product that cannot issue, a product that cannot issue groups, and a server without an issuer: 422, for the plan as for the issue.
// For a group the plan says so before it looks at any key, where an issue resolves its one key first.
func TestAPlanNeedsAProductAndAServerThatIssue(t *testing.T) {
	// The product's adapter has no document authority.
	hidden := newPlanHTTP(t, func(p *countedProduct) r.Adapter { return hiddenAuthority{p} }, nil)
	hidden.publish()
	for name, selection := range map[string]map[string]any{"every row": everything, "one row": rowsOf(0), "no row": rowsOf()} {
		refused(t, "a product that cannot issue, "+name, hidden.plan(hidden.template, selection), 422, "UNSUPPORTED_COMBINATION")
	}
	if w := hidden.issue(hidden.template, map[string]any{"row_index": 0}, "hidden"); w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	// The product speaks the contract of rows only: rows are planned, groups are not, whatever the keys say.
	one := newPlanHTTP(t, func(p *countedProduct) r.Adapter { return versionOne{p, p} }, nil)
	one.publish()
	answered(t, "rows of a product of contract version 1", one.plan(one.template, everything), `{"total":3,"items":[{"row_index":0},{"row_index":1},{"row_index":2}]}`)
	one.groupedSnapshot()
	byCustomer := one.publishInvoice("customer.id")
	for name, selection := range map[string]map[string]any{"every group": everything, "a group": groupsOf([]string{"customer_a"}), "a key no group has": groupsOf([]string{"customer_zzz"}), "no group": groupsOf()} {
		refused(t, "groups of a product of contract version 1, "+name, one.plan(byCustomer, selection), 422, "UNSUPPORTED_COMBINATION")
	}
	if w := one.issue(byCustomer, map[string]any{"group": []string{"customer_a"}}, "v1"); w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	// A form without group fields is issued by row, under the contract of rows.
	form := one.publishForm()
	answered(t, "a form of a product of contract version 1", one.plan(form, rowsOf(4)), `{"total":1,"items":[{"row_index":4}]}`)
	// Without the template routes the core answers 422 for the plan as for the issue (not the mux's 405); with them and without an
	// issuer, the same, with or without a renderer.
	c := newPlanHTTP(t, nil, nil)
	c.publish()
	body, _ := json.Marshal(c.planBody(c.template, everything))
	refused(t, "the core API alone", request(c.fallback, "POST", plansPath, body, true), 422, "UNSUPPORTED_COMBINATION")
	if w := request(c.fallback, "POST", teamPlansPath, body, true); w.Code != 404 {
		t.Fatal("the core API alone has no route of the shared space:", w.Code)
	}
	plain, e := r.NewService(r.Config{Repository: memory.New(time.Now), Connections: []r.Connection{{Tenant: c.p.Tenant, Integration: contractsim.FinanceIntegration, SourceTenant: "tenant_a", Adapter: c.product}}, CursorKey: []byte(secret), Writer: xlsx.Writer{}})
	if e != nil {
		t.Fatal(e)
	}
	demo, _ := httpapi.DemoBearer(secret, c.p)
	core, _ := httpapi.Handler(plain, demo)
	for _, renderer := range []httpapi.DocumentRenderer{c.renderer, nil} {
		h, e := httpapi.WithDocumentTemplates(core, plain, demo, c.store, renderer, nil)
		if e != nil {
			t.Fatal(e)
		}
		refused(t, "a server without an issuer", request(h, "POST", plansPath, body, true), 422, "UNSUPPORTED_COMBINATION")
		refused(t, "a server without an issuer, the shared space", request(h, "POST", teamPlansPath, body, true), 422, "UNSUPPORTED_COMBINATION")
	}
	// The capabilities name the route with the template routes, after the issue it plans.
	caps := request(c.api, "GET", apiBase+"/capabilities", nil, true)
	if caps.Code != 200 || !strings.Contains(caps.Body.String(), `"template_routes":["POST /issues","POST /issue-plans","GET, POST /document-templates"`) {
		t.Fatal(caps.Body.String())
	}
}

// A read that has expired refuses the plan as it refuses the issue: a working snapshot ends with its read (409, as every read of it),
// and a snapshot that is kept beyond its read is still shown and not issued from (403).
func TestAPlanNeedsTheSnapshotsReadAsAnIssueDoes(t *testing.T) {
	clock := &retentionClock{t: time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)}
	c := newPlanHTTP(t, nil, clock.Now)
	c.publish()
	ctx := t.Context()
	// A kept snapshot: the product vouches for the scope of the reads it prepares from now on, and the freeze is one that is kept.
	working := c.snapshot
	c.source.SetScopeLifetime(24 * time.Hour)
	job, e := c.service.SubmitKeptSnapshot(ctx, c.p, contractsim.FinancialQuery(), "kept")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = c.service.RunOne(ctx); e != nil {
		t.Fatal(e)
	}
	if job, e = c.service.Job(ctx, c.p, job.ID); e != nil || job.SnapshotID == "" {
		t.Fatal(job, e)
	}
	kept := job.SnapshotID
	planOf := func(snapshot string) *httptest.ResponseRecorder {
		return c.ask(c.api, plansPath, map[string]any{"template_id": c.template, "version": 1, "snapshot_id": snapshot, "select": everything})
	}
	issueOf := func(snapshot, key string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(map[string]any{"template_id": c.template, "version": 1, "snapshot_id": snapshot, "row_index": 0})
		return requestWithKey(c.api, "POST", apiBase+"/issues", b, key)
	}
	const three = `{"total":3,"items":[{"row_index":0},{"row_index":1},{"row_index":2}]}`
	// While the reads last, both snapshots are planned, a minute before the end too. Both say the end of the read, which for the kept one is long
	// before it is swept.
	end := clock.Now().Add(contractsim.DefaultReadLifetime).Format(time.RFC3339)
	for _, snapshot := range []string{working, kept} {
		if got := issueUntil.FindStringSubmatch(strings.TrimSpace(planOf(snapshot).Body.String())); got == nil || got[1] != end {
			t.Fatal(got, "want", end)
		}
	}
	answered(t, "the working snapshot", planOf(working), three)
	answered(t, "the kept snapshot while its read lasts", planOf(kept), three)
	clock.Advance(contractsim.DefaultReadLifetime - time.Minute)
	answered(t, "the working snapshot a minute before its read ends", planOf(working), three)
	answered(t, "the kept snapshot a minute before its read ends", planOf(kept), three)
	// The reads are over.
	clock.Advance(2 * time.Minute)
	refused(t, "the plan of a working snapshot whose read has expired", planOf(working), 409, "INTEGRITY_FAILURE")
	refused(t, "the issue of a working snapshot whose read has expired", issueOf(working, "late"), 409, "INTEGRITY_FAILURE")
	if w := request(c.api, "GET", apiBase+"/snapshots/"+kept+"/rows?limit=1", nil, true); w.Code != 200 {
		t.Fatal("the kept snapshot is no longer shown:", w.Code, w.Body.String())
	}
	refused(t, "the plan of a kept snapshot whose read has expired", planOf(kept), 403, "AUTH_SCOPE_DENIED")
	refused(t, "the issue of a kept snapshot whose read has expired", issueOf(kept, "late-kept"), 403, "AUTH_SCOPE_DENIED")
}

// A plan writes nothing and asks the product no more than the admission of an issue does: the catalog of the template's binding and
// the snapshot's authorization, once each, where an admission asks for the authorization twice; no read, no page, no document. No
// job, no audit event, no change of the template's store; and a plan is no admission for the quotas.
func TestAPlanWritesNothingAndAsksTheProductNoMoreThanAnAdmissionDoes(t *testing.T) {
	c := newPlanHTTP(t, nil, nil)
	c.publish()
	ctx := t.Context()
	// What an admission asks: POST /issues, admitted.
	c.product.asked()
	if w := c.issue(c.template, map[string]any{"row_index": 0}, "the admission"); w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	admission := c.product.asked()
	if !reflect.DeepEqual(admission, map[string]int{"DescribeCatalog": 1, "AuthorizeCurrent": 2}) {
		t.Fatalf("the admission of an issue asked the product %v", admission)
	}
	// The state a plan must leave as it is.
	type state struct {
		jobs    []r.Job
		events  []r.AuditEvent
		release any
		catalog any
		listed  int
	}
	read := func() state {
		t.Helper()
		jobs, e := c.repo.Jobs(ctx, c.p.Identity, r.JobListing{Integrations: c.p.Integrations, Limit: r.MaxJobListing})
		if e != nil {
			t.Fatal(e)
		}
		events, e := c.repo.Events(ctx, c.p.Identity, false, r.MaxAuditListing, "")
		if e != nil {
			t.Fatal(e)
		}
		release, e := c.store.Release(c.p.Identity, c.template)
		if e != nil {
			t.Fatal(e)
		}
		catalog, e := c.store.Catalog(c.p.Identity, c.template)
		if e != nil {
			t.Fatal(e)
		}
		all, e := c.store.List(c.p.Identity)
		if e != nil {
			t.Fatal(e)
		}
		return state{jobs, events, release, catalog, len(all)}
	}
	before := read()
	if len(before.jobs) != 2 { // the freeze and the one issue admitted above
		t.Fatalf("%d jobs before the plans", len(before.jobs))
	}
	// Plans of rows, through the audited API: answered, and refused at an item.
	for name, selection := range map[string]map[string]any{"every row": everything, "two rows": rowsOf(0, 2), "no row": rowsOf()} {
		if w := c.ask(c.audited, plansPath, c.planBody(c.template, selection)); w.Code != 200 {
			t.Fatal(name, w.Code, w.Body.String())
		}
		if asked := c.product.asked(); !reflect.DeepEqual(asked, map[string]int{"DescribeCatalog": 1, "AuthorizeCurrent": 1}) {
			t.Fatalf("the plan of %s asked the product %v", name, asked)
		}
	}
	if w := c.ask(c.audited, plansPath, c.planBody(c.template, rowsOf(0, 9))); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	refusedAtAnItem := c.product.asked()
	for call, times := range refusedAtAnItem {
		if times > admission[call] {
			t.Fatalf("a plan refused at an item asked the product for %s %d times, an admission %d", call, times, admission[call])
		}
	}
	// A plan that is refused before its documents asks less, never more: a draft's plan asks nothing.
	draft, e := c.store.Save(c.p.Identity, "", 0, savedTemplate("customer.id"))
	if e != nil {
		t.Fatal(e)
	}
	if w := c.ask(c.audited, plansPath, c.planBody(draft.ID, everything)); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	if asked := c.product.asked(); len(asked) != 0 {
		t.Fatalf("the plan of a draft asked the product %v", asked)
	}
	if after := read(); !reflect.DeepEqual(after.jobs, before.jobs) || !reflect.DeepEqual(after.events, before.events) || !reflect.DeepEqual(after.release, before.release) || !reflect.DeepEqual(after.catalog, before.catalog) || after.listed != before.listed+1 {
		t.Fatalf("a plan changed something:\n%+v\n%+v", before, after)
	}
	// Nothing waits for a worker but the one issue admitted above: the plans queued nothing.
	drain := func() int {
		t.Helper()
		ran := 0
		for {
			did, e := c.service.RunOne(ctx)
			if e != nil {
				t.Fatal(e)
			}
			if !did {
				return ran
			}
			ran++
		}
	}
	if ran := drain(); ran != 1 {
		t.Fatalf("%d jobs waited for a worker, want the one issue", ran)
	}
	// Groups, over the five lines: the same two questions.
	c.groupedSnapshot()
	byCustomer := c.publishInvoice("customer.id")
	c.product.asked()
	before = read()
	for name, selection := range map[string]map[string]any{"every group": everything, "two groups": groupsOf([]string{"customer_c"}, []string{"customer_a"})} {
		if w := c.ask(c.audited, plansPath, c.planBody(byCustomer, selection)); w.Code != 200 {
			t.Fatal(name, w.Code, w.Body.String())
		}
		if asked := c.product.asked(); !reflect.DeepEqual(asked, map[string]int{"DescribeCatalog": 1, "AuthorizeCurrent": 1}) {
			t.Fatalf("the plan of %s asked the product %v", name, asked)
		}
	}
	if w := c.issue(byCustomer, map[string]any{"group": []string{"customer_b"}}, "a group's admission"); w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	if asked := c.product.asked(); !reflect.DeepEqual(asked, map[string]int{"DescribeCatalog": 1, "AuthorizeCurrent": 2}) {
		t.Fatalf("the admission of a group's issue asked the product %v", asked)
	}
	// A plan is no admission: 130 of them, more than the jobs an identity is admitted in an hour (120), are all answered, the store
	// holds no job more for them, and the next issue is admitted.
	for i := range 130 {
		if w := c.ask(c.audited, plansPath, c.planBody(byCustomer, everything)); w.Code != 200 {
			t.Fatalf("plan %d: %d %s", i, w.Code, w.Body.String())
		}
	}
	if after := read(); len(after.jobs) != len(before.jobs)+1 || !reflect.DeepEqual(after.events, before.events) || !reflect.DeepEqual(after.release, before.release) || !reflect.DeepEqual(after.catalog, before.catalog) {
		t.Fatalf("the plans changed something:\n%+v\n%+v", before, after)
	}
	b, _ := json.Marshal(map[string]any{"template_id": byCustomer, "version": 1, "snapshot_id": c.snapshot, "group": []string{"customer_c"}})
	if w := requestWithKey(c.audited, "POST", apiBase+"/issues", b, "after the plans"); w.Code != 202 {
		t.Fatal("an issue after 130 plans:", w.Code, w.Body.String())
	}
	// The audit holds the events of that one issue, the only request through the audited API that is recorded: every plan before it,
	// answered or refused, recorded nothing.
	events, e := c.repo.Events(ctx, c.p.Identity, false, r.MaxAuditListing, "")
	if e != nil {
		t.Fatal(e)
	}
	recorded := []string{}
	for i := len(events) - 1; i >= 0; i-- {
		recorded = append(recorded, events[i].Action+":"+events[i].Outcome)
	}
	if got := strings.Join(recorded, " "); got != "issue.submit:requested issue.submit:succeeded" {
		t.Fatalf("the audit after the plans and one issue: %s", got)
	}
	if ran := drain(); ran != 2 {
		t.Fatalf("%d jobs waited for a worker, want the two issues of groups", ran)
	}
}

// The request is strict JSON within its bound: exactly {template_id, version, snapshot_id, select}, and `select` exactly one of
// {"all": true}, {"rows": [...]} and {"groups": [[...], ...]}. Anything else is 400 before anything is looked up, and a body over
// 1 MiB is 413 before any of it is parsed.
func TestAPlanRequestIsStrictJSONWithinItsBound(t *testing.T) {
	c := newPlanHTTP(t, nil, nil)
	c.publish()
	head := `{"template_id":"` + c.template + `","version":1,"snapshot_id":"` + c.snapshot + `"`
	c.product.asked()
	for name, body := range map[string]string{
		"an empty object":                    `{}`,
		"no selection":                       head + `}`,
		"no version":                         `{"template_id":"` + c.template + `","snapshot_id":"` + c.snapshot + `","select":{"all":true}}`,
		"a version that is text":             `{"template_id":"` + c.template + `","version":"1","snapshot_id":"` + c.snapshot + `","select":{"all":true}}`,
		"a selection of nothing":             head + `,"select":{}}`,
		"all that is false":                  head + `,"select":{"all":false}}`,
		"all that is text":                   head + `,"select":{"all":"true"}}`,
		"all that is null":                   head + `,"select":{"all":null}}`,
		"all and rows":                       head + `,"select":{"all":true,"rows":[0]}}`,
		"all and groups":                     head + `,"select":{"all":true,"groups":[]}}`,
		"rows and groups":                    head + `,"select":{"rows":[0],"groups":[["customer_a"]]}}`,
		"all three":                          head + `,"select":{"all":true,"rows":[],"groups":[]}}`,
		"a selection that is null":           head + `,"select":null}`,
		"a selection that is a list":         head + `,"select":[0,1]}`,
		"a selection that is text":           head + `,"select":"all"}`,
		"rows that are one number":           head + `,"select":{"rows":0}}`,
		"rows that are text":                 head + `,"select":{"rows":["0"]}}`,
		"a row that is a fraction":           head + `,"select":{"rows":[0.5]}}`,
		"a row with an exponent":             head + `,"select":{"rows":[1e0]}}`,
		"a row beyond an integer":            head + `,"select":{"rows":[99999999999999999999]}}`,
		"rows that are null":                 head + `,"select":{"rows":null}}`,
		"a row that is null":                 head + `,"select":{"rows":[0,null]}}`,
		"groups that are keys, not lists":    head + `,"select":{"groups":["customer_a"]}}`,
		"a key of numbers":                   head + `,"select":{"groups":[[1]]}}`,
		"a key that is an object":            head + `,"select":{"groups":[{"customer.id":"customer_a"}]}}`,
		"a key value that is null":           head + `,"select":{"groups":[[null]]}}`,
		"an unknown member of the selection": head + `,"select":{"all":true,"limit":5}}`,
		"a member in another case":           head + `,"select":{"All":true}}`,
		"an unknown member":                  head + `,"select":{"all":true},"batch":"0123456789abcdef0123456789abcdef"}`,
		"a row beside the selection":         head + `,"select":{"all":true},"row_index":0}`,
		"a configuration of the caller's":    head + `,"select":{"all":true},"config":{}}`,
		"the selection twice":                head + `,"select":{"all":true},"select":{"all":true}}`,
		"a member of the selection twice":    head + `,"select":{"rows":[0],"rows":[1]}}`,
		"something after the object":         head + `,"select":{"all":true}} {}`,
		"a list of requests":                 `[` + head + `,"select":{"all":true}}]`,
		"not JSON":                           `select all`,
		"nothing":                            ``,
	} {
		refused(t, name, request(c.api, "POST", plansPath, []byte(body), true), 400, "INVALID_REQUEST")
	}
	// Another content type is no request either.
	q := httptest.NewRequest("POST", plansPath, bytes.NewReader([]byte(head+`,"select":{"all":true}}`)))
	q.Header.Set("Content-Type", "text/plain")
	q.Header.Set("Authorization", "Bearer "+secret)
	w := httptest.NewRecorder()
	c.api.ServeHTTP(w, q)
	refused(t, "a body that is not declared JSON", w, 400, "INVALID_REQUEST")
	if asked := c.product.asked(); len(asked) != 0 {
		t.Fatalf("a request that is none reached the product: %v", asked)
	}
	// The well-formed request, with white space and its members in another order, is the request.
	answered(t, "the members in another order", request(c.api, "POST", plansPath, []byte(` { "select" : { "rows" : [ 2 , 1 ] } , "snapshot_id":"`+c.snapshot+`", "version":1, "template_id":"`+c.template+`" } `), true), `{"total":2,"items":[{"row_index":1},{"row_index":2}]}`)
	// The bound is 1 MiB: a body one byte over it is refused for its size before it is parsed (it is not JSON of the request), with
	// its length declared or not, and a body of exactly the bound is read and judged.
	for _, chunked := range []bool{false, true} {
		send := func(n int) *httptest.ResponseRecorder {
			q := httptest.NewRequest("POST", plansPath, bytes.NewReader(padded(n)))
			if chunked {
				q.ContentLength = -1
			}
			q.Header.Set("Content-Type", "application/json")
			q.Header.Set("Authorization", "Bearer "+secret)
			w := httptest.NewRecorder()
			c.api.ServeHTTP(w, q)
			return w
		}
		refused(t, fmt.Sprintf("one byte over the bound (chunked %t)", chunked), send(1<<20+1), 413, "REQUEST_TOO_LARGE")
		refused(t, fmt.Sprintf("exactly the bound (chunked %t)", chunked), send(1<<20), 400, "INVALID_REQUEST")
	}
	// A selection of 500 keys of 1,000 characters each, half a megabyte, is within it: the keys are refused as keys no group has.
	long := make([][]string, 500)
	for i := range long {
		long[i] = []string{fmt.Sprintf("%04d", i) + strings.Repeat("x", 996)}
	}
	c.groupedSnapshot()
	byCustomer := c.publishInvoice("customer.id")
	refusedPlan(t, "500 long keys no group has", c.plan(byCustomer, map[string]any{"groups": long}), 404, `{"error":"NOT_FOUND","item":0}`)
}

// unaged is the counted product with a bucket that may have no value (S26-B, ADR 0028): the simulator's "none" is a row without one.
type unaged struct{ *countedProduct }

func (u unaged) DescribeCatalog(ctx context.Context, sc r.SourceContext) ([]r.Dataset, error) {
	sets, e := u.countedProduct.DescribeCatalog(ctx, sc)
	for i := range sets {
		sets[i].Columns = slices.Clone(sets[i].Columns)
		for j := range sets[i].Columns {
			if sets[i].Columns[j].ID == "aging.bucket" {
				sets[i].Columns[j].Nullable = true
			}
		}
	}
	return sets, e
}

func (u unaged) ReadPage(ctx context.Context, sc r.SourceContext, read r.PreparedRead, cursor string, limit int) (r.SourcePage, error) {
	page, e := u.countedProduct.ReadPage(ctx, sc, read, cursor, limit)
	rows := make([][]r.Cell, len(page.Rows))
	for i, row := range page.Rows {
		rows[i] = slices.Clone(row)
		for j, c := range row {
			if v, _ := c.Value(); v == "none" {
				rows[i][j] = r.NoValue()
			}
		}
	}
	page.Rows = rows
	return page, e
}

// The rows without a value in the group's field are one document, as they are for POST /issues: `all` finds it, null names it, and it is
// not the group of the empty text, nor of the text "null".
func TestAPlanHasTheDocumentOfTheRowsWithoutAKey(t *testing.T) {
	c := newPlanHTTP(t, func(p *countedProduct) r.Adapter { return unaged{p} }, nil)
	lines := groupLines
	t.Cleanup(func() { groupLines = lines })
	groupLines = [][]string{{"customer_a", "none", "10.00"}, {"customer_a", "current", "20.00"}, {"customer_a", "none", "30.00"}}
	c.groupedSnapshot()
	byBucket := c.publishInvoice("aging.bucket")
	const both = `{"total":2,"items":[{"group":[null],"row_count":2},{"group":["current"],"row_count":1}]}`
	answered(t, "every bucket", c.plan(byBucket, everything), both)
	answered(t, "the two by their keys", c.plan(byBucket, map[string]any{"groups": [][]any{{"current"}, {nil}}}), both)
	answered(t, "the rows without one", c.plan(byBucket, map[string]any{"groups": [][]any{{nil}}}), `{"total":1,"items":[{"group":[null],"row_count":2}]}`)
	two := c.publishInvoice("customer.id", "aging.bucket")
	answered(t, "beside a key that has a value", c.plan(two, map[string]any{"groups": [][]any{{"customer_a", nil}}}), `{"total":1,"items":[{"group":["customer_a",null],"row_count":2}]}`)
	for name, key := range map[string]any{"the empty text": "", "the text null": "null", "the text of the mark": "-"} {
		refusedPlan(t, name, c.plan(byBucket, map[string]any{"groups": [][]any{{key}}}), 404, `{"error":"NOT_FOUND","item":0}`)
	}
	refusedPlan(t, "the rows without a value, twice", c.plan(byBucket, map[string]any{"groups": [][]any{{nil}, {nil}}}), 400, `{"error":"INVALID_REQUEST","item":1}`)
	if w := c.issue(byBucket, map[string]any{"group": []any{nil}}, "without-a-bucket"); w.Code != 202 {
		t.Fatalf("the issue of a planned document: %d %s", w.Code, w.Body.String())
	}
}
