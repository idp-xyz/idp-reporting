package httpapi_test

// The prints of a report's run (S32-A, docs/S32A_SCOPE.md, ADR 0034): what the published report allows, planned and printed, by whoever may
// open the report.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/doctemplates"
	"idp.local/reporting/issuance"
	"idp.local/reporting/layouts"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/reports"
	"idp.local/reporting/storage/memory"
	"idp.local/reporting/transport/httpapi"
)

const printSize = 1000

// printRenderer stands in for the PDF writer: a document takes a page for every two rows and a hundred bytes for each row, and is refused
// when its customer is the one named.
type printRenderer struct {
	stampingRenderer
	refused string
	fails   error    // what every document is answered with
	measure func()   // what happens while a document is laid out
	printed []string // what each document of the last print was made of
	stamp   string
}

func (p *printRenderer) MeasureDocument(_ context.Context, _ doctemplates.Document, doc doctemplates.BoundDocument, _ []byte, _ map[string][]byte) (int, int, error) {
	if p.measure != nil {
		p.measure()
	}
	if p.fails != nil {
		return 0, 0, p.fails
	}
	if p.refused != "" && doc.Values["e1"] == p.refused {
		return 0, 0, doctemplates.Refuse(r.ErrUnsupported, doctemplates.Detail{Reason: doctemplates.ReasonDoesNotFit, Band: "page_header", Element: "e1"})
	}
	rows := 1 // a form has no table
	if doc.Table != nil {
		rows = len(doc.Table.Rows)
	}
	return (rows + 1) / 2, 100 * rows, nil
}

func (p *printRenderer) PrintDocuments(ctx context.Context, d doctemplates.Document, docs []doctemplates.BoundDocument, background []byte, images map[string][]byte, stamp string, _ time.Time) ([]byte, int, error) {
	p.printed, p.stamp = nil, stamp
	pages := 0
	for _, doc := range docs {
		n, _, e := p.MeasureDocument(ctx, d, doc, background, images)
		if e != nil {
			return nil, 0, e
		}
		pages += n
		p.printed = append(p.printed, fmt.Sprintf("%s: %d rows, %s", doc.Values["e1"], len(doc.Table.Rows), doc.Values["e3"]))
	}
	return []byte("%PDF-1.7 " + stamp), pages, nil
}

// deafPrinter is a printer for a service that is never asked to print.
type deafPrinter struct{}

func (deafPrinter) Print(context.Context, r.PrintRequest) (r.IssueResult, error) {
	return r.IssueResult{}, r.ErrUnsupported
}

type printEnv struct {
	*reportHTTP
	renderer *printRenderer
	template string // its id in the shared space, version 1 saved by anna
	report   string
	snapshot string
}

// newPrintEnv has a shared report with a table and a document of the customer's statement (issue_group_test.go: invoice), published by boris,
// and vera's run of it over groupLines: customer_a has rows 0, 2 and 4, customer_b row 1 and customer_c row 3.
func newPrintEnv(t *testing.T, change ...func(*reports.Document)) *printEnv {
	t.Helper()
	v := &printEnv{renderer: &printRenderer{}}
	v.reportHTTP = newReportHTTPWith(t, v.renderer)
	source := v.finance.Adapter.(*contractsim.Simulator)
	grant := contractsim.DefaultGrant()
	grant.Rows = nil
	var records []contractsim.Record
	for i, row := range groupLines {
		key := fmt.Sprintf("g%d", i+1)
		grant.Rows = append(grant.Rows, key)
		records = append(records, contractsim.Record{Company: "company_demo", Key: key, Values: r.Cells(row...)})
	}
	source.ReplaceRecords(records)
	p := contractsim.DemoPrincipal()
	for _, subject := range []string{"anna", "boris", "vera"} {
		p.Subject = subject
		source.Grant(contractsim.DemoOwner(p, contractsim.FinanceIntegration), grant)
	}
	v.template = v.saveTemplate(invoice("customer.id"))
	d := financeReport("对账单")
	d.Presentations = append(d.Presentations, reports.Presentation{Kind: "document", Label: "对账单", Template: &reports.TemplateRef{ID: v.template, Version: 1}, Print: true})
	for _, f := range change {
		f(&d)
	}
	v.report = v.as("anna").save(teamReports, "", 0, d)
	v.as("boris").ask(200, "POST", v.path("/release"), release("publish", 1, 0))
	v.as("vera")
	v.snapshot = v.run()
	return v
}

func (v *printEnv) path(s string) string { return teamReports + "/" + v.report + s }

func (v *printEnv) saveTemplate(d doctemplates.Document) string {
	v.t.Helper()
	saved, e := v.templates.SaveAs(r.TeamOf(contractsim.DemoPrincipal().Identity), "anna", "", 0, d)
	if e != nil {
		v.t.Fatal(e)
	}
	return saved.ID
}

func (v *printEnv) run() string {
	v.t.Helper()
	return v.runOf(v.path("/runs"))
}

func (v *printEnv) runOf(path string) string {
	v.t.Helper()
	j := v.finish(v.submit(path, map[string]any{"parameters": []reports.Argument{argument("company", "company_demo")}}).ID)
	if j.State != "succeeded" {
		v.t.Fatalf("%+v", j)
	}
	return j.SnapshotID
}

func (v *printEnv) planBody() map[string]any {
	return map[string]any{"snapshot_id": v.snapshot, "presentation": 1}
}

func (v *printEnv) printBody(documents ...int) map[string]any {
	return map[string]any{"snapshot_id": v.snapshot, "presentation": 1, "documents": documents}
}

const threeStatements = `{"fields":["customer.id"],"items":[{"key":["customer_a"],"rows":3,"pages":2,"size":300},{"key":["customer_b"],"rows":1,"pages":1,"size":100},{"key":["customer_c"],"rows":1,"pages":1,"size":100}],"limits":{"documents":500,"pages":1000,"size":1000}}`

// A reader plans the run, prints two documents of it and downloads one file; the audit names the job that stands on the paper.
func TestAReaderPrintsWhatThePublishedReportAllows(t *testing.T) {
	v := newPrintEnv(t)
	if got := v.ask(200, "POST", v.path("/print-plans"), v.planBody()); got != threeStatements {
		t.Fatalf("the plan is %s", got)
	}
	var j r.JobView
	w := requestWithKey(v.h, "POST", v.path("/prints"), []byte(`{"snapshot_id":"`+v.snapshot+`","presentation":1,"documents":[0,2]}`), "a-print")
	if e := json.Unmarshal(w.Body.Bytes(), &j); e != nil || w.Code != 202 || w.Header().Get("Location") != apiBase+"/jobs/"+j.ID {
		t.Fatal(w.Code, w.Body.String(), w.Header())
	}
	if want := (r.PrintSummary{TemplateID: v.template, TemplateVersion: 1, Documents: 2}); j.Print == nil || *j.Print != want || j.Kind != "export" || j.Format != "pdf" || j.Report == nil || j.Report.Name != "对账单" {
		t.Fatalf("%+v", j)
	}
	if j = v.finish(j.ID); j.State != "succeeded" {
		t.Fatalf("%+v", j)
	}
	if got := strings.Join(v.renderer.printed, "; "); got != "customer_a: 3 rows, 90.00; customer_c: 1 rows, 40.00" {
		t.Errorf("printed: %s", got)
	}
	if !regexp.MustCompile(`^PRINTED \d{4}-\d\d-\d\d \d\d:\d\d:\d\d \+08:00 - ` + j.ID + `$`).MatchString(v.renderer.stamp) {
		t.Errorf("the stamp is %q", v.renderer.stamp)
	}
	file := request(v.h, "GET", apiBase+"/artifacts/"+j.ArtifactID+"/content", nil, true)
	if file.Code != 200 || file.Body.String() != "%PDF-1.7 "+v.renderer.stamp || file.Header().Get("Content-Type") != "application/pdf" {
		t.Errorf("the file: %d %s", file.Code, file.Body.String())
	}
	// Nothing was issued, and what is recorded is the print by its job.
	if v.renderer.calls != 0 {
		t.Error("an issue was rendered")
	}
	p := contractsim.DemoPrincipal().Identity
	p.Subject = "vera"
	events, e := v.repo.Events(t.Context(), p, false, 20, "")
	if e != nil {
		t.Fatal(e)
	}
	prints := 0
	for _, x := range events {
		if x.Action == "report.print" {
			prints++
			if x.ObjectKind != "export" || x.ObjectID != j.ID || x.Outcome != "succeeded" {
				t.Errorf("%+v", x)
			}
		}
	}
	if prints != 1 {
		t.Errorf("%d events of a print", prints)
	}
}

// One document that cannot be printed is named with its reason and does not take the others with it; a print that asks for it fails whole.
func TestADocumentThatCannotBePrintedIsNamed(t *testing.T) {
	v := newPrintEnv(t)
	v.renderer.refused = "customer_b"
	got := v.ask(200, "POST", v.path("/print-plans"), v.planBody())
	if want := strings.Replace(threeStatements, `{"key":["customer_b"],"rows":1,"pages":1,"size":100}`, `{"key":["customer_b"],"rows":1,"error":"UNSUPPORTED_COMBINATION","detail":{"reason":"DOES_NOT_FIT","band":"page_header","element":"e1"}}`, 1); got != want {
		t.Fatalf("the plan is %s\nwant %s", got, want)
	}
	j := v.submit(v.path("/prints"), v.printBody(0, 1, 2))
	if _, e := v.service.RunOne(t.Context()); !errors.Is(e, r.ErrUnsupported) {
		t.Fatal(e)
	}
	if e := json.Unmarshal([]byte(v.ask(200, "GET", apiBase+"/jobs/"+j.ID, nil)), &j); e != nil || j.State != "failed" || j.ErrorCode != "UNSUPPORTED_COMBINATION" || j.ArtifactID != "" {
		t.Errorf("a print with a document that does not fit: %+v", j)
	}
}

// What is not a document's own fault is the plan's: no list says that a document cannot be printed because the renderer broke.
func TestAPlanThatBreaksIsNoPlan(t *testing.T) {
	v := newPrintEnv(t)
	v.renderer.fails = r.ErrIntegrity
	if got := v.ask(409, "POST", v.path("/print-plans"), v.planBody()); got != `{"error":"INTEGRITY_FAILURE"}` {
		t.Errorf("%s", got)
	}
}

// What a print shows is what the reader may see now: the template's columns are asked of the catalog, for the plan and for the print, and the
// source once more when the plan is made, which takes a while.
func TestAPrintIsOfWhatTheReaderMaySeeNow(t *testing.T) {
	v := newPrintEnv(t)
	v.finance.without = "aging.bucket"
	v.ask(403, "POST", v.path("/print-plans"), v.planBody())
	v.ask(403, "POST", v.path("/prints"), v.printBody(0))
	v.finance.without = ""
	v.ask(200, "POST", v.path("/print-plans"), v.planBody())
	p := contractsim.DemoPrincipal()
	p.Subject = "vera"
	measured := 0
	v.renderer.measure = func() {
		if measured++; measured == 2 {
			v.finance.Adapter.(*contractsim.Simulator).Revoke(contractsim.DemoOwner(p, contractsim.FinanceIntegration))
		}
	}
	if got := v.ask(403, "POST", v.path("/print-plans"), v.planBody()); got != `{"error":"AUTH_SCOPE_DENIED"}` || measured != 3 {
		t.Errorf("a plan whose reader lost the right while it was made: %s, %d documents laid out", got, measured)
	}
}

// A run is planned up to 2000 documents, however large its result is.
func TestAPlanOfMoreDocumentsThanAPersonChoosesFrom(t *testing.T) {
	for lines, want := range map[int]int{2000: 200, 2001: 413} {
		templates, e := doctemplates.Open(filepath.Join(t.TempDir(), "templates"))
		if e != nil {
			t.Fatal(e)
		}
		defer templates.Close()
		renderer := &printRenderer{}
		var repo *memory.Store
		s, _, _ := largeSetup(t, lines, func(c *r.Config) {
			repo = c.Repository.(*memory.Store)
			if c.Printer, e = issuance.New(templates, nil, renderer); e != nil {
				t.Fatal(e)
			}
		})
		p := contractsim.DemoPrincipal()
		p.Integrations = []string{contractsim.LinesIntegration}
		auth, _ := httpapi.DemoBearer(secret, p)
		core, e := httpapi.Handler(s, auth)
		if e != nil {
			t.Fatal(e)
		}
		h, e := httpapi.WithReports(core, s, auth, repo, templates)
		if e != nil {
			t.Fatal(e)
		}
		if h, e = httpapi.WithPrints(h, s, auth, repo, templates, nil, renderer, printSize); e != nil {
			t.Fatal(e)
		}
		q := contractsim.LinesQuery()
		binding := layouts.Binding{Integration: q.Integration, Dataset: q.Dataset}
		label := invoice()
		label.Binding = doctemplates.Binding{Integration: q.Integration, Dataset: q.Dataset}
		label.Bands = &doctemplates.Bands{PageHeader: &doctemplates.Band{Height: 15, Elements: []doctemplates.Item{{ID: "e1", Type: "text", Source: "field", Field: "line.no", X: 0, Y: 2, Width: 100, Height: 8, FontSize: 12, Align: "left"}}}}
		template, e := templates.Save(p.Identity, "", 0, label)
		if e != nil {
			t.Fatal(e)
		}
		post := func(path string, body any, into any) *httptest.ResponseRecorder {
			t.Helper()
			b, _ := json.Marshal(body)
			w := requestWithKey(h, "POST", path, b, r.NewID())
			if into != nil && (w.Code >= 300 || json.Unmarshal(w.Body.Bytes(), into) != nil) {
				t.Fatal(path, w.Code, w.Body.String())
			}
			return w
		}
		report := reports.Document{Schema: "1.0", Name: "标签", Binding: binding, Fixed: reports.Fixed{Companies: q.Companies, AsOf: &reports.Value{Values: []string{q.AsOf}}},
			Presentations: []reports.Presentation{{Kind: "table", Table: &reports.Table{Columns: []layouts.Column{{ID: "line.no", Align: "left"}}}},
				{Kind: "document", Label: "标签", Template: &reports.TemplateRef{ID: template.ID, Version: 1}, Print: true}}, Formats: []string{"xlsx"}}
		var saved struct{ ID string }
		post(ownReports, map[string]any{"id": "", "expected_version": 0, "config": report}, &saved)
		post(ownReports+"/"+saved.ID+"/release", release("publish", 1, 0), &struct{}{})
		var j r.JobView
		post(ownReports+"/"+saved.ID+"/runs", map[string]any{"version": 1, "parameters": []any{}}, &j)
		run := finish(t, s, h, j.ID).SnapshotID
		w := post(ownReports+"/"+saved.ID+"/print-plans", map[string]any{"snapshot_id": run, "presentation": 1}, nil)
		if w.Code != want || want == 200 && strings.Count(w.Body.String(), `"key"`) != lines || want == 413 && strings.TrimSpace(w.Body.String()) != `{"count":2001,"error":"BUDGET_EXCEEDED"}` {
			t.Errorf("a plan of %d labels: %d %.300s", lines, w.Code, w.Body.String())
		}
	}
}

// What the paper is made from is the report that is published now: a run of a version that was replaced or withdrawn prints nothing, planned
// before or not.
func TestARunOfAReportThatChangedPrintsNothing(t *testing.T) {
	v := newPrintEnv(t)
	d := financeReport("对账单")
	d.Presentations = append(d.Presentations, reports.Presentation{Kind: "document", Label: "对账单", Template: &reports.TemplateRef{ID: v.template, Version: 1}, Print: true})
	v.as("anna").save(teamReports, v.report, 1, d)
	v.as("vera").ask(200, "POST", v.path("/print-plans"), v.planBody()) // saved, and not published
	v.as("boris").ask(200, "POST", v.path("/release"), release("publish", 2, 1))
	const superseded = `{"detail":{"reason":"SUPERSEDED","entry":"version"},"error":"IDEMPOTENCY_CONFLICT"}`
	v.as("vera")
	for _, path := range []string{"/print-plans", "/prints"} {
		body := v.planBody()
		if path == "/prints" {
			body = v.printBody(0)
		}
		if got := v.ask(409, "POST", v.path(path), body); got != superseded {
			t.Errorf("%s of the version before: %s", path, got)
		}
	}
	v.snapshot = v.run()
	v.ask(200, "POST", v.path("/print-plans"), v.planBody())
	v.as("boris").ask(200, "POST", v.path("/release"), release("withdraw", 0, 2))
	if got := v.as("vera").ask(409, "POST", v.path("/prints"), v.printBody(0)); got != superseded {
		t.Errorf("a print of a report that was withdrawn: %s", got)
	}
}

func TestOnlyWhatTheReportSaysIsPrinted(t *testing.T) {
	v := newPrintEnv(t, func(d *reports.Document) {
		quiet := d.Presentations[1]
		quiet.Label, quiet.Print = "只供查看", false
		d.Presentations = append(d.Presentations, quiet)
	})
	for name, c := range map[string]struct {
		body   any
		status int
		want   string
	}{
		"the table":                 {map[string]any{"snapshot_id": v.snapshot, "presentation": 0}, 422, `{"detail":{"reason":"NOT_PRINTED","entry":"presentations.0"},"error":"UNSUPPORTED_COMBINATION"}`},
		"a document to look at":     {map[string]any{"snapshot_id": v.snapshot, "presentation": 2}, 422, `{"detail":{"reason":"NOT_PRINTED","entry":"presentations.2"},"error":"UNSUPPORTED_COMBINATION"}`},
		"no presentation of it":     {map[string]any{"snapshot_id": v.snapshot, "presentation": 3}, 400, `{"error":"INVALID_REQUEST"}`},
		"a presentation before one": {map[string]any{"snapshot_id": v.snapshot, "presentation": -1}, 400, `{"error":"INVALID_REQUEST"}`},
		"no presentation named":     {map[string]any{"snapshot_id": v.snapshot}, 400, `{"error":"INVALID_REQUEST"}`},
		"a template of one's own":   {map[string]any{"snapshot_id": v.snapshot, "presentation": 1, "template_id": v.template}, 400, `{"error":"INVALID_REQUEST"}`},
		"no such snapshot":          {map[string]any{"snapshot_id": r.NewID(), "presentation": 1}, 404, `{"error":"NOT_FOUND"}`},
	} {
		if got := v.ask(c.status, "POST", v.path("/print-plans"), c.body); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
	for name, c := range map[string]struct {
		documents any
		status    int
		want      string
	}{
		"none":                  {[]int{}, 400, `{"error":"INVALID_REQUEST"}`},
		"one twice":             {[]int{1, 1}, 400, `{"error":"INVALID_REQUEST"}`},
		"out of order":          {[]int{2, 1}, 400, `{"error":"INVALID_REQUEST"}`},
		"one the run has not":   {[]int{0, 3}, 404, `{"error":"NOT_FOUND"}`},
		"more than one file is": {make([]int, 501), 413, `{"count":501,"error":"BUDGET_EXCEEDED"}`},
	} {
		if got := v.ask(c.status, "POST", v.path("/prints"), map[string]any{"snapshot_id": v.snapshot, "presentation": 1, "documents": c.documents}); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
	// Another person's run, a run of another report, the space that is not the report's, and somebody without the product.
	v.as("boris").ask(404, "POST", v.path("/print-plans"), v.planBody())
	v.as("vera").ask(422, "POST", teamReports+"/"+r.NewID()+"/print-plans", v.planBody())
	v.ask(422, "POST", ownReports+"/"+v.report+"/print-plans", v.planBody())
	v.as("vera", contractsim.TransitIntegration).ask(403, "POST", v.path("/print-plans"), v.planBody())
	// Without a key there is no print.
	if w := requestWithKey(v.as("vera").h, "POST", v.path("/prints"), []byte(`{"snapshot_id":"`+v.snapshot+`","presentation":1,"documents":[0]}`), ""); w.Code != 400 {
		t.Errorf("a print without a key: %d %s", w.Code, w.Body.String())
	}
}

// A report that says that a document may be printed is held to it when it is saved: the template shows no issue number and has bands.
func TestAReportMayOnlyAllowWhatCanBePrinted(t *testing.T) {
	v := newPrintEnv(t)
	numbered := invoice("customer.id")
	numbered.Schema = "2.1"
	numbered.Bands.PageHeader.Elements = append(numbered.Bands.PageHeader.Elements, doctemplates.Item{ID: "e9", Type: "text", Source: "issue_number", X: 110, Y: 2, Width: 60, Height: 8, FontSize: 8, Align: "left"})
	for name, template := range map[string]string{"one with an issue number": v.saveTemplate(numbered), "one of schema 1.x": v.saveTemplate(savedTemplate("customer.id"))} {
		d := financeReport("另一张")
		d.Presentations = append(d.Presentations, reports.Presentation{Kind: "document", Label: "单据", Template: &reports.TemplateRef{ID: template, Version: 1}})
		v.as("anna").save(teamReports, "", 0, d)
		d.Presentations[1].Print = true
		if got := v.ask(422, "POST", teamReports, map[string]any{"id": "", "expected_version": 0, "config": d}); got != `{"detail":{"reason":"NOT_PRINTED","entry":"presentations.1"},"error":"UNSUPPORTED_COMBINATION"}` {
			t.Errorf("%s: %s", name, got)
		}
	}
	d := financeReport("表")
	d.Presentations[0].Print = true
	if got := v.ask(400, "POST", teamReports, map[string]any{"id": "", "expected_version": 0, "config": d}); !strings.Contains(got, `"entry":"presentations.0"`) {
		t.Errorf("a table that may be printed: %s", got)
	}
}

// One's own report is printed when a publisher has published it, and not from a draft.
func TestOnesOwnReportIsPrintedOnceItIsPublished(t *testing.T) {
	v := newPrintEnv(t)
	own := contractsim.DemoPrincipal().Identity
	own.Subject = "anna"
	saved, e := v.templates.Save(own, "", 0, invoice("customer.id"))
	if e != nil {
		t.Fatal(e)
	}
	d := financeReport("自己的")
	d.Presentations = append(d.Presentations, reports.Presentation{Kind: "document", Label: "对账单", Template: &reports.TemplateRef{ID: saved.ID, Version: 1}, Print: true})
	id := v.as("anna").save(ownReports, "", 0, d)
	v.snapshot = v.runOf(ownReports + "/" + id + "/runs")
	v.ask(409, "POST", ownReports+"/"+id+"/print-plans", v.planBody())
	v.ask(200, "POST", ownReports+"/"+id+"/release", release("publish", 1, 0))
	if got := v.ask(200, "POST", ownReports+"/"+id+"/print-plans", v.planBody()); got != threeStatements {
		t.Errorf("%s", got)
	}
}

// A template that makes a document of each row names it by the first dimensions of the run.
func TestALabelOfEachRowIsNamedByItsRow(t *testing.T) {
	label := invoice()
	label.Bands = &doctemplates.Bands{PageHeader: &doctemplates.Band{Height: 15, Elements: []doctemplates.Item{{ID: "e1", Type: "text", Source: "field", Field: "customer.id", X: 0, Y: 2, Width: 100, Height: 8, FontSize: 12, Align: "left"}}}}
	if !label.Form() {
		t.Fatal("the label is no form")
	}
	v := newPrintEnv(t)
	id := v.saveTemplate(label)
	d := financeReport("标签")
	d.Presentations = append(d.Presentations, reports.Presentation{Kind: "document", Label: "标签", Template: &reports.TemplateRef{ID: id, Version: 1}, Print: true})
	v.report = v.as("anna").save(teamReports, "", 0, d)
	v.as("boris").ask(200, "POST", v.path("/release"), release("publish", 1, 0))
	v.as("vera")
	v.snapshot = v.run()
	got := v.ask(200, "POST", v.path("/print-plans"), v.planBody())
	if !strings.HasPrefix(got, `{"fields":["customer.id","aging.bucket"],"items":[{"key":["customer_a","current"],"rows":1,`) || strings.Count(got, `"key"`) != 5 {
		t.Errorf("%s", got)
	}
}

func TestPrintsNeedARenderer(t *testing.T) {
	v := newReportHTTP(t)
	if _, e := httpapi.WithPrints(v.h, v.service, nil, v.repo, v.templates, nil, &printRenderer{}, 1); e == nil {
		t.Error("mounted without an authenticator")
	}
	v.as("vera").ask(404, "POST", ownReports+"/"+r.NewID()+"/print-plans", map[string]any{})
}
