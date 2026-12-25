package memory

import (
	"context"

	r "idp.local/reporting/reporting"
	"idp.local/reporting/reports"
)

// The reports of S28-A, under the store's mutex and by its clock, by the rules PostgreSQL keeps under its row locks (017).

type storedReport struct {
	owner    r.Identity
	versions []reports.Entry
	releases []reports.ReleaseEvent
	deleted  bool
}

func (v *storedReport) published() int {
	if n := len(v.releases); n > 0 && v.releases[n-1].Action == reports.Publish {
		return v.releases[n-1].Version
	}
	return 0
}

func (v *storedReport) release() reports.ReleaseState {
	return reports.ReleaseState{Revision: len(v.releases), PublishedVersion: v.published(), History: append([]reports.ReleaseEvent{}, v.releases...)}
}

// report finds an owner's report; the caller holds the mutex.
func (s *Store) report(ctx context.Context, owner r.Identity, id string) (*storedReport, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	v, ok := s.reports[id]
	if !ok || v.owner != owner || v.deleted {
		return nil, r.ErrNotFound
	}
	return v, nil
}

// SaveReport implements reports.Store.
func (s *Store) SaveReport(ctx context.Context, owner r.Identity, saver, id string, expected int, d reports.Document) (reports.Entry, error) {
	if e := reports.CheckSave(owner, id, expected, d); e != nil {
		return reports.Entry{}, e
	}
	kept, e := clone(d)
	if e != nil {
		return reports.Entry{}, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var v *storedReport
	if id == "" {
		if e := ctx.Err(); e != nil {
			return reports.Entry{}, e
		}
		held := 0
		for _, o := range s.reports {
			if o.owner == owner && !o.deleted {
				held++
			}
		}
		if held >= reports.MaxReports {
			return reports.Entry{}, r.ErrBudget
		}
		id, v = r.NewID(), &storedReport{owner: owner}
	} else {
		if v, e = s.report(ctx, owner, id); e != nil {
			return reports.Entry{}, e
		}
		if expected != len(v.versions) {
			return reports.Entry{}, r.ErrConflict
		}
		if len(v.versions) >= reports.MaxVersions {
			return reports.Entry{}, r.ErrBudget
		}
		if e = reports.CheckNext(v.versions[0].Report.Binding, d); e != nil {
			return reports.Entry{}, e
		}
	}
	entry := reports.Entry{ID: id, Version: len(v.versions) + 1, Report: kept, SavedBy: saver, SavedAt: s.now().UTC()}
	v.versions = append(v.versions, entry)
	if s.reports == nil {
		s.reports = map[string]*storedReport{}
	}
	s.reports[id] = v
	return copyEntry(entry)
}

func copyEntry(v reports.Entry) (reports.Entry, error) {
	d, e := clone(v.Report)
	v.Report = d
	return v, e
}

// Report implements reports.Store.
func (s *Store) Report(ctx context.Context, owner r.Identity, id string, version int) (reports.Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.report(ctx, owner, id)
	if e != nil {
		return reports.Entry{}, e
	}
	if version == 0 {
		version = len(v.versions)
	}
	if version < 1 || version > len(v.versions) {
		return reports.Entry{}, r.ErrNotFound
	}
	return copyEntry(v.versions[version-1])
}

// PublishedReport implements reports.Store.
func (s *Store) PublishedReport(ctx context.Context, owner r.Identity, id string) (reports.Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.report(ctx, owner, id)
	if e != nil {
		return reports.Entry{}, e
	}
	if v.published() == 0 {
		return reports.Entry{}, r.ErrNotFound
	}
	return copyEntry(v.versions[v.published()-1])
}

// Reports implements reports.Store.
func (s *Store) Reports(ctx context.Context, owner r.Identity, published bool) ([]reports.Summary, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if !owner.Valid() {
		return nil, r.ErrDenied
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []reports.Summary{}
	for id, v := range s.reports {
		if v.owner != owner || v.deleted || published && v.published() == 0 {
			continue
		}
		shown := v.versions[len(v.versions)-1]
		if published {
			shown = v.versions[v.published()-1]
		}
		d := shown.Report
		out = append(out, reports.Summary{ID: id, Version: shown.Version, Latest: len(v.versions), PublishedVersion: v.published(), Revision: len(v.releases), Name: d.Name, Description: d.Description, Folder: d.Folder, Binding: d.Binding, SavedAt: shown.SavedAt})
	}
	reports.SortSummaries(out)
	return out, nil
}

// ReportRelease implements reports.Store.
func (s *Store) ReportRelease(ctx context.Context, owner r.Identity, id string) (reports.ReleaseState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.report(ctx, owner, id)
	if e != nil {
		return reports.ReleaseState{}, e
	}
	return v.release(), nil
}

// ReleaseReport implements reports.Store.
func (s *Store) ReleaseReport(ctx context.Context, owner r.Identity, approver, id, action string, version, expected int) (reports.ReleaseState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.report(ctx, owner, id)
	if e != nil {
		return reports.ReleaseState{}, e
	}
	saver := func(n int) (string, error) { return v.versions[n-1].SavedBy, nil }
	if e = reports.CheckRelease(approver, action, version, expected, len(v.releases), v.published(), len(v.versions), saver); e != nil {
		return reports.ReleaseState{}, e
	}
	v.releases = append(v.releases, reports.ReleaseEvent{Revision: expected + 1, Action: action, Version: version, At: s.now().UTC()})
	return v.release(), nil
}

// DeleteReport implements reports.Store.
func (s *Store) DeleteReport(ctx context.Context, owner r.Identity, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.report(ctx, owner, id)
	if e != nil {
		return e
	}
	if v.published() != 0 {
		return r.ErrConflict
	}
	v.deleted = true
	return nil
}

var _ reports.Store = (*Store)(nil)
