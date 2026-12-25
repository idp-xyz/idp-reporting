package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"idp.local/reporting/internal/fixturedb"
	"idp.local/reporting/layouts"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/reports"
)

// The reports of S28-A (migration 017, docs/S28A_SCOPE.md). Every call runs in the context of the space's owner and carries its predicate. A
// change locks the report's row first, so that two changes of one report follow each other; a creation takes the space's advisory lock, so
// that two creations count and insert one after the other. Every time is the database's clock.

// reportSpace is the predicate of the owner ($1..$3).
const reportSpace = "p.tenant=$1 AND p.issuer=$2 AND p.subject=$3 AND p.state='active'"

var (
	reportRowSQL  = "SELECT p.integration,p.dataset_id,p.latest,p.revision,p.published FROM reporting_s01.reports p WHERE " + reportSpace + " AND p.id=$4"
	reportLockSQL = reportRowSQL + " FOR UPDATE"
	// reportEntrySQL is one version: $5 when it is positive, the latest for 0, the published one for -1.
	reportEntrySQL = `SELECT v.version,v.data::text,v.data_sha256,v.saved_by,v.saved_at,v.name,v.folder,v.description,p.integration,p.dataset_id,v.dataset_version
FROM reporting_s01.reports p JOIN reporting_s01.report_versions v ON v.report_id=p.id AND v.version=CASE $5::int WHEN 0 THEN p.latest WHEN -1 THEN p.published ELSE $5::int END
WHERE ` + reportSpace + " AND p.id=$4"
	reportListingSQL = `SELECT p.id,v.version,p.latest,p.published,p.revision,v.name,v.description,v.folder,p.integration,p.dataset_id,v.dataset_version,v.saved_at
FROM reporting_s01.reports p JOIN reporting_s01.report_versions v ON v.report_id=p.id AND v.version=CASE WHEN $4 THEN p.published ELSE p.latest END
WHERE ` + reportSpace
	reportCountSQL   = "SELECT count(*) FROM reporting_s01.reports p WHERE " + reportSpace
	reportInsertSQL  = "INSERT INTO reporting_s01.reports(tenant,issuer,subject,id,integration,dataset_id,latest) VALUES($1,$2,$3,$4,$5,$6,1)"
	reportVersionSQL = `INSERT INTO reporting_s01.report_versions(tenant,issuer,subject,report_id,version,name,folder,description,dataset_version,data,data_sha256,saved_by)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,` + fmt.Sprintf(digestOf, "$10") + `,$11) RETURNING saved_at`
	reportLatestSQL   = "UPDATE reporting_s01.reports p SET latest=$5,updated_at=clock_timestamp() WHERE " + reportSpace + " AND p.id=$4"
	reportSaverSQL    = "SELECT saved_by FROM reporting_s01.report_versions WHERE tenant=$1 AND issuer=$2 AND subject=$3 AND report_id=$4 AND version=$5"
	reportReleaseSQL  = "INSERT INTO reporting_s01.report_releases(tenant,issuer,subject,report_id,revision,action,version) VALUES($1,$2,$3,$4,$5,$6,$7)"
	reportReleasedSQL = "UPDATE reporting_s01.reports p SET revision=$5,published=$6,updated_at=clock_timestamp() WHERE " + reportSpace + " AND p.id=$4"
	reportHistorySQL  = "SELECT revision,action,version,released_at FROM reporting_s01.report_releases WHERE tenant=$1 AND issuer=$2 AND subject=$3 AND report_id=$4 ORDER BY revision"
	reportDeleteSQL   = "UPDATE reporting_s01.reports p SET state='deleted',updated_at=clock_timestamp() WHERE " + reportSpace + " AND p.id=$4"
)

type reportRow struct {
	binding                     layouts.Binding
	latest, revision, published int
}

func scanReport(row scanner) (reportRow, error) {
	var v reportRow
	e := row.Scan(&v.binding.Integration, &v.binding.Dataset.ID, &v.latest, &v.revision, &v.published)
	if errors.Is(e, pgx.ErrNoRows) {
		e = r.ErrNotFound
	}
	return v, e
}

// reportLockKey is the advisory lock of a space's creations.
func reportLockKey(i r.Identity) string {
	return fmt.Sprintf("reporting.reports:%d:%s:%d:%s:%d:%s", len(i.Tenant), i.Tenant, len(i.Issuer), i.Issuer, len(i.Subject), i.Subject)
}

// SaveReport implements reports.Store.
func (s *Store) SaveReport(ctx context.Context, owner r.Identity, saver, id string, expected int, d reports.Document) (reports.Entry, error) {
	if e := reports.CheckSave(owner, id, expected, d); e != nil {
		return reports.Entry{}, e
	}
	b, e := json.Marshal(d)
	if e != nil {
		return reports.Entry{}, e
	}
	entry := reports.Entry{ID: id, Version: expected + 1, SavedBy: saver}
	if e = json.Unmarshal(b, &entry.Report); e != nil {
		return reports.Entry{}, e
	}
	e = asIdentity(ctx, s.pool, owner, func(tx pgx.Tx) error {
		if id == "" {
			if _, err := tx.Exec(ctx, admitLockSQL, reportLockKey(owner)); err != nil {
				return err
			}
			var held int
			if err := tx.QueryRow(ctx, reportCountSQL, owner.Tenant, owner.Issuer, owner.Subject).Scan(&held); err != nil {
				return err
			}
			if held >= reports.MaxReports {
				return r.ErrBudget
			}
			entry.ID = r.NewID()
			if _, err := tx.Exec(ctx, reportInsertSQL, owner.Tenant, owner.Issuer, owner.Subject, entry.ID, d.Binding.Integration, d.Binding.Dataset.ID); err != nil {
				return err
			}
		} else {
			v, err := scanReport(tx.QueryRow(ctx, reportLockSQL, owner.Tenant, owner.Issuer, owner.Subject, id))
			if err != nil {
				return err
			}
			if v.latest != expected {
				return r.ErrConflict
			}
			if v.latest >= reports.MaxVersions {
				return r.ErrBudget
			}
			if err = reports.CheckNext(v.binding, d); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, reportLatestSQL, owner.Tenant, owner.Issuer, owner.Subject, id, entry.Version); err != nil {
				return err
			}
		}
		return tx.QueryRow(ctx, reportVersionSQL, owner.Tenant, owner.Issuer, owner.Subject, entry.ID, entry.Version, d.Name, d.Folder, d.Description, d.Binding.Dataset.Version, b, saver).Scan(&entry.SavedAt)
	})
	if e != nil {
		return reports.Entry{}, e
	}
	entry.SavedAt = entry.SavedAt.UTC()
	return entry, nil
}

// publishedReport is the version argument of reportEntrySQL that asks for the published one.
const publishedReport = -1

func (s *Store) reportEntry(ctx context.Context, owner r.Identity, id string, version int) (reports.Entry, error) {
	out := reports.Entry{ID: id}
	var b []byte
	var digest, name, folder, description string
	var binding layouts.Binding
	e := asIdentity(ctx, s.pool, owner, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, reportEntrySQL, owner.Tenant, owner.Issuer, owner.Subject, id, version).Scan(&out.Version, &b, &digest, &out.SavedBy, &out.SavedAt, &name, &folder, &description, &binding.Integration, &binding.Dataset.ID, &binding.Dataset.Version)
	})
	if errors.Is(e, pgx.ErrNoRows) {
		return reports.Entry{}, r.ErrNotFound
	}
	if e != nil {
		return reports.Entry{}, e
	}
	// The document is the one that was saved, and what a listing says of it is what it says itself.
	if e = fixturedb.Decode(b, digest, &out.Report); e != nil {
		return reports.Entry{}, r.ErrIntegrity
	}
	if d := out.Report; d.Name != name || d.Folder != folder || d.Description != description || d.Binding != binding {
		return reports.Entry{}, r.ErrIntegrity
	}
	out.SavedAt = out.SavedAt.UTC()
	return out, nil
}

// Report implements reports.Store.
func (s *Store) Report(ctx context.Context, owner r.Identity, id string, version int) (reports.Entry, error) {
	if version < 0 || version > reports.MaxVersions {
		return reports.Entry{}, r.ErrNotFound
	}
	return s.reportEntry(ctx, owner, id, version)
}

// PublishedReport implements reports.Store.
func (s *Store) PublishedReport(ctx context.Context, owner r.Identity, id string) (reports.Entry, error) {
	return s.reportEntry(ctx, owner, id, publishedReport)
}

// Reports implements reports.Store. It reads no document: what it says of a version stands beside it, and is held to it when it is read.
func (s *Store) Reports(ctx context.Context, owner r.Identity, published bool) ([]reports.Summary, error) {
	if !owner.Valid() {
		return nil, r.ErrDenied
	}
	out := []reports.Summary{}
	e := asIdentity(ctx, s.pool, owner, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, reportListingSQL, owner.Tenant, owner.Issuer, owner.Subject, published)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v reports.Summary
			if err = rows.Scan(&v.ID, &v.Version, &v.Latest, &v.PublishedVersion, &v.Revision, &v.Name, &v.Description, &v.Folder, &v.Binding.Integration, &v.Binding.Dataset.ID, &v.Binding.Dataset.Version, &v.SavedAt); err != nil {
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
	reports.SortSummaries(out)
	return out, nil
}

// releaseOf is the state of a report whose row the transaction has read.
func releaseOf(ctx context.Context, tx pgx.Tx, owner r.Identity, id string, v reportRow) (reports.ReleaseState, error) {
	out := reports.ReleaseState{Revision: v.revision, PublishedVersion: v.published, History: []reports.ReleaseEvent{}}
	rows, e := tx.Query(ctx, reportHistorySQL, owner.Tenant, owner.Issuer, owner.Subject, id)
	if e != nil {
		return out, e
	}
	defer rows.Close()
	for rows.Next() {
		var h reports.ReleaseEvent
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
	last := reports.ReleaseEvent{}
	if n := len(out.History); n > 0 {
		last = out.History[n-1]
	}
	if last.Revision != v.revision || len(out.History) != v.revision || last.Version != v.published {
		return reports.ReleaseState{}, r.ErrIntegrity
	}
	return out, nil
}

// ReportRelease implements reports.Store.
func (s *Store) ReportRelease(ctx context.Context, owner r.Identity, id string) (reports.ReleaseState, error) {
	var out reports.ReleaseState
	e := asIdentity(ctx, s.pool, owner, func(tx pgx.Tx) error {
		// The row is held for the reading, so that a release in between is not half seen.
		v, err := scanReport(tx.QueryRow(ctx, reportRowSQL+" FOR SHARE", owner.Tenant, owner.Issuer, owner.Subject, id))
		if err != nil {
			return err
		}
		out, err = releaseOf(ctx, tx, owner, id, v)
		return err
	})
	if e != nil {
		return reports.ReleaseState{}, e
	}
	return out, nil
}

// ReleaseReport implements reports.Store.
func (s *Store) ReleaseReport(ctx context.Context, owner r.Identity, approver, id, action string, version, expected int) (reports.ReleaseState, error) {
	var out reports.ReleaseState
	e := asIdentity(ctx, s.pool, owner, func(tx pgx.Tx) error {
		v, err := scanReport(tx.QueryRow(ctx, reportLockSQL, owner.Tenant, owner.Issuer, owner.Subject, id))
		if err != nil {
			return err
		}
		saver := func(n int) (string, error) {
			var by string
			err := tx.QueryRow(ctx, reportSaverSQL, owner.Tenant, owner.Issuer, owner.Subject, id, n).Scan(&by)
			return by, err
		}
		if err = reports.CheckRelease(approver, action, version, expected, v.revision, v.published, v.latest, saver); err != nil {
			return err
		}
		v.revision, v.published = expected+1, version
		if _, err = tx.Exec(ctx, reportReleaseSQL, owner.Tenant, owner.Issuer, owner.Subject, id, v.revision, action, version); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, reportReleasedSQL, owner.Tenant, owner.Issuer, owner.Subject, id, v.revision, v.published); err != nil {
			return err
		}
		out, err = releaseOf(ctx, tx, owner, id, v)
		return err
	})
	if e != nil {
		return reports.ReleaseState{}, e
	}
	return out, nil
}

// DeleteReport implements reports.Store.
func (s *Store) DeleteReport(ctx context.Context, owner r.Identity, id string) error {
	return asIdentity(ctx, s.pool, owner, func(tx pgx.Tx) error {
		v, err := scanReport(tx.QueryRow(ctx, reportLockSQL, owner.Tenant, owner.Issuer, owner.Subject, id))
		if err != nil {
			return err
		}
		if v.published != 0 {
			return r.ErrConflict
		}
		_, err = tx.Exec(ctx, reportDeleteSQL, owner.Tenant, owner.Issuer, owner.Subject, id)
		return err
	})
}

var _ reports.Store = (*Store)(nil)
