package privatedocs_test

import (
	"errors"
	"path/filepath"
	"testing"

	r "idp.local/reporting/reporting"
)

// ADR 0039: a record is deleted with its versions and releases, the last one too, and makes room for another; one that others may be reading
// is refused until it is withdrawn; another owner's is not found.
func TestDeletedRecordsAreGoneAndMakeRoom(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	s := openString(t, dir, 2)
	mine, other := r.Identity{Tenant: "t", Issuer: "i", Subject: "a"}, r.Identity{Tenant: "t", Issuer: "i", Subject: "b"}
	one, e := s.Save(mine, "", 0, "one")
	if e != nil {
		t.Fatal(e)
	}
	two, _ := s.Save(mine, "", 0, "two")
	if _, e := s.Save(mine, "", 0, "three"); !errors.Is(e, r.ErrBudget) {
		t.Fatal("the store is full", e)
	}
	if _, e := s.Publish(mine, one.ID, "publish", 1, 0); e != nil {
		t.Fatal(e)
	}
	if e := s.Delete(mine, one.ID, true); !errors.Is(e, r.ErrConflict) {
		t.Fatal("one that is published and in use", e)
	}
	for id, want := range map[string]error{"x": r.ErrInvalid, "0123456789abcdef0123456789abcdef": r.ErrNotFound} {
		if e := s.Delete(mine, id, false); !errors.Is(e, want) {
			t.Fatal(id, e)
		}
	}
	if e := s.Delete(other, one.ID, false); !errors.Is(e, r.ErrNotFound) {
		t.Fatal("another owner's", e)
	}
	if e := s.Delete(mine, one.ID, false); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Published(mine, one.ID); !errors.Is(e, r.ErrNotFound) {
		t.Fatal(e)
	}
	three, e := s.Save(mine, "", 0, "three")
	if e != nil {
		t.Fatal("the room it left", e)
	}
	if _, e := s.Publish(mine, three.ID, "publish", 1, 0); e != nil {
		t.Fatal(e)
	}
	if all, e := s.AllPublished(mine); e != nil || len(all) != 1 || all[0].Layout != "three" {
		t.Fatal(all, e)
	}
	if _, e := s.Publish(mine, three.ID, "withdraw", 0, 1); e != nil {
		t.Fatal(e)
	}
	for _, id := range []string{two.ID, three.ID} {
		if e := s.Delete(mine, id, true); e != nil {
			t.Fatal(e)
		}
	}
	// Without a record the owner is as one who never had any, after a restart too.
	if e := s.Close(); e != nil {
		t.Fatal(e)
	}
	s = openString(t, dir, 2)
	defer s.Close()
	if all, e := s.List(mine); e != nil || len(all) != 0 {
		t.Fatal(all, e)
	}
	if _, e := s.Save(mine, "", 0, "again"); e != nil {
		t.Fatal(e)
	}
}
