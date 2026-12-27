package integration_test

// Erasing before the time (S33-A, docs/S33A_SCOPE.md) and migration 024.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/objects"
	"idp.local/reporting/storage/postgres"
)

// kept is what the store has of one person at one product, as numbers a test writes down.
type kept struct{ snapshots, files, issued, records, parts, reads, reduced, objects int }

type eraseOwner struct{ tenant, issuer, subject, integration string }

// eraseWorld is five owners with the same things each. They differ in one of the four names, so that a scope that forgets one takes too much.
type eraseWorld struct {
	t      *testing.T
	admin  *pgxpool.Pool
	bucket *faultyStore
	owners map[string]eraseOwner
	ids    map[string]map[string]string // owner, thing
}

var eraseOwners = map[string]eraseOwner{
	"anna finance":           {"t", "x", "anna", "finance"},
	"anna shipping":          {"t", "x", "anna", "shipping"},
	"bert finance":           {"t", "x", "bert", "finance"},
	"anna of another tenant": {"u", "x", "anna", "finance"},
	"anna of another issuer": {"t", "y", "anna", "finance"},
}

// everything is what newEraseWorld gives each owner: a snapshot with two parts, an exported file and an issued document of it in the object
// store, the issue record, a read with one part, a part no result came of, and four finished jobs.
var everything = kept{snapshots: 1, files: 1, issued: 1, records: 1, parts: 4, reads: 1, reduced: 0, objects: 2}

func newEraseWorld(t *testing.T, admin *pgxpool.Pool) *eraseWorld {
	t.Helper()
	w := &eraseWorld{t: t, admin: admin, bucket: &faultyStore{ObjectStore: objects.NewMemory(time.Now)}, owners: eraseOwners, ids: map[string]map[string]string{}}
	w.exec("TRUNCATE reporting_s01.jobs, reporting_s01.assets, reporting_s01.asset_parts, reporting_s01.direct_reads, reporting_s01.erasures, reporting_s01.sweeps, reporting_s01.fills")
	for name, o := range w.owners {
		ids := map[string]string{}
		for _, thing := range []string{"snapshot", "file", "issued", "record", "read", "loose", "job of the snapshot", "job of the file", "job of the issue", "failed job"} {
			ids[thing] = r.NewID()
		}
		w.ids[name] = ids
		w.asset(o, ids["snapshot"], "snapshot", `{"ID":"s"}`)
		w.asset(o, ids["file"], "artifact", fmt.Sprintf(`{"SnapshotID":%q,"Object":%q}`, ids["snapshot"], r.ObjectKey(ids["file"])))
		w.asset(o, ids["issued"], "artifact", fmt.Sprintf(`{"SnapshotID":%q,"Object":%q,"Issue":"r","Prepared":{"Ref":"r"}}`, ids["snapshot"], r.ObjectKey(ids["issued"])))
		w.asset(o, ids["record"], "issue", `{"ID":"r"}`)
		for _, thing := range []string{"file", "issued"} {
			if e := w.bucket.Put(context.Background(), r.ObjectKey(ids[thing]), []byte(name), sha([]byte(name))); e != nil {
				t.Fatal(e)
			}
		}
		w.part(o, ids["snapshot"], 0, "snapshot")
		w.part(o, ids["snapshot"], 1, "snapshot")
		w.part(o, ids["read"], 0, "read")
		w.part(o, ids["loose"], 0, "artifact")
		w.exec(`INSERT INTO reporting_s01.direct_reads(id,tenant,issuer,subject,integration,data,data_sha256,expires_at) VALUES($1,$2,$3,$4,$5,'{}',$6,clock_timestamp()+interval '9 minutes')`,
			ids["read"], o.tenant, o.issuer, o.subject, o.integration, r.Digest("x"))
		w.job(o, ids["job of the snapshot"], "succeeded", ids["snapshot"], "")
		w.job(o, ids["job of the file"], "succeeded", ids["snapshot"], ids["file"])
		w.job(o, ids["job of the issue"], "succeeded", ids["snapshot"], ids["issued"])
		w.job(o, ids["failed job"], "failed", "", "")
	}
	// What people filled in is of a person and of no product: two of Anna's, one of them deleted, and one of Bert's; Anna elsewhere has one too.
	for _, o := range []string{"t x anna active", "t x anna deleted", "t x bert active", "u x anna active", "t y anna active"} {
		f := strings.Fields(o)
		w.exec(`INSERT INTO reporting_s01.fills(id,tenant,issuer,subject,state,head,data,data_sha256) VALUES($1,$2,$3,$4,$5,'{}','[]',$6)`, r.NewID(), f[0], f[1], f[2], f[3], r.Digest("x"))
	}
	return w
}

// filled is how many rows of what people filled in there are of a person, "" for everybody's.
func (w *eraseWorld) filled(tenant, issuer, subject string) int {
	w.t.Helper()
	return count(w.t, w.admin, "SELECT count(*) FROM reporting_s01.fills WHERE $1 IN ('', tenant) AND $2 IN ('', issuer) AND $3 IN ('', subject)", tenant, issuer, subject)
}

func (w *eraseWorld) exec(sql string, args ...any) {
	w.t.Helper()
	if _, e := w.admin.Exec(context.Background(), sql, args...); e != nil {
		w.t.Fatal(e)
	}
}

func (w *eraseWorld) asset(o eraseOwner, id, kind, data string) {
	w.t.Helper()
	w.exec(`INSERT INTO reporting_s01.assets(id,tenant,issuer,subject,integration,kind,data,data_sha256,expires_at)
VALUES($1,$2,$3,$4,$5,$6,$7::jsonb,encode(sha256(convert_to($7::jsonb::text,'UTF8')),'hex'),CASE WHEN $6 <> 'issue' THEN clock_timestamp()+interval '30 days' END)`, id, o.tenant, o.issuer, o.subject, o.integration, kind, data)
}

func (w *eraseWorld) part(o eraseOwner, asset string, number int, kind string) {
	w.t.Helper()
	w.exec(`INSERT INTO reporting_s01.asset_parts(asset_id,number,kind,tenant,issuer,subject,integration,row_count,bytes,sha256,content,expires_at)
VALUES($1,$2,$3,$4,$5,$6,$7,1,1,$8,'x',clock_timestamp()+interval '30 days')`, asset, number, kind, o.tenant, o.issuer, o.subject, o.integration, r.Digest("x"))
}

func (w *eraseWorld) job(o eraseOwner, id, state, snapshot, artifact string) {
	w.t.Helper()
	const data = `{"ID":"kept","Query":{"filters":"secret"},"Prepared":{"Ref":"r"},"Columns":[{"id":"c"}],"Report":{"name":"n","parameters":[1]}}`
	w.exec(`INSERT INTO reporting_s01.jobs(id,tenant,issuer,subject,integration,kind,state,idem_key,request_hash,source_expires_at,snapshot_id,artifact_id,data,data_sha256)
VALUES($1,$2,$3,$4,$5,'export',$6,$1,'h',clock_timestamp()+interval '30 days',$7,$8,$9::jsonb,encode(sha256(convert_to($9::jsonb::text,'UTF8')),'hex'))`, id, o.tenant, o.issuer, o.subject, o.integration, state, snapshot, artifact, data)
}

// has is what is there of an owner.
func (w *eraseWorld) has(name string) kept {
	w.t.Helper()
	ctx, o := context.Background(), w.owners[name]
	n := func(from string) int {
		return count(w.t, w.admin, "SELECT count(*) FROM reporting_s01."+from+" AND tenant=$1 AND issuer=$2 AND subject=$3 AND integration=$4", o.tenant, o.issuer, o.subject, o.integration)
	}
	k := kept{snapshots: n("assets WHERE kind='snapshot'"), files: n("assets WHERE kind='artifact' AND NOT data ? 'Issue'"), issued: n("assets WHERE data ? 'Issue'"), records: n("assets WHERE kind='issue'"),
		parts: n("asset_parts WHERE true"), reads: n("direct_reads WHERE true"),
		reduced: n("jobs WHERE data - 'ID' = '{\"Reduced\":true,\"Report\":{\"name\":\"n\"}}' AND data_sha256=encode(sha256(convert_to(data::text,'UTF8')),'hex')")}
	if whole := n("jobs WHERE data ? 'Query' AND data ? 'Prepared' AND data ? 'Columns' AND NOT data ? 'Reduced'"); whole+k.reduced != n("jobs WHERE true") {
		w.t.Fatalf("%s has a job that is neither whole nor reduced", name)
	}
	keys, _, e := w.bucket.ObjectStore.List(ctx, r.ObjectPrefix, "", 1000)
	if e != nil {
		w.t.Fatal(e)
	}
	for _, key := range keys {
		if key.Key == r.ObjectKey(w.ids[name]["file"]) || key.Key == r.ObjectKey(w.ids[name]["issued"]) {
			k.objects++
		}
	}
	return k
}

// expect holds the store to want for the owners it names, and to everything for the others.
func (w *eraseWorld) expect(want map[string]kept) {
	w.t.Helper()
	for name := range w.owners {
		k, changed := want[name]
		if !changed {
			k = everything
		}
		if got := w.has(name); got != k {
			w.t.Errorf("%s has %+v, want %+v", name, got, k)
		}
	}
}

func durableErasures(t *testing.T) {
	ctx := context.Background()
	admin := fixtureAdmin(t)
	// Without the issued document: its file, its record and the job that made it stay as they are.
	most := kept{issued: 1, records: 1, reduced: 3, objects: 1}
	all := kept{records: 1, reduced: 4}
	whole := postgres.EraseScope{Tenant: "t", Issuer: "x", WholeTenant: true}
	for name, c := range map[string]struct {
		scope postgres.EraseScope
		of    []string
		left  kept
		batch int
		fills int
	}{
		"a person at a product": {postgres.EraseScope{Tenant: "t", Issuer: "x", Subject: "anna", Integration: "finance"}, []string{"anna finance"}, most, 500, 0},
		"a person":              {postgres.EraseScope{Tenant: "t", Issuer: "x", Subject: "anna"}, []string{"anna finance", "anna shipping"}, most, 1, 2},
		"a product":             {postgres.EraseScope{Tenant: "t", Issuer: "x", Integration: "finance"}, []string{"anna finance", "bert finance"}, most, 2, 0},
		"a tenant":              {whole, []string{"anna finance", "anna shipping", "bert finance"}, most, 500, 3},
		"with what was issued":  {postgres.EraseScope{Tenant: "t", Issuer: "x", Subject: "bert", Issued: true}, []string{"bert finance"}, all, 1, 1},
	} {
		t.Run(name, func(t *testing.T) {
			w := newEraseWorld(t, admin)
			n := len(c.of)
			want := postgres.EraseResult{Artifacts: n, Snapshots: n, Parts: 4 * n, DirectReads: n, Fills: c.fills, Jobs: c.left.reduced * n, Objects: n, IssuedKept: n}
			if c.scope.Issued {
				want.Artifacts, want.Objects, want.IssuedKept = 2*n, 2*n, 0
			}
			if got, e := postgres.ErasableNow(ctx, admin, c.scope); e != nil || got != want {
				t.Fatalf("a dry run: %+v %v, want %+v", got, e, want)
			}
			w.expect(nil)
			if count(t, admin, "SELECT count(*) FROM reporting_s01.erasures") != 0 || w.filled("", "", "") != 5 {
				t.Fatal("a dry run was recorded as an erasure, or took what somebody filled in")
			}
			got, e := postgres.Erase(ctx, admin, c.scope, w.bucket, c.batch, "the operator")
			if e != nil || got != want || !got.Complete() {
				t.Fatalf("%+v %v, want %+v", got, e, want)
			}
			left := map[string]kept{}
			for _, owner := range c.of {
				left[owner] = c.left
			}
			w.expect(left)
			if w.filled("", "", "") != 5-c.fills || c.fills > 0 && w.filled(c.scope.Tenant, c.scope.Issuer, c.scope.Subject) != 0 {
				t.Errorf("%d records of what people filled in are left", w.filled("", "", ""))
			}
			if count(t, admin, `SELECT count(*) FROM reporting_s01.erasures WHERE run_by='the operator' AND tenant=$1 AND issuer=$2 AND coalesce(subject,'')=$3 AND subject IS DISTINCT FROM '' AND coalesce(integration,'')=$4 AND issued=$5
AND artifacts=$6 AND snapshots=$7 AND parts=$8 AND direct_reads=$9 AND jobs=$10 AND objects=$11 AND fills=$12 AND complete AND finished_at >= at`,
				c.scope.Tenant, c.scope.Issuer, c.scope.Subject, c.scope.Integration, c.scope.Issued, want.Artifacts, want.Snapshots, want.Parts, want.DirectReads, want.Jobs, want.Objects, want.Fills) != 1 {
				t.Error("the record does not say what was erased")
			}
			// Again: there is nothing left to do.
			if got, e = postgres.Erase(ctx, admin, c.scope, w.bucket, c.batch, "the operator"); e != nil || got != (postgres.EraseResult{IssuedKept: want.IssuedKept}) {
				t.Errorf("a second time: %+v %v", got, e)
			}
			w.expect(left)
		})
	}
	t.Run("what an unfinished job uses is left until it has ended", func(t *testing.T) {
		for _, state := range []string{"queued", "running"} {
			w := newEraseWorld(t, admin)
			job := r.NewID()
			w.job(w.owners["bert finance"], job, state, w.ids["bert finance"]["snapshot"], "")
			// Bert's snapshot, its file, its parts, his read and the part a job may still be writing stay, and the jobs whose results are there.
			held := kept{snapshots: 1, files: 1, issued: 1, records: 1, parts: 4, reads: 1, reduced: 1, objects: 2}
			want := postgres.EraseResult{Artifacts: 2, Snapshots: 2, Parts: 4, DirectReads: 0, Fills: 3, Jobs: 7, Objects: 2, Unfinished: 1, Held: 2, IssuedKept: 3}
			if got, e := postgres.ErasableNow(ctx, admin, whole); e != nil || got != want {
				t.Fatalf("%s: a dry run: %+v %v, want %+v", state, got, e, want)
			}
			got, e := postgres.Erase(ctx, admin, whole, w.bucket, 500, "o")
			if e != nil || got != want || got.Complete() {
				t.Fatalf("%s: %+v %v, want %+v", state, got, e, want)
			}
			anna := kept{issued: 1, records: 1, parts: 2, reads: 1, reduced: 3, objects: 1}
			w.expect(map[string]kept{"anna finance": anna, "anna shipping": anna, "bert finance": held})
			if count(t, admin, "SELECT count(*) FROM reporting_s01.erasures WHERE finished_at IS NOT NULL AND NOT complete") != 1 {
				t.Error("the record says that nothing was left")
			}
			w.exec("UPDATE reporting_s01.jobs SET state='failed' WHERE id=$1", job)
			if got, e = postgres.Erase(ctx, admin, whole, w.bucket, 500, "o"); e != nil || !got.Complete() || got.Artifacts != 1 || got.DirectReads != 3 {
				t.Fatalf("%s: after the job: %+v %v", state, got, e)
			}
			last := most
			last.reduced = 4
			w.expect(map[string]kept{"anna finance": most, "anna shipping": most, "bert finance": last})
		}
	})
	t.Run("an object store that fails stops it, and running it again finishes it", func(t *testing.T) {
		w := newEraseWorld(t, admin)
		if _, e := postgres.Erase(ctx, admin, whole, nil, 500, "o"); !errors.Is(e, r.ErrInvalid) || !strings.Contains(e.Error(), "3 files of this scope are in an object store") {
			t.Fatal("without the object store:", e)
		}
		w.expect(nil)
		if count(t, admin, "SELECT count(*) FROM reporting_s01.erasures") != 0 {
			t.Error("a refused erasure was recorded")
		}
		w.bucket.fail("delete")
		if got, e := postgres.Erase(ctx, admin, whole, w.bucket, 500, "o"); e == nil || got != (postgres.EraseResult{}) {
			t.Fatalf("%+v %v", got, e)
		}
		w.expect(nil)
		if count(t, admin, "SELECT count(*) FROM reporting_s01.erasures WHERE finished_at IS NULL AND NOT complete AND artifacts=0") != 1 {
			t.Error("the record of an erasure that stopped says that it ended")
		}
		// It fails at the second file: the first is gone and its row still names it.
		w.bucket.fail()
		w.bucket.onDeleted = func(string) { w.bucket.fail("delete") }
		if _, e := postgres.Erase(ctx, admin, whole, w.bucket, 500, "o"); e == nil {
			t.Fatal("the second file could not be deleted and nobody was told")
		}
		if n := count(t, admin, "SELECT count(*) FROM reporting_s01.assets WHERE kind='artifact' AND NOT data ? 'Issue'"); n != 5 || len(w.bucket.deletes) != 1 {
			t.Fatal("rows are gone whose files are not:", n, w.bucket.deletes)
		}
		w.bucket.onDeleted = nil
		w.bucket.fail()
		if got, e := postgres.Erase(ctx, admin, whole, w.bucket, 500, "o"); e != nil || !got.Complete() || got.Artifacts != 3 {
			t.Fatalf("%+v %v", got, e)
		}
		w.expect(map[string]kept{"anna finance": most, "anna shipping": most, "bert finance": most})
	})
	t.Run("a row that names the file of another does not take it along", func(t *testing.T) {
		w := newEraseWorld(t, admin)
		w.asset(w.owners["bert finance"], r.NewID(), "artifact", fmt.Sprintf(`{"SnapshotID":"","Object":%q}`, r.ObjectKey(w.ids["anna finance"]["file"])))
		got, e := postgres.Erase(ctx, admin, postgres.EraseScope{Tenant: "t", Issuer: "x", Subject: "bert"}, w.bucket, 500, "o")
		if e != nil || got.Artifacts != 2 || got.Objects != 1 {
			t.Fatalf("%+v %v", got, e)
		}
		w.expect(map[string]kept{"bert finance": most})
	})
	t.Run("what it refuses", func(t *testing.T) {
		w := newEraseWorld(t, admin)
		for name, scope := range map[string]postgres.EraseScope{
			"nobody":                  {},
			"no issuer":               {Tenant: "t", Subject: "anna"},
			"no tenant":               {Issuer: "x", Subject: "anna"},
			"a tenant by omission":    {Tenant: "t", Issuer: "x"},
			"a person and the tenant": {Tenant: "t", Issuer: "x", Subject: "anna", WholeTenant: true},
			"a product and the whole": {Tenant: "t", Issuer: "x", Integration: "finance", WholeTenant: true},
			"a name of a megabyte":    {Tenant: "t", Issuer: "x", Subject: strings.Repeat("a", 1<<20)},
		} {
			if _, e := postgres.Erase(ctx, admin, scope, w.bucket, 500, "o"); !errors.Is(e, r.ErrInvalid) {
				t.Errorf("%s: %v", name, e)
			}
			if _, e := postgres.ErasableNow(ctx, admin, scope); !errors.Is(e, r.ErrInvalid) {
				t.Errorf("%s, dry run: %v", name, e)
			}
		}
		for _, batch := range []int{0, -1, r.MaxSweepBatch + 1} {
			if _, e := postgres.Erase(ctx, admin, whole, w.bucket, batch, "o"); !errors.Is(e, r.ErrInvalid) {
				t.Errorf("a batch of %d: %v", batch, e)
			}
		}
		if _, e := postgres.Erase(ctx, admin, whole, w.bucket, 500, ""); !errors.Is(e, r.ErrInvalid) {
			t.Error("nobody ran it:", e)
		}
		// A name the store has never seen is a slip, not an erasure of nothing. The refusal does not repeat it.
		for _, scope := range []postgres.EraseScope{{Tenant: "t", Issuer: "x", Subject: "Anna"}, {Tenant: "T", Issuer: "x", WholeTenant: true}, {Tenant: "t", Issuer: "x", Subject: "bert", Integration: "shipping"}} {
			if _, e := postgres.Erase(ctx, admin, scope, w.bucket, 500, "o"); !errors.Is(e, r.ErrNotFound) || strings.Contains(e.Error(), "Anna") {
				t.Errorf("%+v: %v", scope, e)
			}
		}
		w.expect(nil)
		if count(t, admin, "SELECT count(*) FROM reporting_s01.erasures") != 0 {
			t.Error("a refused erasure was recorded")
		}
	})
	t.Run("a person of whom there is only what they filled in", func(t *testing.T) {
		w := newEraseWorld(t, admin)
		w.exec("UPDATE reporting_s01.fills SET subject='carl' WHERE subject='bert'")
		got, e := postgres.Erase(ctx, admin, postgres.EraseScope{Tenant: "t", Issuer: "x", Subject: "carl"}, nil, 500, "o")
		if e != nil || got != (postgres.EraseResult{Fills: 1}) || w.filled("", "", "") != 4 {
			t.Fatalf("%+v %v", got, e)
		}
		if count(t, admin, "SELECT count(*) FROM reporting_s01.erasures WHERE subject='carl' AND fills=1 AND complete AND finished_at IS NOT NULL") != 1 {
			t.Error("the record does not say that it was done")
		}
		w.expect(nil)
	})
	t.Run("an issued file without a read of its own goes with its snapshot", func(t *testing.T) {
		// It is served through the snapshot alone, so what would be left is a file nobody can open.
		w := newEraseWorld(t, admin)
		for _, prepared := range []string{"", `,"Prepared":null`} {
			w.asset(w.owners["bert finance"], r.NewID(), "artifact", fmt.Sprintf(`{"SnapshotID":%q,"Issue":"r"%s}`, w.ids["bert finance"]["snapshot"], prepared))
		}
		scope := postgres.EraseScope{Tenant: "t", Issuer: "x", Subject: "bert"}
		want := postgres.EraseResult{Artifacts: 3, Snapshots: 1, Parts: 4, DirectReads: 1, Fills: 1, Jobs: 3, Objects: 1, IssuedKept: 1}
		if got, e := postgres.ErasableNow(ctx, admin, scope); e != nil || got != want {
			t.Fatalf("a dry run: %+v %v", got, e)
		}
		if got, e := postgres.Erase(ctx, admin, scope, w.bucket, 500, "o"); e != nil || got != want {
			t.Fatalf("%+v %v", got, e)
		}
		w.expect(map[string]kept{"bert finance": most})
	})
	t.Run("what people see afterwards", func(t *testing.T) {
		h := newRetentionDurable(t)
		snap := h.freeze("snap")
		export := h.export(snap.SnapshotID, "export")
		issue := h.issue(snap.SnapshotID, "issue")
		scope := postgres.EraseScope{Tenant: h.p.Tenant, Issuer: h.p.Issuer, Subject: h.p.Subject}
		if got, e := postgres.Erase(ctx, admin, scope, nil, 500, "o"); e != nil || got.Artifacts != 2 || got.Snapshots != 1 || got.Jobs != 3 || got.IssuedKept != 0 {
			t.Fatalf("%+v %v", got, e)
		}
		for name, v := range map[string]r.JobView{"the query": snap, "the export": export} {
			if got, e := h.s.Job(ctx, h.p, v.ID); e != nil || got.State != "succeeded" || !got.Expired || got.ResultExpiresAt != "" {
				t.Errorf("%s: %+v %v", name, got, e)
			}
		}
		if _, e := h.s.Download(ctx, h.p, export.ArtifactID); !errors.Is(e, r.ErrNotFound) {
			t.Error("the export:", e)
		}
		if _, e := h.s.Download(ctx, h.p, issue.ArtifactID); !errors.Is(e, r.ErrNotFound) {
			t.Error("the issued document:", e)
		}
		if got, e := h.s.Job(ctx, h.p, issue.ID); e != nil || got.Issue == nil || got.Issue.Number != issue.Issue.Number || !got.Expired {
			t.Errorf("the issue's job: %+v %v", got, e)
		}
		if !h.held("issue", issue.ID) {
			t.Error("the issue record is gone")
		}
		// The right to ask is not the erasure's to take: the same person asks again and has a result again.
		if again := h.freeze("snap again"); again.SnapshotID == snap.SnapshotID || !h.held("snapshot", again.SnapshotID) {
			t.Error("a new query after the erasure has no result")
		}
	})
	t.Run("a kept issued document is served until it is taken too", func(t *testing.T) {
		w := newLifetimeDurable(t)
		w.vouch()
		s := w.svc()
		issue := w.issue(s, w.freeze(s, "snap").SnapshotID, "issue")
		scope := postgres.EraseScope{Tenant: w.p.Tenant, Issuer: w.p.Issuer, Subject: w.p.Subject}
		if got, e := postgres.Erase(ctx, admin, scope, nil, 500, "o"); e != nil || got.Artifacts != 0 || got.Snapshots != 1 || got.Jobs != 1 || got.IssuedKept != 1 {
			t.Fatalf("%+v %v", got, e)
		}
		if e := w.download(s, issue.ArtifactID); e != nil {
			t.Error("without its snapshot:", e)
		}
		scope.Issued = true
		if got, e := postgres.Erase(ctx, admin, scope, nil, 500, "o"); e != nil || got.Artifacts != 1 || got.Jobs != 1 || got.IssuedKept != 0 {
			t.Fatalf("%+v %v", got, e)
		}
		if e := w.download(s, issue.ArtifactID); !errors.Is(e, r.ErrNotFound) {
			t.Error("the file that was taken:", e)
		}
		if got, e := s.Job(ctx, w.p, issue.ID); e != nil || got.Issue == nil || got.Issue.Number != issue.Issue.Number || !got.Expired {
			t.Errorf("its record: %+v %v", got, e)
		}
	})
}

// erasureRoles is who may erase: the sweep role and the migrator, not the server's role; and who sees the record, which names people.
func erasureRoles(t *testing.T, admin, app, sweeper *pgxpool.Pool, role string) {
	t.Helper()
	ctx := context.Background()
	w := newEraseWorld(t, admin)
	scope := postgres.EraseScope{Tenant: "t", Issuer: "x", Subject: "bert"}
	if _, e := postgres.Erase(ctx, app, scope, w.bucket, 500, "o"); !errors.Is(e, r.ErrDenied) {
		t.Fatal("the application role erased:", e)
	}
	w.exec("REVOKE UPDATE ON reporting_s01.erasures FROM " + role)
	if _, e := postgres.Erase(ctx, sweeper, scope, w.bucket, 500, "o"); !errors.Is(e, r.ErrDenied) || !strings.Contains(e.Error(), "reporting-migrate roles") {
		t.Fatal("a role that cannot record an erasure erased:", e)
	}
	w.expect(nil)
	w.exec("GRANT UPDATE ON reporting_s01.erasures TO " + role)
	w.exec("REVOKE DELETE ON reporting_s01.fills FROM " + role)
	if _, e := postgres.Erase(ctx, sweeper, scope, w.bucket, 500, "o"); !errors.Is(e, r.ErrDenied) || !strings.Contains(e.Error(), "DELETE and UPDATE on fills (run reporting-migrate roles again)") {
		t.Fatal("a role that cannot delete what people filled in erased:", e)
	}
	w.expect(nil)
	w.exec("GRANT DELETE ON reporting_s01.fills TO " + role)
	if got, e := postgres.Erase(ctx, sweeper, scope, w.bucket, 500, "o"); e != nil || !got.Complete() || got.Jobs != 3 || got.Fills != 1 {
		t.Fatalf("the sweep role: %+v %v", got, e)
	}
	w.expect(map[string]kept{"bert finance": {issued: 1, records: 1, reduced: 3, objects: 1}})
	for name, pool := range map[string]*pgxpool.Pool{"the application role": app, "the sweep role": sweeper} {
		if n := count(t, pool, "SELECT count(*) FROM reporting_s01.erasures"); n != 0 {
			t.Errorf("%s sees %d erasures without the worker scope", name, n)
		}
		tx, e := pool.Begin(ctx)
		if e != nil {
			t.Fatal(e)
		}
		seen := func(settings string) (n int) {
			t.Helper()
			if e := tx.QueryRow(ctx, "SELECT count(*) FROM reporting_s01.erasures WHERE "+settings).Scan(&n); e != nil {
				t.Fatal(e)
			}
			return n
		}
		if _, e = tx.Exec(ctx, "SELECT set_config('reporting.tenant','t',true), set_config('reporting.issuer','x',true), set_config('reporting.subject','bert',true)"); e != nil {
			t.Fatal(e)
		}
		if seen("true") != 0 {
			t.Errorf("%s sees the erasures as the person they name", name)
		}
		if _, e = tx.Exec(ctx, "SELECT set_config('reporting.scope','worker',true)"); e != nil {
			t.Fatal(e)
		}
		if seen("subject='bert'") != 1 {
			t.Errorf("%s does not see the record in the worker scope", name)
		}
		_ = tx.Rollback(ctx)
	}
	for _, sql := range []string{"DELETE FROM reporting_s01.erasures", "TRUNCATE reporting_s01.erasures"} {
		for _, pool := range []*pgxpool.Pool{app, sweeper} {
			if _, e := pool.Exec(ctx, sql); sqlState(e) != "42501" {
				t.Errorf("%s: %v", sql, e)
			}
		}
	}
	if e := pgx.BeginFunc(ctx, app, func(tx pgx.Tx) error {
		_, e := tx.Exec(ctx, "INSERT INTO reporting_s01.erasures(run_by,tenant,issuer,issued) VALUES('o','t','x',false)")
		return e
	}); sqlState(e) != "42501" {
		t.Error("the application role writes the record:", e)
	}
	// A store whose record is shown to more than the worker scope, or to nobody, is one the server does not start on.
	const policy = "CREATE POLICY worker ON reporting_s01.erasures AS PERMISSIVE FOR ALL TO PUBLIC USING (current_setting('reporting.scope', true) = 'worker') WITH CHECK (current_setting('reporting.scope', true) = 'worker')"
	for problem, sql := range map[string][2]string{
		"policy worker is missing on erasures":          {"DROP POLICY worker ON reporting_s01.erasures", policy},
		"unexpected policy everybody on erasures":       {"CREATE POLICY everybody ON reporting_s01.erasures USING (true)", "DROP POLICY everybody ON reporting_s01.erasures"},
		"row-level security is not enabled on erasures": {"ALTER TABLE reporting_s01.erasures DISABLE ROW LEVEL SECURITY", "ALTER TABLE reporting_s01.erasures ENABLE ROW LEVEL SECURITY"},
	} {
		w.exec(sql[0])
		if problems, e := postgres.RoleProblems(ctx, app); e != nil || len(problems) != 1 || problems[0] != problem {
			t.Errorf("%s: %v %v", sql[0], problems, e)
		}
		w.exec(sql[1])
	}
	if problems, e := postgres.RoleProblems(ctx, app); e != nil || len(problems) != 0 {
		t.Error("the store as it was:", problems, e)
	}
	w.exec("TRUNCATE reporting_s01.jobs, reporting_s01.assets, reporting_s01.asset_parts, reporting_s01.direct_reads, reporting_s01.erasures")
}

// migrationErasures is migration 024: the table and its one policy, and the way back that is refused while there is a record.
func migrationErasures(t *testing.T, admin *pgxpool.Pool) {
	ctx := context.Background()
	v, known := stepNamed(t, "erasures")
	restoreFixture(t, admin)
	dropSchema(t, admin)
	if e := errors.Join(postgres.Up(ctx, admin, v-1, "test"), postgres.InitProfile(ctx, admin, postgres.ProfileFixture)); e != nil {
		t.Fatal(e)
	}
	before := catalog(t, admin)
	if before != committedCatalog(t, v-1, before, false) {
		t.Fatalf("the store at version %d does not have its committed catalog", v-1)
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
	for _, want := range []string{"rowsecurity erasures enabled=true", "policy erasures worker ALL permissive=PERMISSIVE roles={public}"} {
		if !strings.Contains(at, want) {
			t.Errorf("the catalog does not say %q", want)
		}
	}
	if strings.Contains(at, "policy erasures identity") {
		t.Error("the record of the erasures is shown to a person")
	}
	insert := "INSERT INTO reporting_s01.erasures(run_by,tenant,issuer,subject,integration,issued,artifacts,finished_at,complete) VALUES($1,$2,$3,$4,$5,true,$6,$7,$8)"
	now := time.Now()
	for name, bad := range map[string][]any{
		"nobody ran it":               {"", "t", "x", nil, nil, 0, nil, false},
		"no tenant":                   {"o", "", "x", nil, nil, 0, nil, false},
		"no issuer":                   {"o", "t", "", nil, nil, 0, nil, false},
		"a person without a name":     {"o", "t", "x", "", nil, 0, nil, false},
		"a product without a name":    {"o", "t", "x", nil, "", 0, nil, false},
		"less than nothing":           {"o", "t", "x", nil, nil, -1, nil, false},
		"complete before it was over": {"o", "t", "x", nil, nil, 0, nil, true},
	} {
		if _, e := admin.Exec(ctx, insert, bad...); sqlState(e) != "23514" {
			t.Errorf("%s: %v", name, e)
		}
	}
	if _, e := admin.Exec(ctx, insert, "o", "t", "x", "s", "p", 3, now, true); e != nil {
		t.Fatal(e)
	}
	if e := postgres.Down(ctx, admin, v-1, "test", false); !errors.Is(e, r.ErrDenied) || !strings.Contains(e.Error(), "the record of 1 erasures") {
		t.Fatal("the way down with a record:", e)
	}
	if catalog(t, admin) != at {
		t.Fatal("a refused down changed the store")
	}
	if e := postgres.Down(ctx, admin, v-1, "test", true); e != nil || catalog(t, admin) != before {
		t.Fatal("the accepted down did not give back the catalog of before:", e)
	}
	if e := errors.Join(postgres.Up(ctx, admin, v, "test"), postgres.Down(ctx, admin, v-1, "test", false), postgres.Up(ctx, admin, 0, "test")); e != nil {
		t.Fatal("with no record the way back needs no acceptance:", e)
	}
}
