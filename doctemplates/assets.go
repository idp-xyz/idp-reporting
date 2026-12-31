package doctemplates

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"idp.local/reporting/privatedocs"
	r "idp.local/reporting/reporting"
	"image/png"
	"math"
	"path/filepath"
	"sync"
)

const MaxBackgroundBytes = 512 << 10

// What a tenant's shared space keeps of the templates that people fill in (Assets.Carry, ADR 0041): a person has 8 backgrounds and 16 pictures. The
// file of either store of one owner is at most 8 MiB, whatever their number is.
const (
	MaxTeamBackgrounds = 32
	MaxTeamImages      = 64
)

type BackgroundRef struct {
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
}
type BackgroundSummary struct {
	BackgroundRef
	Binding Binding `json:"binding"`
	Width   int     `json:"width"`
	Height  int     `json:"height"`
	Bytes   int     `json:"-"` // of the file; a listing's alone
}
type backgroundAsset struct {
	Binding Binding `json:"binding"`
	PNG     []byte  `json:"png"`
	SHA256  string  `json:"sha256"`
	Width   int     `json:"width"`
	Height  int     `json:"height"`
}

// Assets exposes immutable, private PNGs over the existing single-writer store. Beside the backgrounds it holds the private
// images of schema 2.1 templates (Images, ADR 0005), in the directory "images" of its own: a deployment that keeps backgrounds
// keeps images, owned, authorized and immutable in the same way.
type Assets struct {
	mu    sync.Mutex
	store *privatedocs.Store[backgroundAsset]
	// Images is the image store; never nil for Assets from OpenAssets.
	Images *Images
	// Fits, when set, checks a normalized background with the renderer before it is stored,
	// so that one the previews could not use (for instance, one whose PDF would exceed the
	// artifact limit) is refused at upload with the renderer's error. It runs outside the
	// store's lock, with the request's context.
	Fits func(ctx context.Context, png []byte) error
}

func validBinding(b Binding) bool {
	return b.Integration != "" && len(b.Integration) <= 128 && b.Dataset.ID != "" && len(b.Dataset.ID) <= 128 && b.Dataset.Version != "" && len(b.Dataset.Version) <= 128
}
func validBackgroundRef(ref BackgroundRef) bool {
	b, e := hex.DecodeString(ref.SHA256)
	return privatedocs.ValidID(ref.ID) && e == nil && len(b) == 32 && hex.EncodeToString(b) == ref.SHA256
}

// backgroundSize accepts the PNGs a page of some preset can be printed on: between 210 and 1754 pixels each way and the aspect
// ratio of one of the presets within 0.005 (S06-B; before it only A4 portrait, 210-1240 by 297-1754, which this still holds).
// Which preset a template's background must match is checked where a template names it (BackgroundMatchesPreset).
func backgroundSize(w, h int) bool {
	if w < 210 || w > 1754 || h < 210 || h > 1754 {
		return false
	}
	for _, p := range Presets {
		if BackgroundMatchesPreset(p, w, h) {
			return true
		}
	}
	return false
}

// BackgroundMatchesPreset says whether a PNG of w by h pixels has the aspect ratio of the preset's page within 0.005.
func BackgroundMatchesPreset(p Preset, w, h int) bool {
	return h > 0 && math.Abs(float64(w)/float64(h)-p.Width/p.Height) < 0.005
}
func normalizePNG(data []byte) ([]byte, int, int, error) {
	if len(data) == 0 || len(data) > MaxBackgroundBytes {
		return nil, 0, 0, r.ErrBudget
	}
	cfg, e := png.DecodeConfig(bytes.NewReader(data))
	if e != nil || !backgroundSize(cfg.Width, cfg.Height) {
		return nil, 0, 0, r.ErrInvalid
	}
	im, e := png.Decode(bytes.NewReader(data))
	if e != nil {
		return nil, 0, 0, r.ErrInvalid
	}
	var out bytes.Buffer
	if e = png.Encode(&out, im); e != nil {
		return nil, 0, 0, e
	}
	if out.Len() > MaxBackgroundBytes {
		return nil, 0, 0, r.ErrBudget
	}
	return out.Bytes(), cfg.Width, cfg.Height, nil
}
func validateAsset(a backgroundAsset) error {
	if !validBinding(a.Binding) || len(a.PNG) == 0 || len(a.PNG) > MaxBackgroundBytes {
		return r.ErrInvalid
	}
	cfg, e := png.DecodeConfig(bytes.NewReader(a.PNG))
	hash := sha256.Sum256(a.PNG)
	if e != nil || !backgroundSize(a.Width, a.Height) || cfg.Width != a.Width || cfg.Height != a.Height || hex.EncodeToString(hash[:]) != a.SHA256 {
		return r.ErrIntegrity
	}
	return nil
}
func OpenAssets(dir string) (*Assets, error) {
	store, e := privatedocs.OpenCap(dir, MaxTeamBackgrounds, validateAsset, backgroundKey)
	if e != nil {
		return nil, e
	}
	images, e := OpenImages(filepath.Join(dir, "images"))
	if e != nil {
		store.Close()
		return nil, e
	}
	return &Assets{store: store, Images: images}, nil
}

// OpenAssetsBackend opens the backgrounds and the images over two backends (S11-B: the platform's database, shared by every server).
func OpenAssetsBackend(backgrounds, images privatedocs.Backend) (*Assets, error) {
	store, e := privatedocs.OpenBackend(backgrounds, MaxTeamBackgrounds, validateAsset, backgroundKey)
	if e != nil {
		return nil, e
	}
	img, e := privatedocs.OpenBackend(images, MaxTeamImages, validateImage, imageKey)
	if e != nil {
		store.Close()
		return nil, e
	}
	return &Assets{store: store, Images: &Images{store: img}}, nil
}

func backgroundKey(a backgroundAsset) string {
	return a.Binding.Integration + "\x00" + a.Binding.Dataset.ID + "\x00" + a.Binding.Dataset.Version
}

func (a *Assets) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	e := a.store.Close()
	if a.Images != nil {
		if ie := a.Images.Close(); e == nil {
			e = ie
		}
	}
	return e
}
func (a *Assets) Put(ctx context.Context, owner r.Identity, binding Binding, data []byte) (BackgroundRef, error) {
	if !owner.Valid() {
		return BackgroundRef{}, r.ErrDenied
	}
	if !validBinding(binding) {
		return BackgroundRef{}, r.ErrInvalid
	}
	normalized, w, h, e := normalizePNG(data)
	if e != nil {
		return BackgroundRef{}, e
	}
	// The quota is checked before the renderer is asked, and again before saving.
	if e = a.quota(owner); e != nil {
		return BackgroundRef{}, e
	}
	if a.Fits != nil {
		if e = a.Fits(ctx, normalized); e != nil {
			return BackgroundRef{}, e
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if e = a.quota(owner); e != nil {
		return BackgroundRef{}, e
	}
	hash := sha256.Sum256(normalized)
	digest := hex.EncodeToString(hash[:])
	entry, e := a.store.Save(owner, "", 0, backgroundAsset{Binding: binding, PNG: normalized, SHA256: digest, Width: w, Height: h})
	if e != nil {
		return BackgroundRef{}, e
	}
	return BackgroundRef{ID: entry.ID, SHA256: digest}, nil
}

// quota refuses a ninth background of a person, and one more than MaxTeamBackgrounds of a tenant's shared space.
func (a *Assets) quota(owner r.Identity) error {
	all, e := a.store.List(owner)
	if e != nil {
		return e
	}
	if len(all) >= 8 && !owner.IsTeam() || len(all) >= MaxTeamBackgrounds {
		return r.ErrBudget
	}
	return nil
}

func (a *Assets) List(owner r.Identity) ([]BackgroundSummary, error) {
	all, e := a.store.List(owner)
	if e != nil {
		return nil, e
	}
	out := []BackgroundSummary{}
	for _, entry := range all {
		v := entry.Layout
		out = append(out, BackgroundSummary{BackgroundRef: BackgroundRef{ID: entry.ID, SHA256: v.SHA256}, Binding: v.Binding, Width: v.Width, Height: v.Height, Bytes: len(v.PNG)})
	}
	return out, nil
}

// Content returns a background of the owner by id: its summary and bytes. Another owner's is not found.
func (a *Assets) Content(owner r.Identity, id string) (BackgroundSummary, []byte, error) {
	if !privatedocs.ValidID(id) {
		return BackgroundSummary{}, nil, r.ErrInvalid
	}
	entry, e := a.store.Get(owner, id, 1)
	if e != nil {
		return BackgroundSummary{}, nil, e
	}
	v := entry.Layout
	return BackgroundSummary{BackgroundRef: BackgroundRef{ID: entry.ID, SHA256: v.SHA256}, Binding: v.Binding, Width: v.Width, Height: v.Height, Bytes: len(v.PNG)}, append([]byte{}, v.PNG...), nil
}

func (a *Assets) Resolve(owner r.Identity, binding Binding, ref BackgroundRef) ([]byte, error) {
	if !validBackgroundRef(ref) {
		return nil, r.ErrInvalid
	}
	entry, e := a.store.Get(owner, ref.ID, 1)
	if e != nil {
		return nil, e
	}
	v := entry.Layout
	if v.Binding != binding {
		return nil, r.ErrDenied
	}
	if v.SHA256 != ref.SHA256 {
		return nil, r.ErrIntegrity
	}
	return append([]byte{}, v.PNG...), nil
}
