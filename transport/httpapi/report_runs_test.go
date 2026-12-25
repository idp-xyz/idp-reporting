package httpapi_test

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/layouts"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/reports"
)

func (v *reportHTTP) submit(path string, body any) r.JobView {
	v.t.Helper()
	var j r.JobView
	if e := json.Unmarshal([]byte(v.ask(202, "POST", path, body)), &j); e != nil {
		v.t.Fatal(e)
	}
	return j
}

func (v *reportHTTP) finish(id string) r.JobView {
	v.t.Helper()
	if _, e := v.service.RunOne(v.t.Context()); e != nil {
		v.t.Fatal(e)
	}
	var j r.JobView
	if e := json.Unmarshal([]byte(v.ask(200, "GET", "/api/reporting/v1/jobs/"+id, nil)), &j); e != nil {
		v.t.Fatal(e)
	}
	return j
}

// agingReport is the receivables of the companies and the date the reader gives, one bucket or all, by customer, with a subtotal.
func agingReport() reports.Document {
	d := financeReport("应收账龄")
	d.Parameters = append(d.Parameters, reports.Parameter{ID: "bucket", Label: "账龄段", Target: reports.Target{Kind: "filter", Field: "aging.bucket", Operator: "in"}})
	d.Sort = []r.Sort{{Field: "customer.id", Direction: "desc"}}
	d.Presentations = []reports.Presentation{{Kind: "table", Table: &reports.Table{Footnote: "单位：元", Columns: []layouts.Column{{ID: "customer.id", Align: "left", Label: "客户"}, {ID: "ar.open_balance", Align: "right", Label: "未收"}}}}}
	return d
}

func argument(id string, values ...string) reports.Argument {
	return reports.Argument{ID: id, Values: values}
}

// S28-B, the reader's task over the API: a viewer opens a published report, gives its parameters, runs it, reads the rows and takes the
// workbook, which shows the report's table over the same rows and says which report it is.
func TestAReaderRunsAReportAndExportsItsTable(t *testing.T) {
	v := newReportHTTP(t)
	id := v.as("anna").save(teamReports, "", 0, agingReport())
	v.as("boris").ask(200, "POST", teamReports+"/"+id+"/release", release("publish", 1, 0))
	v.as("vera")
	body := map[string]any{"version": 1, "parameters": []reports.Argument{argument("company", "company_demo"), argument("as_of", "2026-10-26"), argument("bucket", "current", "1_30")}}
	j := v.submit(teamReports+"/"+id+"/runs", body)
	want := r.ReportRun{ID: id, Version: 1, Space: "team", Name: "应收账龄", Parameters: []r.ReportParameter{
		{ID: "company", Label: "公司", Values: []string{"company_demo"}}, {ID: "as_of", Label: "时点", Values: []string{"2026-10-26"}}, {ID: "bucket", Label: "账龄段", Values: []string{"current", "1_30"}}}}
	if j.Report == nil || r.Digest(*j.Report) != r.Digest(want) || j.Kind != "snapshot" {
		t.Fatalf("%+v", j)
	}
	done := v.finish(j.ID)
	if done.State != "succeeded" || r.Digest(*done.Report) != r.Digest(want) {
		t.Fatalf("%+v", done)
	}
	rows := v.ask(200, "GET", "/api/reporting/v1/snapshots/"+done.SnapshotID+"/rows", nil)
	if !strings.Contains(rows, `[["customer_b","1_30","-0.24"],["customer_a","current","100.25"]]`) || strings.Contains(rows, "customer_c") {
		t.Fatal(rows)
	}
	// The file is made through the version that was run, also when another is published and this one withdrawn.
	next := agingReport()
	next.Presentations[0].Table.Columns = next.Presentations[0].Table.Columns[:1]
	next.Formats = nil
	v.as("anna").save(teamReports, id, 1, next)
	v.as("boris").ask(200, "POST", teamReports+"/"+id+"/release", release("publish", 2, 1))
	v.as("vera")
	x := v.submit(teamReports+"/"+id+"/exports", map[string]any{"snapshot_id": done.SnapshotID})
	if x.Kind != "export" || x.Layout != nil || r.Digest(*x.Report) != r.Digest(want) {
		t.Fatalf("%+v", x)
	}
	file := v.finish(x.ID)
	w := request(v.h, "GET", "/api/reporting/v1/artifacts/"+file.ArtifactID+"/content", nil, true)
	f, e := excelize.OpenReader(bytes.NewReader(w.Body.Bytes()))
	if e != nil {
		t.Fatal(w.Code, e)
	}
	data, _ := f.GetRows("Data")
	if len(data) < 3 || data[0][0] != "客户" || !strings.HasPrefix(data[0][1], "未收") || data[1][0] != "customer_b" || data[2][0] != "customer_a" {
		t.Fatalf("%q", data)
	}
	meta, _ := f.GetRows("Metadata")
	for _, row := range [][]string{{"layout_title", "应收账龄"}, {"layout_footnote", "单位：元"}, {"report_name", "应收账龄"}, {"report_id", id}, {"report_version", "1"}, {"report_parameter", "bucket", "账龄段", "current", "1_30"}} {
		if !slices.ContainsFunc(meta, func(m []string) bool { return slices.Equal(m, row) }) {
			t.Errorf("the workbook does not say %q: %q", row, meta)
		}
	}
	// Another person has neither the run nor its export.
	v.as("boris").ask(404, "POST", teamReports+"/"+id+"/exports", map[string]any{"snapshot_id": done.SnapshotID})
	// The whole snapshot is exported as ever, for whoever may read it: a report is no restriction.
	v.as("vera")
	if whole := v.submit("/api/reporting/v1/exports", map[string]any{"snapshot_id": done.SnapshotID}); whole.Report != nil || whole.Layout != nil {
		t.Fatalf("%+v", whole)
	}
}

func TestARunIsRefusedByNameAndNeverByValue(t *testing.T) {
	v := newReportHTTP(t)
	id := v.as("anna").save(teamReports, "", 0, agingReport())
	runs := teamReports + "/" + id + "/runs"
	company, as := argument("company", "company_demo"), argument("as_of", "2026-10-26")
	v.as("vera").ask(404, "POST", runs, map[string]any{})
	// Those who work on it try a draft; a reader runs what is published.
	if j := v.as("anna").submit(runs, map[string]any{"version": 1, "parameters": []reports.Argument{company, as}}); j.Report.Version != 1 {
		t.Fatalf("%+v", j)
	}
	v.as("boris").ask(200, "POST", teamReports+"/"+id+"/release", release("publish", 1, 0))
	v.as("anna").save(teamReports, id, 1, agingReport())
	v.as("vera")
	if b := v.ask(409, "POST", runs, map[string]any{"version": 2, "parameters": []reports.Argument{company, as}}); b != `{"detail":{"reason":"SUPERSEDED","entry":"version"},"error":"IDEMPOTENCY_CONFLICT"}` {
		t.Fatal(b)
	}
	const value = "company_secret"
	for name, c := range map[string]struct {
		parameters []reports.Argument
		status     int
		want       string
	}{
		"nothing for a required one": {[]reports.Argument{}, 400, `{"detail":{"reason":"REQUIRED","entry":"parameters.company"},"error":"INVALID_REQUEST"}`},
		"one that is not there":      {[]reports.Argument{company, argument("customer", value)}, 400, `{"detail":{"reason":"UNKNOWN","entry":"parameters.customer"},"error":"INVALID_REQUEST"}`},
		"a value off the list":       {[]reports.Argument{company, argument("bucket", value)}, 400, `{"detail":{"reason":"VALUE","entry":"parameters.bucket"},"error":"INVALID_REQUEST"}`},
		"a company twice":            {[]reports.Argument{argument("company", value, value)}, 400, `{"detail":{"reason":"VALUE","entry":"parameters.company"},"error":"INVALID_REQUEST"}`},
		// The report gives no right: the source refuses the reader's own read.
		"a company that is not the reader's": {[]reports.Argument{argument("company", "company_other"), as}, 403, `{"error":"AUTH_SCOPE_DENIED"}`},
	} {
		if b := v.ask(c.status, "POST", runs, map[string]any{"version": 1, "parameters": c.parameters}); b != c.want || strings.Contains(b, value) {
			t.Errorf("%s: %s", name, b)
		}
	}
	v.ask(400, "POST", runs, map[string]any{"version": -1})
	v.ask(400, "POST", runs, map[string]any{"version": 1, "company_ids": []string{"company_demo"}})
	// One key is one run: with other parameters, or as a plain query, it is a conflict.
	first, _ := json.Marshal(map[string]any{"version": 1, "parameters": []reports.Argument{company, as}})
	second, _ := json.Marshal(map[string]any{"version": 1, "parameters": []reports.Argument{company, argument("as_of", "2026-10-25")}})
	for n, c := range []struct {
		body []byte
		want int
	}{{first, 202}, {first, 202}, {second, 409}} {
		if w := requestWithKey(v.h, "POST", runs, c.body, "same"); w.Code != c.want {
			t.Fatal(n, w.Code, w.Body.String())
		}
	}
	stored := contractsim.FinancialQuery()
	stored.Sort = []r.Sort{{Field: "customer.id", Direction: "desc"}}
	stored.Page.Limit = 100
	plain, _ := json.Marshal(stored)
	if w := requestWithKey(v.h, "POST", "/api/reporting/v1/snapshot-jobs", plain, "same"); w.Code != 409 {
		t.Fatal("a plain query under the key of a run", w.Code, w.Body.String())
	}
	// The catalogue no longer holds what the report was accepted for.
	v.finance.set("9.0.0", nil)
	if b := v.ask(403, "POST", runs, map[string]any{"version": 1, "parameters": []reports.Argument{company, as}}); !strings.Contains(b, "DATASET_ABSENT") {
		t.Fatal(b)
	}
}

// An export through a report is one of its own runs, in a format it offers.
func TestAnExportOfAReportIsOfItsOwnRun(t *testing.T) {
	v := newReportHTTP(t)
	v.as("anna")
	d := agingReport()
	id := v.save(ownReports, "", 0, d)
	other := v.save(ownReports, "", 0, d)
	shared := v.save(teamReports, "", 0, d)
	parameters := []reports.Argument{argument("company", "company_demo"), argument("as_of", "2026-10-26")}
	run := v.finish(v.submit(ownReports+"/"+id+"/runs", map[string]any{"parameters": parameters}).ID)
	if run.Report.Space != "" || run.Report.Version != 1 {
		t.Fatalf("%+v", run.Report)
	}
	plain := v.finish(v.submit("/api/reporting/v1/snapshot-jobs", contractsim.FinancialQuery()).ID)
	for path, snapshot := range map[string]string{ownReports + "/" + other: run.SnapshotID, teamReports + "/" + shared: run.SnapshotID, ownReports + "/" + id: plain.SnapshotID} {
		if b := v.ask(422, "POST", path+"/exports", map[string]any{"snapshot_id": snapshot}); b != `{"error":"UNSUPPORTED_COMBINATION"}` {
			t.Fatal(path, b)
		}
	}
	if b := v.ask(422, "POST", ownReports+"/"+id+"/exports", map[string]any{"snapshot_id": run.SnapshotID, "format": "pdf"}); b != `{"detail":{"reason":"FORMAT","entry":"export_formats"},"error":"UNSUPPORTED_COMBINATION"}` {
		t.Fatal(b)
	}
	v.ask(404, "POST", ownReports+"/"+id+"/exports", map[string]any{"snapshot_id": strings.Repeat("0", 32)})
	v.submit(ownReports+"/"+id+"/exports", map[string]any{"snapshot_id": run.SnapshotID, "format": "xlsx"})
}

// S30-B/C: a report with a summary and no table is run, seen through the summaries of its snapshot and taken away as a workbook, with the
// report's groups or with those the reader chose on the page. What is not the source's to add is refused by name.
func TestAReaderTakesTheSummariesTheyLookAt(t *testing.T) {
	v := newReportHTTP(t)
	d := agingReport()
	byBucket := reports.Grouped{Rows: []reports.Group{{Field: "aging.bucket", Label: "账龄"}}, Metrics: []reports.Added{{ID: "ar.open_balance", Label: "未收"}}, Count: "笔数"}
	d.Presentations = []reports.Presentation{{Kind: "summary", Label: "按账龄", Summary: &byBucket}}
	id := v.as("anna").save(teamReports, "", 0, d)
	v.as("boris").ask(200, "POST", teamReports+"/"+id+"/release", release("publish", 1, 0))
	v.as("vera")
	run := v.finish(v.submit(teamReports+"/"+id+"/runs", map[string]any{"version": 1, "parameters": []reports.Argument{argument("company", "company_demo"), argument("as_of", "2026-10-26")}}).ID)
	exports := teamReports + "/" + id + "/exports"
	book := func(body map[string]any, sheet string) string {
		t.Helper()
		body["snapshot_id"] = run.SnapshotID
		file := v.finish(v.submit(exports, body).ID)
		w := request(v.h, "GET", "/api/reporting/v1/artifacts/"+file.ArtifactID+"/content", nil, true)
		f, e := excelize.OpenReader(bytes.NewReader(w.Body.Bytes()))
		if e != nil {
			t.Fatal(w.Code, e)
		}
		defer f.Close()
		if slices.Contains(f.GetSheetList(), "Data") {
			t.Errorf("a report without a table has rows in its file: %q", f.GetSheetList())
		}
		rows, e := f.GetRows(sheet)
		if e != nil {
			t.Fatal(e)
		}
		var b strings.Builder
		for _, row := range rows[3:] {
			b.WriteString(strings.Join(row, "|") + "\n")
		}
		return b.String()
	}
	if got, want := book(map[string]any{}, "按账龄"), "账龄|未收|笔数\n1_30|-0.24|1\n31_60|9,007,199,254,740,893.00|1\ncurrent|100.25|1\n合计|9,007,199,254,740,993.01|3\n"; got != want {
		t.Errorf("the report's summary:\n%s\nwant\n%s", got, want)
	}
	mine := byBucket
	mine.Rows = []reports.Group{{Field: "customer.id"}}
	mine.Order, mine.Top = &r.SummaryOrder{By: "metric", Direction: "desc"}, 1
	if got, want := book(map[string]any{"summaries": []reports.Chosen{{Label: "按客户", Summary: mine}}}, "按客户"), "客户|未收|笔数\ncustomer_c|9,007,199,254,740,893.00|1\n其余 2 项|100.01|2\n合计|9,007,199,254,740,993.01|3\n"; got != want {
		t.Errorf("the reader's:\n%s\nwant\n%s", got, want)
	}
	for name, c := range map[string]struct {
		change func(*reports.Grouped)
		status int
		want   string
	}{
		"groups of what is no dimension": {func(g *reports.Grouped) { g.Rows = []reports.Group{{Field: "ar.open_balance"}} }, 422, "NOT_A_DIMENSION summaries.0.rows.0"},
		"a sum that is none":             {func(g *reports.Grouped) { g.Metrics = []reports.Added{{ID: "customer.id"}} }, 422, "NOT_SUMMED summaries.0.metrics.0"},
		"a period of a text":             {func(g *reports.Grouped) { g.Rows = []reports.Group{{Field: "customer.id", By: "year"}} }, 422, "NOT_A_DATE summaries.0.rows.0"},
		"no groups":                      {func(g *reports.Grouped) { g.Rows = []reports.Group{} }, 400, "SHAPE summaries.0.rows"},
	} {
		asked := byBucket
		c.change(&asked)
		var got struct {
			Detail reports.Detail `json:"detail"`
		}
		b := v.ask(c.status, "POST", exports, map[string]any{"snapshot_id": run.SnapshotID, "summaries": []reports.Chosen{{Label: "x", Summary: asked}}})
		if e := json.Unmarshal([]byte(b), &got); e != nil || got.Detail.Reason+" "+got.Detail.Entry != c.want {
			t.Errorf("%s: %s (%v)", name, b, e)
		}
	}
	if b := v.ask(400, "POST", exports, map[string]any{"snapshot_id": run.SnapshotID, "summaries": []reports.Chosen{}}); !strings.Contains(b, `"entry":"summaries"`) {
		t.Error(b)
	}
	v.ask(400, "POST", exports, map[string]any{"snapshot_id": run.SnapshotID, "summaries": []any{map[string]any{"label": "x", "summary": byBucket, "formula": "a/b"}}})
}
