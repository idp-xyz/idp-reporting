package direct_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"idp.local/reporting/adapters/direct"
	r "idp.local/reporting/reporting"
)

// Large reads (S29-C, ADR 0033 decision 10) by what the engine does with them; that every kind of source answers one is directtest's.

func largeStage(t *testing.T, rows int) *stage {
	t.Helper()
	x := newStage(t)
	x.list[0].Definition.MaxRows = 5000
	lines := make([]string, rows)
	for i := range lines {
		lines[i] = fmt.Sprintf("1000|%04d|1|1", i)
	}
	x.backend.rows = table(lines...)
	return x
}

func TestALargeReadIsHeldToTheQuotaBeforeItIsMade(t *testing.T) {
	x := largeStage(t, 1500)
	p := x.platform()
	p.StoredRows = 3000
	if e := x.UsePlatform(p); e != nil {
		t.Fatal(e)
	}
	for range 2 {
		if _, e := x.prepare("ada", x.query("1000")); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := x.prepare("ada", x.query("1000")); r.QuotaOf(e) != r.QuotaStoredRows || len(x.backend.plans) != 2 {
		t.Errorf("with 3000 rows held: %v, after %d statements", e, len(x.backend.plans))
	}
	if _, e := x.prepare("root", x.query("1000")); e != nil {
		t.Errorf("another person: %v", e)
	}
	x.now = x.now.Add(15 * time.Minute)
	if _, e := x.prepare("ada", x.query("1000")); e != nil {
		t.Errorf("after their time: %v", e)
	}
}

// held is a backend whose reads wait.
type held struct {
	*fake
	begun, go_ chan struct{}
}

func (h held) Read(ctx context.Context, p direct.Plan) (direct.Rows, error) {
	h.begun <- struct{}{}
	<-h.go_
	return h.fake.rows, nil
}

func TestLargeReadsTakePlaces(t *testing.T) {
	x := largeStage(t, 1500)
	h := held{x.backend, make(chan struct{}, 10), make(chan struct{})}
	x.Source = direct.New(h, []string{"wms"}, nil, nil, nil)
	if e := x.UsePlatform(x.platform()); e != nil {
		t.Fatal(e)
	}
	q := x.query("1000")
	done := make(chan error, 2)
	for range 2 {
		go func() { _, e := x.prepare("ada", q); done <- e }()
	}
	<-h.begun
	<-h.begun
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, e := x.PrepareRead(ctx, as("root"), q, r.QueryHash(q)); !errors.Is(e, r.ErrUnavailable) || len(x.fails) != 1 || x.fails[0].Code != direct.CodeBusy {
		t.Errorf("a third large read: %v, %+v", e, x.fails)
	}
	close(h.go_)
	for range 2 {
		if e := <-done; e != nil {
			t.Error(e)
		}
	}
	if _, e := x.prepare("root", q); e != nil {
		t.Errorf("when a place is free: %v", e)
	}
}

// altered is a store that gives another part than was kept.
type altered struct {
	direct.ReadStore
	change func([]byte) ([]byte, error)
}

func (a altered) KeptPart(ctx context.Context, o r.Owner, ref string, n int) ([]byte, error) {
	b, e := a.ReadStore.KeptPart(ctx, o, ref, n)
	if e != nil {
		return nil, e
	}
	return a.change(b)
}

func TestAPartOfAReadIsWhatTheReadSays(t *testing.T) {
	x := largeStage(t, 1500)
	p, e := x.prepare("ada", x.query("1000"))
	if e != nil {
		t.Fatal(e)
	}
	for name, change := range map[string]func([]byte) ([]byte, error){
		"another value": func(b []byte) ([]byte, error) { b[3]++; return b, nil },
		"nothing":       func([]byte) ([]byte, error) { return nil, nil },
	} {
		platform := x.platform()
		platform.Reads = altered{x.store, change}
		if e = x.UsePlatform(platform); e != nil {
			t.Fatal(e)
		}
		if _, e = x.ReadPage(t.Context(), as("ada"), p, "", 1000); !errors.Is(e, r.ErrIntegrity) {
			t.Errorf("%s: %v", name, e)
		}
	}
	if e = x.UsePlatform(x.platform()); e != nil {
		t.Fatal(e)
	}
	if page, e := x.ReadPage(t.Context(), as("ada"), p, "1000", 1000); e != nil || len(page.Rows) != 500 || page.NextCursor != "" || page.Rows[0][0] != r.Text("1000") {
		t.Errorf("%d rows, %v", len(page.Rows), e)
	}
	x.now = p.ExpiresAt
	if _, e = x.ReadPage(t.Context(), as("ada"), p, "", 1000); !errors.Is(e, r.ErrDenied) {
		t.Errorf("an expired read: %v", e)
	}
	// Emptied with the read, and gone with the sweep.
	if n, e := x.store.ClearReads(t.Context()); e != nil || n != 1 {
		t.Error(n, e)
	}
	if res, e := x.store.Sweep(t.Context(), r.SweepOptions{}); e != nil || res.Parts != 2 || res.DirectReads != 1 {
		t.Errorf("%+v %v", res, e)
	}
}
