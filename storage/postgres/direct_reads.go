package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"idp.local/reporting/adapters/direct"
	"idp.local/reporting/internal/fixturedb"
	r "idp.local/reporting/reporting"
)

// The reads of the direct sources (S31-A, migration 018, docs/S31A_SCOPE.md). A read is written and read in its owner's context; what empties
// the expired ones is one statement of the worker scope. Every time is the database's clock.

var (
	directReadInsertSQL = `INSERT INTO reporting_s01.direct_reads(id,tenant,issuer,subject,integration,data,data_sha256,created_at,expires_at)
SELECT $1,$2,$3,$4,$5,$6,` + fmt.Sprintf(digestOf, "$6") + `, t.now, least($7::timestamptz, t.now + interval '15 minutes') FROM (SELECT clock_timestamp() AS now) t`
	// directReadLimitSQL empties what one person holds beyond the newest $4.
	directReadLimitSQL = `UPDATE reporting_s01.direct_reads d SET data = NULL FROM (SELECT id FROM reporting_s01.direct_reads
WHERE tenant=$1 AND issuer=$2 AND subject=$3 AND data IS NOT NULL ORDER BY created_at DESC, id OFFSET $4) old WHERE d.id = old.id`
	directReadSQL = `SELECT data::text, data_sha256 FROM reporting_s01.direct_reads
WHERE id=$1 AND tenant=$2 AND issuer=$3 AND subject=$4 AND integration=$5 AND data IS NOT NULL AND expires_at > clock_timestamp()`
	directReadClearSQL = `UPDATE reporting_s01.direct_reads d SET data = NULL FROM (SELECT id FROM reporting_s01.direct_reads
WHERE data IS NOT NULL AND expires_at <= clock_timestamp() ORDER BY expires_at LIMIT 1000 FOR UPDATE SKIP LOCKED) old WHERE d.id = old.id`

	// The parts of a large read (S29-C) are beside the parts of results (021), with the time of the read.
	readPartInsertSQL = `INSERT INTO reporting_s01.asset_parts(asset_id,number,kind,tenant,integration,issuer,subject,row_count,bytes,sha256,content,expires_at)
SELECT d.id,$2,'read',d.tenant,d.integration,d.issuer,d.subject,$3,$4,$5,$6,d.expires_at FROM reporting_s01.direct_reads d WHERE d.id=$1`
	readPartSQL = `SELECT content FROM reporting_s01.asset_parts
WHERE asset_id=$1 AND number=$2 AND kind='read' AND tenant=$3 AND issuer=$4 AND subject=$5 AND integration=$6 AND octet_length(content) > 0 AND expires_at > clock_timestamp()`
	readPartsClearSQL = `UPDATE reporting_s01.asset_parts SET content = '' WHERE kind='read' AND expires_at <= clock_timestamp() AND octet_length(content) > 0`
)

var _ direct.ReadStore = (*Store)(nil)

// KeepRead implements direct.ReadStore.
func (s *Store) KeepRead(ctx context.Context, owner r.Owner, v direct.Read, parts ...[]byte) error {
	if e := direct.CheckRead(owner, v, parts...); e != nil {
		return e
	}
	packed := make([][]byte, len(parts))
	for n, part := range parts {
		var e error
		if packed[n], e = pack(part); e != nil {
			return e
		}
	}
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	i := owner.Identity
	return asIdentity(ctx, s.pool, i, func(tx pgx.Tx) error {
		if _, e := tx.Exec(ctx, directReadInsertSQL, v.Ref, i.Tenant, i.Issuer, i.Subject, owner.Integration, b, v.ExpiresAt); e != nil {
			var pgerr *pgconn.PgError
			if errors.As(e, &pgerr) && pgerr.Code == "23505" {
				return r.ErrConflict
			}
			return e
		}
		for n, p := range v.Parts {
			if _, e := tx.Exec(ctx, readPartInsertSQL, v.Ref, n, p.Rows, p.Bytes, p.SHA256, packed[n]); e != nil {
				return e
			}
		}
		_, e := tx.Exec(ctx, directReadLimitSQL, i.Tenant, i.Issuer, i.Subject, direct.MaxKeptReads)
		return e
	})
}

// KeptPart implements direct.ReadStore.
func (s *Store) KeptPart(ctx context.Context, owner r.Owner, ref string, number int) ([]byte, error) {
	var content []byte
	i := owner.Identity
	e := asIdentity(ctx, s.pool, i, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, readPartSQL, ref, number, i.Tenant, i.Issuer, i.Subject, owner.Integration).Scan(&content)
	})
	if errors.Is(e, pgx.ErrNoRows) {
		return nil, r.ErrDenied
	}
	if e != nil {
		return nil, e
	}
	return unpack(content)
}

// HeldRows implements direct.ReadStore.
func (s *Store) HeldRows(ctx context.Context, i r.Identity) (int, error) {
	n := 0
	e := asIdentity(ctx, s.pool, i, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, storedRowsSQL, i.Tenant, i.Issuer, i.Subject).Scan(&n)
	})
	return n, e
}

// KeptRead implements direct.ReadStore.
func (s *Store) KeptRead(ctx context.Context, owner r.Owner, ref string) (direct.Read, error) {
	var v direct.Read
	i := owner.Identity
	e := asIdentity(ctx, s.pool, i, func(tx pgx.Tx) error {
		var data, digest string
		if e := tx.QueryRow(ctx, directReadSQL, ref, i.Tenant, i.Issuer, i.Subject, owner.Integration).Scan(&data, &digest); e != nil {
			if errors.Is(e, pgx.ErrNoRows) {
				return r.ErrDenied
			}
			return e
		}
		return fixturedb.Decode([]byte(data), digest, &v)
	})
	if e != nil {
		return direct.Read{}, e
	}
	if v.Ref != ref {
		return direct.Read{}, r.ErrIntegrity
	}
	return v, nil
}

// ClearReads implements direct.ReadStore.
func (s *Store) ClearReads(ctx context.Context) (int, error) {
	total := 0
	if e := asWorker(ctx, s.pool, func(tx pgx.Tx) error {
		_, e := tx.Exec(ctx, readPartsClearSQL)
		return e
	}); e != nil {
		return 0, e
	}
	for {
		n := 0
		e := asWorker(ctx, s.pool, func(tx pgx.Tx) error {
			tag, e := tx.Exec(ctx, directReadClearSQL)
			n = int(tag.RowsAffected())
			return e
		})
		if e != nil {
			return total, e
		}
		if total += n; n < 1000 {
			return total, nil
		}
	}
}
