package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"idp.local/reporting/doctemplates"
	"idp.local/reporting/layouts"
	"idp.local/reporting/privatedocs"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/reports"
)

// bodyReport is the bound of a report's body: the report's own, twice over, for the envelope and for a sender that indents.
const bodyReport = 2 * reports.MaxBytes

// The listing of the reports asks every product at once, at most catalogsAtOnce of them at a time, and waits for each this long: one product
// that does not answer is named and takes neither the page nor the others with it.
const (
	catalogWait    = 5 * time.Second
	catalogsAtOnce = 8
)

// WithReports mounts the reports of S28-A (docs/S28A_SCOPE.md, ADR 0031) under /api/reporting/v1/reports, one's own space, and
// /api/reporting/v1/team/reports, the tenant's shared one. A report is a document that says what to ask and how it is shown; the routes
// here list, open, save, publish, withdraw and delete it, run it and export the run (S28-B). It is no right to the data: a report is shown to whoever could run it now, which is
// whoever is bound to its product and whose catalogue holds its dataset version (decision 4). What is not published of the shared space is
// its designers' and publishers' alone.
//
// templates are the document templates a report may pin; nil where the deployment has none.
func WithReports(fallback http.Handler, service *r.Service, authenticate Authenticate, store reports.Store, templates *doctemplates.Store) (http.Handler, error) {
	if fallback == nil || service == nil || authenticate == nil || store == nil {
		return nil, r.ErrInvalid
	}
	mux := http.NewServeMux()
	mux.Handle("/", fallback)
	mountReports(mux, "/api/reporting/v1/reports", authenticate, reportRoutes{space: ownSpace, service: service, store: store, templates: templates})
	mountReports(mux, "/api/reporting/v1/team/reports", authenticate, reportRoutes{space: teamSpace, service: service, store: store, templates: templates})
	return secured(mux), nil
}

// reportRoutes is one space's reports.
type reportRoutes struct {
	space     docSpace
	service   *r.Service
	store     reports.Store
	templates *doctemplates.Store
}

// drafts says whether the caller works on the space's reports: always on one's own, on the shared ones as a designer or a publisher.
func (m reportRoutes) drafts(p r.Principal) bool {
	return !m.space.team || p.Has(r.RoleDesigner) || p.Has(r.RolePublisher)
}

func datasetAbsent() error {
	return reports.Refuse(r.ErrDenied, reports.ReasonDatasetAbsent, "binding")
}

// reportView is a version as the routes answer it. available says whether the caller's catalogue holds its dataset version, which a run
// needs; defaults are the parameters' defaults as a run now would take them, relative dates resolved, for a report that is available.
type reportView struct {
	ID        string             `json:"id"`
	Version   int                `json:"version"`
	Config    reports.Document   `json:"config"`
	SavedAt   time.Time          `json:"saved_at"`
	SavedByMe *bool              `json:"saved_by_me,omitempty"`
	Available bool               `json:"available"`
	Defaults  []reports.Argument `json:"defaults,omitempty"`
}

// view answers a version that the caller may see: published to a reader, whose catalogue must hold the dataset version, and with draft to
// someone who works on it, who sees it also when only another version of the dataset is left, so as to move the report to it.
func (m reportRoutes) view(req *http.Request, p r.Principal, entry reports.Entry, draft bool) (reportView, error) {
	catalog, e := catalogOf(req, m.service, p, entry.Report.Binding.Integration)
	if e != nil {
		return reportView{}, e
	}
	set, exact, known := reports.Held(catalog, entry.Report.Binding.Dataset)
	if !exact && !(draft && known) {
		return reportView{}, datasetAbsent()
	}
	v := reportView{ID: entry.ID, Version: entry.Version, Config: entry.Report, SavedAt: entry.SavedAt, Available: exact}
	if m.space.team && draft {
		mine := entry.SavedBy == m.space.actor(p)
		v.SavedByMe = &mine
	}
	if exact {
		// A report that no longer fits a dataset of the same version is still shown: its run says what is wrong with it.
		if defaults, e := reports.Defaults(entry.Report, set, time.Now()); e == nil {
			v.Defaults = defaults
		}
	}
	return v, nil
}

// accept holds a version to be saved or published to what the platform takes now: its shape, the dataset the caller's catalogue describes,
// the formats this deployment makes and the templates it pins.
func (m reportRoutes) accept(req *http.Request, p r.Principal, d reports.Document, approving bool) error {
	if e := reports.Validate(d); e != nil {
		return e
	}
	catalog, e := catalogOf(req, m.service, p, d.Binding.Integration)
	if e != nil {
		return e
	}
	set, exact, _ := reports.Held(catalog, d.Binding.Dataset)
	if !exact {
		return datasetAbsent()
	}
	if e = reports.Check(d, set); e != nil {
		return e
	}
	formats := m.service.Formats()
	for _, f := range d.Formats {
		if !slices.Contains(formats, f) {
			return reports.Refuse(r.ErrUnsupported, reports.ReasonFormat, "export_formats")
		}
	}
	for i, presentation := range d.Presentations {
		pin := presentation.Template
		if pin == nil {
			continue
		}
		at := fmt.Sprintf("presentations.%d", i)
		absent := reports.Refuse(r.ErrInvalid, reports.ReasonTemplate, at)
		if m.templates == nil {
			return absent
		}
		entry, e := m.templates.Get(m.space.owner(p.Identity), pin.ID, pin.Version)
		if errors.Is(e, r.ErrNotFound) {
			return absent
		}
		if e != nil {
			return e
		}
		if b := entry.Layout.Binding; b.Integration != d.Binding.Integration || b.Dataset != d.Binding.Dataset {
			return absent
		}
		if presentation.Print && doctemplates.Printable(entry.Layout) != nil {
			return reports.Refuse(r.ErrUnsupported, reports.ReasonNotPrinted, at)
		}
		// The approval covers what the version pins (ADR 0031 decision 4): whoever saved the template version is not its second person.
		if approving && m.space.team && (entry.SavedBy == "" || entry.SavedBy == m.space.actor(p)) {
			return reports.Refuse(privatedocs.ErrApprovalRequired, reports.ReasonTemplate, at)
		}
	}
	return nil
}

// bound says whether the caller holds the product of a report, from the binding alone: a withdrawal and a deletion must not wait for a
// product that does not answer.
func (m reportRoutes) bound(p r.Principal, entry reports.Entry) error {
	_, e := m.service.DataClass(p, entry.Report.Binding.Integration)
	return e
}

// catalogs asks the products of a listing for their catalogues, each once and all at the same time.
func (m reportRoutes) catalogs(ctx context.Context, p r.Principal, all []reports.Summary) map[string]catalogAnswer {
	out, integrations := map[string]catalogAnswer{}, []string{}
	for _, s := range all {
		if _, seen := out[s.Binding.Integration]; !seen {
			out[s.Binding.Integration] = catalogAnswer{err: r.ErrUnavailable}
			integrations = append(integrations, s.Binding.Integration)
		}
	}
	var mu sync.Mutex
	var asked sync.WaitGroup
	slots := make(chan struct{}, catalogsAtOnce)
	for _, integration := range integrations {
		asked.Add(1)
		go func() {
			defer asked.Done()
			// A defect of one adapter is one product that did not answer, as a panic in a request is one request's.
			defer func() { _ = recover() }()
			slots <- struct{}{}
			defer func() { <-slots }()
			ctx, cancel := context.WithTimeout(ctx, catalogWait)
			defer cancel()
			datasets, e := m.service.Catalog(ctx, p, integration)
			mu.Lock()
			defer mu.Unlock()
			out[integration] = catalogAnswer{datasets, e}
		}()
	}
	asked.Wait()
	return out
}

// reportItem is one report of a listing.
type reportItem struct {
	ID               string          `json:"id"`
	Version          int             `json:"version"`
	LatestVersion    int             `json:"latest_version"`
	PublishedVersion int             `json:"published_version"`
	Name             string          `json:"name"`
	Description      string          `json:"description"`
	Folder           string          `json:"folder"`
	Binding          layouts.Binding `json:"binding"`
	SavedAt          time.Time       `json:"saved_at"`
	Available        bool            `json:"available"`
}

func (m reportRoutes) list(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	// What is offered to readers, or with view=all what is worked on: the latest version of every report. One's own space answers all of
	// it unless it is asked for what is published.
	view := "published"
	if !m.space.team {
		view = "all"
	}
	if q := req.URL.Query(); len(q) > 0 {
		if len(q) != 1 || len(q["view"]) != 1 || q.Get("view") != "all" && q.Get("view") != "published" {
			return r.ErrInvalid
		}
		view = q.Get("view")
	}
	draft := view == "all"
	if draft && !m.drafts(p) {
		return refuseRole(req, p)
	}
	all, e := m.store.Reports(req.Context(), m.space.owner(p.Identity), !draft)
	if e != nil {
		return e
	}
	catalogs := m.catalogs(req.Context(), p, all)
	if e = req.Context().Err(); e != nil {
		return e
	}
	items, silent := []reportItem{}, []string{}
	for _, s := range all {
		answer := catalogs[s.Binding.Integration]
		if errors.Is(answer.err, r.ErrDenied) {
			continue // not the caller's product: nothing is said of it
		}
		if answer.err != nil {
			if !slices.Contains(silent, s.Binding.Integration) {
				silent = append(silent, s.Binding.Integration)
			}
			continue
		}
		_, exact, _ := reports.Held(answer.datasets, s.Binding.Dataset)
		if !exact && !draft {
			continue
		}
		items = append(items, reportItem{ID: s.ID, Version: s.Version, LatestVersion: s.Latest, PublishedVersion: s.PublishedVersion, Name: s.Name, Description: s.Description, Folder: s.Folder, Binding: s.Binding, SavedAt: s.SavedAt, Available: exact})
	}
	slices.Sort(silent)
	return send(w, 200, map[string]any{"reports": items, "unavailable": silent})
}

func (m reportRoutes) open(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if !m.drafts(p) {
		return refuseRole(req, p)
	}
	version := 0
	if q := req.URL.Query(); len(q) > 0 {
		n, e := strconv.Atoi(q.Get("version"))
		if len(q) != 1 || len(q["version"]) != 1 || e != nil || n < 1 {
			return r.ErrInvalid
		}
		version = n
	}
	entry, e := m.store.Report(req.Context(), m.space.owner(p.Identity), req.PathValue("id"), version)
	if e != nil {
		return e
	}
	v, e := m.view(req, p, entry, true)
	if e != nil {
		return e
	}
	return send(w, 200, v)
}

func (m reportRoutes) published(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	entry, e := m.store.PublishedReport(req.Context(), m.space.owner(p.Identity), req.PathValue("id"))
	if e != nil {
		return e
	}
	v, e := m.view(req, p, entry, false)
	if e != nil {
		return e
	}
	return send(w, 200, v)
}

func (m reportRoutes) save(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		ID       string           `json:"id"`
		Expected int              `json:"expected_version"`
		Config   reports.Document `json:"config"`
	}
	if e := decode(w, req, &input, bodyReport); e != nil {
		return e
	}
	if e := m.accept(req, p, input.Config, false); e != nil {
		return e
	}
	entry, e := m.store.SaveReport(req.Context(), m.space.owner(p.Identity), m.space.actor(p), input.ID, input.Expected, input.Config)
	if e != nil {
		return e
	}
	v, e := m.view(req, p, entry, true)
	if e != nil {
		return e
	}
	recordObject(w, v.ID)
	return send(w, 201, v)
}

// history is the publications and withdrawals of a report, for those who work on it.
func (m reportRoutes) history(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if !m.drafts(p) {
		return refuseRole(req, p)
	}
	owner, id := m.space.owner(p.Identity), req.PathValue("id")
	entry, e := m.store.Report(req.Context(), owner, id, 0)
	if e != nil {
		return e
	}
	if e = m.bound(p, entry); e != nil {
		return e
	}
	state, e := m.store.ReportRelease(req.Context(), owner, id)
	if e != nil {
		return e
	}
	return send(w, 200, state)
}

func (m reportRoutes) release(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		Action   string `json:"action"`
		Version  int    `json:"version"`
		Expected int    `json:"expected_revision"`
	}
	if e := decode(w, req, &input, bodySmall); e != nil {
		return e
	}
	owner, id := m.space.owner(p.Identity), req.PathValue("id")
	target := 0
	if input.Action == reports.Publish {
		if target = input.Version; target < 1 {
			return r.ErrInvalid
		}
	}
	entry, e := m.store.Report(req.Context(), owner, id, target)
	if e != nil {
		return e
	}
	if input.Action == reports.Publish {
		e = m.accept(req, p, entry.Report, true)
	} else {
		e = m.bound(p, entry)
	}
	if e != nil {
		return e
	}
	state, e := m.store.ReleaseReport(req.Context(), owner, m.space.actor(p), id, input.Action, input.Version, input.Expected)
	if e != nil {
		return e
	}
	return send(w, 200, state)
}

func (m reportRoutes) remove(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	b, e := io.ReadAll(io.LimitReader(req.Body, 1))
	if e != nil || len(b) != 0 || len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	owner, id := m.space.owner(p.Identity), req.PathValue("id")
	entry, e := m.store.Report(req.Context(), owner, id, 0)
	if e != nil {
		return e
	}
	if e = m.bound(p, entry); e != nil {
		return e
	}
	if e = m.store.DeleteReport(req.Context(), owner, id); e != nil {
		return e
	}
	return send(w, 200, map[string]any{"id": id, "state": "deleted"})
}

// run admits the caller's own frozen snapshot of the report (S28-B, ADR 0031 decision 3): the parameters are resolved into the query a
// request of the caller's own would be, and the platform and the source hold it to everything they hold such a query to.
//
// The version is the one the caller was shown: a reader's is the published one, and 409 when another has been published since, so that
// nobody runs a report they have not seen. Those who work on the report may run any version, to try it. Without a version it is the
// published one in the shared space and the latest in one's own.
func (m reportRoutes) run(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		Version    int                `json:"version"`
		Parameters []reports.Argument `json:"parameters"`
	}
	if e := decode(w, req, &input, bodyQuery); e != nil {
		return e
	}
	key, e := idem(req)
	if e != nil {
		return e
	}
	if input.Version < 0 || len(input.Parameters) > reports.MaxParameters {
		return r.ErrInvalid
	}
	owner, id := m.space.owner(p.Identity), req.PathValue("id")
	var entry reports.Entry
	if m.drafts(p) && (input.Version > 0 || !m.space.team) {
		entry, e = m.store.Report(req.Context(), owner, id, input.Version)
	} else if entry, e = m.store.PublishedReport(req.Context(), owner, id); e == nil && input.Version > 0 && input.Version != entry.Version {
		e = reports.Refuse(r.ErrConflict, reports.ReasonSuperseded, "version")
	}
	if e != nil {
		return e
	}
	catalog, e := catalogOf(req, m.service, p, entry.Report.Binding.Integration)
	if e != nil {
		return e
	}
	q, run, e := reports.Plan(entry, m.space.team, catalog, input.Parameters, time.Now())
	if e != nil {
		return e
	}
	v, e := m.service.SubmitReportRun(req.Context(), p, q, run, key)
	if e != nil {
		return e
	}
	w.Header().Set("Location", "/api/reporting/v1/jobs/"+v.ID)
	return send(w, 202, v)
}

// export admits a file of a run through the report's table: the version that was run, whatever is published now, over the same frozen rows
// the screen shows. The snapshot is the caller's own and the source authorizes it now, as for every export.
func (m reportRoutes) export(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		SnapshotID string `json:"snapshot_id"`
		Format     string `json:"format"` // absent means xlsx
		// Summaries are the summaries as the reader has them on the page (S30-C); absent, the report's own.
		Summaries []reports.Chosen `json:"summaries"`
	}
	if e := decode(w, req, &input, bodyQuery); e != nil {
		return e
	}
	key, e := idem(req)
	if e != nil {
		return e
	}
	snap, e := m.service.AuthorizedRead(req.Context(), p, input.SnapshotID)
	if e != nil {
		return e
	}
	id := req.PathValue("id")
	if snap.Report == nil || snap.Report.ID != id || (snap.Report.Space == r.ReportTeamSpace) != m.space.team {
		return fmt.Errorf("the snapshot is not a run of the report: %w", r.ErrUnsupported)
	}
	entry, e := m.store.Report(req.Context(), m.space.owner(p.Identity), id, snap.Report.Version)
	if e != nil {
		return e
	}
	format := input.Format
	if format == "" {
		format = "xlsx"
	}
	presentation, e := reports.FileOf(entry.Report, format)
	if e != nil {
		return e
	}
	if b := entry.Report.Binding; b.Integration != snap.Owner.Integration || b.Dataset != snap.Query.Dataset {
		return r.ErrIntegrity
	}
	if input.Summaries != nil {
		if presentation, e = reports.WithSummaries(presentation, input.Summaries, snap.Columns, snap.Query.Dimensions); e != nil {
			return e
		}
	}
	v, e := m.service.SubmitExportWith(req.Context(), p, input.SnapshotID, r.ExportOptions{Format: input.Format, Presentation: &presentation, OfReport: true}, key)
	if e != nil {
		return e
	}
	w.Header().Set("Location", "/api/reporting/v1/jobs/"+v.ID)
	return send(w, 202, v)
}

func mountReports(mux *http.ServeMux, base string, authenticate Authenticate, m reportRoutes) {
	mux.HandleFunc("GET "+base, authenticated(authenticate, m.list))
	mux.HandleFunc("POST "+base, authenticated(authenticate, m.save))
	mux.HandleFunc("GET "+base+"/{id}", authenticated(authenticate, m.open))
	mux.HandleFunc("DELETE "+base+"/{id}", authenticated(authenticate, m.remove))
	mux.HandleFunc("GET "+base+"/{id}/published", authenticated(authenticate, m.published))
	mux.HandleFunc("GET "+base+"/{id}/release", authenticated(authenticate, m.history))
	mux.HandleFunc("POST "+base+"/{id}/release", authenticated(authenticate, m.release))
	mux.HandleFunc("POST "+base+"/{id}/runs", authenticated(authenticate, m.run))
	mux.HandleFunc("POST "+base+"/{id}/exports", authenticated(authenticate, m.export))
}
