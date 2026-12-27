package postgres

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	r "idp.local/reporting/reporting"
)

// Erasing (S33-A, docs/S33A_SCOPE.md, ADR 0026): what the platform keeps of a tenant's results, of one person's or of one product's, deleted
// before its time because an operator says so. It does to them what the sweep does once their time and its grace are over, and so everything that
// reads the store already knows what it finds afterwards: a job that says its result has expired, and an issue record without its file.
//
//   - Every snapshot and file of the scope goes, with its parts and its object. The file of an issued document that is kept beyond its read (ADR
//     0026) goes only when the scope says so: nobody can make it again. One that lives only as long as its read is served through its snapshot, and
//     goes with it, as in a sweep. The issue records always stay.
//   - The object goes before its row is gone, the other way round than in a sweep (ADR 0007 decision 4): a run that is cut short leaves rows that
//     say what is still to be deleted, and running it again finishes it. An object nothing names would wait for a reconciliation, a day or two.
//   - Nothing that an unfinished job names is deleted, as in a sweep. The run says how many jobs there are and has to be repeated.
//   - A finished job loses its query and what it froze (r.ReduceJob) once nothing it made is stored.
//   - The rows the platform read itself, and the parts no result came of, go when no unfinished job of the scope may be using them.
//
// What is deleted is recorded in erasures (024) by the transaction that deletes it. The run deletes what is there while it runs: whoever may
// still ask the source product makes new results, so the right is taken away first (docs/OPERATIONS.md "Erasing before the time").

// EraseScope says whose results are erased: those of one tenant and issuer, or of them those of one person, of one product, or of both.
type EraseScope struct {
	Tenant, Issuer       string
	Subject, Integration string // "" is every one
	// WholeTenant has to be said when neither a person nor a product is.
	WholeTenant bool
	// Issued takes the files of issued documents that are kept beyond their read too.
	Issued bool
}

// EraseResult counts what an erasure deleted (of a dry run: would delete) and what it left.
type EraseResult struct {
	Artifacts, Snapshots, Parts, DirectReads int
	Fills                                    int // records of what people filled in (029)
	Jobs                                     int // finished jobs that lost their query
	Objects                                  int // those of the artifacts whose file was in the object store
	// Unfinished is the queued and running jobs of the scope, whose snapshots and reads were left; Held is the results left because of them.
	Unfinished, Held int
	// IssuedKept is the kept files of issued documents that were left because the scope does not take them.
	IssuedKept int
}

// Complete says that nothing the scope takes is left.
func (v EraseResult) Complete() bool { return v.Unfinished == 0 && v.Held == 0 }

func (s EraseScope) validate() error {
	if s.Tenant == "" || s.Issuer == "" || len(s.Tenant)+len(s.Issuer)+len(s.Subject)+len(s.Integration) > 1024 {
		return fmt.Errorf("an erasure names a tenant and an issuer: %w", r.ErrInvalid)
	}
	if whole := s.Subject == "" && s.Integration == ""; whole != s.WholeTenant {
		return fmt.Errorf("an erasure names a person or a product, or says that it is of the whole tenant: %w", r.ErrInvalid)
	}
	return nil
}

func (s EraseScope) args() []any { return []any{s.Tenant, s.Issuer, s.Subject, s.Integration} }

// eraseIn is whether the row aliased @ is of the scope, $1 to $4.
const eraseIn = `@.tenant = $1 AND @.issuer = $2 AND ($3 = '' OR @.subject = $3) AND ($4 = '' OR @.integration = $4)`

func erasing(sql string) string {
	// {x} is the scope of the row aliased x.
	for _, alias := range []string{"a", "d", "j", "p"} {
		sql = strings.ReplaceAll(sql, "{"+alias+"}", strings.ReplaceAll(eraseIn, "@", alias))
	}
	return sql
}

const (
	// eraseIssued is whether the file aliased a is an issued document's that stands without its snapshot: it carries the read it was made from.
	eraseIssued = `coalesce(a.data ? 'Issue' AND jsonb_typeof(a.data->'Prepared') = 'object', false)`
	// eraseTaken is whether the asset aliased a is of a kind the scope takes ($5: those files too).
	eraseTaken = `a.kind IN ('snapshot','artifact') AND ($5::boolean OR a.kind = 'snapshot' OR NOT ` + eraseIssued + `)`
	// eraseFree is that no unfinished job names the asset aliased a or, of a file, its snapshot (sid, as in artifactFrom).
	eraseFree = `NOT EXISTS (SELECT 1 FROM reporting_s01.jobs j WHERE j.state IN ('queued','running') AND (j.snapshot_id = a.id OR j.artifact_id = a.id OR j.snapshot_id = a_snap.sid))`
	eraseFrom = `reporting_s01.assets a, LATERAL (SELECT a.data->>'SnapshotID' AS sid OFFSET 0) a_snap`
	// eraseIdle is that the scope has no unfinished job.
	eraseIdle = `NOT EXISTS (SELECT 1 FROM reporting_s01.jobs j WHERE j.state IN ('queued','running') AND {j})`
)

var (
	eraseAssets = erasing(`WITH picked AS (
SELECT a.id FROM ` + eraseFrom + ` WHERE {a} AND ` + eraseTaken + ` AND ` + eraseFree + ` ORDER BY a.id FOR UPDATE OF a LIMIT $6),
gone AS (DELETE FROM reporting_s01.asset_parts x USING picked WHERE x.asset_id = picked.id RETURNING 1)
DELETE FROM reporting_s01.assets x USING picked WHERE x.id = picked.id AND x.kind IN ('snapshot','artifact')
RETURNING x.id, x.kind, coalesce(x.data->>'Object', ''), (SELECT count(*) FROM gone)`)

	eraseJobs = erasing(`WITH picked AS (
SELECT j.id FROM reporting_s01.jobs j WHERE {j} AND j.state IN ('succeeded','failed','cancelled')
AND jsonb_typeof(j.data) = 'object' AND NOT (j.data ? 'Reduced') AND j.data_sha256 = encode(sha256(convert_to(j.data::text,'UTF8')),'hex')
AND (j.snapshot_id = '' OR NOT EXISTS (SELECT 1 FROM reporting_s01.assets s WHERE s.id = j.snapshot_id))
AND (j.artifact_id = '' OR NOT EXISTS (SELECT 1 FROM reporting_s01.assets s WHERE s.id = j.artifact_id))
ORDER BY j.id FOR UPDATE OF j LIMIT $5),
` + reducePicked)

	eraseReads = erasing(`WITH picked AS (SELECT d.id FROM reporting_s01.direct_reads d WHERE {d} AND ` + eraseIdle + ` ORDER BY d.id FOR UPDATE OF d LIMIT $5)
DELETE FROM reporting_s01.direct_reads x USING picked WHERE x.id = picked.id`)

	eraseParts = erasing(`WITH picked AS (SELECT p.asset_id, p.number FROM reporting_s01.asset_parts p WHERE {p} AND ` + eraseIdle + `
AND NOT EXISTS (SELECT 1 FROM reporting_s01.assets s WHERE s.id = p.asset_id) ORDER BY p.asset_id, p.number FOR UPDATE OF p LIMIT $5)
DELETE FROM reporting_s01.asset_parts x USING picked WHERE x.asset_id = picked.asset_id AND x.number = picked.number`)

	// eraseFills is what people filled in, emptied rows included. No product has a part in it: an erasure of one product leaves it.
	eraseFillsIn = `f.tenant = $1 AND f.issuer = $2 AND ($3 = '' OR f.subject = $3) AND $4 = ''`
	eraseFills   = `WITH picked AS (SELECT f.id FROM reporting_s01.fills f WHERE ` + eraseFillsIn + ` ORDER BY f.id FOR UPDATE OF f LIMIT $5)
DELETE FROM reporting_s01.fills x USING picked WHERE x.id = picked.id`

	// eraseCount is what there is: the files, those of them in the object store, the snapshots, all parts and reads, the jobs that would lose their
	// query, the unfinished jobs, the results held by them, the issued documents the scope does not take, and whether the scope is known at all.
	eraseCount = erasing(`WITH taken AS (SELECT a.id, a.kind, a.data ? 'Object' AS object, ` + eraseFree + ` AS free FROM ` + eraseFrom + ` WHERE {a} AND ` + eraseTaken + `),
idle AS (SELECT ` + eraseIdle + ` AS yes)
SELECT (SELECT count(*) FROM taken WHERE free AND kind = 'artifact'), (SELECT count(*) FROM taken WHERE free AND object), (SELECT count(*) FROM taken WHERE free AND kind = 'snapshot'),
(SELECT count(*) FROM reporting_s01.asset_parts p, idle WHERE {p} AND (p.asset_id IN (SELECT id FROM taken WHERE free) OR idle.yes AND NOT EXISTS (SELECT 1 FROM reporting_s01.assets s WHERE s.id = p.asset_id))),
(SELECT count(*) FROM reporting_s01.direct_reads d, idle WHERE {d} AND idle.yes),
(SELECT count(*) FROM reporting_s01.jobs j WHERE {j} AND j.state IN ('succeeded','failed','cancelled') AND jsonb_typeof(j.data) = 'object' AND NOT (j.data ? 'Reduced')
 AND j.data_sha256 = encode(sha256(convert_to(j.data::text,'UTF8')),'hex')
 AND NOT EXISTS (SELECT 1 FROM reporting_s01.assets s WHERE s.id IN (j.snapshot_id, j.artifact_id) AND s.id NOT IN (SELECT id FROM taken WHERE free))),
(SELECT count(*) FROM reporting_s01.jobs j WHERE {j} AND j.state IN ('queued','running')),
(SELECT count(*) FROM taken WHERE NOT free),
(SELECT count(*) FROM reporting_s01.assets a WHERE {a} AND a.kind = 'artifact' AND ` + eraseIssued + ` AND NOT $5::boolean),
(SELECT count(*) FROM reporting_s01.fills f WHERE ` + eraseFillsIn + `),
EXISTS (SELECT 1 FROM reporting_s01.jobs j WHERE {j}) OR EXISTS (SELECT 1 FROM reporting_s01.assets a WHERE {a}) OR EXISTS (SELECT 1 FROM reporting_s01.fills f WHERE ` + eraseFillsIn + `)`)
)

// ErasableNow counts what Erase would delete of the scope and what it would leave, and deletes nothing.
func ErasableNow(ctx context.Context, pool *pgxpool.Pool, scope EraseScope) (EraseResult, error) {
	if e := scope.validate(); e != nil {
		return EraseResult{}, e
	}
	if e := sweepable(ctx, pool, true, false); e != nil {
		return EraseResult{}, e
	}
	return erasable(ctx, pool, scope)
}

// erasable is eraseLeft of a scope the store knows something of: one it does not know is most likely misspelt.
func erasable(ctx context.Context, pool *pgxpool.Pool, scope EraseScope) (EraseResult, error) {
	v, known, e := eraseLeft(ctx, pool, scope)
	if e == nil && !known {
		return EraseResult{}, fmt.Errorf("the store has never had a job of this scope: check the tenant, the issuer, the person and the product against the bindings file: %w", r.ErrNotFound)
	}
	return v, e
}

// eraseLeft counts what there is of a scope and says whether there is anything of it, a job without its result included. Of somebody who only
// filled in templates nothing is there any more once that is erased.
func eraseLeft(ctx context.Context, pool *pgxpool.Pool, scope EraseScope) (EraseResult, bool, error) {
	var v EraseResult
	var known bool
	e := asWorker(ctx, pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, eraseCount, append(scope.args(), scope.Issued)...).Scan(&v.Artifacts, &v.Objects, &v.Snapshots, &v.Parts, &v.DirectReads, &v.Jobs, &v.Unfinished, &v.Held, &v.IssuedKept, &v.Fills, &known)
	})
	if e != nil {
		return EraseResult{}, false, e
	}
	return v, known, nil
}

// Erase deletes what the scope says, batch rows in a transaction at most, and records it with the name of who ran it. Files of the scope that are
// in an object store need the object store: without it nothing is deleted. An error does not undo what was deleted before it; the result and the
// record have it. A result that is not Complete is no error: the caller says what is left and that the run has to be repeated.
func Erase(ctx context.Context, pool *pgxpool.Pool, scope EraseScope, objects r.ObjectStore, batch int, by string) (EraseResult, error) {
	var res EraseResult
	if e := scope.validate(); e != nil {
		return res, e
	}
	if batch < 1 || batch > r.MaxSweepBatch || by == "" {
		return res, r.ErrInvalid
	}
	if e := sweepable(ctx, pool, false, false); e != nil {
		return res, e
	}
	var records, filled bool
	if e := pool.QueryRow(ctx, `SELECT has_table_privilege(current_user,'reporting_s01.erasures','INSERT') AND has_table_privilege(current_user,'reporting_s01.erasures','UPDATE'),
has_table_privilege(current_user,'reporting_s01.fills','DELETE') AND has_table_privilege(current_user,'reporting_s01.fills','UPDATE')`).Scan(&records, &filled); e != nil {
		return res, e
	}
	if !records {
		return res, fmt.Errorf("the connected role cannot record an erasure, it lacks INSERT and UPDATE on erasures (run reporting-migrate roles again): %w", r.ErrDenied)
	}
	if !filled {
		return res, fmt.Errorf("the connected role cannot erase what people filled in, it lacks DELETE and UPDATE on fills (run reporting-migrate roles again): %w", r.ErrDenied)
	}
	there, e := erasable(ctx, pool, scope)
	if e != nil {
		return res, e
	}
	if there.Objects > 0 && objects == nil {
		return res, fmt.Errorf("%d files of this scope are in an object store: give its flags, or they would stay there: %w", there.Objects, r.ErrInvalid)
	}
	var id int64
	optional := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	if e = asWorker(ctx, pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO reporting_s01.erasures(run_by, tenant, issuer, subject, integration, issued) VALUES($1,$2,$3,$4,$5,$6) RETURNING id`,
			by, scope.Tenant, scope.Issuer, optional(scope.Subject), optional(scope.Integration), scope.Issued).Scan(&id)
	}); e != nil {
		return res, e
	}
	e = eraseAll(ctx, pool, id, scope, objects, batch, &res)
	if e == nil {
		var left EraseResult
		if left, _, e = eraseLeft(ctx, pool, scope); e == nil {
			// What came meanwhile and could be deleted is left as much as what is held.
			res.Unfinished, res.Held, res.IssuedKept = left.Unfinished, left.Held+left.Artifacts+left.Snapshots, left.IssuedKept
		}
	}
	// The record says what was deleted already; that the run came to its end is written also when the caller has gone.
	if e == nil {
		record, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if le := asWorker(record, pool, func(tx pgx.Tx) error {
			_, le := tx.Exec(record, `UPDATE reporting_s01.erasures SET finished_at = clock_timestamp(), complete = $2 WHERE id = $1`, id, res.Complete())
			return le
		}); le != nil {
			e = fmt.Errorf("the erasure ran and its record does not say that it ended: %w", le)
		}
	}
	return res, e
}

func eraseAll(ctx context.Context, pool *pgxpool.Pool, id int64, scope EraseScope, objects r.ObjectStore, batch int, res *EraseResult) error {
	for {
		var n EraseResult
		if e := eraseBatch(ctx, pool, func(tx pgx.Tx) error {
			rows, e := tx.Query(ctx, eraseAssets, append(scope.args(), scope.Issued, batch)...)
			if e != nil {
				return e
			}
			defer rows.Close()
			var keys []string
			for rows.Next() {
				var asset, kind, key string
				if e = rows.Scan(&asset, &kind, &key, &n.Parts); e != nil {
					return e
				}
				if kind == "snapshot" {
					n.Snapshots++
				} else {
					n.Artifacts++
				}
				if key != "" && key == r.ObjectKey(asset) {
					keys = append(keys, key)
				}
			}
			if e = rows.Err(); e != nil {
				return e
			}
			rows.Close()
			if n.Objects = len(keys); n.Objects > 0 && objects == nil {
				return fmt.Errorf("a file of this scope is in an object store: %w", r.ErrInvalid)
			}
			for _, key := range keys {
				if e = objects.Delete(ctx, key); e != nil {
					return fmt.Errorf("a file could not be deleted from the object store: %w", e)
				}
			}
			_, e = tx.Exec(ctx, `UPDATE reporting_s01.erasures SET artifacts = artifacts + $2, snapshots = snapshots + $3, parts = parts + $4, objects = objects + $5 WHERE id = $1`, id, n.Artifacts, n.Snapshots, n.Parts, n.Objects)
			return e
		}); e != nil {
			return e
		}
		res.Artifacts, res.Snapshots, res.Parts, res.Objects = res.Artifacts+n.Artifacts, res.Snapshots+n.Snapshots, res.Parts+n.Parts, res.Objects+n.Objects
		if n.Artifacts+n.Snapshots < batch {
			break
		}
	}
	for _, step := range []struct {
		sql, column string
		count       *int
	}{{eraseJobs, "jobs", &res.Jobs}, {eraseReads, "direct_reads", &res.DirectReads}, {eraseParts, "parts", &res.Parts}, {eraseFills, "fills", &res.Fills}} {
		for {
			var n int64
			if e := eraseBatch(ctx, pool, func(tx pgx.Tx) error {
				tag, e := tx.Exec(ctx, step.sql, append(scope.args(), batch)...)
				if e != nil {
					return e
				}
				n = tag.RowsAffected()
				_, e = tx.Exec(ctx, `UPDATE reporting_s01.erasures SET `+step.column+` = `+step.column+` + $2 WHERE id = $1`, id, n)
				return e
			}); e != nil {
				return e
			}
			if *step.count += int(n); n < int64(batch) {
				break
			}
		}
	}
	return nil
}

func eraseBatch(ctx context.Context, pool *pgxpool.Pool, fn func(pgx.Tx) error) error {
	return asWorker(ctx, pool, func(tx pgx.Tx) error {
		if _, e := tx.Exec(ctx, "SET LOCAL lock_timeout = '"+sweepLockTimeout+"'"); e != nil {
			return e
		}
		return fn(tx)
	})
}
