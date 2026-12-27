package httpapi

import (
	"fmt"
	"net/http"
	"slices"

	"idp.local/reporting/dashboards"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/reports"
)

// WithDashboards mounts the dashboards, distinct from report layouts: under /api/reporting/v1/dashboards one's own, and under
// /api/reporting/v1/team/dashboards the tenant's shared ones (ADR 0039). A dashboard is no right to the data: it is shown to whoever may
// read what it draws, and each reader's figures are the reader's own query. A shared one is published by another person than the one who
// saved it, and until then it is its designers' and publishers' alone.
func WithDashboards(fallback http.Handler, service *r.Service, authenticate Authenticate, store *dashboards.Store) (http.Handler, error) {
	if fallback == nil || service == nil || authenticate == nil || store == nil {
		return nil, r.ErrInvalid
	}
	describeBinding := func(req *http.Request, p r.Principal, binding dashboards.Binding) (r.Dataset, error) {
		catalog, e := catalogOf(req, service, p, binding.Integration)
		if e != nil {
			return r.Dataset{}, e
		}
		dataset, exact, known := reports.Held(catalog, binding.Dataset)
		if !exact {
			return r.Dataset{}, datasetGone{known: known}
		}
		return dataset, nil
	}
	authorize := func(req *http.Request, p r.Principal, d dashboards.Document) error {
		if e := dashboards.Validate(d); e != nil {
			return e
		}
		dataset, e := describeBinding(req, p, d.Binding)
		if e != nil {
			return e
		}
		columns := map[string]r.Column{}
		metrics := map[string]bool{}
		for _, c := range dataset.Columns {
			columns[c.ID] = c
		}
		for _, m := range dataset.Metrics {
			metrics[m.ID] = true
		}
		for _, w := range d.Widgets {
			if w.Type == "metric" {
				c, ok := columns[*w.Field]
				if !ok || !metrics[*w.Field] || (c.Type != "decimal" && c.Type != "integer") {
					return r.ErrDenied
				}
			} else if w.Type == "bar" || w.Type == "line" || w.Type == "pie" {
				// A chart of the current page (S21-A: a line and a pie as the bar): a numeric field and a column of the dataset.
				c, ok := columns[*w.Field]
				if !ok || (c.Type != "decimal" && c.Type != "integer") {
					return r.ErrDenied
				}
				if _, ok := columns[*w.Category]; !ok {
					return r.ErrDenied
				}
			} else {
				for _, id := range w.Columns {
					if _, ok := columns[id]; !ok {
						return r.ErrDenied
					}
				}
			}
		}
		return nil
	}
	// The slices of a pie are shares of the sum of its rows: only a metric its source declares may be added is drawn as one (S26-C, ADR 0028
	// decision 3). A board that was saved before is still its owner's to open, and says so where the pie would be. A chart of the whole result
	// (S30-D, ADR 0036 decision 9) is such a metric by a dimension, and a date by a period.
	accept := func(req *http.Request, p r.Principal, d dashboards.Document) error {
		dataset, e := describeBinding(req, p, d.Binding)
		if e != nil {
			return e
		}
		for _, w := range d.Widgets {
			if w.Type == "pie" && !slices.ContainsFunc(dataset.Columns, func(c r.Column) bool { return c.ID == *w.Field && c.Summed() }) {
				return fmt.Errorf("a pie of a field that is not a sum: %w", r.ErrInvalid)
			}
			if w.Groups == nil {
				continue
			}
			at := slices.IndexFunc(dataset.Columns, func(c r.Column) bool { return c.ID == *w.Category })
			if at < 0 || !slices.Contains(dataset.Dimensions, *w.Category) {
				return fmt.Errorf("groups by a field that is not a dimension: %w", r.ErrInvalid)
			}
			if kind := dataset.Columns[at].Type; (kind == "date" || kind == "datetime") != (w.Groups.By != "") {
				return fmt.Errorf("a period belongs to a date and to nothing else: %w", r.ErrInvalid)
			}
			if !slices.ContainsFunc(dataset.Columns, func(c r.Column) bool { return c.ID == *w.Field && c.Summed() }) {
				return fmt.Errorf("groups of a field that is not a sum: %w", r.ErrInvalid)
			}
		}
		return nil
	}
	mux := http.NewServeMux()
	mux.Handle("/", fallback)
	bound := func(req *http.Request, p r.Principal, d dashboards.Document) error {
		_, e := describeBinding(req, p, d.Binding)
		return e
	}
	held := func(p r.Principal, d dashboards.Document) error {
		_, e := service.DataClass(p, d.Binding.Integration)
		return e
	}
	mountDashboards(mux, "/api/reporting/v1/dashboards", ownSpace, authenticate, store, authorize, accept, bound, held)
	mountDashboards(mux, "/api/reporting/v1/team/dashboards", readTeamSpace, authenticate, store, authorize, accept, bound, held)
	return secured(mux), nil
}

// mountDashboards mounts one space's dashboards. bound asks the product whether the caller may read the dataset, held only the platform
// whether the product is the caller's.
func mountDashboards(mux *http.ServeMux, base string, space docSpace, authenticate Authenticate, store *dashboards.Store, authorize, accept, bound func(*http.Request, r.Principal, dashboards.Document) error, held func(r.Principal, dashboards.Document) error) {
	mountSpacedDocuments(mux, base, space, authenticate, store, nil, authorize, accept, bound, func(d dashboards.Document) any { return d.Binding }, func(d dashboards.Document) map[string]any {
		// What the list of dashboards shows: the name, when it has one. The published version comes with it.
		if d.Name == "" {
			return nil
		}
		return map[string]any{"name": d.Name}
	})
	mountDocumentRemoval(mux, base, space, authenticate, store, held)
}
