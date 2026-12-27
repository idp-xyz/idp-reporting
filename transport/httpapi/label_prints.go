package httpapi

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"idp.local/reporting/labels"
	r "idp.local/reporting/reporting"
)

// The prints of labels (L4, docs/L4_SCOPE.md, ADR 0038): the label and its values go to PHI together, in one request, and PHI prints them on
// the printer that was named. This platform keeps nothing of it but the audit's event.

// maxPrintKey bounds the key of a print. PHI is sent a digest of it.
const maxPrintKey = 128

func (m labelRoutes) printers(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	phi, e := m.phi(p)
	if e != nil {
		return e
	}
	all, e := phi.Printers(req.Context(), p.Tenant)
	if e != nil {
		return e
	}
	return send(w, 200, map[string]any{"printers": all})
}

// prints answers what became of the latest prints of a label, whoever asked for them. It does not say who that was nor which values they had.
func (m labelRoutes) prints(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	if len(req.URL.Query()) != 0 {
		return r.ErrInvalid
	}
	id := req.PathValue("id")
	if _, e := m.Store.Label(req.Context(), r.TeamOf(p.Identity), id, 0); e != nil {
		return e
	}
	phi, e := m.phi(p)
	if e != nil {
		return e
	}
	all, e := phi.Jobs(req.Context(), p.Tenant, id)
	if e != nil {
		return e
	}
	return send(w, 200, map[string]any{"prints": all})
}

// print hands one label over. The Idempotency-Key is the caller's name for this print: when PHI did not answer nobody knows whether it has it,
// and the same request sent again is printed once.
func (m labelRoutes) print(w http.ResponseWriter, req *http.Request, p r.Principal) error {
	key, e := idem(req)
	if e != nil || key == "" || len(key) > maxPrintKey {
		return r.ErrInvalid
	}
	var input struct {
		Version int               `json:"version"`
		Values  map[string]string `json:"values"`
		Copies  int               `json:"copies"`
		Printer struct {
			Device string `json:"device"`
			Queue  string `json:"printer"`
		} `json:"printer"`
		Language string `json:"output_format"`
	}
	if e = decode(w, req, &input, bodyDefinition); e != nil {
		return e
	}
	if input.Version < 1 || input.Copies < 1 || input.Copies > labels.MaxCopies || len(input.Language) > 20 {
		return r.ErrInvalid
	}
	phi, e := m.phi(p)
	if e != nil {
		return e
	}
	id := req.PathValue("id")
	v, e := m.Store.Label(req.Context(), r.TeamOf(p.Identity), id, input.Version)
	if e != nil {
		return e
	}
	out, trial, e := m.printed(req, p, phi, v)
	if e != nil {
		return e
	}
	if trial && input.Copies != 1 {
		return r.ErrInvalid
	}
	if e = v.Template.CheckValues(input.Values); e != nil {
		return e
	}
	all, e := phi.Printers(req.Context(), p.Tenant)
	if e != nil {
		return e
	}
	printer, e := labels.Choose(all, input.Printer.Device, input.Printer.Queue, input.Language)
	if e != nil {
		return e
	}
	job, e := phi.Print(req.Context(), p.Tenant, labels.Order{
		Key: labels.PrintKey(id, r.ActorDigest(p.Identity), key), Reference: strings.TrimSpace(v.Template.Name) + " / " + strconv.Itoa(v.Version),
		Publication: out, Values: input.Values, Copies: input.Copies, Printer: printer, Language: input.Language,
	})
	if e != nil {
		return e
	}
	recordObject(w, job.ID)
	return send(w, 202, job)
}

// printed is what a print of the version hands over: what was published of it. A version that was not published yet is its designer's to try on
// paper, one copy at a time; one that was withdrawn is nobody's.
func (m labelRoutes) printed(req *http.Request, p r.Principal, phi labels.Gateway, v labels.Entry) (out labels.Publication, trial bool, err error) {
	team := r.TeamOf(p.Identity)
	state, e := m.Store.LabelRelease(req.Context(), team, v.ID)
	if e != nil {
		return out, false, e
	}
	at := slices.IndexFunc(state.Standings, func(s labels.Standing) bool { return s.Version == v.Version })
	if at >= 0 && state.Standings[at].Status() == labels.StatusPublished {
		out, e = m.Store.LabelPublication(req.Context(), team, v.ID, v.Version)
		return out, false, e
	}
	if at >= 0 && state.Standings[at].Status() == labels.StatusWithdrawn || !p.Has(r.RoleDesigner) && !p.Has(r.RolePublisher) {
		return out, false, r.ErrUnpublished
	}
	c, e := phi.Capabilities(req.Context(), p.Tenant)
	if e != nil {
		return out, false, e
	}
	out, e = labels.Convert(v.Template, c, m.images(req.Context(), p))
	return out, true, e
}
