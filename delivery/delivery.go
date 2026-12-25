// Package delivery composes the deliverers of a scheduled run's notification (S16-B, docs/S16B_SCOPE.md, the amendment of
// docs/ADR_0020_SCHEDULED_REPORTS.md): Multi gives one notification to each deliverer the deployment configured (delivery/webhook,
// delivery/email) and answers the scheduler one result, so that the scheduler's one retry policy covers them all. Each deliverer stays what
// it is; a deliverer that is not configured is simply absent. Nothing of a notification is kept here.
//
// Since S16-C (docs/S16C_SCOPE.md, the second amendment) a deliverer may take the runs of some tenants only (reporting.TenantDeliverer: the
// webhook of a deployment whose tenants have endpoints of their own, webhook.ByTenant). Multi gives a notification to the deliverers that
// take its tenant and to no other, and says of a tenant whether any of them does.
package delivery

import (
	"context"
	"errors"

	r "idp.local/reporting/reporting"
)

// Named is one deliverer under the fixed word the log calls it by ("webhook", "email").
type Named struct {
	Name      string
	Deliverer r.Deliverer
}

// Attempt is one deliverer's attempt as Multi reports it: the deliverer's word, the run's and the schedule's platform ids, the attempt's
// number and the outcome word with the status the deliverer gave (an HTTP status, an SMTP reply code, 0 without one). Nothing of the owner
// and nothing of what was sent.
//
// Endpoint is the kind of endpoint that took the attempt, for a deliverer that has more than one and says which (Routed): one of its fixed
// words, never an endpoint, a host or a tenant; empty for every other deliverer.
type Attempt struct {
	Deliverer         string
	RunID, ScheduleID string
	Attempt           int
	Outcome           string
	Status            int
	Endpoint          string
}

// Routed is a deliverer with more than one endpoint that says, in a fixed word, which kind of endpoint takes a tenant's notifications
// (webhook.ByTenant: "tenant" for the tenant's own endpoint, "default" for the deployment's). Multi reports the word with the attempt, so
// that the log can say which kind of endpoint an attempt went to without naming one.
type Routed interface {
	EndpointKind(tenant string) string
}

// takes says whether a deliverer takes the runs of the tenant: one that does not say (reporting.TenantDeliverer) takes every tenant's.
func takes(d r.Deliverer, tenant string) bool {
	t, ok := d.(r.TenantDeliverer)
	return !ok || t.DeliversTo(tenant)
}

// ErrConfig is the refusal of a composition: no deliverer, one without a name or without a deliverer, or a name used twice.
var ErrConfig = errors.New("delivery: at least one deliverer, each with a name of its own")

// Multi is the fan-out: one notification to every deliverer, one result back.
type Multi struct {
	deliverers []Named
	report     func(Attempt)
}

// NewMulti composes the deliverers in the order given. report, when set, is told of each deliverer's attempt as it ends (the server logs it);
// it is called on the scheduler's goroutine, inside Deliver.
func NewMulti(report func(Attempt), deliverers ...Named) (*Multi, error) {
	if len(deliverers) == 0 {
		return nil, ErrConfig
	}
	seen := map[string]bool{}
	for _, d := range deliverers {
		if d.Name == "" || d.Deliverer == nil || seen[d.Name] {
			return nil, ErrConfig
		}
		seen[d.Name] = true
	}
	return &Multi{deliverers: append([]Named(nil), deliverers...), report: report}, nil
}

// Names lists the deliverers' words, in order.
func (m *Multi) Names() []string {
	out := make([]string, 0, len(m.deliverers))
	for _, d := range m.deliverers {
		out = append(out, d.Name)
	}
	return out
}

// DeliversTo implements reporting.TenantDeliverer: whether any of the deliverers takes the runs of the tenant (S16-C). The scheduler asks
// it when a run ends: a run of a tenant none of them takes has no delivery, as every run has without a deliverer.
func (m *Multi) DeliversTo(tenant string) bool {
	for _, d := range m.deliverers {
		if takes(d.Deliverer, tenant) {
			return true
		}
	}
	return false
}

// Deliver implements reporting.Deliverer: one attempt of each deliverer that takes the notification's tenant, in order, every one of them
// whatever the others answered; a deliverer that does not take the tenant is not asked and nothing is reported of it. The result is the
// first deliverer's when all delivered; otherwise the first outcome that is tried again (DeliveryResult.Retry), so that the scheduler's
// retry reaches the deliverer that could not take the notification now; otherwise the first that is not. A retry repeats every deliverer: a
// delivery is at least once by the run's id (ADR 0020 decision 4), to each of them. A notification of a tenant none of them takes is given
// to none and answered rejected, which is not tried again: the scheduler does not ask for it (DeliversTo).
func (m *Multi) Deliver(ctx context.Context, n r.Notification) r.DeliveryResult {
	var first, retried, failed *r.DeliveryResult
	for _, d := range m.deliverers {
		if !takes(d.Deliverer, n.Tenant) {
			continue
		}
		res := d.Deliverer.Deliver(ctx, n)
		if m.report != nil {
			a := Attempt{Deliverer: d.Name, RunID: n.RunID, ScheduleID: n.ScheduleID, Attempt: n.Attempt, Outcome: res.Outcome, Status: res.Status}
			if routed, ok := d.Deliverer.(Routed); ok {
				a.Endpoint = routed.EndpointKind(n.Tenant)
			}
			m.report(a)
		}
		if first == nil {
			first = &res
		}
		switch {
		case res.Outcome == r.DeliveryOutcomeDelivered:
		case res.Retry():
			if retried == nil {
				retried = &res
			}
		default:
			if failed == nil {
				failed = &res
			}
		}
	}
	switch {
	case retried != nil:
		return *retried
	case failed != nil:
		return *failed
	case first != nil:
		return *first
	}
	return r.DeliveryResult{Outcome: r.DeliveryOutcomeRejected}
}

var _ r.TenantDeliverer = (*Multi)(nil)
