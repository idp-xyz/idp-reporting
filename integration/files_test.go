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

	directsource "idp.local/reporting/adapters/direct"
	"idp.local/reporting/privatedocs"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/memory"
	"idp.local/reporting/storage/postgres"
)

// contentOf is a table of names and numbers, each row "name|number"; an empty cell is no value.
func contentOf(rows ...string) directsource.FileContent {
	c := directsource.FileContent{Columns: []directsource.SourceColumn{{Name: "名\u2028称 <&>", Type: "string", Family: "string", Nullable: true}, {Name: "amount", Type: "decimal(9,2)", Family: "decimal", Nullable: true}}}
	for _, line := range rows {
		cells := strings.Split(line, "|")
		row := make([]*string, len(cells))
		for i := range cells {
			if cells[i] != "" {
				row[i] = &cells[i]
			}
		}
		c.Rows = append(c.Rows, row)
	}
	return c
}

// S31-F: the files people keep in the platform, the same on the memory and the PostgreSQL stores: versions whose rows are never changed, one of them in force
// by a second person's word, rows that can be removed, and nothing of one space or product seen from another.
func runFileContract(t *testing.T, s directsource.FileStore) {
	ctx := context.Background()
	space := datasetSpaceOf("t", "wms")
	ada, bob := person("ada"), person("bob")
	fails := func(what string, e, want error) {
		t.Helper()
		if !errors.Is(e, want) {
			t.Errorf("%s: %v, want %v", what, e, want)
		}
	}
	first, second := contentOf("甲\n乙|1.50", "|-3", "\"x\"|"), contentOf("甲|1.5")
	v, e := s.SaveFile(ctx, space, ada, "budget", "预算", 0, first)
	if e != nil || v.Version != 1 || v.Name != "预算" || v.Rows != 3 || v.SavedBy != ada || v.SavedAt.IsZero() || v.Emptied || r.Digest(v.Content) != r.Digest(first) {
		t.Fatalf("%+v %v", v, e)
	}
	*v.Content.Rows[0][1] = "9" // the caller's own copy
	if v, e = s.SaveFile(ctx, space, bob, "budget", "预算 2027", 1, second); e != nil || v.Version != 2 {
		t.Fatalf("%+v %v", v, e)
	}
	_, e = s.SaveFile(ctx, space, ada, "budget", "x", 0, first)
	fails("a new file under a taken id", e, r.ErrConflict)
	_, e = s.SaveFile(ctx, space, ada, "budget", "x", 1, first)
	fails("a version after one that is not the latest", e, r.ErrConflict)
	_, e = s.SaveFile(ctx, space, ada, "none", "x", 1, first)
	fails("a second version of nothing", e, r.ErrNotFound)
	_, e = s.SaveFile(ctx, space, "", "other", "x", 0, first)
	fails("saved by nobody", e, r.ErrDenied)
	_, e = s.SaveFile(ctx, r.Owner{Identity: r.Identity{Tenant: "t", Issuer: "i", Subject: "ada"}, Integration: "wms"}, ada, "other", "x", 0, first)
	fails("in a person's own space", e, r.ErrDenied)
	misfit, absent, twice, narrow := contentOf("a|1,000"), contentOf("a|"), contentOf("a|1"), contentOf("a|1")
	absent.Columns[1].Nullable = false
	twice.Columns[1].Name = twice.Columns[0].Name
	narrow.Rows[0] = narrow.Rows[0][:1]
	for what, bad := range map[string]directsource.FileContent{"no rows": contentOf(), "no columns": {}, "a value that is not its column's": misfit, "no value where there is always one": absent, "two columns of a name": twice, "a row too short": narrow} {
		_, e = s.SaveFile(ctx, space, ada, "other", "x", 0, bad)
		fails(what, e, r.ErrInvalid)
	}
	for what, bad := range map[string][2]string{"no id": {"", "x"}, "an id with a space": {"a b", "x"}, "no name": {"other", ""}, "a name of two lines": {"other", "a\nb"}} {
		_, e = s.SaveFile(ctx, space, ada, bad[0], bad[1], 0, first)
		fails(what, e, r.ErrInvalid)
	}

	for version, want := range map[int]directsource.FileContent{0: second, 1: first, 2: second} {
		if v, e = s.File(ctx, space, "budget", version); e != nil || r.Digest(v.Content) != r.Digest(want) || version != 0 && v.Version != version {
			t.Errorf("version %d: %+v %v", version, v, e)
		}
	}
	for _, version := range []int{3, -1, 5000} {
		_, e = s.File(ctx, space, "budget", version)
		fails(fmt.Sprintf("version %d", version), e, r.ErrNotFound)
	}
	_, e = s.CurrentFile(ctx, space, "budget")
	fails("a file nobody confirmed", e, r.ErrNotFound)
	for what, other := range map[string]r.Owner{"another product": datasetSpaceOf("t", "erp"), "another tenant": datasetSpaceOf("u", "wms")} {
		_, e = s.File(ctx, other, "budget", 1)
		fails(what, e, r.ErrNotFound)
		_, e = s.CurrentFile(ctx, other, "budget")
		fails(what, e, r.ErrNotFound)
		_, e = s.FileVersions(ctx, other, "budget")
		fails(what, e, r.ErrNotFound)
		_, e = s.FileRelease(ctx, other, "budget")
		fails(what, e, r.ErrNotFound)
		_, e = s.ReleaseFile(ctx, other, bob, "budget", "confirm", 1, 0)
		fails(what, e, r.ErrNotFound)
		fails(what, s.EmptyFileVersion(ctx, other, "budget", 1), r.ErrNotFound)
		fails(what, s.DeleteFile(ctx, other, "budget"), r.ErrNotFound)
		if list, e := s.Files(ctx, other); e != nil || len(list) != 0 {
			t.Errorf("%s: %v %v", what, list, e)
		}
	}

	release := func(approver, action string, version, expected int) (directsource.FileRelease, error) {
		return s.ReleaseFile(ctx, space, approver, "budget", action, version, expected)
	}
	_, e = release(ada, "confirm", 1, 0)
	fails("confirmed by who saved it", e, privatedocs.ErrApprovalRequired)
	_, e = release("", "confirm", 1, 0)
	fails("confirmed by nobody", e, r.ErrDenied)
	_, e = release(bob, "confirm", 3, 0)
	fails("a version that is not", e, r.ErrInvalid)
	_, e = release(bob, "publish", 1, 0)
	fails("an action that is not", e, r.ErrInvalid)
	_, e = release(bob, "suspend", 1, 0)
	fails("out of force what is not in it", e, r.ErrConflict)
	_, e = release(bob, "confirm", 1, 1)
	fails("a revision nobody saw", e, r.ErrConflict)
	state, e := release(bob, "confirm", 1, 0)
	if e != nil || state.Revision != 1 || state.Current != 1 || len(state.History) != 1 || state.History[0].At.IsZero() {
		t.Fatalf("%+v %v", state, e)
	}
	_, e = release(bob, "confirm", 1, 1)
	fails("confirmed twice", e, r.ErrConflict)
	if v, e = s.CurrentFile(ctx, space, "budget"); e != nil || v.Version != 1 || r.Digest(v.Content) != r.Digest(first) {
		t.Fatalf("%+v %v", v, e)
	}
	if state, e = release(ada, "confirm", 2, 1); e != nil || state.Current != 2 {
		t.Fatalf("%+v %v", state, e)
	}
	if v, e = s.CurrentFile(ctx, space, "budget"); e != nil || v.Version != 2 {
		t.Fatalf("%+v %v", v, e)
	}
	list, e := s.Files(ctx, space)
	if e != nil || len(list) != 1 || list[0].ID != "budget" || list[0].Name != "预算 2027" || list[0].Latest != 2 || list[0].Current != 2 || list[0].Revision != 2 || list[0].Rows != 1 || list[0].SavedAt.IsZero() {
		t.Fatalf("%+v %v", list, e)
	}
	fails("deleted while in force", s.DeleteFile(ctx, space, "budget"), r.ErrConflict)
	fails("emptied while in force", s.EmptyFileVersion(ctx, space, "budget", 2), r.ErrConflict)
	fails("a version that is not", s.EmptyFileVersion(ctx, space, "budget", 9), r.ErrNotFound)

	// Rows that are removed are gone, and that they were there is not.
	if e = s.EmptyFileVersion(ctx, space, "budget", 1); e != nil {
		t.Fatal(e)
	}
	fails("emptied twice", s.EmptyFileVersion(ctx, space, "budget", 1), r.ErrNotFound)
	if v, e = s.File(ctx, space, "budget", 1); e != nil || !v.Emptied || v.Rows != 3 || v.SavedBy != ada || v.Content.Rows != nil || v.Content.Columns != nil {
		t.Errorf("%+v %v", v, e)
	}
	_, e = release(bob, "confirm", 1, 2)
	fails("an emptied version", e, r.ErrConflict)
	versions, e := s.FileVersions(ctx, space, "budget")
	if e != nil || len(versions) != 2 || versions[0].Version != 2 || versions[0].Name != "预算 2027" || versions[0].Emptied || versions[0].Content.Rows != nil || versions[1].Version != 1 || !versions[1].Emptied || versions[1].Rows != 3 || versions[1].SavedBy != ada {
		t.Errorf("%+v %v", versions, e)
	}

	if state, e = release(ada, "suspend", 2, 2); e != nil || state.Current != 0 {
		t.Fatalf("%+v %v", state, e)
	}
	_, e = s.CurrentFile(ctx, space, "budget")
	fails("a file out of force", e, r.ErrNotFound)
	again, e := s.FileRelease(ctx, space, "budget")
	said := []string{}
	for _, h := range again.History {
		said = append(said, fmt.Sprintf("%d %s %d", h.Revision, h.Action, h.Version))
	}
	if got := strings.Join(said, "; "); e != nil || r.Digest(again) != r.Digest(state) || got != "1 confirm 1; 2 confirm 2; 3 suspend 2" {
		t.Error(got, e)
	}
	if e = s.DeleteFile(ctx, space, "budget"); e != nil {
		t.Fatal(e)
	}
	fails("deleted twice", s.DeleteFile(ctx, space, "budget"), r.ErrNotFound)
	_, e = s.File(ctx, space, "budget", 2)
	fails("a version of a deleted file", e, r.ErrNotFound)
	_, e = s.FileVersions(ctx, space, "budget")
	fails("the versions of a deleted file", e, r.ErrNotFound)
	_, e = s.SaveFile(ctx, space, ada, "budget", "x", 2, first)
	fails("a version after the deletion", e, r.ErrNotFound)
	_, e = s.SaveFile(ctx, space, ada, "budget", "x", 0, first)
	fails("a deleted file's id", e, r.ErrConflict)
	if list, e = s.Files(ctx, space); e != nil || len(list) != 0 {
		t.Fatalf("%+v %v", list, e)
	}
	if _, e = s.SaveFile(ctx, datasetSpaceOf("t", "erp"), ada, "budget", "x", 0, first); e != nil {
		t.Error("the same id in another product:", e)
	}
	ended, cancel := context.WithCancel(ctx)
	cancel()
	_, e = s.Files(ended, space)
	fails("an ended request", e, context.Canceled)
}

// runFileBounds fills a product and a file to their bounds.
func runFileBounds(t *testing.T, s directsource.FileStore) {
	ctx := context.Background()
	space, ada, bob := datasetSpaceOf("full", "wms"), person("ada"), person("bob")
	save := func(id string, expected int) error {
		_, e := s.SaveFile(ctx, space, ada, id, "x", expected, contentOf("a|1"))
		return e
	}
	for n := range directsource.MaxFileVersions {
		if e := save("a", n); e != nil {
			t.Fatal(n, e)
		}
	}
	if e := save("a", directsource.MaxFileVersions); !errors.Is(e, r.ErrBudget) {
		t.Error("a version too many:", e)
	}
	if v, e := s.File(ctx, space, "a", directsource.MaxFileVersions); e != nil || v.Version != directsource.MaxFileVersions {
		t.Error(v.Version, e)
	}
	for n := range directsource.MaxFiles - 1 {
		if e := save(fmt.Sprintf("c%d", n), 0); e != nil {
			t.Fatal(n, e)
		}
	}
	if e := save("one-more", 0); !errors.Is(e, r.ErrBudget) {
		t.Error("a file too many:", e)
	}
	if e := save("c1", 0); !errors.Is(e, r.ErrConflict) {
		t.Error("a taken id in a full product:", e)
	}
	if e := s.DeleteFile(ctx, space, "c0"); e != nil {
		t.Fatal(e)
	}
	if e := save("one-more", 0); e != nil {
		t.Error("room was made for one:", e)
	}
	for n := range directsource.MaxFileReleases + 1 {
		action := "confirm"
		if n%2 == 1 {
			action = "suspend"
		}
		if _, e := s.ReleaseFile(ctx, space, bob, "c1", action, 1, n); (n < directsource.MaxFileReleases) != (e == nil) || e != nil && !errors.Is(e, r.ErrBudget) {
			t.Fatal(n, e)
		}
		if _, isMemory := s.(*memory.Store); !isMemory && n > 20 {
			break // a release reads the whole history: the rule is direct.CheckFileRelease's, and the memory store asks it too
		}
	}
}

func TestMemoryFileContract(t *testing.T) {
	s := memory.New(time.Now)
	runFileContract(t, s)
	runFileBounds(t, s)
}

func cleanFiles(p *pgxpool.Pool) {
	_, _ = p.Exec(context.Background(), "DELETE FROM reporting_s01.file_releases; DELETE FROM reporting_s01.file_versions; DELETE FROM reporting_s01.files")
}

func TestPostgresFileContract(t *testing.T) {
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
	cleanFiles(admin)
	t.Cleanup(func() { cleanFiles(admin) })
	t.Run("contract", func(t *testing.T) { runFileContract(t, store) })
	t.Run("bounds", func(t *testing.T) { runFileBounds(t, store) })
	space, ada, bob := datasetSpaceOf("t", "race"), person("ada"), person("bob")
	once := func(what string, want error, call func(n int) error) {
		t.Helper()
		var wg sync.WaitGroup
		errs := make([]error, 8)
		for n := range errs {
			wg.Go(func() { errs[n] = call(n) })
		}
		wg.Wait()
		ok := 0
		for _, e := range errs {
			if e == nil {
				ok++
			} else if !errors.Is(e, want) {
				t.Errorf("%s: %v, want %v", what, e, want)
			}
		}
		if ok != 1 {
			t.Errorf("%s: %d times", what, ok)
		}
	}
	save := func(expected int) func(int) error {
		return func(int) error {
			_, e := store.SaveFile(ctx, space, ada, "one", "x", expected, contentOf("a|1"))
			return e
		}
	}
	once("one id", r.ErrConflict, save(0))
	once("the second version", r.ErrConflict, save(1))
	once("the first release", r.ErrConflict, func(n int) error { _, e := store.ReleaseFile(ctx, space, bob, "one", "confirm", n%2+1, 0); return e })
	full := datasetSpaceOf("full", "wms")
	if e := store.DeleteFile(ctx, full, "c2"); e != nil {
		t.Fatal(e)
	}
	once("the last place", r.ErrBudget, func(n int) error {
		_, e := store.SaveFile(ctx, full, ada, fmt.Sprintf("last%d", n), "x", 0, contentOf("a|1"))
		return e
	})
	t.Run("the_most_a_file_may_hold", func(t *testing.T) {
		most := directsource.FileContent{}
		for i := range 20 {
			most.Columns = append(most.Columns, directsource.SourceColumn{Name: fmt.Sprint("c", i), Type: "string", Family: "string"})
		}
		text := strings.Repeat("字", 5)
		for range directsource.MaxFileRows {
			row := make([]*string, 20)
			for i := range row {
				row[i] = &text
			}
			most.Rows = append(most.Rows, row)
		}
		if _, e := store.SaveFile(ctx, space, ada, "most", "x", 0, most); e != nil {
			t.Fatal(e)
		}
		if v, e := store.File(ctx, space, "most", 1); e != nil || r.Digest(v.Content) != r.Digest(most) {
			t.Error("not what was saved:", e)
		}
		long := strings.Repeat("字", 7)
		for _, row := range most.Rows {
			for i := range row {
				row[i] = &long
			}
		}
		if _, e := store.SaveFile(ctx, space, ada, "more", "x", 0, most); !errors.Is(e, r.ErrInvalid) {
			t.Error("more bytes than a file may have:", e)
		}
	})
	t.Run("what_was_changed_in_the_database_is_found", func(t *testing.T) {
		exec := func(sql string) {
			t.Helper()
			if _, e := admin.Exec(ctx, sql); e != nil {
				t.Fatal(e)
			}
		}
		exec(`UPDATE reporting_s01.files SET current = 0 WHERE integration='race' AND id='one'`)
		if _, e := store.FileRelease(ctx, space, "one"); !errors.Is(e, r.ErrIntegrity) {
			t.Error("a file out of force without a release:", e)
		}
		exec(`UPDATE reporting_s01.file_versions SET row_count = 2 WHERE integration='race' AND file_id='one' AND version=1`)
		if _, e := store.File(ctx, space, "one", 1); !errors.Is(e, r.ErrIntegrity) {
			t.Error("another count:", e)
		}
		exec(`UPDATE reporting_s01.file_versions SET data = jsonb_set(data, '{rows,0,1}', '"2"') WHERE integration='race' AND file_id='one' AND version=2`)
		if _, e := store.File(ctx, space, "one", 2); !errors.Is(e, r.ErrIntegrity) {
			t.Error("another value:", e)
		}
	})
}

// files (020), as the application role: the whole contract under the policies; nobody sees a file without the space's context, a worker's
// included; a version's rows can be removed and nothing of it replaced, and nothing is deleted.
func (w *rlsWorld) files(t *testing.T) {
	ctx := context.Background()
	cleanFiles(w.admin)
	t.Cleanup(func() { cleanFiles(w.admin) })
	runFileContract(t, w.store)
	space, other := datasetSpaceOf("t", "wms"), datasetSpaceOf("u", "wms")
	for _, s := range []r.Owner{space, other} {
		if _, e := w.store.SaveFile(ctx, s, person("ada"), "theirs", "x", 0, contentOf("a|1")); e != nil {
			t.Fatal(e)
		}
		if _, e := w.store.ReleaseFile(ctx, s, person("bob"), "theirs", "confirm", 1, 0); e != nil {
			t.Fatal(e)
		}
	}
	ada := r.Identity{Tenant: "t", Issuer: "i", Subject: "ada"}
	for _, table := range []string{"files", "file_versions", "file_releases"} {
		all := "SELECT count(*) FROM reporting_s01." + table
		total, mine := count(t, w.admin, all), count(t, w.admin, all+" WHERE tenant='t'")
		if mine == 0 || total <= mine {
			t.Fatalf("%d rows of %s, %d of them one tenant's", total, table, mine)
		}
		if n := count(t, w.app, all); n != 0 {
			t.Errorf("%d rows of %s without a context", n, table)
		}
		for what, settings := range map[string][][2]string{"the worker scope": {{"reporting.scope", "worker"}}, "a person of the tenant": settingsOf(ada)} {
			inTx(t, w.app, settings, func(tx pgx.Tx) {
				if n := count(t, tx, all); n != 0 {
					t.Errorf("%s sees %d rows of %s", what, n, table)
				}
			})
		}
		inTx(t, w.app, settingsOf(space.Identity), func(tx pgx.Tx) {
			if n := count(t, tx, all); n != mine {
				t.Errorf("the space sees %d rows of %s, want %d", n, table, mine)
			}
			if _, e := tx.Exec(ctx, "DELETE FROM reporting_s01."+table); e == nil {
				t.Errorf("the application role deleted from %s", table)
			}
		})
	}
	for what, sql := range map[string]string{
		"other rows":     `UPDATE reporting_s01.file_versions SET data = jsonb_set(data, '{rows,0,1}', '"2"') WHERE file_id='theirs'`,
		"another person": `UPDATE reporting_s01.file_versions SET saved_by = repeat('0',64) WHERE file_id='theirs'`,
		"another tenant": `UPDATE reporting_s01.file_versions SET data = NULL, tenant = 'u' WHERE file_id='theirs'`,
	} {
		inTx(t, w.app, settingsOf(space.Identity), func(tx pgx.Tx) {
			if _, e := tx.Exec(ctx, sql); !isRLS(e) {
				t.Errorf("a version was given %s: %v", what, e)
			}
		})
	}
	inTx(t, w.app, settingsOf(space.Identity), func(tx pgx.Tx) {
		if _, e := tx.Exec(ctx, "UPDATE reporting_s01.file_releases SET version=version"); e == nil {
			t.Error("the application role updated a release")
		}
	})
	inTx(t, w.app, settingsOf(space.Identity), func(tx pgx.Tx) {
		if _, e := tx.Exec(ctx, `INSERT INTO reporting_s01.file_releases(tenant,issuer,subject,integration,file_id,revision,action,version) VALUES('u','i','~team','wms','theirs',2,'suspend',1)`); !isRLS(e) {
			t.Error("a release in another tenant:", e)
		}
	})
}

// migrationFiles qualifies the step 020 as migrationDatasets does 019.
func migrationFiles(t *testing.T, admin *pgxpool.Pool) {
	ctx := context.Background()
	step, _ := stepNamed(t, "files")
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
	for _, want := range []string{"rowsecurity files enabled=true", "rowsecurity file_versions enabled=true", "rowsecurity file_releases enabled=true", "policy files identity ALL permissive=PERMISSIVE roles={public}",
		"policy file_versions identity SELECT", "policy file_versions space INSERT", "policy file_versions emptied UPDATE", "policy file_releases identity SELECT", "policy file_releases space INSERT"} {
		if !strings.Contains(after, want) {
			t.Errorf("the catalog does not say %q", want)
		}
	}
	insert := `INSERT INTO reporting_s01.files(tenant,issuer,subject,integration,id,latest,state,current) VALUES('t','i',$1,'p',$2,1,$3,$4)`
	for _, bad := range [][]any{{"ada", "x", "active", 0}, {"~team", "a b", "active", 0}, {"~team", "", "active", 0}, {"~team", "x", "deleted", 1}, {"~team", "x", "active", 2}, {"~team", "x", "active", -1}, {"~team", "x", "gone", 0}} {
		if _, e := admin.Exec(ctx, insert, bad...); sqlState(e) != "23514" {
			t.Errorf("%v was taken: %v", bad, e)
		}
	}
	event := `INSERT INTO reporting_s01.audit_events(id,tenant,issuer,subject,action,object_kind,object_id,outcome) VALUES($1,'t','i','ada','design.change','file','x','succeeded')`
	if _, e := admin.Exec(ctx, event, r.NewID()); e != nil {
		t.Fatal(e)
	}
	if _, e := admin.Exec(ctx, insert, "~team", "x", "active", 1); e != nil {
		t.Fatal(e)
	}
	if e := postgres.Down(ctx, admin, step-1, "test", false); !errors.Is(e, r.ErrDenied) || !strings.Contains(e.Error(), "1 files that people keep") {
		t.Fatal("the way down with a file:", e)
	}
	if e := postgres.Down(ctx, admin, step-1, "test", true); e != nil {
		t.Fatal(e)
	}
	if got := catalog(t, admin); got != before {
		t.Fatalf("the way down did not give back the catalog of before:\n%s", got)
	}
	if n := count(t, admin, "SELECT count(*) FROM reporting_s01.audit_events"); n != 0 {
		t.Errorf("%d events of files are left", n)
	}
	if e := postgres.Up(ctx, admin, 0, "test"); e != nil {
		t.Fatal(e)
	}
}

// The history of a file is one a store could have written, or it is refused.
func TestReplayFileEvents(t *testing.T) {
	events := func(words ...string) []directsource.FileEvent {
		out := []directsource.FileEvent{}
		for i, w := range words {
			action, version, _ := strings.Cut(w, " ")
			n := 0
			_, _ = fmt.Sscan(version, &n)
			out = append(out, directsource.FileEvent{Revision: i + 1, Action: action, Version: n})
		}
		return out
	}
	for want, good := range map[int][]directsource.FileEvent{0: events(), 1: events("confirm 1"), 3: events("confirm 1", "suspend 1", "confirm 2", "confirm 3")} {
		if got, ok := directsource.ReplayFileEvents(good); !ok || got != want {
			t.Errorf("%v: %d %v", good, got, ok)
		}
	}
	gap := events("confirm 1", "confirm 2")
	gap[1].Revision = 3
	for i, bad := range [][]directsource.FileEvent{events("suspend 1"), events("confirm 1", "confirm 1"), events("confirm 1", "suspend 2"), events("confirm 0"), events("publish 1"), gap, slices.Concat(events("confirm 1"), events("suspend 1"))} {
		if got, ok := directsource.ReplayFileEvents(bad); ok {
			t.Errorf("history %d leaves %d", i, got)
		}
	}
}
