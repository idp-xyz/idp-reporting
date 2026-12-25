package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/adapters/direct"
	"idp.local/reporting/export/xlsx"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/memory"
	"idp.local/reporting/transport/httpapi"
)

const dataSources = "/api/reporting/v1/data-sources"

// warehouse is a database of one table: wms.stock(warehouse, item, qty).
type warehouse struct {
	err  error
	rows []string // warehouse|item|qty
}

func (b *warehouse) Check(context.Context) error { return b.err }
func (b *warehouse) Close()                      {}
func (b *warehouse) Relations(context.Context) ([]direct.SourceRelation, error) {
	return []direct.SourceRelation{{Relation: direct.Relation{Query: "aging"}, Kind: "query"}, {Relation: direct.Relation{Schema: "wms", Name: "stock"}, Kind: "table", Comment: "现存量"}}, b.err
}
func (b *warehouse) Describe(_ context.Context, rel direct.Relation, names []string) ([]direct.SourceColumn, error) {
	if b.err != nil {
		return nil, b.err
	}
	if rel.Name != "stock" {
		return nil, direct.ErrRelation
	}
	all := []direct.SourceColumn{{Name: "warehouse", Type: "text", Family: direct.FamilyString}, {Name: "item", Type: "text", Family: direct.FamilyString}, {Name: "qty", Type: "numeric", Family: direct.FamilyDecimal, Nullable: true}}
	var gone []string
	for _, n := range names {
		if !slices.ContainsFunc(all, func(c direct.SourceColumn) bool { return c.Name == n }) {
			gone = append(gone, n)
		}
	}
	if gone != nil {
		return nil, direct.MissingColumns(gone)
	}
	return all, nil
}
func (b *warehouse) Read(_ context.Context, p direct.Plan) (direct.Rows, error) {
	out := direct.Rows{Rows: [][]*string{}, At: time.Now()}
	for _, line := range b.rows {
		v := strings.Split(line, "|")
		if p.Scopes != nil && !slices.Contains(p.Scopes, v[0]) || len(out.Rows) == p.Limit {
			continue
		}
		out.Rows, out.Scopes = append(out.Rows, []*string{&v[1], &v[2]}), append(out.Scopes, &v[0])
	}
	return out, b.err
}

type datasetHTTP struct {
	t       *testing.T
	h       http.Handler
	repo    *memory.Store
	back    *warehouse
	subject string
	roles   []string
}

func stockDataset(id string) direct.Definition {
	return direct.Definition{ID: id, Name: "库存", Relation: direct.Relation{Schema: "wms", Name: "stock"}, Timezone: "Asia/Shanghai", Scope: "warehouse", Columns: []direct.Column{
		{ID: "item", Label: "物料", Role: "dimension", Type: "string", Source: "item"}, {ID: "qty", Label: "数量", Role: "metric", Type: "decimal", Scale: 2, Source: "qty", Aggregation: "sum"}},
		Filters: []r.FilterSpec{{Field: "item", Operators: []string{"eq"}, Required: true}}}
}

// newDatasetHTTP composes three products: "wms" keeps its datasets in the platform, "wms-file" in a file, and the finance one answers for
// itself. ada and bob are modelers of the warehouses 1000 and 1000, 1100; vera has the default roles.
func newDatasetHTTP(t *testing.T) *datasetHTTP {
	t.Helper()
	p := contractsim.DemoPrincipal()
	v := &datasetHTTP{t: t, repo: memory.New(time.Now), back: &warehouse{rows: []string{"1000|a|1.5", "1100|b|2"}}, subject: "ada", roles: []string{r.RoleViewer, r.RoleModeler}}
	kept := direct.New(v.back, []string{"wms"}, []string{"aging"}, nil, nil)
	filed := direct.New(v.back, []string{"wms"}, nil, nil, []direct.Published{{Version: "7", Definition: stockDataset("filed")}})
	for _, s := range []*direct.Source{kept, filed} {
		if e := s.UsePlatform(direct.Platform{SourceTenant: "main", Reads: v.repo, Datasets: direct.StoredDatasets(v.repo, p.Issuer), Rights: func(o r.Owner) (direct.Rights, bool) {
			rights, ok := map[string]direct.Rights{"ada": {Companies: []string{"1000"}}, "bob": {Companies: []string{"1000", "1100"}}, "vera": {Companies: []string{"1100"}}, "root": {All: true}}[o.Subject]
			return rights, ok
		}}); e != nil {
			t.Fatal(e)
		}
	}
	service, e := r.NewService(r.Config{Repository: v.repo, Connections: []r.Connection{
		{Tenant: p.Tenant, Integration: "wms", SourceTenant: "main", Adapter: kept}, {Tenant: p.Tenant, Integration: "wms-file", SourceTenant: "main", Adapter: filed},
		{Tenant: p.Tenant, Integration: contractsim.FinanceIntegration, SourceTenant: "tenant_a", Adapter: contractsim.Financial()}, {Tenant: p.Tenant, Integration: "not-hers", SourceTenant: "main", Adapter: kept},
	}, CursorKey: []byte(secret), Writer: xlsx.Writer{}})
	if e != nil {
		t.Fatal(e)
	}
	demo, _ := httpapi.DemoBearer(secret, p)
	auth := func(req *http.Request) (r.Principal, error) {
		q, e := demo(req)
		q.Subject, q.Roles, q.Integrations = v.subject, v.roles, []string{"wms", "wms-file", contractsim.FinanceIntegration}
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

func (v *datasetHTTP) as(subject string, roles ...string) *datasetHTTP {
	v.subject, v.roles = subject, roles
	return v
}

func (v *datasetHTTP) do(method, path string, body any) (int, string) {
	v.t.Helper()
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
		if s, ok := body.(string); ok {
			b = []byte(s)
		}
	}
	w := request(v.h, method, path, b, true)
	return w.Code, strings.TrimSpace(w.Body.String())
}

// want asks and holds the answer to its status and to texts it must hold; one that begins with ! it must not.
func (v *datasetHTTP) want(what, method, path string, body any, status int, holds ...string) string {
	v.t.Helper()
	got, text := v.do(method, path, body)
	if got != status {
		v.t.Errorf("%s: %d %s, want %d", what, got, text, status)
	}
	for _, h := range holds {
		if no, ok := strings.CutPrefix(h, "!"); ok && strings.Contains(text, no) || !ok && !strings.Contains(text, h) {
			v.t.Errorf("%s: %s, want %s", what, text, h)
		}
	}
	return text
}

type m = map[string]any

// A dataset from nothing to a reader's result, over HTTP: a modeler sees what can be read, looks at a few rows with the companies the modeler
// may read, saves; another publishes; a reader's catalogue has it by its name and a query answers; a withdrawal ends it at once.
func TestADatasetIsMadePublishedReadAndWithdrawn(t *testing.T) {
	v := newDatasetHTTP(t)
	d := stockDataset("stock")
	v.want("the products", "GET", dataSources, nil, 200, `{"data_sources":[{"integration_id":"wms","datasets":"platform"},{"integration_id":"wms-file","datasets":"file"}]}`)
	v.want("the relations", "GET", dataSources+"/wms/relations", nil, 200, `{"query":"aging","kind":"query"}`, `{"schema":"wms","name":"stock","kind":"table","comment":"现存量"}`)
	v.want("the columns", "GET", dataSources+"/wms/columns?schema=wms&name=stock", nil, 200, `{"name":"qty","type":"numeric","family":"decimal","nullable":true}`)
	v.want("another schema's", "GET", dataSources+"/wms/columns?schema=hr&name=stock", nil, 404, "NOT_FOUND")
	for _, q := range []string{"", "?schema=wms", "?schema=wms&name=stock&query=aging", "?query=", "?query=a&query=b", "?schema=wms&name=stock&x=1"} {
		v.want("columns"+q, "GET", dataSources+"/wms/columns"+q, nil, 400, "INVALID_REQUEST")
	}
	v.want("a definition that fits", "POST", dataSources+"/wms/checks", m{"definition": d}, 200, `{"problems":[]}`)
	wrong := stockDataset("stock")
	wrong.Columns[0].Source, wrong.Columns[1].Source = "sku", "warehouse"
	v.want("a column that is not there", "POST", dataSources+"/wms/checks", m{"definition": wrong}, 200, `{"problems":[{"path":"columns[0].source","column":"item","code":"COLUMN_MISSING"}]}`)
	wrong.Columns[0].Source = "item"
	v.want("a type that does not fit", "POST", dataSources+"/wms/checks", m{"definition": wrong}, 200, `{"path":"columns[1].type","column":"qty","code":"SOURCE_TYPE_DOES_NOT_FIT"}`)
	wrong.Name, wrong.Timezone = "", "Mars"
	v.want("two things wrong at once", "POST", dataSources+"/wms/checks", m{"definition": wrong}, 200, `"path":"name"`, `"path":"timezone"`)
	day := time.Now().In(time.FixedZone("", 8*3600)).Format("2006-01-02")
	look := func(companies ...string) m { return m{"definition": d, "companies": companies, "as_of": day} }
	v.want("a preview", "POST", dataSources+"/wms/previews", look("1000"), 200, `"rows":[["a","1.50"]]`, `"more":false`, "!problem")
	v.want("a preview of another's warehouse", "POST", dataSources+"/wms/previews", look("1100"), 403, "AUTH_SCOPE_DENIED")
	v.want("a preview of everything", "POST", dataSources+"/wms/previews", look("*"), 403, "AUTH_SCOPE_DENIED")
	v.want("a preview of a definition that is not one", "POST", dataSources+"/wms/previews", m{"definition": wrong, "companies": []string{"1000"}, "as_of": day}, 400, `"error":"INVALID_REQUEST"`, `"problems":[{"path":"name"`)

	save := func(expected int, d direct.Definition) m { return m{"expected_version": expected, "definition": d} }
	v.want("a save that is not one", "POST", dataSources+"/wms/datasets", save(0, wrong), 400, `"problems":[{"path":"name","code":"INVALID_TEXT"}`)
	v.want("a field nobody knows", "POST", dataSources+"/wms/datasets", `{"expected_version":0,"definition":{"sql":"select 1"}}`, 400, "INVALID_REQUEST")
	v.want("the save", "POST", dataSources+"/wms/datasets", save(0, d), 201, `"version":1`, `"saved_by_me":true`, `"id":"stock"`)
	v.want("the save again", "POST", dataSources+"/wms/datasets", save(0, d), 409, "IDEMPOTENCY_CONFLICT")
	release := dataSources + "/wms/datasets/stock/release"
	act := func(action string, version, expected int) m {
		return m{"action": action, "version": version, "expected_revision": expected}
	}
	v.want("published by who saved it", "POST", release, act("publish", 1, 0), 409, "APPROVAL_REQUIRED")
	catalogue := "/api/reporting/v1/catalog?integration_id=wms"
	v.as("vera")
	v.want("a reader before", "GET", catalogue, nil, 200, "!stock")
	v.as("bob", r.RoleModeler)
	v.want("what another saved", "GET", dataSources+"/wms/datasets/stock", nil, 200, `"saved_by_me":false`, `"definition":{"id":"stock"`)
	v.want("the publication", "POST", release, act("publish", 1, 0), 200, `"revision":1`, `"published_versions":[1]`)
	v.want("the listing", "GET", dataSources+"/wms/datasets", nil, 200, `"kept_in":"platform"`, `"latest_version":1,"published_versions":[1],"revision":1`, `"file_datasets":[]`)
	v.want("deleted while published", "DELETE", dataSources+"/wms/datasets/stock", nil, 409)
	v.as("vera")
	v.want("a reader's catalogue", "GET", catalogue, nil, 200, `"dataset":{"id":"stock","version":"1"}`, `"data_class":"direct-read"`, `"name":"库存"`, "!wms.stock", "!warehouse")
	q := r.QuerySpec{SchemaVersion: "1.0", Integration: "wms", Dataset: r.Ref{ID: "stock", Version: "1"}, Companies: []string{"1100"}, Metrics: []r.Ref{{ID: "qty", Version: "1"}}, Dimensions: []string{"item"}, Filters: []r.Filter{{Field: "item", Operator: "eq", Value: "b"}}, Sort: []r.Sort{}, AsOf: day, Timezone: "Asia/Shanghai", Page: r.PageSpec{Limit: 10}}
	v.want("a reader's result", "POST", "/api/reporting/v1/queries", q, 200, `[["b","2.00"]]`)
	v.as("ada", r.RoleModeler)
	v.want("a second version", "POST", dataSources+"/wms/datasets", save(1, d), 201, `"version":2`)
	v.want("the first version", "GET", dataSources+"/wms/datasets/stock?version=1", nil, 200, `"version":1`)
	v.want("the withdrawal", "POST", release, act("withdraw", 1, 1), 200, `"published_versions":[]`)
	v.as("vera")
	if status, text := v.do("POST", "/api/reporting/v1/queries", q); status != 422 {
		t.Errorf("a query of what was withdrawn: %d %s", status, text)
	}
	v.as("ada", r.RoleModeler)
	v.want("the history", "GET", release, nil, 200, `"action":"publish","version":1`, `"action":"withdraw","version":1`)
	v.want("the deletion", "DELETE", dataSources+"/wms/datasets/stock", nil, 200, `{"id":"stock","state":"deleted"}`)
	v.want("after it", "GET", dataSources+"/wms/datasets/stock", nil, 404, "NOT_FOUND")

	// What was done is recorded with the dataset's id, a publication before it ran; what was only looked at is not.
	v.as("root", r.RoleViewer, r.RoleAdministrator)
	text := v.want("the audit", "GET", "/api/reporting/v1/audit?scope=tenant&limit=200", nil, 200)
	var log []r.AuditEvent
	if e := json.Unmarshal([]byte(text), &log); e != nil {
		t.Fatal(e)
	}
	counts := map[string]int{}
	for _, e := range log {
		if e.ObjectKind == "dataset" {
			counts[e.Action+" "+e.ObjectID+" "+e.Outcome]++
		}
	}
	if got := fmt.Sprint(counts); got != "map[design.change  refused:3 design.change  succeeded:2 design.change stock refused:1 design.change stock succeeded:1 design.release stock refused:1 design.release stock requested:3 design.release stock succeeded:2]" {
		t.Error(got)
	}
}

// Every route is a modeler's, and only of the products the platform reads itself; a file's datasets are shown and not changed; a publication
// needs a source that answers and a definition that fits it, a withdrawal neither.
func TestWhoMayWorkOnDatasetsAndOnWhich(t *testing.T) {
	v := newDatasetHTTP(t)
	d := stockDataset("stock")
	routes := []struct{ method, path string }{{"GET", ""}, {"GET", "/%s/relations"}, {"GET", "/%s/columns?schema=wms&name=stock"}, {"POST", "/%s/checks"}, {"POST", "/%s/previews"}, {"GET", "/%s/datasets"}, {"POST", "/%s/datasets"},
		{"GET", "/%s/datasets/stock"}, {"DELETE", "/%s/datasets/stock"}, {"GET", "/%s/datasets/stock/release"}, {"POST", "/%s/datasets/stock/release"}}
	bodies := map[string]any{"/%s/checks": m{"definition": d}, "/%s/previews": m{"definition": d, "companies": []string{"1000"}, "as_of": "2026-12-24"}, "/%s/datasets": m{"expected_version": 0, "definition": d}, "/%s/datasets/stock/release": m{"action": "publish", "version": 1, "expected_revision": 0}}
	for _, c := range routes {
		var body any
		if c.method == "POST" {
			body = bodies[c.path]
		}
		at := func(product string) string { return dataSources + strings.ReplaceAll(c.path, "%s", product) }
		v.as("ada", r.RoleViewer, r.RoleDesigner, r.RolePublisher, r.RoleIssuer, r.RoleAdministrator)
		v.want("every other role "+c.method+c.path, c.method, at("wms"), body, 403, `{"error":"AUTH_ROLE_DENIED"}`)
		v.as("ada")
		v.want("the default roles "+c.method+c.path, c.method, at("wms"), body, 403, `{"error":"AUTH_ROLE_DENIED"}`)
		if c.path == "" {
			continue
		}
		v.as("ada", r.RoleModeler)
		v.want("another's product "+c.method+c.path, c.method, at("not-hers"), body, 403, "AUTH_SCOPE_DENIED")
		v.want("a product that answers for itself "+c.method+c.path, c.method, at(contractsim.FinanceIntegration), body, 404, "NOT_FOUND")
	}
	v.as("ada", r.RoleModeler)
	v.want("the file's", "GET", dataSources+"/wms-file/datasets", nil, 200, `"kept_in":"file"`, `"datasets":[]`, `"file_datasets":[{"version":"7","definition":{"id":"filed"`)
	v.want("a save beside the file", "POST", dataSources+"/wms-file/datasets", m{"expected_version": 0, "definition": d}, 422, "UNSUPPORTED_COMBINATION")
	v.want("a deletion from the file", "DELETE", dataSources+"/wms-file/datasets/filed", nil, 422)
	v.want("a withdrawal from the file", "POST", dataSources+"/wms-file/datasets/filed/release", m{"action": "withdraw", "version": 7, "expected_revision": 0}, 422)

	gone := stockDataset("gone")
	gone.Columns[0].Source = "sku"
	v.want("a definition ahead of its view is kept", "POST", dataSources+"/wms/datasets", m{"expected_version": 0, "definition": gone}, 201)
	v.want("another", "POST", dataSources+"/wms/datasets", m{"expected_version": 0, "definition": d}, 201)
	v.as("bob", r.RoleModeler)
	publish := m{"action": "publish", "version": 1, "expected_revision": 0}
	v.want("and not published", "POST", dataSources+"/wms/datasets/gone/release", publish, 400, `"problems":[{"path":"columns[0].source","column":"item","code":"COLUMN_MISSING"}]`)
	for what, body := range map[string]any{"no version": m{"action": "publish", "version": 0, "expected_revision": 0}, "no such action": m{"action": "approve", "version": 1, "expected_revision": 0}} {
		v.want(what, "POST", dataSources+"/wms/datasets/stock/release", body, 400)
	}
	v.want("published", "POST", dataSources+"/wms/datasets/stock/release", publish, 200)
	v.back.err = fmt.Errorf("host 10.0.0.7 refused reader: %w", r.ErrUnavailable)
	v.as("ada", r.RoleModeler)
	v.want("relations of a source that is away", "GET", dataSources+"/wms/relations", nil, 503, `{"error":"AUTHORITY_UNAVAILABLE"}`)
	v.want("a check then", "POST", dataSources+"/wms/checks", m{"definition": d}, 503, "!10.0.0.7")
	v.want("a preview then", "POST", dataSources+"/wms/previews", m{"definition": d, "companies": []string{"1000"}, "as_of": time.Now().In(time.FixedZone("", 8*3600)).Format("2006-01-02")}, 503, "!10.0.0.7")
	v.want("a save then", "POST", dataSources+"/wms/datasets", m{"expected_version": 1, "definition": d}, 201)
	v.as("bob", r.RoleModeler)
	v.want("a publication then", "POST", dataSources+"/wms/datasets/stock/release", m{"action": "publish", "version": 2, "expected_revision": 1}, 503)
	v.want("a withdrawal then", "POST", dataSources+"/wms/datasets/stock/release", m{"action": "withdraw", "version": 1, "expected_revision": 1}, 200)
}

func TestTheRolesAndTheAuditOfDatasets(t *testing.T) {
	const p = "/api/reporting/v1/data-sources/{integration}"
	for _, c := range []struct {
		pattern, action string
		mandatory       bool
	}{
		{"GET /api/reporting/v1/data-sources", "", false}, {"GET " + p + "/relations", "", false}, {"GET " + p + "/columns", "", false}, {"POST " + p + "/checks", "", false}, {"POST " + p + "/previews", "", false},
		{"GET " + p + "/datasets", "", false}, {"POST " + p + "/datasets", "design.change", false}, {"GET " + p + "/datasets/{id}", "", false}, {"DELETE " + p + "/datasets/{id}", "design.change", false},
		{"GET " + p + "/datasets/{id}/release", "", false}, {"POST " + p + "/datasets/{id}/release", "design.release", true},
	} {
		method, _, _ := strings.Cut(c.pattern, " ")
		action, kind, mandatory := httpapi.AuditAction(method, c.pattern)
		if got := httpapi.RequiredRole(method, c.pattern); got != r.RoleModeler || action != c.action || (action != "") != (kind == "dataset") || mandatory != c.mandatory {
			t.Errorf("%s: %s %q %q %t", c.pattern, got, action, kind, mandatory)
		}
	}
}
