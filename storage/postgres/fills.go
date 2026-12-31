package postgres

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"idp.local/reporting/fills"
	r "idp.local/reporting/reporting"
)

// What people fill in (ADR 0041, migration 029), in the person's own context and by its predicate, as the schedules are. Every time is the
// database's clock.

const (
	fillOwner  = "tenant=$1 AND issuer=$2 AND subject=$3"
	fillFields = "id,revision,head::text,data::text,data_sha256,created_at,updated_at"
	// fillDigest is of the two parts as the database writes them, one behind the other.
	fillDigest = "encode(sha256(convert_to($5::jsonb::text||$6::jsonb::text,'UTF8')),'hex')"

	fillCountSQL = "SELECT count(*) FROM reporting_s01.fills WHERE " + fillOwner + " AND state='active'"
	// A new record was made and last changed at one time: the statement's, which the clock read twice would not be.
	//
	// fillAgainSQL takes the row of a record the person deleted for a new one, so that the emptied rows of a person are never more than the
	// records they had at once.
	fillAgainSQL = `UPDATE reporting_s01.fills SET id=$4,state='active',revision=1,head=$5::jsonb,data=$6::jsonb,data_sha256=` + fillDigest + `,created_at=statement_timestamp(),updated_at=statement_timestamp()
WHERE id=(SELECT f.id FROM reporting_s01.fills f WHERE f.tenant=$1 AND f.issuer=$2 AND f.subject=$3 AND f.state='deleted' ORDER BY f.id LIMIT 1) AND ` + fillOwner + ` RETURNING ` + fillFields
	fillInsertSQL  = "INSERT INTO reporting_s01.fills(tenant,issuer,subject,id,head,data,data_sha256,created_at,updated_at) VALUES($1,$2,$3,$4,$5::jsonb,$6::jsonb," + fillDigest + ",statement_timestamp(),statement_timestamp()) RETURNING " + fillFields
	fillStateSQL   = "SELECT state FROM reporting_s01.fills WHERE " + fillOwner + " AND id=$4"
	fillLockSQL    = "SELECT revision FROM reporting_s01.fills WHERE " + fillOwner + " AND id=$4 AND state='active' FOR UPDATE"
	fillReplaceSQL = "UPDATE reporting_s01.fills SET revision=revision+1,head=$5::jsonb,data=$6::jsonb,data_sha256=" + fillDigest + ",updated_at=clock_timestamp() WHERE " + fillOwner + " AND id=$4 RETURNING " + fillFields
	fillSQL        = "SELECT " + fillFields + " FROM reporting_s01.fills WHERE " + fillOwner + " AND id=$4 AND state='active'"
	fillsSQL       = "SELECT id,revision,head,created_at,updated_at FROM reporting_s01.fills WHERE " + fillOwner + " AND state='active' ORDER BY updated_at DESC,id DESC"
	fillEmptySQL   = "UPDATE reporting_s01.fills SET state='deleted',revision=1,head='{}',data='[]',data_sha256=encode(sha256(convert_to('{}[]','UTF8')),'hex'),updated_at=clock_timestamp() WHERE " + fillOwner + " AND id=$4 AND state='active'"
)

var _ fills.Store = (*Store)(nil)

// byOwner runs fn in a transaction of the person; at are the first arguments of its statements, args after them.
func (s *Store) byOwner(ctx context.Context, i r.Identity, fn func(tx pgx.Tx, at func(...any) []any) error) error {
	if e := fills.CheckOwner(i); e != nil {
		return e
	}
	return asIdentity(ctx, s.pool, i, func(tx pgx.Tx) error {
		return fn(tx, func(args ...any) []any { return append([]any{i.Tenant, i.Issuer, i.Subject}, args...) })
	})
}

// fillLockKey is the advisory lock of a person's creations, so that two of them count and insert one after the other.
func fillLockKey(i r.Identity) string {
	return fmt.Sprintf("reporting.fills:%d:%s:%d:%s:%d:%s", len(i.Tenant), i.Tenant, len(i.Issuer), i.Issuer, len(i.Subject), i.Subject)
}

func scanFill(row scanner) (fills.Fill, error) {
	var at fills.Fill
	var head, data, digest string
	if e := row.Scan(&at.ID, &at.Revision, &head, &data, &digest, &at.CreatedAt, &at.UpdatedAt); e != nil {
		if errors.Is(e, pgx.ErrNoRows) {
			e = r.ErrNotFound
		}
		return fills.Fill{}, e
	}
	if sum := sha256.Sum256([]byte(head + data)); hex.EncodeToString(sum[:]) != digest {
		return fills.Fill{}, r.ErrIntegrity
	}
	v, e := fills.Decode([]byte(head), []byte(data))
	if e != nil {
		return fills.Fill{}, e
	}
	v.ID, v.Revision, v.CreatedAt, v.UpdatedAt = at.ID, at.Revision, at.CreatedAt.UTC(), at.UpdatedAt.UTC()
	return v, nil
}

// CreateFill implements fills.Store.
func (s *Store) CreateFill(ctx context.Context, i r.Identity, v fills.Fill) (fills.Fill, error) {
	head, content, e := fills.Encode(v)
	if e != nil {
		return fills.Fill{}, e
	}
	var out fills.Fill
	e = s.byOwner(ctx, i, func(tx pgx.Tx, at func(...any) []any) error {
		if _, e := tx.Exec(ctx, admitLockSQL, fillLockKey(i)); e != nil {
			return e
		}
		if v.ID != "" {
			// Made once: under the lock, so that the same request twice at a time is one after the other here.
			var state string
			switch e := tx.QueryRow(ctx, fillStateSQL, at(v.ID)...).Scan(&state); {
			case e == nil && state == "active":
				if out, e = scanFill(tx.QueryRow(ctx, fillSQL, at(v.ID)...)); e == nil && !fills.Same(out, v) {
					e = r.ErrConflict
				}
				return e
			case e == nil:
				return r.ErrConflict
			case !errors.Is(e, pgx.ErrNoRows):
				return e
			}
		}
		var held int
		if e := tx.QueryRow(ctx, fillCountSQL, at()...).Scan(&held); e != nil {
			return e
		}
		if held >= fills.MaxFills {
			return r.ErrBudget
		}
		args := at(cmp.Or(v.ID, r.NewID()), head, content)
		var e error
		if out, e = scanFill(tx.QueryRow(ctx, fillAgainSQL, args...)); errors.Is(e, r.ErrNotFound) {
			out, e = scanFill(tx.QueryRow(ctx, fillInsertSQL, args...))
		}
		return e
	})
	if e != nil {
		return fills.Fill{}, e
	}
	return out, nil
}

// ReplaceFill implements fills.Store.
func (s *Store) ReplaceFill(ctx context.Context, i r.Identity, id string, expected int, v fills.Fill) (fills.Fill, error) {
	head, content, e := fills.Encode(v)
	if e != nil {
		return fills.Fill{}, e
	}
	var out fills.Fill
	e = s.byOwner(ctx, i, func(tx pgx.Tx, at func(...any) []any) error {
		var revision int
		if e := tx.QueryRow(ctx, fillLockSQL, at(id)...).Scan(&revision); errors.Is(e, pgx.ErrNoRows) {
			return r.ErrNotFound
		} else if e != nil {
			return e
		}
		if revision != expected {
			return r.ErrConflict
		}
		var e error
		out, e = scanFill(tx.QueryRow(ctx, fillReplaceSQL, at(id, head, content)...))
		return e
	})
	if e != nil {
		return fills.Fill{}, e
	}
	return out, nil
}

// Fill implements fills.Store.
func (s *Store) Fill(ctx context.Context, i r.Identity, id string) (fills.Fill, error) {
	var out fills.Fill
	e := s.byOwner(ctx, i, func(tx pgx.Tx, at func(...any) []any) (e error) {
		out, e = scanFill(tx.QueryRow(ctx, fillSQL, at(id)...))
		return e
	})
	return out, e
}

// Fills implements fills.Store.
func (s *Store) Fills(ctx context.Context, i r.Identity) ([]fills.Fill, error) {
	out := []fills.Fill{}
	e := s.byOwner(ctx, i, func(tx pgx.Tx, at func(...any) []any) error {
		rows, e := tx.Query(ctx, fillsSQL, at()...)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var v fills.Fill
			if e = rows.Scan(&v.ID, &v.Revision, &v.Head, &v.CreatedAt, &v.UpdatedAt); e != nil {
				return e
			}
			v.CreatedAt, v.UpdatedAt = v.CreatedAt.UTC(), v.UpdatedAt.UTC()
			out = append(out, v)
		}
		return rows.Err()
	})
	if e != nil {
		return nil, e
	}
	return out, nil
}

// DeleteFill implements fills.Store: the content goes with it, and the row waits for the person's next record.
func (s *Store) DeleteFill(ctx context.Context, i r.Identity, id string) error {
	return s.byOwner(ctx, i, func(tx pgx.Tx, at func(...any) []any) error {
		tag, e := tx.Exec(ctx, fillEmptySQL, at(id)...)
		if e == nil && tag.RowsAffected() == 0 {
			e = r.ErrNotFound
		}
		return e
	})
}
