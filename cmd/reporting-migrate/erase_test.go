package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/user"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/objects"
)

// eraseBeforeTheTime drives the operator's erasure (S33-A) as the sweep role: what it prints and how it ends, for a person with an export, a kept
// issued document and a running job, beside another person whose things stay. What it deletes is held by the store's own tests.
func eraseBeforeTheTime(t *testing.T, admin *pgxpool.Pool, dsn string, expect func([]string, bool, ...string) string) {
	t.Helper()
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := admin.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	count := func(sql string, args ...any) (n int) {
		t.Helper()
		if err := admin.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	exec("TRUNCATE reporting_s01.jobs, reporting_s01.assets, reporting_s01.erasures, reporting_s01.fills")
	id := map[string]string{}
	seed := func(subject string) {
		for _, thing := range []string{"snapshot", "file", "issued", "record", "job"} {
			id[subject+" "+thing] = r.NewID()
		}
		for thing, data := range map[string]string{
			"snapshot": `{}`, "record": `{}`, "file": `{"SnapshotID":"` + id[subject+" snapshot"] + `"}`,
			"issued": `{"SnapshotID":"` + id[subject+" snapshot"] + `","Issue":"r","Prepared":{"Ref":"p"}}`,
		} {
			kind := map[string]string{"snapshot": "snapshot", "record": "issue"}[thing]
			if kind == "" {
				kind = "artifact"
			}
			exec(`INSERT INTO reporting_s01.assets(id,tenant,integration,issuer,subject,kind,data,data_sha256,expires_at)
VALUES($1,'a tenant','i','https://issuer','`+subject+`',$2,$3::jsonb,encode(sha256(convert_to($3::jsonb::text,'UTF8')),'hex'),CASE WHEN $2<>'issue' THEN clock_timestamp()+interval '7 days' END)`, id[subject+" "+thing], kind, data)
		}
		exec(`INSERT INTO reporting_s01.jobs(id,tenant,integration,issuer,subject,kind,state,idem_key,request_hash,source_expires_at,snapshot_id,artifact_id,data,data_sha256)
VALUES($1,'a tenant','i','https://issuer','`+subject+`','export','succeeded',$1,'h',clock_timestamp()+interval '7 days',$2,$3,'{"Query":{}}',encode(sha256(convert_to('{"Query":{}}'::jsonb::text,'UTF8')),'hex'))`, id[subject+" job"], id[subject+" snapshot"], id[subject+" file"])
	}
	seed("one-person")
	seed("another-person")
	for _, subject := range []string{"one-person", "another-person"} {
		exec(`INSERT INTO reporting_s01.fills(id,tenant,issuer,subject,head,data,data_sha256) VALUES($1,'a tenant','https://issuer',$2,'{}','[]',repeat('0',64))`, r.NewID(), subject)
	}
	t.Setenv("REPORTING_STORE_DSN", strings.Replace(dsn, "postgres@", "reporting_cli_sweep_t@", 1))
	defer t.Setenv("REPORTING_STORE_DSN", dsn)
	person := func(more ...string) []string {
		return append([]string{"erase", "--tenant", "a tenant", "--issuer", "https://issuer", "--subject", "one-person"}, more...)
	}
	theirs := func(subject string) int {
		return count("SELECT count(*) FROM reporting_s01.assets WHERE subject=$1", subject)
	}
	const untouched = "not touched: issue records, the audit, designs, reports, schedules, datasets, uploaded files"
	const keptOne = "kept: 1 files of issued documents that are kept beyond their read (--issued-documents takes them too)"
	out := expect(person("--dry-run"), false, "dry run, would erase: 1 artifacts, 1 snapshots, 0 parts of large results, 0 reads, 1 job payloads reduced\nfilled in: 1 records of what people typed into templates would be deleted\n", keptOne, untouched)
	if strings.Contains(out, "one-person") || strings.Contains(out, "a tenant") || strings.Contains(out, "left:") || strings.Contains(out, "objects:") {
		t.Errorf("a dry run says more than counts, or of things that are not there:\n%s", out)
	}
	if theirs("one-person") != 4 || count("SELECT count(*) FROM reporting_s01.erasures") != 0 {
		t.Fatal("a dry run deleted or recorded something")
	}
	if out, err := capture(t, "erase", "--tenant", "a tenant", "--issuer", "https://issuer", "--subject", "nobody-known", "--dry-run"); err == nil || !strings.Contains(err.Error(), "check the tenant, the issuer, the person and the product") || strings.Contains(err.Error()+out, "nobody-known") {
		t.Errorf("a name the store has never seen: %v %q", err, out)
	}
	// With a running job of the person's snapshot nothing of it can go, and the command does not end as if it had.
	exec("UPDATE reporting_s01.jobs SET state='running' WHERE id=$1", id["one-person job"])
	expect(person("--dry-run"), false, "dry run, would erase: 0 artifacts, 0 snapshots", "left: 2 results; 1 jobs of this scope are queued or running")
	if out, err := capture(t, person("--accept-data-loss")...); err == nil || !strings.Contains(err.Error(), "run erase again once its jobs have ended") || !strings.Contains(out, "left: 2 results; 1 jobs of this scope are queued or running") ||
		!strings.Contains(out, "filled in: 1 records of what people typed into templates deleted\n") {
		t.Errorf("half an erasure: %v %q", err, out)
	}
	exec("UPDATE reporting_s01.jobs SET state='succeeded' WHERE id=$1", id["one-person job"])
	out = expect(person("--accept-data-loss", "--batch", "1"), false, "erased: 1 artifacts, 1 snapshots, 0 parts of large results, 0 reads, 1 job payloads reduced\n", keptOne, untouched)
	// What the person filled in waits for no job: the first run took it.
	if n := count("SELECT count(*) FROM reporting_s01.fills WHERE subject='another-person'"); n != 1 || count("SELECT count(*) FROM reporting_s01.fills") != 1 {
		t.Error("what another person filled in went along, or this one's stayed")
	}
	if strings.Contains(out, "left:") || strings.Contains(out, "filled in:") || theirs("one-person") != 2 || theirs("another-person") != 4 {
		t.Errorf("what is there afterwards: %d and %d\n%s", theirs("one-person"), theirs("another-person"), out)
	}
	expect(person("--accept-data-loss", "--issued-documents"), false, "erased: 1 artifacts, 0 snapshots", untouched)
	if theirs("one-person") != 1 || theirs("another-person") != 4 {
		t.Error("the issued document stayed, its record went, or another person's went along")
	}
	by := "reporting-migrate"
	if u, err := user.Current(); err == nil && u.Username != "" {
		by += ":" + u.Username
	}
	if n := count("SELECT count(*) FROM reporting_s01.erasures WHERE run_by=$1 AND subject='one-person' AND integration IS NULL AND finished_at IS NOT NULL", by); n != 3 {
		t.Error("the erasures that ran are recorded with who ran them:", n)
	}

	// The files in an object store: without its flags nothing is erased; with them the file goes with its row.
	endpoint, access, secret := os.Getenv("REPORTING_OBJECT_STORE_TEST_ENDPOINT"), os.Getenv("REPORTING_OBJECT_STORE_TEST_ACCESS_KEY"), os.Getenv("REPORTING_OBJECT_STORE_TEST_SECRET_KEY")
	if endpoint == "" || access == "" || secret == "" {
		if os.Getenv("REPORTING_OBJECT_STORE_REQUIRE") == "1" {
			t.Fatal("required object store endpoint and keys missing")
		}
		return
	}
	const bucket = "reporting-test-s04e"
	client, err := objects.NewS3(objects.S3{Endpoint: endpoint, Bucket: bucket, Region: "us-east-1", AccessKey: access, SecretKey: secret, LoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = objects.CreateBucketForTests(ctx, client); err != nil {
		t.Fatal(err)
	}
	t.Setenv(objects.AccessKeyEnv, access)
	t.Setenv(objects.SecretKeyEnv, secret)
	file := id["another-person file"]
	sum := sha256.Sum256([]byte("PK"))
	if err = client.Put(ctx, r.ObjectKey(file), []byte("PK"), hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Delete(context.Background(), r.ObjectKey(file)) })
	exec(`UPDATE reporting_s01.assets SET data = data || jsonb_build_object('Object', $2::text) WHERE id=$1`, file, r.ObjectKey(file))
	tenant := []string{"erase", "--tenant", "a tenant", "--issuer", "https://issuer", "--whole-tenant"}
	flags := []string{"--object-store-endpoint=" + endpoint, "--object-store-bucket=" + bucket, "--object-store-loopback-http"}
	expect(append(tenant, "--dry-run"), false, "objects: 1 files in the object store would be deleted\nobjects: without the object store flags erase refuses to run\n")
	if _, err := capture(t, append(tenant, "--accept-data-loss")...); err == nil || !strings.Contains(err.Error(), "1 files of this scope are in an object store") || theirs("another-person") != 4 {
		t.Error("without the object store flags:", err)
	}
	if out = expect(append(append(tenant, "--dry-run"), flags...), false, "objects: 1 files in the object store would be deleted\n"); strings.Contains(out, "refuses to run") {
		t.Error("with the flags the command says that it would refuse to run")
	}
	expect(append(append(tenant, "--accept-data-loss"), flags...), false, "erased: 1 artifacts, 1 snapshots", "objects: 1 files in the object store deleted\n")
	if _, err := client.Get(ctx, r.ObjectKey(file), hex.EncodeToString(sum[:]), 2); err == nil {
		t.Error("the file is still in the object store")
	}
	if theirs("another-person") != 2 {
		t.Error("the tenant's results, but for the issued document and its record, should be gone:", theirs("another-person"))
	}
}
