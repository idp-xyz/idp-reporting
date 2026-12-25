package memory

import (
	"context"
	"slices"
	"strings"

	"idp.local/reporting/adapters/direct"
	r "idp.local/reporting/reporting"
)

// The files people keep in the platform (S31-F), under the store's mutex and by its clock, by the rules PostgreSQL keeps under its locks (020).

type storedFile struct {
	versions []direct.FileEntry
	history  []direct.FileEvent
	current  int
	deleted  bool
}

var _ direct.FileStore = (*Store)(nil)

// file finds a space's file; the caller holds the mutex.
func (s *Store) file(ctx context.Context, space r.Owner, id string) (*storedFile, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if e := direct.CheckDatasetSpace(space); e != nil {
		return nil, e
	}
	v, ok := s.files[datasetKey{space, id}]
	if !ok || v.deleted {
		return nil, r.ErrNotFound
	}
	return v, nil
}

func (v *storedFile) entry(version int) (direct.FileEntry, error) {
	if version == 0 {
		version = len(v.versions)
	}
	if version < 1 || version > len(v.versions) {
		return direct.FileEntry{}, r.ErrNotFound
	}
	out := v.versions[version-1]
	c, e := clone(out.Content)
	out.Content = c
	return out, e
}

// SaveFile implements direct.FileStore.
func (s *Store) SaveFile(ctx context.Context, space r.Owner, saver, id, name string, expected int, c direct.FileContent) (direct.FileEntry, error) {
	if e := direct.CheckFileSave(space, saver, id, name, expected, c); e != nil {
		return direct.FileEntry{}, e
	}
	kept, e := clone(c)
	if e != nil {
		return direct.FileEntry{}, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := datasetKey{space, id}
	v := s.files[key]
	if expected == 0 {
		if e := ctx.Err(); e != nil {
			return direct.FileEntry{}, e
		}
		if v != nil {
			return direct.FileEntry{}, r.ErrConflict
		}
		held := 0
		for k, o := range s.files {
			if k.space == space && !o.deleted {
				held++
			}
		}
		if held >= direct.MaxFiles {
			return direct.FileEntry{}, r.ErrBudget
		}
		v = &storedFile{}
	} else {
		if v, e = s.file(ctx, space, id); e != nil {
			return direct.FileEntry{}, e
		}
		if len(v.versions) != expected {
			return direct.FileEntry{}, r.ErrConflict
		}
		if expected >= direct.MaxFileVersions {
			return direct.FileEntry{}, r.ErrBudget
		}
	}
	v.versions = append(v.versions, direct.FileEntry{Version: expected + 1, Name: name, Rows: len(kept.Rows), SavedBy: saver, SavedAt: s.now().UTC(), Content: kept})
	if s.files == nil {
		s.files = map[datasetKey]*storedFile{}
	}
	s.files[key] = v
	return v.entry(0)
}

// File implements direct.FileStore.
func (s *Store) File(ctx context.Context, space r.Owner, id string, version int) (direct.FileEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.file(ctx, space, id)
	if e != nil {
		return direct.FileEntry{}, e
	}
	return v.entry(version)
}

// CurrentFile implements direct.FileStore.
func (s *Store) CurrentFile(ctx context.Context, space r.Owner, id string) (direct.FileEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.file(ctx, space, id)
	if e != nil {
		return direct.FileEntry{}, e
	}
	if v.current == 0 {
		return direct.FileEntry{}, r.ErrNotFound
	}
	return v.entry(v.current)
}

// FileVersions implements direct.FileStore.
func (s *Store) FileVersions(ctx context.Context, space r.Owner, id string) ([]direct.FileEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.file(ctx, space, id)
	if e != nil {
		return nil, e
	}
	out := slices.Clone(v.versions)
	for i := range out {
		out[i].Content = direct.FileContent{}
	}
	slices.Reverse(out)
	return out, nil
}

// Files implements direct.FileStore.
func (s *Store) Files(ctx context.Context, space r.Owner) ([]direct.FileSummary, error) {
	if e := direct.CheckDatasetSpace(space); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	out := []direct.FileSummary{}
	for k, v := range s.files {
		if k.space != space || v.deleted {
			continue
		}
		last := v.versions[len(v.versions)-1]
		out = append(out, direct.FileSummary{ID: k.id, Name: last.Name, Latest: last.Version, Current: v.current, Revision: len(v.history), Rows: last.Rows, SavedAt: last.SavedAt})
	}
	slices.SortFunc(out, func(a, b direct.FileSummary) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

func (v *storedFile) release() direct.FileRelease {
	return direct.FileRelease{Revision: len(v.history), Current: v.current, History: append([]direct.FileEvent{}, v.history...)}
}

// FileRelease implements direct.FileStore.
func (s *Store) FileRelease(ctx context.Context, space r.Owner, id string) (direct.FileRelease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.file(ctx, space, id)
	if e != nil {
		return direct.FileRelease{}, e
	}
	return v.release(), nil
}

// ReleaseFile implements direct.FileStore.
func (s *Store) ReleaseFile(ctx context.Context, space r.Owner, approver, id, action string, version, expected int) (direct.FileRelease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.file(ctx, space, id)
	if e != nil {
		return direct.FileRelease{}, e
	}
	current, e := direct.CheckFileRelease(approver, action, version, expected, len(v.history), len(v.versions), v.current, func(n int) (direct.FileEntry, error) { return v.versions[n-1], nil })
	if e != nil {
		return direct.FileRelease{}, e
	}
	v.current = current
	v.history = append(v.history, direct.FileEvent{Revision: expected + 1, Action: action, Version: version, At: s.now().UTC()})
	return v.release(), nil
}

func (v *storedFile) empty(version int) {
	v.versions[version-1].Content, v.versions[version-1].Emptied = direct.FileContent{}, true
}

// EmptyFileVersion implements direct.FileStore.
func (s *Store) EmptyFileVersion(ctx context.Context, space r.Owner, id string, version int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.file(ctx, space, id)
	if e != nil {
		return e
	}
	if version < 1 || version > len(v.versions) || v.versions[version-1].Emptied {
		return r.ErrNotFound
	}
	if version == v.current {
		return r.ErrConflict
	}
	v.empty(version)
	return nil
}

// DeleteFile implements direct.FileStore.
func (s *Store) DeleteFile(ctx context.Context, space r.Owner, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.file(ctx, space, id)
	if e != nil {
		return e
	}
	if v.current > 0 {
		return r.ErrConflict
	}
	for i := range v.versions {
		v.empty(i + 1)
	}
	v.deleted = true
	return nil
}
