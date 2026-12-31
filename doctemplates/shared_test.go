package doctemplates

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	r "idp.local/reporting/reporting"
)

func sharedWorld(t *testing.T) (*Store, *Assets, r.Identity) {
	t.Helper()
	templates, e := Open(filepath.Join(t.TempDir(), "templates"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { templates.Close() })
	assets, e := OpenAssets(filepath.Join(t.TempDir(), "assets"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { assets.Close() })
	assets.Guard(templates)
	return templates, assets, r.TeamOf(r.Identity{Tenant: "t", Issuer: "i", Subject: "s"})
}

// showing is a template that people fill in, with a picture at its head.
func showing(t *testing.T, name string, ref ImageRef) Document {
	t.Helper()
	d, e := quotation(t, func(d map[string]any) {
		d["schema_version"], d["name"] = "2.1", name
		header := d["bands"].(map[string]any)["document_header"].(map[string]any)
		header["elements"] = append(header["elements"].([]any), map[string]any{"id": "e90", "type": "image", "x": 100, "y": 0, "width": 20, "height": 20, "image": map[string]any{"id": ref.ID, "sha256": ref.SHA256}})
	})
	if e != nil {
		t.Fatal(e)
	}
	return d
}

func plainPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if e := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, w, h))); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}

func TestUsesNameTheTemplatesThatShowAPicture(t *testing.T) {
	templates, assets, team := sharedWorld(t)
	ctx := context.Background()
	one, e := assets.Images.Put(ctx, team, FillBinding, plainPNG(t, 40, 40))
	if e != nil {
		t.Fatal(e)
	}
	two, e := assets.Images.Put(ctx, team, FillBinding, plainPNG(t, 41, 41))
	if e != nil {
		t.Fatal(e)
	}
	a, e := templates.SaveAs(team, "x", "", 0, showing(t, "甲", one.Ref()))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = templates.SaveAs(team, "x", a.ID, 1, showing(t, "甲二", two.Ref())); e != nil {
		t.Fatal(e)
	}
	if _, e = templates.PublishAs(team, "y", a.ID, "publish", 1, 0); e != nil {
		t.Fatal(e)
	}
	all, e := templates.Everything(team)
	if e != nil {
		t.Fatal(e)
	}
	want := map[string][]AssetUse{
		one.ID: {{ID: a.ID, Name: "甲二", Versions: []int{1}, Published: true}},
		two.ID: {{ID: a.ID, Name: "甲二", Versions: []int{2}, Latest: true}},
	}
	if got := Uses(all); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
	for _, id := range []string{one.ID, two.ID} {
		if e = assets.RemoveImage(templates, team, id); !errors.Is(e, r.ErrConflict) {
			t.Error(e)
		}
	}
	if _, e = templates.PublishAs(team, "y", a.ID, "withdraw", 0, 1); e != nil {
		t.Fatal(e)
	}
	if e = assets.RemoveImage(templates, team, one.ID); e != nil {
		t.Fatal(e)
	}
	// The version that showed it is there, and is not published any more.
	if _, e = templates.PublishAs(team, "y", a.ID, "publish", 1, 2); !errors.Is(e, r.ErrNotFound) {
		t.Error(e)
	}
	if _, e = templates.SaveAs(team, "x", "", 0, showing(t, "乙", one.Ref())); !errors.Is(e, r.ErrNotFound) {
		t.Error(e)
	}
	if e = assets.RemoveImage(templates, team, one.ID); !errors.Is(e, r.ErrNotFound) {
		t.Error(e)
	}
}

// Whoever is first, no template that was saved misses its picture.
func TestAPictureIsNotDeletedUnderATemplateThatIsSaved(t *testing.T) {
	templates, assets, team := sharedWorld(t)
	ctx := context.Background()
	kept, gone := 0, 0
	for n := range 40 {
		v, e := assets.Images.Put(ctx, team, FillBinding, plainPNG(t, 20+n, 20))
		if e != nil {
			t.Fatal(e)
		}
		d := showing(t, "x", v.Ref())
		var saved, removed error
		var both sync.WaitGroup
		both.Add(2)
		go func() { defer both.Done(); _, saved = templates.SaveAs(team, "x", "", 0, d) }()
		go func() { defer both.Done(); removed = assets.RemoveImage(templates, team, v.ID) }()
		both.Wait()
		switch {
		case saved == nil && errors.Is(removed, r.ErrConflict):
			kept++
		case removed == nil && errors.Is(saved, r.ErrNotFound):
			gone++
		default:
			t.Fatalf("saved %v, removed %v", saved, removed)
		}
	}
	t.Log(kept, gone)
}
