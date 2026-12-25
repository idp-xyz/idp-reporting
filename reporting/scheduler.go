package reporting

import (
	"context"
	"errors"
	"strconv"
	"time"
)

// Schedules is the service of scheduled reports (S16-A): the person's routes (create, list, read, pause, resume, delete, the runs) and the
// scheduler's Tick. It submits every run through the Service, as the run's owner, exactly as the owner's own POST /snapshot-jobs and
// POST /exports do: the same admission, the same quotas, the same source authority.
type Schedules struct {
	svc     *Service
	store   ScheduleStore
	limit   int
	resolve func(Identity) (Principal, bool)
	reports ReportSource
	deliver Deliverer
	audit   AuditLog
	now     func() time.Time
}

// ScheduleOptions composes Schedules. Resolve answers the principal an identity is bound as now (the bindings in force: a run acts with the
// owner's current products and roles, never with what they were when the schedule was made); false for an identity no binding names any more.
// Limit is the schedules one identity may hold (0: DefaultSchedulesPerIdentity, at most MaxSchedulesPerIdentity). Deliver, when set, is told
// of every run that ends; Audit, when set, records each run's end as the owner's schedule.run event. Reports is where the reports a schedule
// may name are found (S28-E); without it a schedule of a report is ErrUnsupported.
type ScheduleOptions struct {
	Store   ScheduleStore
	Resolve func(Identity) (Principal, bool)
	Limit   int
	Reports ReportSource
	Deliver Deliverer
	Audit   AuditLog
}

// NewSchedules refuses (ErrInvalid) a missing service, store or resolver and a limit out of bounds.
func NewSchedules(svc *Service, o ScheduleOptions) (*Schedules, error) {
	if svc == nil || o.Store == nil || o.Resolve == nil || o.Limit < 0 || o.Limit > MaxSchedulesPerIdentity {
		return nil, ErrInvalid
	}
	if o.Limit == 0 {
		o.Limit = DefaultSchedulesPerIdentity
	}
	return &Schedules{svc: svc, store: o.Store, limit: o.Limit, resolve: o.Resolve, reports: o.Reports, deliver: o.Deliver, audit: o.Audit, now: svc.now}, nil
}

// Limit is the schedules one identity may hold.
func (s *Schedules) Limit() int { return s.limit }

// Delivers says whether runs that end are delivered (a webhook, an email, or both behind one fan-out: delivery.Multi). With a deliverer
// that takes some tenants' runs only (TenantDeliverer), it says that there is one, not that every tenant's run has somewhere to go.
func (s *Schedules) Delivers() bool { return s.deliver != nil }

// delivers says whether a run of the tenant is delivered: there is a deliverer, and it takes that tenant's runs.
func (s *Schedules) delivers(tenant string) bool {
	if s.deliver == nil {
		return false
	}
	if d, ok := s.deliver.(TenantDeliverer); ok {
		return d.DeliversTo(tenant)
	}
	return true
}

// ScheduleView is what the API shows of a schedule: the definition as the person wrote it (a query and its as_of rule, or a report), its state
// and its next occurrence.
type ScheduleView struct {
	ID          string           `json:"schedule_id"`
	Name        string           `json:"name"`
	Integration string           `json:"integration_id"`
	State       string           `json:"state"`
	Recurrence  Recurrence       `json:"recurrence"`
	AsOf        string           `json:"as_of,omitempty"`
	Format      string           `json:"export_format,omitempty"`
	Query       *QuerySpec       `json:"query,omitempty"`
	Report      *ScheduledReport `json:"report,omitempty"`
	NextRunAt   string           `json:"next_run_at,omitempty"`
	CreatedAt   string           `json:"created_at"`
}

// RunView is what the API shows of a run: its occurrence, its state, the jobs it submitted (read through GET /jobs/{id}), their results once
// they succeeded (GET /snapshots/{id}/rows, GET /artifacts/{id}/content) and its delivery. Expired and ResultExpiresAt say of a run that
// succeeded what its last job's view says of itself (S25-C, ADR 0026 decision 8): whether the results are still served, and until when.
// The snapshot and the file of a run are kept results of one class made from one read, so one time holds for both. Report is which version of
// a scheduled report the run asked, and with which values, as its job says it; absent of a run that submitted none.
type RunView struct {
	ID          string `json:"run_id"`
	ScheduleID  string `json:"schedule_id"`
	DueAt       string `json:"due_at"`
	State       string `json:"state"`
	AsOf        string `json:"as_of"`
	SnapshotJob string `json:"snapshot_job_id,omitempty"`
	ExportJob   string `json:"export_job_id,omitempty"`
	SnapshotID  string `json:"snapshot_id,omitempty"`
	ArtifactID  string `json:"artifact_id,omitempty"`
	Format      string `json:"export_format,omitempty"`
	ErrorCode   string `json:"error_code,omitempty"`
	Delivery    string `json:"delivery"`
	FinishedAt  string `json:"finished_at,omitempty"`
	Expired     bool   `json:"expired,omitempty"`

	ResultExpiresAt string `json:"result_expires_at,omitempty"`

	Report *ReportRun `json:"report,omitempty"`
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func scheduleView(v Schedule) ScheduleView {
	view := ScheduleView{ID: v.ID, Name: v.Name, Integration: v.Owner.Integration, State: v.State, Recurrence: v.Recurrence, AsOf: v.AsOf, Format: v.Format, Report: v.Report.Clone(), NextRunAt: stamp(v.NextRunAt), CreatedAt: stamp(v.CreatedAt)}
	if v.Report == nil {
		view.Query = &v.Query
	}
	return view
}

func runView(v ScheduleRun) RunView {
	return RunView{ID: v.ID, ScheduleID: v.ScheduleID, DueAt: stamp(v.DueAt), State: v.State, AsOf: v.Query.AsOf, SnapshotJob: v.SnapshotJob, ExportJob: v.ExportJob, SnapshotID: v.SnapshotID, ArtifactID: v.ArtifactID, Format: v.Format, ErrorCode: v.ErrorCode, Delivery: v.Delivery, FinishedAt: stamp(v.FinishedAt)}
}

// validated is the person's request checked as the service checks a snapshot's before it asks the source: the caller holds the product, the
// dataset is in the published catalog and the query fits it. It reads no row and prepares no read: each run does, as its owner, when it runs.
func (s *Schedules) validated(ctx context.Context, p Principal, q QuerySpec) (QuerySpec, Owner, error) {
	q = Normalize(q)
	c, sc, e := s.svc.source(p, q.Integration)
	if e != nil {
		return q, Owner{}, e
	}
	catalog, e := c.Adapter.DescribeCatalog(ctx, sc)
	if e != nil {
		return q, Owner{}, e
	}
	var d *Dataset
	for n := range catalog {
		if catalog[n].Ref == q.Dataset {
			if d != nil {
				return q, Owner{}, ErrIntegrity
			}
			d = &catalog[n]
		}
	}
	if d == nil {
		return q, Owner{}, ErrUnsupported
	}
	if e = ValidateQuery(q, *d); e != nil {
		return q, Owner{}, e
	}
	return q, sc.Owner, nil
}

// exportFormat is the service's format for a schedule's: "" for none, ErrUnsupported for one the service does not write.
func (s *Schedules) exportFormat(f string) error {
	switch f {
	case "":
		return nil
	case "xlsx":
		if s.svc.writers[""] == nil {
			return ErrUnsupported
		}
		return nil
	}
	if !validFormat(f) || s.svc.writers[f] == nil {
		return ErrUnsupported
	}
	return nil
}

// planned resolves a scheduled report as a run would now, and holds its query to the catalog: what a creation and a resumption check. It
// answers the report with the names it has now and whose product it asks.
func (s *Schedules) planned(ctx context.Context, p Principal, of ScheduledReport, format string) (ScheduledReport, Owner, error) {
	if s.reports == nil {
		return ScheduledReport{}, Owner{}, ErrUnsupported
	}
	plan, e := s.reports.Plan(ctx, p, of, format, s.now())
	if e != nil {
		return ScheduledReport{}, Owner{}, e
	}
	_, owner, e := s.validated(ctx, p, plan.Query)
	return plan.Report, owner, e
}

// Create makes a schedule of the caller's, active, under its Idempotency-Key. The as_of rule of a query defaults to run_date; a schedule of a
// report has neither.
func (s *Schedules) Create(ctx context.Context, p Principal, in ScheduleInput, key string) (ScheduleView, error) {
	if !validKey(key) || !ValidScheduleName(in.Name) {
		return ScheduleView{}, ErrInvalid
	}
	if in.Report != nil {
		if !in.Report.asked() || in.AsOf != "" || !noQuery(in.Query) {
			return ScheduleView{}, ErrInvalid
		}
	} else if noQuery(in.Query) {
		return ScheduleView{}, ErrInvalid
	} else if in.AsOf == "" {
		in.AsOf = AsOfRunDate
	}
	if in.Report == nil && in.AsOf != AsOfRunDate && in.AsOf != AsOfPreviousDay && in.AsOf != AsOfFixed {
		return ScheduleView{}, ErrInvalid
	}
	if e := in.Recurrence.Validate(); e != nil {
		return ScheduleView{}, e
	}
	if e := s.exportFormat(in.Format); e != nil {
		return ScheduleView{}, e
	}
	v := Schedule{ID: NewID(), Key: key, Name: in.Name, Format: in.Format, AsOf: in.AsOf, Recurrence: in.Recurrence}
	if in.Report != nil {
		named, owner, e := s.planned(ctx, p, *in.Report, in.Format)
		if e != nil {
			return ScheduleView{}, e
		}
		v.Report, v.Owner = &named, owner
	} else {
		q, owner, e := s.validated(ctx, p, in.Query)
		if e != nil {
			return ScheduleView{}, e
		}
		in.Query, v.Query, v.Owner = q, q, owner
	}
	// What the person asked, without the names the service adds: a report renamed since does not make a repeated request another one.
	v.RequestHash = Digest(in)
	var e error
	if e = ValidateSchedule(v); e != nil {
		return ScheduleView{}, e
	}
	v, e = s.store.CreateSchedule(ctx, v, s.limit)
	if e != nil {
		return ScheduleView{}, e
	}
	return scheduleView(v), nil
}

// own reads one of the caller's schedules under a product the caller holds now.
func (s *Schedules) own(ctx context.Context, p Principal, id string) (Schedule, error) {
	if !p.Identity.Valid() || !validID(id) {
		return Schedule{}, ErrNotFound
	}
	v, e := s.store.Schedule(ctx, p.Identity, id)
	if e != nil {
		return Schedule{}, e
	}
	if _, _, e = s.svc.source(p, v.Owner.Integration); e != nil {
		return Schedule{}, e
	}
	return v, nil
}

// Get reads one of the caller's schedules.
func (s *Schedules) Get(ctx context.Context, p Principal, id string) (ScheduleView, error) {
	v, e := s.own(ctx, p, id)
	if e != nil {
		return ScheduleView{}, e
	}
	return scheduleView(v), nil
}

// List is one page of the caller's schedules, newest first, under the products the caller holds now.
func (s *Schedules) List(ctx context.Context, p Principal, l ScheduleListing) ([]ScheduleView, error) {
	if !p.Identity.Valid() || !l.Valid(MaxScheduleListing) {
		return nil, ErrInvalid
	}
	all, e := s.store.Schedules(ctx, p.Identity, l)
	if e != nil {
		return nil, e
	}
	held := s.svc.held(p)
	out := []ScheduleView{}
	for _, v := range all {
		for _, h := range held {
			if h == v.Owner.Integration {
				out = append(out, scheduleView(v))
				break
			}
		}
	}
	return out, nil
}

// SetState pauses, resumes or deletes one of the caller's schedules. A resumption checks the query against the catalog again, as a creation
// does: a schedule whose dataset was withdrawn is not resumed, and neither is one whose report cannot be run as it asks.
func (s *Schedules) SetState(ctx context.Context, p Principal, id, state string) (ScheduleView, error) {
	if state != ScheduleActive && state != SchedulePaused && state != ScheduleDeleted {
		return ScheduleView{}, ErrInvalid
	}
	v, e := s.own(ctx, p, id)
	if e != nil {
		return ScheduleView{}, e
	}
	if state == ScheduleActive && v.State != ScheduleActive {
		if v.Report != nil {
			_, _, e = s.planned(ctx, p, *v.Report, v.Format)
		} else {
			_, _, e = s.validated(ctx, p, v.Query)
		}
		if e != nil {
			return ScheduleView{}, e
		}
	}
	if v, e = s.store.SetScheduleState(ctx, p.Identity, id, state); e != nil {
		return ScheduleView{}, e
	}
	return scheduleView(v), nil
}

// Runs is one page of a schedule's runs, newest occurrence first.
func (s *Schedules) Runs(ctx context.Context, p Principal, id string, l ScheduleListing) ([]RunView, error) {
	if !l.Valid(MaxRunListing) {
		return nil, ErrInvalid
	}
	if _, e := s.own(ctx, p, id); e != nil {
		return nil, e
	}
	runs, e := s.store.ScheduleRuns(ctx, p.Identity, id, l)
	if e != nil {
		return nil, e
	}
	// Until when a run's results are served is its last job's to say. The jobs of a page are read together; a run that succeeded and whose
	// job is not there, not its owner's or not succeeded is a store that does not agree with itself, and the page fails closed as the
	// listings of jobs and issues do. The source is not asked: a time is not an authorization, and every read of a result asks.
	// The run of a report is described by its job too, in whatever state it is: the version it asked is known nowhere else.
	ids := []string{}
	for _, v := range runs {
		if id := v.describedBy(); id != "" {
			ids = append(ids, id)
		}
	}
	jobs := map[string]Job{}
	if len(ids) > 0 {
		all, e := s.svc.repo.JobsByID(ctx, p.Identity, ids)
		if e != nil {
			return nil, e
		}
		for _, j := range all {
			jobs[j.ID] = j
		}
	}
	out := make([]RunView, 0, len(runs))
	for _, v := range runs {
		view := runView(v)
		j, ok := jobs[v.describedBy()]
		if v.Report != nil && ok && j.Owner == v.Owner {
			view.Report, view.AsOf = j.Report.Clone(), j.Query.AsOf
		}
		if v.State == RunSucceeded {
			if !ok || j.Owner != v.Owner || j.State != "succeeded" {
				return nil, ErrIntegrity
			}
			if view.Expired = s.svc.expired(j); !view.Expired {
				view.ResultExpiresAt = servedUntil(j)
			}
		}
		out = append(out, view)
	}
	return out, nil
}

// lastJob is the job whose result ended the run: its export's, or its snapshot's when the schedule asks for no file.
func (v ScheduleRun) lastJob() string {
	if v.ExportJob != "" {
		return v.ExportJob
	}
	return v.SnapshotJob
}

// describedBy is the job a listing reads for a run: the last one of a run that succeeded, and the snapshot's of any other run of a report.
func (v ScheduleRun) describedBy() string {
	if v.State == RunSucceeded {
		return v.lastJob()
	}
	if v.Report != nil {
		return v.SnapshotJob
	}
	return ""
}

// Notification is what a delivery says of a run that ended: whose it is, which occurrence, how it ended and the ids of its results. It carries
// no value of the report: no row, no query, no name. The receiver reads the results, if it is to, with the owner's own access, through the
// routes whose source authority decides every read.
type Notification struct {
	Event       string `json:"event"`
	RunID       string `json:"run_id"`
	ScheduleID  string `json:"schedule_id"`
	Tenant      string `json:"tenant"`
	Issuer      string `json:"issuer"`
	Subject     string `json:"subject"`
	Integration string `json:"integration_id"`
	DueAt       string `json:"due_at"`
	FinishedAt  string `json:"finished_at"`
	State       string `json:"state"`
	SnapshotID  string `json:"snapshot_id,omitempty"`
	ArtifactID  string `json:"artifact_id,omitempty"`
	Format      string `json:"export_format,omitempty"`
	ErrorCode   string `json:"error_code,omitempty"`
	Attempt     int    `json:"attempt"`
	SentAt      string `json:"sent_at"`
}

// NotificationEvent is the one event a delivery carries.
const NotificationEvent = "schedule.run.finished"

// The outcomes of one delivery attempt: the fixed words of the log and the metrics. Retry says which are tried again.
const (
	DeliveryOutcomeDelivered   = "delivered"    // a 2xx answer
	DeliveryOutcomeRejected    = "rejected"     // a 4xx answer other than 408 and 429: the receiver refused it, it is not tried again
	DeliveryOutcomeRedirected  = "redirected"   // a 3xx answer: redirects are never followed, it is not tried again
	DeliveryOutcomeThrottled   = "throttled"    // 408 or 429
	DeliveryOutcomeServerError = "server_error" // a 5xx answer
	DeliveryOutcomeUnreachable = "unreachable"  // no answer: the connection, TLS or the timeout failed
)

// DeliveryResult is one attempt's outcome and the HTTP status of the answer (0 without one).
type DeliveryResult struct {
	Outcome string
	Status  int
}

// Retry says whether the outcome is tried again (within MaxDeliveryAttempts).
func (d DeliveryResult) Retry() bool {
	return d.Outcome == DeliveryOutcomeThrottled || d.Outcome == DeliveryOutcomeServerError || d.Outcome == DeliveryOutcomeUnreachable
}

// Deliverer delivers a notification: delivery/webhook (S16-A), delivery/email (S16-B, to the owner's address of the bindings), and
// delivery.Multi, which gives one notification to each of them and answers one result. It is the deployment's: no route configures one.
type Deliverer interface {
	Deliver(ctx context.Context, n Notification) DeliveryResult
}

// TenantDeliverer is a Deliverer that takes the runs of some tenants only (S16-C, ADR 0020's second amendment: a webhook endpoint per
// tenant, and none for a tenant the deployment gave none). DeliversTo says whether a run of the tenant has anywhere to go. The scheduler
// asks it when a run ends and before every attempt: a run of a tenant it does not deliver to ends with delivery none, exactly as every run
// does without a deliverer, and is never given to Deliver. A Deliverer that is not one takes every tenant's runs.
type TenantDeliverer interface {
	Deliverer
	DeliversTo(tenant string) bool
}

// DeliveryRecord is one attempt as the scheduler reports it, for the log: ids, the attempt's number, its outcome word and status, and the
// delivery's state after it.
type DeliveryRecord struct {
	RunID, ScheduleID string
	Attempt           int
	Outcome           string
	Status            int
	Delivery          string
}

// TickResult is what one Tick did: the runs it started, the runs it advanced, and every delivery attempt.
type TickResult struct {
	Started    int
	Advanced   int
	Lost       int // runs whose lease was lost before their advance was recorded
	Deliveries []DeliveryRecord
}

// The scheduler's batch per Tick.
const (
	tickStartBatch = 32
	tickClaimBatch = 16
	// advanceTimeout bounds one run's advance: a submission (bounded by WorkTimeout) and a delivery, within RunLease.
	advanceTimeout = 90 * time.Second
)

// Tick is one pass of the scheduler: it starts the runs that are due, then advances the runs whose time to be looked at has come. Several
// servers may tick at once: the store's locks and leases give each run to one of them. An error of the store ends the pass; a run's own
// failure is recorded on the run.
func (s *Schedules) Tick(ctx context.Context) (TickResult, error) {
	var res TickResult
	n, e := s.store.StartDueRuns(ctx, tickStartBatch)
	res.Started = n
	if e != nil {
		return res, e
	}
	// One claim at a time, so that each run's lease starts when its advance does.
	for n := 0; n < tickClaimBatch; n++ {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		claims, e := s.store.ClaimRuns(ctx, RunLease, 1)
		if e != nil {
			return res, e
		}
		if len(claims) == 0 {
			break
		}
		c := claims[0]
		run, recheck, delivered, ok := s.advance(ctx, c)
		if !ok {
			// The pass was stopped inside the advance: nothing is recorded, the lease runs out and the run is claimed again.
			continue
		}
		res.Deliveries = append(res.Deliveries, delivered...)
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		e = s.store.UpdateRun(uctx, c, run, recheck)
		cancel()
		switch {
		case errors.Is(e, ErrLease):
			res.Lost++
		case e != nil:
			return res, e
		default:
			res.Advanced++
		}
	}
	return res, nil
}

// advance moves a claimed run on by what can be done now, and says when to look at it again. ok is false when ctx ended inside it.
func (s *Schedules) advance(parent context.Context, c RunClaim) (run ScheduleRun, recheck time.Duration, delivered []DeliveryRecord, ok bool) {
	ctx, cancel := context.WithTimeout(parent, advanceTimeout)
	defer cancel()
	run, recheck = c.Run, RunRecheck
	now := s.now()
	end := func(state, code string) {
		run.State, run.ErrorCode, run.FinishedAt = state, code, now
	}
	if RunOpen(run.State) {
		if !now.Before(run.CreatedAt.Add(RunMaxDuration)) {
			end(RunFailed, RunTimeoutCode)
		} else if done := s.step(ctx, c, &run, &recheck, end); !done {
			return run, 0, nil, false
		}
		if parent.Err() != nil {
			return run, 0, nil, false
		}
		if !RunOpen(run.State) {
			if s.delivers(run.Owner.Tenant) {
				run.Delivery = DeliveryPending
			}
			s.recordEnd(ctx, run)
		}
	}
	switch {
	case run.Delivery != DeliveryPending || RunOpen(run.State):
	case !s.delivers(run.Owner.Tenant):
		// The delivery was owed when the run ended and has nowhere to go now: the deployment restarted without the deliverer, or without the
		// endpoint of this run's tenant (S16-C). It is settled failed, without an attempt and without a record of one, so that the run is
		// not claimed again for ever and the retention can remove it.
		run.Delivery = DeliveryFailed
	default:
		n := Notification{Event: NotificationEvent, RunID: run.ID, ScheduleID: run.ScheduleID, Tenant: run.Owner.Tenant, Issuer: run.Owner.Issuer, Subject: run.Owner.Subject,
			Integration: run.Owner.Integration, DueAt: stamp(run.DueAt), FinishedAt: stamp(run.FinishedAt), State: run.State, SnapshotID: run.SnapshotID, ArtifactID: run.ArtifactID,
			Format: run.Format, ErrorCode: run.ErrorCode, Attempt: run.Attempts + 1, SentAt: stamp(now)}
		result := s.deliver.Deliver(ctx, n)
		if parent.Err() != nil {
			return run, 0, nil, false
		}
		run.Attempts++
		switch {
		case result.Outcome == DeliveryOutcomeDelivered:
			run.Delivery = DeliveryDelivered
		case result.Retry() && run.Attempts < MaxDeliveryAttempts:
			recheck = min(DeliveryBackoff<<(run.Attempts-1), DeliveryMaxBackoff)
		default:
			run.Delivery = DeliveryFailed
		}
		delivered = append(delivered, DeliveryRecord{RunID: run.ID, ScheduleID: run.ScheduleID, Attempt: run.Attempts, Outcome: result.Outcome, Status: result.Status, Delivery: run.Delivery})
	}
	return run, recheck, delivered, true
}

// step does the one thing an open run waits for: its start (the snapshot's submission), the end of its snapshot job (and the export's
// submission), or the end of its export job. done is false when ctx ended before an answer.
func (s *Schedules) step(ctx context.Context, c RunClaim, run *ScheduleRun, recheck *time.Duration, end func(state, code string)) (done bool) {
	// refusal ends the run by an error of a submission: the owner's or the source's refusal, a quota, or a code; an outage of the source
	// product before the run started is tried again, within RunMaxWait of the occurrence.
	refusal := func(e error, starting bool) bool {
		var report *ReportRefusal
		switch {
		case ctx.Err() != nil:
			return false
		case errors.As(e, &report):
			end(RunRefused, report.Code)
		case errors.Is(e, ErrDenied) || errors.Is(e, ErrRoleDenied):
			end(RunRefused, codeOfRefusal(e))
		case errors.Is(e, ErrUnavailable) && starting && s.now().Before(run.CreatedAt.Add(RunMaxWait)):
			*recheck = RunRetry
		case errors.Is(e, ErrQuota):
			end(RunFailed, "QUOTA_EXCEEDED")
		default:
			end(RunFailed, errorCode(e))
		}
		return true
	}
	principal := func() (Principal, bool) {
		p, bound := s.resolve(run.Owner.Identity)
		switch {
		case !bound || p.Identity != run.Owner.Identity:
			end(RunRefused, ErrDenied.Error())
			return Principal{}, false
		case !p.Has(RoleViewer):
			// The role a person needs to submit the same jobs (POST /snapshot-jobs, POST /exports: a viewer's, S12-A).
			end(RunRefused, ErrRoleDenied.Error())
			return Principal{}, false
		}
		return p, true
	}
	switch run.State {
	case RunDue:
		if c.ScheduleState != ScheduleActive {
			end(RunCancelled, "SCHEDULE_"+map[string]string{SchedulePaused: "PAUSED", ScheduleDeleted: "DELETED"}[c.ScheduleState])
			return true
		}
		p, ok := principal()
		if !ok {
			return true
		}
		// A scheduled run's snapshot is what its owner asked to have later: a kept result, like the run's export (ADR 0026 decision 3).
		v, e := s.submit(ctx, p, run)
		if e != nil {
			return refusal(e, true)
		}
		run.SnapshotJob, run.State = v.ID, RunSnapshot
		return true
	case RunSnapshot, RunExport:
		id := run.SnapshotJob
		if run.State == RunExport {
			id = run.ExportJob
		}
		j, e := s.svc.repo.Job(ctx, run.Owner.Identity, id)
		if e != nil {
			return refusal(e, false)
		}
		switch j.State {
		case "queued", "running":
			return true
		case "failed":
			end(RunFailed, j.ErrorCode)
			return true
		case "cancelled":
			end(RunCancelled, JobCancelledCode)
			return true
		}
		// The job succeeded: its result is read through the service as the owner, so that the source product's authority over it is asked
		// now, as it is when the owner polls the job.
		p, ok := principal()
		if !ok {
			return true
		}
		v, e := s.svc.Job(ctx, p, id)
		if e != nil {
			return refusal(e, false)
		}
		if run.State == RunExport {
			run.ArtifactID = v.ArtifactID
			end(RunSucceeded, "")
			return true
		}
		run.SnapshotID = v.SnapshotID
		if run.Format == "" {
			end(RunSucceeded, "")
			return true
		}
		o := ExportOptions{Format: run.Format}
		if run.Report != nil {
			if j.Report == nil || s.reports == nil {
				return refusal(ErrIntegrity, false)
			}
			file, e := s.reports.File(ctx, p, *j.Report, run.Format)
			if e != nil {
				return refusal(e, false)
			}
			o.Presentation, o.OfReport = &file, true
		}
		x, e := s.svc.SubmitExportWith(ctx, p, v.SnapshotID, o, "schedule:"+run.ID)
		if e != nil {
			return refusal(e, false)
		}
		run.ExportJob, run.State = x.ID, RunExport
		return true
	}
	return true
}

// submit admits a run's snapshot. A report is resolved here, when the run starts: the version offered now, its relative dates on the day of the
// occurrence. The key names the version, so that a scheduler that takes the run over after another version was published submits that one
// and is not refused for the first (whose job, if it was admitted at all, is then nobody's and ends as any abandoned job does).
func (s *Schedules) submit(ctx context.Context, p Principal, run *ScheduleRun) (JobView, error) {
	if run.Report == nil {
		return s.svc.SubmitKeptSnapshot(ctx, p, run.Query, "schedule:"+run.ID)
	}
	if s.reports == nil {
		return JobView{}, ErrUnsupported
	}
	plan, e := s.reports.Plan(ctx, p, *run.Report, run.Format, run.DueAt)
	if e != nil {
		return JobView{}, e
	}
	if plan.Query.Integration != run.Owner.Integration {
		return JobView{}, ErrIntegrity
	}
	return s.svc.SubmitKeptReportRun(ctx, p, plan.Query, plan.Run, "schedule:"+run.ID+":"+strconv.Itoa(plan.Run.Version))
}

// codeOfRefusal is the code of a refused run: the role's or the scope's.
func codeOfRefusal(e error) string {
	if errors.Is(e, ErrRoleDenied) {
		return ErrRoleDenied.Error()
	}
	return ErrDenied.Error()
}

// recordEnd records the run's end as its owner's schedule.run event, when the scheduler has an audit; a failure to record does not hold the
// run (a schedule's run is not one of the actions that must not run unrecorded: it has run).
func (s *Schedules) recordEnd(ctx context.Context, run ScheduleRun) {
	if s.audit == nil {
		return
	}
	outcome := map[string]string{RunSucceeded: "succeeded", RunFailed: "failed", RunRefused: "refused", RunCancelled: "refused"}[run.State]
	code := run.ErrorCode
	if len(code) > 64 {
		code = code[:64]
	}
	_ = s.audit.Record(context.WithoutCancel(ctx), AuditEvent{ID: NewID(), Identity: run.Owner.Identity, Action: "schedule.run", ObjectKind: "schedule", ObjectID: run.ScheduleID, Outcome: outcome, Code: code})
}
