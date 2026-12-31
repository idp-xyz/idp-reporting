package httpapi

import (
	"net/http"
	"strings"

	"idp.local/reporting/doctemplates"
	"idp.local/reporting/privatedocs"
	r "idp.local/reporting/reporting"
)

const (
	sharedImagesPath      = "/api/reporting/v1/team/document-images"
	sharedBackgroundsPath = "/api/reporting/v1/team/document-backgrounds"
)

// removesSharedAsset says whether a route deletes a picture or a background that the tenant shares. It is a publisher's (ADR 0041): others fill in
// what shows it, and nothing brings it back.
func removesSharedAsset(method, pattern string) bool {
	return method == http.MethodDelete && (strings.HasSuffix(pattern, sharedImagesPath+"/{id}") || strings.HasSuffix(pattern, sharedBackgroundsPath+"/{id}"))
}

// sharedAsset is a picture or a background of the tenant's shared templates, and the templates that show it.
type sharedAsset struct {
	ID     string      `json:"id"`
	SHA256 string      `json:"sha256"`
	Format string      `json:"format"`
	Width  int         `json:"width"`
	Height int         `json:"height"`
	Bytes  int         `json:"bytes"`
	UsedBy []sharedUse `json:"used_by"`
	// InUse says that it cannot be deleted now.
	InUse bool `json:"in_use"`
}

type sharedUse struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Versions  []int  `json:"versions"`
	Published bool   `json:"published"`
	Latest    bool   `json:"latest"`
}

func viewUses(v sharedAsset, uses []doctemplates.AssetUse) sharedAsset {
	v.UsedBy = []sharedUse{}
	for _, u := range uses {
		v.UsedBy = append(v.UsedBy, sharedUse{u.ID, u.Name, u.Versions, u.Published, u.Latest})
		v.InUse = v.InUse || u.Now()
	}
	return v
}

// mountSharedAssets mounts what the tenant's shared templates that people fill in keep of pictures and backgrounds: everybody of the tenant sees
// what there is and which templates show it, as they see the templates, and a publisher deletes what none needs.
func mountSharedAssets(mux *http.ServeMux, authenticate Authenticate, templates *doctemplates.Store, assets *doctemplates.Assets) {
	list := func(name string, limit int, read func(r.Identity) ([]sharedAsset, error)) func(http.ResponseWriter, *http.Request, r.Principal) error {
		return func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
			if len(req.URL.Query()) != 0 {
				return r.ErrInvalid
			}
			team := r.TeamOf(p.Identity)
			all, e := read(team)
			if e != nil {
				return e
			}
			var uses map[string][]doctemplates.AssetUse
			if len(all) > 0 {
				var held []privatedocs.Kept[doctemplates.Document]
				if held, e = templates.Everything(team); e != nil {
					return e
				}
				uses = doctemplates.Uses(held)
			}
			for n := range all {
				all[n] = viewUses(all[n], uses[all[n].ID])
			}
			return send(w, 200, map[string]any{name: all, "limit": limit})
		}
	}
	remove := func(fn func(*doctemplates.Store, r.Identity, string) error) func(http.ResponseWriter, *http.Request, r.Principal) error {
		return func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
			if e := bare(req); e != nil {
				return e
			}
			id := req.PathValue("id")
			if e := fn(templates, r.TeamOf(p.Identity), id); e != nil {
				return e
			}
			return send(w, 200, map[string]any{"id": id, "state": "deleted"})
		}
	}
	mux.HandleFunc("GET "+sharedBackgroundsPath, authenticated(authenticate, list("backgrounds", doctemplates.MaxTeamBackgrounds, func(team r.Identity) ([]sharedAsset, error) {
		all, e := assets.List(team)
		out := []sharedAsset{}
		for _, v := range all {
			out = append(out, sharedAsset{ID: v.ID, SHA256: v.SHA256, Format: doctemplates.FormatPNG, Width: v.Width, Height: v.Height, Bytes: v.Bytes})
		}
		return out, e
	})))
	mux.HandleFunc("DELETE "+sharedBackgroundsPath+"/{id}", authenticated(authenticate, remove(assets.Remove)))
	if assets.Images == nil {
		return
	}
	mux.HandleFunc("GET "+sharedImagesPath, authenticated(authenticate, list("images", doctemplates.MaxTeamImages, func(team r.Identity) ([]sharedAsset, error) {
		all, e := assets.Images.List(team)
		out := []sharedAsset{}
		for _, v := range all {
			out = append(out, sharedAsset{ID: v.ID, SHA256: v.SHA256, Format: v.Format, Width: v.Width, Height: v.Height, Bytes: v.Bytes})
		}
		return out, e
	})))
	mux.HandleFunc("DELETE "+sharedImagesPath+"/{id}", authenticated(authenticate, remove(assets.RemoveImage)))
}
