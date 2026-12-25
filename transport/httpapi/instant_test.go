package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/dashboards"
	"idp.local/reporting/doctemplates"
	"idp.local/reporting/export/xlsx"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/memory"
	"idp.local/reporting/transport/httpapi"
)

// transitService is the service over the shipments in transit (S26-C), with a frozen snapshot of them.
func transitService(t *testing.T) (*r.Service, r.Principal, httpapi.Authenticate, http.Handler, string) {
	t.Helper()
	p := contractsim.DemoPrincipal()
	p.Integrations = []string{contractsim.TransitIntegration}
	a := contractsim.Transit()
	a.Grant(contractsim.DemoOwner(p, contractsim.TransitIntegration), contractsim.TransitGrant())
	s, e := r.NewService(r.Config{Repository: memory.New(time.Now), Connections: []r.Connection{{Tenant: p.Tenant, Integration: contractsim.TransitIntegration, SourceTenant: "tenant_a", Adapter: a}}, CursorKey: []byte(secret), Writer: xlsx.Writer{}})
	if e != nil {
		t.Fatal(e)
	}
	auth, _ := httpapi.DemoBearer(secret, p)
	h, e := httpapi.Handler(s, auth)
	if e != nil {
		t.Fatal(e)
	}
	body, _ := json.Marshal(contractsim.TransitQuery())
	var job r.JobView
	if w := request(h, "POST", "/api/reporting/v1/snapshot-jobs", body, true); w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &job) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	if ran, e := s.RunOne(context.Background()); !ran || e != nil {
		t.Fatal(ran, e)
	}
	if w := request(h, "GET", "/api/reporting/v1/jobs/"+job.ID, nil, true); json.Unmarshal(w.Body.Bytes(), &job) != nil || job.SnapshotID == "" {
		t.Fatal(w.Body.String())
	}
	return s, p, auth, h, job.SnapshotID
}

// What the catalog says of its columns is what a client reads: the type, and whether a metric may be added; a metric that says nothing has
// no such key.
func TestTheCatalogSaysWhatMayBeAdded(t *testing.T) {
	_, _, _, h, _ := transitService(t)
	w := request(h, "GET", "/api/reporting/v1/catalog?integration_id="+contractsim.TransitIntegration, nil, true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, want := range []string{
		`{"id":"shipment.picked_up_at","label":"揽收时间","type":"datetime"}`,
		`{"id":"shipment.pieces","label":"件数","type":"integer","aggregation":"sum"}`,
		`{"id":"shipment.transit_hours","label":"在途小时","type":"decimal","scale":1,"unit":"h","nullable":true,"aggregation":"none"}`,
	} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("the catalog has no %s\n%s", want, w.Body.String())
		}
	}
}

// A pie shows shares of a sum: of a metric its source declares may be added, and of nothing else (400). A bar and a line do not add.
func TestAPieIsOfADeclaredSum(t *testing.T) {
	s, p, auth, fallback, _ := transitService(t)
	store, e := dashboards.Open(filepath.Join(t.TempDir(), "boards"))
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	h, e := httpapi.WithDashboards(fallback, s, auth, store)
	if e != nil {
		t.Fatal(e)
	}
	for _, c := range []struct {
		kind, field string
		code        int
	}{
		{"pie", "shipment.pieces", 201}, {"pie", "shipment.transit_hours", 400},
		{"bar", "shipment.transit_hours", 201}, {"line", "shipment.transit_hours", 201},
		{"bar", "shipment.delivered_at", 403},
	} {
		category := "shipment.no"
		config := dashboards.Document{Schema: "1.0", Kind: "dashboard", Binding: dashboards.Binding{Integration: contractsim.TransitIntegration, Dataset: contractsim.TransitQuery().Dataset}, Widgets: []dashboards.Widget{{Type: c.kind, Category: &category, Field: &c.field}}}
		body, _ := json.Marshal(map[string]any{"id": "", "expected_version": 0, "config": config})
		if w := request(h, "POST", "/api/reporting/v1/dashboards", body, true); w.Code != c.code {
			t.Errorf("a %s of %s: %d %s", c.kind, c.field, w.Code, w.Body.String())
		}
	}
	// A board that was saved before the rule is listed, opened and withdrawn as it was; it is not published again as it stands.
	category, field := "shipment.no", "shipment.transit_hours"
	old, e := store.Save(p.Identity, "", 0, dashboards.Document{Schema: "1.0", Kind: "dashboard", Binding: dashboards.Binding{Integration: contractsim.TransitIntegration, Dataset: contractsim.TransitQuery().Dataset}, Widgets: []dashboards.Widget{{Type: "pie", Category: &category, Field: &field}}})
	if e != nil {
		t.Fatal(e)
	}
	stillThere(t, h, "/api/reporting/v1/dashboards", old.ID, 400, `"error":"INVALID_REQUEST"`)
}

// stillThere holds a document stored before a rule came to what its owner keeps: the listing with it, the document, its release and a
// withdrawal; publishing it is refused.
func stillThere(t *testing.T, h http.Handler, base, id string, code int, says string) {
	t.Helper()
	if w := request(h, "GET", base, nil, true); w.Code != 200 || !strings.Contains(w.Body.String(), id) {
		t.Errorf("the listing: %d %s", w.Code, w.Body.String())
	}
	if w := request(h, "GET", base+"/"+id+"?version=1", nil, true); w.Code != 200 {
		t.Errorf("the document: %d %s", w.Code, w.Body.String())
	}
	if w := request(h, "GET", base+"/"+id+"/release", nil, true); w.Code != 200 {
		t.Errorf("its release: %d %s", w.Code, w.Body.String())
	}
	if w := request(h, "POST", base+"/"+id+"/release", []byte(`{"action":"publish","version":1,"expected_revision":0}`), true); w.Code != code || !strings.Contains(w.Body.String(), says) {
		t.Errorf("publishing it: %d %s", w.Code, w.Body.String())
	}
}

// A template is refused when it is saved for what its binding would refuse: a sum of a metric that is none, with the reason and the place,
// and the form of an instant on a field that is none. A preview prints instants in the dataset's time.
func TestATemplateOfInstantsOverHTTP(t *testing.T) {
	s, p, auth, fallback, snapshot := transitService(t)
	renderer := &bandedRenderer{}
	h, e := httpapi.WithDocumentPreviews(fallback, s, auth, renderer, nil)
	if e != nil {
		t.Fatal(e)
	}
	store, e := doctemplates.Open(filepath.Join(t.TempDir(), "templates"))
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	if h, e = httpapi.WithDocumentTemplates(h, s, auth, store, renderer, nil); e != nil {
		t.Fatal(e)
	}
	text := func(id, source, field, form string, y float64) doctemplates.Item {
		return doctemplates.Item{ID: id, Type: "text", Source: source, Field: field, Instant: form, X: 0, Y: y, Width: 120, Height: 8, FontSize: 10, Align: "left"}
	}
	template := func(sum, form, at string) doctemplates.Document {
		return doctemplates.Document{Schema: "2.0", Kind: "document", Binding: doctemplates.Binding{Integration: contractsim.TransitIntegration, Dataset: contractsim.TransitQuery().Dataset}, Group: &doctemplates.GroupSpec{Fields: []string{"shipment.no"}}, Bands: &doctemplates.Bands{
			PageHeader:     &doctemplates.Band{Height: 20, Elements: []doctemplates.Item{text("e1", "field", at, form, 0)}},
			Detail:         &doctemplates.DetailBand{Elements: []doctemplates.Item{{ID: "e3", Type: "table", X: 0, Width: 190, FontSize: 10, Columns: []doctemplates.ItemColumn{{Field: at, Width: 100, Instant: form}, {Field: "shipment.pieces", Width: 90}}}}},
			DocumentFooter: &doctemplates.Band{Height: 15, Elements: []doctemplates.Item{text("e4", "group_sum", sum, "", 0)}},
		}}
	}
	save := func(d doctemplates.Document) (int, string) {
		body, _ := json.Marshal(map[string]any{"id": "", "expected_version": 0, "config": d})
		w := request(h, "POST", "/api/reporting/v1/document-templates", body, true)
		return w.Code, w.Body.String()
	}
	if code, body := save(template("shipment.pieces", "minute", "shipment.picked_up_at")); code != 201 || !strings.Contains(body, `"datetime":"minute"`) {
		t.Errorf("a template of an instant: %d %s", code, body)
	}
	code, body := save(template("shipment.transit_hours", "minute", "shipment.picked_up_at"))
	var answer bandedAnswer
	if json.Unmarshal([]byte(body), &answer); code != 422 || answer.Error != "UNSUPPORTED_COMBINATION" || answer.Detail == nil || !reflect.DeepEqual(*answer.Detail, doctemplates.Detail{Reason: "NOT_SUMMED", Band: "document_footer", Element: "e4", Column: "shipment.transit_hours"}) {
		t.Errorf("a sum of hours: %d %s", code, body)
	}
	old, e := store.Save(p.Identity, "", 0, template("shipment.transit_hours", "minute", "shipment.picked_up_at"))
	if e != nil {
		t.Fatal(e)
	}
	stillThere(t, h, "/api/reporting/v1/document-templates", old.ID, 422, `"reason":"NOT_SUMMED"`)
	if code, body := save(template("shipment.pieces", "minute", "shipment.no")); code != 422 {
		t.Errorf("a number of a shipment to the minute: %d %s", code, body)
	}
	if code, body := save(template("shipment.pieces", "hour", "shipment.picked_up_at")); code != 400 {
		t.Errorf("an unknown form: %d %s", code, body)
	}
	b, _ := json.Marshal(map[string]any{"config": template("shipment.pieces", "minute", "shipment.picked_up_at"), "snapshot_id": snapshot, "row_index": 0})
	if w := request(h, "POST", "/api/reporting/v1/document-previews", b, true); w.Code != 200 || !bytes.HasPrefix(w.Body.Bytes(), []byte("%PDF-")) {
		t.Fatal(w.Code, w.Body.String())
	}
	if got := fmt.Sprint(renderer.renders[0].values, renderer.renders[0].table.Rows); got != "map[e1:2026-10-24 10:30（Asia/Shanghai） e4:12] [[2026-10-24 10:30 12]]" {
		t.Errorf("the preview prints %s", got)
	}
}
