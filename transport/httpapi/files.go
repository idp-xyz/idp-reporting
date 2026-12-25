package httpapi

import (
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"idp.local/reporting/adapters/direct"
	"idp.local/reporting/adapters/direct/files"
	r "idp.local/reporting/reporting"
)

// The files people keep in the platform (S31-F, docs/S31F_SCOPE.md, ADR 0012), beside the datasets of their product. A modeler sees which files there
// are and what columns they have, as of any relation; the rows, and every change, are for a modeler who may read everything of the product
// (direct.Source.Keeper). A version is saved from a text, looked at beside the one in force, and put in force by another person.

// bodyFile bounds a request that carries a table: the most the platform's own reading of a body takes.
const bodyFile = r.MaxResultBytes

// How many rows of a version the answers show at once.
const (
	fileSampleRows = 20
	filePageRows   = 100
)

// refusal is an error whose answer says more than its code: names, places and codes, never a value.
type refusal struct {
	error
	detail map[string]any
}

func (e *refusal) Unwrap() error { return e.error }

func (m datasetRoutes) mountFiles(mux *http.ServeMux, authenticate Authenticate) {
	mux.HandleFunc("GET "+dataSourcesPath+"/{integration}/files", authenticated(authenticate, m.files))
	mux.HandleFunc("POST "+dataSourcesPath+"/{integration}/files", authenticated(authenticate, m.saveFile))
	mux.HandleFunc("POST "+dataSourcesPath+"/{integration}/file-checks", authenticated(authenticate, m.checkFile))
	mux.HandleFunc("GET "+dataSourcesPath+"/{integration}/files/{id}", authenticated(authenticate, m.openFile))
	mux.HandleFunc("DELETE "+dataSourcesPath+"/{integration}/files/{id}", authenticated(authenticate, m.removeFile))
	mux.HandleFunc("GET "+dataSourcesPath+"/{integration}/files/{id}/rows", authenticated(authenticate, m.fileRows))
	mux.HandleFunc("GET "+dataSourcesPath+"/{integration}/files/{id}/versions", authenticated(authenticate, m.fileVersions))
	mux.HandleFunc("DELETE "+dataSourcesPath+"/{integration}/files/{id}/versions/{version}", authenticated(authenticate, m.emptyFileVersion))
	mux.HandleFunc("GET "+dataSourcesPath+"/{integration}/files/{id}/release", authenticated(authenticate, m.fileHistory))
	mux.HandleFunc("POST "+dataSourcesPath+"/{integration}/files/{id}/release", authenticated(authenticate, m.releaseFile))
}

// shelf is one of the caller's products whose tables are files: 404 for any other.
func (m datasetRoutes) shelf(p r.Principal, integration string) (product, error) {
	v, e := m.product(p, integration)
	if e == nil && !v.source.Files() {
		return product{}, r.ErrNotFound
	}
	return v, e
}

// keeping is shelf for a caller who may see and change the rows.
func (m datasetRoutes) keeping(req *http.Request, p r.Principal) (product, error) {
	v, e := m.shelf(p, req.PathValue("integration"))
	if e == nil {
		e = v.source.Keeper(req.Context(), v.context)
	}
	return v, e
}

type fileItem struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Latest   int       `json:"latest_version"`
	Current  int       `json:"current_version"`
	Revision int       `json:"revision"`
	Rows     int       `json:"rows"`
	SavedAt  time.Time `json:"saved_at"`
}

func (m datasetRoutes) files(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	v, e := m.shelf(p, req.PathValue("integration"))
	if e != nil {
		return e
	}
	list, e := m.store.Files(req.Context(), v.space)
	if e != nil {
		return e
	}
	out := []fileItem{}
	for _, f := range list {
		out = append(out, fileItem{f.ID, f.Name, f.Latest, f.Current, f.Revision, f.Rows, f.SavedAt})
	}
	return send(w, 200, map[string]any{"files": out})
}

// reading makes the text of a request a table. Without a word of the person's a column keeps the type it had in the file's latest version.
func (m datasetRoutes) reading(req *http.Request, v product, id, text string, types map[string]string) (files.Reading, error) {
	choice := files.Choice{Types: map[string]direct.Family{}}
	for name, t := range types {
		if !slices.Contains(files.Types, direct.Family(t)) {
			return files.Reading{}, r.ErrInvalid
		}
		choice.Types[name] = direct.Family(t)
	}
	if id != "" {
		before, e := m.store.File(req.Context(), v.space, id, 0)
		if e != nil && !errors.Is(e, r.ErrNotFound) {
			return files.Reading{}, e
		}
		choice.Like = before.Content.Columns
	}
	return files.Read(text, choice), nil
}

// beside is what a content is looked at by: itself, the version in force and what changes, and which published datasets it would stop.
func (m datasetRoutes) beside(req *http.Request, v product, id string, version int, c direct.FileContent) (map[string]any, error) {
	out := map[string]any{"look": files.LookAt(c)}
	if id == "" {
		return out, nil
	}
	now, e := m.store.CurrentFile(req.Context(), v.space, id)
	switch {
	case errors.Is(e, r.ErrNotFound):
	case e != nil:
		return nil, e
	case now.Version != version:
		out["current"] = map[string]any{"version": now.Version, "look": files.LookAt(now.Content)}
		if change, ok := files.Compare(now.Content, c); ok {
			out["change"] = change
		}
	}
	problems, e := m.unfit(req, v, id, c)
	if e != nil {
		return nil, e
	}
	out["dataset_problems"] = append([]direct.FileProblem{}, problems...)
	return out, nil
}

// unfit is what stops the published datasets over a file if it held the content.
func (m datasetRoutes) unfit(req *http.Request, v product, id string, c direct.FileContent) ([]direct.FileProblem, error) {
	list, e := v.source.UsedBy(req.Context(), v.context, id)
	if e != nil {
		return nil, e
	}
	return direct.FitContent(list, c), nil
}

// checkFile answers what a text holds, or everything that is wrong with it. Nothing of it is kept.
func (m datasetRoutes) checkFile(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		File  string            `json:"file_id"`
		Text  string            `json:"text"`
		Types map[string]string `json:"types"`
	}
	if e := decode(w, req, &input, bodyFile); e != nil {
		return e
	}
	v, e := m.keeping(req, p)
	if e != nil {
		return e
	}
	got, e := m.reading(req, v, input.File, input.Text, input.Types)
	if e != nil {
		return e
	}
	out := map[string]any{}
	if got.Count == 0 {
		if out, e = m.beside(req, v, input.File, 0, got.Content); e != nil {
			return e
		}
	}
	out["columns"] = append([]direct.SourceColumn{}, got.Content.Columns...)
	out["sample"] = append([][]*string{}, got.Content.Rows[:min(len(got.Content.Rows), fileSampleRows)]...)
	out["problems"], out["problem_count"] = append([]files.Problem{}, got.Problems...), got.Count
	out["notes"] = append([]files.Note{}, got.Notes...)
	return send(w, 200, out)
}

// fileView is one version without its rows. SavedByMe says that the caller cannot be the one who confirms it.
type fileView struct {
	Version   int       `json:"version"`
	Name      string    `json:"name"`
	Rows      int       `json:"rows"`
	SavedAt   time.Time `json:"saved_at"`
	SavedByMe bool      `json:"saved_by_me"`
	Emptied   bool      `json:"emptied"`
}

func viewFile(p r.Principal, v direct.FileEntry) fileView {
	return fileView{v.Version, v.Name, v.Rows, v.SavedAt, v.SavedBy == r.ActorDigest(p.Identity), v.Emptied}
}

// saveFile adds a version: the first of a new file with expected_version 0, else the one after it. Nobody reads it until it is confirmed.
func (m datasetRoutes) saveFile(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		ID       string            `json:"id"`
		Name     string            `json:"name"`
		Expected int               `json:"expected_version"`
		Text     string            `json:"text"`
		Types    map[string]string `json:"types"`
	}
	if e := decode(w, req, &input, bodyFile); e != nil {
		return e
	}
	v, e := m.keeping(req, p)
	if e != nil {
		return e
	}
	before := input.ID
	if input.Expected == 0 {
		before = ""
	}
	got, e := m.reading(req, v, before, input.Text, input.Types)
	if e != nil {
		return e
	}
	if got.Count > 0 {
		return &refusal{r.ErrInvalid, map[string]any{"file_problems": got.Problems, "problem_count": got.Count}}
	}
	saved, e := m.store.SaveFile(req.Context(), v.space, r.ActorDigest(p.Identity), input.ID, input.Name, input.Expected, got.Content)
	if e != nil {
		return e
	}
	return send(w, 201, viewFile(p, saved))
}

// numbered reads the queries of a route that takes whole numbers from 1, each at most once.
func numbered(req *http.Request, names ...string) (map[string]int, error) {
	out := map[string]int{}
	for name, values := range req.URL.Query() {
		n, e := strconv.Atoi(values[0])
		if !slices.Contains(names, name) || len(values) != 1 || e != nil || n < 1 || strconv.Itoa(n) != values[0] {
			return nil, r.ErrInvalid
		}
		out[name] = n
	}
	return out, nil
}

// openFile answers a version, the latest without a query, beside the one in force.
func (m datasetRoutes) openFile(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	q, e := numbered(req, "version")
	if e != nil {
		return e
	}
	v, e := m.keeping(req, p)
	if e != nil {
		return e
	}
	f, e := m.store.File(req.Context(), v.space, req.PathValue("id"), q["version"])
	if e != nil {
		return e
	}
	out := map[string]any{}
	if !f.Emptied {
		if out, e = m.beside(req, v, req.PathValue("id"), f.Version, f.Content); e != nil {
			return e
		}
	}
	out["file"] = viewFile(p, f)
	out["columns"] = append([]direct.SourceColumn{}, f.Content.Columns...)
	return send(w, 200, out)
}

// fileRows answers a page of a version's rows, in the order they were given.
func (m datasetRoutes) fileRows(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	q, e := numbered(req, "version", "from")
	if e != nil {
		return e
	}
	v, e := m.keeping(req, p)
	if e != nil {
		return e
	}
	f, e := m.store.File(req.Context(), v.space, req.PathValue("id"), q["version"])
	if e != nil {
		return e
	}
	if f.Emptied {
		return r.ErrNotFound
	}
	from := max(q["from"], 1)
	if from > len(f.Content.Rows) {
		return r.ErrInvalid
	}
	return send(w, 200, map[string]any{"version": f.Version, "from": from, "total": len(f.Content.Rows), "columns": f.Content.Columns,
		"rows": f.Content.Rows[from-1 : min(from-1+filePageRows, len(f.Content.Rows))]})
}

func (m datasetRoutes) fileVersions(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	v, e := m.keeping(req, p)
	if e != nil {
		return e
	}
	list, e := m.store.FileVersions(req.Context(), v.space, req.PathValue("id"))
	if e != nil {
		return e
	}
	out := []fileView{}
	for _, f := range list {
		out = append(out, viewFile(p, f))
	}
	return send(w, 200, map[string]any{"versions": out})
}

func (m datasetRoutes) fileHistory(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	v, e := m.keeping(req, p)
	if e != nil {
		return e
	}
	state, e := m.store.FileRelease(req.Context(), v.space, req.PathValue("id"))
	if e != nil {
		return e
	}
	return send(w, 200, state)
}

// releaseFile puts a version in force, which every published dataset over the file must be able to read, or takes the file out of force.
func (m datasetRoutes) releaseFile(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		Action   string `json:"action"`
		Version  int    `json:"version"`
		Expected int    `json:"expected_revision"`
	}
	if e := decode(w, req, &input, bodySmall); e != nil {
		return e
	}
	if input.Version < 1 || !slices.Contains([]string{direct.Confirm, direct.Suspend}, input.Action) {
		return r.ErrInvalid
	}
	v, e := m.keeping(req, p)
	if e != nil {
		return e
	}
	id := req.PathValue("id")
	if input.Action == direct.Confirm {
		f, e := m.store.File(req.Context(), v.space, id, input.Version)
		if e != nil {
			return e
		}
		if !f.Emptied {
			problems, e := m.unfit(req, v, id, f.Content)
			if e != nil {
				return e
			}
			if len(problems) > 0 {
				return &refusal{r.ErrInvalid, map[string]any{"dataset_problems": problems}}
			}
		}
	}
	state, e := m.store.ReleaseFile(req.Context(), v.space, r.ActorDigest(p.Identity), id, input.Action, input.Version, input.Expected)
	if e != nil {
		return e
	}
	return send(w, 200, state)
}

func bare(req *http.Request) error {
	b, e := io.ReadAll(io.LimitReader(req.Body, 1))
	if e != nil || len(b) != 0 || len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	return nil
}

// emptyFileVersion removes the rows of a version for good: of one that should never have been given.
func (m datasetRoutes) emptyFileVersion(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if e := bare(req); e != nil {
		return e
	}
	version, e := strconv.Atoi(req.PathValue("version"))
	if e != nil || strconv.Itoa(version) != req.PathValue("version") {
		return r.ErrInvalid
	}
	v, e := m.keeping(req, p)
	if e != nil {
		return e
	}
	id := req.PathValue("id")
	if e = m.store.EmptyFileVersion(req.Context(), v.space, id, version); e != nil {
		return e
	}
	return send(w, 200, map[string]any{"id": id, "version": version, "state": "emptied"})
}

// removeFile deletes a file that is not in force and that no published dataset reads, with the rows of all its versions.
func (m datasetRoutes) removeFile(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if e := bare(req); e != nil {
		return e
	}
	v, e := m.keeping(req, p)
	if e != nil {
		return e
	}
	id := req.PathValue("id")
	used, e := v.source.UsedBy(req.Context(), v.context, id)
	if e != nil {
		return e
	}
	if len(used) > 0 {
		names := []r.Ref{}
		for _, d := range used {
			names = append(names, d.Ref())
		}
		return &refusal{r.ErrConflict, map[string]any{"used_by": names}}
	}
	if e = m.store.DeleteFile(req.Context(), v.space, id); e != nil {
		return e
	}
	return send(w, 200, map[string]any{"id": id, "state": "deleted"})
}
