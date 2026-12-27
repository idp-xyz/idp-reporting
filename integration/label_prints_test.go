package integration_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/postgres"
)

// migrationLabelPrints is migration 028: the audit admits the action of a label's print, and the way back is refused while there are any.
func migrationLabelPrints(t *testing.T, admin *pgxpool.Pool) {
	ctx := context.Background()
	v, known := stepNamed(t, "label_prints")
	restoreFixture(t, admin)
	dropSchema(t, admin)
	if e := errors.Join(postgres.Up(ctx, admin, v-1, "test"), postgres.InitProfile(ctx, admin, postgres.ProfileFixture)); e != nil {
		t.Fatal(e)
	}
	before := catalog(t, admin)
	if before != committedCatalog(t, v-1, before, false) {
		t.Fatalf("the store at version %d does not have its committed catalog", v-1)
	}
	event := func(action string) error {
		_, e := admin.Exec(ctx, "INSERT INTO reporting_s01.audit_events(id,tenant,issuer,subject,at,action,object_kind,object_id,outcome) VALUES($1,'t','i','s',now(),$2,'label','job-1','succeeded')", r.NewID(), action)
		return e
	}
	if e := event("label.print"); sqlState(e) != "23514" {
		t.Fatalf("before the step the audit admits label.print: %v", e)
	}
	if e := event("design.release"); e != nil {
		t.Fatal(e)
	}
	if plan, e := postgres.Plan(must(postgres.Status(ctx, admin)), v, postgres.Upward); e != nil || len(plan) != 1 || plan[0] != fmt.Sprintf("up   %03d label_prints", v) {
		t.Fatal(plan, e)
	}
	if e := postgres.Up(ctx, admin, v, "test"); e != nil {
		t.Fatal(e)
	}
	if st := must(postgres.Status(ctx, admin)); st.Current() != v || len(st.Problems) != 0 || st.Applied[v-1].Checksum != known[v-1].Checksum {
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
	if len(changed) != 1 || !strings.HasPrefix(changed[0], "constraint reporting_s01.audit_events audit_events_action_check CHECK ") || !strings.Contains(changed[0], "'report.print'::text, 'label.print'::text") || strings.Count(at, "\n") != strings.Count(before, "\n") {
		t.Fatalf("the step changed:\n%s", strings.Join(changed, "\n"))
	}
	if e := event("label.reprint"); sqlState(e) != "23514" {
		t.Fatalf("the audit admits an action nobody knows: %v", e)
	}
	if e := event("label.print"); e != nil {
		t.Fatal(e)
	}
	if e := postgres.Down(ctx, admin, v-1, "test", false); !errors.Is(e, r.ErrDenied) || !strings.Contains(e.Error(), "1 of the audit's events of label prints") {
		t.Fatal("the way down with a print:", e)
	}
	if catalog(t, admin) != at {
		t.Fatal("a refused down changed the store")
	}
	if e := postgres.Down(ctx, admin, v-1, "test", true); e != nil {
		t.Fatal(e)
	}
	if got := catalog(t, admin); got != before {
		t.Fatalf("the way down did not give back the catalog of before:\n%s", got)
	}
	if n := count(t, admin, "SELECT count(*) FROM reporting_s01.audit_events"); n != 1 {
		t.Errorf("%d events are left, want the release alone", n)
	}
	if e := postgres.Up(ctx, admin, 0, "test"); e != nil {
		t.Fatal(e)
	}
}
