package reports_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/export/xlsx"
	"idp.local/reporting/layouts"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/reports"
	"idp.local/reporting/storage/memory"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// scheduled is a service, its reports and the scheduler over them, on one clock; the reader is a viewer, and what the shared space holds was
// saved and published by two colleagues.
type scheduled struct {
	t         *testing.T
	clock     *clock
	store     *memory.Store
	service   *r.Service
	source    reports.Scheduled
	schedules *r.Schedules
	p         r.Principal
}

func newScheduled(t *testing.T) *scheduled {
	t.Helper()
	// 09:00 on the 9th in Shanghai.
	w := &scheduled{t: t, clock: &clock{t: time.Date(2026, 11, 9, 1, 0, 0, 0, time.UTC)}, p: contractsim.DemoPrincipal()}
	w.p.Roles = []string{r.RoleViewer}
	w.store = memory.New(w.clock.now)
	sim := contractsim.Financial()
	sim.SetClock(w.clock.now)
	sim.Grant(contractsim.DemoOwner(w.p, contractsim.FinanceIntegration), contractsim.DefaultGrant())
	var e error
	w.service, e = r.NewService(r.Config{Repository: w.store, Connections: []r.Connection{{Tenant: w.p.Tenant, Integration: contractsim.FinanceIntegration, SourceTenant: "tenant_a", Adapter: sim}}, CursorKey: []byte("01234567890123456789012345678901"), Writer: xlsx.Writer{}, Now: w.clock.now})
	if e != nil {
		t.Fatal(e)
	}
	w.source = reports.Scheduled{Store: w.store, Catalog: w.service.Catalog}
	w.schedules = w.over(w.source)
	return w
}

func (w *scheduled) over(source r.ReportSource) *r.Schedules {
	w.t.Helper()
	s, e := r.NewSchedules(w.service, r.ScheduleOptions{Store: w.store, Reports: source, Audit: w.store, Resolve: func(i r.Identity) (r.Principal, bool) { return w.p, i == w.p.Identity }})
	if e != nil {
		w.t.Fatal(e)
	}
	return s
}

func (w *scheduled) save(owner r.Identity, id string, expected int, d reports.Document) reports.Entry {
	w.t.Helper()
	saver := ""
	if owner.IsTeam() {
		saver = strings.Repeat("a", 64)
	}
	v, e := w.store.SaveReport(context.Background(), owner, saver, id, expected, d)
	if e != nil {
		w.t.Fatal(e)
	}
	return v
}

func (w *scheduled) release(id, action string, version, expected int) {
	w.t.Helper()
	if _, e := w.store.ReleaseReport(context.Background(), r.TeamOf(w.p.Identity), strings.Repeat("b", 64), id, action, version, expected); e != nil {
		w.t.Fatal(e)
	}
}

// pass lets the scheduler and the workers go on until nothing waits.
func (w *scheduled) pass() {
	w.t.Helper()
	for range 4 {
		if _, e := w.schedules.Tick(context.Background()); e != nil {
			w.t.Fatal(e)
		}
		for {
			ran, e := w.service.RunOne(context.Background())
			if e != nil {
				w.t.Fatal(e)
			}
			if !ran {
				break
			}
		}
		w.clock.advance(r.RunRecheck)
	}
}

func (w *scheduled) runs(id string) []r.RunView {
	w.t.Helper()
	v, e := w.schedules.Runs(context.Background(), w.p, id, r.ScheduleListing{Limit: 100})
	if e != nil {
		w.t.Fatal(e)
	}
	return v
}

// aging is the receivables at a date the reader chooses, today unless they do, of the companies they name, in one bucket or all.
func aging() reports.Document {
	return reports.Document{Schema: "1.0", Name: "应收账龄",
		Binding: layouts.Binding{Integration: contractsim.FinanceIntegration, Dataset: contractsim.FinancialQuery().Dataset},
		Parameters: []reports.Parameter{
			{ID: "company", Label: "公司", Required: true, Target: reports.Target{Kind: "companies"}},
			{ID: "as_of", Label: "时点", Required: true, Target: reports.Target{Kind: "as_of"}, Default: &reports.Value{Relative: "today"}},
			{ID: "bucket", Label: "账龄段", Target: reports.Target{Kind: "filter", Field: "aging.bucket", Operator: "in"}, Default: &reports.Value{Values: []string{"current"}}},
		},
		Presentations: []reports.Presentation{{Kind: "table", Table: &reports.Table{Columns: []layouts.Column{{ID: "customer.id", Align: "left"}, {ID: "ar.open_balance", Align: "right"}}}}},
		Formats:       []string{"xlsx"}}
}

func daily(id, space string, parameters ...r.ScheduledParameter) r.ScheduleInput {
	return r.ScheduleInput{Name: "应收日报", Report: &r.ScheduledReport{ID: id, Space: space, Parameters: parameters}, Format: "xlsx",
		Recurrence: r.Recurrence{Frequency: "daily", At: "08:00", Timezone: "Asia/Shanghai"}}
}

var company = r.ScheduledParameter{ID: "company", Values: []string{"company_demo"}}

// S28-E, the task: a viewer schedules a published report once and has its file every morning, of the version published by then, with the
// dates of that morning.
func TestAScheduleRunsTheVersionPublishedAtItsOccurrence(t *testing.T) {
	ctx := context.Background()
	w := newScheduled(t)
	team := r.TeamOf(w.p.Identity)
	id := w.save(team, "", 0, aging()).ID
	w.release(id, "publish", 1, 0)

	// The bucket is left out on purpose, although the report has a default for it.
	made, e := w.schedules.Create(ctx, w.p, daily(id, "team", company, r.ScheduledParameter{ID: "as_of", Relative: "yesterday"}, r.ScheduledParameter{ID: "bucket"}), "k")
	if e != nil {
		t.Fatal(e)
	}
	want := &r.ScheduledReport{ID: id, Space: "team", Name: "应收账龄", Parameters: []r.ScheduledParameter{
		{ID: "company", Label: "公司", Values: []string{"company_demo"}}, {ID: "as_of", Label: "时点", Relative: "yesterday"}, {ID: "bucket", Label: "账龄段"}}}
	if !reflect.DeepEqual(made.Report, want) || made.Query != nil || made.AsOf != "" || made.Integration != contractsim.FinanceIntegration || made.NextRunAt != "2026-11-10T00:00:00Z" {
		t.Fatalf("%+v %+v", made, made.Report)
	}

	// The server comes back late, on the 11th: the occurrence is still the 10th at 08:00, and its yesterday the 9th.
	w.clock.advance(41 * time.Hour)
	w.pass()
	run := w.runs(made.ID)[0]
	if run.State != r.RunSucceeded || run.DueAt != "2026-11-10T00:00:00Z" || run.AsOf != "2026-11-09" || run.ArtifactID == "" || run.Report == nil || run.Report.Version != 1 || run.Report.Space != "team" ||
		!reflect.DeepEqual(run.Report.Parameters, []r.ReportParameter{{ID: "company", Label: "公司", Values: []string{"company_demo"}}, {ID: "as_of", Label: "时点", Values: []string{"2026-11-09"}}}) {
		t.Fatalf("%+v %+v", run, run.Report)
	}
	rows, e := w.service.Rows(ctx, w.p, run.SnapshotID, 100, "")
	if e != nil || len(rows.Rows) != 3 {
		t.Fatalf("%d rows, %v", len(rows.Rows), e)
	}
	export, e := w.store.Job(ctx, w.p.Identity, run.ExportJob)
	if e != nil || export.Presentation == nil || export.Presentation.Title != "应收账龄" || export.Report == nil || export.Report.Version != 1 {
		t.Fatalf("the file is not the report's table: %+v %v", export, e)
	}

	// Another version is published; a third is only saved. The next morning runs the second.
	next := aging()
	next.Name, next.Parameters[2].Label = "应收账龄（新）", "区间"
	w.save(team, id, 1, next)
	w.release(id, "publish", 2, 1)
	next.Name = "草稿"
	w.save(team, id, 2, next)
	w.clock.advance(24 * time.Hour)
	w.pass()
	runs := w.runs(made.ID)
	if len(runs) != 2 || runs[0].State != r.RunSucceeded || runs[0].AsOf != "2026-11-10" || runs[0].Report.Version != 2 || runs[0].Report.Name != "应收账龄（新）" || runs[1].Report.Version != 1 {
		t.Fatalf("%+v", runs)
	}
	// The schedule says what it was made from.
	if got, e := w.schedules.Get(ctx, w.p, made.ID); e != nil || !reflect.DeepEqual(got.Report, want) {
		t.Fatalf("%+v %v", got.Report, e)
	}
}

// A report that cannot be run as the schedule asks ends the run refused, with a code that says why, and the schedule stays.
func TestARunOfAReportThatChangedIsRefusedAndTheScheduleStays(t *testing.T) {
	ctx := context.Background()
	type change func(w *scheduled, team r.Identity, id string)
	publish := func(change func(*reports.Document)) change {
		return func(w *scheduled, team r.Identity, id string) {
			d := aging()
			change(&d)
			w.save(team, id, 1, d)
			w.release(id, "publish", 2, 1)
		}
	}
	for name, c := range map[string]struct {
		change change
		code   string
	}{
		"withdrawn": {func(w *scheduled, _ r.Identity, id string) { w.release(id, "withdraw", 0, 1) }, "REPORT_WITHDRAWN"},
		"deleted": {func(w *scheduled, team r.Identity, id string) {
			w.release(id, "withdraw", 0, 1)
			if e := w.store.DeleteReport(ctx, team, id); e != nil {
				w.t.Fatal(e)
			}
		}, "REPORT_WITHDRAWN"},
		"a parameter the schedule lacks": {publish(func(d *reports.Document) { d.Parameters[2].Required, d.Parameters[2].Default = true, nil }), "REPORT_PARAMETERS_CHANGED"},
		// Left out in silence, the file would hold more than its reader asked for.
		"a parameter that is gone": {publish(func(d *reports.Document) {
			d.Parameters = slices.Delete(d.Parameters, 0, 1)
			d.Fixed.Companies = []string{"company_demo"}
		}), "REPORT_PARAMETERS_CHANGED"},
		"a value it does not take": {publish(func(d *reports.Document) {
			d.Parameters[0] = reports.Parameter{ID: "company", Label: "区间", Target: reports.Target{Kind: "filter", Field: "aging.bucket", Operator: "in"}}
			d.Parameters = d.Parameters[:2]
			d.Fixed.Companies = []string{"company_demo"}
		}), "REPORT_PARAMETERS_CHANGED"},
		"the file":                  {publish(func(d *reports.Document) { d.Formats = nil }), "REPORT_FORMAT_REMOVED"},
		"a dataset it does not fit": {publish(func(d *reports.Document) { d.Parameters[2].Target.Field = "aging.none" }), "REPORT_DOES_NOT_FIT"},
		"a dataset the owner lacks": {publish(func(d *reports.Document) { d.Binding.Dataset.Version = "9.0.0" }), "AUTH_SCOPE_DENIED"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newScheduled(t)
			team := r.TeamOf(w.p.Identity)
			id := w.save(team, "", 0, aging()).ID
			w.release(id, "publish", 1, 0)
			made, e := w.schedules.Create(ctx, w.p, daily(id, "team", company), "k")
			if e != nil {
				t.Fatal(e)
			}
			c.change(w, team, id)
			w.clock.advance(23 * time.Hour)
			w.pass()
			run := w.runs(made.ID)[0]
			if run.State != r.RunRefused || run.ErrorCode != c.code || run.SnapshotJob != "" || run.Report != nil {
				t.Fatalf("%+v", run)
			}
			if got, e := w.schedules.Get(ctx, w.p, made.ID); e != nil || got.State != r.ScheduleActive || got.NextRunAt != "2026-11-11T00:00:00Z" {
				t.Fatalf("%+v %v", got, e)
			}
			// Paused, it is not resumed while its report cannot be run as it asks.
			if _, e := w.schedules.SetState(ctx, w.p, made.ID, r.SchedulePaused); e != nil {
				t.Fatal(e)
			}
			if _, e := w.schedules.SetState(ctx, w.p, made.ID, r.ScheduleActive); e == nil {
				t.Fatal("resumed")
			}
			events, e := w.store.Events(ctx, w.p.Identity, false, 10, "")
			if e != nil || len(events) != 1 || events[0].Outcome != "refused" || events[0].Code != c.code {
				t.Fatalf("%+v %v", events, e)
			}
		})
	}
}

// One's own report is run in its latest version, published or not, as a run by hand is; nobody else's is there to schedule.
func TestOnesOwnReportIsScheduledInItsLatestVersion(t *testing.T) {
	ctx := context.Background()
	w := newScheduled(t)
	id := w.save(w.p.Identity, "", 0, aging()).ID
	in := daily(id, "", company)
	in.Format = ""
	made, e := w.schedules.Create(ctx, w.p, in, "k")
	if e != nil {
		t.Fatal(e)
	}
	w.save(w.p.Identity, id, 1, aging())
	w.clock.advance(23 * time.Hour)
	w.pass()
	run := w.runs(made.ID)[0]
	// Without a value the parameters take their defaults: the day of the occurrence, and one bucket.
	if run.State != r.RunSucceeded || run.Report.Version != 2 || run.Report.Space != "" || run.AsOf != "2026-11-10" || run.ExportJob != "" || len(run.Report.Parameters) != 3 {
		t.Fatalf("%+v %+v", run, run.Report)
	}
	for space, of := range map[string]string{"team": id, "": strings.Repeat("0", 32)} {
		if _, e := w.schedules.Create(ctx, w.p, daily(of, space, company), "k-"+space+of); !errors.Is(e, r.ErrNotFound) {
			t.Fatalf("%q: %v", space, e)
		}
	}
}

func TestAScheduleOfAReportIsAskedWhole(t *testing.T) {
	ctx := context.Background()
	w := newScheduled(t)
	id := w.save(r.TeamOf(w.p.Identity), "", 0, aging()).ID
	w.release(id, "publish", 1, 0)
	for name, c := range map[string]struct {
		change func(*r.ScheduleInput)
		want   error
		detail string
	}{
		"a query beside it":       {func(in *r.ScheduleInput) { in.Query = contractsim.FinancialQuery() }, r.ErrInvalid, ""},
		"an as_of rule":           {func(in *r.ScheduleInput) { in.AsOf = r.AsOfRunDate }, r.ErrInvalid, ""},
		"a name given":            {func(in *r.ScheduleInput) { in.Report.Name = "x" }, r.ErrInvalid, ""},
		"a label given":           {func(in *r.ScheduleInput) { in.Report.Parameters[0].Label = "x" }, r.ErrInvalid, ""},
		"another space":           {func(in *r.ScheduleInput) { in.Report.Space = "all" }, r.ErrInvalid, ""},
		"no id":                   {func(in *r.ScheduleInput) { in.Report.ID = "x" }, r.ErrInvalid, ""},
		"two values for one":      {func(in *r.ScheduleInput) { in.Report.Parameters = append(in.Report.Parameters, company) }, r.ErrInvalid, ""},
		"a value and a relative":  {func(in *r.ScheduleInput) { in.Report.Parameters[0].Relative = "today" }, r.ErrInvalid, ""},
		"without what it needs":   {func(in *r.ScheduleInput) { in.Report.Parameters = nil }, r.ErrInvalid, "REQUIRED parameters.company"},
		"a parameter it has not":  {func(in *r.ScheduleInput) { in.Report.Parameters[0].ID = "region" }, r.ErrInvalid, "UNKNOWN parameters.region"},
		"a file it does not have": {func(in *r.ScheduleInput) { in.Format = "pdf" }, r.ErrUnsupported, ""},
	} {
		in := daily(id, "team", r.ScheduledParameter{ID: "company", Values: []string{"company_demo"}})
		c.change(&in)
		_, e := w.schedules.Create(ctx, w.p, in, "k")
		if !errors.Is(e, c.want) {
			t.Errorf("%s: %v", name, e)
			continue
		}
		if c.detail != "" && refusal(t, e) != c.detail {
			t.Errorf("%s: %s", name, refusal(t, e))
		}
	}
	if list, _ := w.schedules.List(ctx, w.p, r.ScheduleListing{Limit: 10}); len(list) != 0 {
		t.Fatalf("%+v", list)
	}
	// The same request again is the same schedule, also after the report was renamed; without the reports there is no schedule of one.
	first, e := w.schedules.Create(ctx, w.p, daily(id, "team", company), "k")
	if e != nil {
		t.Fatal(e)
	}
	renamed := aging()
	renamed.Name = "另一个名字"
	w.save(r.TeamOf(w.p.Identity), id, 1, renamed)
	w.release(id, "publish", 2, 1)
	if again, e := w.schedules.Create(ctx, w.p, daily(id, "team", company), "k"); e != nil || again.ID != first.ID || again.Report.Name != "应收账龄" {
		t.Fatalf("%+v %v", again, e)
	}
	if _, e := w.over(nil).Create(ctx, w.p, daily(id, "team", company), "k2"); !errors.Is(e, r.ErrUnsupported) {
		t.Fatal(e)
	}
}

// taken publishes a version between the scheduler's submission and the record of it, as when a server stops there.
type taken struct {
	r.ReportSource
	after func()
}

func (s *taken) Plan(ctx context.Context, p r.Principal, of r.ScheduledReport, format string, at time.Time) (r.ReportPlan, error) {
	plan, e := s.ReportSource.Plan(ctx, p, of, format, at)
	if s.after != nil {
		f := s.after
		s.after = nil
		defer f()
	}
	return plan, e
}

// A run that another scheduler takes over after its snapshot was submitted, and after another version was published, goes on.
func TestARunTakenOverAfterAPublicationIsNotRefusedForItsKey(t *testing.T) {
	ctx := context.Background()
	w := newScheduled(t)
	team := r.TeamOf(w.p.Identity)
	id := w.save(team, "", 0, aging()).ID
	w.release(id, "publish", 1, 0)
	source := &taken{ReportSource: w.source}
	first := w.over(source)
	made, e := first.Create(ctx, w.p, daily(id, "team", company), "k")
	if e != nil {
		t.Fatal(e)
	}
	w.clock.advance(23 * time.Hour)
	// The lease runs out inside the advance: the update is refused, and the job is there.
	source.after = func() {
		w.clock.advance(r.RunLease + time.Second)
		w.save(team, id, 1, aging())
		w.release(id, "publish", 2, 1)
	}
	if res, e := first.Tick(ctx); e != nil || res.Lost != 1 {
		t.Fatalf("%+v %v", res, e)
	}
	w.pass()
	if run := w.runs(made.ID)[0]; run.State != r.RunSucceeded || run.Report.Version != 2 {
		t.Fatalf("%+v", run)
	}
}
