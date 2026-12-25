package httpapi

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"idp.local/reporting/adapters/direct"
	r "idp.local/reporting/reporting"
)

// dataSourcesPath is the prefix of every route of the directly read products, as RequiredRole and AuditAction read it.
const dataSourcesPath = "/api/reporting/v1/data-sources"

// bodyDefinition bounds a request that carries a definition of a dataset, more than the largest one that is accepted takes.
const bodyDefinition = 256 << 10

// datasetRefusal is a definition refused for what is wrong with it, all of it at once.
type datasetRefusal struct{ problems []direct.Problem }

func (e *datasetRefusal) Error() string { return "the definition is refused: " + e.problems[0].Code }
func (e *datasetRefusal) Unwrap() error { return r.ErrInvalid }

// SourceStore keeps what people make for the products the platform reads itself.
type SourceStore interface {
	direct.DatasetStore
	direct.FileStore
}

// WithDatasets mounts the datasets made in the platform (S31-B, docs/S31B_SCOPE.md, ADR 0032 decision 6) under
// /api/reporting/v1/data-sources: which of the caller's products the platform reads itself, what each may be asked for, and the definitions
// over it: saved in versions, looked at with a few rows, published by a second person, withdrawn. Every route is a modeler's
// (RequiredRole). A product whose datasets are the operator's file's shows them and takes no other.
//
// A product whose tables are files has them there too (files.go).
func WithDatasets(fallback http.Handler, service *r.Service, authenticate Authenticate, store SourceStore) (http.Handler, error) {
	if fallback == nil || service == nil || authenticate == nil || store == nil {
		return nil, r.ErrInvalid
	}
	mux := http.NewServeMux()
	mux.Handle("/", fallback)
	m := datasetRoutes{service: service, store: store}
	mux.HandleFunc("GET "+dataSourcesPath, authenticated(authenticate, m.sources))
	mux.HandleFunc("GET "+dataSourcesPath+"/{integration}/relations", authenticated(authenticate, m.relations))
	mux.HandleFunc("GET "+dataSourcesPath+"/{integration}/columns", authenticated(authenticate, m.columns))
	mux.HandleFunc("POST "+dataSourcesPath+"/{integration}/checks", authenticated(authenticate, m.check))
	mux.HandleFunc("POST "+dataSourcesPath+"/{integration}/previews", authenticated(authenticate, m.preview))
	mux.HandleFunc("GET "+dataSourcesPath+"/{integration}/datasets", authenticated(authenticate, m.list))
	mux.HandleFunc("POST "+dataSourcesPath+"/{integration}/datasets", authenticated(authenticate, m.save))
	mux.HandleFunc("GET "+dataSourcesPath+"/{integration}/datasets/{id}", authenticated(authenticate, m.open))
	mux.HandleFunc("DELETE "+dataSourcesPath+"/{integration}/datasets/{id}", authenticated(authenticate, m.remove))
	mux.HandleFunc("GET "+dataSourcesPath+"/{integration}/datasets/{id}/release", authenticated(authenticate, m.history))
	mux.HandleFunc("POST "+dataSourcesPath+"/{integration}/datasets/{id}/release", authenticated(authenticate, m.release))
	m.mountFiles(mux, authenticate)
	return secured(mux), nil
}

type datasetRoutes struct {
	service *r.Service
	store   SourceStore
}

// product is one of the caller's products that the platform reads itself: 403 for one that is not the caller's, 404 for one that a source
// product answers for.
type product struct {
	source  *direct.Source
	context r.SourceContext
	space   r.Owner
}

func (m datasetRoutes) product(p r.Principal, integration string) (product, error) {
	adapter, sc, e := m.service.Source(p, integration)
	if e != nil {
		return product{}, e
	}
	s, ok := adapter.(*direct.Source)
	if !ok {
		return product{}, r.ErrNotFound
	}
	return product{source: s, context: sc, space: r.Owner{Identity: r.TeamOf(p.Identity), Integration: integration}}, nil
}

// kept is product for a change: ErrUnsupported when the product's datasets are its file's.
func (m datasetRoutes) kept(p r.Principal, integration string) (product, error) {
	v, e := m.product(p, integration)
	if e == nil && v.source.OwnDatasets() {
		return product{}, r.ErrUnsupported
	}
	return v, e
}

// The two places a product's datasets are kept.
const (
	datasetsInPlatform = "platform"
	datasetsInFile     = "file"
)

func placeOf(s *direct.Source) string {
	if s.OwnDatasets() {
		return datasetsInFile
	}
	return datasetsInPlatform
}

func (m datasetRoutes) sources(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	type item struct {
		Integration string `json:"integration_id"`
		Datasets    string `json:"datasets"`
		// Files: its relations are files people keep in the platform. Keeper: the caller may see and change their rows.
		Files  bool `json:"files,omitempty"`
		Keeper bool `json:"keeper,omitempty"`
	}
	out := []item{}
	for _, integration := range p.Integrations {
		if v, e := m.product(p, integration); e == nil {
			out = append(out, item{integration, placeOf(v.source), v.source.Files(), v.source.Files() && v.source.Keeper(req.Context(), v.context) == nil})
		}
	}
	return send(w, 200, map[string]any{"data_sources": out})
}

func (m datasetRoutes) relations(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	v, e := m.product(p, req.PathValue("integration"))
	if e != nil {
		return e
	}
	list, e := v.source.Relations(req.Context())
	if e != nil {
		return direct.Public(req.Context(), e)
	}
	return send(w, 200, map[string]any{"relations": list})
}

// columns answers what a relation holds: query, or schema and name, each once.
func (m datasetRoutes) columns(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	q := req.URL.Query()
	rel := direct.Relation{Schema: q.Get("schema"), Name: q.Get("name"), Query: q.Get("query")}
	named := len(q) == 2 && len(q["schema"]) == 1 && len(q["name"]) == 1 && rel.Schema != "" && rel.Name != ""
	queried := len(q) == 1 && len(q["query"]) == 1 && rel.Query != ""
	if !named && !queried {
		return r.ErrInvalid
	}
	v, e := m.product(p, req.PathValue("integration"))
	if e != nil {
		return e
	}
	list, e := v.source.Describe(req.Context(), rel)
	if errors.Is(e, direct.ErrRelation) {
		return r.ErrNotFound
	}
	if e != nil {
		return direct.Public(req.Context(), e)
	}
	return send(w, 200, map[string]any{"columns": list})
}

// check answers everything that is wrong with a definition: of itself, or else between it and the source as it is now.
func (m datasetRoutes) check(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		Definition direct.Definition `json:"definition"`
	}
	if e := decode(w, req, &input, bodyDefinition); e != nil {
		return e
	}
	v, e := m.product(p, req.PathValue("integration"))
	if e != nil {
		return e
	}
	problems := input.Definition.Check()
	if len(problems) == 0 {
		if problems, e = v.source.Fit(req.Context(), input.Definition); e != nil {
			return direct.Public(req.Context(), e)
		}
	}
	return send(w, 200, map[string]any{"problems": append([]direct.Problem{}, problems...)})
}

// preview shows the first rows a definition gives to a person who works on it, with the companies the bindings let that person read and no
// others. Nothing of it is kept.
func (m datasetRoutes) preview(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		Definition direct.Definition `json:"definition"`
		Companies  []string          `json:"companies"`
		AsOf       string            `json:"as_of"`
	}
	if e := decode(w, req, &input, bodyDefinition); e != nil {
		return e
	}
	v, e := m.product(p, req.PathValue("integration"))
	if e != nil {
		return e
	}
	if problems := input.Definition.Check(); len(problems) > 0 {
		return &datasetRefusal{problems}
	}
	out, e := v.source.Preview(req.Context(), v.context, input.Definition, input.Companies, input.AsOf)
	if e != nil {
		return e
	}
	return send(w, 200, out)
}

// datasetItem is one dataset of a listing.
type datasetItem struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Latest      int       `json:"latest_version"`
	Published   []int     `json:"published_versions"`
	Revision    int       `json:"revision"`
	SavedAt     time.Time `json:"saved_at"`
}

// fileDatasetItem is one version of a dataset of the operator's file: published by standing there.
type fileDatasetItem struct {
	Version    string            `json:"version"`
	Definition direct.Definition `json:"definition"`
}

func (m datasetRoutes) list(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	v, e := m.product(p, req.PathValue("integration"))
	if e != nil {
		return e
	}
	items, files := []datasetItem{}, []fileDatasetItem{}
	if v.source.OwnDatasets() {
		for _, d := range v.source.FileDatasets() {
			files = append(files, fileDatasetItem{d.Version, d.Definition})
		}
	} else {
		all, e := m.store.Datasets(req.Context(), v.space)
		if e != nil {
			return e
		}
		for _, d := range all {
			items = append(items, datasetItem{ID: d.ID, Name: d.Name, Description: d.Description, Latest: d.Latest, Published: d.Published, Revision: d.Revision, SavedAt: d.SavedAt})
		}
	}
	return send(w, 200, map[string]any{"kept_in": placeOf(v.source), "datasets": items, "file_datasets": files})
}

// datasetView is one version as the routes answer it. SavedByMe says that the caller cannot be the one who publishes it.
type datasetView struct {
	Version    int               `json:"version"`
	Definition direct.Definition `json:"definition"`
	SavedAt    time.Time         `json:"saved_at"`
	SavedByMe  bool              `json:"saved_by_me"`
}

func viewDataset(p r.Principal, d direct.DatasetEntry) datasetView {
	return datasetView{Version: d.Version, Definition: d.Definition, SavedAt: d.SavedAt, SavedByMe: d.SavedBy == r.ActorDigest(p.Identity)}
}

func (m datasetRoutes) open(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	version := 0
	if q := req.URL.Query(); len(q) > 0 {
		n, e := strconv.Atoi(q.Get("version"))
		if len(q) != 1 || len(q["version"]) != 1 || e != nil || n < 1 {
			return r.ErrInvalid
		}
		version = n
	}
	v, e := m.kept(p, req.PathValue("integration"))
	if e != nil {
		return e
	}
	d, e := m.store.Dataset(req.Context(), v.space, req.PathValue("id"), version)
	if e != nil {
		return e
	}
	return send(w, 200, viewDataset(p, d))
}

// save adds a version of the dataset the definition names: the first with expected_version 0, else the one after it. It is held to its own
// rules and not to the source, so that work can be kept while the source is away or the view is still being made; the publication is.
func (m datasetRoutes) save(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		Expected   int               `json:"expected_version"`
		Definition direct.Definition `json:"definition"`
	}
	if e := decode(w, req, &input, bodyDefinition); e != nil {
		return e
	}
	v, e := m.kept(p, req.PathValue("integration"))
	if e != nil {
		return e
	}
	if problems := input.Definition.Check(); len(problems) > 0 {
		return &datasetRefusal{problems}
	}
	d, e := m.store.SaveDataset(req.Context(), v.space, r.ActorDigest(p.Identity), input.Expected, input.Definition)
	if e != nil {
		return e
	}
	return send(w, 201, viewDataset(p, d))
}

func (m datasetRoutes) history(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	v, e := m.kept(p, req.PathValue("integration"))
	if e != nil {
		return e
	}
	state, e := m.store.DatasetRelease(req.Context(), v.space, req.PathValue("id"))
	if e != nil {
		return e
	}
	return send(w, 200, state)
}

// release publishes a version, which must fit the source as it is now, or withdraws one, which asks the source nothing.
func (m datasetRoutes) release(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		Action   string `json:"action"`
		Version  int    `json:"version"`
		Expected int    `json:"expected_revision"`
	}
	if e := decode(w, req, &input, bodySmall); e != nil {
		return e
	}
	if input.Version < 1 || !slices.Contains([]string{direct.Publish, direct.Withdraw}, input.Action) {
		return r.ErrInvalid
	}
	v, e := m.kept(p, req.PathValue("integration"))
	if e != nil {
		return e
	}
	id := req.PathValue("id")
	if input.Action == direct.Publish {
		d, e := m.store.Dataset(req.Context(), v.space, id, input.Version)
		if e != nil {
			return e
		}
		problems := d.Definition.Check()
		if len(problems) == 0 {
			if problems, e = v.source.Fit(req.Context(), d.Definition); e != nil {
				return direct.Public(req.Context(), e)
			}
		}
		if len(problems) > 0 {
			return &datasetRefusal{problems}
		}
	}
	state, e := m.store.ReleaseDataset(req.Context(), v.space, r.ActorDigest(p.Identity), id, input.Action, input.Version, input.Expected)
	if e != nil {
		return e
	}
	return send(w, 200, state)
}

func (m datasetRoutes) remove(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if e := bare(req); e != nil {
		return e
	}
	v, e := m.kept(p, req.PathValue("integration"))
	if e != nil {
		return e
	}
	id := req.PathValue("id")
	if e = m.store.DeleteDataset(req.Context(), v.space, id); e != nil {
		return e
	}
	return send(w, 200, map[string]any{"id": id, "state": "deleted"})
}
