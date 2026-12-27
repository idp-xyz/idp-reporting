package doctemplates

import (
	"context"
	"errors"

	r "idp.local/reporting/reporting"
)

// AssetPlace is where the pictures and the background of a template are looked for: whose they are, and of which binding.
type AssetPlace struct {
	Owner   r.Identity
	Binding Binding
}

// Carry makes a template's pictures and background those of the place it is saved in (ADR 0041): one that is there is left as it is, and one that
// is in another of the places the caller may take it from is copied, and named by the copy. A picture the place has already is not kept twice. So
// a template that is shared takes its pictures along, and nobody's own store is opened to others. What is found nowhere is ErrNotFound.
func (a *Assets) Carry(ctx context.Context, d Document, to AssetPlace, from ...AssetPlace) (Document, error) {
	d, e := copyDocument(d)
	if e != nil {
		return Document{}, e
	}
	// here says whether the place has it; what is there under another digest stays the refusal it is.
	here := func(e error) (bool, error) {
		if e == nil || !errors.Is(e, r.ErrNotFound) && !errors.Is(e, r.ErrDenied) {
			return true, e
		}
		return false, nil
	}
	if ref := d.BackgroundRefOf(); ref != nil {
		_, e = a.Resolve(to.Owner, to.Binding, *ref)
		found, e := here(e)
		if e != nil {
			return Document{}, e
		}
		if !found {
			if *ref, e = a.carryBackground(ctx, *ref, to, from); e != nil {
				return Document{}, e
			}
		}
	}
	e = d.eachImage(func(ref *ImageRef) error {
		if a.Images == nil {
			return r.ErrUnsupported
		}
		_, e := a.Images.Resolve(to.Owner, to.Binding, *ref)
		found, e := here(e)
		if e != nil || found {
			return e
		}
		*ref, e = a.Images.carry(ctx, *ref, to, from)
		return e
	})
	return d, e
}

// eachImage hands over the reference of every picture of a 2.x document, to be read or replaced.
func (d Document) eachImage(fn func(*ImageRef) error) error {
	if d.Bands == nil {
		return nil
	}
	var bands [][]Item
	for _, b := range []*Band{d.Bands.PageHeader, d.Bands.DocumentHeader, d.Bands.DocumentFooter, d.Bands.PageFooter} {
		if b != nil {
			bands = append(bands, b.Elements)
		}
	}
	for _, items := range bands {
		for k := range items {
			if items[k].Type == TypeImage && items[k].Image != nil {
				if e := fn(items[k].Image); e != nil {
					return e
				}
			}
		}
	}
	return nil
}

func (a *Assets) carryBackground(ctx context.Context, ref BackgroundRef, to AssetPlace, from []AssetPlace) (BackgroundRef, error) {
	for _, place := range from {
		data, e := a.Resolve(place.Owner, place.Binding, ref)
		if errors.Is(e, r.ErrNotFound) || errors.Is(e, r.ErrDenied) {
			continue
		}
		if e != nil {
			return ref, e
		}
		all, e := a.List(to.Owner)
		if e != nil {
			return ref, e
		}
		for _, v := range all {
			if v.Binding == to.Binding && v.SHA256 == ref.SHA256 {
				return v.BackgroundRef, nil
			}
		}
		return a.Put(ctx, to.Owner, to.Binding, data)
	}
	return ref, r.ErrNotFound
}

func (i *Images) carry(ctx context.Context, ref ImageRef, to AssetPlace, from []AssetPlace) (ImageRef, error) {
	for _, place := range from {
		data, e := i.Resolve(place.Owner, place.Binding, ref)
		if errors.Is(e, r.ErrNotFound) || errors.Is(e, r.ErrDenied) {
			continue
		}
		if e != nil {
			return ref, e
		}
		all, e := i.List(to.Owner)
		if e != nil {
			return ref, e
		}
		for _, v := range all {
			if v.Binding == to.Binding && v.SHA256 == ref.SHA256 {
				return v.Ref(), nil
			}
		}
		v, e := i.Put(ctx, to.Owner, to.Binding, data)
		return v.Ref(), e
	}
	return ref, r.ErrNotFound
}
