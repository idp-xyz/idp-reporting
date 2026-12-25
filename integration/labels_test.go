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

type labelStore interface {
	labels.Store
	labels.Outbox
}

// labelClock makes what waits due and ends every lease, as time does.
type labelClock func(t *testing.T)

// L2: the labels and the messages to PHI, the same on the memory and the PostgreSQL stores: versions that are never changed, one person who
// saves and publishes, a message recorded with each release, and one sender at a time whose late answer settles nothing.
func runLabelContract(t *testing.T, s labelStore, pass labelClock) {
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
	claim := func() labels.Claim {
		t.Helper()
		got, e := s.ClaimLabels(ctx, time.Minute, 10)
		if e != nil || len(got) != 1 {
			t.Fatalf("%d claims %v, want one", len(got), e)
		}
		return got[0]
	}
	idle := func(what string) {
		t.Helper()
		if got, e := s.ClaimLabels(ctx, time.Minute, 10); e != nil || len(got) != 0 {
			t.Errorf("%s: %d claims %v, want none", what, len(got), e)
		}
	}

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
	idle("nothing was published")

	// Published by who saved it, against the revision that was seen; the message is there at once.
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
	if m := state.Standings[0]; m.Version != 1 || m.Action != "publish" || m.State != "waiting" || m.Checksum != publicationOf(1).Checksum || m.Name != "箱唛" || m.Attempts != 0 || m.Reached || !m.SettledAt.IsZero() {
		t.Fatalf("%+v", m)
	}
	_, e = s.PublishLabel(ctx, team, ada, id, 1, 1, publicationOf(1))
	fails("published twice", e, r.ErrConflict)
	fails("deleted while it is on its way", s.DeleteLabel(ctx, team, id), r.ErrConflict)
	_, e = s.SaveLabel(ctx, team, ada, id, 2, labelOf("another", "x"))
	reason("renamed while it is on its way", e, labels.ReasonName)

	// PHI is away, then has it.
	c := claim()
	if c.Team != team || c.Label != id || c.Version != 1 || c.Action != "publish" || c.Attempt != 1 || c.Name != "箱唛" || c.Publication.Source != `{"n":1}` || c.Publication.Checksum != publicationOf(1).Checksum || string(c.Publication.Schema) != `{"type":"object"}` || c.Publication.CompilerVersion != "phi-node-ir/v1" {
		t.Fatalf("%+v", c)
	}
	idle("somebody holds it")
	if e = s.SettleLabel(ctx, c, labels.Outcome{State: "waiting", Code: labels.CodeUnavailable, Again: time.Minute}); e != nil {
		t.Fatal(e)
	}
	idle("it is left alone for a minute")
	fails("settled twice", s.SettleLabel(ctx, c, labels.Outcome{State: "done"}), r.ErrLease)
	if state, e = s.LabelRelease(ctx, team, id); e != nil || state.Standings[0].State != "waiting" || state.Standings[0].Code != "PHI_UNAVAILABLE" || state.Standings[0].Attempts != 1 {
		t.Fatalf("%+v %v", state, e)
	}
	pass(t)
	c = claim()
	if c.Attempt != 2 || c.Publication.Source != `{"n":1}` {
		t.Fatalf("%+v", c)
	}
	for what, o := range map[string]labels.Outcome{"no state": {}, "a refusal without a code": {State: "refused"}, "a wait without an end": {State: "waiting", Code: "x"}, "done with a code": {State: "done", Code: "x"}, "a long reason": {State: "refused", Code: "x", Reason: strings.Repeat("字", 501)}} {
		fails(what, s.SettleLabel(ctx, c, o), r.ErrInvalid)
	}
	if e = s.SettleLabel(ctx, c, labels.Outcome{State: "done", Reached: true}); e != nil {
		t.Fatal(e)
	}
	list, e := s.Labels(ctx, team)
	if e != nil || len(list) != 1 || list[0].ID != id || list[0].Name != "箱唛" || list[0].Latest != 2 || list[0].Revision != 1 || len(list[0].Standings) != 1 {
		t.Fatalf("%+v %v", list, e)
	}
	if m := list[0].Standings[0]; m.Version != 1 || m.State != "done" || !m.Reached || m.Code != "" || m.SettledAt.IsZero() || m.AskedAt.IsZero() {
		t.Fatalf("%+v", m)
	}
	pass(t)
	idle("it is there")

	// PHI refuses the second version; what it said is kept; the version may be published again.
	if state, e = s.PublishLabel(ctx, team, bob, id, 2, 1, publicationOf(2)); e != nil || len(state.Standings) != 2 || state.Standings[1].Version != 2 {
		t.Fatalf("%+v %v", state, e)
	}
	if e = s.SettleLabel(ctx, claim(), labels.Outcome{State: "refused", Code: labels.CodeRefused, Reason: strings.Repeat("字", 500)}); e != nil {
		t.Fatal(e)
	}
	if state, e = s.LabelRelease(ctx, team, id); e != nil || state.Standings[1].State != "refused" || state.Standings[1].Code != "PHI_REFUSED" || state.Standings[1].Reason != strings.Repeat("字", 500) || state.Standings[1].Reached || state.Standings[0].State != "done" {
		t.Fatalf("%+v %v", state, e)
	}
	if state, e = s.PublishLabel(ctx, team, bob, id, 2, 2, publicationOf(2)); e != nil || state.Standings[1].State != "waiting" || state.Standings[1].Reason != "" || state.Standings[1].Attempts != 0 {
		t.Fatalf("%+v %v", state, e)
	}

	// Withdrawn while it is being sent: the answer to the publication settles nothing, and the withdrawal waits until the sender is done.
	c = claim()
	if state, e = s.WithdrawLabel(ctx, team, ada, id, 2, 3); e != nil || state.Standings[1].Action != "withdraw" || state.Standings[1].State != "waiting" || state.Revision != 4 {
		t.Fatalf("%+v %v", state, e)
	}
	idle("the publication is still being sent")
	fails("the answer to the publication", s.SettleLabel(ctx, c, labels.Outcome{State: "done", Reached: true}), r.ErrLease)
	pass(t)
	c = claim()
	if c.Action != "withdraw" || c.Version != 2 || c.Attempt != 1 || c.Publication.Source != "" {
		t.Fatalf("%+v", c)
	}
	fails("a withdrawal is not refused", s.SettleLabel(ctx, c, labels.Outcome{State: "refused", Code: "x"}), r.ErrInvalid)
	if e = s.SettleLabel(ctx, c, labels.Outcome{State: "done"}); e != nil {
		t.Fatal(e)
	}
	_, e = s.PublishLabel(ctx, team, ada, id, 2, 4, publicationOf(2))
	fails("published after it was withdrawn", e, r.ErrConflict)
	_, e = s.WithdrawLabel(ctx, team, ada, id, 2, 4)
	fails("withdrawn twice", e, r.ErrConflict)

	// PHI keeps the name the label came with, also after everything is withdrawn.
	fails("deleted while PHI has it", s.DeleteLabel(ctx, team, id), r.ErrConflict)
	if state, e = s.WithdrawLabel(ctx, team, bob, id, 1, 4); e != nil || state.Standings[0].State != "waiting" || !state.Standings[0].Reached {
		t.Fatalf("%+v %v", state, e)
	}
	fails("deleted while it is withdrawn", s.DeleteLabel(ctx, team, id), r.ErrConflict)
	c = claim()
	pass(t)
	fails("an answer after the lease", s.SettleLabel(ctx, c, labels.Outcome{State: "done", Reached: true}), r.ErrLease)
	if e = s.SettleLabel(ctx, claim(), labels.Outcome{State: "done", Reached: true}); e != nil {
		t.Fatal(e)
	}
	_, e = s.SaveLabel(ctx, team, ada, id, 2, labelOf("another", "x"))
	reason("renamed after PHI had it", e, labels.ReasonName)
	if e = s.DeleteLabel(ctx, team, id); e != nil {
		t.Fatal(e)
	}
	_, e = s.Label(ctx, team, id, 1)
	fails("opened after it was deleted", e, r.ErrNotFound)

	// What PHI was never sent, or refused, is withdrawn without a word to it, and may be renamed.
	if v, e = s.SaveLabel(ctx, team, ada, "", 0, first); e != nil {
		t.Fatal(e)
	}
	id = v.ID
	if _, e = s.PublishLabel(ctx, team, ada, id, 1, 0, publicationOf(1)); e != nil {
		t.Fatal(e)
	}
	if state, e = s.WithdrawLabel(ctx, team, ada, id, 1, 1); e != nil || state.Standings[0].State != "done" || state.Standings[0].Action != "withdraw" || state.Standings[0].SettledAt.IsZero() {
		t.Fatalf("%+v %v", state, e)
	}
	idle("it was never sent")
	if v, e = s.SaveLabel(ctx, team, ada, id, 1, labelOf("another", "x")); e != nil || v.Version != 2 {
		t.Fatalf("%+v %v", v, e)
	}
	if _, e = s.PublishLabel(ctx, team, ada, id, 2, 2, publicationOf(2)); e != nil {
		t.Fatal(e)
	}
	if e = s.SettleLabel(ctx, claim(), labels.Outcome{State: "refused", Code: labels.CodeConflict, Reason: "the name is taken"}); e != nil {
		t.Fatal(e)
	}
	if state, e = s.WithdrawLabel(ctx, team, ada, id, 2, 3); e != nil || state.Standings[1].State != "done" || state.Standings[1].Reason != "" {
		t.Fatalf("%+v %v", state, e)
	}
	pass(t)
	idle("PHI refused it")
	if e = s.DeleteLabel(ctx, team, id); e != nil {
		t.Fatal(e)
	}
	if list, e = s.Labels(ctx, team); e != nil || len(list) != 0 {
		t.Fatalf("%+v %v", list, e)
	}
	_, e = s.ClaimLabels(ctx, time.Minute, 0)
	fails("a claim of nothing", e, r.ErrInvalid)
	_, e = s.ClaimLabels(ctx, time.Millisecond, 1)
	fails("a lease of no time", e, r.ErrInvalid)
}

// runLabelBounds: how many labels, versions, publications and bytes a tenant may have.
func runLabelBounds(t *testing.T, s labelStore) {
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
	// A label that was published as often as it may be can still be withdrawn.
	for n := range labels.MaxPublications {
		if _, e := s.PublishLabel(ctx, team, ada, id, 1, n, publicationOf(1)); e != nil {
			t.Fatal(n, e)
		}
		c, e := s.ClaimLabels(ctx, time.Minute, 1)
		if e != nil || len(c) != 1 {
			t.Fatal(n, len(c), e)
		}
		if e = s.SettleLabel(ctx, c[0], labels.Outcome{State: "refused", Code: "x"}); e != nil {
			t.Fatal(n, e)
		}
	}
	if _, e := s.PublishLabel(ctx, team, ada, id, 2, labels.MaxPublications, publicationOf(1)); !errors.Is(e, r.ErrBudget) {
		t.Error("one publication more:", e)
	}
	if _, e := s.WithdrawLabel(ctx, team, ada, id, 1, labels.MaxPublications); e != nil {
		t.Error("a withdrawal after the last publication:", e)
	}
}

func TestMemoryLabelContract(t *testing.T) {
	now := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
	s := memory.New(func() time.Time { return now })
	runLabelContract(t, s, func(*testing.T) { now = now.Add(time.Hour) })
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

// passLabelTime is the labelClock of a database.
func passLabelTime(admin *pgxpool.Pool) labelClock {
	return func(t *testing.T) {
		t.Helper()
		if _, e := admin.Exec(context.Background(), "UPDATE reporting_s01.label_messages SET check_at = clock_timestamp() - interval '1 second', lease_until = CASE WHEN lease_until IS NOT NULL THEN clock_timestamp() - interval '1 second' END"); e != nil {
			t.Fatal(e)
		}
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
	t.Run("contract", func(t *testing.T) { runLabelContract(t, store, passLabelTime(admin)) })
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
	t.Run("senders_at_once_never_hold_the_same_message", func(t *testing.T) {
		cleanLabels(admin)
		const messages = 20
		for range messages {
			if _, e := store.PublishLabel(ctx, team, ada, save(t), 1, 0, publicationOf(1)); e != nil {
				t.Fatal(e)
			}
		}
		var mu sync.Mutex
		held := map[string]int{}
		all(t, nil, func(int) error {
			for {
				got, e := store.ClaimLabels(ctx, time.Minute, 3)
				if e != nil || len(got) == 0 {
					return e
				}
				mu.Lock()
				for _, c := range got {
					held[c.Label]++
				}
				mu.Unlock()
			}
		})
		if len(held) != messages {
			t.Errorf("%d of %d messages were claimed", len(held), messages)
		}
		for id, n := range held {
			if n != 1 {
				t.Errorf("%s was claimed %d times", id, n)
			}
		}
	})
	t.Run("a_withdrawal_and_a_claim_at_once_never_lose_what_was_sent", func(t *testing.T) {
		// Either the sender had it first, and PHI is told of the withdrawal, or the withdrawal was first, and nothing is sent.
		for range 30 {
			cleanLabels(admin)
			id := save(t)
			if _, e := store.PublishLabel(ctx, team, ada, id, 1, 0, publicationOf(1)); e != nil {
				t.Fatal(e)
			}
			var claims []labels.Claim
			var state labels.Release
			var claimed, withdrawn error
			var wg sync.WaitGroup
			wg.Go(func() { claims, claimed = store.ClaimLabels(ctx, time.Minute, 1) })
			wg.Go(func() { state, withdrawn = store.WithdrawLabel(ctx, team, ada, id, 1, 1) })
			wg.Wait()
			if claimed != nil || withdrawn != nil {
				t.Fatal(claimed, withdrawn)
			}
			sent := len(claims) == 1 && claims[0].Action == labels.Publish
			if told := state.Standings[0].State == labels.StateWaiting; told != sent {
				t.Fatalf("sent %v, and PHI is told of the withdrawal: %v", sent, told)
			}
		}
	})
	t.Run("a_release_and_its_message_are_one_step", func(t *testing.T) {
		cleanLabels(admin)
		id := save(t)
		// The history cannot be written: the message that was written before it must not be there either.
		if _, e := admin.Exec(ctx, "ALTER TABLE reporting_s01.label_releases ADD CONSTRAINT closed CHECK (false) NOT VALID"); e != nil {
			t.Fatal(e)
		}
		_, failed := store.PublishLabel(ctx, team, ada, id, 1, 0, publicationOf(1))
		if _, e := admin.Exec(ctx, "ALTER TABLE reporting_s01.label_releases DROP CONSTRAINT closed"); e != nil {
			t.Fatal(e)
		}
		if n := count(t, admin, "SELECT count(*) FROM reporting_s01.label_messages"); failed == nil || n != 0 {
			t.Fatalf("%v, and %d messages without a release", failed, n)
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
		// A source that is not what was published is not sent. The version is refused and says why.
		exec(`UPDATE reporting_s01.label_messages SET source = '{"n":9}'`)
		if got, e := store.ClaimLabels(ctx, time.Minute, 5); e != nil || len(got) != 0 {
			t.Fatalf("%+v %v", got, e)
		}
		if state, e := store.LabelRelease(ctx, team, id); e != nil || state.Standings[0].State != "refused" || state.Standings[0].Code != "INTEGRITY_FAILURE" {
			t.Fatalf("%+v %v", state, e)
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
	runLabelContract(t, w.store, passLabelTime(w.admin))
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
