package integration_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/png"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"idp.local/reporting/doctemplates"
	"idp.local/reporting/labels"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/postgres"
)

// labelPicture is a PNG that differs from the one of every other n.
func labelPicture(t *testing.T, n int) []byte {
	t.Helper()
	im := image.NewNRGBA(image.Rect(0, 0, 24, 12))
	im.SetNRGBA(1, 1, color.NRGBA{R: uint8(n), G: uint8(n >> 8), B: 7, A: 255})
	var b bytes.Buffer
	if e := png.Encode(&b, im); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}

func labelWithImage(name string, v labels.Image) labels.Template {
	t := labelOf(name, "x")
	t.Elements = append(t.Elements, labels.Element{ID: "e2", Type: "image", X: 600, Y: 25, Width: 200, Height: 100, Image: &doctemplates.ImageRef{ID: v.ID, SHA256: v.SHA256}})
	return t
}

// L3: the images of the labels, the same on the memory and the PostgreSQL stores: kept once, the tenant's alone, and not deleted while a
// version names one.
func runLabelImageContract(t *testing.T, s labels.Store) {
	ctx := context.Background()
	team, other, ada := labelTeam("pictures"), labelTeam("others"), person("ada")
	fails := func(what string, e, want error) {
		t.Helper()
		if !errors.Is(e, want) {
			t.Errorf("%s: %v, want %v", what, e, want)
		}
	}
	first, e := s.SaveLabelImage(ctx, team, labelPicture(t, 1))
	if e != nil || len(first.ID) != 32 || first.Format != "png" || first.Width != 24 || first.Height != 12 || first.SavedAt.IsZero() {
		t.Fatalf("%+v %v", first, e)
	}
	kept, data, e := s.LabelImage(ctx, team, first.ID)
	sum := sha256.Sum256(data)
	if e != nil || kept != first || hex.EncodeToString(sum[:]) != first.SHA256 {
		t.Fatalf("%+v %v, want %+v with bytes of its digest", kept, e, first)
	}
	if im, e := png.Decode(bytes.NewReader(data)); e != nil || im.Bounds().Dx() != 24 {
		t.Fatal("what was kept is not the picture:", e)
	}
	if again, e := s.SaveLabelImage(ctx, team, labelPicture(t, 1)); e != nil || again != first {
		t.Errorf("the same picture again: %+v %v", again, e)
	}
	second, e := s.SaveLabelImage(ctx, team, labelPicture(t, 2))
	if e != nil || second.ID == first.ID {
		t.Fatalf("%+v %v", second, e)
	}
	all, e := s.LabelImages(ctx, team)
	if e != nil || len(all) != 2 || !slices.Contains(all, first) || !slices.Contains(all, second) {
		t.Fatalf("%+v %v", all, e)
	}
	_, e = s.SaveLabelImage(ctx, team, []byte("<svg/>"))
	fails("what is no picture", e, r.ErrInvalid)
	_, e = s.SaveLabelImage(ctx, r.Identity{Tenant: "pictures", Issuer: "i", Subject: "ada"}, labelPicture(t, 1))
	fails("in a person's own space", e, r.ErrDenied)

	// Another tenant has none of it, not even by its id.
	if all, e = s.LabelImages(ctx, other); e != nil || len(all) != 0 {
		t.Errorf("another tenant lists %+v %v", all, e)
	}
	_, _, e = s.LabelImage(ctx, other, first.ID)
	fails("another tenant opens", e, r.ErrNotFound)
	fails("another tenant deletes", s.DeleteLabelImage(ctx, other, first.ID), r.ErrNotFound)

	// A version is saved with an image that is there, and only with the bytes it was made with.
	absent := func(what string, team r.Identity, v labels.Image) {
		t.Helper()
		_, e := s.SaveLabel(ctx, team, ada, "", 0, labelWithImage("x", v))
		if d, ok := labels.DetailOf(e); !ok || d.Reason != labels.ReasonImage || d.Element != "e2" {
			t.Errorf("%s: %v", what, e)
		}
	}
	absent("another tenant's image", other, first)
	absent("an image that is none", team, labels.Image{ID: strings.Repeat("0", 32), SHA256: first.SHA256})
	absent("another picture under its id", team, labels.Image{ID: first.ID, SHA256: second.SHA256})
	label, e := s.SaveLabel(ctx, team, ada, "", 0, labelWithImage("x", first))
	if e != nil {
		t.Fatal(e)
	}
	fails("deleted while the latest version names it", s.DeleteLabelImage(ctx, team, first.ID), r.ErrConflict)
	if _, e = s.SaveLabel(ctx, team, ada, label.ID, 1, labelOf("x", "x")); e != nil {
		t.Fatal(e)
	}
	fails("deleted while an earlier version names it", s.DeleteLabelImage(ctx, team, first.ID), r.ErrConflict)
	if e = s.DeleteLabelImage(ctx, team, second.ID); e != nil {
		t.Errorf("one that no version names: %v", e)
	}
	fails("deleted twice", s.DeleteLabelImage(ctx, team, second.ID), r.ErrNotFound)
	_, _, e = s.LabelImage(ctx, team, second.ID)
	fails("opened after it was deleted", e, r.ErrNotFound)
	absent("a deleted image", team, second)
	if back, e := s.SaveLabelImage(ctx, team, labelPicture(t, 2)); e != nil || back.ID == second.ID || back.SHA256 != second.SHA256 {
		t.Errorf("uploaded again after it was deleted: %+v %v", back, e)
	}
	if e = s.DeleteLabel(ctx, team, label.ID); e != nil {
		t.Fatal(e)
	}
	if e = s.DeleteLabelImage(ctx, team, first.ID); e != nil {
		t.Errorf("after its label was deleted: %v", e)
	}
}

// runLabelImageBound: a deleted image makes room for another.
func runLabelImageBound(t *testing.T, s labels.Store) {
	ctx := context.Background()
	team := labelTeam("full of pictures")
	var last labels.Image
	for n := range labels.MaxImages {
		v, e := s.SaveLabelImage(ctx, team, labelPicture(t, n))
		if e != nil {
			t.Fatal(n, e)
		}
		last = v
	}
	if _, e := s.SaveLabelImage(ctx, team, labelPicture(t, labels.MaxImages)); !errors.Is(e, r.ErrBudget) {
		t.Error("one image more:", e)
	}
	if again, e := s.SaveLabelImage(ctx, team, labelPicture(t, labels.MaxImages-1)); e != nil || again != last {
		t.Errorf("one that is there: %+v %v", again, e)
	}
	if e := s.DeleteLabelImage(ctx, team, last.ID); e != nil {
		t.Fatal(e)
	}
	if _, e := s.SaveLabelImage(ctx, team, labelPicture(t, labels.MaxImages)); e != nil {
		t.Error("after one was deleted:", e)
	}
}

// labelImagesInTheDatabase is what only a database can get wrong.
func labelImagesInTheDatabase(t *testing.T, store *postgres.Store, admin *pgxpool.Pool) {
	ctx := context.Background()
	team, ada := labelTeam("race"), person("ada")
	t.Run("an_image_is_never_deleted_under_a_version_that_is_being_saved", func(t *testing.T) {
		for n := range 30 {
			v, e := store.SaveLabelImage(ctx, team, labelPicture(t, n))
			if e != nil {
				t.Fatal(e)
			}
			saved, deleted := make(chan error, 1), make(chan error, 1)
			go func() {
				_, e := store.SaveLabel(ctx, team, ada, "", 0, labelWithImage("x", v))
				saved <- e
			}()
			go func() { deleted <- store.DeleteLabelImage(ctx, team, v.ID) }()
			s, d := <-saved, <-deleted
			if (s == nil) == (d == nil) {
				t.Fatalf("saved: %v, deleted: %v; exactly one of them is refused", s, d)
			}
			if d != nil && !errors.Is(d, r.ErrConflict) {
				t.Fatal(d)
			}
			if _, ok := labels.DetailOf(s); s != nil && !ok {
				t.Fatal(s)
			}
		}
	})
	t.Run("one_picture_uploaded_by_two_people_at_once_is_kept_once", func(t *testing.T) {
		ids := make(chan string, 8)
		for range cap(ids) {
			go func() {
				v, e := store.SaveLabelImage(ctx, team, labelPicture(t, 999))
				if e != nil {
					t.Error(e)
				}
				ids <- v.ID
			}()
		}
		first := <-ids
		for range cap(ids) - 1 {
			if id := <-ids; id != first {
				t.Errorf("%s and %s", first, id)
			}
		}
	})
	t.Run("other_bytes_are_found", func(t *testing.T) {
		v, e := store.SaveLabelImage(ctx, team, labelPicture(t, 1000))
		if e != nil {
			t.Fatal(e)
		}
		if _, e = admin.Exec(ctx, "UPDATE reporting_s01.label_images SET data = 'x' WHERE id = $1", v.ID); e != nil {
			t.Fatal(e)
		}
		if _, _, e = store.LabelImage(ctx, team, v.ID); !errors.Is(e, r.ErrIntegrity) {
			t.Error(e)
		}
	})
	t.Run("a_deleted_image_keeps_no_bytes", func(t *testing.T) {
		v, e := store.SaveLabelImage(ctx, team, labelPicture(t, 1001))
		if e != nil {
			t.Fatal(e)
		}
		if e = store.DeleteLabelImage(ctx, team, v.ID); e != nil {
			t.Fatal(e)
		}
		var state string
		var size int
		if e = admin.QueryRow(ctx, "SELECT state, octet_length(data) FROM reporting_s01.label_images WHERE id = $1", v.ID).Scan(&state, &size); e != nil || state != "deleted" || size != 0 {
			t.Errorf("%s with %d bytes %v", state, size, e)
		}
	})
}

// migrationLabelImages qualifies the step 026: the table, its policy and what it holds a row to; the way down is refused while there are
// images, and gives back the catalog of before.
func migrationLabelImages(t *testing.T, admin *pgxpool.Pool) {
	ctx := context.Background()
	step, _ := stepNamed(t, "label_images")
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
	for _, want := range []string{"rowsecurity label_images enabled=true", "policy label_images identity ALL permissive=PERMISSIVE roles={public}"} {
		if !strings.Contains(after, want) {
			t.Errorf("the catalog does not say %q", want)
		}
	}
	insert := `INSERT INTO reporting_s01.label_images(tenant,issuer,subject,id,state,sha256,format,width,height,data) VALUES('t','i',$1,$2,$3,$4,$5,$6,10,$7)`
	id, digest := strings.Repeat("a", 32), strings.Repeat("b", 64)
	for what, bad := range map[string][]any{
		"a person's":              {"ada", id, "active", digest, "png", 10, []byte("x")},
		"an id that is none":      {"~team", "x", "active", digest, "png", 10, []byte("x")},
		"a digest that is none":   {"~team", id, "active", "x", "png", 10, []byte("x")},
		"another format":          {"~team", id, "active", digest, "svg", 10, []byte("x")},
		"too many pixels":         {"~team", id, "active", digest, "png", 2001, []byte("x")},
		"too many bytes":          {"~team", id, "active", digest, "png", 10, make([]byte, 524289)},
		"without its bytes":       {"~team", id, "active", digest, "png", 10, []byte{}},
		"deleted with its bytes":  {"~team", id, "deleted", digest, "png", 10, []byte("x")},
		"a state that nobody has": {"~team", id, "hidden", digest, "png", 10, []byte("x")},
	} {
		if _, e := admin.Exec(ctx, insert, bad...); sqlState(e) != "23514" {
			t.Errorf("%s: %v", what, e)
		}
	}
	for n, state := range []string{"deleted", "deleted", "active"} {
		data := []byte("x")
		if state == "deleted" {
			data = []byte{}
		}
		if _, e := admin.Exec(ctx, insert, "~team", strings.Repeat(string(rune('a'+n)), 32), state, digest, "png", 10, data); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := admin.Exec(ctx, insert, "~team", strings.Repeat("d", 32), "active", digest, "png", 10, []byte("x")); sqlState(e) != "23505" {
		t.Error("one picture twice:", e)
	}
	if e := postgres.Down(ctx, admin, step-1, "test", false); !errors.Is(e, r.ErrDenied) || !strings.Contains(e.Error(), "1 images of labels") {
		t.Fatal("the way down with an image:", e)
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

// labelImages (026), as the application role: the contract under the policy, and no row of another tenant is written.
func (w *rlsWorld) labelImages(t *testing.T) {
	runLabelImageContract(t, w.store)
	inTx(t, w.app, settingsOf(labelTeam("t")), func(tx pgx.Tx) {
		if _, e := tx.Exec(context.Background(), `INSERT INTO reporting_s01.label_images(tenant,issuer,subject,id,sha256,format,width,height,data) SELECT 'u','i','~team',repeat('0',32),repeat('0',64),'png',1,1,'x'`); !isRLS(e) {
			t.Error("an image in another tenant:", e)
		}
	})
}
