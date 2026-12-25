package integration_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	directsource "idp.local/reporting/adapters/direct"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/memory"
	"idp.local/reporting/storage/postgres"
)

func readOwner(subject, product string) r.Owner {
	return r.Owner{Identity: r.Identity{Tenant: "t", Issuer: "i", Subject: subject}, Integration: product}
}

func directRead(expires time.Time) directsource.Read {
	return directsource.Read{Ref: r.NewID(), Dataset: r.Ref{ID: "stock", Version: "1"}, QueryHash: r.Digest("q"), Watermark: "2026-12-24T04:00:00Z",
		Rows: [][]r.Cell{{r.Text("a"), r.Text("1.50")}, {r.Text("数<&>\u2028"), r.NoValue()}}, Totals: map[string]r.Cell{"qty": r.Text("1.50"), "price": r.NoValue()}, ExpiresAt: expires.UTC().Truncate(time.Microsecond)}
}

// S31-A: the reads of the direct sources, the same on the memory and the PostgreSQL stores: a read is its owner's, of its product, until it
// expires; a person holds so many and the oldest goes first; and what has expired is emptied, whoever's it is.
func runDirectReadContract(t *testing.T, s directsource.ReadStore, now func() time.Time, expire func()) {
	ctx := context.Background()
	ada, bob := readOwner("ada", "wms"), readOwner("bob", "wms")
	v := directRead(now().Add(10 * time.Minute))
	if e := s.KeepRead(ctx, ada, v); e != nil {
		t.Fatal(e)
	}
	got, e := s.KeptRead(ctx, ada, v.Ref)
	if e != nil || r.Digest(got) != r.Digest(v) {
		t.Fatalf("%+v %v", got, e)
	}
	got.Rows[0][0] = r.Text("changed")
	if again, e := s.KeptRead(ctx, ada, v.Ref); e != nil || r.Digest(again) != r.Digest(v) {
		t.Fatal("a reader changed what is kept:", again, e)
	}
	if e = s.KeepRead(ctx, ada, v); !errors.Is(e, r.ErrConflict) {
		t.Error("the same read twice:", e)
	}
	for name, owner := range map[string]r.Owner{"another person": bob, "another product": readOwner("ada", "erp"), "another tenant": {Identity: r.Identity{Tenant: "u", Issuer: "i", Subject: "ada"}, Integration: "wms"}} {
		if _, e = s.KeptRead(ctx, owner, v.Ref); !errors.Is(e, r.ErrDenied) {
			t.Errorf("%s: %v", name, e)
		}
	}
	if _, e = s.KeptRead(ctx, ada, r.NewID()); !errors.Is(e, r.ErrDenied) {
		t.Error("a read that never was:", e)
	}
	for name, change := range map[string]func(*r.Owner, *directsource.Read){
		"no owner":      func(o *r.Owner, _ *directsource.Read) { o.Identity.Subject = "" },
		"no product":    func(o *r.Owner, _ *directsource.Read) { o.Integration = "" },
		"no ref":        func(_ *r.Owner, v *directsource.Read) { v.Ref = "x" },
		"no expiry":     func(_ *r.Owner, v *directsource.Read) { v.ExpiresAt = time.Time{} },
		"no rows":       func(_ *r.Owner, v *directsource.Read) { v.Rows = nil },
		"no totals":     func(_ *r.Owner, v *directsource.Read) { v.Totals = nil },
		"too many rows": func(_ *r.Owner, v *directsource.Read) { v.Rows = make([][]r.Cell, r.MaxRows+1) },
	} {
		o, bad := ada, directRead(now().Add(time.Minute))
		change(&o, &bad)
		if e = s.KeepRead(ctx, o, bad); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("%s: %v", name, e)
		}
	}
	// One person's reads are bounded, the newest are kept, and nobody else's go for them.
	theirs := directRead(now().Add(10 * time.Minute))
	if e = s.KeepRead(ctx, bob, theirs); e != nil {
		t.Fatal(e)
	}
	refs := []string{v.Ref}
	for range directsource.MaxKeptReads + 1 {
		x := directRead(now().Add(10 * time.Minute))
		if e = s.KeepRead(ctx, ada, x); e != nil {
			t.Fatal(e)
		}
		refs = append(refs, x.Ref)
	}
	for i, ref := range refs {
		_, e = s.KeptRead(ctx, ada, ref)
		if gone := i < 2; gone != errors.Is(e, r.ErrDenied) || !gone && e != nil {
			t.Fatalf("read %d of %d: %v", i, len(refs), e)
		}
	}
	if _, e = s.KeptRead(ctx, bob, theirs.Ref); e != nil {
		t.Error("another person's went:", e)
	}
	if n, e := s.ClearReads(ctx); e != nil || n != 0 {
		t.Error("reads in force were emptied:", n, e)
	}
	expire()
	for owner, ref := range map[r.Owner]string{ada: refs[len(refs)-1], bob: theirs.Ref} {
		if _, e = s.KeptRead(ctx, owner, ref); !errors.Is(e, r.ErrDenied) {
			t.Error("an expired read:", e)
		}
	}
	if n, e := s.ClearReads(ctx); e != nil || n != directsource.MaxKeptReads+1 {
		t.Errorf("%d expired reads were emptied, want %d (%v)", n, directsource.MaxKeptReads+1, e)
	}
	if n, e := s.ClearReads(ctx); e != nil || n != 0 {
		t.Error("emptied twice:", n, e)
	}
}

// S29-C: a read of more rows than a small one is kept with its parts, all of it or nothing, by the same rules.
func runDirectReadPartContract(t *testing.T, s directsource.ReadStore, now func() time.Time, expire func()) {
	ctx := context.Background()
	ada, bob := readOwner("ada", "wms"), readOwner("bob", "wms")
	rows := lineRows(0, 1234)
	refs, parts, e := r.SplitRows(rows)
	if e != nil || len(parts) != 2 {
		t.Fatal(len(parts), e)
	}
	read := func() directsource.Read {
		v := directRead(now().Add(10 * time.Minute))
		v.Rows, v.Parts = [][]r.Cell{}, refs
		return v
	}
	v := read()
	if e = s.KeepRead(ctx, ada, v, parts...); e != nil {
		t.Fatal(e)
	}
	got, e := s.KeptRead(ctx, ada, v.Ref)
	if e != nil || r.Digest(got) != r.Digest(v) {
		t.Fatalf("%+v %v", got, e)
	}
	for n, ref := range refs {
		b, e := s.KeptPart(ctx, ada, v.Ref, n)
		if e != nil {
			t.Fatal(e)
		}
		if back, e := r.JoinRows(b, ref); e != nil || r.Digest(back) != r.Digest(rows[n*1000:min(n*1000+1000, 1234)]) {
			t.Errorf("part %d: %d rows, %v", n, len(back), e)
		}
	}
	for name, ask := range map[string]func() ([]byte, error){
		"another person":  func() ([]byte, error) { return s.KeptPart(ctx, bob, v.Ref, 0) },
		"another product": func() ([]byte, error) { return s.KeptPart(ctx, readOwner("ada", "erp"), v.Ref, 0) },
		"a third part":    func() ([]byte, error) { return s.KeptPart(ctx, ada, v.Ref, 2) },
		"another read":    func() ([]byte, error) { return s.KeptPart(ctx, ada, r.NewID(), 0) },
	} {
		if _, e = ask(); !errors.Is(e, r.ErrDenied) {
			t.Errorf("%s: %v", name, e)
		}
	}
	if _, e = s.(r.Repository).Part(ctx, ada.Identity, v.Ref, 0); !errors.Is(e, r.ErrNotFound) {
		t.Error("a part of a read as one of a result:", e)
	}
	for name, change := range map[string]func(v *directsource.Read) [][]byte{
		"a part missing":     func(*directsource.Read) [][]byte { return parts[:1] },
		"parts nobody named": func(v *directsource.Read) [][]byte { v.Parts = nil; return parts },
		"another order":      func(*directsource.Read) [][]byte { return [][]byte{parts[1], parts[0]} },
		"rows beside them":   func(v *directsource.Read) [][]byte { v.Rows = lineRows(0, 1); return parts },
	} {
		bad := read()
		if e = s.KeepRead(ctx, ada, bad, change(&bad)...); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("%s: %v", name, e)
		}
	}
	if n, e := s.HeldRows(ctx, ada.Identity); e != nil || n != 1234 {
		t.Errorf("%d rows are held (%v)", n, e)
	}
	if n, e := s.HeldRows(ctx, bob.Identity); e != nil || n != 0 {
		t.Errorf("another person holds %d (%v)", n, e)
	}
	expire()
	if _, e = s.KeptPart(ctx, ada, v.Ref, 0); !errors.Is(e, r.ErrDenied) {
		t.Error("a part of an expired read:", e)
	}
	if n, e := s.ClearReads(ctx); e != nil || n != 1 {
		t.Error("emptied", n, e)
	}
	if n, e := s.HeldRows(ctx, ada.Identity); e != nil || n != 0 {
		t.Errorf("%d rows are held after their time (%v)", n, e)
	}
}

func TestMemoryDirectReadPartContract(t *testing.T) {
	now := time.Date(2026, 12, 24, 4, 0, 0, 0, time.UTC)
	runDirectReadPartContract(t, memory.New(func() time.Time { return now }), func() time.Time { return now }, func() { now = now.Add(11 * time.Minute) })
}

func TestMemoryDirectReadContract(t *testing.T) {
	now := time.Date(2026, 12, 24, 4, 0, 0, 0, time.UTC)
	s := memory.New(func() time.Time { return now })
	runDirectReadContract(t, s, func() time.Time { return now }, func() { now = now.Add(11 * time.Minute) })
	// A dry run counts what a sweep deletes, and a sweep needs no grace.
	if res, e := s.Sweep(context.Background(), r.SweepOptions{DryRun: true}); e != nil || res.DirectReads != directsource.MaxKeptReads+3 {
		t.Fatalf("%+v %v", res, e)
	}
	if e := s.KeepRead(context.Background(), readOwner("ada", "wms"), directRead(now.Add(time.Hour))); e != nil {
		t.Fatal(e)
	}
	if res, e := s.Sweep(context.Background(), r.SweepOptions{}); e != nil || res.DirectReads != directsource.MaxKeptReads+3 {
		t.Fatalf("%+v %v", res, e)
	}
	// An hour was asked for and a quarter of one is the most.
	now = now.Add(14 * time.Minute)
	if n, _ := s.ClearReads(context.Background()); n != 0 {
		t.Fatal("too early")
	}
	now = now.Add(time.Minute)
	if n, _ := s.ClearReads(context.Background()); n != 1 {
		t.Fatal("a read lives longer than the platform lets any")
	}
}

func TestPostgresDirectReadContract(t *testing.T) {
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
	admin := fixtureAdmin(t)
	clean := func() { _, _ = admin.Exec(context.Background(), "DELETE FROM reporting_s01.direct_reads") }
	clean()
	t.Cleanup(clean)
	late := func() {
		if _, e := admin.Exec(ctx, "UPDATE reporting_s01.direct_reads SET created_at = created_at - interval '1 hour', expires_at = expires_at - interval '1 hour'"); e != nil {
			t.Fatal(e)
		}
	}
	t.Run("contract", func(t *testing.T) { runDirectReadContract(t, store, time.Now, late) })
	t.Run("parts", func(t *testing.T) {
		t.Cleanup(func() { cleanParts(admin) })
		clean()
		cleanParts(admin)
		runDirectReadPartContract(t, store, time.Now, func() { late(); lateParts(t, admin)(time.Hour) })
		if n := count(t, admin, "SELECT count(*) FROM reporting_s01.asset_parts WHERE kind='read' AND length(content)=0"); n != 2 {
			t.Errorf("%d expired parts are emptied", n)
		}
	})
	if n := count(t, admin, "SELECT count(*) FROM reporting_s01.direct_reads WHERE data IS NOT NULL"); n != 0 {
		t.Fatalf("%d expired reads still hold data", n)
	}
	t.Run("the_database_bounds_a_read_to_fifteen_minutes_and_finds_a_changed_one", func(t *testing.T) {
		clean()
		v := directRead(time.Now().Add(time.Hour))
		if e := store.KeepRead(ctx, readOwner("ada", "wms"), v); e != nil {
			t.Fatal(e)
		}
		if n := count(t, admin, "SELECT count(*) FROM reporting_s01.direct_reads WHERE expires_at = created_at + interval '15 minutes'"); n != 1 {
			t.Fatal("an hour was given")
		}
		if _, e := admin.Exec(ctx, `UPDATE reporting_s01.direct_reads SET data = jsonb_set(data, '{totals,qty}', '"9.99"')`); e != nil {
			t.Fatal(e)
		}
		if _, e := store.KeptRead(ctx, readOwner("ada", "wms"), v.Ref); !errors.Is(e, r.ErrIntegrity) {
			t.Fatal(e)
		}
	})
	t.Run("a_sweep_deletes_the_expired_rows_without_a_grace_and_says_how_many", func(t *testing.T) {
		clean()
		for range 5 {
			if e := store.KeepRead(ctx, readOwner("ada", "wms"), directRead(time.Now().Add(time.Minute))); e != nil {
				t.Fatal(e)
			}
		}
		late()
		if e := store.KeepRead(ctx, readOwner("ada", "wms"), directRead(time.Now().Add(time.Minute))); e != nil {
			t.Fatal(e)
		}
		if res, e := postgres.Sweep(ctx, admin, r.SweepOptions{DryRun: true}); e != nil || res.DirectReads != 5 {
			t.Fatalf("%+v %v", res, e)
		}
		if res, e := postgres.Sweep(ctx, admin, r.SweepOptions{Batch: 2}); e != nil || res.DirectReads != 5 {
			t.Fatalf("%+v %v", res, e)
		}
		if n := count(t, admin, "SELECT count(*) FROM reporting_s01.direct_reads"); n != 1 {
			t.Fatalf("%d rows are left", n)
		}
		if n := count(t, admin, "SELECT direct_reads FROM reporting_s01.sweeps WHERE NOT dry_run ORDER BY at DESC LIMIT 1"); n != 5 {
			t.Fatalf("the ledger says %d", n)
		}
	})
}

// direct_reads (018), as the application role and the sweep role: the whole contract under the policies; a person sees their own reads and
// nobody sees any without a context; the application role empties and never deletes; the sweep role deletes and never inserts.
func (w *rlsWorld) directReads(t *testing.T) {
	ctx := context.Background()
	clean := func() { _, _ = w.admin.Exec(context.Background(), "DELETE FROM reporting_s01.direct_reads") }
	clean()
	t.Cleanup(clean)
	runDirectReadContract(t, w.store, time.Now, func() {
		if _, e := w.admin.Exec(ctx, "UPDATE reporting_s01.direct_reads SET created_at = created_at - interval '1 hour', expires_at = expires_at - interval '1 hour'"); e != nil {
			t.Fatal(e)
		}
	})
	clean()
	t.Cleanup(func() { cleanParts(w.admin) })
	runDirectReadPartContract(t, w.store, time.Now, func() {
		if _, e := w.admin.Exec(ctx, "UPDATE reporting_s01.direct_reads SET created_at = created_at - interval '1 hour', expires_at = expires_at - interval '1 hour'"); e != nil {
			t.Fatal(e)
		}
		lateParts(t, w.admin)(time.Hour)
	})
	clean()
	cleanParts(w.admin)
	ada, bob := readOwner("ada", "wms"), readOwner("bob", "wms")
	for _, o := range []r.Owner{ada, bob} {
		if e := w.store.KeepRead(ctx, o, directRead(time.Now().Add(time.Minute))); e != nil {
			t.Fatal(e)
		}
	}
	const all = "SELECT count(*) FROM reporting_s01.direct_reads"
	for name, pool := range map[string]*pgxpool.Pool{"application": w.app, "sweep": w.sweep} {
		if n := count(t, pool, all); n != 0 {
			t.Errorf("the %s role sees %d reads without a context", name, n)
		}
		inTx(t, pool, [][2]string{{"reporting.scope", "worker"}}, func(tx pgx.Tx) {
			if n := count(t, tx, all); n != 2 {
				t.Errorf("the %s role sees %d reads in the worker scope", name, n)
			}
			_, e := tx.Exec(ctx, "DELETE FROM reporting_s01.direct_reads")
			if (e == nil) != (name == "sweep") {
				t.Errorf("the %s role deletes: %v", name, e)
			}
		})
	}
	insert := `INSERT INTO reporting_s01.direct_reads(id,tenant,issuer,subject,integration,data,data_sha256,expires_at) VALUES($1,'t','i',$2,'wms','{}',$3,now())`
	inTx(t, w.app, settingsOf(ada.Identity), func(tx pgx.Tx) {
		if n := count(t, tx, all); n != 1 {
			t.Errorf("a person sees %d reads", n)
		}
		if n, e := affected(t, tx, "UPDATE reporting_s01.direct_reads SET data = NULL"); e != nil || n != 1 {
			t.Errorf("a person empties %d reads (%v)", n, e)
		}
		if _, e := tx.Exec(ctx, insert, r.NewID(), "bob", r.Digest("x")); !isRLS(e) {
			t.Error("a read inserted as another's:", e)
		}
	})
	inTx(t, w.sweep, [][2]string{{"reporting.scope", "worker"}}, func(tx pgx.Tx) {
		if _, e := tx.Exec(ctx, insert, r.NewID(), "ada", r.Digest("x")); e == nil {
			t.Error("the sweep role inserted a read")
		}
	})
}

// migrationDirectReads qualifies the step 018: the table, its policies and the ledger's count; the way down is refused while a read is in
// force, and gives back the catalog of before.
func migrationDirectReads(t *testing.T, admin *pgxpool.Pool) {
	ctx := context.Background()
	step, _ := stepNamed(t, "direct_reads")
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
	for _, want := range []string{"rowsecurity direct_reads enabled=true", "policy direct_reads identity ALL permissive=PERMISSIVE roles={public}", "policy direct_reads worker ALL permissive=PERMISSIVE roles={public}"} {
		if !strings.Contains(after, want) {
			t.Errorf("the catalog does not say %q", want)
		}
	}
	insert := `INSERT INTO reporting_s01.direct_reads(id,tenant,issuer,subject,integration,data,data_sha256,created_at,expires_at) VALUES($1,'t','i','s','p','{}',$2,now(),now()+$3::text::interval)`
	for _, bad := range [][]any{{"x", r.Digest("x"), "1 minute"}, {r.NewID(), "x", "1 minute"}, {r.NewID(), r.Digest("x"), "16 minutes"}} {
		if _, e := admin.Exec(ctx, insert, bad...); sqlState(e) != "23514" {
			t.Errorf("%v was taken: %v", bad, e)
		}
	}
	if _, e := admin.Exec(ctx, insert, r.NewID(), r.Digest("x"), "1 minute"); e != nil {
		t.Fatal(e)
	}
	if e := postgres.Down(ctx, admin, step-1, "test", false); !errors.Is(e, r.ErrDenied) || !strings.Contains(e.Error(), "1 reads of direct sources") {
		t.Fatal("the way down with a read in force:", e)
	}
	if _, e := admin.Exec(ctx, "UPDATE reporting_s01.direct_reads SET expires_at = now()"); e != nil {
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
