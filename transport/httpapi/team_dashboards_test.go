package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/dashboards"
	"idp.local/reporting/export/xlsx"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/memory"
	"idp.local/reporting/transport/httpapi"
)

// movedCatalog is a source whose datasets have gone on to another version, or away, when the test says so.
type movedCatalog struct {
	r.Adapter
	version *string // "" as they are, "-" none, else the version they all have now
}

func (a movedCatalog) DescribeCatalog(ctx context.Context, sc r.SourceContext) ([]r.Dataset, error) {
	all, e := a.Adapter.DescribeCatalog(ctx, sc)
	if e != nil || *a.version == "" {
		return all, e
	}
	if *a.version == "-" {
		return []r.Dataset{}, nil
	}
	out := append([]r.Dataset{}, all...)
	for i := range out {
		out[i].Ref.Version = *a.version
	}
	return out, nil
}

// ADR 0039: the team's dashboards. What is not published is its designers' and publishers'; the person who saved a version does not publish
// it, a colleague does, and then whoever may read its data has it, and nobody else; one that is published is withdrawn before it is deleted;
// one whose dataset has gone on to another version is named to those who can do something about it.
func TestTheTeamsDashboardsAreReadOncePublishedByAColleague(t *testing.T) {
	p := contractsim.DemoPrincipal()
	source := contractsim.Financial()
	for _, subject := range []string{p.Subject, "bob", "reader"} {
		q := p
		q.Subject = subject
		source.Grant(contractsim.DemoOwner(q, contractsim.FinanceIntegration), contractsim.DefaultGrant())
	}
	version, repo := "", memory.New(time.Now)
	service, e := r.NewService(r.Config{Repository: repo, Connections: []r.Connection{{Tenant: p.Tenant, Integration: contractsim.FinanceIntegration, SourceTenant: "tenant_a", Adapter: movedCatalog{source, &version}}}, CursorKey: []byte(secret), Writer: xlsx.Writer{}})
	if e != nil {
		t.Fatal(e)
	}
	store, e := dashboards.Open(filepath.Join(t.TempDir(), "boards"))
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	caller := p
	demo, _ := httpapi.DemoBearer(secret, p)
	auth := func(req *http.Request) (r.Principal, error) {
		_, e := demo(req)
		return caller, e
	}
	as := func(subject string, roles ...string) {
		caller = p
		caller.Subject, caller.Roles = subject, roles
	}
	fallback, _ := httpapi.Handler(service, auth)
	mounted, e := httpapi.WithDashboards(fallback, service, auth, store)
	if e != nil {
		t.Fatal(e)
	}
	h := httpapi.WithAudit(mounted, repo)
	catalog, e := service.Catalog(t.Context(), p, contractsim.FinanceIntegration)
	if e != nil {
		t.Fatal(e)
	}
	const own, team = "/api/reporting/v1/dashboards", "/api/reporting/v1/team/dashboards"
	ask := func(what, method, path, body string, want int) map[string]any {
		t.Helper()
		w := request(h, method, path, []byte(body), true)
		if w.Code != want {
			t.Fatal(what, w.Code, w.Body.String())
		}
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	list := func(path string) []map[string]any {
		t.Helper()
		w := request(h, "GET", path, nil, true)
		var out []map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || strings.Contains(w.Body.String(), `"saved_by"`) {
			t.Fatal(w.Code, w.Body.String())
		}
		return out
	}
	document := func(id string, expected int, name string) string {
		body, _ := json.Marshal(map[string]any{"id": id, "expected_version": expected, "config": map[string]any{"schema_version": "1.0", "kind": "dashboard", "name": name, "widgets": []any{},
			"binding": map[string]any{"integration_id": contractsim.FinanceIntegration, "dataset": catalog[0].Ref}}})
		return string(body)
	}
	const publish, withdraw = `{"action":"publish","version":1,"expected_revision":0}`, `{"action":"withdraw","version":0,"expected_revision":1}`

	as(p.Subject, r.RoleViewer, r.RoleDesigner, r.RolePublisher)
	id, _ := ask("the save", "POST", team, document("", 0, "每周应收"), 201)["id"].(string)
	at := team + "/" + id
	if len(list(own)) != 0 {
		t.Fatal("the team's dashboard is in the saver's own space")
	}
	if all := list(team); len(all) != 1 || all[0]["saved_by_me"] != true || all[0]["name"] != "每周应收" || all[0]["available"] != nil {
		t.Fatal(all)
	}
	if got := ask("the saver's own approval", "POST", at+"/release", publish, 409); got["error"] != "APPROVAL_REQUIRED" {
		t.Fatal(got)
	}
	// Not published: a reader is told of nothing, and is refused what is worked on.
	as("reader", r.RoleViewer)
	if all := list(team); len(all) != 0 {
		t.Fatal("a reader is shown a draft", all)
	}
	ask("a draft", "GET", at+"?version=1", "", 403)
	ask("the history", "GET", at+"/release", "", 403)
	ask("what is not published", "GET", at+"/published", "", 404)
	ask("a reader's save", "POST", team, document("", 0, "别人的"), 403)
	ask("a reader's deletion", "DELETE", at, "", 403)
	// A colleague who publishes and does not design: sees whose it is not, and publishes it.
	as("bob", r.RoleViewer, r.RolePublisher)
	if all := list(team); len(all) != 1 || all[0]["saved_by_me"] != false {
		t.Fatal(all)
	}
	if got := ask("the colleague reads it", "GET", at+"?version=1", "", 200); got["saved_by_me"] != false {
		t.Fatal(got)
	}
	ask("the colleague's approval", "POST", at+"/release", publish, 200)
	// A later version is a draft again: the reader has the published one, by its name.
	as(p.Subject, r.RoleViewer, r.RoleDesigner)
	ask("the next version", "POST", team, document(id, 1, "每周应收 · 新"), 201)
	if all := list(team); len(all) != 1 || all[0]["version"] != 2.0 || all[0]["published_version"] != 1.0 {
		t.Fatal(all)
	}
	as("reader", r.RoleViewer)
	if all := list(team); len(all) != 1 || all[0]["version"] != 1.0 || all[0]["name"] != "每周应收" || all[0]["saved_by_me"] != nil {
		t.Fatal(all)
	}
	if got := ask("the reader opens it", "GET", at+"/published", "", 200); got["version"] != 1.0 || got["saved_by_me"] != nil {
		t.Fatal(got)
	}
	// It is no right to the data: without the product, and in another tenant, there is none.
	caller.Integrations = nil
	if all := list(team); len(all) != 0 {
		t.Fatal(all)
	}
	ask("without the product", "GET", at+"/published", "", 403)
	as("reader", r.RoleViewer)
	caller.Tenant = "another_tenant"
	ask("another tenant's", "GET", at+"/published", "", 404)

	// The dataset has gone on to another version: a reader is shown nothing, a designer that it is there; and with no version of it left
	// nobody is told of a colleague's, and everybody of their own.
	as(p.Subject, r.RoleViewer, r.RoleDesigner)
	mine, _ := ask("one's own", "POST", own, document("", 0, "我的"), 201)["id"].(string)
	version = "9.9.9"
	if all := list(team); len(all) != 1 || all[0]["available"] != false {
		t.Fatal(all)
	}
	ask("it is not opened", "GET", at+"?version=2", "", 403)
	as("reader", r.RoleViewer)
	if all := list(team); len(all) != 0 {
		t.Fatal(all)
	}
	version = "-"
	as(p.Subject, r.RoleViewer, r.RoleDesigner)
	if all := list(team); len(all) != 0 {
		t.Fatal(all)
	}
	if all := list(own); len(all) != 1 || all[0]["available"] != false {
		t.Fatal(all)
	}

	// Deletion. One's own at once, and without the product's answer; the team's when it is not published, which is a publisher's to end.
	if got := ask("one's own is deleted", "DELETE", own+"/"+mine, "", 200); got["state"] != "deleted" || got["id"] != mine {
		t.Fatal(got)
	}
	ask("and is gone", "DELETE", own+"/"+mine, "", 404)
	version = ""
	ask("one that is read", "DELETE", at, "", 409)
	ask("with a body", "DELETE", at, "{}", 400)
	as("bob", r.RoleViewer, r.RolePublisher)
	ask("the withdrawal", "POST", at+"/release", withdraw, 200)
	as("reader", r.RoleViewer)
	if all := list(team); len(all) != 0 {
		t.Fatal(all)
	}
	as(p.Subject, r.RoleViewer, r.RoleDesigner)
	caller.Integrations = nil
	ask("without the product", "DELETE", at, "", 403)
	as(p.Subject, r.RoleViewer, r.RoleDesigner)
	ask("the team's is deleted", "DELETE", at, "", 200)
	if all := list(team); len(all) != 0 {
		t.Fatal(all)
	}
	events, _ := repo.Events(t.Context(), r.Identity{Tenant: p.Tenant, Issuer: p.Issuer, Subject: p.Subject}, false, 1, "")
	if len(events) != 1 || events[0].Action != "design.change" || events[0].ObjectKind != "dashboard" || events[0].ObjectID != id || events[0].Outcome != "succeeded" {
		t.Fatal(events)
	}
}
