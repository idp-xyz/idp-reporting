package httpapi

import (
	"errors"
	"idp.local/reporting/privatedocs"
	r "idp.local/reporting/reporting"
	"io"
	"net/http"
	"strconv"
	"time"
)

// docSpace is whose designs a mount serves (S12-C): the caller's own, or the tenant's shared space, where every version records who saved it
// and a publication is another person's approval.
type docSpace struct {
	owner func(r.Identity) r.Identity
	team  bool
	// works says who works on the space's designs: sees what is not published, and the history. nil: whoever may read at all.
	works func(r.Principal) bool
}

var (
	ownSpace  = docSpace{owner: func(i r.Identity) r.Identity { return i }}
	teamSpace = docSpace{owner: r.TeamOf, team: true}
	// readTeamSpace is the shared space of what is made to be read (the reports of S28-A, the dashboards of ADR 0039): what is not published of
	// it is its designers' and publishers' alone.
	readTeamSpace = docSpace{owner: r.TeamOf, team: true, works: func(p r.Principal) bool { return p.Has(r.RoleDesigner) || p.Has(r.RolePublisher) }}
)

// drafts says whether the caller sees what is not published in the space.
func (d docSpace) drafts(p r.Principal) bool { return d.works == nil || d.works(p) }

// actor is the caller's mark in the space: its digest in the shared space, nothing in its own.
func (d docSpace) actor(p r.Principal) string {
	if d.team {
		return r.ActorDigest(p.Identity)
	}
	return ""
}

// mountSpacedDocuments shares immutable metadata/version/release HTTP behavior, for the designs of one space.
//
// authorize says whether the caller may have a document: it is asked of every one that is listed, opened, saved or published. accept says
// whether the platform would still take it, and is asked of one that is saved or published only (nil: whatever is authorized): a rule that
// came after a document was stored (S26-C: a sum of a metric whose source declares none) must not hide the document from its owner, nor
// refuse a whole listing for it.
//
// prepare, when it is given, makes of a document that is to be saved the one that is: it is asked first, and everything after it is of its answer.
//
// With catalogue (the document templates, S06-B) the listing carries each template's catalogue metadata, reading a version records
// when it was opened, and GET and PUT /{id}/catalog read and replace the metadata.
func mountSpacedDocuments[T any](mux *http.ServeMux, base string, space docSpace, authenticate Authenticate, store *privatedocs.Store[T], prepare func(*http.Request, r.Principal, T) (T, error), authorize, accept func(*http.Request, r.Principal, T) error, authorizeBinding func(*http.Request, r.Principal, T) error, binding func(T) any, summary func(T) map[string]any, catalogue ...bool) {
	withCatalog := len(catalogue) > 0 && catalogue[0]
	mux.HandleFunc("GET "+base, authenticated(authenticate, func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		// Who works on the space's designs is listed the latest version of each; a reader what is published, and nothing of the rest.
		drafts, read := space.drafts(p), store.List
		if !drafts {
			read = store.AllPublished
		}
		all, e := read(space.owner(p.Identity))
		if e != nil {
			return e
		}
		var catalogs map[string]privatedocs.Catalog
		if withCatalog {
			if catalogs, e = store.Catalogs(space.owner(p.Identity)); e != nil {
				return e
			}
		}
		// What the entries share is asked once (listing.go): the release states here, the source's catalog of each integration and the
		// caller's backgrounds and images in the authorizations. Each used to be asked or read once per entry.
		var releases map[string]privatedocs.ReleaseState
		if summary != nil {
			if releases, e = store.Releases(space.owner(p.Identity)); e != nil {
				return e
			}
		}
		req = listing(req)
		out := []map[string]any{}
		for _, entry := range all {
			item := map[string]any{"id": entry.ID, "version": entry.Version, "binding": binding(entry.Layout)}
			if e = authorize(req, p, entry.Layout); e != nil {
				var gone datasetGone
				switch {
				case errors.As(e, &gone) && drafts && (gone.known || !space.team):
					item["available"] = false
				case errors.Is(e, r.ErrDenied) || errors.Is(e, r.ErrNotFound):
					continue
				default:
					return e
				}
			}
			if summary != nil {
				// What a card shows (S06-B part 3), read from the latest version without opening it (opening records last_opened).
				for k, v := range summary(entry.Layout) {
					item[k] = v
				}
				if state, ok := releases[entry.ID]; ok {
					item["published_version"] = state.PublishedVersion
				}
				if space.works != nil && drafts {
					// Whether the caller saved the latest version (who did is never answered): it is another person's to publish.
					item["saved_by_me"] = entry.SavedBy == space.actor(p)
				}
			}
			if withCatalog {
				item["catalog"] = catalogView(catalogs[entry.ID])
			}
			out = append(out, item)
		}
		return send(w, 200, out)
	}))
	mux.HandleFunc("GET "+base+"/{id}", authenticated(authenticate, func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		if !space.drafts(p) {
			return refuseRole(req, p)
		}
		q := req.URL.Query()
		if len(q) != 1 || len(q["version"]) != 1 {
			return r.ErrInvalid
		}
		version, e := strconv.Atoi(q.Get("version"))
		if e != nil {
			return r.ErrInvalid
		}
		entry, e := store.Get(space.owner(p.Identity), req.PathValue("id"), version)
		if e != nil {
			return e
		}
		if e = authorize(req, p, entry.Layout); e != nil {
			return e
		}
		if withCatalog {
			// Opening a version records the time, for the template centre's "recent" list; a failure to record it does not fail the read.
			_, _, _ = store.Opened(space.owner(p.Identity), entry.ID, entry.Version, time.Now())
		}
		out := map[string]any{"id": entry.ID, "version": entry.Version, "config": entry.Layout}
		if space.team {
			// S12-C: whether the caller saved this version (who did is never answered): a publisher cannot approve its own.
			out["saved_by_me"] = entry.SavedBy == space.actor(p)
		}
		return send(w, 200, out)
	}))
	if withCatalog {
		mux.HandleFunc("GET "+base+"/{id}/catalog", authenticated(authenticate, func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
			c, e := store.Catalog(space.owner(p.Identity), req.PathValue("id"))
			if e != nil {
				return e
			}
			return send(w, 200, catalogView(c))
		}))
		mux.HandleFunc("PUT "+base+"/{id}/catalog", authenticated(authenticate, func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
			var input struct {
				Domain      *string   `json:"domain"`
				Flow        *string   `json:"flow"`
				Favourite   *bool     `json:"favourite"`
				Archived    *bool     `json:"archived"`
				Collections *[]string `json:"collections"`
				Expected    *int      `json:"expected_revision"`
			}
			if e := decode(w, req, &input, bodySmall); e != nil {
				return e
			}
			if input.Domain == nil || input.Flow == nil || input.Favourite == nil || input.Archived == nil || input.Collections == nil || input.Expected == nil {
				return r.ErrInvalid
			}
			c, e := store.SetCatalog(space.owner(p.Identity), req.PathValue("id"), *input.Expected, privatedocs.Catalog{Domain: *input.Domain, Flow: *input.Flow, Favourite: *input.Favourite, Archived: *input.Archived, Collections: *input.Collections})
			if e != nil {
				return e
			}
			return send(w, 200, catalogView(c))
		}))
	}
	// History/withdrawal authorize the fixed binding; publish/read authorize actual target fields.
	mux.HandleFunc("GET "+base+"/{id}/release", authenticated(authenticate, func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		if !space.drafts(p) {
			return refuseRole(req, p)
		}
		entry, e := store.Get(space.owner(p.Identity), req.PathValue("id"), 1)
		if e != nil {
			return e
		}
		if e = authorizeBinding(req, p, entry.Layout); e != nil {
			return e
		}
		state, e := store.Release(space.owner(p.Identity), entry.ID)
		if e != nil {
			return e
		}
		return send(w, 200, state)
	}))
	mux.HandleFunc("GET "+base+"/{id}/published", authenticated(authenticate, func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		entry, e := store.Published(space.owner(p.Identity), req.PathValue("id"))
		if e != nil {
			return e
		}
		if e = authorize(req, p, entry.Layout); e != nil {
			return e
		}
		return send(w, 200, map[string]any{"id": entry.ID, "version": entry.Version, "config": entry.Layout})
	}))
	mux.HandleFunc("POST "+base+"/{id}/release", authenticated(authenticate, func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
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
		entry, e := store.Get(space.owner(p.Identity), req.PathValue("id"), target)
		if e != nil {
			return e
		}
		if input.Action == "publish" {
			if e = authorize(req, p, entry.Layout); e != nil {
				return e
			}
			if e = accepted(req, p, entry.Layout, accept); e != nil {
				return e
			}
		} else {
			if e = authorizeBinding(req, p, entry.Layout); e != nil {
				return e
			}
		}
		state, e := store.PublishAs(space.owner(space.owner(p.Identity)), space.actor(p), entry.ID, input.Action, input.Version, input.Expected)
		if e != nil {
			return e
		}
		return send(w, 200, state)
	}))
	mux.HandleFunc("POST "+base, authenticated(authenticate, func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		var input struct {
			ID       string `json:"id"`
			Expected int    `json:"expected_version"`
			Config   T      `json:"config"`
		}
		if e := decode(w, req, &input, bodyDocument); e != nil {
			return e
		}
		if prepare != nil {
			var e error
			if input.Config, e = prepare(req, p, input.Config); e != nil {
				return e
			}
		}
		if e := authorize(req, p, input.Config); e != nil {
			return e
		}
		if e := accepted(req, p, input.Config, accept); e != nil {
			return e
		}
		entry, e := store.SaveAs(space.owner(space.owner(p.Identity)), space.actor(p), input.ID, input.Expected, input.Config)
		if e != nil {
			return e
		}
		recordObject(w, entry.ID)
		return send(w, 201, map[string]any{"id": entry.ID, "version": entry.Version, "config": entry.Layout})
	}))

}

// datasetGone refuses a design whose product answered and no longer has the dataset version it is bound to; known says that it has another
// version of the dataset. It is ErrDenied to whoever asks for the design. A listing names it, as not available, to those who can do something
// about it, instead of leaving it out: one's own always, a shared one to its designers when the dataset is still one they know (reports.Held).
type datasetGone struct{ known bool }

func (datasetGone) Error() string { return r.ErrDenied.Error() }
func (datasetGone) Unwrap() error { return r.ErrDenied }

// mountDocumentRemoval lets a designer delete a design of the space with all its versions; in the shared space one that is published is
// withdrawn first, which is a publisher's, as with the reports. The binding alone is asked for, and of the platform, not of the product: a
// deletion must not wait for a product that does not answer, nor for a dataset that is no longer there.
func mountDocumentRemoval[T any](mux *http.ServeMux, base string, space docSpace, authenticate Authenticate, store *privatedocs.Store[T], bound func(r.Principal, T) error) {
	mux.HandleFunc("DELETE "+base+"/{id}", authenticated(authenticate, func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		b, e := io.ReadAll(io.LimitReader(req.Body, 1))
		if e != nil || len(b) != 0 || len(req.URL.Query()) != 0 {
			return r.ErrInvalid
		}
		entry, e := store.Get(space.owner(p.Identity), req.PathValue("id"), 1)
		if e != nil {
			return e
		}
		if e = bound(p, entry.Layout); e != nil {
			return e
		}
		if e = store.Delete(space.owner(p.Identity), entry.ID, space.team); e != nil {
			return e
		}
		return send(w, 200, map[string]any{"id": entry.ID, "state": "deleted"})
	}))
}

// accepted is accept's answer, and nil where a mount has none.
func accepted[T any](req *http.Request, p r.Principal, d T, accept func(*http.Request, r.Principal, T) error) error {
	if accept == nil {
		return nil
	}
	return accept(req, p, d)
}

// catalogView is a template's catalogue metadata as the routes answer it: every key present, last_opened empty until the template is opened.
func catalogView(c privatedocs.Catalog) map[string]any {
	if c.Collections == nil {
		c.Collections = []string{}
	}
	return map[string]any{"domain": c.Domain, "flow": c.Flow, "favourite": c.Favourite, "archived": c.Archived, "collections": c.Collections, "last_opened": c.LastOpened, "revision": c.Revision}
}
