package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/adapters/direct"
	"idp.local/reporting/adapters/direct/files"
	"idp.local/reporting/export/xlsx"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/memory"
	"idp.local/reporting/transport/httpapi"
)

// newFileHTTP composes a product whose tables are files and one that is a database. ada and bob may read everything of both, and are modelers;
// cleo is one too, of the warehouse SH01 alone; vera reads that warehouse.
func newFileHTTP(t *testing.T) *datasetHTTP {
	t.Helper()
	p := contractsim.DemoPrincipal()
	v := &datasetHTTP{t: t, repo: memory.New(time.Now), back: &warehouse{}, subject: "ada", roles: []string{r.RoleModeler}}
	backend, _ := files.Open(direct.Access{})
	kept, database := direct.New(backend, nil, nil, nil, nil), direct.New(v.back, []string{"wms"}, nil, nil, nil)
	for _, s := range []*direct.Source{kept, database} {
		if e := s.UsePlatform(direct.Platform{SourceTenant: "main", Reads: v.repo, Datasets: direct.StoredDatasets(v.repo, p.Issuer), Shelf: direct.Shelf{Store: v.repo, Space: r.Owner{Identity: r.TeamOf(p.Identity), Integration: "manual"}},
			Rights: func(o r.Owner) (direct.Rights, bool) {
				if o.Subject == "cleo" || o.Subject == "vera" {
					return direct.Rights{Companies: []string{"SH01"}}, true
				}
				return direct.Rights{All: true}, o.Subject != "nobody"
			}}); e != nil {
			t.Fatal(e)
		}
	}
	service, e := r.NewService(r.Config{Repository: v.repo, Connections: []r.Connection{{Tenant: p.Tenant, Integration: "manual", SourceTenant: "main", Adapter: kept}, {Tenant: p.Tenant, Integration: "wms", SourceTenant: "main", Adapter: database}}, CursorKey: []byte(secret), Writer: xlsx.Writer{}})
	if e != nil {
		t.Fatal(e)
	}
	demo, _ := httpapi.DemoBearer(secret, p)
	auth := func(req *http.Request) (r.Principal, error) {
		q, e := demo(req)
		q.Subject, q.Roles, q.Integrations = v.subject, v.roles, []string{"manual", "wms"}
		return q, e
	}
	if v.h, e = httpapi.Handler(service, auth); e == nil {
		v.h, e = httpapi.WithDatasets(v.h, service, auth, v.repo)
	}
	if e != nil {
		t.Fatal(e)
	}
	v.h = httpapi.WithAudit(v.h, v.repo)
	return v
}

const (
	manual  = dataSources + "/manual"
	january = "仓库\t月份\t预算\nSH01\t2026/1/31\t1,200.50\nCD01\t2026/1/31\t80\n"
)

func budgetDataset() direct.Definition {
	return direct.Definition{ID: "budget", Name: "预算", Relation: direct.FileRelation("budget-2026"), Timezone: "Asia/Shanghai", Scope: "仓库", Columns: []direct.Column{
		{ID: "month", Label: "月份", Role: "dimension", Type: "date", Source: "月份"}, {ID: "amount", Label: "预算", Role: "metric", Type: "decimal", Scale: 2, Source: "预算", Aggregation: "sum"}}}
}

// A table from a spreadsheet to a reader's result, over HTTP: looked at, saved, confirmed by another, made a dataset, read; replaced by the next one,
// which is held to the dataset first; taken out of force, and removed for good.
func TestATableIsGivenConfirmedReadAndReplaced(t *testing.T) {
	v := newFileHTTP(t)
	v.want("the products", "GET", dataSources, nil, 200, `{"data_sources":[{"integration_id":"manual","datasets":"platform","files":true,"keeper":true},{"integration_id":"wms","datasets":"platform"}]}`)
	v.want("no files yet", "GET", manual+"/files", nil, 200, `{"files":[]}`)
	v.want("a look", "POST", manual+"/file-checks", m{"text": january}, 200, `"problems":[]`, `"problem_count":0`, `{"name":"预算","type":"decimal(6,2)","family":"decimal","nullable":false}`, `"sample":[["SH01","2026-01-31","1200.50"],["CD01","2026-01-31","80"]]`,
		`"look":{"rows":2,"columns":[{"name":"仓库","type":"string","family":"string","filled":2},{"name":"月份","type":"date","family":"date","filled":2},{"name":"预算","type":"decimal(6,2)","family":"decimal","filled":2,"total":"1280.50"}]}`, `"code":"GROUPED_NUMBERS","rows":[2],"count":1`, "!current", "!dataset_problems")
	v.want("a look at what is not one", "POST", manual+"/file-checks", m{"text": "a\tb\n#N/A\t2\n", "types": m{"b": "date"}}, 200, `"problems":[{"row":2,"column":1,"code":"SPREADSHEET_ERROR"},{"row":2,"column":2,"code":"NOT_A_DATE"}],"sample":[]`, "!look")
	save := func(expected int, text string) m {
		return m{"id": "budget-2026", "name": "2026 年预算", "expected_version": expected, "text": text}
	}
	v.want("a save of what is not one", "POST", manual+"/files", save(0, "a\n#N/A\n"), 400, `"error":"INVALID_REQUEST"`, `"file_problems":[{"row":2,"column":1,"code":"SPREADSHEET_ERROR"}]`, `"problem_count":1`)
	v.want("the save", "POST", manual+"/files", save(0, january), 201, `"version":1,"name":"2026 年预算","rows":2`, `"saved_by_me":true,"emptied":false`, "!1200.50", "!SavedBy")
	v.want("the save again", "POST", manual+"/files", save(0, january), 409, "IDEMPOTENCY_CONFLICT")
	v.want("nobody can make a dataset of it yet", "GET", manual+"/relations", nil, 200, `{"relations":[]}`)
	release := manual + "/files/budget-2026/release"
	act := func(action string, version, expected int) m {
		return m{"action": action, "version": version, "expected_revision": expected}
	}
	v.want("confirmed by who saved it", "POST", release, act("confirm", 1, 0), 409, "APPROVAL_REQUIRED")
	v.as("bob", r.RoleModeler)
	v.want("what another saved", "GET", manual+"/files/budget-2026", nil, 200, `"saved_by_me":false`, `"look":{"rows":2`, `"dataset_problems":[]`, "!current", "!1200.50")
	v.want("its rows", "GET", manual+"/files/budget-2026/rows?version=1&from=2", nil, 200, `"from":2,"rows":[["CD01","2026-01-31","80"]],"total":2,"version":1`)
	v.want("the confirmation", "POST", release, act("confirm", 1, 0), 200, `"revision":1,"current_version":1`)
	v.want("the relation", "GET", manual+"/relations", nil, 200, `{"query":"budget-2026","kind":"file","comment":"2026 年预算"}`)
	v.want("its columns", "GET", manual+"/columns?query=budget-2026", nil, 200, `{"name":"月份","type":"date","family":"date","nullable":false}`)
	d := budgetDataset()
	v.want("the dataset", "POST", manual+"/datasets", m{"expected_version": 0, "definition": d}, 201)
	v.as("ada", r.RoleModeler)
	v.want("its publication", "POST", manual+"/datasets/budget/release", m{"action": "publish", "version": 1, "expected_revision": 0}, 200)

	day := time.Now().In(time.FixedZone("", 8*3600)).Format("2006-01-02")
	q := r.QuerySpec{SchemaVersion: "1.0", Integration: "manual", Dataset: r.Ref{ID: "budget", Version: "1"}, Companies: []string{"SH01"}, Metrics: []r.Ref{{ID: "amount", Version: "1"}}, Dimensions: []string{"month"}, Filters: []r.Filter{}, Sort: []r.Sort{}, AsOf: day, Timezone: "Asia/Shanghai", Page: r.PageSpec{Limit: 10}}
	read := func(what, rows, version string) {
		t.Helper()
		subject, roles := v.subject, v.roles
		v.as("vera")
		v.want(what, "POST", "/api/reporting/v1/queries", q, 200, `"rows":`+rows, `"data_class":"manual-entry"`, `"source_watermark":"budget-2026@`+version+`"`)
		v.as(subject, roles...)
	}
	read("a reader's result", `[["2026-01-31","1200.50"]]`, "1")

	next := "仓库\t月份\t预算\nSH01\t2026/1/31\t1,200.50\nSH01\t2026/2/28\t7\n"
	v.want("a look at the next one", "POST", manual+"/file-checks", m{"file_id": "budget-2026", "text": next}, 200, `"current":{"look":{"rows":2`, `"version":1}`, `"added":1,"removed":1,"added_rows":[["SH01","2026-02-28","7"]],"removed_rows":[["CD01","2026-01-31","80"]]`, `"dataset_problems":[]`)
	broken := "仓库\t月份\t预算\nSH01\t2026/1/31\t0.125\n"
	v.want("a look at one that would stop the dataset", "POST", manual+"/file-checks", m{"file_id": "budget-2026", "text": broken}, 200, `"dataset_problems":[{"dataset":"budget","version":"1","problem":{"path":"columns[1]","column":"amount","code":"VALUE_DOES_NOT_FIT"}}]`)
	v.want("it can be kept", "POST", manual+"/files", save(1, broken), 201, `"version":2`)
	v.want("and the next", "POST", manual+"/files", save(2, next), 201, `"version":3`)
	read("nobody reads a draft", `[["2026-01-31","1200.50"]]`, "1")
	v.as("bob", r.RoleModeler)
	v.want("not put in force", "POST", release, act("confirm", 2, 1), 400, `"dataset_problems":[{"dataset":"budget"`)
	v.want("the next one is", "POST", release, act("confirm", 3, 1), 200, `"current_version":3`)
	read("the next result", `[["2026-01-31","1200.50"],["2026-02-28","7.00"]]`, "3")
	v.want("the versions", "GET", manual+"/files/budget-2026/versions", nil, 200, `{"versions":[{"version":3,`, `{"version":1,"name":"2026 年预算","rows":2`)
	v.want("the listing", "GET", manual+"/files", nil, 200, `"id":"budget-2026","name":"2026 年预算","latest_version":3,"current_version":3,"revision":2,"rows":2`)

	v.want("the rows of a version, for good", "DELETE", manual+"/files/budget-2026/versions/2", nil, 200, `{"id":"budget-2026","state":"emptied","version":2}`)
	v.want("not those in force", "DELETE", manual+"/files/budget-2026/versions/3", nil, 409)
	v.want("an emptied version", "GET", manual+"/files/budget-2026?version=2", nil, 200, `"emptied":true`, `"columns":[]`, "!look")
	v.want("its rows", "GET", manual+"/files/budget-2026/rows?version=2", nil, 404, "NOT_FOUND")
	v.want("deleted with a dataset on it", "DELETE", manual+"/files/budget-2026", nil, 409, `"used_by":[{"id":"budget","version":"1"}]`)
	v.want("out of force", "POST", release, act("suspend", 3, 2), 200, `"current_version":0`)
	v.as("vera")
	v.want("a query of a file out of force", "POST", "/api/reporting/v1/queries", q, 409, `{"error":"INTEGRITY_FAILURE"}`)
	v.as("bob", r.RoleModeler)
	v.want("still with a dataset on it", "DELETE", manual+"/files/budget-2026", nil, 409, "used_by")
	v.want("the dataset withdrawn", "POST", manual+"/datasets/budget/release", m{"action": "withdraw", "version": 1, "expected_revision": 1}, 200)
	v.want("the deletion", "DELETE", manual+"/files/budget-2026", nil, 200, `{"id":"budget-2026","state":"deleted"}`)
	v.want("after it", "GET", manual+"/files/budget-2026", nil, 404, "NOT_FOUND")

	v.as("root", r.RoleViewer, r.RoleAdministrator)
	text := v.want("the audit", "GET", "/api/reporting/v1/audit?scope=tenant&limit=200", nil, 200, "!SH01", "!1200.50")
	var log []r.AuditEvent
	if e := json.Unmarshal([]byte(text), &log); e != nil {
		t.Fatal(e)
	}
	counts := map[string]int{}
	for _, e := range log {
		if e.ObjectKind == "file" {
			counts[e.Action+" "+e.ObjectID+" "+e.Outcome]++
		}
	}
	if got := fmt.Sprint(counts); got != "map[design.change  refused:2 design.change  succeeded:3 design.change budget-2026 refused:3 design.change budget-2026 succeeded:2 design.release budget-2026 refused:2 design.release budget-2026 requested:5 design.release budget-2026 succeeded:3]" {
		t.Error(got)
	}
}

// The rows of a file and every change of it are for a modeler who may read everything; the others see which files there are.
func TestWhoMayWorkOnFilesAndOnWhich(t *testing.T) {
	v := newFileHTTP(t)
	v.want("a file", "POST", manual+"/files", m{"id": "a", "name": "a", "expected_version": 0, "text": january}, 201)
	for _, c := range []struct {
		method, path string
		body         any
	}{{"POST", "/file-checks", m{"text": january}}, {"POST", "/files", m{"id": "b", "name": "b", "expected_version": 0, "text": january}}, {"GET", "/files/a", nil}, {"GET", "/files/a/rows", nil}, {"GET", "/files/a/versions", nil}, {"GET", "/files/a/release", nil},
		{"POST", "/files/a/release", m{"action": "confirm", "version": 1, "expected_revision": 0}}, {"DELETE", "/files/a/versions/1", nil}, {"DELETE", "/files/a", nil}} {
		at := c.method + " " + c.path
		v.as("ada", r.RoleViewer, r.RoleDesigner, r.RolePublisher, r.RoleIssuer, r.RoleAdministrator)
		v.want("every other role "+at, c.method, manual+c.path, c.body, 403, "AUTH_ROLE_DENIED")
		v.as("cleo", r.RoleModeler)
		v.want("a modeler of one warehouse "+at, c.method, manual+c.path, c.body, 403, "AUTH_SCOPE_DENIED", "!SH01")
		v.as("nobody", r.RoleModeler)
		v.want("a modeler without a binding "+at, c.method, manual+c.path, c.body, 403, "AUTH_SCOPE_DENIED")
		v.as("ada", r.RoleModeler)
		v.want("a product that is a database "+at, c.method, dataSources+"/wms"+c.path, c.body, 404, "NOT_FOUND")
	}
	v.want("the files of a database", "GET", dataSources+"/wms/files", nil, 404, "NOT_FOUND")
	v.as("cleo", r.RoleModeler)
	v.want("which files there are", "GET", manual+"/files", nil, 200, `"id":"a"`)
	v.want("and that they are not hers to change", "GET", dataSources, nil, 200, `{"integration_id":"manual","datasets":"platform","files":true}`)
	v.as("ada", r.RoleModeler)
	for what, c := range map[string]struct {
		method, path string
		body         any
	}{
		"a field nobody knows": {"POST", "/files", `{"id":"b","name":"b","expected_version":0,"text":"a\n1\n","rows":[]}`}, "no id": {"POST", "/files", m{"name": "b", "expected_version": 0, "text": "a\n1\n"}}, "a type nobody knows": {"POST", "/file-checks", m{"text": "a\n1\n", "types": m{"a": "other"}}},
		"version 0": {"GET", "/files/a?version=0", nil}, "version 01": {"GET", "/files/a?version=01", nil}, "two versions": {"GET", "/files/a?version=1&version=1", nil}, "another query": {"GET", "/files/a?from=1", nil}, "past the end": {"GET", "/files/a/rows?from=3", nil},
		"no such action": {"POST", "/files/a/release", m{"action": "publish", "version": 1, "expected_revision": 0}}, "no version": {"POST", "/files/a/release", m{"action": "confirm", "version": 0, "expected_revision": 0}}, "a version that is no number": {"DELETE", "/files/a/versions/x", nil}, "a deletion with a body": {"DELETE", "/files/a", m{}},
	} {
		v.want(what, c.method, manual+c.path, c.body, 400, "INVALID_REQUEST")
	}
	v.want("a version that is not", "DELETE", manual+"/files/a/versions/2", nil, 404)
	v.want("a file that is not", "GET", manual+"/files/b", nil, 404)
	v.want("more than a request may carry", "POST", manual+"/files", m{"id": "b", "name": "b", "expected_version": 0, "text": "a\n" + strings.Repeat("x", r.MaxResultBytes)}, 413)
}

func TestTheRolesAndTheAuditOfFiles(t *testing.T) {
	const p = "/api/reporting/v1/data-sources/{integration}"
	for pattern, want := range map[string]string{
		"POST " + p + "/file-checks": "", "GET " + p + "/files": "", "POST " + p + "/files": "design.change", "GET " + p + "/files/{id}": "", "GET " + p + "/files/{id}/rows": "", "GET " + p + "/files/{id}/versions": "",
		"DELETE " + p + "/files/{id}": "design.change", "DELETE " + p + "/files/{id}/versions/{version}": "design.change", "GET " + p + "/files/{id}/release": "", "POST " + p + "/files/{id}/release": "design.release",
	} {
		method, _, _ := strings.Cut(pattern, " ")
		action, kind, mandatory := httpapi.AuditAction(method, pattern)
		if got := httpapi.RequiredRole(method, pattern); got != r.RoleModeler || action != want || (action != "") != (kind == "file") || mandatory != (want == "design.release") {
			t.Errorf("%s: %s %q %q %t", pattern, got, action, kind, mandatory)
		}
	}
	if !slices.Contains(r.AuditObjectKinds, "file") {
		t.Error("the audit does not know a file")
	}
}
