// Package httpapi exposes the contract-simulator profile, not production SSO.
package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"fmt"
	"idp.local/reporting/doctemplates"
	"idp.local/reporting/labels"
	"idp.local/reporting/layouts"
	"idp.local/reporting/privatedocs"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/reports"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Authenticate func(*http.Request) (r.Principal, error)

func DemoBearer(secret string, p r.Principal) (Authenticate, error) {
	if len(secret) < 32 || !p.Identity.Valid() || len(p.Integrations) == 0 {
		return nil, r.ErrInvalid
	}
	p.Integrations = slices.Clone(p.Integrations)
	return func(req *http.Request) (r.Principal, error) {
		if len(req.Header.Values("Authorization")) != 1 || !hmac.Equal([]byte(req.Header.Get("Authorization")), []byte("Bearer "+secret)) {
			return r.Principal{}, r.ErrDenied
		}
		copy := p
		copy.Integrations = slices.Clone(p.Integrations)
		return copy, nil
	}, nil
}
func Handler(service *r.Service, authenticate Authenticate, layoutStores ...*layouts.Store) (http.Handler, error) {
	if len(layoutStores) > 1 || (len(layoutStores) == 1 && layoutStores[0] == nil) {
		return nil, r.ErrInvalid
	}
	if service == nil || authenticate == nil {
		return nil, r.ErrInvalid
	}
	mux := http.NewServeMux()
	bind := func(pattern string, fn func(http.ResponseWriter, *http.Request, r.Principal) error) {
		mux.HandleFunc(pattern, authenticated(authenticate, fn))
	}
	const base = "/api/reporting/v1"
	// store is the layout store when the deployment has one; resolveLayout finds the latest saved version of a layout the principal may
	// read, in the principal's own space or the tenant's shared space (S23-A, ADR 0024 decision 2), for an export that carries a layout.
	var store *layouts.Store
	resolveLayout := func(p r.Principal, id string) (layouts.Entry, error) {
		if store == nil {
			return layouts.Entry{}, r.ErrUnsupported
		}
		if !layouts.ValidID(id) {
			return layouts.Entry{}, r.ErrInvalid
		}
		for _, owner := range []r.Identity{p.Identity, r.TeamOf(p.Identity)} {
			all, e := store.List(owner)
			if e != nil {
				return layouts.Entry{}, e
			}
			for _, entry := range all {
				if entry.ID == id {
					return entry, nil
				}
			}
		}
		return layouts.Entry{}, r.ErrNotFound
	}
	if len(layoutStores) == 1 {
		store = layoutStores[0]
		describeBinding := func(req *http.Request, p r.Principal, b layouts.Binding) (r.Dataset, error) {
			catalog, e := catalogOf(req, service, p, b.Integration)
			if e != nil {
				return r.Dataset{}, e
			}
			for _, dataset := range catalog {
				if dataset.Ref == b.Dataset {
					return dataset, nil
				}
			}
			return r.Dataset{}, r.ErrDenied
		}
		authorize := func(req *http.Request, p r.Principal, d layouts.Document) error {
			if e := layouts.Validate(d); e != nil {
				return e
			}
			dataset, e := describeBinding(req, p, d.Binding)
			if e != nil {
				return e
			}
			// Every column one of the dataset's (403 otherwise, as before), and the 1.1 rules that need the dataset: a format on a numeric
			// column, a subtotal column that is a dimension, a relation that fits the column's type (400, ADR 0024 decision 1).
			return layouts.Check(d, dataset.Columns, dataset.Dimensions)
		}
		bind("GET "+base+"/layouts", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
			all, e := store.List(p.Identity)
			if e != nil {
				return e
			}
			req = listing(req) // one catalog answer per integration for the entries (listing.go)
			out := []map[string]any{}
			for _, v := range all {
				if e = authorize(req, p, v.Layout); e != nil {
					if errors.Is(e, r.ErrDenied) || errors.Is(e, r.ErrNotFound) {
						continue
					}
					return e
				}
				out = append(out, map[string]any{"id": v.ID, "version": v.Version, "binding": v.Layout.Binding})
			}
			return send(w, 200, out)
		})
		bind("GET "+base+"/layouts/{id}", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
			q := req.URL.Query()
			if len(q) != 1 || len(q["version"]) != 1 {
				return r.ErrInvalid
			}
			version, e := strconv.Atoi(q.Get("version"))
			if e != nil {
				return r.ErrInvalid
			}
			v, e := store.Get(p.Identity, req.PathValue("id"), version)
			if e != nil {
				return e
			}
			if e = authorize(req, p, v.Layout); e != nil {
				return e
			}
			return send(w, 200, v)
		})
		bind("GET "+base+"/layouts/{id}/release", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
			entry, e := store.Get(p.Identity, req.PathValue("id"), 1)
			if e != nil {
				return e
			}
			if _, e = describeBinding(req, p, entry.Layout.Binding); e != nil {
				return e
			}
			state, e := store.Release(p.Identity, entry.ID)
			if e != nil {
				return e
			}
			return send(w, 200, state)
		})
		bind("GET "+base+"/layouts/{id}/published", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
			entry, e := store.Published(p.Identity, req.PathValue("id"))
			if e != nil {
				return e
			}
			if e = authorize(req, p, entry.Layout); e != nil {
				return e
			}
			return send(w, 200, entry)
		})
		bind("POST "+base+"/layouts/{id}/release", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
			var input struct {
				Action   string `json:"action"`
				Version  int    `json:"version"`
				Expected int    `json:"expected_revision"`
			}
			if e := decode(w, req, &input, bodySmall); e != nil {
				return e
			}
			if input.Action != "publish" && input.Action != "withdraw" {
				return r.ErrInvalid
			}
			target := 1
			if input.Action == "publish" {
				target = input.Version
			}
			entry, e := store.Get(p.Identity, req.PathValue("id"), target)
			if e != nil {
				return e
			}
			if input.Action == "publish" {
				if e = authorize(req, p, entry.Layout); e != nil {
					return e
				}
			} else {
				if _, e = describeBinding(req, p, entry.Layout.Binding); e != nil {
					return e
				}
			}
			state, e := store.Publish(p.Identity, entry.ID, input.Action, input.Version, input.Expected)
			if e != nil {
				return e
			}
			return send(w, 200, state)
		})
		bind("POST "+base+"/layouts", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
			var input struct {
				ID       string           `json:"id"`
				Expected int              `json:"expected_version"`
				Layout   layouts.Document `json:"layout"`
			}
			if e := decode(w, req, &input, bodyDocument); e != nil {
				return e
			}
			if e := authorize(req, p, input.Layout); e != nil {
				return e
			}
			v, e := store.Save(p.Identity, input.ID, input.Expected, input.Layout)
			if e != nil {
				return e
			}
			recordObject(w, v.ID)
			return send(w, 201, v)
		})
	}
	// S12-B: the audit, newest first: the caller's own events, or with scope=tenant (an administrator's) the tenant's, each with its subject.
	bind("GET "+base+"/audit", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		log := auditLogOf(req.Context())
		if log == nil {
			return r.ErrNotFound
		}
		limit, before, tenant := 50, "", false
		for key, v := range req.URL.Query() {
			if len(v) != 1 || v[0] == "" {
				return r.ErrInvalid
			}
			switch key {
			case "limit":
				n, e := strconv.Atoi(v[0])
				if e != nil || n < 1 || n > r.MaxAuditListing {
					return r.ErrInvalid
				}
				limit = n
			case "before":
				if len(v[0]) != 32 {
					return r.ErrInvalid
				}
				before = v[0]
			case "scope":
				if v[0] != "tenant" {
					return r.ErrInvalid
				}
				tenant = true
			default:
				return r.ErrInvalid
			}
		}
		if tenant && !p.Has(r.RoleAdministrator) {
			return r.ErrRoleDenied
		}
		events, e := log.Events(req.Context(), p.Identity, tenant, limit, before)
		if e != nil {
			return e
		}
		return send(w, 200, events)
	})
	// S15-A (ADR 0019): before anyone signs in, the console asks whether a browser sign-in is configured; WithSignIn answers it when one is.
	// Unauthenticated, and nothing in it: a deployment without a sign-in says so instead of a 404 on every page load.
	mux.HandleFunc("GET "+base+"/sign-in", func(w http.ResponseWriter, req *http.Request) {
		if len(req.URL.Query()) != 0 {
			problem(w, r.ErrInvalid, 0)
			return
		}
		_ = send(w, 200, map[string]bool{"enabled": false})
	})
	bind("GET "+base+"/session", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		// Only the products the service serves for the principal (ADR 0016): a binding's product without a connection is never offered.
		return send(w, 200, map[string]any{"identity": map[string]string{"tenant": p.Tenant, "issuer": p.Issuer, "subject": p.Subject}, "integrations": service.Served(p), "roles": p.EffectiveRoles()})
	})
	bind("GET "+base+"/capabilities", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		return send(w, 200, capabilities(service, p, false))
	})
	bind("GET "+base+"/catalog", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		values := req.URL.Query()
		if len(values) != 1 || len(values["integration_id"]) != 1 {
			return r.ErrInvalid
		}
		v, e := service.Catalog(req.Context(), p, values.Get("integration_id"))
		if e != nil {
			return e
		}
		// S08-A (ADR 0012 decisions 6 and 9): each entry says the data class of the connection it comes from, the word every result
		// of that connection carries in its evidence.
		class, e := service.DataClass(p, values.Get("integration_id"))
		if e != nil {
			return e
		}
		var entries []catalogEntry
		if v != nil {
			entries = make([]catalogEntry, len(v))
			for i, d := range v {
				entries[i] = catalogEntry{Dataset: d, DataClass: class, Name: d.Name, Description: d.Description}
			}
		}
		return send(w, 200, entries)
	})
	// S19-B (ADR 0015): the companies the principal may choose in one product, under the catalog's authority and refusals; exactly
	// {supported, partial, companies}. An adapter without the capability answers supported false and an empty list (200). Never cached
	// (secured), never stored, never logged: a name reaches the caller and nothing else.
	bind("GET "+base+"/companies", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		values := req.URL.Query()
		if len(values) != 1 || len(values["integration_id"]) != 1 {
			return r.ErrInvalid
		}
		v, e := service.ListCompanies(req.Context(), p, values.Get("integration_id"))
		if e != nil {
			return e
		}
		return send(w, 200, v)
	})
	bind("POST "+base+"/queries", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		var q r.QuerySpec
		if e := decode(w, req, &q, bodyQuery); e != nil {
			return e
		}
		v, e := service.Query(req.Context(), p, q)
		if e != nil {
			return e
		}
		return send(w, 200, v)
	})
	bind("POST "+base+"/snapshot-jobs", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		var q r.QuerySpec
		if e := decode(w, req, &q, bodyQuery); e != nil {
			return e
		}
		key, e := idem(req)
		if e != nil {
			return e
		}
		v, e := service.SubmitSnapshot(req.Context(), p, q, key)
		if e != nil {
			return e
		}
		w.Header().Set("Location", base+"/jobs/"+v.ID)
		return send(w, 202, v)
	})
	bind("GET "+base+"/jobs/{id}", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		v, e := service.Job(req.Context(), p, req.PathValue("id"))
		if e != nil {
			return e
		}
		return send(w, 200, v)
	})
	bind("POST "+base+"/jobs/{id}/cancel", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		b, e := io.ReadAll(io.LimitReader(req.Body, 1))
		if e != nil || len(b) != 0 {
			return r.ErrInvalid
		}
		v, e := service.Cancel(req.Context(), p, req.PathValue("id"))
		if e != nil {
			return e
		}
		return send(w, 200, v)
	})
	bind("GET "+base+"/snapshots/{id}/rows", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		values := req.URL.Query()
		for k, v := range values {
			if (k != "limit" && k != "cursor" && k != "from") || len(v) != 1 {
				return r.ErrInvalid
			}
		}
		if values.Has("from") && values.Has("cursor") {
			return r.ErrInvalid // two answers to where the page begins
		}
		limit := 50
		var e error
		if raw := values.Get("limit"); raw != "" {
			limit, e = strconv.Atoi(raw)
			if e != nil {
				return r.ErrInvalid
			}
		}
		if values.Has("from") {
			from, e := strconv.Atoi(values.Get("from"))
			if e != nil {
				return r.ErrInvalid
			}
			v, e := service.RowsFrom(req.Context(), p, req.PathValue("id"), limit, from)
			if e != nil {
				return e
			}
			return send(w, 200, v)
		}
		v, e := service.Rows(req.Context(), p, req.PathValue("id"), limit, values.Get("cursor"))
		if e != nil {
			return e
		}
		return send(w, 200, v)
	})
	// S30-A (ADR 0036): the frozen rows in groups, with exact sums. It writes nothing.
	bind("POST "+base+"/snapshots/{id}/summaries", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		var input struct {
			Summaries []r.Summary `json:"summaries"`
		}
		if e := decode(w, req, &input, bodyQuery); e != nil {
			return e
		}
		v, e := service.Summaries(req.Context(), p, req.PathValue("id"), input.Summaries)
		if e != nil {
			return e
		}
		return send(w, 200, map[string]any{"snapshot_id": req.PathValue("id"), "summaries": v})
	})
	bind("POST "+base+"/exports", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		var input struct {
			SnapshotID string `json:"snapshot_id"`
			Format     string `json:"format"`    // absent means xlsx
			LayoutID   string `json:"layout_id"` // S23-A: the layout whose latest saved version the export is rendered through
		}
		if e := decode(w, req, &input, bodySmall); e != nil {
			return e
		}
		key, e := idem(req)
		if e != nil {
			return e
		}
		options := r.ExportOptions{Format: input.Format}
		if input.LayoutID != "" {
			// A layout the principal may read (its own or the team's; 404 otherwise, as the layout routes answer), bound to the snapshot's
			// integration and dataset (422 otherwise), fitting the snapshot's frozen columns (ADR 0024 decision 1's rules against the
			// frozen read; the catalog is not asked: the snapshot's authorization is the principal's current right on that dataset).
			entry, e := resolveLayout(p, input.LayoutID)
			if e != nil {
				return e
			}
			if e = layouts.Validate(entry.Layout); e != nil {
				return e
			}
			snap, e := service.AuthorizedRead(req.Context(), p, input.SnapshotID)
			if e != nil {
				return e
			}
			if entry.Layout.Binding.Integration != snap.Owner.Integration || entry.Layout.Binding.Dataset != snap.Query.Dataset {
				return fmt.Errorf("the layout is bound to another integration or dataset than the snapshot: %w", r.ErrUnsupported)
			}
			if e = layouts.Check(entry.Layout, snap.Columns, snap.Query.Dimensions); e != nil {
				return e
			}
			presentation := layouts.Presentation(entry.Layout, entry.ID, entry.Version)
			options.Presentation = &presentation
		}
		v, e := service.SubmitExportWith(req.Context(), p, input.SnapshotID, options, key)
		if e != nil {
			return e
		}
		w.Header().Set("Location", base+"/jobs/"+v.ID)
		return send(w, 202, v)
	})
	bind("GET "+base+"/artifacts/{id}/content", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		v, e := service.Download(req.Context(), p, req.PathValue("id"))
		if e != nil {
			return e
		}
		media, extension := "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "xlsx"
		switch v.Format {
		case "": // the workbook
		case "pdf":
			media, extension = "application/pdf", "pdf"
		default:
			return r.ErrIntegrity
		}
		name := "report-" + v.ID
		if v.Issue != "" {
			name = "issued-" + v.Issue
		}
		w.Header().Set("Content-Type", media)
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.`+extension+`"`)
		w.Header().Set("X-Content-SHA256", v.SHA256)
		if len(v.Parts) > 0 {
			return sendParts(w, req, service, p, v)
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(v.Content)))
		if _, e = w.Write(v.Content); e != nil {
			panic(http.ErrAbortHandler)
		}
		return nil
	})
	bind("GET "+base+"/jobs", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		f, e := jobListing(req)
		if e != nil {
			return e
		}
		v, e := service.Jobs(req.Context(), p, f)
		if e != nil {
			return e
		}
		return send(w, 200, v)
	})
	// The caller's issues, newest first. S24-B (ADR 0025 decision 9): `batch` narrows the page to the issues admitted under that label,
	// in every state, and `before` starts it after the caller's issue of that id (a batch is up to 500 issues, a page at most 100).
	bind("GET "+base+"/issues", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		l, e := issueListing(req)
		if e != nil {
			return e
		}
		v, e := service.IssuesPage(req.Context(), p, l)
		if e != nil {
			return e
		}
		return send(w, 200, v)
	})
	bind("POST "+base+"/issues", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		// Mounted for its answer only: the template handler (S03-G) overrides it when templates exist.
		return r.ErrUnsupported
	})
	bind("POST "+issuePlansPath, func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		// Mounted for its answer only, as POST /issues is: the template handler overrides it (S24-B, issue_plans.go).
		return r.ErrUnsupported
	})
	bind("GET "+base+"/issues/{id}", func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		v, e := service.Issue(req.Context(), p, req.PathValue("id"))
		if e != nil {
			return e
		}
		return send(w, 200, v)
	})
	// S24-A (ADR 0025 decision 2): the cancellation of a document the caller issued, asked of the source product within the request.
	// The body is exactly {"reason": "…"} (strict JSON, the small bound); an issuer's (RequiredRole); recorded before the product is
	// asked and refused when that cannot be written (AuditAction: issue.cancel, mandatory). The answer is the issue as GET /issues/{id}
	// shows it, with its cancellation; asking again answers the same, without asking the product again. The reason reaches the
	// product and the store and nothing else: no error, no log line and no metric carries it.
	bind("POST "+cancellationPath, func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		var input struct {
			Reason *string `json:"reason"`
		}
		if e := decode(w, req, &input, bodySmall); e != nil {
			return e
		}
		if input.Reason == nil {
			return r.ErrInvalid
		}
		v, e := service.CancelIssue(req.Context(), p, req.PathValue("id"), *input.Reason)
		if e != nil {
			return e
		}
		return send(w, 200, v)
	})
	return secured(mux), nil
}

// catalogEntry is one dataset of GET /catalog's answer (S08-A, ADR 0012 decisions 6 and 9): the dataset as the source published it, and
// the data class of the connection it comes from, so that a client knows what it is looking at before it reads a row (the evidence of
// every result of the connection says the same word). The class is the platform's word about the connection's adapter
// (reporting.Service.DataClass): it is no field of reporting.Dataset and no part of the source protocol, so a source cannot send it.
type catalogEntry struct {
	r.Dataset
	DataClass string `json:"data_class"`
	// Name and Description are the dataset's own, where the platform reads the product itself (S31-B); absent for every other product.
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// issueListing reads GET /issues's query: limit (1..MaxIssueListing, default 25) and, since S24-B, batch (the label of a batch) and
// before (the last issue of the previous page), each at most once and not empty; any other key is ErrInvalid, and so is a value the
// service would refuse (a limit out of range, a label or a cursor that is not of the form of an id).
func issueListing(req *http.Request) (r.IssueListing, error) {
	l := r.IssueListing{Limit: 25}
	for key, v := range req.URL.Query() {
		if len(v) != 1 || v[0] == "" {
			return r.IssueListing{}, r.ErrInvalid
		}
		switch key {
		case "limit":
			n, e := strconv.Atoi(v[0])
			if e != nil {
				return r.IssueListing{}, r.ErrInvalid
			}
			l.Limit = n
		case "batch":
			l.Batch = v[0]
		case "before":
			l.Before = v[0]
		default:
			return r.IssueListing{}, r.ErrInvalid
		}
	}
	return l, nil
}

// jobListing reads GET /jobs's query (S07-C, S07-E): limit (1..MaxJobListing, default 50), kind, state and before, each at most once
// and not empty; any other key is ErrInvalid, and so is a value the service would refuse.
func jobListing(req *http.Request) (r.JobListing, error) {
	values := req.URL.Query()
	f := r.JobListing{Limit: 50}
	for key, v := range values {
		if len(v) != 1 || v[0] == "" {
			return r.JobListing{}, r.ErrInvalid
		}
		switch key {
		case "limit":
			n, e := strconv.Atoi(v[0])
			if e != nil {
				return r.JobListing{}, r.ErrInvalid
			}
			f.Limit = n
		case "kind":
			f.Kind = v[0]
		case "state":
			f.State = v[0]
		case "before":
			f.Before = v[0]
		default:
			return r.JobListing{}, r.ErrInvalid
		}
	}
	return f, nil
}

// capabilities is the one capability document, for the caller. embedding is whether embed pages are configured for the caller's
// integrations (WithEmbedding computes it; the core API alone says false); it never carries the origins.
func capabilities(service *r.Service, p r.Principal, embedding bool) map[string]any {
	return capabilitiesLabelled(service, p, embedding, "S01-B-contract-simulators")
}

// capabilitiesLabelled is the capability document with the given profile label. production_approved is never a parameter: it is false in
// this code until a code change after the admission decision says otherwise.
//
// issue_cancellation (S24-A, ADR 0025 decision 5) says, for each product the service serves for the caller (the session's
// integrations), whether a cancellation of an issued document can be asked of it: whether the product's connection has the capability.
// It is the one part of the document that depends on the caller, and it promises nothing about a document: whether the product lets
// this person cancel that one is the product's answer to the request.
//
// printing (S32-A) says that the documents of a run can be printed here; whether one may be is its report's to say.
//
// template_routes names POST /issue-plans beside POST /issues (S24-B): a client that finds it there plans a batch on the server.
func capabilitiesLabelled(service *r.Service, p r.Principal, embedding bool, profile string) map[string]any {
	view := map[string]any{"profile": profile, "production_approved": false, "query_shapes": "published catalog only", "formats": service.Formats(), "source_interfaces": []string{"DescribeCatalog", "PrepareRead", "ReadPage", "AuthorizeCurrent"}, "issuance": service.CanIssue(), "printing": service.CanPrint(), "issue_cancellation": service.CanCancel(p), "routes": []string{"GET /catalog", "GET /companies", "POST /queries", "POST /snapshot-jobs", "GET /jobs/{id}", "POST /jobs/{id}/cancel", "GET /snapshots/{id}/rows", "POST /snapshots/{id}/summaries", "POST /exports", "GET /artifacts/{id}/content", "GET /issues", "GET /issues/{id}", "POST /issues/{id}/cancellation"}, "template_routes": []string{"POST /issues", "POST /issue-plans", "GET, POST /document-templates", "GET /document-templates/{id}", "GET, POST /document-templates/{id}/release", "GET /document-templates/{id}/published", "POST /document-templates/{id}/previews"}}
	view["embedding"] = embedding
	q := service.Quotas()
	view["quotas"] = map[string]int{r.QuotaJobsInFlight: q.JobsInFlight, r.QuotaStoredResults: q.StoredResults, r.QuotaAdmissionsPerHour: q.AdmissionsPerHour, r.QuotaQueriesInFlight: q.QueriesInFlight, r.QuotaStoredRows: q.StoredRows}
	return view
}

// A large file (S29-B) takes longer to send than an answer may: each sendBytes of it has the time an answer has, and all of it largeSending.
const (
	sendBytes    = 256 << 10
	largeSending = time.Hour
)

// sendParts sends a large file part after part, each read, and held to its row, before it is sent. A part that is not what its row says ends
// the connection: what was sent is then short of the Content-Length, which no client takes for the file.
func sendParts(w http.ResponseWriter, req *http.Request, service *r.Service, p r.Principal, v r.Artifact) error {
	// The request's own time is an answer's. When the client is gone the next write says so.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), largeSending)
	defer cancel()
	conn := http.NewResponseController(w)
	begun := false
	for part, e := range service.ArtifactContent(ctx, p, v) {
		if e != nil && !begun {
			w.Header().Del("X-Content-SHA256")
			w.Header().Del("Content-Disposition")
			return e
		}
		if e != nil {
			panic(http.ErrAbortHandler)
		}
		if !begun {
			w.Header().Set("Content-Length", strconv.Itoa(v.Size))
			begun = true
		}
		for some := range slices.Chunk(part, sendBytes) {
			// A writer that knows no deadline (a test's recorder) has none to extend.
			if e := conn.SetWriteDeadline(time.Now().Add(r.WorkTimeout)); e != nil && !errors.Is(e, http.ErrNotSupported) {
				panic(http.ErrAbortHandler)
			}
			if _, e := w.Write(some); e != nil {
				panic(http.ErrAbortHandler)
			}
		}
	}
	return nil
}

// secured is the one wrapper of every answer of this API, a success and a refusal alike: never cached, never sniffed, and marked
// with the class of the data it carries, and unframeable. Handler applies it to the core API and each With* mount applies it to the routes it
// adds, so that no route answers without these headers whichever mounts a deployment composes; a route sets only what is its own
// (a content type, a disposition, a digest, a policy of its own) and never repeats these.
func secured(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Reporting-Data-Class", DataClassSimulator)
		// No answer of the API can be shown in a frame (ADR 0006): only the embed pages of the console package can, and only for an
		// origin the deployment lists. A route that sets a policy of its own includes the same frame-ancestors source in it.
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		next.ServeHTTP(w, req)
	})
}

// The bound of the body of each route that reads one (S04-G, docs/API.md "Limits"), in bytes. A body over it is refused with 413
// REQUEST_TOO_LARGE before any of it is parsed, and the connection is closed rather than the rest read. The documents (a layout, a
// template, a dashboard, a preview or a check request, a background or an image, which travels as base64) keep the bound of every
// document, MaxResultBytes; the small requests are bounded where they are small.
const (
	bodySmall    = 4 << 10          // exports, issues, the release and publish actions
	bodyQuery    = 64 << 10         // POST /queries, /snapshot-jobs, the summaries, and what is asked of a report or a schedule
	bodyDocument = r.MaxResultBytes // the documents and the uploads
	// bodyPlan bounds POST /issue-plans (S24-B): a selection names up to 500 groups by their key values, which are cells of one frozen
	// snapshot, and a snapshot's result is at most MaxResultBytes. A list of row indices is far below it.
	bodyPlan = r.MaxResultBytes
)

// errTooLarge is a body over its route's bound.
var errTooLarge = errors.New("REQUEST_TOO_LARGE")

func decode(w http.ResponseWriter, req *http.Request, out any, limit int64) error {
	kind, _, e := mime.ParseMediaType(req.Header.Get("Content-Type"))
	if e != nil || kind != "application/json" {
		return r.ErrInvalid
	}
	if req.ContentLength > limit {
		return errTooLarge
	}
	b, e := io.ReadAll(http.MaxBytesReader(w, req.Body, limit))
	var tooLarge *http.MaxBytesError
	if errors.As(e, &tooLarge) {
		return errTooLarge
	}
	if e != nil {
		return r.ErrInvalid
	}
	return r.DecodeStrict(bytes.NewReader(b), out)
}
func idem(req *http.Request) (string, error) {
	if len(req.Header.Values("Idempotency-Key")) != 1 {
		return "", r.ErrInvalid
	}
	key := req.Header.Get("Idempotency-Key")
	if strings.TrimSpace(key) != key {
		return "", r.ErrInvalid
	}
	return key, nil
}
func send(w http.ResponseWriter, status int, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if _, e = w.Write(append(b, '\n')); e != nil {
		panic(http.ErrAbortHandler)
	}
	return nil
}

// classify is the one table of error to code and status: the answer of problem, and the code of a
// row of a document check, which is the code a preview of that row would answer. ok is false for
// an error the table does not know (EXECUTION_FAILED, 500).
func classify(e error) (code string, status int, ok bool) {
	if errors.Is(e, r.ErrQuota) {
		return "QUOTA_EXCEEDED", 429, true
	}
	if errors.Is(e, errTooLarge) {
		return errTooLarge.Error(), 413, true
	}
	for _, candidate := range []struct {
		err    error
		status int
	}{{r.ErrInvalid, 400}, {r.ErrUnsupported, 422}, {r.ErrDenied, 403}, {r.ErrRoleDenied, 403}, {r.ErrAuditUnavailable, 503}, {privatedocs.ErrApprovalRequired, 409}, {r.ErrNotFound, 404}, {r.ErrIssueCancelled, 409}, {r.ErrConflict, 409}, {r.ErrIntegrity, 409}, {r.ErrBudget, 413}, {r.ErrUnavailable, 503}, {r.ErrLease, 409}, {r.ErrUnpublished, 409}, {r.ErrTooLarge, 409}, {r.ErrSubtotalOrder, 409}} {
		if errors.Is(e, candidate.err) {
			return candidate.err.Error(), candidate.status, true
		}
	}
	return "EXECUTION_FAILED", 500, false
}

func problem(w http.ResponseWriter, e error, status int) {
	if status == 0 {
		status = 500
	}
	code, mapped, ok := classify(e)
	if ok && status != 401 {
		status = mapped
	}
	body := map[string]any{"error": code}
	// A quota refusal (S04-D) names the quota and nothing else, and says when to try again: admission looks at the last hour and at the
	// jobs in flight, so a minute is a fair wait, not a promise.
	if q := r.QuotaOf(e); ok && q != "" {
		body["quota"] = q
		w.Header().Set("Retry-After", "60")
		if q == r.QuotaQueriesInFlight {
			// The identity's own reads in this process: a read finishing frees the slot, so a second is a fair wait (S04-G).
			w.Header().Set("Retry-After", "1")
		}
	}
	// The object store being unreachable (S04-E) is an outage of the platform's own, not of the source product: it is the same 503, and it says
	// when to try again. Nothing of the store is in the answer: not its status, not its text.
	if r.IsObjectStoreError(e) && ok {
		w.Header().Set("Retry-After", "10")
	}
	// A layout or binding refusal says why and where (S03-J): a reason and names and indices, never a value.
	if detail, found := doctemplates.DetailOf(e); found && ok {
		body["detail"] = detail
	}
	// A report's refusal says why and at which entry (S28-A), under the same rule.
	if detail, found := reports.DetailOf(e); found && ok {
		body["detail"] = detail
	}
	// A summary's says why, at which entry of the request, and which bound was passed (S30-A).
	var summary *r.SummaryRefusal
	if errors.As(e, &summary) && ok {
		body["detail"] = summary
	}
	// A dataset's names every problem at once (S31-B): a field, a column's id and a code each.
	var dataset *datasetRefusal
	if errors.As(e, &dataset) && ok {
		body["problems"] = dataset.problems
	}
	// A file's says where in the table, and which datasets are concerned (S31-F).
	var more *refusal
	if errors.As(e, &more) && ok {
		for name, v := range more.detail {
			body[name] = v
		}
	}
	// What was filled in is refused with everything that is wrong with it, by document, row and field (ADR 0041), and never a value.
	var filled *doctemplates.FillRefusal
	if errors.As(e, &filled) && ok {
		body["fill_problems"] = filled.Problems
	}
	var in *doctemplates.InDocument
	if errors.As(e, &in) && ok {
		body["document"] = in.Document
	}
	// A label's refusal (L2) says why and at which element or field; PHI's own says so in PHI's words, and its silence by a code, so that a page
	// does not take PHI for a source product that is away.
	if detail, found := labels.DetailOf(e); found && ok {
		body["detail"] = detail
	}
	var refused *labels.Refused
	if errors.As(e, &refused) && ok {
		body["phi"] = refused
	}
	var outage *labels.Outage
	if errors.As(e, &outage) && ok {
		body["phi"] = outage
	}
	// A plan's refusal (S24-B) says which item of the selection it is about, by its position, or how many documents the selection is
	// when that is more than a batch: an index and a count, never a value.
	var item *planItemError
	if errors.As(e, &item) && ok {
		body["item"] = item.item
	}
	var size *planSizeError
	if errors.As(e, &size) && ok {
		body["count"] = size.count
	}
	_ = send(w, status, body)
}

// auditKey carries the audit log of a handler composed WithAudit.
type auditKey struct{}

// WithAudit records people's actions in log (S12-B, ADR 0018): every route composed under h records what AuditAction names, and answers
// GET /api/reporting/v1/audit. Without it nothing is recorded and the audit route answers 404.
func WithAudit(h http.Handler, log r.AuditLog) http.Handler {
	if log == nil {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		inner := req.WithContext(context.WithValue(req.Context(), auditKey{}, log))
		// The mux under h writes the route it matched on the request it was given; the access line and the metrics above read it here,
		// also when a handler panics.
		defer func() { req.Pattern = inner.Pattern }()
		h.ServeHTTP(w, inner)
	})
}

func auditLogOf(ctx context.Context) r.AuditLog {
	log, _ := ctx.Value(auditKey{}).(r.AuditLog)
	return log
}

// AuditAction is what a route records (S12-B): the action, the kind of object, and whether the action must not run unrecorded (a
// publication or withdrawal, an official issue, the cancellation of one). "" for a route that records nothing (reading, querying,
// previews).
//
// A cancellation (S24-A, ADR 0025 decision 2) is recorded as `requested` before the product is asked, like every mandatory action,
// and its `succeeded` event is the store's: written with the cancellation, in its transaction, so that the event exists exactly when
// the cancellation does (reporting.Repository.RecordCancellation). The route therefore adds no `succeeded` event of its own
// (authenticated): a repeat, which answers the recorded cancellation without writing anything, leaves `requested` alone.
//
// The plan of a batch of issues (S24-B, POST /issue-plans) records nothing, like a preview or a check: it admits nothing and stores
// nothing, and an audit event would be the one thing it wrote. Each issue of the batch is recorded when it is submitted.
func AuditAction(method, pattern string) (action, kind string, mandatory bool) {
	path := routePath(pattern)
	designKind := func() string {
		if strings.Contains(path, labelsPath+"/images") {
			return "image"
		}
		for prefix, k := range map[string]string{"/layouts": "layout", "/dashboards": "dashboard", "/document-templates": "template", "/document-backgrounds": "background", "/document-images": "image", "/reports": "report", "/labels": "label"} {
			if strings.Contains(path, "/api/reporting/v1"+prefix) {
				return k
			}
		}
		return ""
	}
	if strings.HasPrefix(path, dataSourcesPath) {
		// S31-B: a dataset saved or deleted, and one published or withdrawn; S31-F: the same of a file, and a version's rows removed. What is
		// only looked at is not recorded.
		kind := "dataset"
		if strings.Contains(path, "/files") {
			kind = "file"
		}
		switch {
		case method == http.MethodPost && strings.HasSuffix(path, "/release"):
			return "design.release", kind, true
		case method == http.MethodPost && (strings.HasSuffix(path, "/datasets") || strings.HasSuffix(path, "/files")), method == http.MethodDelete:
			return "design.change", kind, false
		}
		return "", "", false
	}
	switch {
	case method == http.MethodGet && strings.HasSuffix(path, "/artifacts/{id}/content"):
		return "artifact.download", "artifact", false
	case method == http.MethodGet || method == http.MethodHead:
		return "", "", false
	case strings.HasSuffix(path, "/release"):
		return "design.release", designKind(), true
	case removesSharedAsset(method, pattern):
		return "design.change", designKind(), false
	case strings.HasSuffix(path, "/api/reporting/v1/issues"):
		return "issue.submit", "issue", true
	case strings.HasSuffix(path, cancellationPath):
		return r.AuditIssueCancel, "issue", true
	case strings.HasSuffix(path, "/api/reporting/v1/exports"), strings.HasSuffix(path, reportExportsPath):
		return "export.submit", "export", false
	case strings.HasSuffix(path, reportPrintsPath):
		// S32-A: the event names the print job, which stands on every page of the paper (recordObject).
		return r.AuditReportPrint, "export", false
	case strings.HasSuffix(path, fillOutputsPath):
		return r.AuditFillOutput, "fill", false
	case strings.HasSuffix(path, labelPrintsPath):
		// L4: the event names PHI's job, which is on PHI's own record of the paper (recordObject).
		return r.AuditLabelPrint, "label", false
	case strings.HasSuffix(path, reportPlansPath):
		return "", "", false
	case strings.Contains(path, "/api/reporting/v1/schedules"):
		// S16-A: a schedule's creation, pause, resumption and deletion; its runs are recorded by the scheduler (schedule.run).
		return "schedule.change", "schedule", false
	}
	if RequiredRole(method, pattern) == r.RoleDesigner {
		if k := designKind(); k != "" {
			return "design.change", k, false
		}
	}
	return "", "", false
}

// statusRecorder keeps the status a handler wrote, for the outcome of its audit event.
type statusRecorder struct {
	http.ResponseWriter
	status int
	object string // what the action made, when its event names that (recordObject)
}

// recordObject says what the action made, for its audit event. Without an audit there is nothing to say it to.
func recordObject(w http.ResponseWriter, id string) {
	if rec, ok := w.(*statusRecorder); ok {
		rec.object = id
	}
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the writer (flushing, deadlines).
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func outcomeOf(status int) string {
	switch {
	case status == 0 || status < 400:
		return "succeeded"
	case status < 500:
		return "refused"
	}
	return "failed"
}

// routePath is a pattern's path, the tenant's shared space's (S12-C, /team/...) read as the same route as one's own.
func routePath(pattern string) string {
	_, path, _ := strings.Cut(pattern, " ")
	if path == "" {
		path = pattern
	}
	return strings.Replace(path, "/api/reporting/v1/team/", "/api/reporting/v1/", 1)
}

// designPaths are the routes of the private design stores (layouts, dashboards, templates, page backgrounds, images) and of the reports
// (S28-A) and labels (L2): a change of any of them is a designer's (S12-A).
var designPaths = []string{"/layouts", "/dashboards", "/document-templates", "/document-backgrounds", "/document-images", "/reports", "/labels"}

// The paths of a report that are a reader's (S28-B, S32-A).
const (
	reportRunsPath    = "/api/reporting/v1/reports/{id}/runs"
	reportExportsPath = "/api/reporting/v1/reports/{id}/exports"
	reportPrintsPath  = "/api/reporting/v1/reports/{id}/prints"
	reportPlansPath   = "/api/reporting/v1/reports/{id}/print-plans"
)

// cancellationPath is the path of the cancellation of an issued document (S24-A), as the role and the audit of a route read it.
const cancellationPath = "/api/reporting/v1/issues/{id}/cancellation"

// RequiredRole is the role a route needs (S12-A, ADR 0018), from its method and the pattern the mux matched: a publication or withdrawal
// (".../release") is a publisher's, and so is the deletion of a picture that the tenant shares (ADR 0041), an official issue an issuer's and so are its cancellation (S24-A, ADR 0025 decision 2) and the plan
// of a batch of issues (S24-B, ADR 0025 decision 8: it changes nothing, and it is the issuer who is about to issue what it answers), any
// other change of a design a designer's; reading, querying, freezing, exporting, previewing and checking are a viewer's, and so is a
// schedule's every route (S16-A): a schedule submits a viewer's jobs, as its owner, at each run. Every /admin/ route is an
// administrator's (S18-B), and every route under /data-sources a modeler's (S31-B). A route added later falls under the same rules.
func RequiredRole(method, pattern string) string {
	path := routePath(pattern)
	// S18-B: every route under /admin/ is an administrator's, reads included.
	if strings.HasPrefix(path, "/api/reporting/v1/admin/") {
		return r.RoleAdministrator
	}
	// S31-B: every route of the directly read products and their datasets is a modeler's, reads included: they show the names of a business
	// database's tables and columns.
	if strings.HasPrefix(path, dataSourcesPath) {
		return r.RoleModeler
	}
	if method == http.MethodGet || method == http.MethodHead {
		return r.RoleViewer
	}
	switch {
	case strings.HasSuffix(path, "/release"), removesSharedAsset(method, pattern):
		return r.RolePublisher
	case strings.HasSuffix(path, "/api/reporting/v1/issues"), strings.HasSuffix(path, cancellationPath), strings.HasSuffix(path, issuePlansPath):
		return r.RoleIssuer
	case strings.HasSuffix(path, "/previews"):
		return r.RoleViewer
	case strings.HasSuffix(path, reportRunsPath), strings.HasSuffix(path, reportExportsPath), strings.HasSuffix(path, reportPlansPath), strings.HasSuffix(path, reportPrintsPath), strings.HasSuffix(path, labelPrintsPath):
		// S28-B, S32-A: running a report, exporting its run and printing what the report allows is reading. L4: so is printing a label that
		// was published; one that was not needs more, which its route looks at.
		return r.RoleViewer
	}
	for _, d := range designPaths {
		if strings.Contains(path, "/api/reporting/v1"+d) {
			return r.RoleDesigner
		}
	}
	return r.RoleViewer
}

// refuseRole is the refusal of a caller who lacks the role of what was asked, recorded as every one is.
func refuseRole(req *http.Request, p r.Principal) error {
	if audit := auditLogOf(req.Context()); audit != nil {
		_ = audit.Record(req.Context(), r.AuditEvent{ID: r.NewID(), Identity: p.Identity, Action: "role.refused", ObjectKind: "route", Outcome: "refused", Code: r.ErrRoleDenied.Error()})
	}
	return r.ErrRoleDenied
}

func authenticated(authenticate Authenticate, fn func(http.ResponseWriter, *http.Request, r.Principal) error) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		p, e := authenticate(req)
		if e != nil || !p.Identity.Valid() {
			status := 401
			w.Header().Set("WWW-Authenticate", `Bearer realm="reporting", error="invalid_token"`)
			scheme, _, _ := strings.Cut(req.Header.Get("Authorization"), " ")
			if !strings.EqualFold(scheme, "Bearer") {
				w.Header().Set("WWW-Authenticate", `Bearer realm="reporting"`)
			}
			var insufficient interface{ InsufficientScope() bool }
			if errors.As(e, &insufficient) && insufficient.InsufficientScope() {
				status = 403
				w.Header().Set("WWW-Authenticate", `Bearer realm="reporting", error="insufficient_scope"`)
			}
			problem(w, r.ErrDenied, status)
			return
		}
		// S12-A (ADR 0018): the route's role, from the pattern the mux matched; a refusal names the code only.
		audit := auditLogOf(req.Context())
		if role := RequiredRole(req.Method, req.Pattern); !p.Has(role) {
			problem(w, refuseRole(req, p), 403)
			return
		}
		ctx, cancel := context.WithTimeout(req.Context(), r.WorkTimeout)
		defer cancel()
		req = req.WithContext(ctx)
		// S12-B: the action is recorded; a publication and an issue are recorded before they run and refused when that fails (ADR 0018 Q4).
		if action, kind, mandatory := AuditAction(req.Method, req.Pattern); audit != nil && action != "" {
			event := r.AuditEvent{ID: r.NewID(), Identity: p.Identity, Action: action, ObjectKind: kind, ObjectID: req.PathValue("id"), Outcome: "requested"}
			if len(event.ObjectID) > 64 || action == r.AuditReportPrint || action == r.AuditLabelPrint {
				event.ObjectID = ""
			}
			if mandatory && audit.Record(ctx, event) != nil {
				problem(w, r.ErrAuditUnavailable, 503)
				return
			}
			rec := &statusRecorder{ResponseWriter: w}
			w = rec
			defer func() {
				event.ID, event.Outcome = r.NewID(), outcomeOf(rec.status)
				if rec.object != "" {
					event.ObjectID = rec.object
				}
				// A cancellation's `succeeded` is the store's, written with the cancellation in its transaction (S24-A; AuditAction):
				// a second one here would say a repeat cancelled again. Its refusals and failures are recorded here like any other's.
				if action == r.AuditIssueCancel && event.Outcome == "succeeded" {
					return
				}
				_ = audit.Record(context.WithoutCancel(req.Context()), event)
			}()
		}
		if e = fn(w, req, p); e != nil {
			problem(w, e, 0)
		}

	}
}
