package integration_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"idp.local/reporting/doctemplates"
	"idp.local/reporting/fills"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/memory"
	"idp.local/reporting/storage/postgres"
)

func filler(subject string) r.Identity { return r.Identity{Tenant: "t", Issuer: "i", Subject: subject} }

// fillOf is a record of one document with a row; what was typed has what a database might store otherwise.
func fillOf(name, value string) fills.Fill {
	return fills.Fill{
		Head: fills.Head{Name: name, Template: fills.Template{Space: fills.SpaceTeam, ID: strings.Repeat("a", 32), Version: 3, Name: "报价单 <&>"}},
		Content: []doctemplates.FillDocument{{Values: map[string]string{"customer": value, "note": "第一行\n\"第二行\"\u2028 <&>", "empty": ""},
			Rows: []map[string]string{{"name": "纸箱", "price": "1.50"}, {}}}},
	}
}

// runFillContract is what people fill in (ADR 0041), the same on the memory and the PostgreSQL stores.
func runFillContract(t *testing.T, s fills.Store) {
	ctx := context.Background()
	ada, bob := filler("ada"), filler("bob")
	fails := func(what string, e, want error) {
		t.Helper()
		if !errors.Is(e, want) {
			t.Errorf("%s: %v, want %v", what, e, want)
		}
	}
	first, e := s.CreateFill(ctx, ada, fillOf("甲方", "远洋"))
	if e != nil || !fills.ValidID(first.ID) || first.Revision != 1 || first.Documents != 1 || first.CreatedAt.IsZero() || !first.UpdatedAt.Equal(first.CreatedAt) {
		t.Fatalf("%+v %v", first, e)
	}
	got, e := s.Fill(ctx, ada, first.ID)
	if e != nil || !reflect.DeepEqual(got.Content, fillOf("", "远洋").Content) || !reflect.DeepEqual(got, first) {
		t.Fatalf("%+v %v, want %+v", got, e, first)
	}
	second, e := s.CreateFill(ctx, ada, fillOf("乙方", "海通"))
	if e != nil {
		t.Fatal(e)
	}
	names := func(i r.Identity) (out []string) {
		t.Helper()
		all, e := s.Fills(ctx, i)
		if e != nil {
			t.Fatal(e)
		}
		for _, v := range all {
			if v.Content != nil || v.Documents != 1 || v.Template.Version != 3 || v.Template.Name != "报价单 <&>" || v.UpdatedAt.IsZero() {
				t.Errorf("a listing says %+v", v)
			}
			out = append(out, fmt.Sprintf("%s %d", v.Name, v.Revision))
		}
		return out
	}
	if got := names(ada); !reflect.DeepEqual(got, []string{"乙方 1", "甲方 1"}) {
		t.Errorf("%q", got)
	}
	// Whoever filled it in, and nobody else: not another person, not the tenant's shared space, not the same name elsewhere.
	for _, other := range []r.Identity{bob, {Tenant: "u", Issuer: "i", Subject: "ada"}, {Tenant: "t", Issuer: "j", Subject: "ada"}} {
		_, e = s.Fill(ctx, other, first.ID)
		fails("another's record", e, r.ErrNotFound)
		_, e = s.ReplaceFill(ctx, other, first.ID, 1, fillOf("x", "x"))
		fails("a change of another's record", e, r.ErrNotFound)
		fails("the deletion of another's record", s.DeleteFill(ctx, other, first.ID), r.ErrNotFound)
		if got := names(other); got != nil {
			t.Errorf("%v lists %q", other, got)
		}
	}
	_, e = s.CreateFill(ctx, r.TeamOf(ada), fillOf("x", "x"))
	fails("a record of the shared space", e, r.ErrDenied)
	_, e = s.Fills(ctx, r.TeamOf(ada))
	fails("the listing of the shared space", e, r.ErrDenied)
	_, e = s.Fills(ctx, r.Identity{})
	fails("nobody's listing", e, r.ErrDenied)

	changed, e := s.ReplaceFill(ctx, ada, first.ID, 1, fillOf("甲方", "改过"))
	if e != nil || changed.Revision != 2 || changed.ID != first.ID || !changed.CreatedAt.Equal(first.CreatedAt) || changed.UpdatedAt.Before(first.UpdatedAt) || changed.Content[0].Values["customer"] != "改过" {
		t.Fatalf("%+v %v", changed, e)
	}
	if got := names(ada); !reflect.DeepEqual(got, []string{"甲方 2", "乙方 1"}) {
		t.Errorf("the last changed is not first: %q", got)
	}
	_, e = s.ReplaceFill(ctx, ada, first.ID, 1, fillOf("甲方", "旧的"))
	fails("a change of what was changed meanwhile", e, r.ErrConflict)
	if got, e = s.Fill(ctx, ada, first.ID); e != nil || got.Content[0].Values["customer"] != "改过" {
		t.Errorf("a refused change changed it: %+v %v", got, e)
	}

	for what, bad := range map[string]func(v *fills.Fill){
		"no name":             func(v *fills.Fill) { v.Name = " " },
		"a name of two lines": func(v *fills.Fill) { v.Name = "a\nb" },
		"a long name":         func(v *fills.Fill) { v.Name = strings.Repeat("长", fills.MaxNameRunes+1) },
		"another space":       func(v *fills.Fill) { v.Template.Space = "all" },
		"no template":         func(v *fills.Fill) { v.Template.ID = "" },
		"no version":          func(v *fills.Fill) { v.Template.Version = 0 },
		"no document":         func(v *fills.Fill) { v.Content = nil },
		"too many documents": func(v *fills.Fill) {
			v.Content = nil
			for range doctemplates.MaxFillDocuments + 1 {
				v.Content = append(v.Content, doctemplates.FillDocument{Values: map[string]string{}})
			}
		},
		"no values":      func(v *fills.Fill) { v.Content[0].Values = nil },
		"a NUL":          func(v *fills.Fill) { v.Content[0].Values["note"] = "a\x00b" },
		"a long value":   func(v *fills.Fill) { v.Content[0].Values["note"] = strings.Repeat("长", doctemplates.MaxFillText+1) },
		"a strange name": func(v *fills.Fill) { v.Content[0].Rows[0]["a b"] = "x" },
		"too many rows":  func(v *fills.Fill) { v.Content[0].Rows = make([]map[string]string, doctemplates.MaxFillRows+1) },
	} {
		v := fillOf("x", "x")
		bad(&v)
		_, e = s.CreateFill(ctx, ada, v)
		fails(what, e, r.ErrInvalid)
		_, e = s.ReplaceFill(ctx, ada, first.ID, 2, v)
		fails(what+", changed", e, r.ErrInvalid)
	}
	large := fillOf("x", "x")
	for n := range 400 {
		large.Content[0].Rows = append(large.Content[0].Rows, map[string]string{"name": fmt.Sprint(n) + strings.Repeat("长", 300)})
	}
	_, e = s.CreateFill(ctx, ada, large)
	fails("too much", e, r.ErrBudget)

	if e = s.DeleteFill(ctx, ada, first.ID); e != nil {
		t.Fatal(e)
	}
	_, e = s.Fill(ctx, ada, first.ID)
	fails("a deleted record", e, r.ErrNotFound)
	_, e = s.ReplaceFill(ctx, ada, first.ID, 2, fillOf("x", "x"))
	fails("a change of a deleted record", e, r.ErrNotFound)
	fails("a second deletion", s.DeleteFill(ctx, ada, first.ID), r.ErrNotFound)
	if got := names(ada); !reflect.DeepEqual(got, []string{"乙方 1"}) {
		t.Errorf("%q", got)
	}
	// The next one is a new record, whatever became of the row of the old one.
	third, e := s.CreateFill(ctx, ada, fillOf("丙方", "新的"))
	if e != nil || third.ID == first.ID || third.Revision != 1 || !third.CreatedAt.After(first.CreatedAt) && !third.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("%+v %v", third, e)
	}
	if _, e = s.Fill(ctx, ada, first.ID); !errors.Is(e, r.ErrNotFound) {
		t.Error("the deleted record is there again:", e)
	}
	// A record with an id of its own is made once, and does not come back after its deletion.
	once := fillOf("丁方", "一次")
	once.ID = fills.RecordID(ada, "key")
	if once.ID == fills.RecordID(bob, "key") || once.ID == fills.RecordID(ada, "other") || !fills.ValidID(once.ID) {
		t.Fatal(once.ID)
	}
	made, e := s.CreateFill(ctx, ada, once)
	if e != nil || made.ID != once.ID || made.Revision != 1 {
		t.Fatalf("%+v %v", made, e)
	}
	if again, e := s.CreateFill(ctx, ada, once); e != nil || !reflect.DeepEqual(again, made) {
		t.Errorf("%+v %v, want %+v", again, e, made)
	}
	other := fillOf("丁方", "两次")
	other.ID = once.ID
	if got, e = s.CreateFill(ctx, ada, other); !errors.Is(e, r.ErrConflict) || got.ID != "" {
		t.Errorf("something else under the id: %+v %v", got, e)
	}
	if got := names(ada); !reflect.DeepEqual(got, []string{"丁方 1", "丙方 1", "乙方 1"}) {
		t.Errorf("%q", got)
	}
	if e = s.DeleteFill(ctx, ada, once.ID); e != nil {
		t.Fatal(e)
	}
	_, e = s.CreateFill(ctx, ada, once)
	fails("a deleted record that is sent again", e, r.ErrConflict)
	for _, id := range []string{second.ID, third.ID} {
		if e = s.DeleteFill(ctx, ada, id); e != nil {
			t.Fatal(e)
		}
	}
}

// runFillBound fills a person's records to the bound; another person's do not count.
func runFillBound(t *testing.T, s fills.Store) {
	ctx := context.Background()
	carl := filler("carl")
	var last string
	for n := range fills.MaxFills {
		v, e := s.CreateFill(ctx, carl, fillOf(fmt.Sprint(n), "x"))
		if e != nil {
			t.Fatal(n, e)
		}
		last = v.ID
	}
	if _, e := s.CreateFill(ctx, carl, fillOf("one more", "x")); !errors.Is(e, r.ErrBudget) {
		t.Error("beyond the bound:", e)
	}
	if v, e := s.CreateFill(ctx, filler("dora"), fillOf("x", "x")); e != nil {
		t.Error("another person's:", e)
	} else if e = s.DeleteFill(ctx, filler("dora"), v.ID); e != nil {
		t.Error(e)
	}
	if e := s.DeleteFill(ctx, carl, last); e != nil {
		t.Fatal(e)
	}
	if _, e := s.CreateFill(ctx, carl, fillOf("one more", "x")); e != nil {
		t.Error("after a deletion:", e)
	}
}

func TestMemoryFillContract(t *testing.T) {
	s := memory.New(time.Now)
	runFillContract(t, s)
	runFillBound(t, s)
}

func cleanFills(p *pgxpool.Pool) {
	_, _ = p.Exec(context.Background(), "DELETE FROM reporting_s01.fills")
}

func TestPostgresFillContract(t *testing.T) {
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
	cleanFills(admin)
	t.Cleanup(func() { cleanFills(admin) })
	t.Run("contract", func(t *testing.T) { runFillContract(t, store) })
	t.Run("nothing_is_left_of_what_was_deleted", func(t *testing.T) {
		if n := count(t, admin, "SELECT count(*) FROM reporting_s01.fills"); n != 3 {
			t.Errorf("%d rows for the three records there were at once", n)
		}
		if n := count(t, admin, "SELECT count(*) FROM reporting_s01.fills WHERE state <> 'deleted' OR head::text <> '{}' OR data::text <> '[]' OR data_sha256 <> encode(sha256('{}[]'),'hex')"); n != 0 {
			t.Errorf("%d deleted records have something left", n)
		}
	})
	t.Run("bound", func(t *testing.T) { runFillBound(t, store) })
	t.Run("at_the_same_time", func(t *testing.T) {
		cleanFills(admin)
		eve := filler("eve")
		// The same request many times at a time makes one record.
		once := fillOf("once", "x")
		once.ID = fills.RecordID(eve, "key")
		var same sync.WaitGroup
		for range 8 {
			same.Add(1)
			go func() {
				defer same.Done()
				if v, e := store.CreateFill(ctx, eve, once); e != nil || v.ID != once.ID || v.Revision != 1 {
					t.Errorf("%+v %v", v, e)
				}
			}()
		}
		same.Wait()
		if n := count(t, admin, "SELECT count(*) FROM reporting_s01.fills"); n != 1 {
			t.Errorf("%d records of one request", n)
		}
		cleanFills(admin)
		v, e := store.CreateFill(ctx, eve, fillOf("x", "x"))
		if e != nil {
			t.Fatal(e)
		}
		var wg sync.WaitGroup
		errs := make([]error, 8)
		for n := range errs {
			wg.Go(func() { _, errs[n] = store.ReplaceFill(ctx, eve, v.ID, 1, fillOf(fmt.Sprint(n), "x")) })
		}
		wg.Wait()
		ok := 0
		for _, e := range errs {
			if e == nil {
				ok++
			} else if !errors.Is(e, r.ErrConflict) {
				t.Error(e)
			}
		}
		if ok != 1 {
			t.Errorf("%d of 8 changes of one revision were taken", ok)
		}
		// Two deleted rows and eight new records at once: no row is taken twice.
		for range 2 {
			v, e := store.CreateFill(ctx, eve, fillOf("y", "y"))
			if e == nil {
				e = store.DeleteFill(ctx, eve, v.ID)
			}
			if e != nil {
				t.Fatal(e)
			}
		}
		for n := range errs {
			wg.Go(func() { _, errs[n] = store.CreateFill(ctx, eve, fillOf(fmt.Sprint(n), "x")) })
		}
		wg.Wait()
		if e := errors.Join(errs...); e != nil {
			t.Fatal(e)
		}
		if all, e := store.Fills(ctx, eve); e != nil || len(all) != 9 {
			t.Errorf("%d records, %v", len(all), e)
		}
	})
	t.Run("a_changed_row_is_not_served", func(t *testing.T) {
		cleanFills(admin)
		ada := filler("ada")
		for _, change := range []string{`data = jsonb_set(data, '{0,values,customer}', '"another"')`, `head = jsonb_set(head, '{name}', '"another"')`} {
			v, e := store.CreateFill(ctx, ada, fillOf("x", "x"))
			if e != nil {
				t.Fatal(e)
			}
			if _, e = admin.Exec(ctx, "UPDATE reporting_s01.fills SET "+change+" WHERE id=$1", v.ID); e != nil {
				t.Fatal(e)
			}
			if _, e = store.Fill(ctx, ada, v.ID); !errors.Is(e, r.ErrIntegrity) {
				t.Errorf("%s: %v", change, e)
			}
			if e = store.DeleteFill(ctx, ada, v.ID); e != nil {
				t.Errorf("it cannot be deleted: %v", e)
			}
		}
	})
}

// migrationFills qualifies the step 029: the table, its policies and what it holds a row to; the way down is refused while there is a record or
// an event of one, and gives back the catalog of before.
func migrationFills(t *testing.T, admin *pgxpool.Pool) {
	ctx := context.Background()
	step, _ := stepNamed(t, "fills")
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
	for _, want := range []string{"rowsecurity fills enabled=true", "policy fills identity ALL permissive=PERMISSIVE roles={public}", "policy fills worker ALL permissive=PERMISSIVE roles={public}", "'fill.output'::text"} {
		if !strings.Contains(after, want) {
			t.Errorf("the catalog does not say %q", want)
		}
	}
	const insert = `INSERT INTO reporting_s01.fills(tenant,issuer,subject,id,state,revision,head,data,data_sha256) VALUES('t','i',$1,$2,$3,$4,$5,$6,$7)`
	id, digest := strings.Repeat("a", 32), strings.Repeat("b", 64)
	for what, bad := range map[string][]any{
		"the shared space's":      {"~team", id, "active", 1, "{}", "[]", digest},
		"an id that is none":      {"ada", "x", "active", 1, "{}", "[]", digest},
		"a digest that is none":   {"ada", id, "active", 1, "{}", "[]", "x"},
		"a revision before one":   {"ada", id, "active", 0, "{}", "[]", digest},
		"a state that nobody has": {"ada", id, "hidden", 1, "{}", "[]", digest},
		"deleted with its name":   {"ada", id, "deleted", 1, `{"name":"x"}`, "[]", digest},
		"deleted with its values": {"ada", id, "deleted", 1, "{}", `[{}]`, digest},
	} {
		if _, e := admin.Exec(ctx, insert, bad...); sqlState(e) != "23514" {
			t.Errorf("%s: %v", what, e)
		}
	}
	event := func() {
		t.Helper()
		if _, e := admin.Exec(ctx, "INSERT INTO reporting_s01.audit_events(id,tenant,issuer,subject,at,action,object_kind,object_id,outcome) VALUES($1,'t','i','s',now(),'fill.output','fill',$2,'succeeded')", r.NewID(), id); e != nil {
			t.Fatal(e)
		}
	}
	event()
	if e := postgres.Down(ctx, admin, step-1, "test", false); !errors.Is(e, r.ErrDenied) || !strings.Contains(e.Error(), "0 records of what people filled in, and 1 of the audit's events") {
		t.Fatal("the way down with an event:", e)
	}
	if _, e := admin.Exec(ctx, "DELETE FROM reporting_s01.audit_events"); e != nil {
		t.Fatal(e)
	}
	for n, state := range []string{"deleted", "active"} {
		if _, e := admin.Exec(ctx, insert, "ada", strings.Repeat(string(rune('a'+n)), 32), state, 1, "{}", "[]", digest); e != nil {
			t.Fatal(e)
		}
	}
	if e := postgres.Down(ctx, admin, step-1, "test", false); !errors.Is(e, r.ErrDenied) || !strings.Contains(e.Error(), "1 records of what people filled in, and 0 of the audit's events") {
		t.Fatal("the way down with a record:", e)
	}
	event()
	if catalog(t, admin) != after {
		t.Fatal("a refused down changed the store")
	}
	if e := postgres.Down(ctx, admin, step-1, "test", true); e != nil {
		t.Fatal(e)
	}
	if got := catalog(t, admin); got != before {
		t.Fatalf("the way down did not give back the catalog of before:\n%s", got)
	}
	if e := postgres.Up(ctx, admin, 0, "test"); e != nil {
		t.Fatal(e)
	}
}

// fills (029), as the application role: the whole contract under the policies; a person sees and changes their own rows alone, without a context
// there are none, and nothing is deleted but by emptying it.
func (w *rlsWorld) fills(t *testing.T) {
	ctx := context.Background()
	cleanFills(w.admin)
	t.Cleanup(func() { cleanFills(w.admin) })
	runFillContract(t, w.store)
	cleanFills(w.admin)
	for _, i := range []r.Identity{filler("ada"), filler("bob"), {Tenant: "u", Issuer: "i", Subject: "ada"}} {
		if _, e := w.store.CreateFill(ctx, i, fillOf("x", "x")); e != nil {
			t.Fatal(e)
		}
	}
	if n := count(t, w.app, "SELECT count(*) FROM reporting_s01.fills"); n != 0 {
		t.Errorf("without a context the application role sees %d records", n)
	}
	inTx(t, w.app, settingsOf(filler("ada")), func(tx pgx.Tx) {
		if n := count(t, tx, "SELECT count(*) FROM reporting_s01.fills"); n != 1 {
			t.Errorf("a person sees %d records, want their own", n)
		}
		if n, e := affected(t, tx, "UPDATE reporting_s01.fills SET revision=revision WHERE subject='bob' OR tenant='u'"); e != nil || n != 0 {
			t.Errorf("another's record was changed: %d %v", n, e)
		}
		if _, e := tx.Exec(ctx, "UPDATE reporting_s01.fills SET subject='bob'"); !isRLS(e) {
			t.Error("a record was given to another:", e)
		}
	})
	inTx(t, w.app, settingsOf(filler("ada")), func(tx pgx.Tx) {
		if _, e := tx.Exec(ctx, "DELETE FROM reporting_s01.fills"); sqlState(e) != "42501" {
			t.Error("the application role deleted a row:", e)
		}
	})
}
