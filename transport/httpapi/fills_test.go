package httpapi_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/doctemplates"
	"idp.local/reporting/export/xlsx"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/memory"
	"idp.local/reporting/transport/httpapi"
)

// The templates that people fill in and what they filled in (ADR 0041), over the routes.

// fillRenderer records what it was asked to draw.
type fillRenderer struct {
	sampleRenderer
	docs    []doctemplates.BoundDocument
	images  map[string][]byte
	ground  []byte
	preview bool
	fail    error
}

func (f *fillRenderer) FillDocuments(_ context.Context, d doctemplates.Document, docs []doctemplates.BoundDocument, background []byte, images map[string][]byte, preview bool) ([]byte, int, error) {
	f.last, f.docs, f.ground, f.images, f.preview = d, docs, background, images, preview
	f.calls++
	return []byte("%PDF-1.7\nfilled in\n%%EOF"), len(docs), f.fail
}

func (f *fillRenderer) FillPicture(_ context.Context, _ doctemplates.Document, doc doctemplates.BoundDocument, _ []byte, images map[string][]byte, page int) ([]byte, int, int, error) {
	f.docs, f.images, f.preview = []doctemplates.BoundDocument{doc}, images, true
	return []byte("\x89PNG\r\n\x1a\nfilled in"), min(page, 2), 2, f.fail
}

type fillWorld struct {
	t        *testing.T
	h        http.Handler
	repo     *memory.Store
	renderer *fillRenderer
	source   *contractsim.Simulator
	who      r.Principal
	base     r.Principal
	key      string // the Idempotency-Key of the next requests; "" sends none
}

func newFillWorld(t *testing.T) *fillWorld {
	t.Helper()
	p := contractsim.DemoPrincipal()
	source := contractsim.Financial()
	source.Grant(contractsim.DemoOwner(p, contractsim.FinanceIntegration), contractsim.DefaultGrant())
	w := &fillWorld{t: t, repo: memory.New(time.Now), renderer: &fillRenderer{}, source: source, who: p, base: p}
	service, e := r.NewService(r.Config{Repository: w.repo, Connections: []r.Connection{{Tenant: p.Tenant, Integration: contractsim.FinanceIntegration, SourceTenant: "tenant_a", Adapter: source}}, CursorKey: []byte(secret), Writer: xlsx.Writer{}})
	if e != nil {
		t.Fatal(e)
	}
	templates, e := doctemplates.Open(filepath.Join(t.TempDir(), "templates"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { templates.Close() })
	assets, e := doctemplates.OpenAssets(filepath.Join(t.TempDir(), "assets"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { assets.Close() })
	demo, _ := httpapi.DemoBearer(secret, p)
	auth := func(req *http.Request) (r.Principal, error) {
		_, e := demo(req)
		return w.who, e
	}
	h, e := httpapi.Handler(service, auth)
	if e != nil {
		t.Fatal(e)
	}
	compose := func(next http.Handler, e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
		h = next
	}
	compose(httpapi.WithDocumentAssets(h, service, auth, assets))
	compose(httpapi.WithDocumentPreviews(h, service, auth, w.renderer, assets))
	compose(httpapi.WithDocumentTemplates(h, service, auth, templates, w.renderer, assets))
	compose(httpapi.WithFills(h, auth, httpapi.FillParts{Store: w.repo, Templates: templates, Renderer: w.renderer, Assets: assets}))
	w.h = httpapi.WithAudit(h, w.repo)
	return w
}

// as makes the caller another person of the tenant, with the roles given (every role without any).
func (w *fillWorld) as(subject string, roles ...string) *fillWorld {
	w.who = w.base
	if subject != "" {
		w.who.Subject = subject
	}
	if len(roles) > 0 {
		w.who.Roles = roles
	}
	return w
}

func (w *fillWorld) do(method, path string, body any) *httptest.ResponseRecorder {
	w.t.Helper()
	var raw []byte
	switch v := body.(type) {
	case nil:
	case string:
		raw = []byte(v)
	default:
		var e error
		if raw, e = json.Marshal(v); e != nil {
			w.t.Fatal(e)
		}
	}
	q := httptest.NewRequest(method, "/api/reporting/v1"+path, bytes.NewReader(raw))
	q.Header.Set("Content-Type", "application/json")
	q.Header.Set("Authorization", "Bearer "+secret)
	if w.key != "" {
		q.Header.Set("Idempotency-Key", w.key)
	}
	got := httptest.NewRecorder()
	w.h.ServeHTTP(got, q)
	return got
}

// must answers the body of a request that has to succeed with the status.
func (w *fillWorld) must(status int, method, path string, body any, out any) {
	w.t.Helper()
	got := w.do(method, path, body)
	if got.Code != status {
		w.t.Fatalf("%s %s: %d %s, want %d", method, path, got.Code, got.Body, status)
	}
	if out != nil {
		if e := json.Unmarshal(got.Body.Bytes(), out); e != nil {
			w.t.Fatal(e)
		}
	}
}

func (w *fillWorld) refused(what string, status int, code, method, path string, body any) map[string]any {
	w.t.Helper()
	got := w.do(method, path, body)
	var out map[string]any
	if got.Code != status || json.Unmarshal(got.Body.Bytes(), &out) != nil || out["error"] != code {
		w.t.Errorf("%s: %d %s, want %d %s", what, got.Code, got.Body, status, code)
	}
	return out
}

type obj = map[string]any

// offer is a template that people fill in: a customer, lines of a name, a quantity and a price, and their total.
func offer(name string, elements ...any) obj {
	text := func(id, source, field string, y float64) obj {
		return obj{"id": id, "type": "text", "source": source, "text": "", "field": field, "wrap": false, "x": 0, "y": y, "width": 60, "height": 8, "font_size": 10, "align": "left", "bold": false}
	}
	return obj{"schema_version": "2.0", "kind": "document", "name": name, "binding": obj{"integration_id": "~fill", "dataset": obj{"id": "fill", "version": "1"}},
		"fields": []any{
			obj{"id": "customer", "label": "客户", "type": "text", "scope": "document", "required": true, "sample": "示例"},
			obj{"id": "name", "label": "品名", "type": "text", "scope": "row", "required": true, "sample": "纸箱"},
			obj{"id": "qty", "label": "数量", "type": "integer", "scope": "row", "sample": "2"},
			obj{"id": "price", "label": "单价", "type": "decimal", "scale": 2, "scope": "row", "sample": "1.50"},
			obj{"id": "amount", "label": "金额", "type": "decimal", "scale": 2, "scope": "row", "sum": true, "product": []any{"qty", "price"}},
		},
		"bands": obj{
			"document_header": obj{"height": 40, "elements": append([]any{text("e1", "field", "customer", 0)}, elements...)},
			"detail":          obj{"elements": []any{obj{"id": "e2", "type": "table", "x": 0, "width": 160, "font_size": 10, "columns": []any{obj{"field": "name", "width": 100}, obj{"field": "amount", "width": 60}}}}},
			"document_footer": obj{"height": 10, "elements": []any{text("e3", "group_sum", "amount", 0)}},
		}}
}

func pictureElement(id, sha string) obj {
	return obj{"id": "e9", "type": "image", "x": 100, "y": 10, "width": 20, "height": 20, "image": obj{"id": id, "sha256": sha}}
}

type savedTemplateView struct {
	ID      string
	Version int
	Config  doctemplates.Document
}

// save saves a template to a space ("" or "/team") and publishes it there, in the shared one as another person.
func (w *fillWorld) save(space string, config obj, id string, version int) savedTemplateView {
	w.t.Helper()
	var v savedTemplateView
	w.must(201, "POST", space+"/document-templates", obj{"id": id, "expected_version": version, "config": config}, &v)
	return v
}

func (w *fillWorld) publish(space, id string, version, revision int) {
	w.t.Helper()
	was := w.who
	if space != "" {
		w.as("publisher")
	}
	w.must(200, "POST", space+"/document-templates/"+id+"/release", obj{"action": "publish", "version": version, "expected_revision": revision}, nil)
	w.who = was
}

func filledOffer(customer string) obj {
	return obj{"values": obj{"customer": customer}, "rows": []any{obj{"name": "纸箱", "qty": "3", "price": "0.35"}, obj{"name": "托盘", "qty": "2", "price": "12"}}}
}

func TestATemplateIsFilledInFromItsPublicationToItsDocument(t *testing.T) {
	w := newFillWorld(t)
	saved := w.save("/team", offer("报价单"), "", 0)
	var list struct {
		PDF       bool
		Templates []struct {
			Space, ID, Name, Preset string
			Version                 int
			Table                   bool
			Count                   int `json:"field_count"`
		}
	}
	w.as("reader", r.RoleViewer).must(200, "GET", "/fill-templates", nil, &list)
	if len(list.Templates) != 0 || !list.PDF {
		t.Fatalf("what is not published is listed: %+v", list)
	}
	at := "/fill-templates/team/" + saved.ID
	w.refused("one that is not published", 404, "NOT_FOUND", "GET", at, nil)
	w.publish("/team", saved.ID, 1, 0)

	// Whoever is signed in sees it and fills it in: no role but the reader's, no product.
	w.must(200, "GET", "/fill-templates", nil, &list)
	if len(list.Templates) != 1 || list.Templates[0].ID != saved.ID || list.Templates[0].Space != "team" || list.Templates[0].Name != "报价单" || !list.Templates[0].Table || list.Templates[0].Count != 5 || list.Templates[0].Preset != "a4" {
		t.Fatalf("%+v", list)
	}
	var open struct {
		Version int
		Fields  []doctemplates.FillField
		Places  map[string]string
		MaxRows int `json:"max_rows"`
	}
	w.must(200, "GET", at, nil, &open)
	if open.Version != 1 || len(open.Fields) != 5 || open.Fields[0].Label != "客户" || open.Places["e1"] != "customer" || open.Places["e3"] != "amount" || len(open.Places) != 2 || open.MaxRows != doctemplates.MaxFillRows {
		t.Fatalf("%+v", open)
	}

	// A preview of what is unfinished.
	if got := w.do("POST", at+"/previews", obj{"version": 1, "document": obj{"values": obj{}}}); got.Code != 200 || got.Header().Get("Content-Type") != "application/pdf" || !w.renderer.preview {
		t.Fatal(got.Code, got.Body)
	}
	w.refused("a preview of another version", 409, "TEMPLATE_NOT_PUBLISHED", "POST", at+"/previews", obj{"version": 2, "document": obj{"values": obj{}}})
	if got := w.do("POST", at+"/previews", obj{"version": 1, "page": 9, "document": filledOffer("甲方")}); got.Code != 200 || got.Header().Get("Content-Type") != "image/png" || got.Header().Get("X-Page") != "2" || got.Header().Get("X-Pages") != "2" || w.renderer.docs[0].Values["e1"] != "甲方" {
		t.Fatal(got.Code, got.Header(), got.Body)
	}
	w.refused("a page before the first", 400, "INVALID_REQUEST", "POST", at+"/previews", obj{"version": 1, "page": 0, "document": filledOffer("x")})
	w.refused("a preview of nothing", 400, "INVALID_REQUEST", "POST", at+"/previews", obj{"version": 1})

	// Kept, changed, and made into a document.
	type record struct {
		ID, Name  string
		Revision  int
		Template  struct{ Space, ID, Name string }
		Documents []doctemplates.FillDocument
		Count     int `json:"document_count"`
	}
	var one record
	got := w.do("POST", "/fills", obj{"space": "team", "template_id": saved.ID, "version": 1, "name": " 甲方报价 ", "documents": []any{filledOffer("甲方")}})
	if got.Code != 201 || json.Unmarshal(got.Body.Bytes(), &one) != nil || got.Header().Get("Location") != "/api/reporting/v1/fills/"+one.ID {
		t.Fatal(got.Code, got.Body)
	}
	if one.Name != "甲方报价" || one.Revision != 1 || one.Template.Name != "报价单" || one.Count != 1 || one.Documents[0].Rows[1]["price"] != "12" {
		t.Fatalf("%+v", one)
	}
	path := "/fills/" + one.ID
	w.must(200, "PUT", path, obj{"expected_revision": 1, "version": 1, "name": "甲方报价", "documents": []any{filledOffer("甲方"), filledOffer("乙方")}}, &one)
	if one.Revision != 2 || one.Count != 2 {
		t.Fatalf("%+v", one)
	}
	w.refused("a change of what was changed", 409, "IDEMPOTENCY_CONFLICT", "PUT", path, obj{"expected_revision": 1, "version": 1, "name": "x", "documents": []any{filledOffer("x")}})
	w.refused("a document of an older revision", 409, "IDEMPOTENCY_CONFLICT", "POST", path+"/outputs", obj{"revision": 1})
	got = w.do("POST", path+"/outputs", obj{"revision": 2})
	if got.Code != 200 || got.Header().Get("Content-Type") != "application/pdf" || got.Header().Get("X-Pages") != "2" || !strings.Contains(got.Header().Get("Content-Disposition"), "filled-in.pdf") || got.Header().Get("X-Content-SHA256") == "" || w.renderer.preview {
		t.Fatal(got.Code, got.Header(), got.Body)
	}
	docs := w.renderer.docs
	if len(docs) != 2 || docs[1].Values["e1"] != "乙方" || docs[1].Values["e3"] != "25.05" || !slices.Equal(docs[0].Table.Rows[0], []string{"纸箱", "1.05"}) {
		t.Fatalf("%+v", docs)
	}
	var mine struct {
		Fills []record
		Limit int
	}
	w.must(200, "GET", "/fills", nil, &mine)
	if len(mine.Fills) != 1 || mine.Fills[0].ID != one.ID || mine.Fills[0].Documents != nil || mine.Fills[0].Count != 2 || mine.Limit != 500 {
		t.Fatalf("%+v", mine)
	}

	// Nobody else has it, whatever roles they have.
	w.as("")
	for _, c := range [][3]any{{"GET", path, nil}, {"DELETE", path, nil}, {"POST", path + "/outputs", obj{"revision": 2}}, {"PUT", path, obj{"expected_revision": 2, "version": 1, "name": "x", "documents": []any{filledOffer("x")}}}} {
		w.refused("another's record", 404, "NOT_FOUND", c[0].(string), c[1].(string), c[2])
	}
	w.must(200, "GET", "/fills", nil, &mine)
	if len(mine.Fills) != 0 {
		t.Error("an administrator is listed another's records")
	}

	// The audit has the document that was made, and nothing of what was typed.
	events, e := w.repo.Events(t.Context(), r.Identity{Tenant: w.base.Tenant, Issuer: w.base.Issuer, Subject: "reader"}, false, 50, "")
	if e != nil {
		t.Fatal(e)
	}
	made := []string{}
	for _, v := range events {
		if v.Action == r.AuditFillOutput {
			made = append(made, v.ObjectKind+" "+v.ObjectID+" "+v.Outcome)
		}
	}
	if !slices.Equal(made, []string{"fill " + one.ID + " succeeded", "fill " + one.ID + " refused"}) {
		t.Errorf("%q", made)
	}
	if b, _ := json.Marshal(events); bytes.Contains(b, []byte("甲方")) || bytes.Contains(b, []byte("乙方")) {
		t.Error("the audit has what was typed")
	}
	w.as("reader", r.RoleViewer).must(200, "DELETE", path, nil, nil)
	w.refused("a deleted record", 404, "NOT_FOUND", "GET", path, nil)
}

func TestWhatIsWrongIsToldByItsPlace(t *testing.T) {
	w := newFillWorld(t)
	saved := w.save("", offer("报价单"), "", 0)
	w.publish("", saved.ID, 1, 0)
	const secret = "VALUE-Zq7"
	var one struct{ ID string }
	w.must(201, "POST", "/fills", obj{"space": "own", "template_id": saved.ID, "version": 1, "name": "x", "documents": []any{filledOffer("甲方"),
		obj{"values": obj{}, "rows": []any{obj{"name": "x", "qty": secret, "price": "1.005"}}}, obj{"values": obj{"customer": "x"}}}}, &one)
	got := w.refused("three documents, two of them wrong", 422, "UNSUPPORTED_COMBINATION", "POST", "/fills/"+one.ID+"/outputs", obj{"revision": 1})
	b, _ := json.Marshal(got["fill_problems"])
	if want := `[{"document":1,"field":"customer","reason":"MISSING"},{"document":1,"field":"qty","reason":"NOT_A_NUMBER","row":0},{"document":1,"field":"price","reason":"TOO_MANY_DECIMALS","row":0},{"document":2,"reason":"NO_ROWS"}]`; string(b) != want {
		t.Errorf("%s", b)
	}
	if b, _ = json.Marshal(got); bytes.Contains(b, []byte(secret)) {
		t.Error("the answer has the value")
	}
	if w.renderer.calls != 0 {
		t.Error("it was laid out")
	}
	// What only the layout can say names the document, too.
	w.renderer.fail = &doctemplates.InDocument{Document: 1, Err: doctemplates.Refuse(r.ErrUnsupported, doctemplates.Detail{Reason: "TEXT_OVERFLOW", Element: "e1"})}
	w.must(200, "PUT", "/fills/"+one.ID, obj{"expected_revision": 1, "version": 1, "name": "x", "documents": []any{filledOffer("a"), filledOffer("b")}}, nil)
	got = w.refused("a document that does not fit", 422, "UNSUPPORTED_COMBINATION", "POST", "/fills/"+one.ID+"/outputs", obj{"revision": 2})
	if detail, _ := got["detail"].(obj); got["document"] != 1.0 || detail["element"] != "e1" {
		t.Errorf("%v", got)
	}
}

func TestARecordFollowsTheTemplateItWasSavedFor(t *testing.T) {
	w := newFillWorld(t)
	saved := w.save("", offer("报价单"), "", 0)
	w.publish("", saved.ID, 1, 0)
	body := func(version int) obj {
		return obj{"space": "own", "template_id": saved.ID, "version": version, "name": "x", "documents": []any{filledOffer("甲方")}}
	}
	var one struct {
		ID       string
		Template struct {
			Name    string
			Version int
		}
	}
	w.must(201, "POST", "/fills", body(1), &one)
	w.save("", offer("报价单（新）"), saved.ID, 1)
	w.must(200, "POST", "/fills/"+one.ID+"/outputs", obj{"revision": 1}, nil) // it is published as it was
	w.publish("", saved.ID, 2, 1)
	w.refused("a document of a version that is not published any more", 409, "TEMPLATE_NOT_PUBLISHED", "POST", "/fills/"+one.ID+"/outputs", obj{"revision": 1})
	var open struct {
		Published int `json:"published_version"`
		Fields    []doctemplates.FillField
		Documents []doctemplates.FillDocument
	}
	w.must(200, "GET", "/fills/"+one.ID, nil, &open)
	if open.Published != 2 || len(open.Fields) != 5 || open.Documents[0].Values["customer"] != "甲方" {
		t.Errorf("%+v", open)
	}
	w.refused("a record of a version that is not published any more", 409, "TEMPLATE_NOT_PUBLISHED", "POST", "/fills", body(1))
	w.must(200, "PUT", "/fills/"+one.ID, obj{"expected_revision": 1, "version": 2, "name": "x", "documents": []any{filledOffer("甲方")}}, &one)
	if one.Template.Version != 2 || one.Template.Name != "报价单（新）" {
		t.Errorf("%+v", one)
	}
	w.must(200, "POST", "/fills/"+one.ID+"/outputs", obj{"revision": 2}, nil)
	// A template that is withdrawn: what was filled in is still there, to be read and deleted.
	w.must(200, "POST", "/document-templates/"+saved.ID+"/release", obj{"action": "withdraw", "version": 0, "expected_revision": 2}, nil)
	var read struct {
		Published int `json:"published_version"`
		Table     bool
		Fields    []doctemplates.FillField
	}
	w.must(200, "GET", "/fills/"+one.ID, nil, &read)
	if read.Published != 0 || !read.Table || len(read.Fields) != 5 {
		t.Errorf("a record of a withdrawn template is read without its names: %+v", read)
	}
	w.refused("a document of a withdrawn template", 409, "TEMPLATE_NOT_PUBLISHED", "POST", "/fills/"+one.ID+"/outputs", obj{"revision": 2})
	w.must(200, "DELETE", "/fills/"+one.ID, nil, nil)
	// One's own template is nobody else's to fill in.
	w.must(200, "POST", "/document-templates/"+saved.ID+"/release", obj{"action": "publish", "version": 2, "expected_revision": 3}, nil)
	w.as("reader").refused("another's own template", 404, "NOT_FOUND", "GET", "/fill-templates/own/"+saved.ID, nil)
	w.refused("a space nobody knows", 404, "NOT_FOUND", "GET", "/fill-templates/all/"+saved.ID, nil)
	w.refused("a record of another's own template", 404, "NOT_FOUND", "POST", "/fills", body(2))
}

func TestATemplateOfADatasetIsNotFilledInAndOneThatIsHasNoProduct(t *testing.T) {
	w := newFillWorld(t)
	var dataset savedTemplateView
	w.must(201, "POST", "/document-templates", obj{"id": "", "expected_version": 0, "config": savedTemplate("customer.id")}, &dataset)
	w.publish("", dataset.ID, 1, 0)
	w.refused("a template of a dataset", 404, "NOT_FOUND", "GET", "/fill-templates/own/"+dataset.ID, nil)
	saved := w.save("", offer("报价单"), "", 0)
	w.publish("", saved.ID, 1, 0)
	for _, path := range []string{"/issues", "/issue-plans"} {
		body := obj{"template_id": saved.ID, "version": 1, "snapshot_id": strings.Repeat("a", 32), "row_index": 0}
		if path == "/issue-plans" {
			body = obj{"template_id": saved.ID, "version": 1, "snapshot_id": strings.Repeat("a", 32), "select": obj{"all": true}}
		}
		raw, _ := json.Marshal(body)
		if got := requestWithKey(w.h, "POST", "/api/reporting/v1"+path, raw, "key-1"); got.Code != 422 || !strings.Contains(got.Body.String(), "UNSUPPORTED_COMBINATION") {
			t.Errorf("%s: %d %s", path, got.Code, got.Body)
		}
	}
	// A preview of an unsaved one: with the samples, with what is typed, and never of a snapshot.
	config := offer("报价单")
	w.must(200, "POST", "/document-previews", obj{"config": config}, nil)
	if d := w.renderer.docs; len(d) != 1 || d[0].Values["e1"] != "示例" || d[0].Values["e3"] != "6.00" || !w.renderer.preview {
		t.Errorf("%+v", d)
	}
	w.must(200, "POST", "/document-previews", obj{"config": config, "space": "team", "fill": filledOffer("丙方")}, nil)
	if d := w.renderer.docs; d[0].Values["e1"] != "丙方" {
		t.Errorf("%+v", d)
	}
	w.refused("with a snapshot", 400, "INVALID_REQUEST", "POST", "/document-previews", obj{"config": config, "snapshot_id": strings.Repeat("a", 32), "row_index": 0})
	w.refused("in a space nobody knows", 400, "INVALID_REQUEST", "POST", "/document-previews", obj{"config": config, "space": "x"})
	w.refused("a dataset's with values", 400, "INVALID_REQUEST", "POST", "/document-previews", obj{"config": savedTemplate("customer.id"), "snapshot_id": strings.Repeat("a", 32), "row_index": 0, "fill": filledOffer("x")})
	if got := w.do("POST", "/document-templates/"+saved.ID+"/previews", obj{"version": 1, "snapshot_id": strings.Repeat("a", 32), "row_index": 0}); got.Code == 200 {
		t.Error("a snapshot was printed on it")
	}
	bad := offer("x")
	bad["fields"] = bad["fields"].([]any)[1:]
	w.refused("one that shows what it does not ask for", 400, "INVALID_REQUEST", "POST", "/document-templates", obj{"id": "", "expected_version": 0, "config": bad})
	var list []struct {
		ID     string
		Filled bool `json:"filled_in"`
	}
	w.must(200, "GET", "/document-templates", nil, &list)
	for _, v := range list {
		if v.Filled != (v.ID == saved.ID) {
			t.Errorf("%+v", list)
		}
	}
	if len(list) != 2 {
		t.Errorf("%+v", list)
	}
}

func TestPicturesGoWhereTheTemplateGoes(t *testing.T) {
	w := newFillWorld(t)
	binding := obj{"integration_id": "~fill", "dataset": obj{"id": "fill", "version": "1"}}
	upload := func(size int) (v struct{ ID, SHA256 string }) {
		t.Helper()
		w.must(201, "POST", "/document-images", obj{"binding": binding, "image": base64.StdEncoding.EncodeToString(pngBytes(t, size, size))}, &v)
		return v
	}
	mine := upload(40)
	config := offer("带标志的", pictureElement(mine.ID, mine.SHA256))
	config["schema_version"] = "2.1"
	own := w.save("", config, "", 0)
	if ref := imageOf(own.Config); ref.ID != mine.ID {
		t.Errorf("one's own picture was replaced: %+v", ref)
	}
	shared := w.save("/team", config, "", 0)
	ref := imageOf(shared.Config)
	if ref.ID == mine.ID || ref.SHA256 != mine.SHA256 {
		t.Fatalf("the shared template names %+v", ref)
	}
	if again := imageOf(w.save("/team", config, "", 0).Config); again != ref {
		t.Errorf("one picture is kept twice: %+v and %+v", again, ref)
	}
	w.publish("/team", shared.ID, 1, 0)
	// A colleague who has no picture fills it in and sees it; and takes a copy of the template with it.
	w.as("reader", r.RoleViewer)
	w.must(200, "POST", "/fill-templates/team/"+shared.ID+"/previews", obj{"version": 1, "document": filledOffer("x")}, nil)
	if len(w.renderer.images["e9"]) == 0 {
		t.Fatal("the picture is not drawn")
	}
	var listed []doctemplates.ImageSummary
	w.must(200, "GET", "/document-images", nil, &listed)
	if len(listed) != 0 {
		t.Errorf("another's pictures are listed as one's own: %+v", listed)
	}
	content := "/document-images/" + ref.ID + "/content"
	if got := w.do("GET", content+"?space=team", nil); got.Code != 200 || got.Header().Get("X-Content-SHA256") != ref.SHA256 || got.Header().Get("Content-Type") != "image/png" {
		t.Error("the shared picture on the canvas", got.Code, got.Body)
	}
	w.refused("the shared picture as one's own", 404, "NOT_FOUND", "GET", content, nil)
	w.refused("another's own picture as shared", 404, "NOT_FOUND", "GET", "/document-images/"+mine.ID+"/content?space=team", nil)
	w.refused("a space nobody knows", 400, "INVALID_REQUEST", "GET", content+"?space=x", nil)
	w.as("designer")
	b, _ := json.Marshal(shared.Config)
	var taken obj
	_ = json.Unmarshal(b, &taken)
	copied := imageOf(w.save("", taken, "", 0).Config)
	if copied.ID == ref.ID || copied.SHA256 != ref.SHA256 {
		t.Errorf("the copy names %+v", copied)
	}
	// A picture that is another person's own and was never shared is not found.
	other := offer("x", pictureElement(mine.ID, mine.SHA256))
	other["schema_version"] = "2.1"
	w.refused("another's own picture", 404, "NOT_FOUND", "POST", "/document-templates", obj{"id": "", "expected_version": 0, "config": other})
	w.refused("another's own picture, shared", 404, "NOT_FOUND", "POST", "/team/document-templates", obj{"id": "", "expected_version": 0, "config": other})
}

func imageOf(d doctemplates.Document) doctemplates.ImageRef {
	for _, bi := range d.Items() {
		if bi.Item.Image != nil {
			return *bi.Item.Image
		}
	}
	return doctemplates.ImageRef{}
}

func TestASampleIsTakenWithoutADatasetAndATemplateIsBoundToOneLater(t *testing.T) {
	w := newFillWorld(t)
	var v savedTemplateView
	w.must(201, "POST", "/document-templates/samples/commercial/copy", obj{"name": "我的商业发票", "filled_in": true}, &v)
	if !v.Config.FilledIn() || v.Config.Name != "我的商业发票" || len(v.Config.Fields) == 0 {
		t.Fatalf("%+v", v.Config)
	}
	for what, body := range map[string]obj{
		"both":                  {"filled_in": true, "mapping": obj{}},
		"neither":               {"name": "x"},
		"the reserved dataset":  {"dataset": obj{"integration_id": "~fill", "id": "fill", "version": "1"}, "mapping": obj{}},
		"a dataset and no word": {"dataset": obj{"integration_id": contractsim.FinanceIntegration, "id": "receivables.aging", "version": "1.0.0"}},
	} {
		if got := w.do("POST", "/document-templates/samples/commercial/copy", body); got.Code != 400 && got.Code != 422 {
			t.Errorf("%s: %d %s", what, got.Code, got.Body)
		}
	}
	// In the team's space it is the team's from the start.
	w.must(201, "POST", "/document-templates/samples/commercial/copy", obj{"name": "公司的发票", "filled_in": true, "space": "team"}, &v)
	w.must(200, "GET", "/team/document-templates/"+v.ID+"?version=1", nil, nil)
	w.refused("the team's among one's own", 404, "NOT_FOUND", "GET", "/document-templates/"+v.ID+"?version=1", nil)
	w.refused("a space there is not", 400, "INVALID_REQUEST", "POST", "/document-templates/samples/commercial/copy", obj{"name": "x", "filled_in": true, "space": "other"})
	saved := w.save("/team", offer("报价单"), "", 0)
	finance := obj{"integration_id": contractsim.FinanceIntegration, "dataset": obj{"id": "receivables.aging", "version": "1.0.0"}}
	mapping := obj{"customer": obj{"column": "customer.id"}, "name": obj{"column": "customer.id"}, "amount": obj{"column": "ar.open_balance"}, "qty": obj{"literal": ""}, "price": obj{"literal": ""}}
	path := "/team/document-templates/" + saved.ID + "/copy"
	got := w.do("POST", path, obj{"version": 1, "binding": finance, "name": "应收", "mapping": mapping})
	if got.Code != 201 || json.Unmarshal(got.Body.Bytes(), &v) != nil {
		t.Fatal(got.Code, got.Body)
	}
	if v.Config.FilledIn() || v.Config.Fields != nil || v.Config.Name != "应收" || v.Config.Items()[0].Item.Field != "customer.id" || len(v.Config.Items()) != 3 {
		t.Errorf("%+v", v.Config)
	}
	w.must(200, "GET", fmt.Sprintf("/document-templates/%s?version=1", v.ID), nil, nil)
	w.refused("one of a dataset already", 422, "UNSUPPORTED_COMBINATION", "POST", "/document-templates/"+v.ID+"/copy", obj{"version": 1, "binding": finance, "mapping": mapping})
	w.refused("to nothing", 400, "INVALID_REQUEST", "POST", path, obj{"version": 1, "mapping": mapping})
	mapping["customer"] = obj{"column": "nothing"}
	w.refused("to a column that is not there", 403, "AUTH_SCOPE_DENIED", "POST", path, obj{"version": 1, "binding": finance, "mapping": mapping})
	w.as("nobody", r.RoleDesigner).refused("to a dataset the caller may not read", 403, "AUTH_SCOPE_DENIED", "POST", path, obj{"version": 1, "binding": finance, "mapping": mapping})
	w.as("reader", r.RoleViewer).refused("by a reader", 403, "AUTH_ROLE_DENIED", "POST", path, obj{"version": 1, "binding": finance, "mapping": mapping})
}

func TestTheRolesOfTheFills(t *testing.T) {
	for c, want := range map[string]string{
		"GET /api/reporting/v1/fill-templates": r.RoleViewer, "POST /api/reporting/v1/fill-templates/{space}/{id}/previews": r.RoleViewer, "POST /api/reporting/v1/fills": r.RoleViewer,
		"PUT /api/reporting/v1/fills/{id}": r.RoleViewer, "DELETE /api/reporting/v1/fills/{id}": r.RoleViewer, "POST /api/reporting/v1/fills/{id}/outputs": r.RoleViewer,
		"GET /api/reporting/v1/team/document-images": r.RoleViewer, "DELETE /api/reporting/v1/team/document-images/{id}": r.RolePublisher, "DELETE /api/reporting/v1/team/document-backgrounds/{id}": r.RolePublisher,
		"POST /api/reporting/v1/team/document-templates/{id}/copy": r.RoleDesigner, "POST /api/reporting/v1/document-templates/{id}/copy": r.RoleDesigner,
	} {
		method, _, _ := strings.Cut(c, " ")
		if got := httpapi.RequiredRole(method, c); got != want {
			t.Errorf("%s: %s, want %s", c, got, want)
		}
		action, kind, mandatory := httpapi.AuditAction(method, c)
		if output := strings.HasSuffix(c, "/outputs"); output != (action == r.AuditFillOutput) || output && (kind != "fill" || mandatory) || strings.Contains(c, "/v1/fill") && !output && action != "" {
			t.Errorf("%s is recorded as %q of %q", c, action, kind)
		}
	}
	if _, e := httpapi.WithFills(nil, nil, httpapi.FillParts{}); !errors.Is(e, r.ErrInvalid) {
		t.Error(e)
	}
}

// A picture that the company shares goes when no template needs it, by a publisher's hand.
func TestASharedPictureIsDeletedOnceNoTemplateNeedsIt(t *testing.T) {
	w := newFillWorld(t)
	binding := obj{"integration_id": "~fill", "dataset": obj{"id": "fill", "version": "1"}}
	picture := func(size int) (v struct{ ID, SHA256 string }) {
		t.Helper()
		w.must(201, "POST", "/document-images", obj{"binding": binding, "image": base64.StdEncoding.EncodeToString(pngBytes(t, size, size))}, &v)
		return v
	}
	with := func(name string, v struct{ ID, SHA256 string }) obj {
		config := offer(name, pictureElement(v.ID, v.SHA256))
		config["schema_version"] = "2.1"
		return config
	}
	type use struct {
		ID, Name          string
		Versions          []int
		Published, Latest bool
	}
	type shared struct {
		ID, SHA256, Format   string
		Width, Height, Bytes int
		UsedBy               []use `json:"used_by"`
		InUse                bool  `json:"in_use"`
	}
	list := func() (v struct {
		Images []shared
		Limit  int
	}) {
		t.Helper()
		w.must(200, "GET", "/team/document-images", nil, &v)
		return v
	}
	old, now := picture(40), picture(41)
	if got := list(); len(got.Images) != 0 || got.Limit != doctemplates.MaxTeamImages {
		t.Fatalf("one's own pictures are listed as the company's: %+v", got)
	}
	saved := w.save("/team", with("送货单", old), "", 0)
	first := imageOf(saved.Config)
	path := "/team/document-images/" + first.ID
	w.as("reader", r.RoleViewer)
	got := list()
	if len(got.Images) != 1 || got.Images[0].ID != first.ID || got.Images[0].Bytes == 0 || got.Images[0].Width != 40 || got.Images[0].Format != "png" || !got.Images[0].InUse || !slices.EqualFunc(got.Images[0].UsedBy, []use{{saved.ID, "送货单", []int{1}, false, true}}, func(a, b use) bool {
		return a.ID == b.ID && a.Name == b.Name && slices.Equal(a.Versions, b.Versions) && a.Published == b.Published && a.Latest == b.Latest
	}) {
		t.Fatalf("%+v", got)
	}
	w.refused("a reader's deletion", 403, "AUTH_ROLE_DENIED", "DELETE", path, nil)
	w.as("designer", r.RoleViewer, r.RoleDesigner).refused("a designer's deletion", 403, "AUTH_ROLE_DENIED", "DELETE", path, nil)
	w.as("publisher", r.RoleViewer, r.RolePublisher)
	w.refused("what the latest version shows", 409, "IDEMPOTENCY_CONFLICT", "DELETE", path, nil)
	w.as("")
	w.publish("/team", saved.ID, 1, 0)
	w.save("/team", with("送货单（新）", now), saved.ID, 1)
	if got = list(); len(got.Images) != 2 || got.Images[0].UsedBy[0].Name != "送货单（新）" || !got.Images[0].UsedBy[0].Published || got.Images[0].UsedBy[0].Latest || !got.Images[0].InUse {
		t.Fatalf("%+v", got)
	}
	w.as("publisher", r.RoleViewer, r.RolePublisher)
	w.refused("what the published version shows", 409, "IDEMPOTENCY_CONFLICT", "DELETE", path, nil)
	w.as("")
	w.publish("/team", saved.ID, 2, 1)
	if got = list(); got.Images[0].InUse || got.Images[0].UsedBy[0].Published || !slices.Equal(got.Images[0].UsedBy[0].Versions, []int{1}) {
		t.Fatalf("an older version alone keeps it: %+v", got)
	}
	w.as("publisher", r.RoleViewer, r.RolePublisher)
	w.refused("a deletion with a body", 400, "INVALID_REQUEST", "DELETE", path, obj{})
	w.refused("one's own picture as the company's", 404, "NOT_FOUND", "DELETE", "/team/document-images/"+old.ID, nil)
	w.refused("an id of another form", 400, "INVALID_REQUEST", "DELETE", "/team/document-images/x", nil)
	var gone struct{ ID, State string }
	w.must(200, "DELETE", path, nil, &gone)
	if gone.ID != first.ID || gone.State != "deleted" {
		t.Errorf("%+v", gone)
	}
	w.refused("a second deletion", 404, "NOT_FOUND", "DELETE", path, nil)
	if got = list(); len(got.Images) != 1 || got.Images[0].SHA256 != now.SHA256 {
		t.Fatalf("%+v", got)
	}
	// What is published goes on; the older version is not opened or published any more; the designer has the picture still, and shares it again.
	w.must(200, "POST", "/fill-templates/team/"+saved.ID+"/previews", obj{"version": 2, "document": filledOffer("x")}, nil)
	w.refused("the older version", 404, "NOT_FOUND", "GET", "/team/document-templates/"+saved.ID+"?version=1", nil)
	w.refused("its publication", 404, "NOT_FOUND", "POST", "/team/document-templates/"+saved.ID+"/release", obj{"action": "publish", "version": 1, "expected_revision": 2})
	w.as("")
	if again := imageOf(w.save("/team", with("另一张", old), "", 0).Config); again.ID == first.ID || again.SHA256 != first.SHA256 {
		t.Errorf("%+v", again)
	}

	// The audit has who deleted what.
	events, e := w.repo.Events(t.Context(), r.Identity{Tenant: w.base.Tenant, Issuer: w.base.Issuer, Subject: "publisher"}, false, 50, "")
	if e != nil {
		t.Fatal(e)
	}
	deleted := 0
	for _, v := range events {
		if v.Action == "design.change" && v.ObjectKind == "image" && v.ObjectID == first.ID && v.Outcome == "succeeded" {
			deleted++
		}
	}
	if deleted != 1 {
		t.Errorf("the deletion is recorded %d times: %+v", deleted, events)
	}
}

func TestASharedBackgroundIsShownAndDeleted(t *testing.T) {
	w := newFillWorld(t)
	binding := obj{"integration_id": "~fill", "dataset": obj{"id": "fill", "version": "1"}}
	var ref struct{ ID, SHA256 string }
	w.must(201, "POST", "/document-backgrounds", obj{"binding": binding, "png": base64.StdEncoding.EncodeToString(pngBytes(t, 420, 594))}, &ref)
	config := offer("套打")
	config["schema_version"] = "2.1"
	config["page"] = obj{"print": obj{"offset_x": 0, "offset_y": 0, "variables_only": false, "background": obj{"id": ref.ID, "sha256": ref.SHA256}}}
	saved := w.save("/team", config, "", 0)
	at := saved.Config.BackgroundRefOf()
	if at == nil || at.ID == ref.ID {
		t.Fatalf("%+v", at)
	}
	var list struct {
		Backgrounds []struct {
			ID, Format string
			InUse      bool `json:"in_use"`
		}
		Limit int
	}
	w.must(200, "GET", "/team/document-backgrounds", nil, &list)
	if len(list.Backgrounds) != 1 || list.Backgrounds[0].ID != at.ID || list.Backgrounds[0].Format != "png" || !list.Backgrounds[0].InUse || list.Limit != doctemplates.MaxTeamBackgrounds {
		t.Fatalf("%+v", list)
	}
	content := "/document-backgrounds/" + at.ID + "/content"
	if got := w.do("GET", content+"?space=team", nil); got.Code != 200 || got.Header().Get("X-Content-SHA256") != at.SHA256 || got.Header().Get("Content-Type") != "image/png" {
		t.Error(got.Code, got.Body)
	}
	w.refused("the shared background as one's own", 404, "NOT_FOUND", "GET", content, nil)
	w.refused("one that is needed", 409, "IDEMPOTENCY_CONFLICT", "DELETE", "/team/document-backgrounds/"+at.ID, nil)
	w.save("/team", offer("不再套打"), saved.ID, 1)
	w.must(200, "DELETE", "/team/document-backgrounds/"+at.ID, nil, nil)
	w.must(200, "GET", "/team/document-backgrounds", nil, &list)
	if len(list.Backgrounds) != 0 {
		t.Errorf("%+v", list)
	}
}

// A record whose answer was lost is sent again with its key and is there once.
func TestARecordIsSavedOnce(t *testing.T) {
	w := newFillWorld(t)
	saved := w.save("", offer("报价单"), "", 0)
	w.publish("", saved.ID, 1, 0)
	body := func(name, customer string) obj {
		return obj{"space": "own", "template_id": saved.ID, "version": 1, "name": name, "documents": []any{filledOffer(customer)}}
	}
	type record struct {
		ID       string
		Revision int
	}
	var one, again record
	w.key = "0123456789abcdef"
	w.must(201, "POST", "/fills", body(" 甲方 ", "甲方"), &one)
	got := w.do("POST", "/fills", body("甲方", "甲方"))
	if got.Code != 201 || json.Unmarshal(got.Body.Bytes(), &again) != nil || again != one || got.Header().Get("Location") != "/api/reporting/v1/fills/"+one.ID {
		t.Fatalf("%d %s, want %+v", got.Code, got.Body, one)
	}
	out := w.refused("the key with something else", 409, "IDEMPOTENCY_CONFLICT", "POST", "/fills", body("甲方", "乙方"))
	if b, _ := json.Marshal(out); bytes.Contains(b, []byte("甲方")) || bytes.Contains(b, []byte(one.ID)) {
		t.Errorf("the refusal tells %s", b)
	}
	// The template goes on or away: what was kept is answered all the same.
	w.save("", offer("报价单（新）"), saved.ID, 1)
	w.publish("", saved.ID, 2, 1)
	if w.must(201, "POST", "/fills", body("甲方", "甲方"), &again); again != one {
		t.Errorf("%+v, want %+v", again, one)
	}
	w.refused("another record of the old version", 409, "IDEMPOTENCY_CONFLICT", "POST", "/fills", body("乙方", "乙方"))
	w.key = "another"
	w.refused("a new record of the old version", 409, "TEMPLATE_NOT_PUBLISHED", "POST", "/fills", body("乙方", "乙方"))
	// The same key of another person names another record, and without one every request makes its own.
	next := body("甲方", "甲方")
	next["version"] = 2
	w.key = ""
	ids := map[string]bool{one.ID: true}
	for range 2 {
		w.must(201, "POST", "/fills", next, &again)
		ids[again.ID] = true
	}
	if len(ids) != 3 {
		t.Errorf("%v", ids)
	}
	w.key = "0123456789abcdef"
	w.must(200, "DELETE", "/fills/"+one.ID, nil, nil)
	w.refused("a record that was deleted meanwhile", 409, "IDEMPOTENCY_CONFLICT", "POST", "/fills", next)
	for _, key := range []string{" x", strings.Repeat("k", 129)} {
		w.key = key
		w.refused("the key "+key[:2], 400, "INVALID_REQUEST", "POST", "/fills", next)
	}
}
