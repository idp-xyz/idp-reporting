package doctemplates

import (
	"idp.local/reporting/privatedocs"
	r "idp.local/reporting/reporting"
)

// The pictures and backgrounds of the templates that people fill in belong to the space the templates are in (Assets.Carry, ADR 0041), which
// holds so many of them. What no template shows any more is deleted here.

// AssetUse is a template that shows a picture or a background: in which of its versions, and whether the published one or the latest is of them.
type AssetUse struct {
	ID        string
	Name      string // of the latest version
	Versions  []int
	Published bool
	Latest    bool
}

// Now says whether the template still needs it: what is published is filled in by others, and the latest version is what a designer goes on with.
func (u AssetUse) Now() bool { return u.Published || u.Latest }

// Uses answers, by the id of a picture or a background, the templates that show it.
func Uses(all []privatedocs.Kept[Document]) map[string][]AssetUse {
	out := map[string][]AssetUse{}
	for _, k := range all {
		last := k.Versions[len(k.Versions)-1]
		at := map[string]int{} // the place of this template in out[id]
		for _, v := range k.Versions {
			seen := map[string]bool{}
			for _, id := range v.Layout.assetIDs() {
				if seen[id] {
					continue
				}
				seen[id] = true
				n, ok := at[id]
				if !ok {
					n = len(out[id])
					at[id] = n
					out[id] = append(out[id], AssetUse{ID: last.ID, Name: last.Layout.Name})
				}
				u := &out[id][n]
				u.Versions = append(u.Versions, v.Version)
				u.Published = u.Published || v.Version == k.Published
				u.Latest = u.Latest || v.Version == last.Version
			}
		}
	}
	return out
}

// assetIDs are the ids of the background and the pictures the document names.
func (d Document) assetIDs() []string {
	out := []string{}
	if ref := d.BackgroundRefOf(); ref != nil {
		out = append(out, ref.ID)
	}
	for _, bi := range d.Items() {
		if bi.Item.Type == TypeImage && bi.Item.Image != nil {
			out = append(out, bi.Item.Image.ID)
		}
	}
	return out
}

// Guard has the templates ask, when one that people fill in is saved or published, whether its pictures are still there: between the look of
// whoever saves it and the save, somebody may have deleted one (Remove). The pictures of a dataset's template are another store's to ask for.
func (a *Assets) Guard(templates *Store) {
	templates.Holds = func(owner r.Identity, d Document) error {
		if !d.FilledIn() {
			return nil
		}
		index := a.Index(owner)
		if ref := d.BackgroundRefOf(); ref != nil {
			if e := index.Background(d.Binding, *ref); e != nil {
				return e
			}
		}
		for _, bi := range d.Items() {
			if bi.Item.Type != TypeImage || bi.Item.Image == nil {
				continue
			}
			if a.Images == nil {
				return r.ErrUnsupported
			}
			if e := index.Image(d.Binding, *bi.Item.Image); e != nil {
				return e
			}
		}
		return nil
	}
}

// Remove deletes a background of the owner's, and RemoveImage a picture. It is ErrConflict while the published or the latest version of a template
// of the owner's shows it (AssetUse.Now). An older version that did cannot be opened or published again. Nothing brings it back.
func (a *Assets) Remove(templates *Store, owner r.Identity, id string) error {
	return remove(templates, a.store, owner, id)
}

// RemoveImage is Remove of a picture.
func (a *Assets) RemoveImage(templates *Store, owner r.Identity, id string) error {
	if a.Images == nil {
		return r.ErrUnsupported
	}
	return remove(templates, a.Images.store, owner, id)
}

func remove[T any](templates *Store, from *privatedocs.Store[T], owner r.Identity, id string) error {
	return templates.While(owner, func(all []privatedocs.Kept[Document]) error {
		for _, u := range Uses(all)[id] {
			if u.Now() {
				return r.ErrConflict
			}
		}
		return from.Delete(owner, id, false)
	})
}
