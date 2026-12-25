package integration_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"idp.local/reporting/adapters/contractsim"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/memory"
	"idp.local/reporting/storage/postgres"
)

// largeJob is a snapshot job of the simulator of lines whose result may be large (rows 0: a small one).
func largeJob(owner r.Owner, key string, rows int, now time.Time) r.Job {
	q := r.Normalize(contractsim.LinesQuery())
	q.Integration = owner.Integration
	prepared := r.PreparedRead{Context: r.SourceContext{Owner: owner, SourceTenant: "tenant_a"}, Ref: r.NewID(), ScopeHandle: r.NewID(), QueryHash: r.QueryHash(q), Dataset: q.Dataset, Companies: q.Companies, Timezone: q.Timezone, Watermark: "w",
		ExpiresAt: now.Add(10 * time.Minute).UTC().Truncate(time.Microsecond), ScopeExpiresAt: now.Add(72 * time.Hour).UTC().Truncate(time.Microsecond)}
	return r.Job{ID: r.NewID(), Owner: owner, Kind: "snapshot", State: "queued", Key: key, RequestHash: r.SnapshotRequestHash(q, nil), Query: q, Prepared: prepared, Columns: lineColumns, LargeRows: rows}
}

var lineColumns = func() []r.Column {
	s := contractsim.Lines(1, 0)
	return s.Fixture().Dataset.Columns
}()

func lineRows(from, to int) [][]r.Cell {
	out := [][]r.Cell{}
	for n := from; n < to; n++ {
		out = append(out, contractsim.LineAt(n))
	}
	return out
}

func snapshotOf(j r.Job, id string, parts ...r.PartRef) r.Snapshot {
	zero := map[string]r.Cell{"line.pieces": r.Text("1"), "line.weight_kg": r.Text("1.000"), "line.charge": r.Text("1.00")}
	v := r.Snapshot{ID: id, Owner: j.Owner, Query: j.Query, Prepared: j.Prepared, ExpiresAt: j.ResultEnd(), Result: r.Result{Columns: j.Columns, Rows: [][]r.Cell{}, Totals: zero, Completeness: "complete", Issues: []string{}, Parts: parts,
		Evidence: r.Evidence{QueryHash: j.Prepared.QueryHash, SourceRef: j.Prepared.Ref, Watermark: j.Prepared.Watermark, DataClass: r.DataClassSimulator}}}
	v.SHA256 = r.Digest(v.Result)
	return v
}

// S29-A: the parts of large results, the same on the memory and the PostgreSQL stores. late moves every time of the store's jobs and parts so
// far into the past.
func runPartContract(t *testing.T, s r.Repository, now func() time.Time, late func(time.Duration)) {
	ctx := context.Background()
	ada, bob := readOwner("ada", "lines"), readOwner("bob", "lines")
	quotas := r.Quotas{JobsInFlight: 100, StoredRows: 1500}
	admit := func(o r.Owner, key string, rows int, change func(*r.Job)) r.Job {
		t.Helper()
		j := largeJob(o, key, rows, now())
		if change != nil {
			change(&j)
		}
		j, e := s.Admit(ctx, j, quotas)
		if e != nil {
			t.Fatal(e)
		}
		return j
	}
	claim := func(of func(context.Context, time.Duration) (*r.Claim, error), want string) r.Claim {
		t.Helper()
		c, e := of(ctx, 30*time.Second)
		if e != nil || (c == nil) != (want == "") || c != nil && c.Job.ID != want {
			t.Fatalf("claimed %+v (%v), want %q", c, e, want)
		}
		if c == nil {
			return r.Claim{}
		}
		return *c
	}
	put := func(c r.Claim, id string, n, from, to int) (r.PartRef, error) {
		return s.PutPart(ctx, c, r.Part{Asset: id, Number: n, Rows: lineRows(from, to)}, 30*time.Second)
	}

	// A small claim passes by the large jobs, whichever was first.
	first, second := admit(ada, "large", 5000, func(j *r.Job) { j.KeepUntil = j.Prepared.ExpiresAt.Add(time.Hour) }), admit(bob, "small", 0, nil)
	small := claim(s.ClaimSmall, second.ID)
	claim(s.ClaimSmall, "")
	c := claim(s.Claim, first.ID)
	if c.Job.LargeRows != 5000 {
		t.Fatalf("the claim says %d rows", c.Job.LargeRows)
	}
	id := r.NewID()
	one, e := put(c, id, 0, 0, 1000)
	if e != nil {
		t.Fatal(e)
	}
	two, e := put(c, id, 1, 1000, 1234)
	if e != nil || two.Rows != 234 || one.Rows != 1000 || one.SHA256 == two.SHA256 {
		t.Fatalf("%+v %+v %v", one, two, e)
	}
	if _, e = put(c, id, 1, 0, 1); !errors.Is(e, r.ErrConflict) {
		t.Error("a part twice:", e)
	}
	// What is no part of this job's result is refused before anything is written.
	for name, p := range map[string]r.Part{
		"no rows":       {Asset: id, Number: 2, Rows: [][]r.Cell{}},
		"too many rows": {Asset: id, Number: 2, Rows: lineRows(0, 1001)},
		"no snapshot":   {Asset: "x", Number: 2, Rows: lineRows(0, 1)},
		"no number":     {Asset: id, Number: -1, Rows: lineRows(0, 1)},
		"a short row":   {Asset: id, Number: 2, Rows: [][]r.Cell{contractsim.LineAt(0)[1:]}},
	} {
		if _, e = s.PutPart(ctx, c, p, 30*time.Second); !errors.Is(e, r.ErrIntegrity) {
			t.Errorf("%s: %v", name, e)
		}
	}
	if _, e = put(small, r.NewID(), 0, 0, 1); !errors.Is(e, r.ErrIntegrity) {
		t.Error("a part of a small job:", e)
	}
	// Only the claim that holds the job writes and renews.
	stale := c
	stale.Job.Generation--
	if _, e = put(stale, id, 2, 0, 1); !errors.Is(e, r.ErrLease) {
		t.Error("a claim of before:", e)
	}
	if e = s.Renew(ctx, stale, 30*time.Second); !errors.Is(e, r.ErrLease) {
		t.Error("a renewal by a claim of before:", e)
	}
	if e = s.Renew(ctx, c, time.Hour); !errors.Is(e, r.ErrInvalid) {
		t.Error("a lease of an hour:", e)
	}
	before, _ := s.Job(ctx, ada.Identity, first.ID)
	if e = s.Renew(ctx, c, 4*time.Minute); e != nil {
		t.Error(e)
	}
	if after, e := s.Job(ctx, ada.Identity, first.ID); e != nil || after.LeaseUntil.Sub(before.LeaseUntil) < 3*time.Minute || after.Generation != before.Generation {
		t.Errorf("renewed from %s to %s (%v)", before.LeaseUntil, after.LeaseUntil, e)
	}
	// The snapshot is published only as what was stored, whole and in order.
	other := two
	other.Rows--
	for name, parts := range map[string][]r.PartRef{"one missing": {one}, "one too many": {one, two, two}, "another order": {two, one}, "another part": {one, other}} {
		v := snapshotOf(c.Job, id, parts...)
		if e = s.Publish(ctx, c, r.Publication{Snapshot: &v}); !errors.Is(e, r.ErrIntegrity) {
			t.Errorf("%s: %v", name, e)
		}
	}
	v := snapshotOf(c.Job, r.NewID(), one, two)
	if e = s.Publish(ctx, c, r.Publication{Snapshot: &v}); !errors.Is(e, r.ErrIntegrity) {
		t.Error("the parts of another snapshot:", e)
	}
	v = snapshotOf(c.Job, id, one, two)
	if e = s.Publish(ctx, c, r.Publication{Snapshot: &v}); e != nil {
		t.Fatal(e)
	}
	got, e := s.Snapshot(ctx, ada.Identity, id)
	if e != nil || !reflect.DeepEqual(got.Result.Parts, v.Result.Parts) || got.SHA256 != v.SHA256 || r.Digest(got.Result) != v.SHA256 {
		t.Fatalf("%+v %v", got.Result.Parts, e)
	}
	b, e := s.Part(ctx, ada.Identity, id, 1)
	if e != nil || len(b) != two.Bytes || !strings.HasPrefix(string(b), `[["SL-0001001","2026-10-`) {
		t.Fatalf("%d bytes, %.40s %v", len(b), b, e)
	}
	for name, read := range map[string]func() ([]byte, error){
		"another person":   func() ([]byte, error) { return s.Part(ctx, bob.Identity, id, 0) },
		"a third part":     func() ([]byte, error) { return s.Part(ctx, ada.Identity, id, 2) },
		"another snapshot": func() ([]byte, error) { return s.Part(ctx, ada.Identity, r.NewID(), 0) },
	} {
		if _, e = read(); !errors.Is(e, r.ErrNotFound) {
			t.Errorf("%s: %v", name, e)
		}
	}
	if _, e = put(c, id, 2, 0, 1); !errors.Is(e, r.ErrLease) {
		t.Error("a part of a snapshot that is published:", e)
	}

	// The quota counts the rows held, of every result of the person and of nobody else, and only a job that may add to them is refused.
	third := admit(ada, "third", 5000, nil)
	c = claim(s.Claim, third.ID)
	left := r.NewID()
	if _, e = put(c, left, 0, 0, 266); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Admit(ctx, largeJob(ada, "fourth", 5000, now()), quotas); r.QuotaOf(e) != r.QuotaStoredRows {
		t.Error("with 1500 rows held:", e)
	}
	fifth := admit(ada, "a small one", 0, nil)
	sixth := admit(bob, "another's", 5000, func(j *r.Job) { j.Prepared.ExpiresAt = now().Add(2 * time.Minute).UTC().Truncate(time.Microsecond) })
	if j, e := s.Cancel(ctx, ada.Identity, third.ID); e != nil || j.State != "cancelled" {
		t.Fatal(j.State, e)
	}
	if _, e = put(c, left, 1, 0, 1); !errors.Is(e, r.ErrLease) {
		t.Error("a part of a cancelled job:", e)
	}

	// A claim that still holds its job when the read is over has lost nothing: it is denied.
	claim(s.ClaimSmall, fifth.ID)
	c = claim(s.Claim, sixth.ID)
	if e = s.Renew(ctx, c, 5*time.Minute); e != nil {
		t.Fatal(e)
	}
	late(3 * time.Minute)
	if _, e = put(c, r.NewID(), 0, 0, 1); !errors.Is(e, r.ErrDenied) {
		t.Error("a part after the read:", e)
	}
	if e = s.Renew(ctx, c, time.Minute); !errors.Is(e, r.ErrDenied) {
		t.Error("a renewal after the read:", e)
	}

	// When the read is over, what no snapshot names goes; the parts of a kept snapshot stay as long as it does.
	late(8 * time.Minute)
	if _, e = s.Part(ctx, ada.Identity, left, 0); !errors.Is(e, r.ErrNotFound) {
		t.Error("a part of a read that is over:", e)
	}
	if _, e = s.Part(ctx, ada.Identity, id, 0); e != nil {
		t.Error("a part of a kept snapshot:", e)
	}
	for _, dry := range []bool{true, false} {
		if res, e := s.Sweep(ctx, r.SweepOptions{DryRun: dry}); e != nil || res.Parts != 1 {
			t.Errorf("dry %v: %+v %v", dry, res, e)
		}
	}
	late(2 * time.Hour)
	if _, e = s.Part(ctx, ada.Identity, id, 0); !errors.Is(e, r.ErrNotFound) {
		t.Error("a part of a snapshot that is over:", e)
	}
	if res, e := s.Sweep(ctx, r.SweepOptions{}); e != nil || res.Parts != 2 {
		t.Errorf("%+v %v", res, e)
	}
}

func fileOf(j r.Job, id string, parts ...r.PartRef) r.Artifact {
	v := r.Artifact{ID: id, Owner: j.Owner, SnapshotID: j.SnapshotID, ExpiresAt: j.ResultEnd(), SHA256: r.Digest("the whole"), Query: &j.Query, Prepared: &j.Prepared, Parts: parts}
	for _, p := range parts {
		v.Size += p.Bytes
	}
	return v
}

// S29-B: the parts of a large file, the same on both stores. The file is kept for two days, and what a job left that did not finish is not.
func runFilePartContract(t *testing.T, s r.Repository, now func() time.Time, late func(time.Duration)) {
	ctx := context.Background()
	ada, bob := readOwner("ada", "lines"), readOwner("bob", "lines")
	admit := func(key string) r.Claim {
		t.Helper()
		j := largeJob(ada, key, 5000, now())
		j.Kind, j.SnapshotID, j.Columns, j.KeepUntil = "export", r.NewID(), nil, j.Prepared.ExpiresAt.Add(48*time.Hour)
		j.RequestHash = r.ExportRequestHashWithLayout(j.SnapshotID, "", "", 0)
		if _, e := s.Admit(ctx, j, r.Quotas{}); e != nil {
			t.Fatal(e)
		}
		if c, e := s.ClaimSmall(ctx, 30*time.Second); c != nil || e != nil {
			t.Fatalf("the file of a large result is a small job: %+v %v", c, e)
		}
		c, e := s.Claim(ctx, 30*time.Second)
		if e != nil || c == nil || c.Job.ID != j.ID || c.Job.LargeRows != 5000 {
			t.Fatalf("%+v %v", c, e)
		}
		return *c
	}
	put := func(c r.Claim, id string, n, rows int, b []byte) (r.PartRef, error) {
		return s.PutPart(ctx, c, r.Part{Asset: id, Number: n, File: b, FileRows: rows}, 30*time.Second)
	}
	c, id := admit("file"), r.NewID()
	whole := bytes.Repeat([]byte("PK\x03\x04 0123"), 1<<20)[:r.FilePartBytes]
	one, e := put(c, id, 0, 1234, whole)
	if e != nil || one.Rows != 1234 || one.Bytes != 4<<20 {
		t.Fatalf("%+v %v", one, e)
	}
	two, e := put(c, id, 1, 0, []byte{0, 1, 2})
	if e != nil {
		t.Fatal(e)
	}
	for name, p := range map[string]r.Part{
		"nothing":           {Asset: id, Number: 2},
		"too much":          {Asset: id, Number: 2, File: append(whole, 0)},
		"rows":              {Asset: id, Number: 2, Rows: lineRows(0, 1)},
		"rows and a file":   {Asset: id, Number: 2, Rows: lineRows(0, 1), File: whole},
		"more than it has":  {Asset: id, Number: 2, File: whole, FileRows: 5001},
		"fewer than none":   {Asset: id, Number: 2, File: whole, FileRows: -1},
		"an asset of no id": {Asset: "x", Number: 2, File: whole},
	} {
		if _, e = s.PutPart(ctx, c, p, 30*time.Second); !errors.Is(e, r.ErrIntegrity) {
			t.Errorf("%s: %v", name, e)
		}
	}
	other, longer := two, fileOf(c.Job, id, one, two)
	other.SHA256 = r.Digest("another")
	longer.Size++
	inline := fileOf(c.Job, id)
	inline.Content, inline.SHA256, inline.Parts = []byte("x"), r.BytesDigestForTests([]byte("x")), nil
	for name, v := range map[string]r.Artifact{"one missing": fileOf(c.Job, id, one), "another part": fileOf(c.Job, id, one, other), "another order": fileOf(c.Job, id, two, one), "another length": longer, "another file's": fileOf(c.Job, r.NewID(), one, two), "in its row": inline} {
		if e = s.Publish(ctx, c, r.Publication{Artifact: &v}); !errors.Is(e, r.ErrIntegrity) {
			t.Errorf("%s: %v", name, e)
		}
	}
	v := fileOf(c.Job, id, one, two)
	if e = s.Publish(ctx, c, r.Publication{Artifact: &v}); e != nil {
		t.Fatal(e)
	}
	got, e := s.Artifact(ctx, ada.Identity, id)
	if e != nil || !reflect.DeepEqual(got.Parts, v.Parts) || got.Size != 4<<20+3 || len(got.Content) != 0 {
		t.Fatalf("%+v %v", got.Parts, e)
	}
	if b, e := s.Part(ctx, ada.Identity, id, 0); e != nil || !bytes.Equal(b, whole) {
		t.Errorf("%d bytes, %v", len(b), e)
	}
	if b, e := s.Part(ctx, ada.Identity, id, 1); e != nil || !bytes.Equal(b, []byte{0, 1, 2}) {
		t.Errorf("%v, %v", b, e)
	}
	if _, e = s.Part(ctx, bob.Identity, id, 0); !errors.Is(e, r.ErrNotFound) {
		t.Error("another person:", e)
	}
	// The rows of the file count as rows held.
	if _, e = s.Admit(ctx, largeJob(ada, "more", 5000, now()), r.Quotas{StoredRows: 1234}); r.QuotaOf(e) != r.QuotaStoredRows {
		t.Error("with 1234 rows held:", e)
	}
	c, left := admit("left"), r.NewID()
	if _, e = put(c, left, 0, 1, whole); e != nil {
		t.Fatal(e)
	}
	late(16 * time.Minute)
	if _, e = s.Part(ctx, ada.Identity, left, 0); !errors.Is(e, r.ErrNotFound) {
		t.Error("a part of a file that was never finished, after its job:", e)
	}
	if _, e = s.Part(ctx, ada.Identity, id, 0); e != nil {
		t.Error("a part of the file that is kept:", e)
	}
	if res, e := s.Sweep(ctx, r.SweepOptions{}); e != nil || res.Parts != 1 {
		t.Errorf("%+v %v", res, e)
	}
	late(49 * time.Hour)
	if res, e := s.Sweep(ctx, r.SweepOptions{}); e != nil || res.Parts != 2 {
		t.Errorf("%+v %v", res, e)
	}
}

func TestMemoryPartContract(t *testing.T) {
	for _, run := range []func(*testing.T, r.Repository, func() time.Time, func(time.Duration)){runPartContract, runFilePartContract} {
		now := time.Date(2026, 12, 24, 4, 0, 0, 0, time.UTC)
		run(t, memory.New(func() time.Time { return now }), func() time.Time { return now }, func(d time.Duration) { now = now.Add(d) })
	}
}

const partsLate = `UPDATE reporting_s01.jobs SET lease_until = lease_until - $1*interval '1 microsecond', source_expires_at = source_expires_at - $1*interval '1 microsecond'`

func cleanParts(admin *pgxpool.Pool) {
	_, _ = admin.Exec(context.Background(), "DELETE FROM reporting_s01.asset_parts")
	_, _ = admin.Exec(context.Background(), "DELETE FROM reporting_s01.assets WHERE integration='lines'")
	_, _ = admin.Exec(context.Background(), "DELETE FROM reporting_s01.jobs WHERE integration='lines'")
}

func lateParts(t *testing.T, admin *pgxpool.Pool) func(time.Duration) {
	return func(d time.Duration) {
		t.Helper()
		_, e := admin.Exec(context.Background(), partsLate, d.Microseconds())
		_, e2 := admin.Exec(context.Background(), "UPDATE reporting_s01.asset_parts SET expires_at = expires_at - $1*interval '1 microsecond'", d.Microseconds())
		if e = errors.Join(e, e2); e != nil {
			t.Fatal(e)
		}
	}
}

// adminSweep is a store whose sweep is the administrator's: the application's role never deletes.
type adminSweep struct {
	r.Repository
	admin *pgxpool.Pool
}

func (s adminSweep) Sweep(ctx context.Context, o r.SweepOptions) (r.SweepResult, error) {
	return postgres.Sweep(ctx, s.admin, o)
}

func TestPostgresPartContract(t *testing.T) {
	dsn := os.Getenv("REPORTING_S01_TEST_DSN")
	if dsn == "" {
		if os.Getenv("REPORTING_S01_REQUIRE_PG") == "1" {
			t.Fatal("required real PostgreSQL DSN missing")
		}
		t.Skip("real PostgreSQL gate not run")
	}
	ctx := context.Background()
	store, e := postgres.Open(ctx, dsn, true)
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	if e = store.ResetFixture(ctx); e != nil {
		t.Fatal(e)
	}
	admin := fixtureAdmin(t)
	t.Cleanup(func() { cleanParts(admin) })
	t.Run("contract", func(t *testing.T) { runPartContract(t, store, time.Now, lateParts(t, admin)) })
	t.Run("a_stored_part_that_is_no_part_is_refused_and_never_unpacked_beyond_its_bound", func(t *testing.T) {
		cleanParts(admin)
		o := readOwner("ada", "lines")
		j, e := store.Admit(ctx, largeJob(o, "k", 5000, time.Now()), r.Quotas{})
		if e != nil {
			t.Fatal(e)
		}
		c, e := store.Claim(ctx, 30*time.Second)
		if e != nil || c == nil || c.Job.ID != j.ID {
			t.Fatal(c, e)
		}
		id := r.NewID()
		if _, e = store.PutPart(ctx, *c, r.Part{Asset: id, Rows: lineRows(0, 1000)}, 30*time.Second); e != nil {
			t.Fatal(e)
		}
		if n := count(t, admin, "SELECT length(content) FROM reporting_s01.asset_parts"); n < 1000 || n > 40000 {
			t.Errorf("a thousand lines take %d bytes", n)
		}
		// Eight megabytes of zeros, compressed: a few kilobytes that unpack to more than any part may have.
		for name, content := range map[string][]byte{"no gzip": []byte("[]"), "a bomb": bomb(t, 8<<20)} {
			if _, e = admin.Exec(ctx, "UPDATE reporting_s01.asset_parts SET content = $1", content); e != nil {
				t.Fatal(e)
			}
			if _, e = store.Part(ctx, o.Identity, id, 0); !errors.Is(e, r.ErrIntegrity) {
				t.Errorf("%s: %v", name, e)
			}
		}
	})
	t.Run("the_ledger_says_how_many_parts_a_sweep_deleted", func(t *testing.T) {
		if n := count(t, admin, "SELECT parts FROM reporting_s01.sweeps WHERE NOT dry_run ORDER BY at DESC LIMIT 1"); n != 2 {
			t.Errorf("the ledger says %d", n)
		}
	})
}

// parts (021), as the application role and the sweep role: the contract under the policies; a person sees the parts of their own results and
// nobody sees any without a context; the sweep role deletes and never inserts, the application role never deletes.
func (w *rlsWorld) parts(t *testing.T) {
	ctx := context.Background()
	// What the tests before left to be claimed is not this one's.
	if _, e := w.admin.Exec(ctx, "DELETE FROM reporting_s01.jobs WHERE state IN ('queued','running')"); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { cleanParts(w.admin) })
	runPartContract(t, adminSweep{w.store, w.sweep}, time.Now, lateParts(t, w.admin))
	cleanParts(w.admin)
	runFilePartContract(t, adminSweep{w.store, w.sweep}, time.Now, lateParts(t, w.admin))
	cleanParts(w.admin)
	ids := map[string]string{}
	for _, name := range []string{"ada", "bob"} {
		o := readOwner(name, "lines")
		if _, e := w.store.Admit(ctx, largeJob(o, "k", 5000, time.Now()), r.Quotas{}); e != nil {
			t.Fatal(e)
		}
		c, e := w.store.Claim(ctx, 30*time.Second)
		if e != nil || c == nil {
			t.Fatal(c, e)
		}
		ids[name] = r.NewID()
		if _, e = w.store.PutPart(ctx, *c, r.Part{Asset: ids[name], Rows: lineRows(0, 3)}, 30*time.Second); e != nil {
			t.Fatal(e)
		}
	}
	const all = "SELECT count(*) FROM reporting_s01.asset_parts"
	for name, pool := range map[string]*pgxpool.Pool{"application": w.app, "sweep": w.sweep} {
		if n := count(t, pool, all); n != 0 {
			t.Errorf("the %s role sees %d parts without a context", name, n)
		}
		inTx(t, pool, [][2]string{{"reporting.scope", "worker"}}, func(tx pgx.Tx) {
			if n := count(t, tx, all); n != 2 {
				t.Errorf("the %s role sees %d parts in the worker scope", name, n)
			}
			_, e := tx.Exec(ctx, "DELETE FROM reporting_s01.asset_parts")
			if (e == nil) != (name == "sweep") {
				t.Errorf("the %s role deletes: %v", name, e)
			}
		})
	}
	insert := `INSERT INTO reporting_s01.asset_parts(asset_id,number,kind,tenant,integration,issuer,subject,row_count,bytes,sha256,content,expires_at) VALUES($1,9,'snapshot','t','lines','i',$2,1,2,$3,'x',now())`
	inTx(t, w.app, settingsOf(readOwner("ada", "lines").Identity), func(tx pgx.Tx) {
		if n := count(t, tx, all); n != 1 {
			t.Errorf("a person sees %d parts", n)
		}
		if n := count(t, tx, all+" WHERE asset_id='"+ids["bob"]+"'"); n != 0 {
			t.Error("a person sees another's part")
		}
		if _, e := tx.Exec(ctx, insert, r.NewID(), "bob", r.Digest("x")); !isRLS(e) {
			t.Error("a part inserted as another's:", e)
		}
	})
	inTx(t, w.sweep, [][2]string{{"reporting.scope", "worker"}}, func(tx pgx.Tx) {
		if _, e := tx.Exec(ctx, insert, r.NewID(), "ada", r.Digest("x")); e == nil {
			t.Error("the sweep role inserted a part")
		}
	})
}

// migrationParts qualifies the step 021: the table, its bounds, its policies and the ledger's count; the way down is refused while a large
// result is in force, unless the loss is accepted, and gives back the catalog of before.
func migrationParts(t *testing.T, admin *pgxpool.Pool) {
	ctx := context.Background()
	step, _ := stepNamed(t, "asset_parts")
	dropSchema(t, admin)
	if e := errors.Join(postgres.Up(ctx, admin, step-1, "test"), postgres.InitProfile(ctx, admin, postgres.ProfileFixture)); e != nil {
		t.Fatal(e)
	}
	before := catalog(t, admin)
	if want, e := os.ReadFile(fmt.Sprintf("testdata/catalog_%03d.txt", step-1)); e != nil || string(want) != before {
		t.Fatalf("the store at version %d does not have its catalog (%v)", step-1, e)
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
	for _, want := range []string{"rowsecurity asset_parts enabled=true", "policy asset_parts identity ALL permissive=PERMISSIVE roles={public}", "policy asset_parts worker ALL permissive=PERMISSIVE roles={public}"} {
		if !strings.Contains(after, want) {
			t.Errorf("the catalog does not say %q", want)
		}
	}
	if n := count(t, admin, "SELECT count(*) FROM pg_attribute WHERE attrelid='reporting_s01.asset_parts'::regclass AND attname='content' AND attstorage='e'"); n != 1 {
		t.Error("what is compressed already would be compressed again")
	}
	insert := `INSERT INTO reporting_s01.asset_parts(asset_id,number,kind,tenant,integration,issuer,subject,row_count,bytes,sha256,content,expires_at) VALUES($1,$2,$6,'t','p','i','s',$3,$4,$5,'x',now()+interval '1 minute')`
	id, sha := r.NewID(), r.Digest("x")
	for _, bad := range [][]any{
		{"x", 0, 1, 1, sha, "snapshot"}, {id, -1, 1, 1, sha, "snapshot"}, {id, 0, 0, 1, sha, "snapshot"}, {id, 0, 1001, 1, sha, "snapshot"}, {id, 0, 1, 0, sha, "snapshot"}, {id, 0, 1, 1<<20 + 1, sha, "snapshot"}, {id, 0, 1, 1, "x", "snapshot"},
		{id, 0, -1, 1, sha, "artifact"}, {id, 0, 1_000_001, 1, sha, "artifact"}, {id, 0, 1, 4<<20 + 1, sha, "artifact"}, {id, 0, 1, 1, sha, "issue"},
	} {
		if _, e := admin.Exec(ctx, insert, bad...); sqlState(e) != "23514" {
			t.Errorf("%v was taken: %v", bad, e)
		}
	}
	for n := range 2 {
		if _, e := admin.Exec(ctx, insert, id, n, 1000, 1<<20, sha, "snapshot"); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := admin.Exec(ctx, insert+" ON CONFLICT DO NOTHING", id, 1, 1_000_000, 4<<20, sha, "artifact"); e != nil {
		t.Fatal("the largest part of a file:", e)
	}
	if e := postgres.Down(ctx, admin, step-1, "test", false); !errors.Is(e, r.ErrDenied) || !strings.Contains(e.Error(), "the rows or the file of 1 large results") {
		t.Fatal("the way down with a result in force:", e)
	}
	if _, e := admin.Exec(ctx, "UPDATE reporting_s01.asset_parts SET expires_at = now()"); e != nil {
		t.Fatal(e)
	}
	if e := postgres.Down(ctx, admin, step-1, "test", false); e != nil {
		t.Fatal(e)
	}
	if got := catalog(t, admin); got != before {
		t.Fatalf("the way down did not give back the catalog of before:\n%s", got)
	}
	if e := postgres.Up(ctx, admin, 0, "test"); e != nil {
		t.Fatal(e)
	}
}

func bomb(t *testing.T, n int) []byte {
	t.Helper()
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	if _, e := z.Write(make([]byte, n)); e != nil {
		t.Fatal(e)
	}
	if e := z.Close(); e != nil {
		t.Fatal(e)
	}
	return out.Bytes()
}
