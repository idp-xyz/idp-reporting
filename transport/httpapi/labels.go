package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"slices"
	"strconv"
	"time"

	"idp.local/reporting/doctemplates"
	"idp.local/reporting/labels"
	r "idp.local/reporting/reporting"
)

const labelsPath = "/api/reporting/v1/labels"

// LabelParts is what the labels' routes are composed of.
type LabelParts struct {
	Store labels.Store
	// PHI is nil in a deployment without one. What was saved is still shown there, and a version can still be withdrawn.
	PHI labels.Gateway
}

const labelPrintsPath = "/api/reporting/v1/labels/{id}/prints"

// WithLabels mounts the labels (L2, docs/L2_SCOPE.md, ADR 0035; L4, docs/L4_SCOPE.md, ADR 0037) under /api/reporting/v1/labels: saved in
// versions in the tenant's shared space, published and withdrawn there, drawn and printed by PHI. Everybody of the tenant may look at them,
// have PHI draw one and print one that is published; a designer saves and deletes, a publisher releases (RequiredRole), and one person may be
// both (ADR 0035 question 2).
func WithLabels(fallback http.Handler, authenticate Authenticate, parts LabelParts) (http.Handler, error) {
	if fallback == nil || authenticate == nil || parts.Store == nil {
		return nil, r.ErrInvalid
	}
	mux := http.NewServeMux()
	mux.Handle("/", fallback)
	m := labelRoutes{parts}
	mux.HandleFunc("GET "+labelsPath, authenticated(authenticate, m.list))
	mux.HandleFunc("POST "+labelsPath, authenticated(authenticate, m.save))
	mux.HandleFunc("GET "+labelsPath+"/capabilities", authenticated(authenticate, m.capabilities))
	mux.HandleFunc("POST "+labelsPath+"/previews", authenticated(authenticate, m.preview))
	mux.HandleFunc("GET "+labelsPath+"/printers", authenticated(authenticate, m.printers))
	mux.HandleFunc("GET "+labelsPath+"/{id}/prints", authenticated(authenticate, m.prints))
	mux.HandleFunc("POST "+labelsPath+"/{id}/prints", authenticated(authenticate, m.print))
	mux.HandleFunc("GET "+labelsPath+"/images", authenticated(authenticate, m.listImages))
	mux.HandleFunc("POST "+labelsPath+"/images", authenticated(authenticate, m.saveImage))
	mux.HandleFunc("GET "+labelsPath+"/images/{id}/content", authenticated(authenticate, m.imageContent))
	mux.HandleFunc("DELETE "+labelsPath+"/images/{id}", authenticated(authenticate, m.removeImage))
	mux.HandleFunc("GET "+labelsPath+"/{id}", authenticated(authenticate, m.open))
	mux.HandleFunc("DELETE "+labelsPath+"/{id}", authenticated(authenticate, m.remove))
	mux.HandleFunc("GET "+labelsPath+"/{id}/release", authenticated(authenticate, m.history))
	mux.HandleFunc("POST "+labelsPath+"/{id}/release", authenticated(authenticate, m.release))
	return secured(mux), nil
}

type labelRoutes struct{ LabelParts }

// phi is the tenant's PHI, or the refusal that says there is none.
func (m labelRoutes) phi(p r.Principal) (labels.Gateway, error) {
	if m.PHI == nil || !m.PHI.Serves(p.Tenant) {
		return nil, labels.NoPHI()
	}
	return m.PHI, nil
}

// images are the tenant's label images. That the bytes are those the label names is Convert's to check.
func (m labelRoutes) images(ctx context.Context, p r.Principal) labels.ImageSource {
	return func(ref doctemplates.ImageRef) ([]byte, error) {
		_, data, e := m.Store.LabelImage(ctx, r.TeamOf(p.Identity), ref.ID)
		return data, e
	}
}

// labelVersion is where one version stands, and since when.
type labelVersion struct {
	Version  int       `json:"version"`
	Status   string    `json:"status"`
	Checksum string    `json:"checksum"`
	At       time.Time `json:"at"`
}

func viewStandings(list []labels.Standing) []labelVersion {
	out := []labelVersion{}
	for _, s := range list {
		out = append(out, labelVersion{Version: s.Version, Status: s.Status(), Checksum: s.Checksum, At: s.At})
	}
	return out
}

func (m labelRoutes) list(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	all, e := m.Store.Labels(req.Context(), r.TeamOf(p.Identity))
	if e != nil {
		return e
	}
	type item struct {
		ID       string         `json:"id"`
		Name     string         `json:"name"`
		Latest   int            `json:"latest_version"`
		Revision int            `json:"revision"`
		SavedAt  time.Time      `json:"saved_at"`
		Versions []labelVersion `json:"versions"`
	}
	out := []item{}
	for _, v := range all {
		out = append(out, item{v.ID, v.Name, v.Latest, v.Revision, v.SavedAt, viewStandings(v.Standings)})
	}
	_, none := m.phi(p)
	return send(w, 200, map[string]any{"phi": none == nil, "printing": none == nil && m.PHI.Prints(p.Tenant), "labels": out})
}

// labelView is one version of a label as the routes answer it.
type labelView struct {
	ID        string          `json:"id"`
	Version   int             `json:"version"`
	Template  labels.Template `json:"template"`
	SavedAt   time.Time       `json:"saved_at"`
	SavedByMe bool            `json:"saved_by_me"`
}

func viewLabel(p r.Principal, v labels.Entry) labelView {
	return labelView{ID: v.ID, Version: v.Version, Template: v.Template, SavedAt: v.SavedAt, SavedByMe: v.SavedBy == r.ActorDigest(p.Identity)}
}

func (m labelRoutes) open(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	version := 0
	if q := req.URL.Query(); len(q) > 0 {
		n, e := strconv.Atoi(q.Get("version"))
		if len(q) != 1 || len(q["version"]) != 1 || e != nil || n < 1 {
			return r.ErrInvalid
		}
		version = n
	}
	v, e := m.Store.Label(req.Context(), r.TeamOf(p.Identity), req.PathValue("id"), version)
	if e != nil {
		return e
	}
	return send(w, 200, viewLabel(p, v))
}

// save adds a version: of a new label with an empty id and expected_version 0, else the one after expected_version. It is held to the
// template's own rules and not to PHI's, so that work can be kept while PHI is away; the publication is.
func (m labelRoutes) save(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		ID       string          `json:"id"`
		Expected int             `json:"expected_version"`
		Template labels.Template `json:"template"`
	}
	if e := decode(w, req, &input, bodyDefinition); e != nil {
		return e
	}
	// A deployment without PHI has no label designer.
	if _, e := m.phi(p); e != nil {
		return e
	}
	v, e := m.Store.SaveLabel(req.Context(), r.TeamOf(p.Identity), r.ActorDigest(p.Identity), input.ID, input.Expected, input.Template)
	if e != nil {
		return e
	}
	recordObject(w, v.ID)
	return send(w, 201, viewLabel(p, v))
}

func (m labelRoutes) remove(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if e := bare(req); e != nil {
		return e
	}
	id := req.PathValue("id")
	if e := m.Store.DeleteLabel(req.Context(), r.TeamOf(p.Identity), id); e != nil {
		return e
	}
	return send(w, 200, map[string]any{"id": id, "state": "deleted"})
}

func (m labelRoutes) capabilities(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	phi, e := m.phi(p)
	if e != nil {
		return e
	}
	c, e := phi.Capabilities(req.Context(), p.Tenant)
	if e != nil {
		return e
	}
	return send(w, 200, c)
}

// preview answers PHI's picture of a template that need not be saved: with the values given, or with the samples when none are. Values are held
// to the fields here first, as a print's are, so that whoever typed them is told which one is wrong.
func (m labelRoutes) preview(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		Template labels.Template   `json:"template"`
		Values   map[string]string `json:"values"`
		Format   string            `json:"output_format"`
	}
	if e := decode(w, req, &input, bodyDefinition); e != nil {
		return e
	}
	phi, e := m.phi(p)
	if e != nil {
		return e
	}
	c, e := phi.Capabilities(req.Context(), p.Tenant)
	if e != nil {
		return e
	}
	if !slices.Contains(c.OutputFormats, input.Format) {
		return r.ErrInvalid
	}
	out, e := labels.Convert(input.Template, c, m.images(req.Context(), p))
	if e != nil {
		return e
	}
	if input.Values == nil {
		input.Values = input.Template.SampleParameters()
	} else if e = input.Template.CheckValues(input.Values); e != nil {
		return e
	}
	picture, e := phi.Preview(req.Context(), p.Tenant, out, input.Values, input.Format)
	if e != nil {
		return e
	}
	digest := sha256.Sum256(picture)
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(len(picture)))
	w.Header().Set("Content-Disposition", `inline; filename="label.png"`)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox; frame-ancestors 'none'")
	w.Header().Set("X-Content-SHA256", hex.EncodeToString(digest[:]))
	w.WriteHeader(200)
	if _, e = w.Write(picture); e != nil {
		panic(http.ErrAbortHandler)
	}
	return nil
}

// labelState is where the versions of a label stand and how that came to be.
func labelState(p r.Principal, v labels.Release) map[string]any {
	type event struct {
		Revision int       `json:"revision"`
		Action   string    `json:"action"`
		Version  int       `json:"version"`
		At       time.Time `json:"at"`
		ByMe     bool      `json:"by_me"`
	}
	history := []event{}
	for _, h := range v.History {
		history = append(history, event{h.Revision, h.Action, h.Version, h.At, h.By == r.ActorDigest(p.Identity)})
	}
	return map[string]any{"revision": v.Revision, "versions": viewStandings(v.Standings), "history": history}
}

func (m labelRoutes) history(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	v, e := m.Store.LabelRelease(req.Context(), r.TeamOf(p.Identity), req.PathValue("id"))
	if e != nil {
		return e
	}
	return send(w, 200, labelState(p, v))
}

// release publishes a version, which PHI must be able to draw as it is now, or withdraws one, which asks PHI nothing: a label that must not be
// printed any more is withdrawn also while PHI is away.
func (m labelRoutes) release(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		Action   string `json:"action"`
		Version  int    `json:"version"`
		Expected int    `json:"expected_revision"`
	}
	if e := decode(w, req, &input, bodySmall); e != nil {
		return e
	}
	team, by, id := r.TeamOf(p.Identity), r.ActorDigest(p.Identity), req.PathValue("id")
	var state labels.Release
	var e error
	switch input.Action {
	case labels.Withdraw:
		state, e = m.Store.WithdrawLabel(req.Context(), team, by, id, input.Version, input.Expected)
	case labels.Publish:
		phi, none := m.phi(p)
		if none != nil {
			return none
		}
		if input.Version < 1 {
			return r.ErrInvalid
		}
		v, missing := m.Store.Label(req.Context(), team, id, input.Version)
		if missing != nil {
			return missing
		}
		out, refused := labels.Ready(req.Context(), phi, p.Tenant, v.Template, m.images(req.Context(), p))
		if refused != nil {
			return refused
		}
		state, e = m.Store.PublishLabel(req.Context(), team, by, id, input.Version, input.Expected, out)
	default:
		return r.ErrInvalid
	}
	if e != nil {
		return e
	}
	return send(w, 200, labelState(p, state))
}
