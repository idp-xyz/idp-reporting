package integration_test

// Prints (S32-A, docs/S32A_SCOPE.md, ADR 0034) on both stores, and migration 023.

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"idp.local/reporting/adapters/contractsim"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/postgres"
)

// stampPrinter prints the stamp: a page for each document.
type stampPrinter struct{}

func (stampPrinter) Print(_ context.Context, req r.PrintRequest) (r.IssueResult, error) {
	return r.IssueResult{PDF: []byte("%PDF-1.7 " + req.Stamp), Pages: len(req.Print.Documents)}, nil
}

// printsOfARun is the retention contract's part for a print: its file goes with the others, the job stays and says what was printed, and the
// key is that print's for as long as the job is kept.
func printsOfARun(t *testing.T, h *retention) {
	ctx := context.Background()
	grace := time.Hour
	run := r.ReportRun{ID: strings.Repeat("ab", 16), Version: 2, Space: "team", Name: "波次拣货单", Parameters: []r.ReportParameter{{ID: "company", Label: "公司", Values: []string{"company_demo"}}}}
	j, e := h.s.SubmitReportRun(ctx, h.p, contractsim.FinancialQuery(), run, "run")
	if e != nil {
		t.Fatal(e)
	}
	h.run()
	if j, e = h.s.Job(ctx, h.p, j.ID); e != nil || j.State != "succeeded" {
		t.Fatalf("%+v %v", j, e)
	}
	print := r.DocumentPrint{TemplateID: strings.Repeat("cd", 16), TemplateVersion: 4, Template: `{"schema":"2.0"}`, Documents: []int{0, 2}}
	v, e := h.s.SubmitPrint(ctx, h.p, j.SnapshotID, print, "print")
	if e != nil {
		t.Fatal(e)
	}
	again, e := h.s.SubmitPrint(ctx, h.p, j.SnapshotID, print, "print")
	if e != nil || again.ID != v.ID {
		t.Fatalf("the same print again: %+v %v", again, e)
	}
	h.run()
	want := r.PrintSummary{TemplateID: print.TemplateID, TemplateVersion: 4, Documents: 2}
	if v, e = h.s.Job(ctx, h.p, v.ID); e != nil || v.State != "succeeded" || v.Print == nil || *v.Print != want || !reflect.DeepEqual(*v.Report, run) {
		t.Fatalf("%+v %v", v, e)
	}
	file, e := h.s.Download(ctx, h.p, v.ArtifactID)
	if e != nil || !strings.HasPrefix(string(file.Content), "%PDF-1.7 PRINTED ") || !strings.HasSuffix(string(file.Content), " - "+v.ID) {
		t.Fatalf("%s %v", file.Content, e)
	}
	if kept := h.job(v.ID).Print; kept == nil || !reflect.DeepEqual(kept.Documents, []int{0, 2}) || kept.Template != print.Template {
		t.Fatalf("the store has %+v", kept)
	}
	h.age(readLife + 2*grace)
	if res := h.sweep(r.SweepOptions{Grace: grace}); !sameCounts(res, counts(1, 1, 2)) {
		t.Fatal(res)
	}
	if v, e = h.s.Job(ctx, h.p, v.ID); e != nil || !v.Expired || v.Print == nil || *v.Print != want || v.Report == nil || v.Report.Name != run.Name || v.Report.Parameters != nil {
		t.Fatalf("after its results are gone: %+v %v", v, e)
	}
	if all, e := h.s.Jobs(ctx, h.p, r.JobListing{Limit: 10, Kind: "export"}); e != nil || len(all) != 1 || all[0].Print == nil {
		t.Fatalf("%+v %v", all, e)
	}
}

// migrationReportPrints is migration 023: the audit admits the action of a print, and the way back is refused while there is something of
// prints that a binary older than the step cannot read.
func migrationReportPrints(t *testing.T, admin *pgxpool.Pool) {
	ctx := context.Background()
	v, known := stepNamed(t, "report_prints")
	restoreFixture(t, admin)
	dropSchema(t, admin)
	if e := postgres.Up(ctx, admin, v-1, "test"); e != nil {
		t.Fatal(e)
	}
	if e := postgres.InitProfile(ctx, admin, postgres.ProfileFixture); e != nil {
		t.Fatal(e)
	}
	before := catalog(t, admin)
	if before != committedCatalog(t, v-1, before, false) {
		t.Fatalf("the store at version %d does not have its committed catalog", v-1)
	}
	event := func(action string) error {
		_, e := admin.Exec(ctx, "INSERT INTO reporting_s01.audit_events(id,tenant,issuer,subject,at,action,object_kind,object_id,outcome) VALUES($1,'t','i','s',now(),$2,'export',$1,'succeeded')", r.NewID(), action)
		return e
	}
	if e := event("report.print"); sqlState(e) != "23514" {
		t.Fatalf("before the step the audit admits report.print: %v", e)
	}
	if e := event("export.submit"); e != nil {
		t.Fatal(e)
	}
	st := must(postgres.Status(ctx, admin))
	if plan, e := postgres.Plan(st, v, postgres.Upward); e != nil || len(plan) != 1 || plan[0] != fmt.Sprintf("up   %03d report_prints", v) {
		t.Fatal(plan, e)
	}
	if e := postgres.Up(ctx, admin, v, "test"); e != nil {
		t.Fatal(e)
	}
	if st = must(postgres.Status(ctx, admin)); st.Current() != v || len(st.Problems) != 0 || st.Applied[v-1].Checksum != known[v-1].Checksum {
		t.Fatalf("%+v", st)
	}
	at := catalog(t, admin)
	if at != committedCatalog(t, v, at, true) {
		t.Fatalf("the catalog at version %d differs from its committed catalog:\n%s", v, at)
	}
	// The step changes one line: what the action may be.
	changed := []string{}
	for _, line := range strings.Split(at, "\n") {
		if !strings.Contains(before, line+"\n") {
			changed = append(changed, line)
		}
	}
	if len(changed) != 1 || !strings.HasPrefix(changed[0], "constraint reporting_s01.audit_events audit_events_action_check CHECK ") || !strings.Contains(changed[0], "'issue.cancel'::text, 'report.print'::text") || strings.Count(at, "\n") != strings.Count(before, "\n") {
		t.Fatalf("the step changed:\n%s", strings.Join(changed, "\n"))
	}
	if e := event("report.reprint"); sqlState(e) != "23514" {
		t.Fatalf("the audit admits an action nobody knows: %v", e)
	}
	refusedDown := func(says string) {
		t.Helper()
		if e := postgres.Down(ctx, admin, v-1, "test", false); !errors.Is(e, r.ErrDenied) || !strings.Contains(e.Error(), says) {
			t.Fatalf("down: %v, want it refused for %q", e, says)
		}
		if catalog(t, admin) != at {
			t.Fatal("a refused down changed the store")
		}
	}
	if e := event("report.print"); e != nil {
		t.Fatal(e)
	}
	refusedDown("1 of the audit's events of prints, and the use of 0 print jobs")
	if _, e := admin.Exec(ctx, "DELETE FROM reporting_s01.audit_events WHERE action='report.print'"); e != nil {
		t.Fatal(e)
	}
	for id, data := range map[string]string{"print": `{"ID":"print","Print":{"Documents":[0]}}`, "export": `{"ID":"export"}`} {
		if _, e := admin.Exec(ctx, `INSERT INTO reporting_s01.jobs(id,tenant,integration,issuer,subject,kind,state,idem_key,request_hash,source_expires_at,data,data_sha256)
VALUES($1,'t','i','x','y','export','queued',$1,'h',now(),$2::jsonb,encode(sha256(convert_to($2::jsonb::text,'UTF8')),'hex'))`, id, data); e != nil {
			t.Fatal(e)
		}
	}
	refusedDown("0 of the audit's events of prints, and the use of 1 print jobs")
	if e := event("report.print"); e != nil {
		t.Fatal(e)
	}
	// Accepted: the catalog of the version before, without the events of prints; every other row stays.
	if e := postgres.Down(ctx, admin, v-1, "test", true); e != nil {
		t.Fatal(e)
	}
	if catalog(t, admin) != before || count(t, admin, "SELECT count(*) FROM reporting_s01.audit_events") != 1 || count(t, admin, "SELECT count(*) FROM reporting_s01.jobs") != 2 {
		t.Fatal("the accepted down lost more than the events of prints, or left another catalog")
	}
	if _, e := admin.Exec(ctx, "DELETE FROM reporting_s01.jobs WHERE id='print'"); e != nil {
		t.Fatal(e)
	}
	if e := postgres.Up(ctx, admin, v, "test"); e != nil {
		t.Fatal(e)
	}
	// With nothing of prints the way back needs no acceptance.
	if e := postgres.Down(ctx, admin, v-1, "test", false); e != nil {
		t.Fatal("a down with no print needs no acceptance:", e)
	}
}
