package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"idp.local/reporting/adapters/direct"
	"idp.local/reporting/internal/fixturedb"
	r "idp.local/reporting/reporting"
)

// The datasets made in the platform (S31-B, migration 019, docs/S31B_SCOPE.md). Every call runs in the context of the tenant's shared space
// and carries its predicate. A creation and a publication take the space's advisory lock, so that two of them count one after the other; a
// change locks the dataset's row. Every time is the database's clock.

// datasetSpace is the predicate of a space ($1..$4).
const datasetSpace = "p.tenant=$1 AND p.issuer=$2 AND p.subject=$3 AND p.integration=$4"

var (
	datasetRowSQL     = "SELECT p.latest,p.revision,p.published::int4[] FROM reporting_s01.datasets p WHERE " + datasetSpace + " AND p.id=$5 AND p.state='active'"
	datasetInsertSQL  = "INSERT INTO reporting_s01.datasets(tenant,issuer,subject,integration,id,latest) VALUES($1,$2,$3,$4,$5,1) ON CONFLICT DO NOTHING"
	datasetCountSQL   = "SELECT count(*) FROM reporting_s01.datasets p WHERE " + datasetSpace + " AND p.state='active'"
	datasetHeldSQL    = "SELECT coalesce(sum(cardinality(p.published)),0) FROM reporting_s01.datasets p WHERE " + datasetSpace
	datasetLatestSQL  = "UPDATE reporting_s01.datasets p SET latest=$6,updated_at=clock_timestamp() WHERE " + datasetSpace + " AND p.id=$5"
	datasetVersionSQL = `INSERT INTO reporting_s01.dataset_versions(tenant,issuer,subject,integration,dataset_id,version,name,description,data,data_sha256,saved_by)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,` + fmt.Sprintf(digestOf, "$9") + `,$10) RETURNING saved_at`
	datasetEntrySQL = `SELECT v.dataset_id,v.version,v.data::text,v.data_sha256,v.saved_by,v.saved_at,v.name,v.description
FROM reporting_s01.datasets p JOIN reporting_s01.dataset_versions v ON v.tenant=p.tenant AND v.issuer=p.issuer AND v.subject=p.subject AND v.integration=p.integration AND v.dataset_id=p.id
WHERE ` + datasetSpace + " AND p.state='active'"
	datasetListingSQL = `SELECT p.id,v.name,v.description,p.latest,p.published::int4[],p.revision,v.saved_at
FROM reporting_s01.datasets p JOIN reporting_s01.dataset_versions v ON v.tenant=p.tenant AND v.issuer=p.issuer AND v.subject=p.subject AND v.integration=p.integration AND v.dataset_id=p.id AND v.version=p.latest
WHERE ` + datasetSpace + ` AND p.state='active' ORDER BY p.id COLLATE "C"`
	datasetSaverSQL    = "SELECT p.saved_by FROM reporting_s01.dataset_versions p WHERE " + datasetSpace + " AND p.dataset_id=$5 AND p.version=$6"
	datasetReleaseSQL  = "INSERT INTO reporting_s01.dataset_releases(tenant,issuer,subject,integration,dataset_id,revision,action,version) VALUES($1,$2,$3,$4,$5,$6,$7,$8)"
	datasetReleasedSQL = "UPDATE reporting_s01.datasets p SET revision=$6,published=$7::int4[],updated_at=clock_timestamp() WHERE " + datasetSpace + " AND p.id=$5"
	datasetHistorySQL  = "SELECT p.revision,p.action,p.version,p.released_at FROM reporting_s01.dataset_releases p WHERE " + datasetSpace + " AND p.dataset_id=$5 ORDER BY p.revision"
	datasetDeleteSQL   = "UPDATE reporting_s01.datasets p SET state='deleted',updated_at=clock_timestamp() WHERE " + datasetSpace + " AND p.id=$5"
)

var _ direct.DatasetStore = (*Store)(nil)

type datasetRow struct {
	latest, revision int
	published        []int
}

func ints(v []int32) []int {
	out := make([]int, len(v))
	for i, n := range v {
		out[i] = int(n)
	}
	return out
}

func scanDataset(row scanner) (datasetRow, error) {
	var v datasetRow
	var published []int32
	e := row.Scan(&v.latest, &v.revision, &published)
	if errors.Is(e, pgx.ErrNoRows) {
		e = r.ErrNotFound
	}
	v.published = ints(published)
	return v, e
}

// inSpace runs fn in a transaction of the space; at are the first arguments of its statements, args after them.
func (s *Store) inSpace(ctx context.Context, space r.Owner, fn func(tx pgx.Tx, at func(...any) []any) error) error {
	if e := direct.CheckDatasetSpace(space); e != nil {
		return e
	}
	i := space.Identity
	return asIdentity(ctx, s.pool, i, func(tx pgx.Tx) error {
		return fn(tx, func(args ...any) []any {
			return append([]any{i.Tenant, i.Issuer, i.Subject, space.Integration}, args...)
		})
	})
}

// datasetLockKey is the advisory lock of a space's creations and publications.
func datasetLockKey(o r.Owner) string {
	i := o.Identity
	return fmt.Sprintf("reporting.datasets:%d:%s:%d:%s:%d:%s", len(i.Tenant), i.Tenant, len(i.Issuer), i.Issuer, len(o.Integration), o.Integration)
}

// scanDatasetEntry reads one version: the definition that was saved, and what a listing says of it is what it says itself.
func scanDatasetEntry(row scanner) (direct.DatasetEntry, error) {
	var out direct.DatasetEntry
	var b []byte
	var id, digest, name, description string
	if e := row.Scan(&id, &out.Version, &b, &digest, &out.SavedBy, &out.SavedAt, &name, &description); e != nil {
		if errors.Is(e, pgx.ErrNoRows) {
			e = r.ErrNotFound
		}
		return direct.DatasetEntry{}, e
	}
	if e := fixturedb.Decode(b, digest, &out.Definition); e != nil {
		return direct.DatasetEntry{}, r.ErrIntegrity
	}
	if d := out.Definition; d.ID != id || d.Name != name || d.Description != description {
		return direct.DatasetEntry{}, r.ErrIntegrity
	}
	out.SavedAt = out.SavedAt.UTC()
	return out, nil
}

// SaveDataset implements direct.DatasetStore.
func (s *Store) SaveDataset(ctx context.Context, space r.Owner, saver string, expected int, d direct.Definition) (direct.DatasetEntry, error) {
	if e := direct.CheckDatasetSave(space, saver, expected, d); e != nil {
		return direct.DatasetEntry{}, e
	}
	b, e := json.Marshal(d)
	if e != nil {
		return direct.DatasetEntry{}, e
	}
	entry := direct.DatasetEntry{Version: expected + 1, SavedBy: saver}
	if e = json.Unmarshal(b, &entry.Definition); e != nil {
		return direct.DatasetEntry{}, e
	}
	e = s.inSpace(ctx, space, func(tx pgx.Tx, at func(...any) []any) error {
		if expected == 0 {
			if _, err := tx.Exec(ctx, admitLockSQL, datasetLockKey(space)); err != nil {
				return err
			}
			// A taken id is said to be taken also when there is no room for another dataset.
			made, err := tx.Exec(ctx, datasetInsertSQL, at(d.ID)...)
			if err != nil {
				return err
			}
			if made.RowsAffected() == 0 {
				return r.ErrConflict
			}
			var held int
			if err = tx.QueryRow(ctx, datasetCountSQL, at()...).Scan(&held); err != nil {
				return err
			}
			if held > direct.MaxStoredDatasets {
				return r.ErrBudget
			}
		} else {
			v, err := scanDataset(tx.QueryRow(ctx, datasetRowSQL+" FOR UPDATE", at(d.ID)...))
			if err != nil {
				return err
			}
			if v.latest != expected {
				return r.ErrConflict
			}
			if v.latest >= direct.MaxDatasetVersions {
				return r.ErrBudget
			}
			if _, err = tx.Exec(ctx, datasetLatestSQL, at(d.ID, entry.Version)...); err != nil {
				return err
			}
		}
		return tx.QueryRow(ctx, datasetVersionSQL, at(d.ID, entry.Version, d.Name, d.Description, b, saver)...).Scan(&entry.SavedAt)
	})
	if e != nil {
		return direct.DatasetEntry{}, e
	}
	entry.SavedAt = entry.SavedAt.UTC()
	return entry, nil
}

// Dataset implements direct.DatasetStore.
func (s *Store) Dataset(ctx context.Context, space r.Owner, id string, version int) (direct.DatasetEntry, error) {
	if version < 0 || version > direct.MaxDatasetVersions {
		return direct.DatasetEntry{}, r.ErrNotFound
	}
	var out direct.DatasetEntry
	e := s.inSpace(ctx, space, func(tx pgx.Tx, at func(...any) []any) error {
		var err error
		out, err = scanDatasetEntry(tx.QueryRow(ctx, datasetEntrySQL+" AND p.id=$5 AND v.version=CASE $6::int WHEN 0 THEN p.latest ELSE $6::int END", at(id, version)...))
		return err
	})
	if e != nil {
		return direct.DatasetEntry{}, e
	}
	return out, nil
}

// Datasets implements direct.DatasetStore. It reads no definition: what it says of a version stands beside it, and is held to it when it is
// read.
func (s *Store) Datasets(ctx context.Context, space r.Owner) ([]direct.DatasetSummary, error) {
	out := []direct.DatasetSummary{}
	e := s.inSpace(ctx, space, func(tx pgx.Tx, at func(...any) []any) error {
		rows, err := tx.Query(ctx, datasetListingSQL, at()...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v direct.DatasetSummary
			var published []int32
			if err = rows.Scan(&v.ID, &v.Name, &v.Description, &v.Latest, &published, &v.Revision, &v.SavedAt); err != nil {
				return err
			}
			v.Published, v.SavedAt = ints(published), v.SavedAt.UTC()
			out = append(out, v)
		}
		return rows.Err()
	})
	if e != nil {
		return nil, e
	}
	return out, nil
}

// datasetReleaseOf is the state of a dataset whose row the transaction holds.
func datasetReleaseOf(ctx context.Context, tx pgx.Tx, args []any, v datasetRow) (direct.DatasetRelease, error) {
	out := direct.DatasetRelease{Revision: v.revision, Published: v.published, History: []direct.DatasetEvent{}}
	rows, e := tx.Query(ctx, datasetHistorySQL, args...)
	if e != nil {
		return out, e
	}
	defer rows.Close()
	for rows.Next() {
		var h direct.DatasetEvent
		if e = rows.Scan(&h.Revision, &h.Action, &h.Version, &h.At); e != nil {
			return out, e
		}
		h.At = h.At.UTC()
		out.History = append(out.History, h)
	}
	if e = rows.Err(); e != nil {
		return out, e
	}
	// The row says what its releases say.
	if left, ok := direct.ReplayDatasetEvents(out.History); !ok || len(out.History) != v.revision || !slices.Equal(left, v.published) {
		return direct.DatasetRelease{}, r.ErrIntegrity
	}
	return out, nil
}

// DatasetRelease implements direct.DatasetStore.
func (s *Store) DatasetRelease(ctx context.Context, space r.Owner, id string) (direct.DatasetRelease, error) {
	var out direct.DatasetRelease
	e := s.inSpace(ctx, space, func(tx pgx.Tx, at func(...any) []any) error {
		// The row is held for the reading, so that a release in between is not half seen.
		v, err := scanDataset(tx.QueryRow(ctx, datasetRowSQL+" FOR SHARE", at(id)...))
		if err != nil {
			return err
		}
		out, err = datasetReleaseOf(ctx, tx, at(id), v)
		return err
	})
	if e != nil {
		return direct.DatasetRelease{}, e
	}
	return out, nil
}

// ReleaseDataset implements direct.DatasetStore.
func (s *Store) ReleaseDataset(ctx context.Context, space r.Owner, approver, id, action string, version, expected int) (direct.DatasetRelease, error) {
	var out direct.DatasetRelease
	e := s.inSpace(ctx, space, func(tx pgx.Tx, at func(...any) []any) error {
		if action == direct.Publish {
			if _, err := tx.Exec(ctx, admitLockSQL, datasetLockKey(space)); err != nil {
				return err
			}
		}
		v, err := scanDataset(tx.QueryRow(ctx, datasetRowSQL+" FOR UPDATE", at(id)...))
		if err != nil {
			return err
		}
		saver := func(n int) (string, error) {
			var by string
			err := tx.QueryRow(ctx, datasetSaverSQL, at(id, n)...).Scan(&by)
			return by, err
		}
		published, err := direct.CheckDatasetRelease(approver, action, version, expected, v.revision, v.latest, v.published, saver)
		if err != nil {
			return err
		}
		if action == direct.Publish {
			var held int
			if err = tx.QueryRow(ctx, datasetHeldSQL, at()...).Scan(&held); err != nil {
				return err
			}
			if held >= direct.MaxDatasets {
				return r.ErrBudget
			}
		}
		v.revision, v.published = expected+1, published
		if _, err = tx.Exec(ctx, datasetReleaseSQL, at(id, v.revision, action, version)...); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, datasetReleasedSQL, at(id, v.revision, v.published)...); err != nil {
			return err
		}
		out, err = datasetReleaseOf(ctx, tx, at(id), v)
		return err
	})
	if e != nil {
		return direct.DatasetRelease{}, e
	}
	return out, nil
}

// DeleteDataset implements direct.DatasetStore.
func (s *Store) DeleteDataset(ctx context.Context, space r.Owner, id string) error {
	return s.inSpace(ctx, space, func(tx pgx.Tx, at func(...any) []any) error {
		v, err := scanDataset(tx.QueryRow(ctx, datasetRowSQL+" FOR UPDATE", at(id)...))
		if err != nil {
			return err
		}
		if len(v.published) > 0 {
			return r.ErrConflict
		}
		_, err = tx.Exec(ctx, datasetDeleteSQL, at(id)...)
		return err
	})
}

// PublishedDatasets implements direct.DatasetStore.
func (s *Store) PublishedDatasets(ctx context.Context, space r.Owner) ([]direct.Published, error) {
	out := []direct.Published{}
	e := s.inSpace(ctx, space, func(tx pgx.Tx, at func(...any) []any) error {
		rows, err := tx.Query(ctx, datasetEntrySQL+` AND v.version = ANY(p.published) ORDER BY p.id COLLATE "C", v.version`, at()...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			v, err := scanDatasetEntry(rows)
			if err != nil {
				return err
			}
			out = append(out, direct.Published{Version: direct.VersionName(v.Version), Definition: v.Definition})
		}
		return rows.Err()
	})
	if e != nil {
		return nil, e
	}
	return out, nil
}
