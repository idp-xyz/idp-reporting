package integration_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"idp.local/reporting/layouts"
	"idp.local/reporting/privatedocs"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/reports"
	"idp.local/reporting/storage/memory"
	"idp.local/reporting/storage/postgres"
)

func reportOf(name, folder string) reports.Document {
	return reports.Document{Schema: "1.0", Name: name, Folder: folder, Description: "说明 " + name,
		Binding:       layouts.Binding{Integration: "finance-contract-demo", Dataset: r.Ref{ID: "receivables.aging", Version: "1.0.0"}},
		Parameters:    []reports.Parameter{{ID: "company", Label: "公司", Required: true, Target: reports.Target{Kind: "companies"}}},
		Fixed:         reports.Fixed{AsOf: &reports.Value{Relative: "last_month_end"}},
		Presentations: []reports.Presentation{{Kind: "table", Table: &reports.Table{Columns: []layouts.Column{{ID: "customer.id", Align: "left"}}}}},
		Formats:       []string{"xlsx"}}
}

// S28-A: the store of reports, the same on the memory and the PostgreSQL stores: versions one after the other, one space's reports only,
// releases against the revision the caller saw, another person's approval in the shared space, and deletion.
func runReportContract(t *testing.T, s reports.Store) {
	ctx := context.Background()
	a := r.Identity{Tenant: "t", Issuer: "i", Subject: "a"}
	b := r.Identity{Tenant: "t", Issuer: "i", Subject: "b"}
	first, e := s.SaveReport(ctx, a, "", "", 0, reportOf("应收", "财务"))
	if e != nil || !layouts.ValidID(first.ID) || first.Version != 1 || first.SavedAt.IsZero() || first.SavedBy != "" {
		t.Fatalf("%+v %v", first, e)
	}
	changed := reportOf("应收账龄", "")
	changed.Binding.Dataset.Version = "2.0.0"
	second, e := s.SaveReport(ctx, a, "", first.ID, 1, changed)
	if e != nil || second.ID != first.ID || second.Version != 2 {
		t.Fatalf("%+v %v", second, e)
	}
	read := func(owner r.Identity, id string, version int, want string) {
		t.Helper()
		v, e := s.Report(ctx, owner, id, version)
		if e != nil || v.Report.Name != want || version != 0 && v.Version != version || r.Digest(v.Report) == "" {
			t.Fatalf("version %d: %+v %v", version, v, e)
		}
	}
	read(a, first.ID, 1, "应收")
	read(a, first.ID, 2, "应收账龄")
	read(a, first.ID, 0, "应收账龄")
	if v, _ := s.Report(ctx, a, first.ID, 1); r.Digest(v.Report) != r.Digest(reportOf("应收", "财务")) {
		t.Fatalf("the version is not what was saved: %+v", v.Report)
	}
	// What a store answers is the caller's own: changing it changes nothing kept.
	v, _ := s.Report(ctx, a, first.ID, 1)
	v.Report.Parameters[0].Label, v.Report.Presentations[0].Table.Columns[0].ID = "x", "y"
	if v, _ = s.Report(ctx, a, first.ID, 1); v.Report.Parameters[0].Label != "公司" || v.Report.Presentations[0].Table.Columns[0].ID != "customer.id" {
		t.Fatal("a caller changed a kept version")
	}
	refuse := func(what string, want, e error) {
		t.Helper()
		if !errors.Is(e, want) {
			t.Fatalf("%s: %v, want %v", what, e, want)
		}
	}
	_, e = s.SaveReport(ctx, a, "", first.ID, 1, changed)
	refuse("a save on an older version", r.ErrConflict, e)
	other := reportOf("x", "")
	other.Binding.Dataset.ID = "another"
	_, e = s.SaveReport(ctx, a, "", first.ID, 2, other)
	refuse("a version of another dataset", r.ErrInvalid, e)
	other = reportOf("x", "")
	other.Binding.Integration = "another"
	_, e = s.SaveReport(ctx, a, "", first.ID, 2, other)
	refuse("a version of another product", r.ErrInvalid, e)
	_, e = s.SaveReport(ctx, a, "", "", 1, changed)
	refuse("a new report after a version", r.ErrInvalid, e)
	_, e = s.SaveReport(ctx, a, "", first.ID, 0, changed)
	refuse("a report again as new", r.ErrInvalid, e)
	bad := reportOf("x", "")
	bad.Presentations = nil
	_, e = s.SaveReport(ctx, a, "", "", 0, bad)
	refuse("a report of no presentation", r.ErrInvalid, e)
	_, e = s.Report(ctx, a, first.ID, 3)
	refuse("a version that is not there", r.ErrNotFound, e)
	_, e = s.PublishedReport(ctx, a, first.ID)
	refuse("nothing published", r.ErrNotFound, e)

	// Another person of the tenant has none of it.
	_, e = s.Report(ctx, b, first.ID, 1)
	refuse("another's report", r.ErrNotFound, e)
	_, e = s.SaveReport(ctx, b, "", first.ID, 2, changed)
	refuse("a save of another's report", r.ErrNotFound, e)
	_, e = s.ReportRelease(ctx, b, first.ID)
	refuse("another's release", r.ErrNotFound, e)
	_, e = s.ReleaseReport(ctx, b, "", first.ID, reports.Publish, 1, 0)
	refuse("a publication of another's report", r.ErrNotFound, e)
	refuse("a deletion of another's report", r.ErrNotFound, s.DeleteReport(ctx, b, first.ID))
	if all, e := s.Reports(ctx, b, false); e != nil || len(all) != 0 {
		t.Fatal("another's listing", all, e)
	}

	// Releases: against the revision seen, of a version that is there.
	state, e := s.ReportRelease(ctx, a, first.ID)
	if e != nil || state.Revision != 0 || state.PublishedVersion != 0 || state.History == nil || len(state.History) != 0 {
		t.Fatalf("%+v %v", state, e)
	}
	_, e = s.ReleaseReport(ctx, a, "", first.ID, reports.Withdraw, 0, 0)
	refuse("a withdrawal of nothing", r.ErrInvalid, e)
	_, e = s.ReleaseReport(ctx, a, "", first.ID, reports.Publish, 3, 0)
	refuse("a publication of no version", r.ErrInvalid, e)
	_, e = s.ReleaseReport(ctx, a, "", first.ID, "archive", 1, 0)
	refuse("an unknown action", r.ErrInvalid, e)
	if state, e = s.ReleaseReport(ctx, a, "", first.ID, reports.Publish, 1, 0); e != nil || state.Revision != 1 || state.PublishedVersion != 1 {
		t.Fatalf("%+v %v", state, e)
	}
	_, e = s.ReleaseReport(ctx, a, "", first.ID, reports.Publish, 2, 0)
	refuse("a publication on an older revision", r.ErrConflict, e)
	if v, e := s.PublishedReport(ctx, a, first.ID); e != nil || v.Version != 1 || v.Report.Name != "应收" {
		t.Fatalf("%+v %v", v, e)
	}
	refuse("a deletion of a published report", r.ErrConflict, s.DeleteReport(ctx, a, first.ID))
	drafts, e := s.Reports(ctx, a, false)
	if e != nil || len(drafts) != 1 || drafts[0].Name != "应收账龄" || drafts[0].Version != 2 || drafts[0].Latest != 2 || drafts[0].PublishedVersion != 1 || drafts[0].Revision != 1 || drafts[0].Binding.Dataset.Version != "2.0.0" || drafts[0].SavedAt.IsZero() {
		t.Fatalf("%+v %v", drafts, e)
	}
	offered, e := s.Reports(ctx, a, true)
	if e != nil || len(offered) != 1 || offered[0].Name != "应收" || offered[0].Folder != "财务" || offered[0].Description != "说明 应收" || offered[0].Version != 1 || offered[0].Latest != 2 || offered[0].Binding.Dataset.Version != "1.0.0" {
		t.Fatalf("%+v %v", offered, e)
	}
	if state, e = s.ReleaseReport(ctx, a, "", first.ID, reports.Withdraw, 0, 1); e != nil || state.Revision != 2 || state.PublishedVersion != 0 || len(state.History) != 2 || state.History[0].Action != "publish" || state.History[0].Version != 1 || state.History[1].Action != "withdraw" || state.History[1].Version != 0 || state.History[1].At.IsZero() {
		t.Fatalf("%+v %v", state, e)
	}
	if offered, _ = s.Reports(ctx, a, true); len(offered) != 0 {
		t.Fatalf("a withdrawn report is offered: %+v", offered)
	}

	// The shared space is an owner of its own: whoever saved a version does not approve it.
	team, anna, boris := r.TeamOf(a), r.ActorDigest(a), r.ActorDigest(b)
	shared, e := s.SaveReport(ctx, team, anna, "", 0, reportOf("团队", "运营"))
	if e != nil || shared.SavedBy != anna {
		t.Fatalf("%+v %v", shared, e)
	}
	_, e = s.ReleaseReport(ctx, team, anna, shared.ID, reports.Publish, 1, 0)
	refuse("one's own approval", privatedocs.ErrApprovalRequired, e)
	if state, e = s.ReleaseReport(ctx, team, boris, shared.ID, reports.Publish, 1, 0); e != nil || state.PublishedVersion != 1 {
		t.Fatalf("%+v %v", state, e)
	}
	if _, e = s.ReleaseReport(ctx, team, anna, shared.ID, reports.Withdraw, 0, 1); e != nil {
		t.Fatal("a withdrawal needs no second person:", e)
	}
	nobody, e := s.SaveReport(ctx, team, "", "", 0, reportOf("无人", ""))
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.ReleaseReport(ctx, team, boris, nobody.ID, reports.Publish, 1, 0)
	refuse("a version nobody is said to have saved", privatedocs.ErrApprovalRequired, e)
	if _, e = s.Report(ctx, a, shared.ID, 1); !errors.Is(e, r.ErrNotFound) {
		t.Fatal("the shared space's report is a person's own", e)
	}
	third, e := s.SaveReport(ctx, team, anna, "", 0, reportOf("库存", "仓储"))
	if e != nil {
		t.Fatal(e)
	}
	if all, _ := s.Reports(ctx, team, false); len(all) != 3 || all[0].ID != third.ID && all[0].ID != shared.ID || all[2].ID != nobody.ID {
		t.Fatalf("the listing is not by folder and name, those without a folder last: %+v", all)
	}

	// A deleted report is gone from every answer.
	if e = s.DeleteReport(ctx, a, first.ID); e != nil {
		t.Fatal(e)
	}
	_, e = s.Report(ctx, a, first.ID, 0)
	refuse("a deleted report", r.ErrNotFound, e)
	_, e = s.SaveReport(ctx, a, "", first.ID, 2, changed)
	refuse("a version of a deleted report", r.ErrNotFound, e)
	_, e = s.ReportRelease(ctx, a, first.ID)
	refuse("the release of a deleted report", r.ErrNotFound, e)
	refuse("a deletion twice", r.ErrNotFound, s.DeleteReport(ctx, a, first.ID))
	if all, _ := s.Reports(ctx, a, false); len(all) != 0 {
		t.Fatalf("%+v", all)
	}
	// The versions of one report are bounded.
	many, e := s.SaveReport(ctx, b, "", "", 0, reportOf("many", ""))
	if e != nil {
		t.Fatal(e)
	}
	for n := 1; n < reports.MaxVersions; n++ {
		if _, e = s.SaveReport(ctx, b, "", many.ID, n, reportOf("many", "")); e != nil {
			t.Fatal(n, e)
		}
	}
	_, e = s.SaveReport(ctx, b, "", many.ID, reports.MaxVersions, reportOf("many", ""))
	refuse("a version too many", r.ErrBudget, e)

	// Of several saves on one version and several releases on one revision, one takes.
	for what, act := range map[string]func(n int) error{
		"save": func(int) error {
			_, e := s.SaveReport(ctx, team, anna, third.ID, 1, reportOf("库存", "仓储"))
			return e
		},
		"release": func(int) error {
			_, e := s.ReleaseReport(ctx, team, boris, third.ID, reports.Publish, 1, 0)
			return e
		},
	} {
		var wg sync.WaitGroup
		errs := make([]error, 8)
		for n := range errs {
			wg.Add(1)
			go func() { defer wg.Done(); errs[n] = act(n) }()
		}
		wg.Wait()
		taken := 0
		for _, e := range errs {
			if e == nil {
				taken++
			} else if !errors.Is(e, r.ErrConflict) {
				t.Fatalf("%s: %v", what, e)
			}
		}
		if taken != 1 {
			t.Fatalf("%d of %d concurrent %ss took", taken, len(errs), what)
		}
	}
}

func TestMemoryReportContract(t *testing.T) { runReportContract(t, memory.New(time.Now)) }

func TestPostgresReportContract(t *testing.T) {
	dsn := os.Getenv("REPORTING_S01_TEST_DSN")
	if dsn == "" {
		if os.Getenv("REPORTING_S01_REQUIRE_PG") == "1" {
			t.Fatal("required real PostgreSQL DSN missing")
		}
		t.Skip("real PostgreSQL gate not run; use scripts/run_pg16_vm.py or REPORTING_S01_TEST_DSN")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	store, e := postgres.Open(ctx, dsn, true)
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	admin := fixtureAdmin(t)
	reset := func(t *testing.T) {
		if e := store.ResetFixture(ctx); e != nil {
			t.Fatal(e)
		}
	}
	t.Run("contract", func(t *testing.T) { reset(t); runReportContract(t, store) })
	owner := r.Identity{Tenant: "t", Issuer: "i", Subject: "a"}
	t.Run("a_space_holds_a_thousand_reports_and_deleted_ones_do_not_count", func(t *testing.T) {
		reset(t)
		if _, e := admin.Exec(ctx, `INSERT INTO reporting_s01.reports(tenant,issuer,subject,id,integration,dataset_id,latest,state)
SELECT 't','i','a',lpad(to_hex(n),32,'0'),'p','d',1,CASE WHEN n>999 THEN 'deleted' ELSE 'active' END FROM generate_series(1,1200) n`); e != nil {
			t.Fatal(e)
		}
		if _, e := store.SaveReport(ctx, owner, "", "", 0, reportOf("last", "")); e != nil {
			t.Fatal(e)
		}
		if _, e := store.SaveReport(ctx, owner, "", "", 0, reportOf("over", "")); !errors.Is(e, r.ErrBudget) {
			t.Fatal(e)
		}
	})
	t.Run("a_row_that_does_not_match_its_digest_or_its_listing_is_an_integrity_failure", func(t *testing.T) {
		for _, change := range []string{`data = jsonb_set(data, '{name}', '"another"')`, `name = 'another'`, `dataset_version = '9'`} {
			reset(t)
			v, e := store.SaveReport(ctx, owner, "", "", 0, reportOf("one", ""))
			if e != nil {
				t.Fatal(e)
			}
			if _, e = admin.Exec(ctx, "UPDATE reporting_s01.report_versions SET "+change); e != nil {
				t.Fatal(e)
			}
			if _, e = store.Report(ctx, owner, v.ID, 1); !errors.Is(e, r.ErrIntegrity) {
				t.Fatalf("%s: %v", change, e)
			}
		}
		reset(t)
		v, _ := store.SaveReport(ctx, owner, "", "", 0, reportOf("one", ""))
		if _, e := admin.Exec(ctx, "UPDATE reporting_s01.reports SET published=1"); e != nil {
			t.Fatal(e)
		}
		if _, e := store.ReportRelease(ctx, owner, v.ID); !errors.Is(e, r.ErrIntegrity) {
			t.Fatal("a publication without its release:", e)
		}
	})
}

// reports, report_versions and report_releases (017), as the application role: the whole contract under the policies; without a context and in
// the worker scope nothing is seen; a version is inserted only for a report of one's own space; and neither a version nor a release is
// updated, nor anything deleted.
func (w *rlsWorld) reports(t *testing.T) {
	ctx := context.Background()
	clean := func() {
		_, _ = w.admin.Exec(context.Background(), "DELETE FROM reporting_s01.report_releases; DELETE FROM reporting_s01.report_versions; DELETE FROM reporting_s01.reports")
	}
	clean()
	t.Cleanup(clean)
	runReportContract(t, w.store)
	a := r.Identity{Tenant: "t", Issuer: "i", Subject: "a"}
	b := r.Identity{Tenant: "t", Issuer: "i", Subject: "b"}
	for _, table := range []string{"reports", "report_versions", "report_releases"} {
		all, mine := count(t, w.admin, "SELECT count(*) FROM reporting_s01."+table), count(t, w.admin, "SELECT count(*) FROM reporting_s01."+table+" WHERE subject='a'")
		if mine == 0 || all <= mine {
			t.Fatalf("the contract left %d rows of %s, %d of them one person's", all, table, mine)
		}
		if n := count(t, w.app, "SELECT count(*) FROM reporting_s01."+table); n != 0 {
			t.Fatalf("without a context the application role sees %d rows of %s", n, table)
		}
		inTx(t, w.app, [][2]string{{"reporting.scope", "worker"}}, func(tx pgx.Tx) {
			if n := count(t, tx, "SELECT count(*) FROM reporting_s01."+table); n != 0 {
				t.Fatalf("the worker scope sees %d rows of %s", n, table)
			}
		})
		inTx(t, w.app, settingsOf(a), func(tx pgx.Tx) {
			if n := count(t, tx, "SELECT count(*) FROM reporting_s01."+table); n != mine {
				t.Fatalf("a person sees %d rows of %s, want %d", n, table, mine)
			}
		})
		inTx(t, w.app, settingsOf(a), func(tx pgx.Tx) {
			if _, e := tx.Exec(ctx, "DELETE FROM reporting_s01."+table); e == nil {
				t.Fatalf("the application role deleted from %s", table)
			}
		})
		if table != "reports" {
			inTx(t, w.app, settingsOf(a), func(tx pgx.Tx) {
				if _, e := tx.Exec(ctx, "UPDATE reporting_s01."+table+" SET version=version"); e == nil {
					t.Fatalf("the application role updated %s", table)
				}
			})
		}
	}
	var theirs string
	if e := w.admin.QueryRow(ctx, "SELECT id FROM reporting_s01.reports WHERE subject='b' LIMIT 1").Scan(&theirs); e != nil {
		t.Fatal(e)
	}
	for what, args := range map[string][]any{"as its owner": {b.Tenant, b.Issuer, b.Subject}, "as oneself": {a.Tenant, a.Issuer, a.Subject}} {
		inTx(t, w.app, settingsOf(a), func(tx pgx.Tx) {
			_, e := tx.Exec(ctx, `INSERT INTO reporting_s01.report_releases(tenant,issuer,subject,report_id,revision,action,version) VALUES($1,$2,$3,$4,1,'publish',1)`, append(args, theirs)...)
			if !isRLS(e) {
				t.Fatalf("a release of another's report was inserted %s: %v", what, e)
			}
		})
	}
}

// migrationReports qualifies the step 017: the tables, their policies and the audit's kind; rows of before are kept; the way down is refused
// while there are reports, and gives back the catalog of before.
func migrationReports(t *testing.T, admin *pgxpool.Pool) {
	ctx := context.Background()
	step, _ := stepNamed(t, "reports")
	dropSchema(t, admin)
	if e := postgres.Up(ctx, admin, step-1, "test"); e != nil {
		t.Fatal(e)
	}
	if e := postgres.InitProfile(ctx, admin, postgres.ProfileFixture); e != nil {
		t.Fatal(e)
	}
	before := catalog(t, admin)
	if want, e := os.ReadFile(fmt.Sprintf("testdata/catalog_%03d.txt", step-1)); e != nil || string(want) != before {
		t.Fatalf("the store at version %d does not have its catalog (%v)", step-1, e)
	}
	event := func(id, kind string) error {
		_, e := admin.Exec(ctx, `INSERT INTO reporting_s01.audit_events (id, tenant, issuer, subject, action, object_kind, object_id, outcome) VALUES ($1,'t','i','s','design.change',$2,'','succeeded')`, strings.Repeat(id, 32), kind)
		return e
	}
	if e := errors.Join(event("1", "layout")); e != nil {
		t.Fatal(e)
	}
	if e := event("2", "report"); sqlState(e) != "23514" {
		t.Fatalf("before the step the audit admits a report: %v", e)
	}
	if e := postgres.Up(ctx, admin, step, "test"); e != nil {
		t.Fatal(e)
	}
	after := catalog(t, admin)
	file := fmt.Sprintf("testdata/catalog_%03d.txt", step)
	if os.Getenv("REPORTING_WRITE_CATALOG") == "1" {
		if e := os.WriteFile(file, []byte(after), 0o644); e != nil {
			t.Fatal(e)
		}
	}
	if want, e := os.ReadFile(file); e != nil || string(want) != after {
		t.Fatalf("the catalog at version %d differs from %s (%v):\n%s", step, file, e, after)
	}
	for _, want := range []string{
		"rowsecurity reports enabled=true", "rowsecurity report_versions enabled=true", "rowsecurity report_releases enabled=true",
		"policy reports identity ALL permissive=PERMISSIVE roles={public}",
		"policy report_versions identity SELECT", "policy report_versions report_owner INSERT",
		"policy report_releases identity SELECT", "policy report_releases report_owner INSERT",
	} {
		if !strings.Contains(after, want) {
			t.Errorf("the catalog does not say %q", want)
		}
	}
	for _, line := range strings.Split(after, "\n") {
		if strings.HasPrefix(line, "policy report") && strings.Contains(line, " worker ") {
			t.Errorf("a worker's policy on the reports: %s", line)
		}
	}
	if e := event("3", "report"); e != nil {
		t.Fatal(e)
	}
	// The tables hold what they say, as their owner writes them, whom no policy stops.
	id := strings.Repeat("ab", 16)
	insert := `INSERT INTO reporting_s01.reports(id,tenant,issuer,subject,integration,dataset_id,latest,published,state) VALUES($1,'t','i','s','p','d',$2,$3,$4)`
	for _, bad := range [][]any{{id, 0, 0, "active"}, {id, 51, 0, "active"}, {id, 1, 2, "active"}, {id, 1, 1, "deleted"}, {id, 1, 0, "archived"}, {"x", 1, 0, "active"}} {
		if _, e := admin.Exec(ctx, insert, bad...); sqlState(e) != "23514" {
			t.Errorf("%v was taken: %v", bad, e)
		}
	}
	if _, e := admin.Exec(ctx, insert, id, 1, 1, "active"); e != nil {
		t.Fatal(e)
	}
	release := `INSERT INTO reporting_s01.report_releases(report_id,revision,tenant,issuer,subject,action,version) VALUES($1,$2,'t','i','s',$3,$4)`
	for _, bad := range [][]any{{id, 1, "publish", 0}, {id, 1, "withdraw", 1}, {id, 0, "publish", 1}, {id, 1, "archive", 1}} {
		if _, e := admin.Exec(ctx, release, bad...); sqlState(e) != "23514" {
			t.Errorf("%v was taken: %v", bad, e)
		}
	}
	if e := postgres.Down(ctx, admin, step-1, "test", false); !errors.Is(e, r.ErrDenied) || !strings.Contains(e.Error(), "1 reports") {
		t.Fatal("the way down with a report:", e)
	}
	if e := postgres.Down(ctx, admin, step-1, "test", true); e != nil {
		t.Fatal(e)
	}
	if got := catalog(t, admin); got != before {
		t.Fatalf("the way down did not give back the catalog of before:\n%s", got)
	}
	var kinds []string
	rows, _ := admin.Query(ctx, "SELECT object_kind FROM reporting_s01.audit_events")
	kinds, e := pgx.CollectRows(rows, pgx.RowTo[string])
	if e != nil || !slices.Equal(kinds, []string{"layout"}) {
		t.Fatal("the audit after the way down:", kinds, e)
	}
	if e := postgres.Up(ctx, admin, 0, "test"); e != nil {
		t.Fatal(e)
	}
}
