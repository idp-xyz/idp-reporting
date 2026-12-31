package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"idp.local/reporting/doctemplates"
	"idp.local/reporting/fills"
	"idp.local/reporting/privatedocs"
	r "idp.local/reporting/reporting"
)

const (
	fillTemplatesPath = "/api/reporting/v1/fill-templates"
	fillsPath         = "/api/reporting/v1/fills"
	fillOutputsPath   = "/api/reporting/v1/fills/{id}/outputs"
)

// FillRenderer is the part of a renderer that draws what people filled in, several documents of one template as one file.
type FillRenderer interface {
	FillDocuments(ctx context.Context, d doctemplates.Document, docs []doctemplates.BoundDocument, background []byte, images map[string][]byte, preview bool) ([]byte, int, error)
	// FillPicture is a PNG picture of one page of the preview: which one it is, and of how many.
	FillPicture(ctx context.Context, d doctemplates.Document, doc doctemplates.BoundDocument, background []byte, images map[string][]byte, page int) (png []byte, shown, pages int, err error)
}

// FillParts is what the routes of the templates that people fill in are composed of.
type FillParts struct {
	Store     fills.Store
	Templates *doctemplates.Store
	// Renderer is nil in a deployment that makes no PDF: what was filled in is still kept and shown there. Assets too may be nil.
	Renderer DocumentRenderer
	Assets   *doctemplates.Assets
}

// WithFills mounts the templates that people fill in, and what they filled in (ADR 0041): everybody who is signed in fills in what was published,
// of their own templates and of the tenant's shared ones. A record is its owner's alone. A document is made of a saved record and is not kept.
func WithFills(fallback http.Handler, authenticate Authenticate, parts FillParts) (http.Handler, error) {
	if fallback == nil || authenticate == nil || parts.Store == nil || parts.Templates == nil {
		return nil, r.ErrInvalid
	}
	mux := http.NewServeMux()
	mux.Handle("/", fallback)
	m := fillRoutes{parts}
	mux.HandleFunc("GET "+fillTemplatesPath, authenticated(authenticate, m.templates))
	mux.HandleFunc("GET "+fillTemplatesPath+"/{space}/{id}", authenticated(authenticate, m.template))
	mux.HandleFunc("POST "+fillTemplatesPath+"/{space}/{id}/previews", authenticated(authenticate, m.preview))
	mux.HandleFunc("GET "+fillsPath, authenticated(authenticate, m.list))
	mux.HandleFunc("POST "+fillsPath, authenticated(authenticate, m.create))
	mux.HandleFunc("GET "+fillsPath+"/{id}", authenticated(authenticate, m.open))
	mux.HandleFunc("PUT "+fillsPath+"/{id}", authenticated(authenticate, m.replace))
	mux.HandleFunc("DELETE "+fillsPath+"/{id}", authenticated(authenticate, m.remove))
	mux.HandleFunc("POST "+fillOutputsPath, authenticated(authenticate, m.output))
	return secured(mux), nil
}

type fillRoutes struct{ FillParts }

// fillSpace is the space a request names: the caller's own, which is also what one that names none means, or the tenant's shared one.
func fillSpace(name string) (docSpace, error) {
	switch name {
	case "", fills.SpaceOwn:
		return ownSpace, nil
	case fills.SpaceTeam:
		return teamSpace, nil
	}
	return docSpace{}, r.ErrInvalid
}

// assetsOf is whose pictures and background a template has. Those of a dataset's are the caller's, whatever space the template is in; those of one
// that people fill in are the space's, so that everybody who fills it in sees them.
func assetsOf(space docSpace, p r.Principal, d doctemplates.Document) r.Identity {
	if d.FilledIn() {
		return space.owner(p.Identity)
	}
	return p.Identity
}

// carryFillAssets makes the pictures of a template that people fill in the space's own when it is saved there (doctemplates.Carry): the caller may
// take them from their own store and from the tenant's.
func carryFillAssets(space docSpace, assets *doctemplates.Assets) func(*http.Request, r.Principal, doctemplates.Document) (doctemplates.Document, error) {
	return func(req *http.Request, p r.Principal, d doctemplates.Document) (doctemplates.Document, error) {
		if !d.FilledIn() || assets == nil {
			return d, nil
		}
		if e := doctemplates.Validate(d); e != nil {
			return d, e
		}
		at := func(owner r.Identity) doctemplates.AssetPlace {
			return doctemplates.AssetPlace{Owner: owner, Binding: doctemplates.FillBinding}
		}
		return assets.Carry(req.Context(), d, at(space.owner(p.Identity)), at(p.Identity), at(r.TeamOf(p.Identity)))
	}
}

// mountFillCopies mounts the way from a template that people fill in to one of a dataset: its fields are mapped to the dataset's columns, the
// layout stays as it is, and the copy is a new template of the caller's own.
func mountFillCopies(mux *http.ServeMux, base string, space docSpace, authenticate Authenticate, store *doctemplates.Store, assets *doctemplates.Assets, authorize, accept func(*http.Request, r.Principal, doctemplates.Document) error, describeBinding func(*http.Request, r.Principal, doctemplates.Binding) (r.Dataset, error)) {
	mux.HandleFunc("POST "+base+"/{id}/copy", authenticated(authenticate, func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		var input struct {
			Version int                                  `json:"version"`
			Binding *doctemplates.Binding                `json:"binding"`
			Name    string                               `json:"name"`
			Mapping map[string]doctemplates.FieldMapping `json:"mapping"`
		}
		if e := decode(w, req, &input, bodyDocument); e != nil {
			return e
		}
		if input.Binding == nil || input.Mapping == nil || *input.Binding == doctemplates.FillBinding {
			return r.ErrInvalid
		}
		if e := checkMapping(input.Mapping); e != nil {
			return e
		}
		entry, e := store.Get(space.owner(p.Identity), req.PathValue("id"), input.Version)
		if e != nil {
			return e
		}
		if !entry.Layout.FilledIn() {
			return r.ErrUnsupported
		}
		if _, e = describeBinding(req, p, *input.Binding); e != nil {
			return e
		}
		name := input.Name
		if name == "" {
			name = entry.Layout.Name
		}
		doc, e := entry.Layout.BindFields(*input.Binding, name, input.Mapping)
		if e != nil {
			return e
		}
		if assets != nil {
			doc, e = assets.Carry(req.Context(), doc, doctemplates.AssetPlace{Owner: p.Identity, Binding: *input.Binding}, doctemplates.AssetPlace{Owner: space.owner(p.Identity), Binding: doctemplates.FillBinding})
			if e != nil {
				return e
			}
		}
		// authorize is the space's; of a template of a dataset it asks the same in every space.
		if e = authorize(req, p, doc); e != nil {
			return e
		}
		if e = accept(req, p, doc); e != nil {
			return e
		}
		saved, e := store.Save(p.Identity, "", 0, doc)
		if e != nil {
			return e
		}
		recordObject(w, saved.ID)
		return send(w, 201, map[string]any{"id": saved.ID, "version": saved.Version, "config": saved.Layout})
	}))
}

// renderFilled makes the documents of what was filled in: held to the template first, all of them, so that everything that is wrong is told at
// once; then laid out. A preview may lack what is required.
func renderFilled(req *http.Request, p r.Principal, space docSpace, renderer DocumentRenderer, d doctemplates.Document, docs []doctemplates.FillDocument, assets *doctemplates.Assets, preview bool) ([]byte, int, error) {
	fr, ok := renderer.(FillRenderer)
	if !ok {
		return nil, 0, r.ErrUnsupported
	}
	bound, background, images, e := fillParts(p, space, d, docs, assets, preview)
	if e != nil {
		return nil, 0, e
	}
	pdf, pages, e := fr.FillDocuments(req.Context(), d, bound, background, images, preview)
	if e != nil {
		return nil, 0, e
	}
	if len(pdf) > r.MaxArtifactBytes {
		return nil, 0, r.ErrBudget
	}
	if len(pdf) < 8 || string(pdf[:5]) != "%PDF-" {
		return nil, 0, r.ErrIntegrity
	}
	return pdf, pages, nil
}

// fillParts is what the documents of what was filled in are laid out from: their values bound, and the template's background and pictures.
func fillParts(p r.Principal, space docSpace, d doctemplates.Document, docs []doctemplates.FillDocument, assets *doctemplates.Assets, preview bool) ([]doctemplates.BoundDocument, []byte, map[string][]byte, error) {
	bound, wrong := make([]doctemplates.BoundDocument, len(docs)), []doctemplates.FillProblem{}
	for n, doc := range docs {
		var e error
		bound[n], e = doctemplates.FillIn(d, doc, n, !preview)
		var refused *doctemplates.FillRefusal
		switch {
		case errors.As(e, &refused):
			wrong = append(wrong, refused.Problems...)
		case e != nil:
			return nil, nil, nil, &doctemplates.InDocument{Document: n, Err: e}
		}
	}
	if len(wrong) > 0 {
		return nil, nil, nil, &doctemplates.FillRefusal{Problems: wrong[:min(len(wrong), 100)]}
	}
	owner := assetsOf(space, p, d)
	background, e := resolveDocumentBackground(owner, d, assets)
	if e != nil {
		return nil, nil, nil, e
	}
	images, e := resolveDocumentImages(owner, d, assets)
	return bound, background, images, e
}

// published is a template that may be filled in: the published version of one that asks for values. Any other is not found.
func (m fillRoutes) published(p r.Principal, space, id string) (privatedocs.Entry[doctemplates.Document], docSpace, error) {
	var none privatedocs.Entry[doctemplates.Document]
	at, e := fillSpace(space)
	if e != nil || space == "" {
		return none, at, r.ErrNotFound
	}
	entry, e := m.Templates.Published(at.owner(p.Identity), id)
	if e != nil {
		return none, at, e
	}
	if !entry.Layout.FilledIn() {
		return none, at, r.ErrNotFound
	}
	return entry, at, nil
}

// fillTemplate is a template as the list of those that may be filled in has it.
type fillTemplate struct {
	Space   string `json:"space"`
	ID      string `json:"id"`
	Version int    `json:"version"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Preset  string `json:"preset"`
	// Table says whether a document has rows; one without is of its values alone.
	Table  bool `json:"table"`
	Fields int  `json:"field_count"`
}

func fillTemplateOf(space string, v privatedocs.Entry[doctemplates.Document]) fillTemplate {
	pre, _ := v.Layout.PagePreset()
	return fillTemplate{space, v.ID, v.Version, v.Layout.Name, v.Layout.Kind, pre.ID, !v.Layout.Form(), len(v.Layout.Fields)}
}

func (m fillRoutes) templates(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	out := []fillTemplate{}
	for _, space := range []string{fills.SpaceTeam, fills.SpaceOwn} {
		at, _ := fillSpace(space)
		all, e := m.Templates.AllPublished(at.owner(p.Identity))
		if e != nil {
			return e
		}
		for _, v := range all {
			if v.Layout.FilledIn() {
				out = append(out, fillTemplateOf(space, v))
			}
		}
	}
	_, ok := m.Renderer.(FillRenderer)
	return send(w, 200, map[string]any{"pdf": ok, "templates": out})
}

func (m fillRoutes) template(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	v, _, e := m.published(p, req.PathValue("space"), req.PathValue("id"))
	if e != nil {
		return e
	}
	_, ok := m.Renderer.(FillRenderer)
	return send(w, 200, struct {
		fillTemplate
		Asks []doctemplates.FillField `json:"fields"`
		// Places says which field stands in an element, so that a value that does not fit is told by its name.
		Places       map[string]string `json:"places"`
		PDF          bool              `json:"pdf"`
		MaxRows      int               `json:"max_rows"`
		MaxDocuments int               `json:"max_documents"`
	}{fillTemplateOf(req.PathValue("space"), v), v.Layout.Fields, places(v.Layout), ok, doctemplates.MaxFillRows, doctemplates.MaxFillDocuments})
}

func places(d doctemplates.Document) map[string]string {
	out := map[string]string{}
	for _, bi := range d.Items() {
		if bi.Item.Source == doctemplates.SourceField || bi.Item.Source == doctemplates.SourceGroupSum {
			out[bi.Item.ID] = bi.Item.Field
		}
	}
	return out
}

func (m fillRoutes) preview(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		Version  int                        `json:"version"`
		Document *doctemplates.FillDocument `json:"document"`
		// Page asks for a picture of that page (PNG), from 1, and not for the file.
		Page *int `json:"page"`
	}
	if e := decode(w, req, &input, bodyDocument); e != nil {
		return e
	}
	if input.Document == nil {
		return r.ErrInvalid
	}
	v, space, e := m.published(p, req.PathValue("space"), req.PathValue("id"))
	if e != nil {
		return e
	}
	if v.Version != input.Version {
		return r.ErrUnpublished
	}
	docs := []doctemplates.FillDocument{*input.Document}
	if input.Page != nil {
		return m.picture(w, req, p, space, v.Layout, docs, *input.Page)
	}
	pdf, _, e := renderFilled(req, p, space, m.Renderer, v.Layout, docs, m.Assets, true)
	if e != nil {
		return e
	}
	return sendPreviewPDF(w, pdf)
}

// picture answers one page of a preview as a picture: X-Page says which one it is, X-Pages how many there are.
func (m fillRoutes) picture(w http.ResponseWriter, req *http.Request, p r.Principal, space docSpace, d doctemplates.Document, docs []doctemplates.FillDocument, page int) error {
	fr, ok := m.Renderer.(FillRenderer)
	if !ok {
		return r.ErrUnsupported
	}
	if page < 1 {
		return r.ErrInvalid
	}
	bound, background, images, e := fillParts(p, space, d, docs, m.Assets, true)
	if e != nil {
		return e
	}
	png, shown, pages, e := fr.FillPicture(req.Context(), d, bound[0], background, images, page)
	if e != nil {
		return e
	}
	digest := sha256.Sum256(png)
	h := w.Header()
	h.Set("Content-Type", "image/png")
	h.Set("Content-Length", strconv.Itoa(len(png)))
	h.Set("Content-Disposition", `inline; filename="document-preview.png"`)
	h.Set("X-Content-SHA256", hex.EncodeToString(digest[:]))
	h.Set("X-Page", strconv.Itoa(shown))
	h.Set("X-Pages", strconv.Itoa(pages))
	w.WriteHeader(200)
	if _, e = w.Write(png); e != nil {
		panic(http.ErrAbortHandler)
	}
	return nil
}

// fillHead is a record as the listing answers it.
type fillHead struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Template  fills.Template `json:"template"`
	Documents int            `json:"document_count"`
	Revision  int            `json:"revision"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
}

func viewFill(v fills.Fill) fillHead {
	return fillHead{v.ID, v.Name, v.Template, v.Documents, v.Revision, v.CreatedAt, v.UpdatedAt}
}

func sendFill(w http.ResponseWriter, status int, v fills.Fill) error {
	return send(w, status, struct {
		fillHead
		Content []doctemplates.FillDocument `json:"documents"`
	}{viewFill(v), v.Content})
}

func (m fillRoutes) list(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	all, e := m.Store.Fills(req.Context(), p.Identity)
	if e != nil {
		return e
	}
	out := []fillHead{}
	for _, v := range all {
		out = append(out, viewFill(v))
	}
	return send(w, 200, map[string]any{"fills": out, "limit": fills.MaxFills})
}

// kept is what a caller saves: the record of a template as it is published now. What was typed may be unfinished.
func (m fillRoutes) kept(p r.Principal, space, id string, version int, name string, docs []doctemplates.FillDocument) (fills.Fill, error) {
	v, _, e := m.published(p, space, id)
	if e != nil {
		return fills.Fill{}, e
	}
	if v.Version != version {
		return fills.Fill{}, r.ErrUnpublished
	}
	return fills.Fill{Head: fills.Head{Name: strings.TrimSpace(name), Template: fills.Template{Space: space, ID: id, Version: version, Name: v.Layout.Name}}, Content: docs}, nil
}

// maxFillKey bounds the Idempotency-Key of a new record.
const maxFillKey = 128

// create keeps a new record. With an Idempotency-Key the same request sent again, because its answer was lost, is answered the record it made the
// first time, whatever became of the template since; the key of a record that says something else now is a conflict.
func (m fillRoutes) create(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	key := ""
	if len(req.Header.Values("Idempotency-Key")) != 0 {
		var e error
		if key, e = idem(req); e != nil || key == "" || len(key) > maxFillKey {
			return r.ErrInvalid
		}
	}
	var input struct {
		Space     string                      `json:"space"`
		Template  string                      `json:"template_id"`
		Version   int                         `json:"version"`
		Name      string                      `json:"name"`
		Documents []doctemplates.FillDocument `json:"documents"`
	}
	if e := decode(w, req, &input, bodyDocument); e != nil {
		return e
	}
	made := func(v fills.Fill) error {
		w.Header().Set("Location", fillsPath+"/"+v.ID)
		return sendFill(w, 201, v)
	}
	id := ""
	if key != "" {
		id = fills.RecordID(p.Identity, key)
		have, e := m.Store.Fill(req.Context(), p.Identity, id)
		if e == nil {
			if !fills.Same(have, fills.Fill{Head: fills.Head{Name: strings.TrimSpace(input.Name), Template: fills.Template{Space: input.Space, ID: input.Template, Version: input.Version}}, Content: input.Documents}) {
				return r.ErrConflict
			}
			return made(have)
		}
		if !errors.Is(e, r.ErrNotFound) {
			return e
		}
	}
	v, e := m.kept(p, input.Space, input.Template, input.Version, input.Name, input.Documents)
	if e != nil {
		return e
	}
	v.ID = id
	if v, e = m.Store.CreateFill(req.Context(), p.Identity, v); e != nil {
		return e
	}
	return made(v)
}

func (m fillRoutes) open(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	v, e := m.Store.Fill(req.Context(), p.Identity, req.PathValue("id"))
	if e != nil {
		return e
	}
	// What was filled in is read with the names of the version it was filled in for, which its owner saw published then, whatever became of the
	// template since; published_version is what can be filled in now, 0 for nothing.
	out := struct {
		fillHead
		Content   []doctemplates.FillDocument `json:"documents"`
		Fields    []doctemplates.FillField    `json:"fields"`
		Table     bool                        `json:"table"`
		Published int                         `json:"published_version"`
	}{fillHead: viewFill(v), Content: v.Content, Fields: []doctemplates.FillField{}}
	now, space, e := m.published(p, v.Template.Space, v.Template.ID)
	if e == nil {
		out.Published = now.Version
	} else if !errors.Is(e, r.ErrNotFound) {
		return e
	}
	then, e := m.Templates.Get(space.owner(p.Identity), v.Template.ID, v.Template.Version)
	if e == nil && then.Layout.FilledIn() {
		out.Fields, out.Table = then.Layout.Fields, !then.Layout.Form()
	} else if e != nil && !errors.Is(e, r.ErrNotFound) {
		return e
	}
	return send(w, 200, out)
}

func (m fillRoutes) replace(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		Expected  int                         `json:"expected_revision"`
		Version   int                         `json:"version"`
		Name      string                      `json:"name"`
		Documents []doctemplates.FillDocument `json:"documents"`
	}
	if e := decode(w, req, &input, bodyDocument); e != nil {
		return e
	}
	was, e := m.Store.Fill(req.Context(), p.Identity, req.PathValue("id"))
	if e != nil {
		return e
	}
	v, e := m.kept(p, was.Template.Space, was.Template.ID, input.Version, input.Name, input.Documents)
	if e != nil {
		return e
	}
	if v, e = m.Store.ReplaceFill(req.Context(), p.Identity, was.ID, input.Expected, v); e != nil {
		return e
	}
	return sendFill(w, 200, v)
}

func (m fillRoutes) remove(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if e := bare(req); e != nil {
		return e
	}
	id := req.PathValue("id")
	if e := m.Store.DeleteFill(req.Context(), p.Identity, id); e != nil {
		return e
	}
	return send(w, 200, map[string]any{"id": id, "state": "deleted"})
}

// output makes the file of a record as it was saved, with the version of the template it was saved for, while that is the published one: whoever
// asks for it has seen both. The file is answered and not kept, and the audit says that it was made.
func (m fillRoutes) output(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		Revision int `json:"revision"`
	}
	if e := decode(w, req, &input, bodySmall); e != nil {
		return e
	}
	v, e := m.Store.Fill(req.Context(), p.Identity, req.PathValue("id"))
	if e != nil {
		return e
	}
	if v.Revision != input.Revision {
		return r.ErrConflict
	}
	t, space, e := m.published(p, v.Template.Space, v.Template.ID)
	if errors.Is(e, r.ErrNotFound) || e == nil && t.Version != v.Template.Version {
		return r.ErrUnpublished
	}
	if e != nil {
		return e
	}
	pdf, pages, e := renderFilled(req, p, space, m.Renderer, t.Layout, v.Content, m.Assets, false)
	if e != nil {
		return e
	}
	w.Header().Set("X-Pages", strconv.Itoa(pages))
	return sendPDF(w, "filled-in.pdf", pdf)
}
