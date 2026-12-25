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

func datasetSpaceOf(tenant, product string) r.Owner {
	return r.Owner{Identity: r.Identity{Tenant: tenant, Issuer: "i", Subject: "~team"}, Integration: product}
}

func datasetOf(id, name string) directsource.Definition {
	return directsource.Definition{ID: id, Name: name, Description: "引号 <&>\u2028", Relation: directsource.Relation{Schema: "wms", Name: "stock"}, Timezone: "Asia/Shanghai", Scope: "warehouse",
		Columns: []directsource.Column{{ID: "item", Label: "物料", Role: "dimension", Type: "string", Source: "item"}, {ID: "qty", Label: "数量", Role: "metric", Type: "decimal", Scale: 3, Source: "qty", Aggregation: "sum"}},
		Filters: []r.FilterSpec{{Field: "item", Operators: []string{"eq"}}}}
}

func person(name string) string {
	return r.ActorDigest(r.Identity{Tenant: "t", Issuer: "i", Subject: name})
}

// S31-B: the datasets made in the platform, the same on the memory and the PostgreSQL stores: versions that are never changed, publications by a
// second person, several versions published at once, and nothing of one space or product seen from another.
func runDatasetContract(t *testing.T, s directsource.DatasetStore) {
	ctx := context.Background()
	space := datasetSpaceOf("t", "wms")
	ada, bob := person("ada"), person("bob")
	fails := func(what string, e, want error) {
		t.Helper()
		if !errors.Is(e, want) {
			t.Errorf("%s: %v, want %v", what, e, want)
		}
	}
	first := datasetOf("stock", "库存")
	v, e := s.SaveDataset(ctx, space, ada, 0, first)
	if e != nil || v.Version != 1 || v.SavedBy != ada || v.SavedAt.IsZero() || v.Definition.Digest() != first.Digest() {
		t.Fatalf("%+v %v", v, e)
	}
	v.Definition.Columns[0].Label = "changed by the caller"
	second := datasetOf("stock", "现存量")
	if v, e = s.SaveDataset(ctx, space, bob, 1, second); e != nil || v.Version != 2 {
		t.Fatalf("%+v %v", v, e)
	}
	_, e = s.SaveDataset(ctx, space, ada, 0, first)
	fails("a new dataset under a taken id", e, r.ErrConflict)
	_, e = s.SaveDataset(ctx, space, ada, 1, first)
	fails("a version after one that is not the latest", e, r.ErrConflict)
	_, e = s.SaveDataset(ctx, space, ada, 1, datasetOf("none", "x"))
	fails("a second version of nothing", e, r.ErrNotFound)
	_, e = s.SaveDataset(ctx, space, ada, -1, first)
	fails("a version before the first", e, r.ErrInvalid)
	_, e = s.SaveDataset(ctx, space, "", 0, datasetOf("other", "x"))
	fails("saved by nobody", e, r.ErrDenied)
	_, e = s.SaveDataset(ctx, r.Owner{Identity: r.Identity{Tenant: "t", Issuer: "i", Subject: "ada"}, Integration: "wms"}, ada, 0, datasetOf("other", "x"))
	fails("in a person's own space", e, r.ErrDenied)
	bad := datasetOf("other", "x")
	bad.Columns = nil
	_, e = s.SaveDataset(ctx, space, ada, 0, bad)
	fails("a definition that is not one", e, r.ErrInvalid)

	for version, want := range map[int]directsource.Definition{0: second, 1: first, 2: second} {
		if v, e = s.Dataset(ctx, space, "stock", version); e != nil || v.Definition.Digest() != want.Digest() || version != 0 && v.Version != version {
			t.Errorf("version %d: %+v %v", version, v, e)
		}
	}
	for _, version := range []int{3, -1, 1000} {
		_, e = s.Dataset(ctx, space, "stock", version)
		fails(fmt.Sprintf("version %d", version), e, r.ErrNotFound)
	}
	for what, other := range map[string]r.Owner{"another product": datasetSpaceOf("t", "erp"), "another tenant": datasetSpaceOf("u", "wms")} {
		_, e = s.Dataset(ctx, other, "stock", 1)
		fails(what, e, r.ErrNotFound)
		_, e = s.DatasetRelease(ctx, other, "stock")
		fails(what, e, r.ErrNotFound)
		_, e = s.ReleaseDataset(ctx, other, bob, "stock", "publish", 1, 0)
		fails(what, e, r.ErrNotFound)
		fails(what, s.DeleteDataset(ctx, other, "stock"), r.ErrNotFound)
		if list, e := s.Datasets(ctx, other); e != nil || len(list) != 0 {
			t.Errorf("%s: %v %v", what, list, e)
		}
	}

	// Publications: another person's, against the revision that was seen, one version at a time and several at once.
	release := func(approver, action string, version, expected int) (directsource.DatasetRelease, error) {
		return s.ReleaseDataset(ctx, space, approver, "stock", action, version, expected)
	}
	_, e = release(ada, "publish", 1, 0)
	fails("published by who saved it", e, privatedocs.ErrApprovalRequired)
	_, e = release("", "publish", 1, 0)
	fails("published by nobody", e, r.ErrDenied)
	_, e = release(bob, "publish", 3, 0)
	fails("a version that is not", e, r.ErrInvalid)
	_, e = release(bob, "approve", 1, 0)
	fails("an action that is not", e, r.ErrInvalid)
	_, e = release(bob, "withdraw", 1, 0)
	fails("a withdrawal of what is not published", e, r.ErrConflict)
	_, e = release(bob, "publish", 1, 1)
	fails("a revision nobody saw", e, r.ErrConflict)
	state, e := release(bob, "publish", 1, 0)
	if e != nil || state.Revision != 1 || !slices.Equal(state.Published, []int{1}) || len(state.History) != 1 || state.History[0].At.IsZero() {
		t.Fatalf("%+v %v", state, e)
	}
	_, e = release(bob, "publish", 1, 1)
	fails("published twice", e, r.ErrConflict)
	_, e = release(bob, "publish", 2, 1)
	fails("the second version by who saved it", e, privatedocs.ErrApprovalRequired)
	if state, e = release(ada, "publish", 2, 1); e != nil || !slices.Equal(state.Published, []int{1, 2}) {
		t.Fatalf("%+v %v", state, e)
	}
	published, e := s.PublishedDatasets(ctx, space)
	if e != nil || len(published) != 2 || published[0].Ref() != (r.Ref{ID: "stock", Version: "1"}) || published[1].Ref() != (r.Ref{ID: "stock", Version: "2"}) || published[0].Definition.Digest() != first.Digest() || published[1].Definition.Digest() != second.Digest() {
		t.Fatalf("%+v %v", published, e)
	}
	list, e := s.Datasets(ctx, space)
	if e != nil || len(list) != 1 || list[0].ID != "stock" || list[0].Name != "现存量" || list[0].Description != second.Description || list[0].Latest != 2 || list[0].Revision != 2 || !slices.Equal(list[0].Published, []int{1, 2}) || list[0].SavedAt.IsZero() {
		t.Fatalf("%+v %v", list, e)
	}
	fails("deleted while published", s.DeleteDataset(ctx, space, "stock"), r.ErrConflict)
	// A withdrawal needs no second person, and a version can be published again.
	if state, e = release(bob, "withdraw", 2, 2); e != nil || !slices.Equal(state.Published, []int{1}) {
		t.Fatalf("%+v %v", state, e)
	}
	if state, e = release(ada, "publish", 2, 3); e != nil || !slices.Equal(state.Published, []int{1, 2}) {
		t.Fatalf("%+v %v", state, e)
	}
	if _, e = release(ada, "withdraw", 2, 4); e != nil {
		t.Fatal(e)
	}
	if state, e = release(ada, "withdraw", 1, 5); e != nil || len(state.Published) != 0 || state.Published == nil {
		t.Fatalf("%+v %v", state, e)
	}
	again, e := s.DatasetRelease(ctx, space, "stock")
	if e != nil || r.Digest(again) != r.Digest(state) || again.Revision != 6 {
		t.Fatalf("%+v %v", again, e)
	}
	said := []string{}
	for _, h := range again.History {
		said = append(said, fmt.Sprintf("%d %s %d", h.Revision, h.Action, h.Version))
	}
	if got := strings.Join(said, "; "); got != "1 publish 1; 2 publish 2; 3 withdraw 2; 4 publish 2; 5 withdraw 2; 6 withdraw 1" {
		t.Error(got)
	}
	if published, e = s.PublishedDatasets(ctx, space); e != nil || len(published) != 0 {
		t.Fatalf("%+v %v", published, e)
	}
	// A deleted dataset is gone from every answer, and its id is not given again.
	if e = s.DeleteDataset(ctx, space, "stock"); e != nil {
		t.Fatal(e)
	}
	fails("deleted twice", s.DeleteDataset(ctx, space, "stock"), r.ErrNotFound)
	_, e = s.Dataset(ctx, space, "stock", 1)
	fails("a version of a deleted dataset", e, r.ErrNotFound)
	_, e = s.SaveDataset(ctx, space, ada, 2, first)
	fails("a version after the deletion", e, r.ErrNotFound)
	_, e = s.SaveDataset(ctx, space, ada, 0, first)
	fails("a deleted dataset's id", e, r.ErrConflict)
	_, e = release(ada, "publish", 2, 6)
	fails("a publication of a deleted dataset", e, r.ErrNotFound)
	if list, e = s.Datasets(ctx, space); e != nil || len(list) != 0 {
		t.Fatalf("%+v %v", list, e)
	}
	// The same id in another product is another dataset.
	if _, e = s.SaveDataset(ctx, datasetSpaceOf("t", "erp"), ada, 0, first); e != nil {
		t.Error(e)
	}
	ended, cancel := context.WithCancel(ctx)
	cancel()
	_, e = s.Datasets(ended, space)
	fails("an ended request", e, context.Canceled)
}

// runDatasetBounds fills a product to its bounds.
func runDatasetBounds(t *testing.T, s directsource.DatasetStore) {
	ctx := context.Background()
	space := datasetSpaceOf("full", "wms")
	ada, bob := person("ada"), person("bob")
	for _, id := range []string{"a", "b"} {
		for n := range directsource.MaxDatasetVersions {
			if _, e := s.SaveDataset(ctx, space, ada, n, datasetOf(id, "x")); e != nil {
				t.Fatal(id, n, e)
			}
		}
		if _, e := s.SaveDataset(ctx, space, ada, directsource.MaxDatasetVersions, datasetOf(id, "x")); !errors.Is(e, r.ErrBudget) {
			t.Error("a version too many:", e)
		}
	}
	for n := range directsource.MaxDatasets {
		id := []string{"a", "b"}[n/directsource.MaxDatasetVersions]
		at := n % directsource.MaxDatasetVersions
		if _, e := s.ReleaseDataset(ctx, space, bob, id, "publish", at+1, at); e != nil {
			t.Fatal(id, at, e)
		}
	}
	if list, e := s.PublishedDatasets(ctx, space); e != nil || len(list) != directsource.MaxDatasets || list[9].Version != "10" || list[50].Definition.ID != "b" {
		t.Fatal(len(list), e)
	}
	for n := range directsource.MaxStoredDatasets - 2 {
		if _, e := s.SaveDataset(ctx, space, ada, 0, datasetOf(fmt.Sprintf("c%d", n), "x")); e != nil {
			t.Fatal(n, e)
		}
	}
	if _, e := s.ReleaseDataset(ctx, space, bob, "c0", "publish", 1, 0); !errors.Is(e, r.ErrBudget) {
		t.Error("a published version too many:", e)
	}
	if _, e := s.SaveDataset(ctx, space, ada, 0, datasetOf("one-more", "x")); !errors.Is(e, r.ErrBudget) {
		t.Error("a dataset too many:", e)
	}
	if _, e := s.SaveDataset(ctx, space, ada, 0, datasetOf("c1", "x")); !errors.Is(e, r.ErrConflict) {
		t.Error("a taken id in a full product:", e)
	}
	if e := s.DeleteDataset(ctx, space, "c0"); e != nil {
		t.Fatal(e)
	}
	if _, e := s.SaveDataset(ctx, space, ada, 0, datasetOf("one-more", "x")); e != nil {
		t.Error("room was made for one:", e)
	}
	// A dataset is published and withdrawn so often and no more.
	for n := range directsource.MaxDatasetReleases {
		action, by := "publish", bob
		if n%2 == 0 {
			action = "withdraw"
		}
		id, at := "b", directsource.MaxDatasetVersions+n
		if at >= directsource.MaxDatasetReleases {
			if _, e := s.ReleaseDataset(ctx, space, by, id, action, 1, at); !errors.Is(e, r.ErrBudget) {
				t.Error("a release too many:", e)
			}
			break
		}
		if _, e := s.ReleaseDataset(ctx, space, by, id, action, 1, at); e != nil {
			t.Fatal(at, e)
		}
	}
}

func TestMemoryDatasetContract(t *testing.T) {
	s := memory.New(time.Now)
	runDatasetContract(t, s)
	runDatasetBounds(t, s)
}

func cleanDatasets(p *pgxpool.Pool) {
	_, _ = p.Exec(context.Background(), "DELETE FROM reporting_s01.dataset_releases; DELETE FROM reporting_s01.dataset_versions; DELETE FROM reporting_s01.datasets")
}

func TestPostgresDatasetContract(t *testing.T) {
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
	cleanDatasets(admin)
	t.Cleanup(func() { cleanDatasets(admin) })
	t.Run("contract", func(t *testing.T) { runDatasetContract(t, store) })
	t.Run("bounds", func(t *testing.T) { runDatasetBounds(t, store) })
	space, ada, bob := datasetSpaceOf("t", "race"), person("ada"), person("bob")
	// both runs two calls at the same time and answers how many of them succeeded; the other must have failed with want.
	both := func(t *testing.T, want error, call func(n int) error) int {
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
				t.Errorf("%v, want %v", e, want)
			}
		}
		return ok
	}
	t.Run("two_people_at_once", func(t *testing.T) {
		if n := both(t, r.ErrConflict, func(int) error {
			_, e := store.SaveDataset(ctx, space, ada, 0, datasetOf("one", "x"))
			return e
		}); n != 1 {
			t.Errorf("%d creations of one id", n)
		}
		if n := both(t, r.ErrConflict, func(int) error {
			_, e := store.SaveDataset(ctx, space, ada, 1, datasetOf("one", "x"))
			return e
		}); n != 1 {
			t.Errorf("%d second versions", n)
		}
		if n := both(t, r.ErrConflict, func(n int) error {
			_, e := store.ReleaseDataset(ctx, space, bob, "one", "publish", n%2+1, 0)
			return e
		}); n != 1 {
			t.Errorf("%d first releases", n)
		}
	})
	t.Run("the_last_place_is_given_once", func(t *testing.T) {
		full := datasetSpaceOf("full", "wms")
		held := count(t, admin, "SELECT sum(cardinality(published)) FROM reporting_s01.datasets WHERE tenant='full'")
		if _, e := store.ReleaseDataset(ctx, full, bob, "a", "withdraw", 7, 50); e != nil {
			t.Fatal(held, e)
		}
		for held++; held < directsource.MaxDatasets; held++ {
			if _, e := store.ReleaseDataset(ctx, full, bob, fmt.Sprintf("c%d", 100+held), "publish", 1, 0); e != nil {
				t.Fatal(e)
			}
		}
		if n := both(t, r.ErrBudget, func(n int) error {
			_, e := store.ReleaseDataset(ctx, full, bob, fmt.Sprintf("c%d", 1+n), "publish", 1, 0)
			return e
		}); n != 1 {
			t.Errorf("%d publications into one place", n)
		}
	})
	t.Run("what_was_changed_in_the_database_is_found", func(t *testing.T) {
		exec := func(sql string) {
			t.Helper()
			if _, e := admin.Exec(ctx, sql); e != nil {
				t.Fatal(e)
			}
		}
		exec(`UPDATE reporting_s01.datasets SET published = '{1,2}' WHERE integration='race'`)
		if _, e := store.DatasetRelease(ctx, space, "one"); !errors.Is(e, r.ErrIntegrity) {
			t.Error("a published version without its release:", e)
		}
		exec(`UPDATE reporting_s01.dataset_versions SET name = 'y' WHERE integration='race'`)
		if _, e := store.Dataset(ctx, space, "one", 1); !errors.Is(e, r.ErrIntegrity) {
			t.Error("another name:", e)
		}
		exec(`UPDATE reporting_s01.dataset_versions SET name = 'x', data = jsonb_set(data, '{scope}', '"owner"') WHERE integration='race'`)
		if _, e := store.PublishedDatasets(ctx, space); !errors.Is(e, r.ErrIntegrity) {
			t.Error("another scope column:", e)
		}
	})
}

// datasets (019), as the application role: the whole contract under the policies; nobody sees a dataset without the space's context, a
// worker's included; what was saved and released is not changed, and nothing is deleted.
func (w *rlsWorld) datasets(t *testing.T) {
	ctx := context.Background()
	cleanDatasets(w.admin)
	t.Cleanup(func() { cleanDatasets(w.admin) })
	runDatasetContract(t, w.store)
	space, other := datasetSpaceOf("t", "wms"), datasetSpaceOf("u", "wms")
	if _, e := w.store.SaveDataset(ctx, other, person("ada"), 0, datasetOf("theirs", "x")); e != nil {
		t.Fatal(e)
	}
	if _, e := w.store.ReleaseDataset(ctx, other, person("bob"), "theirs", "publish", 1, 0); e != nil {
		t.Fatal(e)
	}
	ada := r.Identity{Tenant: "t", Issuer: "i", Subject: "ada"}
	for _, table := range []string{"datasets", "dataset_versions", "dataset_releases"} {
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
		if table != "datasets" {
			inTx(t, w.app, settingsOf(space.Identity), func(tx pgx.Tx) {
				if _, e := tx.Exec(ctx, "UPDATE reporting_s01."+table+" SET version=version"); e == nil {
					t.Errorf("the application role updated %s", table)
				}
			})
		}
	}
	inTx(t, w.app, settingsOf(space.Identity), func(tx pgx.Tx) {
		if _, e := tx.Exec(ctx, `INSERT INTO reporting_s01.dataset_releases(tenant,issuer,subject,integration,dataset_id,revision,action,version) VALUES('u','i','~team','wms','theirs',2,'withdraw',1)`); !isRLS(e) {
			t.Error("a release in another tenant:", e)
		}
	})
}

// migrationDatasets qualifies the step 019: the tables, their policies and the audit's kind; the way down is refused while there are
// datasets, and gives back the catalog of before.
func migrationDatasets(t *testing.T, admin *pgxpool.Pool) {
	ctx := context.Background()
	step, _ := stepNamed(t, "datasets")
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
	for _, want := range []string{"rowsecurity datasets enabled=true", "rowsecurity dataset_versions enabled=true", "rowsecurity dataset_releases enabled=true", "policy datasets identity ALL permissive=PERMISSIVE roles={public}",
		"policy dataset_versions identity SELECT", "policy dataset_versions space INSERT", "policy dataset_releases identity SELECT", "policy dataset_releases space INSERT"} {
		if !strings.Contains(after, want) {
			t.Errorf("the catalog does not say %q", want)
		}
	}
	insert := `INSERT INTO reporting_s01.datasets(tenant,issuer,subject,integration,id,latest,state,published) VALUES('t','i',$1,'p',$2,1,$3,$4::text::integer[])`
	for _, bad := range [][]any{{"ada", "x", "active", "{}"}, {"~team", "a b", "active", "{}"}, {"~team", "", "active", "{}"}, {"~team", "x", "deleted", "{1}"}, {"~team", "x", "active", "{2}"}, {"~team", "x", "active", "{0}"}, {"~team", "x", "active", "{NULL}"}, {"~team", "x", "gone", "{}"}} {
		if _, e := admin.Exec(ctx, insert, bad...); sqlState(e) != "23514" {
			t.Errorf("%v was taken: %v", bad, e)
		}
	}
	event := `INSERT INTO reporting_s01.audit_events(id,tenant,issuer,subject,action,object_kind,object_id,outcome) VALUES($1,'t','i','ada','design.change','dataset','x','succeeded')`
	if _, e := admin.Exec(ctx, event, r.NewID()); e != nil {
		t.Fatal(e)
	}
	if _, e := admin.Exec(ctx, insert, "~team", "x", "active", "{1}"); e != nil {
		t.Fatal(e)
	}
	if e := postgres.Down(ctx, admin, step-1, "test", false); !errors.Is(e, r.ErrDenied) || !strings.Contains(e.Error(), "1 datasets with their versions") {
		t.Fatal("the way down with a dataset:", e)
	}
	if e := postgres.Down(ctx, admin, step-1, "test", true); e != nil {
		t.Fatal(e)
	}
	if got := catalog(t, admin); got != before {
		t.Fatalf("the way down did not give back the catalog of before:\n%s", got)
	}
	if n := count(t, admin, "SELECT count(*) FROM reporting_s01.audit_events"); n != 0 {
		t.Errorf("%d events of datasets are left", n)
	}
	if e := postgres.Up(ctx, admin, 0, "test"); e != nil {
		t.Fatal(e)
	}
}
