package doctemplates

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"testing"

	r "idp.local/reporting/reporting"
)

// The pictures of a template that is shared go with it, once, and nobody's own store is opened to others (ADR 0041).
func TestATemplateTakesItsPicturesAlong(t *testing.T) {
	a, e := OpenAssets(filepath.Join(t.TempDir(), "assets"))
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	picture := func(w, h int, c color.Color) []byte {
		im := image.NewNRGBA(image.Rect(0, 0, w, h))
		im.Set(3, 3, c)
		var b bytes.Buffer
		if e := png.Encode(&b, im); e != nil {
			t.Fatal(e)
		}
		return b.Bytes()
	}
	me, other := r.Identity{Tenant: "t", Issuer: "i", Subject: "me"}, r.Identity{Tenant: "t", Issuer: "i", Subject: "other"}
	mine, team := AssetPlace{me, FillBinding}, AssetPlace{r.TeamOf(me), FillBinding}
	logo, e := a.Images.Put(t.Context(), me, FillBinding, picture(40, 40, color.Black))
	if e != nil {
		t.Fatal(e)
	}
	ground, e := a.Put(t.Context(), me, FillBinding, picture(210, 297, color.White))
	if e != nil {
		t.Fatal(e)
	}
	d, e := quotation(t, func(d map[string]any) {
		d["schema_version"] = "2.1"
		d["page"] = map[string]any{"print": map[string]any{"offset_x": 0, "offset_y": 0, "background": map[string]any{"id": ground.ID, "sha256": ground.SHA256}, "variables_only": false}}
		header := d["bands"].(map[string]any)["document_header"].(map[string]any)
		header["elements"] = append(header["elements"].([]any), map[string]any{"id": "e90", "type": "image", "x": 100, "y": 0, "width": 20, "height": 20, "image": map[string]any{"id": logo.ID, "sha256": logo.SHA256}})
	})
	if e != nil {
		t.Fatal(e)
	}
	refs := func(d Document) (out []string) {
		out = append(out, d.BackgroundRefOf().ID)
		_ = d.eachImage(func(ref *ImageRef) error { out = append(out, ref.ID); return nil })
		return out
	}
	own, e := a.Carry(t.Context(), d, mine, mine, team)
	if e != nil || refs(own)[0] != ground.ID || refs(own)[1] != logo.ID {
		t.Fatal("what is there already is replaced", refs(own), e)
	}
	shared, e := a.Carry(t.Context(), d, team, mine, team)
	if e != nil || refs(shared)[0] == ground.ID || refs(shared)[1] == logo.ID {
		t.Fatal(refs(shared), e)
	}
	if refs(d)[0] != ground.ID || refs(d)[1] != logo.ID {
		t.Error("the template that was handed over was changed")
	}
	again, e := a.Carry(t.Context(), d, team, mine, team)
	if e != nil || refs(again)[0] != refs(shared)[0] || refs(again)[1] != refs(shared)[1] {
		t.Error("kept twice", refs(again), refs(shared), e)
	}
	theirs := AssetPlace{other, FillBinding}
	if taken, e := a.Carry(t.Context(), shared, theirs, theirs, team); e != nil || refs(taken)[1] == refs(shared)[1] {
		t.Error("a colleague's copy", e)
	}
	if _, e = a.Carry(t.Context(), d, AssetPlace{r.Identity{Tenant: "t", Issuer: "i", Subject: "third"}, FillBinding}, theirs); !errors.Is(e, r.ErrNotFound) {
		t.Error("another's own picture", e)
	}
}
