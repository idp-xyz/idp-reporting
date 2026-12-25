package postgres

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	r "idp.local/reporting/reporting"
)

// The parts of large results and of their files (S29-A, S29-B, migration 021, ADR 0033). The worker writes them, fenced by its claim as every
// write of a job is; a person reads the parts of what is theirs. Every time is the database's clock.

const (
	// renewSQL is the fence of Publish with a new lease in it: one row for a claim that still holds its job and may still publish.
	renewSQL = `UPDATE reporting_s01.jobs SET lease_until=clock_timestamp()+$1*interval '1 microsecond'
WHERE id=$2 AND tenant=$3 AND integration=$4 AND issuer=$5 AND subject=$6 AND state='running' AND generation=$7 AND lease_until>clock_timestamp() AND source_expires_at>clock_timestamp()`
	// Until its asset is published a part lives as long as the job could go on, and no longer: the file of an export may be kept for years.
	partInsertSQL = `INSERT INTO reporting_s01.asset_parts(asset_id,number,kind,tenant,integration,issuer,subject,row_count,bytes,sha256,content,expires_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,least($12::timestamptz,clock_timestamp()+$13*interval '1 microsecond'))`
	partSQL = `SELECT kind,content FROM reporting_s01.asset_parts
WHERE asset_id=$1 AND number=$2 AND kind<>'read' AND tenant=$3 AND issuer=$4 AND subject=$5 AND expires_at>clock_timestamp()`
	partsOfSQL     = `SELECT row_count,bytes,sha256 FROM reporting_s01.asset_parts WHERE asset_id=$1 AND kind=$2 AND tenant=$3 AND integration=$4 AND issuer=$5 AND subject=$6 ORDER BY number`
	partsKeepSQL   = `UPDATE reporting_s01.asset_parts SET expires_at=$2 WHERE asset_id=$1 AND expires_at<>$2`
	storedRowsSQL  = `SELECT coalesce(sum(row_count),0) FROM reporting_s01.asset_parts WHERE tenant=$1 AND issuer=$2 AND subject=$3 AND expires_at>clock_timestamp()`
	refusedSQL     = `SELECT source_expires_at<=clock_timestamp() FROM reporting_s01.jobs WHERE id=$1 AND state='running' AND generation=$2 AND lease_until>clock_timestamp()`
	smallJobsWhere = ` AND NOT (data ? 'LargeRows')`
)

// refused says why a fenced write of a claim changed nothing. Two things refuse it, and they are not the same. A claim that still holds the
// job (running, its generation, its lease not run out) whose time to publish has passed by the store's clock has not lost anything: it is
// denied, as in the memory store, so that the worker voids what the product confirmed. Whatever else refuses it, the lease is lost.
func refused(ctx context.Context, tx pgx.Tx, c r.Claim) error {
	var over bool
	e := tx.QueryRow(ctx, refusedSQL, c.Job.ID, c.Job.Generation).Scan(&over)
	if e == nil && over {
		return r.ErrDenied
	}
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return e
	}
	return r.ErrLease
}

func renew(ctx context.Context, tx pgx.Tx, c r.Claim, lease time.Duration) error {
	o := c.Job.Owner
	tag, e := tx.Exec(ctx, renewSQL, lease.Microseconds(), c.Job.ID, o.Tenant, o.Integration, o.Issuer, o.Subject, c.Job.Generation)
	if e != nil {
		return e
	}
	if tag.RowsAffected() != 1 {
		return refused(ctx, tx, c)
	}
	return nil
}

// Renew implements r.Repository.
func (s *Store) Renew(ctx context.Context, c r.Claim, lease time.Duration) error {
	if !r.ValidLease(lease) {
		return r.ErrInvalid
	}
	return asWorker(ctx, s.pool, func(tx pgx.Tx) error { return renew(ctx, tx, c, lease) })
}

// PutPart implements r.Repository.
func (s *Store) PutPart(ctx context.Context, c r.Claim, p r.Part, lease time.Duration) (r.PartRef, error) {
	if !r.ValidLease(lease) {
		return r.PartRef{}, r.ErrInvalid
	}
	ref, b, e := r.EncodePart(c.Job, p)
	if e != nil {
		return r.PartRef{}, e
	}
	// The rows are compressed; a file is what its format made of it, compressed already.
	kind, content := r.PartKind(c.Job), b
	if kind == "snapshot" {
		if content, e = pack(b); e != nil {
			return r.PartRef{}, e
		}
	}
	o := c.Job.Owner
	e = asWorker(ctx, s.pool, func(tx pgx.Tx) error {
		if e := renew(ctx, tx, c, lease); e != nil {
			return e
		}
		_, e := tx.Exec(ctx, partInsertSQL, p.Asset, p.Number, kind, o.Tenant, o.Integration, o.Issuer, o.Subject, ref.Rows, ref.Bytes, ref.SHA256, content, c.Job.PublishDeadline(), r.MaxReadLifetime.Microseconds())
		var pgerr *pgconn.PgError
		if errors.As(e, &pgerr) && pgerr.Code == "23505" {
			return r.ErrConflict
		}
		return e
	})
	if e != nil {
		return r.PartRef{}, e
	}
	return ref, nil
}

// Part implements r.Repository.
func (s *Store) Part(ctx context.Context, i r.Identity, asset string, number int) ([]byte, error) {
	var kind string
	var content []byte
	e := asIdentity(ctx, s.pool, i, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, partSQL, asset, number, i.Tenant, i.Issuer, i.Subject).Scan(&kind, &content)
	})
	if errors.Is(e, pgx.ErrNoRows) {
		return nil, r.ErrNotFound
	}
	if e != nil {
		return nil, e
	}
	if kind == "artifact" {
		return content, nil
	}
	return unpack(content)
}

// keepParts holds the stored parts of a snapshot or an artifact that is being published to what it says of them, and gives them its time: they
// were written with the time until which their job could go on.
func keepParts(ctx context.Context, tx pgx.Tx, kind, id string, o r.Owner, parts []r.PartRef, expires time.Time) error {
	rows, e := tx.Query(ctx, partsOfSQL, id, kind, o.Tenant, o.Integration, o.Issuer, o.Subject)
	if e != nil {
		return e
	}
	stored, e := pgx.CollectRows(rows, func(row pgx.CollectableRow) (p r.PartRef, e error) {
		e = row.Scan(&p.Rows, &p.Bytes, &p.SHA256)
		return p, e
	})
	if e != nil {
		return e
	}
	// In the order of their numbers, which are unique: as many as listed and each as listed is every one of them.
	if !slices.Equal(stored, parts) {
		return r.ErrIntegrity
	}
	_, e = tx.Exec(ctx, partsKeepSQL, id, expires)
	return e
}

func pack(b []byte) ([]byte, error) {
	var out bytes.Buffer
	w, e := gzip.NewWriterLevel(&out, gzip.BestSpeed)
	if e != nil {
		return nil, e
	}
	if _, e = w.Write(b); e != nil {
		return nil, e
	}
	if e = w.Close(); e != nil {
		return nil, e
	}
	return out.Bytes(), nil
}

// unpack never gives more than a part may have, whatever the stored bytes say.
func unpack(b []byte) ([]byte, error) {
	z, e := gzip.NewReader(bytes.NewReader(b))
	if e != nil {
		return nil, r.ErrIntegrity
	}
	out, e := io.ReadAll(io.LimitReader(z, r.MaxPartBytes+1))
	if e != nil || len(out) > r.MaxPartBytes {
		return nil, r.ErrIntegrity
	}
	return out, nil
}
