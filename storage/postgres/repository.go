// Package postgres stores only the platform's own assets: a guarded test fixture (Open) or a
// production store (OpenProduction, S04-A), migrated through the embedded migrations. It never
// accesses source product tables.
package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"idp.local/reporting/internal/fixturedb"
	r "idp.local/reporting/reporting"
	"time"
)

type Store struct {
	pool    *pgxpool.Pool
	fixture bool // opened through the guarded fixture path: resets are allowed
	// objects is where the content of an artifact lives (S04-E, docs/ADR_0007_OBJECT_STORAGE.md): with one, Publish takes an artifact that is an
	// object already put and refuses one that still carries its content, and the sweep deletes the objects of the rows it deletes and reconciles
	// the bucket. objectNow is the platform's clock for the age of an object (see SweepWithObjects).
	objects   r.ObjectStore
	objectNow func() time.Time
}

// Option configures a store as it is opened.
type Option func(*Store)

// WithObjects gives the store the object store the artifacts' content lives in (S04-E). The service that publishes to the store must be
// configured with the same one (Config.Objects).
func WithObjects(o r.ObjectStore) Option { return func(s *Store) { s.objects = o } }

// WithObjectClock sets the clock by which the sweep judges the age of an object (default time.Now): the one place the platform host's clock
// decides anything, because the clock that stamped the object is the object store's and not the database's. Tests move it.
func WithObjectClock(now func() time.Time) Option { return func(s *Store) { s.objectNow = now } }

func (s *Store) apply(opts []Option) *Store {
	for _, o := range opts {
		o(s)
	}
	return s
}

// Open opens the guarded test fixture: one of the fixture database names on a loopback address,
// the contract-simulator profile, the schema at the binary's version. With initialize, the
// migrations are applied first and the profile row inserted; a database at an older version
// (made before the ledger existed included) is upgraded. Production stores open through
// OpenProduction.
func Open(ctx context.Context, dsn string, initialize bool, opts ...Option) (*Store, error) {
	p, e := fixturedb.Open(ctx, dsn, fixtureDatabases...)
	if e != nil {
		return nil, e
	}
	s := (&Store{pool: p, fixture: true}).apply(opts)
	fail := func(err error) (*Store, error) { p.Close(); return nil, err }
	if initialize {
		if e = Up(ctx, p, 0, "fixture"); e != nil {
			return fail(e)
		}
		if e = InitProfile(ctx, p, ProfileFixture); e != nil {
			return fail(e)
		}
	}
	if e = Verify(ctx, p, ProfileFixture); e != nil {
		return fail(e)
	}
	return s, nil
}
func (s *Store) Close() { s.pool.Close() }

// ResetFixture is destructive only inside the database/profile protected by Open.
func (s *Store) ResetFixture(ctx context.Context) error {
	if !s.fixture {
		return r.ErrDenied
	}
	_, e := s.pool.Exec(ctx, "TRUNCATE reporting_s01.asset_parts, reporting_s01.file_releases, reporting_s01.file_versions, reporting_s01.files, reporting_s01.assets, reporting_s01.jobs, reporting_s01.sweeps, reporting_s01.designs, reporting_s01.audit_events, reporting_s01.schedule_runs, reporting_s01.schedules, reporting_s01.issue_cancellations, reporting_s01.report_releases, reporting_s01.report_versions, reporting_s01.reports, reporting_s01.direct_reads, reporting_s01.dataset_releases, reporting_s01.dataset_versions, reporting_s01.datasets")
	return e
}

type scanner interface{ Scan(...any) error }

// jobFields are the columns a job is read by. The last is the label of the job's batch (S24-B, migration issue_batches), the empty string
// for a job without one: the column the batch's count and listing read, which a job's payload must agree with.
const jobFields = "id,tenant,integration,issuer,subject,kind,idem_key,request_hash,data::text,data_sha256,state,generation,lease_until,snapshot_id,artifact_id,error_code,coalesce(batch,''),created_at"

func scanJob(row scanner) (r.Job, error) {
	var j r.Job
	var b []byte
	var state, snapshot, artifact, code, digest, id, kind, key, requestHash, batch string
	var owner r.Owner
	var gen int64
	var lease *time.Time
	var submitted time.Time
	if e := row.Scan(&id, &owner.Tenant, &owner.Integration, &owner.Issuer, &owner.Subject, &kind, &key, &requestHash, &b, &digest, &state, &gen, &lease, &snapshot, &artifact, &code, &batch, &submitted); e != nil {
		if errors.Is(e, pgx.ErrNoRows) {
			return j, r.ErrNotFound
		}
		return j, e
	}
	if e := fixturedb.Decode(b, digest, &j); e != nil {
		return j, r.ErrIntegrity
	}
	// A reduced job (S04-B) has no query or source read left to bind: it is held to its own shape.
	valid := r.ValidateAdmission
	if j.Reduced {
		valid = r.ValidateReduced
	}
	// The label's column is what a batch is counted and listed by, and the payload's label is what the job's key binds and its views show:
	// a job whose two labels differ is not served under either.
	if j.ID != id || j.Owner != owner || j.Kind != kind || j.Key != key || j.RequestHash != requestHash || j.Batch != batch || valid(j) != nil {
		return r.Job{}, r.ErrIntegrity
	}
	j.State = state
	j.Generation = gen
	j.SnapshotID = snapshot
	j.ArtifactID = artifact
	j.ErrorCode = code
	j.LeaseUntil = time.Time{}
	if lease != nil {
		j.LeaseUntil = *lease
	}
	j.SubmittedAt = submitted.UTC()
	return j, nil
}

const admitSQL = `INSERT INTO reporting_s01.jobs(id,tenant,integration,issuer,subject,kind,state,idem_key,request_hash,source_expires_at,data,snapshot_id,data_sha256,batch)
VALUES($1,$2,$3,$4,$5,$6,'queued',$7,$8,$9,$10,$11,encode(sha256(convert_to($10::jsonb::text,'UTF8')),'hex'),$12)
ON CONFLICT(tenant,integration,issuer,subject,kind,idem_key) DO UPDATE SET request_hash=reporting_s01.jobs.request_hash
RETURNING ` + jobFields

type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// The lock and the counts of admission (S04-D, docs/S04D_SCOPE.md, docs/OPERATIONS.md "Quotas"). Admit takes a transaction-scoped advisory
// lock keyed on the identity, so that two admissions of one identity count and insert one after the other (the second counts what the
// first committed), while two identities never wait on each other; the lock ends with the transaction, committed or not. The key is the
// three parts of the identity, each length-prefixed so that no two identities share one text, under a prefix of this use.
const (
	admitLockSQL = `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`
	// admitReplaySQL finds the job a key already names: a replay is settled before anything is counted.
	admitReplaySQL = `SELECT EXISTS (SELECT 1 FROM reporting_s01.jobs WHERE tenant=$1 AND integration=$2 AND issuer=$3 AND subject=$4 AND kind=$5 AND idem_key=$6)`
	// The three counts of the identity's own rows, by the database's clock: the queued and running jobs; the snapshots and export files
	// whose expiry is still in the future (an issue record is another kind and never counts; an expired one waits for the sweep and does
	// not count; a NULL expiry is not in the future); the jobs admitted in the last hour.
	//
	// The file of an issued document is not a stored result (ADR 0026 decision 7, S25-B1): it is kept for years, and what bounds it is the
	// admissions per hour. The count tells it from an export by the key the issue gave its payload, written exactly as the predicate of
	// the partial index assets_identity_results (migration kept_results) has it, so that the planner answers from the index, which holds
	// no issued file, and does not look into a payload to tell one: the payload of an artifact stored without an object store is the
	// file itself.
	admitInFlightSQL = `SELECT count(*) FROM reporting_s01.jobs WHERE tenant=$1 AND issuer=$2 AND subject=$3 AND state IN ('queued','running')`
	admitResultsSQL  = `SELECT count(*) FROM reporting_s01.assets WHERE tenant=$1 AND issuer=$2 AND subject=$3 AND kind IN ('snapshot','artifact') AND NOT (data ? 'Issue') AND expires_at > clock_timestamp()`
	admitHourSQL     = `SELECT count(*) FROM reporting_s01.jobs WHERE tenant=$1 AND issuer=$2 AND subject=$3 AND created_at > clock_timestamp() - interval '1 hour'`
	// admitCountSQL is the three counts in one round trip; the indexes of migrations 009 (S04-G) and kept_results (S25-B1) serve them:
	// jobs_identity_in_flight, assets_identity_results and jobs_identity_created, in this order.
	admitCountSQL = `SELECT (` + admitInFlightSQL + `), (` + admitResultsSQL + `), (` + admitHourSQL + `)`
	// issueListingSQL is the listing of an identity's issue jobs, newest first (Store.Issues); jobs_identity_created serves it.
	issueListingSQL = "SELECT " + jobFields + " FROM reporting_s01.jobs WHERE kind='issue' AND tenant=$1 AND issuer=$2 AND subject=$3 AND integration=ANY($4) ORDER BY created_at DESC, id DESC LIMIT $5"
	// jobListingSQL is the listing of an identity's jobs of every kind, newest first (Store.Jobs, S07-C); jobs_identity_created serves it.
	// S07-E: of one kind ($6) and one state ($7) when they are not empty, and strictly older than the identity's job $8 when it is not empty
	// (a job that is not the identity's, or not under $4, makes the comparison null and the page empty).
	jobListingSQL = "SELECT " + jobFields + " FROM reporting_s01.jobs WHERE tenant=$1 AND issuer=$2 AND subject=$3 AND integration=ANY($4)" +
		jobListingNarrowSQL
	// jobListingNarrowSQL is what narrows and pages a listing of an identity's jobs: the kind, the state and the cursor (S07-E), then the
	// order and the limit.
	jobListingNarrowSQL = " AND ($6='' OR kind=$6) AND ($7='' OR state=$7)" +
		" AND ($8='' OR (created_at,id) < (SELECT b.created_at,b.id FROM reporting_s01.jobs b WHERE b.id=$8 AND b.tenant=$1 AND b.issuer=$2 AND b.subject=$3 AND b.integration=ANY($4)))" +
		" ORDER BY created_at DESC, id DESC LIMIT $5"
	// The label of a batch (S24-B, migration issue_batches, docs/OPERATIONS.md "Batches of issues"). admitBatchSQL counts the jobs the
	// identity already has under a label, in every state and of every age, under any integration: the count an admission of a labelled
	// job holds to MaxIssueBatch under the identity's lock. batchListingSQL is the job listing of one label ($9): a statement of its own,
	// not one more optional predicate of jobListingSQL, so that its plan is the one that reads the label's rows whatever plan the listing
	// without a label has been given. The partial index jobs_identity_batch serves both: the count reads it alone, the listing reads the
	// rows of the label in the order it answers them.
	admitBatchSQL   = labelCountSQL + jobIdentity
	batchListingSQL = "SELECT " + jobFields + " FROM reporting_s01.jobs WHERE tenant=$1 AND issuer=$2 AND subject=$3 AND batch=$9 AND integration=ANY($4)" +
		jobListingNarrowSQL
	// labelCountSQL counts the jobs under a label ($1) and labelRowsSQL reads them, with no identity predicate: admitBatchSQL is the
	// count with the identity's predicate (jobIdentity), and the two as they stand exist only for the test that the policies of 007
	// keep a label to its identity without it (UnscopedBatchQueriesForTests).
	labelCountSQL = `SELECT count(*) FROM reporting_s01.jobs WHERE batch=$1`
	labelRowsSQL  = "SELECT " + jobFields + " FROM reporting_s01.jobs WHERE batch=$1"
)

// BatchStatementsForTests returns the two statements that find jobs by the label of a batch, exactly as the store runs them (the count of
// an admission and the listing of the label's issue jobs), for the test that holds their plans to the index of migration issue_batches.
// Nothing in the platform runs them through this.
func BatchStatementsForTests(batch string) []CapacityStatement {
	return []CapacityStatement{
		{"batch count", admitBatchSQL, func(i r.Identity, _ []string) []any { return []any{batch, i.Tenant, i.Issuer, i.Subject} }},
		{"batch listing", batchListingSQL, func(i r.Identity, integrations []string) []any {
			return []any{i.Tenant, i.Issuer, i.Subject, integrations, r.MaxJobListing, "issue", "", "", batch}
		}},
	}
}

// UnscopedBatchQueriesForTests returns the count of a label's jobs and the read of them with their identity predicates removed, each
// taking the label alone, for the qualification that a label says nothing of another identity's jobs to a connection with a context
// (two identities may use the same label; each sees and counts its own). Nothing in the platform runs them.
func UnscopedBatchQueriesForTests() (count, rows string) { return labelCountSQL, labelRowsSQL }

// CapacityStatement is one of the statements whose plan the capacity qualification holds to the indexes of migration 009 (S04-G): the three
// counts of an admission, taken one at a time, and the issue listing. Args makes its arguments for an identity.
type CapacityStatement struct {
	Name string
	SQL  string
	Args func(i r.Identity, integrations []string) []any
}

// CapacityStatementsForTests returns the statements the platform runs on its hot paths, exactly as it runs them, for the plan test and the
// measurement tool (internal/capacity). Nothing in the platform runs them through this.
func CapacityStatementsForTests() []CapacityStatement {
	identity := func(i r.Identity, _ []string) []any { return []any{i.Tenant, i.Issuer, i.Subject} }
	return []CapacityStatement{
		{"jobs in flight", admitInFlightSQL, identity},
		{"stored results", admitResultsSQL, identity},
		{"admissions in the last hour", admitHourSQL, identity},
		{"issue listing", issueListingSQL, func(i r.Identity, integrations []string) []any {
			return []any{i.Tenant, i.Issuer, i.Subject, integrations, 25}
		}},
		{"job listing", jobListingSQL, func(i r.Identity, integrations []string) []any {
			return []any{i.Tenant, i.Issuer, i.Subject, integrations, 50, "", "", ""}
		}},
	}
}

// AdmissionLockForTests returns the statement that takes an identity's admission lock and the key it takes it on, for the qualification that
// holds one identity's lock and watches another's admission pass it by. Nothing in the platform runs it.
func AdmissionLockForTests(i r.Identity) (sql, key string) { return admitLockSQL, admitLockKey(i) }

func admitLockKey(i r.Identity) string {
	return fmt.Sprintf("reporting.admit:%d:%s:%d:%s:%d:%s", len(i.Tenant), i.Tenant, len(i.Issuer), i.Issuer, len(i.Subject), i.Subject)
}

// Admit stores the job as it is: every kind goes through the same insert. An issue job has no
// number (S03-H): the source product gives it when the worker prepares the document. Inside the one
// transaction of the identity's context it takes the identity's lock, settles a replay of the key (which no quota refuses), counts, and
// only then inserts; a refusal rolls back and changes nothing.
func (s *Store) Admit(ctx context.Context, j r.Job, quotas r.Quotas) (r.Job, error) {
	if e := r.ValidateAdmission(j); e != nil {
		return r.Job{}, e
	}
	quotas, e := quotas.Resolved()
	if e != nil {
		return r.Job{}, e
	}
	var v r.Job
	e = asIdentity(ctx, s.pool, j.Owner.Identity, func(tx pgx.Tx) (err error) {
		if _, err = tx.Exec(ctx, admitLockSQL, admitLockKey(j.Owner.Identity)); err != nil {
			return err
		}
		var replay bool
		o := j.Owner
		if err = tx.QueryRow(ctx, admitReplaySQL, o.Tenant, o.Integration, o.Issuer, o.Subject, j.Kind, j.Key).Scan(&replay); err != nil {
			return err
		}
		if !replay {
			// The bound of a batch (S24-B): the jobs the identity has under the job's label, counted under the identity's lock, so that
			// two admissions under one label count one after the other and the second sees what the first committed. Before the quotas:
			// a full batch stays full, and a quota's refusal says to wait.
			if j.Batch != "" {
				var labelled int
				if err = tx.QueryRow(ctx, admitBatchSQL, j.Batch, o.Tenant, o.Issuer, o.Subject).Scan(&labelled); err != nil {
					return err
				}
				if labelled >= r.MaxIssueBatch {
					return r.ErrBatchFull
				}
			}
			var inFlight, results, lastHour int
			if err = tx.QueryRow(ctx, admitCountSQL, o.Tenant, o.Issuer, o.Subject).Scan(&inFlight, &results, &lastHour); err != nil {
				return err
			}
			switch {
			case inFlight >= quotas.JobsInFlight:
				return &r.QuotaError{Quota: r.QuotaJobsInFlight}
			case results >= quotas.StoredResults && r.MakesStoredResult(j.Kind):
				// An issue makes no stored result (its file is not one, ADR 0026 decision 7), so this quota does not refuse it.
				return &r.QuotaError{Quota: r.QuotaStoredResults}
			case lastHour >= quotas.AdmissionsPerHour:
				return &r.QuotaError{Quota: r.QuotaAdmissionsPerHour}
			}
			if j.LargeRows > 0 {
				var rows int
				if err = tx.QueryRow(ctx, storedRowsSQL, o.Tenant, o.Issuer, o.Subject).Scan(&rows); err != nil {
					return err
				}
				if rows >= quotas.StoredRows {
					return &r.QuotaError{Quota: r.QuotaStoredRows}
				}
			}
		}
		v, err = admit(ctx, tx, j)
		return err
	})
	if e != nil {
		return r.Job{}, e
	}
	return v, nil
}
func admit(ctx context.Context, q querier, j r.Job) (r.Job, error) {
	b, e := json.Marshal(j)
	if e != nil {
		return r.Job{}, e
	}
	// source_expires_at is the job's deadline (ADR 0026). While the job can still publish it is the time after which it may not
	// (r.Job.PublishDeadline: the read's expiry for a snapshot or an issue job, as it always was; for an export the time its file is kept
	// until), and Publish is fenced by it. Once the job has ended it is the time after which the sweep may reduce its payload
	// (r.Job.ReduceAfter): Publish sets it to the result's expiry when the job keeps its result beyond the read, Fail and Cancel bring it
	// back to the read's expiry (keptUntil, readEnd). For a job that keeps nothing all three are the read's expiry, written once, here.
	// The label of the job's batch is written to its column as the payload has it (S24-B): NULL for a job without one.
	var batch *string
	if j.Batch != "" {
		batch = &j.Batch
	}
	v, e := scanJob(q.QueryRow(ctx, admitSQL, j.ID, j.Owner.Tenant, j.Owner.Integration, j.Owner.Issuer, j.Owner.Subject, j.Kind, j.Key, j.RequestHash, j.PublishDeadline(), b, j.SnapshotID, batch))
	var pgerr *pgconn.PgError
	if errors.As(e, &pgerr) && pgerr.Code == "23505" {
		return r.Job{}, r.ErrConflict
	}
	if e != nil {
		return r.Job{}, e
	}
	if v.RequestHash != j.RequestHash {
		return r.Job{}, r.ErrConflict
	}
	return v, nil
}

// The identity predicate of every identity-scoped statement. It is the service's own isolation; the row-level policies of migration 007
// are the database's, and either holds without the other. The statements without the predicate exist only for the test that proves that
// (UnscopedQueriesForTests).
const (
	jobByID       = "SELECT " + jobFields + " FROM reporting_s01.jobs WHERE id=$1"
	jobIdentity   = " AND tenant=$2 AND issuer=$3 AND subject=$4"
	jobsByID      = "SELECT " + jobFields + " FROM reporting_s01.jobs WHERE id=ANY($1)"
	assetByID     = "SELECT data::text,data_sha256,id,kind,tenant,integration,issuer,subject,expires_at FROM reporting_s01.assets WHERE id=$1"
	assetIdentity = " AND tenant=$2 AND issuer=$3 AND subject=$4 AND kind=$5"
)

// UnscopedQueriesForTests returns the statements of Job and of the asset reads (Snapshot, Artifact, Issue) with their identity predicates
// removed, each taking the id alone, for the qualification that a missing predicate leaks nothing to a connection with a context. Nothing in
// the platform runs them.
func UnscopedQueriesForTests() (job, asset string) { return jobByID, assetByID }

func (s *Store) Job(ctx context.Context, i r.Identity, id string) (r.Job, error) {
	var j r.Job
	e := asIdentity(ctx, s.pool, i, func(tx pgx.Tx) (err error) {
		j, err = scanJob(tx.QueryRow(ctx, jobByID+jobIdentity, id, i.Tenant, i.Issuer, i.Subject))
		return err
	})
	return j, e
}

// JobsByID reads the identity's jobs among the ids in one statement, by the primary key (S25-C); see r.Repository.
func (s *Store) JobsByID(ctx context.Context, i r.Identity, ids []string) ([]r.Job, error) {
	if !i.Valid() || !r.ValidJobIDs(ids) {
		return nil, r.ErrInvalid
	}
	return s.jobs(ctx, i, jobsByID+jobIdentity, ids, i.Tenant, i.Issuer, i.Subject)
}

// Cancel cancels a queued job, and a running one of any kind but issue: the source product may
// hold a reservation for a running issue job (S03-H), which therefore finishes, or fails and voids,
// and is returned unchanged.
func (s *Store) Cancel(ctx context.Context, i r.Identity, id string) (r.Job, error) {
	var j r.Job
	e := asIdentity(ctx, s.pool, i, func(tx pgx.Tx) (err error) {
		j, err = scanJob(tx.QueryRow(ctx, `UPDATE reporting_s01.jobs SET
state=CASE WHEN state='queued' OR (state='running' AND kind<>'issue') THEN 'cancelled' ELSE state END,
lease_until=CASE WHEN state='queued' OR (state='running' AND kind<>'issue') THEN NULL ELSE lease_until END
WHERE id=$1 AND tenant=$2 AND issuer=$3 AND subject=$4 RETURNING `+jobFields, id, i.Tenant, i.Issuer, i.Subject))
		if err != nil {
			return err
		}
		// A cancelled job keeps nothing: its payload may be reduced once its read is over (r.Job.ReduceAfter), not when the file it would
		// have made would have been (ADR 0026). Only a job that froze such a time has a later deadline to bring back.
		if end := readEnd(j); j.State == "cancelled" && end != nil {
			_, err = tx.Exec(ctx, `UPDATE reporting_s01.jobs SET source_expires_at=LEAST(source_expires_at,$5) WHERE id=$1 AND tenant=$2 AND issuer=$3 AND subject=$4 AND state='cancelled'`, id, i.Tenant, i.Issuer, i.Subject, end)
		}
		return err
	})
	return j, e
}

// keptUntil is the time a job keeps its result until when that is later than its read's expiry (r.Job.KeepUntil), or nil: what Publish
// sets source_expires_at to, so that a job whose result is kept is not a candidate for reduction until the result's time has passed.
func keptUntil(j r.Job) *time.Time {
	if j.KeepUntil.IsZero() {
		return nil
	}
	return &j.KeepUntil
}

// readEnd is the read's expiry of a job that froze a later time for its result, or nil: what Fail and Cancel bring source_expires_at back
// to, because a job that ends without a result keeps nothing. For a job that froze none the column is the read's expiry already, and a
// job whose payload was reduced (S04-B) has no read left to name: its column stays what it was when the job ended.
func readEnd(j r.Job) *time.Time {
	if j.KeepUntil.IsZero() || j.Prepared.ExpiresAt.IsZero() {
		return nil
	}
	return &j.Prepared.ExpiresAt
}

// unreadableJobSQL fails, at its claim, a job whose payload this binary cannot read ($1 its code, $2 its id). Nothing of the payload is
// trusted, so the read's expiry cannot be taken from it as Fail takes it. An export that froze a later time for its file was admitted
// with that time as its deadline, and would hold its frozen query until then; its deadline is brought back to the latest its read can
// have expired instead: r.MaxReadLifetime ($3, in microseconds) after the job was admitted, never later than it was. Whether the job
// froze such a time is a key of the payload: the key's presence is all that is read, and a job without it keeps its column as it is.
const unreadableJobSQL = `UPDATE reporting_s01.jobs SET state='failed',lease_until=NULL,error_code=$1,
source_expires_at=CASE WHEN kind='export' AND jsonb_typeof(data)='object' AND data ? 'KeepUntil' THEN LEAST(source_expires_at, created_at+$3::bigint*interval '1 microsecond') ELSE source_expires_at END
WHERE id=$2`

// Claim claims the oldest job that is queued, or running with a lease that has run out, by the database's clock. A job whose stored
// payload cannot be decoded (corrupt, or written by a binary this one cannot read) is failed in the transaction of its claim, terminally
// (r.UnreadableJobCode: INTEGRITY_FAILURE, or ISSUE_UNRECONCILED for an issue job that had been claimed before), and Claim goes on to
// the next job, so that nil still means that nothing is claimable. Its kind and its generation come from their own columns, never from
// the payload; nothing is logged.
func (s *Store) Claim(ctx context.Context, lease time.Duration) (*r.Claim, error) {
	return s.claim(ctx, lease, "")
}

// ClaimSmall is Claim that passes by the jobs whose result may be large (S29-A), by the key of their payload: a payload that cannot be read
// is failed by either.
func (s *Store) ClaimSmall(ctx context.Context, lease time.Duration) (*r.Claim, error) {
	return s.claim(ctx, lease, smallJobsWhere)
}

func (s *Store) claim(ctx context.Context, lease time.Duration, where string) (*r.Claim, error) {
	if !r.ValidLease(lease) {
		return nil, r.ErrInvalid
	}
	for {
		claim, failed, e := s.claimNext(ctx, lease, where)
		if e != nil || !failed {
			return claim, e
		}
	}
}

// claimNext claims one job, or fails one that cannot be decoded (the bool is true then and the caller claims again); an error of any
// other kind rolls the transaction back, so that no job is left claimed by a claim that was never answered.
func (s *Store) claimNext(ctx context.Context, lease time.Duration, where string) (*r.Claim, bool, error) {
	tx, e := beginWorker(ctx, s.pool)
	if e != nil {
		return nil, false, e
	}
	defer rollback(ctx, tx)
	var id, kind string
	var prior int64
	e = tx.QueryRow(ctx, `SELECT id,kind,generation FROM reporting_s01.jobs WHERE (state='queued' OR (state='running' AND lease_until<=clock_timestamp()))`+where+` ORDER BY created_at,id FOR UPDATE SKIP LOCKED LIMIT 1`).Scan(&id, &kind, &prior)
	if errors.Is(e, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if e != nil {
		return nil, false, e
	}
	j, e := scanJob(tx.QueryRow(ctx, `UPDATE reporting_s01.jobs SET state='running',generation=generation+1,lease_until=clock_timestamp()+$1*interval '1 microsecond' WHERE id=$2 RETURNING `+jobFields, lease.Microseconds(), id))
	if e == nil {
		if e = tx.Commit(ctx); e != nil {
			return nil, false, e
		}
		return &r.Claim{Job: j}, false, nil
	}
	if !errors.Is(e, r.ErrIntegrity) {
		return nil, false, e
	}
	if _, e = tx.Exec(ctx, unreadableJobSQL, r.UnreadableJobCode(kind, prior), id, r.MaxReadLifetime.Microseconds()); e != nil {
		return nil, false, e
	}
	if e = tx.Commit(ctx); e != nil {
		return nil, false, e
	}
	return nil, true, nil
}
func (s *Store) Publish(ctx context.Context, c r.Claim, p r.Publication) error {
	tx, e := beginWorker(ctx, s.pool)
	if e != nil {
		return e
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = tx.Rollback(cleanup)
	}()
	j, e := scanJob(tx.QueryRow(ctx, "SELECT "+jobFields+" FROM reporting_s01.jobs WHERE id=$1 FOR UPDATE", c.Job.ID))
	if e != nil {
		return e
	}
	var now time.Time
	if e = tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); e != nil {
		return e
	}
	if !r.ClaimValid(j, c, now) {
		return r.ErrLease
	}
	if e = r.ValidatePublication(j, p); e != nil {
		return e
	}
	// Where the content lives is the store's: with an object store the artifact must be an object already put and carry no content, without
	// one it must carry its content and name no object (S04-E). The row never promises what the store cannot serve.
	// A large file is in parts beside its row either way (S29-B), as the rows it was made of are.
	if p.Artifact != nil && len(p.Artifact.Parts) == 0 && (s.objects != nil) != (p.Artifact.Object != "") {
		return r.ErrIntegrity
	}
	// expires is the asset's expiry as the column (S04-B) keeps it: the snapshot's and the artifact's, never the issue record's, which
	// does not expire and which the sweep never deletes.
	type asset struct {
		id, kind string
		value    any
		expires  *time.Time
	}
	var assets []asset
	snapshotID, artifactID := j.SnapshotID, j.ArtifactID
	if p.Snapshot != nil {
		snapshotID = p.Snapshot.ID
		assets = append(assets, asset{p.Snapshot.ID, "snapshot", p.Snapshot, &p.Snapshot.ExpiresAt})
		if p.Snapshot.Result.Large() {
			if e = keepParts(ctx, tx, "snapshot", p.Snapshot.ID, p.Snapshot.Owner, p.Snapshot.Result.Parts, p.Snapshot.ExpiresAt); e != nil {
				return e
			}
		}
	} else {
		artifactID = p.Artifact.ID
		assets = append(assets, asset{p.Artifact.ID, "artifact", p.Artifact, &p.Artifact.ExpiresAt})
		if len(p.Artifact.Parts) > 0 {
			if e = keepParts(ctx, tx, "artifact", p.Artifact.ID, p.Artifact.Owner, p.Artifact.Parts, p.Artifact.ExpiresAt); e != nil {
				return e
			}
		}
		if p.Issue != nil {
			assets = append(assets, asset{p.Issue.ID, "issue", p.Issue, nil})
		}
	}
	for _, a := range assets {
		b, e := json.Marshal(a.value)
		if e != nil {
			return e
		}
		if _, e = tx.Exec(ctx, "INSERT INTO reporting_s01.assets(id,tenant,integration,issuer,subject,kind,data,data_sha256,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7,encode(sha256(convert_to($7::jsonb::text,'UTF8')),'hex'),$8)", a.id, j.Owner.Tenant, j.Owner.Integration, j.Owner.Issuer, j.Owner.Subject, a.kind, b, a.expires); e != nil {
			return e
		}
	}
	// The fence reads the deadline the job was admitted with; the job that succeeds then carries the time its result is kept until, when
	// that is later than its read's expiry (keptUntil; j is the stored job, read under the row's lock above).
	result, e := tx.Exec(ctx, `UPDATE reporting_s01.jobs SET state='succeeded',lease_until=NULL,snapshot_id=$1,artifact_id=$2,source_expires_at=COALESCE($5,source_expires_at)
WHERE id=$3 AND state='running' AND generation=$4 AND lease_until>clock_timestamp() AND source_expires_at>clock_timestamp()`, snapshotID, artifactID, j.ID, c.Job.Generation, keptUntil(j))
	if e != nil {
		return e
	}
	if result.RowsAffected() != 1 {
		return refused(ctx, tx, c)
	}
	return tx.Commit(ctx)
}

// Fail fails a job that is running, at the claim's generation, with a lease that has not run out by
// the store's clock (clock_timestamp()); anything else is ErrLease and changes nothing.
//
// A failed job keeps nothing: its deadline comes back to its read's expiry (readEnd, r.Job.ReduceAfter), so that its payload is reduced as
// that of any job whose read is over. It can only come back: LEAST never moves it later, and for a job that froze no later time it stays.
func (s *Store) Fail(ctx context.Context, c r.Claim, code string) error {
	return s.workerUpdate(ctx, `UPDATE reporting_s01.jobs SET state='failed',lease_until=NULL,error_code=$1,source_expires_at=LEAST(source_expires_at,COALESCE($8,source_expires_at)) WHERE id=$2 AND tenant=$3 AND integration=$4 AND issuer=$5 AND subject=$6 AND state='running' AND generation=$7 AND lease_until>clock_timestamp()`, code, c.Job.ID, c.Job.Owner.Tenant, c.Job.Owner.Integration, c.Job.Owner.Issuer, c.Job.Owner.Subject, c.Job.Generation, readEnd(c.Job))
}

// workerUpdate runs one fenced update in a transaction of the worker scope: exactly one row changes, or it is ErrLease and none does.
func (s *Store) workerUpdate(ctx context.Context, sql string, args ...any) error {
	return asWorker(ctx, s.pool, func(tx pgx.Tx) error {
		result, e := tx.Exec(ctx, sql, args...)
		if e != nil {
			return e
		}
		if result.RowsAffected() != 1 {
			return r.ErrLease
		}
		return nil
	})
}

// ResolveFailure replaces the code ISSUE_UNRECONCILED of a failed issue job with the job's own failure
// code once the source product has voided what it held (S03-H). It applies only to an issue job that is
// failed, at the claim's generation, with that code: anything else is ErrLease and changes nothing. It
// needs no lease, which a failed job has not.
func (s *Store) ResolveFailure(ctx context.Context, c r.Claim, code string) error {
	if code == "" || code == r.ErrUnreconciled.Error() {
		return r.ErrInvalid
	}
	return s.workerUpdate(ctx, `UPDATE reporting_s01.jobs SET error_code=$1 WHERE id=$2 AND tenant=$3 AND integration=$4 AND issuer=$5 AND subject=$6 AND kind='issue' AND state='failed' AND generation=$7 AND error_code=$8`, code, c.Job.ID, c.Job.Owner.Tenant, c.Job.Owner.Integration, c.Job.Owner.Issuer, c.Job.Owner.Subject, c.Job.Generation, r.ErrUnreconciled.Error())
}
func (s *Store) asset(ctx context.Context, i r.Identity, id, kind string, out any) error {
	var row assetRow
	e := asIdentity(ctx, s.pool, i, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, assetByID+assetIdentity, id, i.Tenant, i.Issuer, i.Subject, kind).Scan(row.columns()...)
	})
	if errors.Is(e, pgx.ErrNoRows) {
		return r.ErrNotFound
	}
	if e != nil {
		return e
	}
	return row.decode(out)
}

// assetRow is a row of assets as the asset reads scan it (assetByID's columns), before its payload is decoded and held to the row.
type assetRow struct {
	b                                []byte
	digest, resourceID, resourceKind string
	owner                            r.Owner
	expires                          *time.Time
}

func (a *assetRow) columns() []any {
	return []any{&a.b, &a.digest, &a.resourceID, &a.resourceKind, &a.owner.Tenant, &a.owner.Integration, &a.owner.Issuer, &a.owner.Subject, &a.expires}
}

// decode decodes the payload under its digest into out and holds it to the row's own columns: the id, the owner, the kind, the expiry.
func (a *assetRow) decode(out any) error {
	b, digest, resourceID, resourceKind, owner, expires := a.b, a.digest, a.resourceID, a.resourceKind, a.owner, a.expires
	if e := fixturedb.Decode(b, digest, out); e != nil {
		return e
	}
	// The expiry column is what the sweep deletes by (S04-B): it must be the payload's expiry, as the store wrote it (to the microsecond),
	// or the asset is not served; an issue record has none.
	sameExpiry := func(payload time.Time) bool {
		return expires != nil && expires.Equal(payload.Truncate(time.Microsecond))
	}
	switch v := out.(type) {
	case *r.Snapshot:
		if v.ID != resourceID || v.Owner != owner || resourceKind != "snapshot" || v.Prepared.Context.Owner != v.Owner || v.Prepared.QueryHash != r.QueryHash(v.Query) || !sameExpiry(v.ExpiresAt) {
			return r.ErrIntegrity
		}
	case *r.Artifact:
		// The content is in the row, in the object store or in parts, in exactly one of them; an object is the key of the artifact's own id, with
		// a length and a digest (S04-E), and parts add up to the length they say (S29-B).
		inline := len(v.Content) > 0 && v.Object == "" && len(v.Parts) == 0
		if v.ID != resourceID || v.Owner != owner || resourceKind != "artifact" || !sameExpiry(v.ExpiresAt) || (!inline && !r.ValidArtifactBody(*v)) {
			return r.ErrIntegrity
		}
	case *r.Issue:
		if v.ID != resourceID || v.Owner != owner || resourceKind != "issue" || v.Stamp != r.IssueStamp(v.Number, v.IssuedAt, v.ID) || expires != nil {
			return r.ErrIntegrity
		}
	default:
		return r.ErrIntegrity
	}
	return nil
}
func (s *Store) Snapshot(ctx context.Context, i r.Identity, id string) (r.Snapshot, error) {
	var v r.Snapshot
	e := s.asset(ctx, i, id, "snapshot", &v)
	return v, e
}
func (s *Store) Artifact(ctx context.Context, i r.Identity, id string) (r.Artifact, error) {
	var v r.Artifact
	e := s.asset(ctx, i, id, "artifact", &v)
	return v, e
}

// Issue answers the issue record with the cancellation of its document, when there is one (S24-A): one statement, the record's row and
// the cancellation's beside it, both the identity's.
func (s *Store) Issue(ctx context.Context, i r.Identity, id string) (r.Issue, error) {
	var v r.Issue
	e := asIdentity(ctx, s.pool, i, func(tx pgx.Tx) (err error) {
		v, err = readIssue(ctx, tx, i, id)
		return err
	})
	if e != nil {
		return r.Issue{}, e
	}
	return v, nil
}
func (s *Store) Issues(ctx context.Context, i r.Identity, integrations []string, limit int) ([]r.Job, error) {
	return s.listing(ctx, i, integrations, limit, r.MaxIssueListing, issueListingSQL)
}
func (s *Store) Jobs(ctx context.Context, i r.Identity, l r.JobListing) ([]r.Job, error) {
	if !l.Valid() {
		return nil, r.ErrInvalid
	}
	if l.Batch != "" {
		// The jobs of one label (S24-B): the same page, by the statement that reads the label's rows.
		return s.listing(ctx, i, l.Integrations, l.Limit, r.MaxJobListing, batchListingSQL, l.Kind, l.State, l.Before, l.Batch)
	}
	return s.listing(ctx, i, l.Integrations, l.Limit, r.MaxJobListing, jobListingSQL, l.Kind, l.State, l.Before)
}

// listing runs one of the listing statements as the identity, newest first, at most limit (1..most) jobs; extra are the job
// listing's kind, state and cursor, and the label of a batch's listing.
func (s *Store) listing(ctx context.Context, i r.Identity, integrations []string, limit, most int, sql string, extra ...any) ([]r.Job, error) {
	if limit < 1 || limit > most || !i.Valid() || len(integrations) == 0 {
		return nil, r.ErrInvalid
	}
	return s.jobs(ctx, i, sql, append([]any{i.Tenant, i.Issuer, i.Subject, integrations, limit}, extra...)...)
}

// jobs runs a statement that answers job rows as the identity: every row must read as a job, or none is answered.
func (s *Store) jobs(ctx context.Context, i r.Identity, sql string, args ...any) ([]r.Job, error) {
	out := []r.Job{}
	e := asIdentity(ctx, s.pool, i, func(tx pgx.Tx) error {
		rows, e := tx.Query(ctx, sql, args...)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			j, e := scanJob(rows)
			if e != nil {
				return e
			}
			out = append(out, j)
		}
		return rows.Err()
	})
	if e != nil {
		return nil, e
	}
	return out, nil
}

var _ r.Repository = (*Store)(nil)

// OnPoolForTests is a store over a pool the test made (one of a single connection, say, to show that no context outlives its call). It checks
// nothing and is not a way to open a store: production opens through OpenProduction, the fixture through Open.
func OnPoolForTests(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }
