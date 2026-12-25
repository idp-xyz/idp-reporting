package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"idp.local/reporting/adapters/direct"
	"idp.local/reporting/internal/fixturedb"
	r "idp.local/reporting/reporting"
)

// The files people keep in the platform (S31-F, migration 020, docs/S31F_SCOPE.md), by the rules of the datasets (datasets.go): every call runs in
// the context of the tenant's shared space and carries its predicate, a creation takes an advisory lock of the space, a change locks the file's
// row, and every time is the database's clock.

var (
	fileRowSQL     = "SELECT p.latest,p.revision,p.current FROM reporting_s01.files p WHERE " + datasetSpace + " AND p.id=$5 AND p.state='active'"
	fileInsertSQL  = "INSERT INTO reporting_s01.files(tenant,issuer,subject,integration,id,latest) VALUES($1,$2,$3,$4,$5,1) ON CONFLICT DO NOTHING"
	fileCountSQL   = "SELECT count(*) FROM reporting_s01.files p WHERE " + datasetSpace + " AND p.state='active'"
	fileLatestSQL  = "UPDATE reporting_s01.files p SET latest=$6,updated_at=clock_timestamp() WHERE " + datasetSpace + " AND p.id=$5"
	fileVersionSQL = `INSERT INTO reporting_s01.file_versions(tenant,issuer,subject,integration,file_id,version,name,row_count,data,data_sha256,saved_by)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,` + fmt.Sprintf(digestOf, "$9") + `,$10) RETURNING saved_at`
	fileFrom = ` FROM reporting_s01.files p JOIN reporting_s01.file_versions v ON v.tenant=p.tenant AND v.issuer=p.issuer AND v.subject=p.subject AND v.integration=p.integration AND v.file_id=p.id
WHERE ` + datasetSpace + " AND p.state='active'"
	fileEntrySQL    = "SELECT v.version,v.name,v.row_count,v.saved_by,v.saved_at,v.data IS NULL,v.data::text,v.data_sha256" + fileFrom + " AND p.id=$5"
	fileVersionsSQL = "SELECT v.version,v.name,v.row_count,v.saved_by,v.saved_at,v.data IS NULL,NULL::text,''" + fileFrom + " AND p.id=$5 ORDER BY v.version DESC"
	fileListingSQL  = "SELECT p.id,v.name,p.latest,p.current,p.revision,v.row_count,v.saved_at" + fileFrom + ` AND v.version=p.latest ORDER BY p.id COLLATE "C"`
	fileReleaseSQL  = "INSERT INTO reporting_s01.file_releases(tenant,issuer,subject,integration,file_id,revision,action,version) VALUES($1,$2,$3,$4,$5,$6,$7,$8)"
	fileReleasedSQL = "UPDATE reporting_s01.files p SET revision=$6,current=$7,updated_at=clock_timestamp() WHERE " + datasetSpace + " AND p.id=$5"
	fileHistorySQL  = "SELECT p.revision,p.action,p.version,p.released_at FROM reporting_s01.file_releases p WHERE " + datasetSpace + " AND p.file_id=$5 ORDER BY p.revision"
	fileEmptySQL    = "UPDATE reporting_s01.file_versions p SET data=NULL WHERE " + datasetSpace + " AND p.file_id=$5 AND p.data IS NOT NULL"
	fileDeleteSQL   = "UPDATE reporting_s01.files p SET state='deleted',updated_at=clock_timestamp() WHERE " + datasetSpace + " AND p.id=$5"
)

var _ direct.FileStore = (*Store)(nil)

type fileRow struct{ latest, revision, current int }

func scanFile(row scanner) (fileRow, error) {
	var v fileRow
	e := row.Scan(&v.latest, &v.revision, &v.current)
	if errors.Is(e, pgx.ErrNoRows) {
		e = r.ErrNotFound
	}
	return v, e
}

// scanFileEntry reads one version, with the content that was saved when the statement asks for it.
func scanFileEntry(row scanner, whole bool) (direct.FileEntry, error) {
	var out direct.FileEntry
	var b []byte
	var digest string
	if e := row.Scan(&out.Version, &out.Name, &out.Rows, &out.SavedBy, &out.SavedAt, &out.Emptied, &b, &digest); e != nil {
		if errors.Is(e, pgx.ErrNoRows) {
			e = r.ErrNotFound
		}
		return direct.FileEntry{}, e
	}
	out.SavedAt = out.SavedAt.UTC()
	if !whole || out.Emptied {
		return out, nil
	}
	if e := fixturedb.Decode(b, digest, &out.Content); e != nil || len(out.Content.Rows) != out.Rows {
		return direct.FileEntry{}, r.ErrIntegrity
	}
	return out, nil
}

// SaveFile implements direct.FileStore.
func (s *Store) SaveFile(ctx context.Context, space r.Owner, saver, id, name string, expected int, c direct.FileContent) (direct.FileEntry, error) {
	if e := direct.CheckFileSave(space, saver, id, name, expected, c); e != nil {
		return direct.FileEntry{}, e
	}
	b, e := json.Marshal(c)
	if e != nil {
		return direct.FileEntry{}, e
	}
	entry := direct.FileEntry{Version: expected + 1, Name: name, Rows: len(c.Rows), SavedBy: saver}
	if e = json.Unmarshal(b, &entry.Content); e != nil {
		return direct.FileEntry{}, e
	}
	e = s.inSpace(ctx, space, func(tx pgx.Tx, at func(...any) []any) error {
		if expected == 0 {
			if _, err := tx.Exec(ctx, admitLockSQL, "files:"+datasetLockKey(space)); err != nil {
				return err
			}
			made, err := tx.Exec(ctx, fileInsertSQL, at(id)...)
			if err != nil {
				return err
			}
			if made.RowsAffected() == 0 {
				return r.ErrConflict
			}
			var held int
			if err = tx.QueryRow(ctx, fileCountSQL, at()...).Scan(&held); err != nil {
				return err
			}
			if held > direct.MaxFiles {
				return r.ErrBudget
			}
		} else {
			v, err := scanFile(tx.QueryRow(ctx, fileRowSQL+" FOR UPDATE", at(id)...))
			if err != nil {
				return err
			}
			if v.latest != expected {
				return r.ErrConflict
			}
			if v.latest >= direct.MaxFileVersions {
				return r.ErrBudget
			}
			if _, err = tx.Exec(ctx, fileLatestSQL, at(id, entry.Version)...); err != nil {
				return err
			}
		}
		return tx.QueryRow(ctx, fileVersionSQL, at(id, entry.Version, name, entry.Rows, b, saver)...).Scan(&entry.SavedAt)
	})
	if e != nil {
		return direct.FileEntry{}, e
	}
	entry.SavedAt = entry.SavedAt.UTC()
	return entry, nil
}

func (s *Store) fileEntry(ctx context.Context, space r.Owner, which string, args ...any) (direct.FileEntry, error) {
	var out direct.FileEntry
	e := s.inSpace(ctx, space, func(tx pgx.Tx, at func(...any) []any) error {
		var err error
		out, err = scanFileEntry(tx.QueryRow(ctx, fileEntrySQL+which, at(args...)...), true)
		return err
	})
	if e != nil {
		return direct.FileEntry{}, e
	}
	return out, nil
}

// File implements direct.FileStore.
func (s *Store) File(ctx context.Context, space r.Owner, id string, version int) (direct.FileEntry, error) {
	if version < 0 || version > direct.MaxFileVersions {
		return direct.FileEntry{}, r.ErrNotFound
	}
	return s.fileEntry(ctx, space, " AND v.version=CASE $6::int WHEN 0 THEN p.latest ELSE $6::int END", id, version)
}

// CurrentFile implements direct.FileStore.
func (s *Store) CurrentFile(ctx context.Context, space r.Owner, id string) (direct.FileEntry, error) {
	return s.fileEntry(ctx, space, " AND v.version=p.current", id)
}

// FileVersions implements direct.FileStore.
func (s *Store) FileVersions(ctx context.Context, space r.Owner, id string) ([]direct.FileEntry, error) {
	out := []direct.FileEntry{}
	e := s.inSpace(ctx, space, func(tx pgx.Tx, at func(...any) []any) error {
		rows, err := tx.Query(ctx, fileVersionsSQL, at(id)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			v, err := scanFileEntry(rows, false)
			if err != nil {
				return err
			}
			out = append(out, v)
		}
		if err = rows.Err(); err == nil && len(out) == 0 { // every file has a version
			err = r.ErrNotFound
		}
		return err
	})
	if e != nil {
		return nil, e
	}
	return out, nil
}

// Files implements direct.FileStore.
func (s *Store) Files(ctx context.Context, space r.Owner) ([]direct.FileSummary, error) {
	out := []direct.FileSummary{}
	e := s.inSpace(ctx, space, func(tx pgx.Tx, at func(...any) []any) error {
		rows, err := tx.Query(ctx, fileListingSQL, at()...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v direct.FileSummary
			if err = rows.Scan(&v.ID, &v.Name, &v.Latest, &v.Current, &v.Revision, &v.Rows, &v.SavedAt); err != nil {
				return err
			}
			v.SavedAt = v.SavedAt.UTC()
			out = append(out, v)
		}
		return rows.Err()
	})
	if e != nil {
		return nil, e
	}
	return out, nil
}

// fileReleaseOf is the state of a file whose row the transaction holds.
func fileReleaseOf(ctx context.Context, tx pgx.Tx, args []any, v fileRow) (direct.FileRelease, error) {
	out := direct.FileRelease{Revision: v.revision, Current: v.current, History: []direct.FileEvent{}}
	rows, e := tx.Query(ctx, fileHistorySQL, args...)
	if e != nil {
		return out, e
	}
	defer rows.Close()
	for rows.Next() {
		var h direct.FileEvent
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
	if left, ok := direct.ReplayFileEvents(out.History); !ok || len(out.History) != v.revision || left != v.current {
		return direct.FileRelease{}, r.ErrIntegrity
	}
	return out, nil
}

// FileRelease implements direct.FileStore.
func (s *Store) FileRelease(ctx context.Context, space r.Owner, id string) (direct.FileRelease, error) {
	var out direct.FileRelease
	e := s.inSpace(ctx, space, func(tx pgx.Tx, at func(...any) []any) error {
		v, err := scanFile(tx.QueryRow(ctx, fileRowSQL+" FOR SHARE", at(id)...))
		if err != nil {
			return err
		}
		out, err = fileReleaseOf(ctx, tx, at(id), v)
		return err
	})
	if e != nil {
		return direct.FileRelease{}, e
	}
	return out, nil
}

// ReleaseFile implements direct.FileStore.
func (s *Store) ReleaseFile(ctx context.Context, space r.Owner, approver, id, action string, version, expected int) (direct.FileRelease, error) {
	var out direct.FileRelease
	e := s.inSpace(ctx, space, func(tx pgx.Tx, at func(...any) []any) error {
		v, err := scanFile(tx.QueryRow(ctx, fileRowSQL+" FOR UPDATE", at(id)...))
		if err != nil {
			return err
		}
		current, err := direct.CheckFileRelease(approver, action, version, expected, v.revision, v.latest, v.current, func(n int) (direct.FileEntry, error) {
			return scanFileEntry(tx.QueryRow(ctx, fileEntrySQL+" AND v.version=$6", at(id, n)...), true)
		})
		if err != nil {
			return err
		}
		v.revision, v.current = expected+1, current
		if _, err = tx.Exec(ctx, fileReleaseSQL, at(id, v.revision, action, version)...); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, fileReleasedSQL, at(id, v.revision, v.current)...); err != nil {
			return err
		}
		out, err = fileReleaseOf(ctx, tx, at(id), v)
		return err
	})
	if e != nil {
		return direct.FileRelease{}, e
	}
	return out, nil
}

// EmptyFileVersion implements direct.FileStore.
func (s *Store) EmptyFileVersion(ctx context.Context, space r.Owner, id string, version int) error {
	return s.inSpace(ctx, space, func(tx pgx.Tx, at func(...any) []any) error {
		v, err := scanFile(tx.QueryRow(ctx, fileRowSQL+" FOR UPDATE", at(id)...))
		if err != nil {
			return err
		}
		if version < 1 || version > v.latest {
			return r.ErrNotFound
		}
		if version == v.current {
			return r.ErrConflict
		}
		done, err := tx.Exec(ctx, fileEmptySQL+" AND p.version=$6", at(id, version)...)
		if err == nil && done.RowsAffected() == 0 {
			err = r.ErrNotFound
		}
		return err
	})
}

// DeleteFile implements direct.FileStore.
func (s *Store) DeleteFile(ctx context.Context, space r.Owner, id string) error {
	return s.inSpace(ctx, space, func(tx pgx.Tx, at func(...any) []any) error {
		v, err := scanFile(tx.QueryRow(ctx, fileRowSQL+" FOR UPDATE", at(id)...))
		if err != nil {
			return err
		}
		if v.current > 0 {
			return r.ErrConflict
		}
		if _, err = tx.Exec(ctx, fileEmptySQL, at(id)...); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, fileDeleteSQL, at(id)...)
		return err
	})
}
