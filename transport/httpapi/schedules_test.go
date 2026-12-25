package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/export/xlsx"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/reports"
	"idp.local/reporting/storage/memory"
	"idp.local/reporting/transport/httpapi"
)

// The routes of the scheduled reports (S16-A): a person makes, reads, lists, pauses, resumes and deletes their own schedules and lists a
// schedule's runs; every change is in the audit; the routes are a viewer's; a request that is not exactly the documented one is refused.
func TestScheduleRoutes(t *testing.T) {
	ctx := context.Background()
	p := contractsim.DemoPrincipal()
	a := contractsim.Financial()
	a.Grant(contractsim.DemoOwner(p, contractsim.FinanceIntegration), contractsim.DefaultGrant())
	store := memory.New(time.Now)
	service, e := r.NewService(r.Config{Repository: store, Connections: []r.Connection{{Tenant: p.Tenant, Integration: contractsim.FinanceIntegration, SourceTenant: "tenant_a", Adapter: a}}, CursorKey: []byte(secret), Writer: xlsx.Writer{}})
	if e != nil {
		t.Fatal(e)
	}
	schedules, e := r.NewSchedules(service, r.ScheduleOptions{Store: store, Resolve: func(i r.Identity) (r.Principal, bool) { return p, i == p.Identity }, Limit: 2})
	if e != nil {
		t.Fatal(e)
	}
	var roles []string
	demo, _ := httpapi.DemoBearer(secret, p)
	auth := func(req *http.Request) (r.Principal, error) {
		q, e := demo(req)
		q.Roles = roles
		return q, e
	}
	core, e := httpapi.Handler(service, auth)
	if e != nil {
		t.Fatal(e)
	}
	if w := request(httpapi.WithAudit(core, store), "GET", "/api/reporting/v1/schedules", nil, true); w.Code != 404 {
		t.Fatalf("the routes answer without WithSchedules: %d", w.Code)
	}
	mounted, e := httpapi.WithSchedules(core, service, auth, schedules)
	if e != nil {
		t.Fatal(e)
	}
	h := httpapi.WithAudit(mounted, store)
	in := map[string]any{"name": "应收周报", "query": contractsim.FinancialQuery(), "export_format": "xlsx", "as_of": "previous_day",
		"recurrence": map[string]any{"frequency": "weekly", "at": "07:30", "weekday": 1, "timezone": "Asia/Shanghai"}}
	body, _ := json.Marshal(in)
	w := requestWithKey(h, "POST", "/api/reporting/v1/schedules", body, "s1")
	var v r.ScheduleView
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &v) != nil || v.ID == "" || w.Header().Get("Location") != "/api/reporting/v1/schedules/"+v.ID || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Code, w.Body.String(), w.Header())
	}
	if v.State != "active" || v.Format != "xlsx" || v.AsOf != "previous_day" || v.Recurrence.Weekday != 1 || v.NextRunAt == "" || v.Name != "应收周报" {
		t.Fatalf("%+v", v)
	}
	if w := requestWithKey(h, "POST", "/api/reporting/v1/schedules", body, "s1"); w.Code != 201 || !strings.Contains(w.Body.String(), v.ID) {
		t.Fatal("a replay", w.Code, w.Body.String())
	}
	// Refusals: no key, an unknown field, a recurrence out of its forms, a format the service does not write, over the limit.
	if w := request(h, "POST", "/api/reporting/v1/schedules", body, true); w.Code != 201 {
		t.Fatal("the request helper's key", w.Code, w.Body.String())
	}
	noKey := requestWithKey(h, "POST", "/api/reporting/v1/schedules", body, "")
	if noKey.Code != 400 {
		t.Fatal("no key", noKey.Code)
	}
	for name, change := range map[string]func(map[string]any){
		"unknown field": func(m map[string]any) { m["cron"] = "* * * * *" },
		"recurrence": func(m map[string]any) {
			m["recurrence"] = map[string]any{"frequency": "daily", "at": "7:30", "timezone": "Asia/Shanghai"}
		},
		"zone": func(m map[string]any) {
			m["recurrence"] = map[string]any{"frequency": "daily", "at": "07:30", "timezone": "Local"}
		},
		"format": func(m map[string]any) { m["export_format"] = "pdf" },
	} {
		m := map[string]any{}
		for k, x := range in {
			m[k] = x
		}
		change(m)
		b, _ := json.Marshal(m)
		want := 400
		if name == "format" {
			want = 422
		}
		if w := requestWithKey(h, "POST", "/api/reporting/v1/schedules", b, "x-"+name); w.Code != want {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
	if w := requestWithKey(h, "POST", "/api/reporting/v1/schedules", body, "s3"); w.Code != 429 || !strings.Contains(w.Body.String(), `"quota":"schedules"`) || w.Header().Get("Retry-After") == "" {
		t.Fatal("over the limit", w.Code, w.Body.String())
	}
	if w := request(h, "GET", "/api/reporting/v1/schedules/"+v.ID, nil, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"schedule_id":"`+v.ID+`"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	var list []r.ScheduleView
	if w := request(h, "GET", "/api/reporting/v1/schedules?limit=1", nil, true); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list) != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request(h, "GET", "/api/reporting/v1/schedules?limit=10&before="+list[0].ID, nil, true); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list) != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, q := range []string{"?limit=0", "?limit=101", "?limit=x", "?before=XYZ", "?other=1", "?limit=1&limit=2", "?before="} {
		if w := request(h, "GET", "/api/reporting/v1/schedules"+q, nil, true); w.Code != 400 {
			t.Errorf("%s: %d", q, w.Code)
		}
	}
	if w := request(h, "GET", "/api/reporting/v1/schedules/"+strings.Repeat("0", 32), nil, true); w.Code != 404 {
		t.Fatal("an unknown schedule", w.Code)
	}
	if w := request(h, "POST", "/api/reporting/v1/schedules/"+v.ID+"/pause", []byte("{}"), true); w.Code != 400 {
		t.Fatal("a pause with a body", w.Code)
	}
	if w := request(h, "POST", "/api/reporting/v1/schedules/"+v.ID+"/pause", nil, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"paused"`) || strings.Contains(w.Body.String(), "next_run_at") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request(h, "POST", "/api/reporting/v1/schedules/"+v.ID+"/resume", nil, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"active"`) || !strings.Contains(w.Body.String(), "next_run_at") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request(h, "GET", "/api/reporting/v1/schedules/"+v.ID+"/runs", nil, true); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatal(w.Code, w.Body.String())
	}
	// Roles: an administrator alone is not a viewer, so neither reads nor changes a schedule.
	roles = []string{r.RoleAdministrator}
	for _, c := range [][2]string{{"GET", "/api/reporting/v1/schedules"}, {"POST", "/api/reporting/v1/schedules/" + v.ID + "/pause"}, {"DELETE", "/api/reporting/v1/schedules/" + v.ID}} {
		if w := request(h, c[0], c[1], nil, true); w.Code != 403 || strings.TrimSpace(w.Body.String()) != `{"error":"AUTH_ROLE_DENIED"}` {
			t.Errorf("%v: %d %s", c, w.Code, w.Body.String())
		}
	}
	roles = nil
	if w := request(h, "DELETE", "/api/reporting/v1/schedules/"+v.ID, nil, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"deleted"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, c := range [][2]string{{"GET", "/api/reporting/v1/schedules/" + v.ID}, {"GET", "/api/reporting/v1/schedules/" + v.ID + "/runs"}, {"DELETE", "/api/reporting/v1/schedules/" + v.ID}} {
		if w := request(h, c[0], c[1], nil, true); w.Code != 404 {
			t.Errorf("a deleted schedule: %v %d", c, w.Code)
		}
	}
	if w := request(h, "GET", "/api/reporting/v1/schedules", nil, false); w.Code != 401 {
		t.Fatal("without a token", w.Code)
	}
	// The audit: each change with its outcome and the schedule's id; a read is not recorded.
	events, e := store.Events(ctx, p.Identity, false, 100, "")
	if e != nil {
		t.Fatal(e)
	}
	count := map[string]int{}
	for _, ev := range events {
		if ev.Action == "schedule.change" {
			if ev.ObjectKind != "schedule" {
				t.Fatalf("%+v", ev)
			}
			count[ev.Outcome]++
		}
		if ev.Action == "role.refused" {
			count["role"]++
		}
	}
	// Changes: 2 creations and a replay, the refused ones (no key, 4 bad bodies, over the limit, a pause with a body), a pause, a
	// resumption, a deletion and the deletion of a deleted schedule.
	if count["succeeded"] != 6 || count["refused"] != 8 || count["role"] != 3 {
		t.Fatalf("%v", count)
	}
}

// S28-E: a reader schedules a published report over the API with its parameters. The answer says the report and its labels, and no query; what
// is refused is refused as a run of the report is, by name; and a run says which version it asked.
func TestAReaderSchedulesAReport(t *testing.T) {
	v := newReportHTTP(t)
	schedules, e := r.NewSchedules(v.service, r.ScheduleOptions{Store: v.repo, Reports: reports.Scheduled{Store: v.repo, Catalog: v.service.Catalog},
		Resolve: func(i r.Identity) (r.Principal, bool) {
			p := contractsim.DemoPrincipal()
			p.Subject = i.Subject
			return p, i == p.Identity
		}})
	if e != nil {
		t.Fatal(e)
	}
	demo, _ := httpapi.DemoBearer(secret, contractsim.DemoPrincipal())
	v.h, e = httpapi.WithSchedules(v.h, v.service, func(req *http.Request) (r.Principal, error) {
		q, e := demo(req)
		q.Subject, q.Roles, q.Integrations = v.subject, v.roles, v.products
		return q, e
	}, schedules)
	if e != nil {
		t.Fatal(e)
	}
	const path = "/api/reporting/v1/schedules"
	id := v.as("anna").save(teamReports, "", 0, agingReport())
	daily := map[string]any{"frequency": "daily", "at": "07:30", "timezone": "Asia/Shanghai"}
	ask := func(change func(map[string]any, map[string]any)) map[string]any {
		report := map[string]any{"id": id, "space": "team", "parameters": []map[string]any{{"id": "company", "values": []string{"company_demo"}}, {"id": "as_of", "relative": "yesterday"}}}
		in := map[string]any{"name": "每日应收", "report": report, "export_format": "xlsx", "recurrence": daily}
		if change != nil {
			change(in, report)
		}
		return in
	}
	// Not published: a reader is told no more than that it is not there.
	v.as("vera").ask(404, "POST", path, ask(nil))
	v.as("boris").ask(200, "POST", teamReports+"/"+id+"/release", release("publish", 1, 0))
	v.as("vera")
	made := v.ask(201, "POST", path, ask(nil))
	var view r.ScheduleView
	if e := json.Unmarshal([]byte(made), &view); e != nil {
		t.Fatal(e)
	}
	want := r.ScheduledReport{ID: id, Space: "team", Name: "应收账龄", Parameters: []r.ScheduledParameter{{ID: "company", Label: "公司", Values: []string{"company_demo"}}, {ID: "as_of", Label: "时点", Relative: "yesterday"}}}
	if view.Report == nil || r.Digest(*view.Report) != r.Digest(want) || strings.Contains(made, `"query"`) || strings.Contains(made, `"as_of":`) {
		t.Fatal(made)
	}
	const value = "company_secret"
	parameters := func(all ...map[string]any) func(map[string]any, map[string]any) {
		all = append([]map[string]any{}, all...)
		return func(_, report map[string]any) { report["parameters"] = all }
	}
	company := map[string]any{"id": "company", "values": []string{"company_demo"}}
	for name, c := range map[string]struct {
		change func(in, report map[string]any)
		status int
		want   string
	}{
		"nothing for a required one":                 {parameters(), 400, `{"detail":{"reason":"REQUIRED","entry":"parameters.company"},"error":"INVALID_REQUEST"}`},
		"one that is not there":                      {parameters(company, map[string]any{"id": "customer", "values": []string{value}}), 400, `{"detail":{"reason":"UNKNOWN","entry":"parameters.customer"},"error":"INVALID_REQUEST"}`},
		"a value off the list":                       {parameters(company, map[string]any{"id": "bucket", "values": []string{value}}), 400, `{"detail":{"reason":"VALUE","entry":"parameters.bucket"},"error":"INVALID_REQUEST"}`},
		"a query too":                                {func(in, _ map[string]any) { in["query"] = contractsim.FinancialQuery() }, 400, `{"error":"INVALID_REQUEST"}`},
		"a rule for as_of":                           {func(in, _ map[string]any) { in["as_of"] = "run_date" }, 400, `{"error":"INVALID_REQUEST"}`},
		"a name of its own":                          {func(_, report map[string]any) { report["name"] = "x" }, 400, `{"error":"INVALID_REQUEST"}`},
		"another space":                              {func(_, report map[string]any) { report["space"] = "tenant" }, 400, `{"error":"INVALID_REQUEST"}`},
		"neither":                                    {func(in, _ map[string]any) { delete(in, "report") }, 400, `{"error":"INVALID_REQUEST"}`},
		"a report that is not there":                 {func(_, report map[string]any) { report["id"] = strings.Repeat("0", 32) }, 404, `{"error":"NOT_FOUND"}`},
		"one of one's own by the id of a shared one": {func(_, report map[string]any) { delete(report, "space") }, 404, `{"error":"NOT_FOUND"}`},
	} {
		if b := v.ask(c.status, "POST", path, ask(c.change)); b != c.want {
			t.Errorf("%s: %s", name, b)
		}
	}
	if b := v.ask(200, "GET", path, nil); !strings.Contains(b, `"name":"应收账龄"`) || strings.Count(b, `"schedule_id"`) != 1 {
		t.Fatal(b)
	}
	if b := v.ask(200, "POST", path+"/"+view.ID+"/pause", nil); !strings.Contains(b, `"state":"paused"`) || !strings.Contains(b, `"name":"应收账龄"`) {
		t.Fatal(b)
	}
	// Withdrawn meanwhile: a paused schedule is not started again on a report that is not there for its owner.
	v.as("boris").ask(200, "POST", teamReports+"/"+id+"/release", release("withdraw", 0, 1))
	v.as("vera").ask(404, "POST", path+"/"+view.ID+"/resume", nil)
	v.as("boris").ask(200, "POST", teamReports+"/"+id+"/release", release("publish", 1, 2))
	v.as("vera").ask(200, "POST", path+"/"+view.ID+"/resume", nil)
}
