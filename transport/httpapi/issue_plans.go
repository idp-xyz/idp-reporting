package httpapi

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"idp.local/reporting/doctemplates"
	r "idp.local/reporting/reporting"
)

// The plan of a batch of issues (S24-B, docs/S24B_SCOPE.md, docs/ADR_0025_ISSUE_OPERATIONS.md decision 8). POST /issue-plans answers the
// documents that a selection of a frozen snapshot is under a published template version, each checked as POST /issues checks the one
// document it admits, so that what cannot be issued is refused before the product reserves any number. The route is read-only: it admits
// no job, stores nothing (no audit event either: AuditAction names none for it), reserves nothing, and asks the source product only what
// POST /issues asks before it admits: the catalog of the template's binding and the snapshot's current authorization, each once. The
// client then issues the items itself, one POST /issues each, a few at a time, under its own token, its roles and its quotas of that
// moment; a batch is not a thing the server runs.

// issuePlansPath is the path of the plan of issues, as the role of a route reads it (routePath: the tenant's shared space has the same
// route under /team/, for its templates).
const issuePlansPath = "/api/reporting/v1/issue-plans"

// planSelection is the `select` of a plan, exactly one of: all (which must be true), every document of the snapshot; rows, snapshot row
// indices, for a template issued by row (a 1.x template, a form without group fields); groups, the key values of row groups, each in
// the order of the template's group fields (the empty list for a template without them), for a template issued by group.
type planSelection struct {
	All    *bool       `json:"all"`
	Rows   *[]int      `json:"rows"`
	Groups *[][]r.Cell `json:"groups"`
}

// planItem is one document of a plan's answer: the row of a template issued by row, or the key values of a group and how many rows it
// has. The key values are the caller's own data, shown to the caller who froze them, as the views of an issue show them.
type planItem struct {
	RowIndex *int      `json:"row_index,omitempty"`
	Group    *[]r.Cell `json:"group,omitempty"`
	RowCount int       `json:"row_count,omitempty"`
	// first is the document's first row in the snapshot: the answer is in the snapshot's order, whatever order the selection had.
	first int
}

// planAnswer is a plan: how many documents the selection is, the documents, in the snapshot's order, and until when the product's read lasts,
// after which none of them is issued from this snapshot (S24-C: the page shows the time that is left; whole seconds, rounded down).
type planAnswer struct {
	Total      int        `json:"total"`
	Items      []planItem `json:"items"`
	IssueUntil string     `json:"issue_until"`
}

// planItemError is the refusal of one item of a plan: the error POST /issues would answer for that document alone (its code, its status
// and, for a binding refusal, its detail), and the item's position in the selection, counted from 0: the place in the request's own
// list, or, for `all`, in the snapshot's order. An index, never a value.
type planItemError struct {
	item int
	err  error
}

func (e *planItemError) Error() string {
	return "item " + strconv.Itoa(e.item) + " of the plan: " + e.err.Error()
}
func (e *planItemError) Unwrap() error { return e.err }

// planSizeError is the refusal of a selection of more documents than a batch is (r.MaxIssueBatch): BUDGET_EXCEEDED, with the count of the
// documents selected and nothing else. The person narrows the snapshot with the catalogue's filters, or selects fewer.
type planSizeError struct{ count int }

func (e *planSizeError) Error() string {
	return "a plan of " + strconv.Itoa(e.count) + " documents, more than the " + strconv.Itoa(r.MaxIssueBatch) + " of a batch: " + r.ErrBudget.Error()
}
func (e *planSizeError) Unwrap() error { return r.ErrBudget }

// shape holds a selection to its form before anything is looked up: exactly one of the three ways, `all` true, and a list that is not
// longer than a batch and names no document twice (two equal row indices; two equal lists of key values, which are one group). What a
// list is of (rows of a template issued by row, groups of one issued by group) is judged with the template.
func (s planSelection) shape() error {
	ways := 0
	for _, given := range []bool{s.All != nil, s.Rows != nil, s.Groups != nil} {
		if given {
			ways++
		}
	}
	if ways != 1 || (s.All != nil && !*s.All) {
		return r.ErrInvalid
	}
	switch {
	case s.Rows != nil:
		if len(*s.Rows) > r.MaxIssueBatch {
			return &planSizeError{count: len(*s.Rows)}
		}
		seen := make(map[int]bool, len(*s.Rows))
		for i, row := range *s.Rows {
			if seen[row] {
				return &planItemError{item: i, err: r.ErrInvalid}
			}
			seen[row] = true
		}
	case s.Groups != nil:
		if len(*s.Groups) > r.MaxIssueBatch {
			return &planSizeError{count: len(*s.Groups)}
		}
		seen := make(map[string]bool, len(*s.Groups))
		for i, key := range *s.Groups {
			k := planKey(key)
			if seen[k] {
				return &planItemError{item: i, err: r.ErrInvalid}
			}
			seen[k] = true
		}
	}
	return nil
}

// planKey is one string for a list of key values, the length of each before it, so that no two different lists make the same string. A key
// without a value (ADR 0028) is not the empty string: it has no length.
func planKey(key []r.Cell) string {
	var b strings.Builder
	for _, c := range key {
		if v, ok := c.Value(); ok {
			b.WriteString(strconv.Itoa(len(v)))
			b.WriteByte(':')
			b.WriteString(v)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

// mountIssuePlans mounts POST /issue-plans for one space's templates (the caller's own, or the tenant's shared space under /team/, as
// POST /issues is mounted for both). The checks are POST /issues's, in its order, with its codes: the body's form; a service that can
// issue; the version exists and is the published one; the selection is of the template's kind; the template's fields, background and
// images are authorized (the one question to the product's catalog); the frozen configuration can be made; the snapshot is the caller's,
// authorized now, with its read alive, under a product that issues (Service.IssuableSnapshot: the one question about the snapshot);
// then the documents, each bound as POST /issues binds the one it admits. What POST /issues asks of the product a second time (the
// snapshot's authorization again, inside the admission) the plan does not ask: it admits nothing.
func mountIssuePlans(mux *http.ServeMux, plans string, space docSpace, service *r.Service, authenticate Authenticate, store *doctemplates.Store, authorize func(*http.Request, r.Principal, doctemplates.Document) error) {
	mux.HandleFunc("POST "+plans, authenticated(authenticate, func(w http.ResponseWriter, req *http.Request, p r.Principal) error {
		var input struct {
			TemplateID string         `json:"template_id"`
			Version    *int           `json:"version"`
			SnapshotID string         `json:"snapshot_id"`
			Select     *planSelection `json:"select"`
		}
		if e := decode(w, req, &input, bodyPlan); e != nil {
			return e
		}
		if input.Version == nil || input.Select == nil {
			return r.ErrInvalid
		}
		selection := *input.Select
		if e := selection.shape(); e != nil {
			return e
		}
		if !service.CanIssue() {
			return r.ErrUnsupported
		}
		owner := space.owner(p.Identity)
		if _, e := store.Get(owner, input.TemplateID, *input.Version); e != nil {
			return e
		}
		entry, e := store.Published(owner, input.TemplateID)
		if errors.Is(e, r.ErrNotFound) || (e == nil && entry.Version != *input.Version) {
			return r.ErrUnpublished
		}
		if e != nil {
			return e
		}
		layout := entry.Layout
		if layout.FilledIn() {
			return r.ErrUnsupported // no product numbers what somebody typed
		}
		// A template issued by group takes groups and a template issued by row takes rows; `all` is every document of either.
		byGroup := layout.Banded() && !layout.IssuedByRow()
		if (selection.Rows != nil && byGroup) || (selection.Groups != nil && !byGroup) {
			return r.ErrInvalid
		}
		if e = authorize(req, p, layout); e != nil {
			return e
		}
		// What an issue job would freeze: the plan keeps none of it, and refuses a template whose configuration an issue could not freeze.
		if frozen, e := doctemplates.Canonical(layout); e != nil {
			return e
		} else if len(frozen) < 2 || len(frozen) > r.MaxTemplateBytes {
			return r.ErrInvalid
		}
		snap, e := service.IssuableSnapshot(req.Context(), p, input.SnapshotID, byGroup)
		if e != nil {
			return e
		}
		// The template is of the snapshot's dataset: what binding any one document says first (403), said once for the plan.
		if layout.Binding.Integration != snap.Owner.Integration || layout.Binding.Dataset != snap.Query.Dataset {
			return r.ErrDenied
		}
		var items []planItem
		if byGroup {
			items, e = planGroups(req.Context(), layout, snap, selection)
		} else {
			items, e = planRows(req.Context(), layout, snap, selection)
		}
		if e != nil {
			return e
		}
		// In the snapshot's order: the rows ascending, the groups by their first row.
		sort.SliceStable(items, func(i, j int) bool { return items[i].first < items[j].first })
		until := snap.Prepared.ExpiresAt
		if snap.ExpiresAt.Before(until) {
			until = snap.ExpiresAt
		}
		return send(w, 200, planAnswer{Total: len(items), Items: items, IssueUntil: until.UTC().Truncate(time.Second).Format(time.RFC3339)})
	}))
}

// planRows is the plan of a template issued by row: the rows selected, or every row of the snapshot, each bound as POST /issues binds
// the row it admits (a 1.x template: the row's boxes, and the table of the snapshot's rows, which is the same for every row and is
// bound once, after the first row as a single issue binds it; a form without group fields: the group of the one row). The first row
// that an issue would refuse refuses the plan, with that issue's error and the row's place in the selection.
func planRows(ctx context.Context, layout doctemplates.Document, snap r.Snapshot, selection planSelection) ([]planItem, error) {
	var rows []int
	if selection.Rows != nil {
		rows = *selection.Rows
	} else {
		if len(snap.Result.Rows) > r.MaxIssueBatch {
			return nil, &planSizeError{count: len(snap.Result.Rows)}
		}
		rows = make([]int, len(snap.Result.Rows))
		for i := range rows {
			rows[i] = i
		}
	}
	// A form's rows are found among its groups, as GroupOf finds one: the groups are made once for the plan.
	var groups []doctemplates.RowGroup
	groupOf := map[int]int{}
	if layout.Banded() {
		var e error
		if groups, e = doctemplates.Groups(layout, snap); e != nil {
			return nil, e
		}
		for gi, g := range groups {
			for _, row := range g.Rows {
				groupOf[row] = gi
			}
		}
	}
	tableBound := false
	bind := func(row int) error {
		if layout.Banded() {
			if row < 0 || row >= len(snap.Result.Rows) {
				return r.ErrInvalid
			}
			gi, ok := groupOf[row]
			if !ok {
				return r.ErrIntegrity
			}
			_, _, e := doctemplates.BindGroup(layout, snap, groups[gi])
			return e
		}
		if _, e := doctemplates.Bind(layout, snap, row); e != nil {
			return e
		}
		if !tableBound {
			if _, e := doctemplates.BindTable(layout, snap); e != nil {
				return e
			}
			tableBound = true
		}
		return nil
	}
	items := make([]planItem, 0, len(rows))
	for i, row := range rows {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if e := bind(row); e != nil {
			return nil, &planItemError{item: i, err: e}
		}
		items = append(items, planItem{RowIndex: &row, first: row})
	}
	return items, nil
}

// planGroups is the plan of a template issued by group: the groups whose key values were selected, or every group of the snapshot that
// has rows (a group without rows, the whole-snapshot group of a snapshot without any, is no document to issue), each resolved and bound
// as POST /issues resolves and binds the group it admits, and frozen as an issue job would freeze it (bindIssueGroup). The first group
// that an issue would refuse refuses the plan, with that issue's error and the group's place in the selection.
func planGroups(ctx context.Context, layout doctemplates.Document, snap r.Snapshot, selection planSelection) ([]planItem, error) {
	groups, e := doctemplates.Groups(layout, snap)
	if e != nil {
		return nil, e
	}
	var picked []doctemplates.RowGroup
	resolve := func(i int) (doctemplates.RowGroup, error) { return picked[i], nil }
	count := 0
	if selection.Groups != nil {
		// By key, as GroupByKey finds one: a key of another length than the template's group fields is invalid, a key no group with
		// rows has is not found.
		fields := 0
		if layout.Group != nil {
			fields = len(layout.Group.Fields)
		}
		byKey := make(map[string]int, len(groups))
		for gi, g := range groups {
			if len(g.Rows) > 0 {
				byKey[planKey(g.Key)] = gi
			}
		}
		keys := *selection.Groups
		count = len(keys)
		resolve = func(i int) (doctemplates.RowGroup, error) {
			if len(keys[i]) != fields {
				return doctemplates.RowGroup{}, r.ErrInvalid
			}
			gi, ok := byKey[planKey(keys[i])]
			if !ok {
				return doctemplates.RowGroup{}, r.ErrNotFound
			}
			return groups[gi], nil
		}
	} else {
		for _, g := range groups {
			if len(g.Rows) > 0 {
				picked = append(picked, g)
			}
		}
		if count = len(picked); count > r.MaxIssueBatch {
			return nil, &planSizeError{count: count}
		}
	}
	items := make([]planItem, 0, count)
	for i := 0; i < count; i++ {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		group, e := resolve(i)
		if e != nil {
			return nil, &planItemError{item: i, err: e}
		}
		issued, e := bindIssueGroup(layout, snap, group)
		if e != nil {
			return nil, &planItemError{item: i, err: e}
		}
		key := issued.Key
		items = append(items, planItem{Group: &key, RowCount: len(issued.Rows), first: issued.Rows[0]})
	}
	return items, nil
}
