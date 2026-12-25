package memory

import (
	"context"
	"slices"
	"strings"

	"idp.local/reporting/adapters/direct"
	r "idp.local/reporting/reporting"
)

// The datasets made in the platform (S31-B), under the store's mutex and by its clock, by the rules PostgreSQL keeps under its locks (019).

type datasetKey struct {
	space r.Owner
	id    string
}

type storedDataset struct {
	versions  []direct.DatasetEntry
	history   []direct.DatasetEvent
	published []int
	deleted   bool
}

var _ direct.DatasetStore = (*Store)(nil)

func copyDataset(v direct.DatasetEntry) (direct.DatasetEntry, error) {
	d, e := clone(v.Definition)
	v.Definition = d
	return v, e
}

// dataset finds a space's dataset; the caller holds the mutex.
func (s *Store) dataset(ctx context.Context, space r.Owner, id string) (*storedDataset, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if e := direct.CheckDatasetSpace(space); e != nil {
		return nil, e
	}
	v, ok := s.datasets[datasetKey{space, id}]
	if !ok || v.deleted {
		return nil, r.ErrNotFound
	}
	return v, nil
}

// SaveDataset implements direct.DatasetStore.
func (s *Store) SaveDataset(ctx context.Context, space r.Owner, saver string, expected int, d direct.Definition) (direct.DatasetEntry, error) {
	if e := direct.CheckDatasetSave(space, saver, expected, d); e != nil {
		return direct.DatasetEntry{}, e
	}
	kept, e := clone(d)
	if e != nil {
		return direct.DatasetEntry{}, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := datasetKey{space, d.ID}
	v := s.datasets[key]
	if expected == 0 {
		if e := ctx.Err(); e != nil {
			return direct.DatasetEntry{}, e
		}
		if v != nil {
			return direct.DatasetEntry{}, r.ErrConflict
		}
		held := 0
		for k, o := range s.datasets {
			if k.space == space && !o.deleted {
				held++
			}
		}
		if held >= direct.MaxStoredDatasets {
			return direct.DatasetEntry{}, r.ErrBudget
		}
		v = &storedDataset{published: []int{}}
	} else {
		if v, e = s.dataset(ctx, space, d.ID); e != nil {
			return direct.DatasetEntry{}, e
		}
		if len(v.versions) != expected {
			return direct.DatasetEntry{}, r.ErrConflict
		}
		if expected >= direct.MaxDatasetVersions {
			return direct.DatasetEntry{}, r.ErrBudget
		}
	}
	entry := direct.DatasetEntry{Version: expected + 1, Definition: kept, SavedBy: saver, SavedAt: s.now().UTC()}
	v.versions = append(v.versions, entry)
	if s.datasets == nil {
		s.datasets = map[datasetKey]*storedDataset{}
	}
	s.datasets[key] = v
	return copyDataset(entry)
}

// Dataset implements direct.DatasetStore.
func (s *Store) Dataset(ctx context.Context, space r.Owner, id string, version int) (direct.DatasetEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.dataset(ctx, space, id)
	if e != nil {
		return direct.DatasetEntry{}, e
	}
	if version == 0 {
		version = len(v.versions)
	}
	if version < 1 || version > len(v.versions) {
		return direct.DatasetEntry{}, r.ErrNotFound
	}
	return copyDataset(v.versions[version-1])
}

// Datasets implements direct.DatasetStore.
func (s *Store) Datasets(ctx context.Context, space r.Owner) ([]direct.DatasetSummary, error) {
	if e := direct.CheckDatasetSpace(space); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	out := []direct.DatasetSummary{}
	for k, v := range s.datasets {
		if k.space != space || v.deleted {
			continue
		}
		last := v.versions[len(v.versions)-1]
		out = append(out, direct.DatasetSummary{ID: k.id, Name: last.Definition.Name, Description: last.Definition.Description, Latest: last.Version, Published: append([]int{}, v.published...), Revision: len(v.history), SavedAt: last.SavedAt})
	}
	slices.SortFunc(out, func(a, b direct.DatasetSummary) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

func (v *storedDataset) release() direct.DatasetRelease {
	return direct.DatasetRelease{Revision: len(v.history), Published: append([]int{}, v.published...), History: append([]direct.DatasetEvent{}, v.history...)}
}

// DatasetRelease implements direct.DatasetStore.
func (s *Store) DatasetRelease(ctx context.Context, space r.Owner, id string) (direct.DatasetRelease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.dataset(ctx, space, id)
	if e != nil {
		return direct.DatasetRelease{}, e
	}
	return v.release(), nil
}

// ReleaseDataset implements direct.DatasetStore.
func (s *Store) ReleaseDataset(ctx context.Context, space r.Owner, approver, id, action string, version, expected int) (direct.DatasetRelease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.dataset(ctx, space, id)
	if e != nil {
		return direct.DatasetRelease{}, e
	}
	published, e := direct.CheckDatasetRelease(approver, action, version, expected, len(v.history), len(v.versions), v.published, func(n int) (string, error) { return v.versions[n-1].SavedBy, nil })
	if e != nil {
		return direct.DatasetRelease{}, e
	}
	if action == direct.Publish {
		held := 0
		for k, o := range s.datasets {
			if k.space == space {
				held += len(o.published)
			}
		}
		if held >= direct.MaxDatasets {
			return direct.DatasetRelease{}, r.ErrBudget
		}
	}
	v.published = published
	v.history = append(v.history, direct.DatasetEvent{Revision: expected + 1, Action: action, Version: version, At: s.now().UTC()})
	return v.release(), nil
}

// DeleteDataset implements direct.DatasetStore.
func (s *Store) DeleteDataset(ctx context.Context, space r.Owner, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.dataset(ctx, space, id)
	if e != nil {
		return e
	}
	if len(v.published) > 0 {
		return r.ErrConflict
	}
	v.deleted = true
	return nil
}

// PublishedDatasets implements direct.DatasetStore.
func (s *Store) PublishedDatasets(ctx context.Context, space r.Owner) ([]direct.Published, error) {
	if e := direct.CheckDatasetSpace(space); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	var ids []string
	for k := range s.datasets {
		if k.space == space {
			ids = append(ids, k.id)
		}
	}
	slices.Sort(ids)
	out := []direct.Published{}
	for _, id := range ids {
		v := s.datasets[datasetKey{space, id}]
		for _, n := range v.published {
			entry, e := copyDataset(v.versions[n-1])
			if e != nil {
				return nil, e
			}
			out = append(out, direct.Published{Version: direct.VersionName(n), Definition: entry.Definition})
		}
	}
	return out, nil
}
