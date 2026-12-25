package integration_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/postgres"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ending is how a run ends in these tests; a schedule that has none keeps its run open.
type ending struct{ state, delivery string }

// roundOfRuns makes every active schedule due, starts their runs and ends those that have an ending. It returns the runs by schedule.
func roundOfRuns(t *testing.T, h scheduleHarness, endings map[string]ending) map[string]r.ScheduleRun {
	t.Helper()
	ctx := context.Background()
	h.makeDue(t)
	if _, e := h.store.StartDueRuns(ctx, 200); e != nil {
		t.Fatal(e)
	}
	claims, e := h.store.ClaimRuns(ctx, r.RunLease, 200)
	if e != nil {
		t.Fatal(e)
	}
	out := map[string]r.ScheduleRun{}
	for _, c := range claims {
		how, ok := endings[c.Run.ScheduleID]
		if !r.RunOpen(c.Run.State) {
			continue // its delivery is owed
		}
		out[c.Run.ScheduleID] = c.Run
		if ok {
			run := c.Run
			run.State, run.Delivery = how.state, how.delivery
			if e := h.store.UpdateRun(ctx, c, run, 0); e != nil {
				t.Fatal(e)
			}
		}
	}
	return out
}

// S16-C: which runs of scheduled reports and which deleted schedules the sweep deletes, and which it never does, the same on both stores.
func runRetentionOfRuns(t *testing.T, h scheduleHarness) {
	const keep, day = 30 * 24 * time.Hour, 24 * time.Hour
	ctx := context.Background()
	repo := h.store.(r.Repository)
	a, b := r.Identity{Tenant: "t", Issuer: "i", Subject: "a"}, r.Identity{Tenant: "u", Issuer: "i", Subject: "b"}
	schedule := func(i r.Identity, key string) string {
		t.Helper()
		v, e := h.store.CreateSchedule(ctx, scheduleOf(i, key), 20)
		if e != nil {
			t.Fatal(e)
		}
		return v.ID
	}
	set := func(i r.Identity, id, state string) {
		t.Helper()
		if _, e := h.store.SetScheduleState(ctx, i, id, state); e != nil {
			t.Fatal(e)
		}
	}
	sweep := func(o r.SweepOptions, runs, schedules int) r.SweepResult {
		t.Helper()
		res, e := repo.Sweep(ctx, o)
		if e != nil || res.Runs != runs || res.Schedules != schedules || res.Artifacts+res.Snapshots+res.Jobs != 0 {
			t.Fatalf("%+v: %+v %v, want %d runs and %d schedules", o, res, e, runs, schedules)
		}
		return res
	}
	listed := func(i r.Identity, id string, want ...r.ScheduleRun) {
		t.Helper()
		got, e := h.store.ScheduleRuns(ctx, i, id, r.ScheduleListing{Limit: 20})
		if e != nil || len(got) != len(want) {
			t.Fatalf("%d runs left, want %d: %v", len(got), len(want), e)
		}
		for n := range want {
			if got[n].ID != want[n].ID {
				t.Fatalf("run %d is %+v, want %s", n, got[n], want[n].ID)
			}
		}
	}
	live, paused, alone, gone, never := schedule(a, "live"), schedule(a, "paused"), schedule(a, "alone"), schedule(a, "gone"), schedule(a, "never")
	owed, opened, idle := schedule(b, "owed"), schedule(b, "opened"), schedule(b, "idle")
	set(a, never, r.ScheduleDeleted)
	set(b, idle, r.SchedulePaused) // it never runs, and it stays: only a deleted schedule goes
	first := roundOfRuns(t, h, map[string]ending{live: {r.RunSucceeded, r.DeliveryDelivered}, paused: {r.RunRefused, r.DeliveryNone}, alone: {r.RunCancelled, r.DeliveryNone},
		gone: {r.RunFailed, r.DeliveryFailed}, owed: {r.RunSucceeded, r.DeliveryPending}, opened: {r.RunSucceeded, r.DeliveryDelivered}})
	set(a, alone, r.SchedulePaused)
	set(b, owed, r.ScheduleDeleted)
	second := roundOfRuns(t, h, map[string]ending{live: {r.RunFailed, r.DeliveryNone}, paused: {r.RunSucceeded, r.DeliveryDelivered}, gone: {r.RunSucceeded, r.DeliveryDelivered}})
	set(a, paused, r.SchedulePaused)
	set(a, gone, r.ScheduleDeleted)
	third := roundOfRuns(t, h, map[string]ending{live: {r.RunSucceeded, r.DeliveryDelivered}})
	if len(first) != 6 || len(second) != 4 || len(third) < 1 || third[live].ID == "" {
		t.Fatalf("the runs of the rounds: %d %d %d", len(first), len(second), len(third))
	}
	// Within the retention nothing goes, whatever its state.
	sweep(r.SweepOptions{RunRetention: keep}, 0, 0)
	h.age(t, 26*day)
	sweep(r.SweepOptions{RunRetention: keep, DryRun: true}, 0, 0)
	sweep(r.SweepOptions{RunRetention: keep}, 0, 0)
	// Past it, the default of 90 days still keeps everything.
	h.age(t, 5*day)
	sweep(r.SweepOptions{}, 0, 0)
	// A deleted schedule holds its key until it goes.
	if _, e := h.store.CreateSchedule(ctx, scheduleOf(a, "gone"), 20); !errors.Is(e, r.ErrNotFound) && !errors.Is(e, r.ErrConflict) {
		t.Fatalf("the key of a deleted schedule: %v", e)
	}
	// live's first two runs, paused's first, both of the deleted schedule, and the ended one before an open run; the deleted schedule, and
	// the one that never ran. Not the newest run of a schedule that is there, not an open run, not one whose delivery is owed.
	if dry := sweep(r.SweepOptions{RunRetention: keep, DryRun: true}, 6, 2); !dry.DryRun || dry.Batches != 0 {
		t.Fatal(dry)
	}
	listed(a, live, third[live], second[live], first[live])
	if res := sweep(r.SweepOptions{RunRetention: keep, Batch: 4}, 6, 2); res.Batches != 3 {
		t.Fatalf("%d batches, want the runs in two and the schedules in one", res.Batches)
	}
	listed(a, live, third[live])
	listed(a, paused, second[paused])
	listed(a, alone, first[alone])
	listed(a, gone)
	listed(b, owed, first[owed])
	listed(b, opened, second[opened])
	if page, e := h.store.ScheduleRuns(ctx, a, live, r.ScheduleListing{Limit: 20, Before: first[live].ID}); e != nil || len(page) != 0 {
		t.Fatalf("a page before a deleted run: %+v %v", page, e)
	}
	if again := schedule(a, "gone"); again == gone {
		t.Fatal("the key gave back the deleted schedule")
	}
	sweep(r.SweepOptions{RunRetention: keep}, 0, 0)
	// Once the delivery is settled the run goes, and its deleted schedule with it.
	h.expireLeases(t)
	for _, c := range mustClaim(t, h.store) {
		if c.Run.ScheduleID == owed {
			run := c.Run
			run.Delivery, run.Attempts = r.DeliveryFailed, 1
			if e := h.store.UpdateRun(ctx, c, run, 0); e != nil {
				t.Fatal(e)
			}
		}
	}
	sweep(r.SweepOptions{RunRetention: keep, DryRun: true}, 1, 1)
	sweep(r.SweepOptions{RunRetention: keep}, 1, 1)
	listed(b, owed)
	listed(b, opened, second[opened])
	for _, x := range []struct {
		who r.Identity
		id  string
	}{{a, live}, {a, paused}, {a, alone}, {b, opened}, {b, idle}} {
		if _, e := h.store.Schedule(ctx, x.who, x.id); e != nil {
			t.Fatalf("a schedule that is not deleted went with the sweep: %v", e)
		}
	}
}

// Several sweeps at once delete every row once.
func concurrentRunSweeps(t *testing.T, h scheduleHarness) {
	const schedules, rounds, sweepers = 12, 3, 4
	ctx := context.Background()
	i := r.Identity{Tenant: "t", Issuer: "i", Subject: "a"}
	endings := map[string]ending{}
	var ids []string
	for n := range schedules {
		v, e := h.store.CreateSchedule(ctx, scheduleOf(i, fmt.Sprint("k", n)), schedules)
		if e != nil {
			t.Fatal(e)
		}
		ids = append(ids, v.ID)
		endings[v.ID] = ending{r.RunSucceeded, r.DeliveryDelivered}
	}
	for range rounds {
		roundOfRuns(t, h, endings)
	}
	for _, id := range ids[:schedules/2] {
		if _, e := h.store.SetScheduleState(ctx, i, id, r.ScheduleDeleted); e != nil {
			t.Fatal(e)
		}
	}
	h.age(t, 100*24*time.Hour)
	var wg sync.WaitGroup
	results, errs := make([]r.SweepResult, sweepers), make([]error, sweepers)
	for n := range sweepers {
		wg.Go(func() { results[n], errs[n] = h.store.(r.Repository).Sweep(ctx, r.SweepOptions{Batch: 2}) })
	}
	wg.Wait()
	// A sweep passes over a row another holds, so what they leave together one more takes.
	last, e := h.store.(r.Repository).Sweep(ctx, r.SweepOptions{})
	total := last
	for n := range sweepers {
		e = errors.Join(e, errs[n])
		total.Runs += results[n].Runs
		total.Schedules += results[n].Schedules
	}
	if want := schedules*rounds - schedules/2; e != nil || total.Runs != want || total.Schedules != schedules/2 {
		t.Fatalf("%d runs and %d schedules deleted, want %d and %d: %v", total.Runs, total.Schedules, want, schedules/2, e)
	}
}

// seedRunsForPlans fills the tables for the plans of the sweep's statements (sweepPlans): 40,000 runs of 200 schedules over 83 days, a tenth of
// the schedules deleted.
func seedRunsForPlans(t *testing.T, admin *pgxpool.Pool) {
	t.Helper()
	const seed = `
INSERT INTO reporting_s01.schedules(id,tenant,integration,issuer,subject,idem_key,request_hash,state,data,data_sha256,next_run_at,created_at,updated_at)
SELECT md5('s'||s), 'plan', 'p', 'i', 'u'||s, 'k', repeat('0',64), CASE WHEN s % 10 = 0 THEN 'deleted' ELSE 'active' END, '{}', repeat('0',64),
 CASE WHEN s % 10 = 0 THEN NULL ELSE now() + interval '1 day' END, now() - interval '200 days', now() - s * interval '1 hour'
FROM generate_series(1,200) s;
INSERT INTO reporting_s01.schedule_runs(id,schedule_id,tenant,integration,issuer,subject,due_at,state,data,data_sha256,delivery,created_at,finished_at)
SELECT md5('r'||s||'/'||d), md5('s'||s), 'plan', 'p', 'i', 'u'||s, now() - d * interval '10 hours', 'succeeded', '{}', repeat('0',64), 'delivered',
 now() - d * interval '10 hours', now() - d * interval '10 hours' + interval '1 minute'
FROM generate_series(1,200) s, generate_series(1,200) d;
ANALYZE reporting_s01.schedules; ANALYZE reporting_s01.schedule_runs`
	if _, e := admin.Exec(context.Background(), seed); e != nil {
		t.Fatal(e)
	}
}

// migrationRunRetention is the step 027: two counts in the ledger and two indexes, back and forth, refusing to forget what was deleted.
func migrationRunRetention(t *testing.T, admin *pgxpool.Pool) {
	ctx := context.Background()
	v, known := stepNamed(t, "run_retention")
	restoreFixture(t, admin)
	dropSchema(t, admin)
	if e := errors.Join(postgres.Up(ctx, admin, v-1, "test"), postgres.InitProfile(ctx, admin, postgres.ProfileFixture)); e != nil {
		t.Fatal(e)
	}
	before := catalog(t, admin)
	if before != committedCatalog(t, v-1, before, false) {
		t.Fatalf("the store at version %d does not have its committed catalog", v-1)
	}
	// What is there stays: the step deletes nothing, however old a run is, and an earlier sweep counts none.
	if _, e := admin.Exec(ctx, `INSERT INTO reporting_s01.sweeps(dry_run,complete,grace_seconds,batch,artifacts,snapshots,jobs,batches) VALUES(false,true,1,1,0,0,0,0);
INSERT INTO reporting_s01.schedules(id,tenant,integration,issuer,subject,idem_key,request_hash,state,data,data_sha256,updated_at) VALUES(repeat('a',32),'t','p','i','s','k',repeat('0',64),'deleted','{}',repeat('0',64),now()-interval '900 days');
INSERT INTO reporting_s01.schedule_runs(id,schedule_id,tenant,integration,issuer,subject,due_at,state,data,data_sha256,finished_at) VALUES(repeat('b',32),repeat('a',32),'t','p','i','s',now(),'succeeded','{}',repeat('0',64),now()-interval '900 days')`); e != nil {
		t.Fatal(e)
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
	if n := count(t, admin, "SELECT count(*) FROM reporting_s01.schedule_runs"); n != 1 {
		t.Fatal("the step deleted a run")
	}
	if n := count(t, admin, "SELECT count(*) FROM reporting_s01.sweeps WHERE runs=0 AND schedules=0"); n != 1 {
		t.Fatal("an earlier sweep does not count none")
	}
	for _, column := range []string{"runs", "schedules"} {
		if _, e := admin.Exec(ctx, "UPDATE reporting_s01.sweeps SET "+column+"=-1"); sqlState(e) != "23514" {
			t.Errorf("%s below nothing: %v", column, e)
		}
	}
	if v != postgres.LatestVersion() {
		return // a sweep needs the latest version; the way back below is then a later step's to try
	}
	if res, e := postgres.Sweep(ctx, admin, r.SweepOptions{}); e != nil || res.Runs != 1 || res.Schedules != 1 {
		t.Fatal("the first sweep after the step", res, e)
	}
	if n := count(t, admin, "SELECT count(*) FROM reporting_s01.sweeps WHERE runs=1 AND schedules=1"); n != 1 {
		t.Fatal("the ledger does not count them")
	}
	if e := postgres.Down(ctx, admin, v-1, "test", false); !errors.Is(e, r.ErrDenied) || !strings.Contains(e.Error(), "deleted schedules 1 sweeps deleted") {
		t.Fatal("the way down with counts:", e)
	}
	if catalog(t, admin) != at {
		t.Fatal("a refused down changed the store")
	}
	if e := postgres.Down(ctx, admin, v-1, "test", true); e != nil || catalog(t, admin) != before {
		t.Fatal("the accepted down did not give back the catalog of before:", e)
	}
	if e := errors.Join(postgres.Up(ctx, admin, v, "test"), postgres.Down(ctx, admin, v-1, "test", false), postgres.Up(ctx, admin, 0, "test")); e != nil {
		t.Fatal("with nothing counted the way back needs no acceptance:", e)
	}
}
