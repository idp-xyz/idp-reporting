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

	"idp.local/reporting/labels"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/memory"
	"idp.local/reporting/storage/postgres"
)

func labelTeam(tenant string) r.Identity {
	return r.Identity{Tenant: tenant, Issuer: "i", Subject: "~team"}
}

func labelOf(name, text string) labels.Template {
	return labels.Template{Schema: "1.0", Kind: "label", Name: name, Width: 1000, Height: 505, DPI: 203,
		Fields:   []labels.Field{{Name: "sku", Label: "物料 <&>", Type: "text", Required: true, MaxLength: 20, Sample: "A-1"}},
		Elements: []labels.Element{{ID: "e1", Type: "text", X: 25, Y: 25, Width: 500, Height: 100, Text: text, FontSize: 10, Align: "left"}}}
}

// publicationOf is what one version is sent as. The digests are of these bytes and were not computed by the code under test
// (printf '%s' '{"n":1}' | sha256sum).
func publicationOf(n int) labels.Publication {
	digests := map[int]string{
		1: "sha256:2bfd14f43d17fc7cea24e0917a8879b4b2f880b8baeec1b9d90fbaad655e71bd",
		2: "sha256:363379742f80b51bdb9206579af7754911543079b9399cb3fc315fb199f476e8",
	}
	return labels.Publication{Source: fmt.Sprintf(`{"n":%d}`, n), Checksum: digests[n], CompilerVersion: "phi-node-ir/v1", Schema: []byte(`{"type":"object"}`)}
}

// L2, L4: the labels, the same on the memory and the PostgreSQL stores: versions that are never changed, one person who saves and publishes,
// what was published answered byte for byte, and nothing of a version that is withdrawn.
func runLabelContract(t *testing.T, s labels.Store) {
	ctx := context.Background()
	team, ada, bob := labelTeam("t"), person("ada"), person("bob")
	fails := func(what string, e, want error) {
		t.Helper()
		if !errors.Is(e, want) {
			t.Errorf("%s: %v, want %v", what, e, want)
		}
	}
	reason := func(what string, e error, want string) {
		t.Helper()
		if d, ok := labels.DetailOf(e); !ok || d.Reason != want {
			t.Errorf("%s: %v, want the reason %s", what, e, want)
		}
	}
	// printable is what a print of a version hands over; nil is none.
	printable := func(what, id string, version int, want *labels.Publication) {
		t.Helper()
		got, e := s.LabelPublication(ctx, team, id, version)
		if want == nil {
			fails(what, e, r.ErrUnpublished)
			return
		}
		if e != nil || got.Source != want.Source || got.Checksum != want.Checksum || got.CompilerVersion != want.CompilerVersion || string(got.Schema) != string(want.Schema) {
			t.Errorf("%s: %+v %v", what, got, e)
		}
	}
	one, two := publicationOf(1), publicationOf(2)

	first, second := labelOf("箱唛", "一"), labelOf("箱唛", "二")
	v, e := s.SaveLabel(ctx, team, ada, "", 0, first)
	if e != nil || len(v.ID) != 32 || v.Version != 1 || v.SavedBy != ada || v.SavedAt.IsZero() || v.Template.Elements[0].Text != "一" || v.Template.Height != 505 {
		t.Fatalf("%+v %v", v, e)
	}
	id := v.ID
	v.Template.Elements[0].Text = "changed by the caller"
	if v, e = s.SaveLabel(ctx, team, ada, id, 1, second); e != nil || v.Version != 2 || v.ID != id {
		t.Fatalf("%+v %v", v, e)
	}
	_, e = s.SaveLabel(ctx, team, ada, id, 1, first)
	fails("a version after one that is not the latest", e, r.ErrConflict)
	_, e = s.SaveLabel(ctx, team, ada, id, 0, first)
	fails("an id of the caller's own", e, r.ErrInvalid)
	_, e = s.SaveLabel(ctx, team, ada, "", 1, first)
	fails("a second version of no label", e, r.ErrInvalid)
	_, e = s.SaveLabel(ctx, team, ada, strings.Repeat("0", 32), 1, first)
	fails("a second version of nothing", e, r.ErrNotFound)
	_, e = s.SaveLabel(ctx, team, "", "", 0, first)
	fails("saved by nobody", e, r.ErrDenied)
	_, e = s.SaveLabel(ctx, r.Identity{Tenant: "t", Issuer: "i", Subject: "ada"}, ada, "", 0, first)
	fails("in a person's own space", e, r.ErrDenied)
	_, e = s.SaveLabel(ctx, team, ada, "", 0, labelOf("", "x"))
	reason("without a name", e, labels.ReasonName)
	bad := labelOf("x", "x")
	bad.Elements[0].Width = 5000
	_, e = s.SaveLabel(ctx, team, ada, "", 0, bad)
	reason("an element beside the label", e, labels.ReasonOutside)

	for version, want := range map[int]string{0: "二", 1: "一", 2: "二"} {
		if v, e = s.Label(ctx, team, id, version); e != nil || v.Template.Elements[0].Text != want || v.ID != id {
			t.Errorf("version %d: %+v %v", version, v, e)
		}
	}
	for _, version := range []int{3, -1, 1000} {
		_, e = s.Label(ctx, team, id, version)
		fails(fmt.Sprintf("version %d", version), e, r.ErrNotFound)
	}
	other := labelTeam("u")
	_, e = s.Label(ctx, other, id, 1)
	fails("another tenant opens", e, r.ErrNotFound)
	_, e = s.LabelRelease(ctx, other, id)
	fails("another tenant looks at the releases", e, r.ErrNotFound)
	_, e = s.PublishLabel(ctx, other, bob, id, 1, 0, publicationOf(1))
	fails("another tenant publishes", e, r.ErrNotFound)
	_, e = s.WithdrawLabel(ctx, other, bob, id, 1, 0)
	fails("another tenant withdraws", e, r.ErrNotFound)
	fails("another tenant deletes", s.DeleteLabel(ctx, other, id), r.ErrNotFound)
	if list, e := s.Labels(ctx, other); e != nil || len(list) != 0 {
		t.Errorf("another tenant lists %v %v", list, e)
	}
	printable("nothing was published", id, 1, nil)

	// Published by who saved it, against the revision that was seen.
	_, e = s.PublishLabel(ctx, team, "", id, 1, 0, publicationOf(1))
	fails("published by nobody", e, r.ErrDenied)
	_, e = s.PublishLabel(ctx, team, ada, id, 3, 0, publicationOf(1))
	fails("a version that is not", e, r.ErrInvalid)
	_, e = s.PublishLabel(ctx, team, ada, id, 1, 1, publicationOf(1))
	fails("a revision nobody saw", e, r.ErrConflict)
	_, e = s.WithdrawLabel(ctx, team, ada, id, 1, 0)
	fails("a withdrawal of what is not published", e, r.ErrConflict)
	wrong := publicationOf(1)
	wrong.Source += " "
	_, e = s.PublishLabel(ctx, team, ada, id, 1, 0, wrong)
	fails("a source that is not the checksum's", e, r.ErrIntegrity)
	state, e := s.PublishLabel(ctx, team, ada, id, 1, 0, publicationOf(1))
	if e != nil || state.Revision != 1 || len(state.Standings) != 1 || len(state.History) != 1 || state.History[0].By != ada || state.History[0].At.IsZero() {
		t.Fatalf("%+v %v", state, e)
	}
	if m := state.Standings[0]; m.Version != 1 || m.Status() != "published" || m.Checksum != one.Checksum || m.At.IsZero() {
		t.Fatalf("%+v", m)
	}
	printable("the version that was published", id, 1, &one)
	printable("the one beside it", id, 2, nil)
	printable("one that is not", id, 3, nil)
	_, e = s.LabelPublication(ctx, other, id, 1)
	fails("another tenant prints", e, r.ErrNotFound)
	_, e = s.PublishLabel(ctx, team, ada, id, 1, 1, one)
	fails("published twice", e, r.ErrConflict)
	fails("deleted while it is published", s.DeleteLabel(ctx, team, id), r.ErrConflict)

	// The next version goes beside the first, by somebody else, and may have another name.
	if v, e = s.SaveLabel(ctx, team, ada, id, 2, labelOf("外箱", "三")); e != nil || v.Version != 3 {
		t.Fatalf("%+v %v", v, e)
	}
	if state, e = s.PublishLabel(ctx, team, bob, id, 3, 1, two); e != nil || len(state.Standings) != 2 || state.Standings[1].Version != 3 || state.History[1].By != bob {
		t.Fatalf("%+v %v", state, e)
	}
	printable("the first version still", id, 1, &one)
	printable("the third", id, 3, &two)
	list, e := s.Labels(ctx, team)
	if e != nil || len(list) != 1 || list[0].ID != id || list[0].Name != "外箱" || list[0].Latest != 3 || list[0].Revision != 2 || len(list[0].Standings) != 2 || list[0].Standings[0].Status() != "published" || list[0].Standings[1].Version != 3 {
		t.Fatalf("%+v %v", list, e)
	}

	// Withdrawn for good, at once.
	if state, e = s.WithdrawLabel(ctx, team, ada, id, 1, 2); e != nil || state.Revision != 3 || state.Standings[0].Status() != "withdrawn" || state.Standings[1].Status() != "published" {
		t.Fatalf("%+v %v", state, e)
	}
	printable("what was withdrawn", id, 1, nil)
	_, e = s.PublishLabel(ctx, team, ada, id, 1, 3, one)
	fails("published after it was withdrawn", e, r.ErrConflict)
	_, e = s.WithdrawLabel(ctx, team, ada, id, 1, 3)
	fails("withdrawn twice", e, r.ErrConflict)
	fails("deleted while a version is published", s.DeleteLabel(ctx, team, id), r.ErrConflict)
	if _, e = s.WithdrawLabel(ctx, team, bob, id, 3, 3); e != nil {
		t.Fatal(e)
	}
	if e = s.DeleteLabel(ctx, team, id); e != nil {
		t.Fatal(e)
	}
	_, e = s.Label(ctx, team, id, 1)
	fails("opened after it was deleted", e, r.ErrNotFound)
	_, e = s.LabelPublication(ctx, team, id, 1)
	fails("printed after it was deleted", e, r.ErrNotFound)
	if list, e = s.Labels(ctx, team); e != nil || len(list) != 0 {
		t.Fatalf("%+v %v", list, e)
	}
}

// runLabelBounds: how many labels, versions, publications and bytes a tenant may have.
func runLabelBounds(t *testing.T, s labels.Store) {
	ctx := context.Background()
	team, ada := labelTeam("full"), person("ada")
	var id string
	for n := range labels.MaxLabels {
		v, e := s.SaveLabel(ctx, team, ada, "", 0, labelOf(fmt.Sprintf("l%d", n), "x"))
		if e != nil {
			t.Fatal(n, e)
		}
		id = v.ID
	}
	if _, e := s.SaveLabel(ctx, team, ada, "", 0, labelOf("one more", "x")); !errors.Is(e, r.ErrBudget) {
		t.Error("one label more:", e)
	}
	for n := 1; n < labels.MaxVersions; n++ {
		if _, e := s.SaveLabel(ctx, team, ada, id, n, labelOf("l", "x")); e != nil {
			t.Fatal(n, e)
		}
	}
	if _, e := s.SaveLabel(ctx, team, ada, id, labels.MaxVersions, labelOf("l", "x")); !errors.Is(e, r.ErrBudget) {
		t.Error("one version more:", e)
	}
	// Each version is published once and withdrawn once, which is the most a label can go through; the last withdrawal is always possible.
	revision := 0
	for n := 1; n <= labels.MaxVersions; n++ {
		if _, e := s.PublishLabel(ctx, team, ada, id, n, revision, publicationOf(1)); e != nil {
			t.Fatal(n, e)
		}
		if _, e := s.WithdrawLabel(ctx, team, ada, id, n, revision+1); e != nil {
			t.Fatal(n, e)
		}
		revision += 2
	}
}

func TestMemoryLabelContract(t *testing.T) {
	s := memory.New(func() time.Time { return time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC) })
	runLabelContract(t, s)
	runLabelBounds(t, s)
	runLabelImageContract(t, s)
	runLabelImageBound(t, s)
}

const labelTables = "label_messages label_releases label_versions labels label_images"

func cleanLabels(p *pgxpool.Pool) {
	for _, table := range strings.Fields(labelTables) {
		_, _ = p.Exec(context.Background(), "DELETE FROM reporting_s01."+table)
	}
}

func TestPostgresLabelContract(t *testing.T) {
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
	cleanLabels(admin)
	t.Cleanup(func() { cleanLabels(admin) })
	t.Run("contract", func(t *testing.T) { runLabelContract(t, store) })
	t.Run("bounds", func(t *testing.T) { runLabelBounds(t, store) })
	t.Run("images", func(t *testing.T) { runLabelImageContract(t, store) })
	t.Run("bound_of_images", func(t *testing.T) { runLabelImageBound(t, store) })
	labelImagesInTheDatabase(t, store, admin)
	cleanLabels(admin)
	team, ada := labelTeam("race"), person("ada")
	save := func(t *testing.T) string {
		t.Helper()
		v, e := store.SaveLabel(ctx, team, ada, "", 0, labelOf("x", "x"))
		if e != nil {
			t.Fatal(e)
		}
		return v.ID
	}
	// all runs eight calls at the same time and answers how many of them succeeded; the others must have failed with want.
	all := func(t *testing.T, want error, call func(n int) error) int {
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
		id := save(t)
		if n := all(t, r.ErrConflict, func(int) error {
			_, e := store.SaveLabel(ctx, team, ada, id, 1, labelOf("x", "x"))
			return e
		}); n != 1 {
			t.Errorf("%d second versions", n)
		}
		if n := all(t, r.ErrConflict, func(n int) error {
			_, e := store.PublishLabel(ctx, team, ada, id, n%2+1, 0, publicationOf(1))
			return e
		}); n != 1 {
			t.Errorf("%d first releases", n)
		}
	})
	t.Run("a_release_and_what_it_published_are_one_step", func(t *testing.T) {
		cleanLabels(admin)
		id := save(t)
		// The history cannot be written: what was published before it must not be there either.
		if _, e := admin.Exec(ctx, "ALTER TABLE reporting_s01.label_releases ADD CONSTRAINT closed CHECK (false) NOT VALID"); e != nil {
			t.Fatal(e)
		}
		_, failed := store.PublishLabel(ctx, team, ada, id, 1, 0, publicationOf(1))
		if _, e := admin.Exec(ctx, "ALTER TABLE reporting_s01.label_releases DROP CONSTRAINT closed"); e != nil {
			t.Fatal(e)
		}
		if n := count(t, admin, "SELECT count(*) FROM reporting_s01.label_messages"); failed == nil || n != 0 {
			t.Fatalf("%v, and %d publications without a release", failed, n)
		}
	})
	t.Run("what_was_released_before_L4_is_read", func(t *testing.T) {
		// What stood in the table while publications were sent to PHI: one on its way and one that is there are printed from here now; one that
		// PHI refused was never published and may be; a withdrawal is a withdrawal, whether or not PHI had heard of it.
		for name, c := range map[string]struct {
			set, status string
			again       bool
		}{
			"on its way":        {"state='waiting', settled_at=NULL, code='PHI_UNAVAILABLE', attempts=3", "published", false},
			"there":             {"state='done', reached=true, settled_at=now()", "published", false},
			"refused":           {"state='refused', code='PHI_REFUSED', reason='x', source='', schema='', settled_at=now()", "refused", true},
			"being withdrawn":   {"action='withdraw', state='waiting', reached=true, source='', schema='', settled_at=NULL", "withdrawn", false},
			"withdrawn, and it": {"action='withdraw', state='done', reached=true, source='', schema='', settled_at=now()", "withdrawn", false},
		} {
			cleanLabels(admin)
			id := save(t)
			if _, e := store.PublishLabel(ctx, team, ada, id, 1, 0, publicationOf(1)); e != nil {
				t.Fatal(e)
			}
			revision := 1
			if c.status == "withdrawn" {
				if _, e := store.WithdrawLabel(ctx, team, ada, id, 1, 1); e != nil {
					t.Fatal(e)
				}
				revision = 2
			}
			if _, e := admin.Exec(ctx, "UPDATE reporting_s01.label_messages SET "+c.set); e != nil {
				t.Fatal(name, e)
			}
			if state, e := store.LabelRelease(ctx, team, id); e != nil || state.Standings[0].Status() != c.status {
				t.Errorf("%s: %+v %v", name, state, e)
			}
			if _, e := store.LabelPublication(ctx, team, id, 1); c.status == "published" && e != nil || c.status != "published" && !errors.Is(e, r.ErrUnpublished) {
				t.Errorf("%s is printed: %v", name, e)
			}
			if state, e := store.PublishLabel(ctx, team, ada, id, 1, revision, publicationOf(1)); c.again != (e == nil) || c.again && state.Standings[0].Status() != "published" {
				t.Errorf("%s is published again: %+v %v", name, state, e)
			}
		}
	})
	t.Run("what_was_changed_in_the_database_is_found", func(t *testing.T) {
		cleanLabels(admin)
		id := save(t)
		if _, e := store.PublishLabel(ctx, team, ada, id, 1, 0, publicationOf(1)); e != nil {
			t.Fatal(e)
		}
		exec := func(sql string) {
			t.Helper()
			if _, e := admin.Exec(ctx, sql); e != nil {
				t.Fatal(e)
			}
		}
		// A source that is not what was published is not printed.
		exec(`UPDATE reporting_s01.label_messages SET source = '{"n":9}'`)
		if got, e := store.LabelPublication(ctx, team, id, 1); !errors.Is(e, r.ErrIntegrity) || got.Source != "" {
			t.Fatalf("%+v %v", got, e)
		}
		exec(`UPDATE reporting_s01.labels SET revision = 2`)
		if _, e := store.LabelRelease(ctx, team, id); !errors.Is(e, r.ErrIntegrity) {
			t.Error("a revision without its release:", e)
		}
		exec(`UPDATE reporting_s01.labels SET revision = 1; UPDATE reporting_s01.label_versions SET name = 'y'`)
		if _, e := store.Label(ctx, team, id, 1); !errors.Is(e, r.ErrIntegrity) {
			t.Error("another name:", e)
		}
		exec(`UPDATE reporting_s01.label_versions SET name = 'x', data = jsonb_set(data, '{dpi}', '300')`)
		if _, e := store.Label(ctx, team, id, 1); !errors.Is(e, r.ErrIntegrity) {
			t.Error("another resolution:", e)
		}
	})
}

// labels (025), as the application role: the whole contract under the policies; nobody sees a label without the space's context; the worker's
// scope sees the messages, which it sends, and no template, version or history; what was saved and released is not changed.
func (w *rlsWorld) labels(t *testing.T) {
	ctx := context.Background()
	cleanLabels(w.admin)
	t.Cleanup(func() { cleanLabels(w.admin) })
	runLabelContract(t, w.store)
	w.labelImages(t)
	team := labelTeam("t")
	for _, tenant := range []string{"t", "u"} {
		v, e := w.store.SaveLabel(ctx, labelTeam(tenant), person("ada"), "", 0, labelOf("x", "x"))
		if e != nil {
			t.Fatal(e)
		}
		if _, e = w.store.PublishLabel(ctx, labelTeam(tenant), person("ada"), v.ID, 1, 0, publicationOf(1)); e != nil {
			t.Fatal(e)
		}
		if _, e = w.store.SaveLabelImage(ctx, labelTeam(tenant), labelPicture(t, 1)); e != nil {
			t.Fatal(e)
		}
	}
	ada := r.Identity{Tenant: "t", Issuer: "i", Subject: "ada"}
	for _, table := range strings.Fields(labelTables) {
		all := "SELECT count(*) FROM reporting_s01." + table
		total, mine := count(t, w.admin, all), count(t, w.admin, all+" WHERE tenant='t'")
		if mine == 0 || total <= mine {
			t.Fatalf("%d rows of %s, %d of them one tenant's", total, table, mine)
		}
		if n := count(t, w.app, all); n != 0 {
			t.Errorf("%d rows of %s without a context", n, table)
		}
		inTx(t, w.app, settingsOf(ada), func(tx pgx.Tx) {
			if n := count(t, tx, all); n != 0 {
				t.Errorf("a person of the tenant sees %d rows of %s", n, table)
			}
		})
		inTx(t, w.app, [][2]string{{"reporting.scope", "worker"}}, func(tx pgx.Tx) {
			if n := count(t, tx, all); n != map[string]int{"label_messages": total}[table] {
				t.Errorf("the worker scope sees %d rows of %s", n, table)
			}
		})
		inTx(t, w.app, settingsOf(team), func(tx pgx.Tx) {
			if n := count(t, tx, all); n != mine {
				t.Errorf("the space sees %d rows of %s, want %d", n, table, mine)
			}
			if _, e := tx.Exec(ctx, "DELETE FROM reporting_s01."+table); e == nil {
				t.Errorf("the application role deleted from %s", table)
			}
		})
		if slices.Contains([]string{"label_versions", "label_releases"}, table) {
			inTx(t, w.app, settingsOf(team), func(tx pgx.Tx) {
				if _, e := tx.Exec(ctx, "UPDATE reporting_s01."+table+" SET version=version"); e == nil {
					t.Errorf("the application role updated %s", table)
				}
			})
		}
	}
	inTx(t, w.app, settingsOf(team), func(tx pgx.Tx) {
		if _, e := tx.Exec(ctx, `INSERT INTO reporting_s01.label_releases(tenant,issuer,subject,label_id,revision,action,version,released_by) SELECT 'u','i','~team',repeat('0',32),2,'withdraw',1,repeat('0',64)`); !isRLS(e) {
			t.Error("a release in another tenant:", e)
		}
	})
}

// migrationLabels qualifies the step 025: the tables, their policies and the audit's kind; the way down is refused while there are labels, and
// gives back the catalog of before.
func migrationLabels(t *testing.T, admin *pgxpool.Pool) {
	ctx := context.Background()
	step, _ := stepNamed(t, "labels")
	restoreFixture(t, admin)
	dropSchema(t, admin)
	if e := errors.Join(postgres.Up(ctx, admin, step-1, "test"), postgres.InitProfile(ctx, admin, postgres.ProfileFixture)); e != nil {
		t.Fatal(e)
	}
	before := catalog(t, admin)
	if before != committedCatalog(t, step-1, before, false) {
		t.Fatalf("the store at version %d does not have its committed catalog", step-1)
	}
	if e := postgres.Up(ctx, admin, step, "test"); e != nil {
		t.Fatal(e)
	}
	after := catalog(t, admin)
	if after != committedCatalog(t, step, after, true) {
		t.Fatalf("the catalog at version %d differs from its committed catalog:\n%s", step, after)
	}
	for _, want := range []string{"rowsecurity labels enabled=true", "rowsecurity label_versions enabled=true", "rowsecurity label_releases enabled=true", "rowsecurity label_messages enabled=true",
		"policy labels identity ALL permissive=PERMISSIVE roles={public}", "policy label_versions identity SELECT", "policy label_versions space INSERT", "policy label_releases identity SELECT", "policy label_releases space INSERT",
		"policy label_messages identity ALL", "policy label_messages worker ALL"} {
		if !strings.Contains(after, want) {
			t.Errorf("the catalog does not say %q", want)
		}
	}
	id := strings.Repeat("a", 32)
	insert := `INSERT INTO reporting_s01.labels(tenant,issuer,subject,id,latest,state) VALUES('t','i',$1,$2,$3,$4)`
	for _, bad := range [][]any{{"ada", id, 1, "active"}, {"~team", "x", 1, "active"}, {"~team", id, 0, "active"}, {"~team", id, 51, "active"}, {"~team", id, 1, "gone"}} {
		if _, e := admin.Exec(ctx, insert, bad...); sqlState(e) != "23514" {
			t.Errorf("%v was taken: %v", bad, e)
		}
	}
	event := `INSERT INTO reporting_s01.audit_events(id,tenant,issuer,subject,action,object_kind,object_id,outcome) VALUES($1,'t','i','ada','design.change','label','x','succeeded')`
	if _, e := admin.Exec(ctx, event, r.NewID()); e != nil {
		t.Fatal(e)
	}
	if _, e := admin.Exec(ctx, insert, "~team", id, 1, "active"); e != nil {
		t.Fatal(e)
	}
	if _, e := admin.Exec(ctx, `INSERT INTO reporting_s01.label_versions(tenant,issuer,subject,label_id,version,name,data,data_sha256,saved_by) VALUES('t','i','~team',$1,1,'x','{}',repeat('0',64),repeat('0',64))`, id); e != nil {
		t.Fatal(e)
	}
	message := `INSERT INTO reporting_s01.label_messages(tenant,issuer,subject,label_id,version,name,action,state,source,schema,compiler_version,checksum,settled_at) VALUES('t','i','~team',$1,1,'x',$2,$3,$4,$4,'v','sha256:'||repeat('0',64),$5)`
	now := time.Now()
	for what, bad := range map[string][]any{
		"a withdrawal that was refused":     {id, "withdraw", "refused", "", now},
		"a withdrawal that keeps a source":  {id, "withdraw", "waiting", "s", nil},
		"a refusal that keeps a source":     {id, "publish", "refused", "s", now},
		"done without a time":               {id, "publish", "done", "s", nil},
		"waiting with the time of its end":  {id, "publish", "waiting", "s", now},
		"a state that is none":              {id, "publish", "sent", "s", now},
		"an action that PHI does not know.": {id, "print", "waiting", "", nil},
	} {
		if _, e := admin.Exec(ctx, message, bad...); sqlState(e) != "23514" {
			t.Errorf("%s: %v", what, e)
		}
	}
	if _, e := admin.Exec(ctx, message, id, "publish", "done", "s", now); e != nil {
		t.Fatal(e)
	}
	if e := postgres.Down(ctx, admin, step-1, "test", false); !errors.Is(e, r.ErrDenied) || !strings.Contains(e.Error(), "1 labels with their versions") || !strings.Contains(e.Error(), "1 versions that PHI has") {
		t.Fatal("the way down with a label:", e)
	}
	if e := postgres.Down(ctx, admin, step-1, "test", true); e != nil {
		t.Fatal(e)
	}
	if got := catalog(t, admin); got != before {
		t.Fatalf("the way down did not give back the catalog of before:\n%s", got)
	}
	if n := count(t, admin, "SELECT count(*) FROM reporting_s01.audit_events"); n != 0 {
		t.Errorf("%d events of labels are left", n)
	}
	if e := postgres.Up(ctx, admin, 0, "test"); e != nil {
		t.Fatal(e)
	}
}
