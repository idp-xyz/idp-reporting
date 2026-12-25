package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/doctemplates"
	"idp.local/reporting/export/xlsx"
	"idp.local/reporting/issuance"
	"idp.local/reporting/layouts"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/reports"
	"idp.local/reporting/storage/memory"
	"idp.local/reporting/transport/httpapi"
)

// reportSource is a product whose catalogue a test changes: the answer of the simulator with every dataset's version replaced, or an error.
type reportSource struct {
	r.Adapter
	mu      sync.Mutex
	version string
	without string // a column that the catalog no longer has
	fails   error
	asked   int
}

func (a *reportSource) set(version string, fails error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.version, a.fails, a.asked = version, fails, 0
}

func (a *reportSource) DescribeCatalog(ctx context.Context, sc r.SourceContext) ([]r.Dataset, error) {
	a.mu.Lock()
	version, without, fails := a.version, a.without, a.fails
	a.asked++
	a.mu.Unlock()
	if fails != nil {
		return nil, fails
	}
	sets, e := a.Adapter.DescribeCatalog(ctx, sc)
	if e != nil || version == "" && without == "" {
		return sets, e
	}
	sets = slices.Clone(sets)
	for i := range sets {
		if version != "" {
			sets[i].Ref.Version = version
		}
		sets[i].Columns = slices.DeleteFunc(slices.Clone(sets[i].Columns), func(c r.Column) bool { return c.ID == without })
	}
	return sets, nil
}

type reportHTTP struct {
	t                *testing.T
	h                http.Handler
	repo             *memory.Store
	service          *r.Service
	keys             int
	finance, transit *reportSource
	templates        *doctemplates.Store
	// who asks, with which roles and products.
	subject  string
	roles    []string
	products []string
}

const (
	ownReports  = "/api/reporting/v1/reports"
	teamReports = "/api/reporting/v1/team/reports"
)

func newReportHTTP(t *testing.T) *reportHTTP { return newReportHTTPWith(t, nil) }

// newReportHTTPWith is it with the prints of S32-A when there is a renderer for them.
func newReportHTTPWith(t *testing.T, renderer *printRenderer) *reportHTTP {
	t.Helper()
	p := contractsim.DemoPrincipal()
	finance, transit := contractsim.Financial(), contractsim.Transit()
	for _, subject := range []string{"anna", "boris", "vera"} {
		q := p
		q.Subject = subject
		finance.Grant(contractsim.DemoOwner(q, contractsim.FinanceIntegration), contractsim.DefaultGrant())
		transit.Grant(contractsim.DemoOwner(q, contractsim.TransitIntegration), contractsim.TransitGrant())
	}
	v := &reportHTTP{t: t, repo: memory.New(time.Now), finance: &reportSource{Adapter: finance}, transit: &reportSource{Adapter: transit}}
	var e error
	if v.templates, e = doctemplates.Open(filepath.Join(t.TempDir(), "templates")); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { v.templates.Close() })
	config := r.Config{Repository: v.repo, Connections: []r.Connection{
		{Tenant: p.Tenant, Integration: contractsim.FinanceIntegration, SourceTenant: "tenant_a", Adapter: v.finance},
		{Tenant: p.Tenant, Integration: contractsim.TransitIntegration, SourceTenant: "tenant_a", Adapter: v.transit},
	}, CursorKey: []byte(secret), Writer: xlsx.Writer{}}
	if renderer != nil {
		if config.Printer, e = issuance.New(v.templates, nil, renderer); e != nil {
			t.Fatal(e)
		}
		config.Formats = map[string]r.WorkbookWriter{"pdf": xlsx.Writer{}}
	}
	service, e := r.NewService(config)
	if e != nil {
		t.Fatal(e)
	}
	demo, _ := httpapi.DemoBearer(secret, p)
	auth := func(req *http.Request) (r.Principal, error) {
		q, e := demo(req)
		q.Subject, q.Roles, q.Integrations = v.subject, v.roles, v.products
		return q, e
	}
	core, e := httpapi.Handler(service, auth)
	if e != nil {
		t.Fatal(e)
	}
	v.service = service
	h, e := httpapi.WithReports(core, service, auth, v.repo, v.templates)
	if e != nil {
		t.Fatal(e)
	}
	if renderer != nil {
		if h, e = httpapi.WithPrints(h, service, auth, v.repo, v.templates, nil, renderer, printSize); e != nil {
			t.Fatal(e)
		}
	}
	v.h = httpapi.WithAudit(h, v.repo)
	return v
}

// as says who asks next: anna designs, boris publishes, vera reads; all three hold both products unless products are named.
func (v *reportHTTP) as(subject string, products ...string) *reportHTTP {
	v.subject = subject
	v.roles = map[string][]string{"anna": {r.RoleViewer, r.RoleDesigner, r.RolePublisher}, "boris": {r.RoleViewer, r.RolePublisher}, "vera": {r.RoleViewer}}[subject]
	v.products = products
	if len(products) == 0 {
		v.products = []string{contractsim.FinanceIntegration, contractsim.TransitIntegration}
	}
	return v
}

// ask answers the body of a request whose status must be the one wanted.
func (v *reportHTTP) ask(want int, method, path string, body any) string {
	v.t.Helper()
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
	}
	v.keys++
	w := requestWithKey(v.h, method, path, b, fmt.Sprintf("k%d", v.keys))
	if w.Code != want {
		v.t.Fatalf("%s %s as %s: %d %s, want %d", method, path, v.subject, w.Code, w.Body.String(), want)
	}
	return strings.TrimSpace(w.Body.String())
}

func (v *reportHTTP) save(path, id string, expected int, d reports.Document) string {
	v.t.Helper()
	var out struct{ ID string }
	if e := json.Unmarshal([]byte(v.ask(201, "POST", path, map[string]any{"id": id, "expected_version": expected, "config": d})), &out); e != nil {
		v.t.Fatal(e)
	}
	return out.ID
}

func release(action string, version, expected int) map[string]any {
	return map[string]any{"action": action, "version": version, "expected_revision": expected}
}

type reportListing struct {
	Reports []struct {
		ID, Name, Folder string
		Version          int
		Latest           int `json:"latest_version"`
		Published        int `json:"published_version"`
		Available        bool
	}
	Unavailable []string
}

func (v *reportHTTP) list(path string) reportListing {
	v.t.Helper()
	var out reportListing
	b := v.ask(200, "GET", path, nil)
	if e := json.Unmarshal([]byte(b), &out); e != nil || out.Reports == nil || out.Unavailable == nil {
		v.t.Fatal(b, e)
	}
	return out
}

func (l reportListing) names() string {
	out := []string{}
	for _, x := range l.Reports {
		name := x.Name
		if !x.Available {
			name += "(gone)"
		}
		out = append(out, name)
	}
	return strings.Join(out, " ")
}

func financeReport(name string) reports.Document {
	return reports.Document{Schema: "1.0", Name: name, Folder: "财务",
		Binding:       layouts.Binding{Integration: contractsim.FinanceIntegration, Dataset: contractsim.FinancialQuery().Dataset},
		Parameters:    []reports.Parameter{{ID: "company", Label: "公司", Required: true, Target: reports.Target{Kind: "companies"}}, {ID: "as_of", Label: "时点", Required: true, Target: reports.Target{Kind: "as_of"}, Default: &reports.Value{Relative: "last_month_end"}}},
		Presentations: []reports.Presentation{{Kind: "table", Table: &reports.Table{Columns: []layouts.Column{{ID: "customer.id", Align: "left"}}}}},
		Formats:       []string{"xlsx"}}
}

func transitReport(name string) reports.Document {
	d := financeReport(name)
	d.Folder = "运营"
	d.Binding = layouts.Binding{Integration: contractsim.TransitIntegration, Dataset: contractsim.TransitQuery().Dataset}
	d.Presentations = []reports.Presentation{{Kind: "table", Table: &reports.Table{Columns: []layouts.Column{{ID: "shipment.no", Align: "left"}}}}}
	return d
}

// S28-A (ADR 0031 decision 4): a shared report is published by a second person, and is then seen by every viewer who could run it: nobody
// else, and nothing of what is not published.
func TestASharedReportIsSeenByWhoeverCouldRunIt(t *testing.T) {
	v := newReportHTTP(t)
	const finance, transit = contractsim.FinanceIntegration, contractsim.TransitIntegration
	id := v.as("anna").save(teamReports, "", 0, financeReport("应收账龄"))
	other := v.save(teamReports, "", 0, transitReport("运单时效"))
	if l := v.list(teamReports); len(l.Reports) != 0 {
		t.Fatalf("drafts are offered: %+v", l)
	}
	if l := v.list(teamReports + "?view=all"); l.names() != "应收账龄 运单时效" || l.Reports[0].Published != 0 || l.Reports[0].Latest != 1 {
		t.Fatalf("%+v", l)
	}
	// Whoever saved it does not approve it; a reader neither saves, publishes, deletes nor sees what is not published.
	if b := v.ask(409, "POST", teamReports+"/"+id+"/release", release("publish", 1, 0)); b != `{"error":"APPROVAL_REQUIRED"}` {
		t.Fatal(b)
	}
	v.as("vera")
	for _, c := range [][2]string{{"GET", teamReports + "?view=all"}, {"GET", teamReports + "/" + id}, {"GET", teamReports + "/" + id + "/release"}, {"POST", teamReports}, {"POST", teamReports + "/" + id + "/release"}, {"DELETE", teamReports + "/" + id}} {
		if b := v.ask(403, c[0], c[1], nil); b != `{"error":"AUTH_ROLE_DENIED"}` {
			t.Fatal(c, b)
		}
	}
	v.ask(404, "GET", teamReports+"/"+id+"/published", nil)
	if b := v.as("boris").ask(200, "GET", teamReports+"/"+id, nil); !strings.Contains(b, `"saved_by_me":false`) || strings.Contains(b, `"saved_by":`) {
		t.Fatal(b)
	}
	for _, x := range []string{id, other} {
		if b := v.ask(200, "POST", teamReports+"/"+x+"/release", release("publish", 1, 0)); !strings.Contains(b, `"published_version":1`) {
			t.Fatal(b)
		}
	}
	// A new version is not the published one.
	v.as("anna").save(teamReports, id, 1, financeReport("应收账龄（草稿）"))
	if l := v.as("vera").list(teamReports); l.names() != "应收账龄 运单时效" || l.Reports[0].Version != 1 || l.Reports[0].Latest != 2 || l.Reports[0].Folder != "财务" || len(l.Unavailable) != 0 {
		t.Fatalf("%+v", l)
	}
	var opened struct {
		Version   int
		Config    reports.Document
		Available bool
		Defaults  []reports.Argument
		SavedByMe *bool `json:"saved_by_me"`
	}
	if e := json.Unmarshal([]byte(v.ask(200, "GET", teamReports+"/"+id+"/published", nil)), &opened); e != nil || opened.Version != 1 || opened.Config.Name != "应收账龄" || !opened.Available || opened.SavedByMe != nil {
		t.Fatalf("%+v %v", opened, e)
	}
	// The default a page shows is the last day of the month before, on the dataset's calendar.
	zone, _ := time.LoadLocation("Asia/Shanghai")
	y, m, _ := time.Now().In(zone).Date()
	if want := time.Date(y, m, 0, 0, 0, 0, 0, time.UTC).Format(time.DateOnly); len(opened.Defaults) != 1 || opened.Defaults[0].ID != "as_of" || !slices.Equal(opened.Defaults[0].Values, []string{want}) {
		t.Fatalf("%+v, want %s", opened.Defaults, want)
	}

	// Not bound to the product: the report is not there, and nothing says that it is.
	if l := v.as("vera", transit).list(teamReports); l.names() != "运单时效" || len(l.Unavailable) != 0 {
		t.Fatalf("%+v", l)
	}
	if b := v.ask(403, "GET", teamReports+"/"+id+"/published", nil); b != `{"error":"AUTH_SCOPE_DENIED"}` {
		t.Fatal(b)
	}
	// A product that does not answer is named and takes only its own reports with it.
	v.finance.set("", r.ErrUnavailable)
	if l := v.as("vera").list(teamReports); l.names() != "运单时效" || !slices.Equal(l.Unavailable, []string{finance}) {
		t.Fatalf("%+v", l)
	}
	v.ask(503, "GET", teamReports+"/"+id+"/published", nil)
	v.finance.set("", errors.New("a text of the product's own"))
	if l := v.list(teamReports); !slices.Equal(l.Unavailable, []string{finance}) {
		t.Fatalf("%+v", l)
	}
	// The product no longer lets the person in: as if it were not there.
	v.finance.set("", r.ErrDenied)
	if l := v.list(teamReports); l.names() != "运单时效" || len(l.Unavailable) != 0 {
		t.Fatalf("%+v", l)
	}
	// Its dataset version has left the catalogue: gone for readers, marked for those who work on it, who can open it and move it on.
	v.finance.set("9.0.0", nil)
	if l := v.list(teamReports); l.names() != "运单时效" {
		t.Fatalf("%+v", l)
	}
	if b := v.ask(403, "GET", teamReports+"/"+id+"/published", nil); b != `{"detail":{"reason":"DATASET_ABSENT","entry":"binding"},"error":"AUTH_SCOPE_DENIED"}` {
		t.Fatal(b)
	}
	if l := v.as("anna").list(teamReports + "?view=all"); l.names() != "应收账龄（草稿）(gone) 运单时效" {
		t.Fatalf("%+v", l)
	}
	if b := v.ask(200, "GET", teamReports+"/"+id+"?version=1", nil); !strings.Contains(b, `"available":false`) || strings.Contains(b, `"defaults"`) {
		t.Fatal(b)
	}
	if b := v.ask(403, "POST", teamReports, map[string]any{"id": id, "expected_version": 2, "config": financeReport("应收账龄")}); !strings.Contains(b, "DATASET_ABSENT") {
		t.Fatal(b)
	}
	moved := financeReport("应收账龄")
	moved.Binding.Dataset.Version = "9.0.0"
	v.save(teamReports, id, 2, moved)

	// A withdrawal and a deletion do not wait for a product that is silent.
	v.finance.set("", r.ErrUnavailable)
	if b := v.as("boris").ask(200, "GET", teamReports+"/"+id+"/release", nil); !strings.Contains(b, `"revision":1`) {
		t.Fatal(b)
	}
	v.as("anna").ask(409, "DELETE", teamReports+"/"+id, nil)
	v.ask(200, "POST", teamReports+"/"+id+"/release", release("withdraw", 0, 1))
	v.ask(200, "DELETE", teamReports+"/"+id, nil)
	v.ask(404, "GET", teamReports+"/"+id, nil)
}

func TestOnesOwnReportsAreOnesOwn(t *testing.T) {
	v := newReportHTTP(t)
	id := v.as("anna").save(ownReports, "", 0, financeReport("我的"))
	if l := v.list(ownReports); l.names() != "我的" {
		t.Fatalf("%+v", l)
	}
	if l := v.list(ownReports + "?view=published"); l.names() != "" {
		t.Fatalf("%+v", l)
	}
	if b := v.ask(200, "GET", ownReports+"/"+id, nil); strings.Contains(b, "saved_by") || !strings.Contains(b, `"available":true`) {
		t.Fatal(b)
	}
	// One's own needs no second person.
	v.ask(200, "POST", ownReports+"/"+id+"/release", release("publish", 1, 0))
	v.ask(200, "GET", ownReports+"/"+id+"/published", nil)
	if l := v.list(teamReports + "?view=all"); l.names() != "" {
		t.Fatalf("one's own is in the shared space: %+v", l)
	}
	v.as("boris").ask(404, "GET", ownReports+"/"+id, nil)
	if l := v.list(ownReports); l.names() != "" {
		t.Fatalf("%+v", l)
	}
}

// What a save and a publication are held to, and what the refusal says: the reason and the entry, and no value.
func TestAReportIsAcceptedAgainstItsDatasetItsTemplatesAndTheDeployment(t *testing.T) {
	v := newReportHTTP(t)
	owner := r.TeamOf(r.Identity{Tenant: contractsim.DemoPrincipal().Tenant, Issuer: contractsim.DemoPrincipal().Issuer, Subject: "anna"})
	digest := func(subject string) string {
		p := contractsim.DemoPrincipal()
		p.Subject = subject
		return r.ActorDigest(p.Identity)
	}
	template := func(saver string, change func(*doctemplates.Document)) reports.Presentation {
		d := savedTemplate("customer.id")
		if change != nil {
			change(&d)
		}
		entry, e := v.templates.SaveAs(owner, digest(saver), "", 0, d)
		if e != nil {
			t.Fatal(e)
		}
		return reports.Presentation{Kind: "document", Label: "对账单", Template: &reports.TemplateRef{ID: entry.ID, Version: entry.Version}}
	}
	const secretText = "company_secret"
	for name, c := range map[string]struct {
		change func(*reports.Document)
		status int
		want   string
	}{
		"a shape": {func(d *reports.Document) { d.Name = "" }, 400, `{"detail":{"reason":"SHAPE","entry":"name"},"error":"INVALID_REQUEST"}`},
		"a value": {func(d *reports.Document) {
			d.Parameters[0].Default = &reports.Value{Values: []string{secretText, secretText}}
		}, 400, `{"detail":{"reason":"VALUE","entry":"parameters.company"},"error":"INVALID_REQUEST"}`},
		"a sort nobody publishes": {func(d *reports.Document) { d.Sort = []r.Sort{{Field: "customer.secret", Direction: "asc"}} }, 400, `{"detail":{"reason":"NOT_PUBLISHED","entry":"sort.0"},"error":"INVALID_REQUEST"}`},
		"a format nobody makes":   {func(d *reports.Document) { d.Formats = []string{"xlsx", "pdf"} }, 422, `{"detail":{"reason":"FORMAT","entry":"export_formats"},"error":"UNSUPPORTED_COMBINATION"}`},
		"a template that is not there": {func(d *reports.Document) {
			d.Presentations = append(d.Presentations, reports.Presentation{Kind: "document", Label: "x", Template: &reports.TemplateRef{ID: strings.Repeat("a", 32), Version: 1}})
		}, 400, `{"detail":{"reason":"TEMPLATE","entry":"presentations.1"},"error":"INVALID_REQUEST"}`},
		"a template of another dataset": {func(d *reports.Document) {
			d.Presentations = append(d.Presentations, template("boris", func(x *doctemplates.Document) { x.Binding.Dataset.Version = "8" }))
		}, 400, `{"detail":{"reason":"TEMPLATE","entry":"presentations.1"},"error":"INVALID_REQUEST"}`},
	} {
		d := financeReport("x")
		c.change(&d)
		if b := v.as("anna").ask(c.status, "POST", teamReports, map[string]any{"id": "", "expected_version": 0, "config": d}); b != c.want || strings.Contains(b, secretText) {
			t.Errorf("%s: %s", name, b)
		}
	}
	v.ask(400, "POST", teamReports, map[string]any{"id": "", "expected_version": 0, "config": map[string]any{"schema_version": "1.0", "sql": "x"}})
	if w := request(v.h, "POST", teamReports, []byte(`{"id":"","expected_version":0,"config":{"name":"`+strings.Repeat("a", 2*reports.MaxBytes)+`"}}`), true); w.Code != 413 {
		t.Fatal(w.Code)
	}
	// The approval covers the template a version pins: boris saved it, so boris is not the second person; vera with a publisher's role is.
	d := financeReport("对账")
	d.Presentations = append(d.Presentations, template("boris", nil))
	id := v.save(teamReports, "", 0, d)
	if b := v.as("boris").ask(409, "POST", teamReports+"/"+id+"/release", release("publish", 1, 0)); b != `{"detail":{"reason":"TEMPLATE","entry":"presentations.1"},"error":"APPROVAL_REQUIRED"}` {
		t.Fatal(b)
	}
	v.as("vera").roles = []string{r.RoleViewer, r.RolePublisher}
	v.ask(200, "POST", teamReports+"/"+id+"/release", release("publish", 1, 0))
	// In one's own space a template of one's own space is pinned, not the shared one.
	if b := v.as("anna").ask(400, "POST", ownReports, map[string]any{"id": "", "expected_version": 0, "config": d}); !strings.Contains(b, "TEMPLATE") {
		t.Fatal(b)
	}
	for _, path := range []string{ownReports + "?view=mine", ownReports + "?view=all&view=all", ownReports + "?limit=5", teamReports + "/" + id + "?version=0", teamReports + "/" + id + "?version=x", teamReports + "/" + id + "/published?version=1"} {
		v.ask(400, "GET", path, nil)
	}
	v.ask(400, "POST", teamReports+"/"+id+"/release", release("archive", 1, 1))
	v.ask(400, "POST", teamReports+"/"+id+"/release", release("publish", 0, 1))
	v.ask(409, "POST", teamReports+"/"+id+"/release", release("withdraw", 0, 0))
}

// A listing asks each product once, all of them at the same time, however many reports it has.
func TestTheListingOfReportsAsksEachProductOnce(t *testing.T) {
	v := newReportHTTP(t)
	v.as("anna")
	for n := range 12 {
		v.save(ownReports, "", 0, financeReport(fmt.Sprintf("f%02d", n)))
		v.save(ownReports, "", 0, transitReport(fmt.Sprintf("t%02d", n)))
	}
	v.finance.set("", nil)
	v.transit.set("", nil)
	if l := v.list(ownReports); len(l.Reports) != 24 || v.finance.asked != 1 || v.transit.asked != 1 {
		t.Fatal(len(l.Reports), v.finance.asked, v.transit.asked)
	}
}

func TestTheRolesAndTheAuditOfReports(t *testing.T) {
	for _, base := range []string{ownReports, teamReports} {
		for _, c := range []struct {
			pattern, role, action string
			mandatory             bool
		}{
			{"GET " + base, r.RoleViewer, "", false},
			{"GET " + base + "/{id}", r.RoleViewer, "", false},
			{"GET " + base + "/{id}/published", r.RoleViewer, "", false},
			{"GET " + base + "/{id}/release", r.RoleViewer, "", false},
			{"POST " + base, r.RoleDesigner, "design.change", false},
			{"DELETE " + base + "/{id}", r.RoleDesigner, "design.change", false},
			{"POST " + base + "/{id}/release", r.RolePublisher, "design.release", true},
			{"POST " + base + "/{id}/runs", r.RoleViewer, "", false},
			{"POST " + base + "/{id}/exports", r.RoleViewer, "export.submit", false},
			{"POST " + base + "/{id}/print-plans", r.RoleViewer, "", false},
			{"POST " + base + "/{id}/prints", r.RoleViewer, "report.print", false},
		} {
			method, _, _ := strings.Cut(c.pattern, " ")
			want := "report"
			if c.action == "export.submit" || c.action == "report.print" {
				want = "export"
			}
			action, kind, mandatory := httpapi.AuditAction(method, c.pattern)
			if got := httpapi.RequiredRole(method, c.pattern); got != c.role || action != c.action || action != "" && kind != want || mandatory != c.mandatory {
				t.Errorf("%s: %s %s %s %v", c.pattern, got, action, kind, mandatory)
			}
		}
	}
	v := newReportHTTP(t)
	id := v.as("anna").save(teamReports, "", 0, financeReport("x"))
	v.ask(409, "POST", teamReports+"/"+id+"/release", release("publish", 1, 0))
	v.as("boris").ask(200, "POST", teamReports+"/"+id+"/release", release("publish", 1, 0))
	v.as("vera").ask(403, "GET", teamReports+"/"+id, nil)
	events, e := v.repo.Events(t.Context(), r.Identity{Tenant: contractsim.DemoPrincipal().Tenant, Issuer: contractsim.DemoPrincipal().Issuer, Subject: "x"}, true, 20, "")
	if e != nil {
		t.Fatal(e)
	}
	got := []string{}
	for _, x := range events {
		if x.ObjectKind == "report" && x.Action == "design.release" && x.ObjectID != id {
			t.Fatalf("%+v", x)
		}
		got = append(got, x.Subject+" "+x.Action+" "+x.ObjectKind+" "+x.Outcome)
	}
	slices.Reverse(got)
	if want := []string{"anna design.change report succeeded", "anna design.release report requested", "anna design.release report refused", "boris design.release report requested", "boris design.release report succeeded", "vera role.refused route refused"}; !slices.Equal(got, want) {
		t.Fatal(strings.Join(got, "\n"))
	}
}
