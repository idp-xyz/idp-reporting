package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"idp.local/reporting/doctemplates"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/reports"
)

// DocumentMeasurer lays out one document of a print without rendering it: export/pdf.Writer.MeasureDocument.
type DocumentMeasurer interface {
	MeasureDocument(ctx context.Context, d doctemplates.Document, doc doctemplates.BoundDocument, background []byte, images map[string][]byte) (pages, size int, err error)
}

// PrintLimits are what one print may be: the plan tells them, so that whoever chose more documents makes several prints of them.
type PrintLimits struct {
	Documents int `json:"documents"`
	Pages     int `json:"pages"`
	Size      int `json:"size"`
}

// plansAtOnce is how many plans are made at a time: each lays out every document of a run.
const plansAtOnce = 2

// WithPrints mounts the prints of a report's run (S32-A, docs/S32A_SCOPE.md, ADR 0034) in both spaces:
//
//	POST /reports/{id}/print-plans   the documents the run is under a template of the report, how large each is, and which cannot be printed
//	POST /reports/{id}/prints        one file of some of them
//
// What may be printed is what the published report says (`print` of a document presentation). It is a reader's, as the report's exports are.
func WithPrints(fallback http.Handler, service *r.Service, authenticate Authenticate, store reports.Store, templates *doctemplates.Store, assets *doctemplates.Assets, measurer DocumentMeasurer, size int) (http.Handler, error) {
	if fallback == nil || service == nil || authenticate == nil || store == nil || templates == nil || measurer == nil || size < 1 || !service.CanPrint() {
		return nil, r.ErrInvalid
	}
	mux := http.NewServeMux()
	mux.Handle("/", fallback)
	routes := printRoutes{space: ownSpace, service: service, store: store, templates: templates, assets: assets, measurer: measurer,
		slots: make(chan struct{}, plansAtOnce), limits: PrintLimits{Documents: r.MaxPrintDocuments, Pages: r.MaxPrintPages, Size: size}}
	mountPrints(mux, "/api/reporting/v1/reports", authenticate, routes)
	routes.space = teamSpace
	mountPrints(mux, "/api/reporting/v1/team/reports", authenticate, routes)
	return secured(mux), nil
}

func mountPrints(mux *http.ServeMux, base string, authenticate Authenticate, m printRoutes) {
	mux.HandleFunc("POST "+base+"/{id}/print-plans", authenticated(authenticate, m.plan))
	mux.HandleFunc("POST "+base+"/{id}/prints", authenticated(authenticate, m.print))
}

type printRoutes struct {
	space     docSpace
	service   *r.Service
	store     reports.Store
	templates *doctemplates.Store
	assets    *doctemplates.Assets
	measurer  DocumentMeasurer
	limits    PrintLimits
	slots     chan struct{}
}

// printable is a run and one of its report's templates after everything that is asked before a document is looked at.
type printable struct {
	pin       reports.TemplateRef
	layout    doctemplates.Document
	snapshot  r.Snapshot
	documents []doctemplates.RowGroup
}

// open finds what is to be printed: the snapshot is the caller's and allowed now, it is a run of this report in this space, the version that
// was run is the one that is published now, and the presentation is one of its documents that may be printed. The template is the version the
// report pins; publishing the report approved it (ADR 0031 decision 4). A report that was changed or withdrawn since the run prints nothing
// more of it: the paper would be what nobody stands behind any longer.
func (m printRoutes) open(req *http.Request, p r.Principal, snapshot string, presentation int) (printable, error) {
	read, e := m.service.AuthorizedRead(req.Context(), p, snapshot)
	if e != nil {
		return printable{}, e
	}
	id, owner := req.PathValue("id"), m.space.owner(p.Identity)
	if read.Report == nil || read.Report.ID != id || (read.Report.Space == r.ReportTeamSpace) != m.space.team {
		return printable{}, fmt.Errorf("the snapshot is not a run of the report: %w", r.ErrUnsupported)
	}
	entry, e := m.store.PublishedReport(req.Context(), owner, id)
	if errors.Is(e, r.ErrNotFound) || e == nil && entry.Version != read.Report.Version {
		return printable{}, reports.Refuse(r.ErrConflict, reports.ReasonSuperseded, "version")
	}
	if e != nil {
		return printable{}, e
	}
	if b := entry.Report.Binding; b.Integration != read.Owner.Integration || b.Dataset != read.Query.Dataset {
		return printable{}, r.ErrIntegrity
	}
	if presentation < 0 || presentation >= len(entry.Report.Presentations) {
		return printable{}, r.ErrInvalid
	}
	shown := entry.Report.Presentations[presentation]
	at := fmt.Sprintf("presentations.%d", presentation)
	if shown.Template == nil || !shown.Print {
		return printable{}, reports.Refuse(r.ErrUnsupported, reports.ReasonNotPrinted, at)
	}
	template, e := m.templates.Get(owner, shown.Template.ID, shown.Template.Version)
	if errors.Is(e, r.ErrNotFound) {
		return printable{}, reports.Refuse(r.ErrUnsupported, reports.ReasonTemplate, at)
	}
	if e != nil {
		return printable{}, e
	}
	if e = doctemplates.Printable(template.Layout); e != nil {
		return printable{}, e
	}
	if e = authorizeDocument(req, m.service, p, template.Layout, m.assets); e != nil {
		return printable{}, e
	}
	out := printable{pin: *shown.Template, layout: template.Layout}
	if out.snapshot, e = m.service.PrintableSnapshot(req.Context(), p, snapshot); e != nil {
		return printable{}, e
	}
	out.documents, e = doctemplates.Documents(out.layout, out.snapshot)
	return out, e
}

// printItem is one document of a plan: what a person knows it by, how many rows it has, and how many pages and how large it is, or why it
// cannot be printed, as a preview of it would say. Its place in the list is what a print names it by.
type printItem struct {
	Key    []r.Cell             `json:"key"`
	Rows   int                  `json:"rows"`
	Pages  int                  `json:"pages,omitempty"`
	Size   int                  `json:"size,omitempty"`
	Error  string               `json:"error,omitempty"`
	Detail *doctemplates.Detail `json:"detail,omitempty"`
}

// keyFields are the columns that name a document: the template's group fields, or, of a template that makes one of each row, the first
// dimensions of the run.
func keyFields(v printable) []string {
	if v.layout.Group != nil {
		return v.layout.Group.Fields
	}
	if !v.layout.Form() {
		return []string{}
	}
	d := v.snapshot.Query.Dimensions
	return d[:min(len(d), r.MaxGroupFields)]
}

func (m printRoutes) plan(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		SnapshotID   string `json:"snapshot_id"`
		Presentation *int   `json:"presentation"`
	}
	if e := decode(w, req, &input, bodySmall); e != nil {
		return e
	}
	if input.Presentation == nil {
		return r.ErrInvalid
	}
	ctx := req.Context()
	select {
	case m.slots <- struct{}{}:
		defer func() { <-m.slots }()
	case <-ctx.Done():
		return r.ErrBudget
	}
	v, e := m.open(req, p, input.SnapshotID, *input.Presentation)
	if e != nil {
		return e
	}
	if len(v.documents) > r.MaxPrintPlan {
		return &planSizeError{count: len(v.documents)}
	}
	background, e := resolveDocumentBackground(p.Identity, v.layout, m.assets)
	if e != nil {
		return e
	}
	images, e := resolveDocumentImages(p.Identity, v.layout, m.assets)
	if e != nil {
		return e
	}
	fields := keyFields(v)
	columns := map[string]int{}
	for i, c := range v.snapshot.Result.Columns {
		columns[c.ID] = i
	}
	items := make([]printItem, 0, len(v.documents))
	for _, g := range v.documents {
		item := printItem{Key: make([]r.Cell, len(fields)), Rows: len(g.Rows)}
		for i, f := range fields {
			item.Key[i] = v.snapshot.Result.Rows[g.Rows[0]][columns[f]]
		}
		doc, e := doctemplates.BindDocument(v.layout, v.snapshot, g)
		if e == nil {
			item.Pages, item.Size, e = m.measurer.MeasureDocument(ctx, v.layout, doc, background, images)
		}
		// What is wrong with one document is that document's: the others can be printed. Anything else is the request's.
		if e != nil {
			if ctx.Err() != nil || !errors.Is(e, r.ErrUnsupported) && !errors.Is(e, r.ErrTooLarge) && !errors.Is(e, r.ErrBudget) {
				return e
			}
			item.Pages, item.Size = 0, 0
			item.Error, _, _ = classify(e)
			if detail, found := doctemplates.DetailOf(e); found {
				item.Detail = &detail
			}
		}
		items = append(items, item)
	}
	// It has taken a while: what is shown is allowed now.
	if _, e = m.service.AuthorizedRead(ctx, p, input.SnapshotID); e != nil {
		return e
	}
	return send(w, 200, map[string]any{"fields": fields, "items": items, "limits": m.limits})
}

func (m printRoutes) print(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	var input struct {
		SnapshotID   string `json:"snapshot_id"`
		Presentation *int   `json:"presentation"`
		Documents    []int  `json:"documents"`
	}
	if e := decode(w, req, &input, bodyQuery); e != nil {
		return e
	}
	key, e := idem(req)
	if e != nil {
		return e
	}
	if len(input.Documents) > r.MaxPrintDocuments {
		return &planSizeError{count: len(input.Documents)}
	}
	if input.Presentation == nil || !r.ValidPrintSelection(input.Documents) {
		return r.ErrInvalid
	}
	v, e := m.open(req, p, input.SnapshotID, *input.Presentation)
	if e != nil {
		return e
	}
	if last := input.Documents[len(input.Documents)-1]; last >= len(v.documents) {
		return r.ErrNotFound
	}
	frozen, e := doctemplates.Canonical(v.layout)
	if e != nil {
		return e
	}
	job, e := m.service.SubmitPrint(req.Context(), p, input.SnapshotID, r.DocumentPrint{TemplateID: v.pin.ID, TemplateVersion: v.pin.Version, Template: string(frozen), Documents: input.Documents}, key)
	if e != nil {
		return e
	}
	recordObject(w, job.ID)
	w.Header().Set("Location", "/api/reporting/v1/jobs/"+job.ID)
	return send(w, 202, job)
}
