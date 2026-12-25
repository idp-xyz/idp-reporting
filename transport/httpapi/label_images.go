package httpapi

import (
	"encoding/base64"
	"net/http"
	"strconv"
	"time"

	"idp.local/reporting/doctemplates"
	"idp.local/reporting/labels"
	r "idp.local/reporting/reporting"
)

// labelImage is an image as the routes answer it.
type labelImage struct {
	ID      string    `json:"id"`
	SHA256  string    `json:"sha256"`
	Format  string    `json:"format"`
	Width   int       `json:"width"`
	Height  int       `json:"height"`
	SavedAt time.Time `json:"saved_at"`
}

func viewLabelImage(v labels.Image) labelImage {
	return labelImage{v.ID, v.SHA256, v.Format, v.Width, v.Height, v.SavedAt}
}

func (m labelRoutes) listImages(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	all, e := m.Store.LabelImages(req.Context(), r.TeamOf(p.Identity))
	if e != nil {
		return e
	}
	out := []labelImage{}
	for _, v := range all {
		out = append(out, viewLabelImage(v))
	}
	return send(w, 200, map[string]any{"images": out, "limit": labels.MaxImages})
}

// saveImage keeps an image for the tenant's labels. One that is there already is answered as it is, so that a picture that is uploaded for
// every label it stands on is kept once.
func (m labelRoutes) saveImage(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		Image string `json:"image"`
	}
	if e := decode(w, req, &input, bodyDocument); e != nil {
		return e
	}
	if _, e := m.phi(p); e != nil {
		return e
	}
	if len(input.Image) > base64.StdEncoding.EncodedLen(doctemplates.MaxImageBytes) {
		return r.ErrBudget
	}
	data, e := base64.StdEncoding.Strict().DecodeString(input.Image)
	if e != nil {
		return r.ErrInvalid
	}
	v, e := m.Store.SaveLabelImage(req.Context(), r.TeamOf(p.Identity), data)
	if e != nil {
		return e
	}
	recordObject(w, v.ID)
	return send(w, 201, viewLabelImage(v))
}

// imageContent answers the bytes, for the console's canvas, to everybody of the tenant who may look at its labels.
func (m labelRoutes) imageContent(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	v, data, e := m.Store.LabelImage(req.Context(), r.TeamOf(p.Identity), req.PathValue("id"))
	if e != nil {
		return e
	}
	media, name := "image/png", "image.png"
	if v.Format == doctemplates.FormatJPEG {
		media, name = "image/jpeg", "image.jpg"
	}
	w.Header().Set("Content-Type", media)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Content-Disposition", `inline; filename="`+name+`"`)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox; frame-ancestors 'none'")
	w.Header().Set("X-Content-SHA256", v.SHA256)
	w.WriteHeader(200)
	if _, e = w.Write(data); e != nil {
		panic(http.ErrAbortHandler)
	}
	return nil
}

func (m labelRoutes) removeImage(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if e := bare(req); e != nil {
		return e
	}
	id := req.PathValue("id")
	if e := m.Store.DeleteLabelImage(req.Context(), r.TeamOf(p.Identity), id); e != nil {
		return e
	}
	return send(w, 200, map[string]any{"id": id, "state": "deleted"})
}
