package delivery_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"idp.local/reporting/delivery"
	r "idp.local/reporting/reporting"
)

// fake is a deliverer that answers a fixed result and counts its attempts.
type fake struct {
	result r.DeliveryResult
	calls  int
	last   r.Notification
}

func (f *fake) Deliver(_ context.Context, n r.Notification) r.DeliveryResult {
	f.calls++
	f.last = n
	return f.result
}

func notification() r.Notification {
	return r.Notification{Event: r.NotificationEvent, RunID: strings.Repeat("a", 32), ScheduleID: strings.Repeat("b", 32), Tenant: "t", Issuer: "https://idp.example", Subject: "s", Integration: "p", State: r.RunSucceeded, Attempt: 3}
}

// A composition needs at least one deliverer, each with a name of its own.
func TestACompositionIsRefusedWithoutNamedDeliverers(t *testing.T) {
	ok := &fake{result: r.DeliveryResult{Outcome: r.DeliveryOutcomeDelivered, Status: 204}}
	for name, list := range map[string][]delivery.Named{
		"none":          {},
		"no name":       {{Deliverer: ok}},
		"no deliverer":  {{Name: "webhook"}},
		"a name twice":  {{Name: "webhook", Deliverer: ok}, {Name: "webhook", Deliverer: ok}},
		"one of each":   {{Name: "webhook", Deliverer: ok}, {Name: "email", Deliverer: ok}, {Name: "", Deliverer: ok}},
		"nil deliverer": {{Name: "email", Deliverer: nil}},
	} {
		if _, e := delivery.NewMulti(nil, list...); !errors.Is(e, delivery.ErrConfig) {
			t.Errorf("%s: %v", name, e)
		}
	}
	m, e := delivery.NewMulti(nil, delivery.Named{Name: "webhook", Deliverer: ok}, delivery.Named{Name: "email", Deliverer: ok})
	if e != nil || !slices.Equal(m.Names(), []string{"webhook", "email"}) {
		t.Fatal(m, e)
	}
}

// Every deliverer gets every notification, whatever the others answered; each attempt is reported with its deliverer's word and the ids; the
// one result is the first deliverer's when all delivered, else the first that is tried again, else the first that is not.
func TestEveryDelivererGetsTheNotificationAndTheResultIsTheOneToRetry(t *testing.T) {
	result := func(outcome string, status int) r.DeliveryResult {
		return r.DeliveryResult{Outcome: outcome, Status: status}
	}
	delivered := func(status int) r.DeliveryResult { return result(r.DeliveryOutcomeDelivered, status) }
	for name, c := range map[string]struct {
		webhook, email r.DeliveryResult
		want           r.DeliveryResult
	}{
		"both delivered":                  {delivered(204), delivered(250), delivered(204)},
		"the mail could not be taken":     {delivered(204), result(r.DeliveryOutcomeThrottled, 451), result(r.DeliveryOutcomeThrottled, 451)},
		"the webhook was down":            {result(r.DeliveryOutcomeServerError, 503), delivered(250), result(r.DeliveryOutcomeServerError, 503)},
		"the webhook refused it":          {result(r.DeliveryOutcomeRejected, 400), delivered(250), result(r.DeliveryOutcomeRejected, 400)},
		"one refused, one to retry":       {result(r.DeliveryOutcomeRejected, 410), result(r.DeliveryOutcomeUnreachable, 0), result(r.DeliveryOutcomeUnreachable, 0)},
		"one to retry, one refused":       {result(r.DeliveryOutcomeUnreachable, 0), result(r.DeliveryOutcomeRejected, 550), result(r.DeliveryOutcomeUnreachable, 0)},
		"both to retry: the first":        {result(r.DeliveryOutcomeThrottled, 429), result(r.DeliveryOutcomeUnreachable, 0), result(r.DeliveryOutcomeThrottled, 429)},
		"both refused: the first":         {result(r.DeliveryOutcomeRedirected, 301), result(r.DeliveryOutcomeRejected, 535), result(r.DeliveryOutcomeRedirected, 301)},
		"the mail refused, the hook fine": {delivered(200), result(r.DeliveryOutcomeRejected, 550), result(r.DeliveryOutcomeRejected, 550)},
	} {
		hook, mail := &fake{result: c.webhook}, &fake{result: c.email}
		var reported []delivery.Attempt
		m, e := delivery.NewMulti(func(a delivery.Attempt) { reported = append(reported, a) }, delivery.Named{Name: "webhook", Deliverer: hook}, delivery.Named{Name: "email", Deliverer: mail})
		if e != nil {
			t.Fatal(e)
		}
		n := notification()
		got := m.Deliver(context.Background(), n)
		if got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
		if hook.calls != 1 || mail.calls != 1 || hook.last != n || mail.last != n {
			t.Errorf("%s: webhook %d, email %d attempts", name, hook.calls, mail.calls)
		}
		want := []delivery.Attempt{
			{Deliverer: "webhook", RunID: n.RunID, ScheduleID: n.ScheduleID, Attempt: 3, Outcome: c.webhook.Outcome, Status: c.webhook.Status},
			{Deliverer: "email", RunID: n.RunID, ScheduleID: n.ScheduleID, Attempt: 3, Outcome: c.email.Outcome, Status: c.email.Status},
		}
		if !slices.Equal(reported, want) {
			t.Errorf("%s: reported %+v", name, reported)
		}
	}
	// One deliverer alone is passed through, with or without a report.
	hook := &fake{result: r.DeliveryResult{Outcome: r.DeliveryOutcomeRedirected, Status: 307}}
	m, _ := delivery.NewMulti(nil, delivery.Named{Name: "webhook", Deliverer: hook})
	if got := m.Deliver(context.Background(), notification()); got != hook.result || hook.calls != 1 {
		t.Fatalf("%+v", got)
	}
}

// chosen is a deliverer that takes the runs of one tenant only and says which kind of endpoint takes them (S16-C).
type chosen struct {
	fake
	tenant string
}

func (c *chosen) DeliversTo(tenant string) bool { return tenant == c.tenant }

func (c *chosen) EndpointKind(tenant string) string {
	if tenant == c.tenant {
		return "tenant"
	}
	return "default"
}

// S16-C: a deliverer that does not take the notification's tenant is not asked and nothing is reported of it; the composition takes a tenant that
// any of them takes; the kind of endpoint is reported of a deliverer that says it, and of no other.
func TestADelivererIsGivenTheRunsOfTheTenantsItTakes(t *testing.T) {
	hook := &chosen{fake: fake{result: r.DeliveryResult{Outcome: r.DeliveryOutcomeServerError, Status: 503}}, tenant: "t"}
	mail := &fake{result: r.DeliveryResult{Outcome: r.DeliveryOutcomeDelivered, Status: 250}}
	var reported []delivery.Attempt
	report := func(a delivery.Attempt) { reported = append(reported, a) }
	compose := func(list ...delivery.Named) *delivery.Multi {
		t.Helper()
		m, e := delivery.NewMulti(report, list...)
		if e != nil {
			t.Fatal(e)
		}
		return m
	}
	both, alone := compose(delivery.Named{Name: "webhook", Deliverer: hook}, delivery.Named{Name: "email", Deliverer: mail}), compose(delivery.Named{Name: "webhook", Deliverer: hook})
	attempt := func(name, endpoint string, res r.DeliveryResult) delivery.Attempt {
		return delivery.Attempt{Deliverer: name, RunID: strings.Repeat("a", 32), ScheduleID: strings.Repeat("b", 32), Attempt: 3, Outcome: res.Outcome, Status: res.Status, Endpoint: endpoint}
	}
	for _, c := range []struct {
		m           *delivery.Multi
		tenant      string
		takes       bool
		want        r.DeliveryResult
		hooks, mail int
		reported    []delivery.Attempt
	}{
		{both, "t", true, hook.result, 1, 1, []delivery.Attempt{attempt("webhook", "tenant", hook.result), attempt("email", "", mail.result)}},
		{both, "u", true, mail.result, 0, 1, []delivery.Attempt{attempt("email", "", mail.result)}},
		{alone, "t", true, hook.result, 1, 0, []delivery.Attempt{attempt("webhook", "tenant", hook.result)}},
		{alone, "u", false, r.DeliveryResult{Outcome: r.DeliveryOutcomeRejected}, 0, 0, nil},
	} {
		hook.calls, mail.calls, reported = 0, 0, nil
		n := notification()
		n.Tenant = c.tenant
		if got := c.m.DeliversTo(c.tenant); got != c.takes {
			t.Errorf("%v takes %q: %t", c.m.Names(), c.tenant, got)
		}
		if got := c.m.Deliver(context.Background(), n); got != c.want || hook.calls != c.hooks || mail.calls != c.mail || !slices.Equal(reported, c.reported) {
			t.Errorf("%v, tenant %q: %+v, %d and %d calls, reported %+v", c.m.Names(), c.tenant, got, hook.calls, mail.calls, reported)
		}
	}
	if (r.DeliveryResult{Outcome: r.DeliveryOutcomeRejected}).Retry() {
		t.Error("a notification with nowhere to go is tried again")
	}
}
