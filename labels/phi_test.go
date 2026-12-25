package labels_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"idp.local/reporting/labels"
	r "idp.local/reporting/reporting"
)

// box is an outbox of a list: each claim is given once, and what was settled is kept.
type box struct {
	claims  []labels.Claim
	settled []labels.Outcome
	lease   time.Duration
	fail    error // of the next settlement
}

func (b *box) ClaimLabels(_ context.Context, lease time.Duration, limit int) ([]labels.Claim, error) {
	b.lease = lease
	n := min(limit, len(b.claims))
	out := b.claims[:n]
	b.claims = b.claims[n:]
	return out, nil
}

func (b *box) SettleLabel(_ context.Context, _ labels.Claim, o labels.Outcome) error {
	b.settled = append(b.settled, o)
	e := b.fail
	b.fail = nil
	return e
}

// printer is a PHI that says what it is told to say.
type printer struct {
	list    labels.Capabilities
	answer  error
	unknown bool // it never had the version that is withdrawn
	asked   []string
}

func (p *printer) Serves(string) bool { return true }
func (p *printer) Capabilities(context.Context, string) (labels.Capabilities, error) {
	return p.list, p.answer
}
func (p *printer) Preview(_ context.Context, _ string, _ labels.Publication, values map[string]string, format string) ([]byte, error) {
	p.asked = append(p.asked, "preview "+format+" "+values["sku"])
	return []byte("png"), p.answer
}
func (p *printer) Publish(_ context.Context, tenant, id string, _ int, name string, _ labels.Publication) error {
	p.asked = append(p.asked, "publish "+tenant+" "+id+" "+name)
	return p.answer
}
func (p *printer) Withdraw(_ context.Context, tenant, id string, _ int) (bool, error) {
	p.asked = append(p.asked, "withdraw "+tenant+" "+id)
	return !p.unknown, p.answer
}

func always() bool { return true }

// What PHI says decides whether a message is done, refused for good, or sent again, and when.
func TestWhatComesOfAMessage(t *testing.T) {
	refused, conflict := &labels.Refused{Code: labels.CodeRefused, Reason: "nodes[0]: too wide"}, &labels.Refused{Code: labels.CodeConflict, Reason: "taken"}
	for name, c := range map[string]struct {
		action  string
		attempt int
		answer  error
		unknown bool
		want    labels.Outcome
	}{
		"taken":                        {labels.Publish, 1, nil, false, labels.Outcome{State: "done", Reached: true}},
		"withdrawn":                    {labels.Withdraw, 1, nil, false, labels.Outcome{State: "done", Reached: true}},
		"withdrawn, never had":         {labels.Withdraw, 1, nil, true, labels.Outcome{State: "done"}},
		"refused":                      {labels.Publish, 1, refused, false, labels.Outcome{State: "refused", Code: "PHI_REFUSED", Reason: "nodes[0]: too wide"}},
		"conflict":                     {labels.Publish, 3, conflict, false, labels.Outcome{State: "refused", Code: "PHI_CONFLICT", Reason: "taken"}},
		"a refused withdrawal":         {labels.Withdraw, 1, conflict, false, labels.Outcome{State: "waiting", Code: "PHI_ANSWER", Again: 10 * time.Second}},
		"away":                         {labels.Publish, 1, &labels.Outage{Code: labels.CodeUnavailable}, false, labels.Outcome{State: "waiting", Code: "PHI_UNAVAILABLE", Again: 10 * time.Second}},
		"away for the third time":      {labels.Publish, 3, &labels.Outage{Code: labels.CodeUnavailable}, false, labels.Outcome{State: "waiting", Code: "PHI_UNAVAILABLE", Again: 40 * time.Second}},
		"away for a week":              {labels.Withdraw, 1000, &labels.Outage{Code: labels.CodeUnavailable}, false, labels.Outcome{State: "waiting", Code: "PHI_UNAVAILABLE", Again: 10 * time.Minute}},
		"the key is wrong":             {labels.Publish, 1, &labels.Outage{Code: labels.CodeDenied}, false, labels.Outcome{State: "waiting", Code: "PHI_DENIED", Again: 10 * time.Second}},
		"the tenant lost its PHI":      {labels.Publish, 2, labels.NoPHI(), false, labels.Outcome{State: "waiting", Code: "PHI_NOT_CONFIGURED", Again: 20 * time.Second}},
		"an error that nobody foresaw": {labels.Publish, 1, errors.New("https://phi.example/ secret"), false, labels.Outcome{State: "waiting", Code: "PHI_UNAVAILABLE", Again: 10 * time.Second}},
	} {
		b := &box{claims: []labels.Claim{{Team: r.Identity{Tenant: "t"}, Label: "l1", Version: 2, Name: "箱唛", Action: c.action, Attempt: c.attempt}}}
		p := &printer{answer: c.answer, unknown: c.unknown}
		s, e := labels.NewSender(b, p)
		if e != nil {
			t.Fatal(e)
		}
		sent, e := s.Pass(t.Context(), always)
		if e != nil || len(b.settled) != 1 || b.settled[0] != c.want {
			t.Errorf("%s: %+v %v, want %+v", name, b.settled, e, c.want)
			continue
		}
		if want := (labels.Sent{Label: "l1", Version: 2, Action: c.action, Attempt: c.attempt, State: c.want.State, Code: c.want.Code}); len(sent) != 1 || sent[0] != want {
			t.Errorf("%s: %+v, want %+v", name, sent, want)
		}
		if want := map[string]string{labels.Publish: "publish t l1 箱唛", labels.Withdraw: "withdraw t l1"}[c.action]; !slices.Equal(p.asked, []string{want}) {
			t.Errorf("%s: asked %q", name, p.asked)
		}
	}
}

// A pass goes on while there is work and it may, and stops when PHI does not answer: the next message would only wait for the same silence.
func TestAPassStops(t *testing.T) {
	claims := func(n int) []labels.Claim {
		return slices.Repeat([]labels.Claim{{Label: "l", Version: 1, Action: labels.Publish, Attempt: 1}}, n)
	}
	for name, c := range map[string]struct {
		answer error
		more   int
		want   int
	}{
		"all of it":              {nil, 100, 3},
		"the drain began":        {nil, 2, 2},
		"PHI is away":            {&labels.Outage{Code: labels.CodeUnavailable}, 100, 1},
		"one was refused":        {&labels.Refused{Code: labels.CodeRefused}, 100, 3},
		"this one is not for it": {labels.NoPHI(), 100, 3},
	} {
		b, more := &box{claims: claims(3)}, c.more
		s, _ := labels.NewSender(b, &printer{answer: c.answer})
		sent, e := s.Pass(t.Context(), func() bool { more--; return more >= 0 })
		if e != nil || len(sent) != c.want || len(b.settled) != c.want {
			t.Errorf("%s: %d sent, %d settled, %v; want %d", name, len(sent), len(b.settled), e, c.want)
		}
		if b.lease != labels.SenderLease {
			t.Errorf("%s: a lease of %s", name, b.lease)
		}
	}
	b := &box{claims: claims(200)}
	s, _ := labels.NewSender(b, &printer{})
	if sent, e := s.Pass(t.Context(), always); e != nil || len(sent) != 50 {
		t.Errorf("a pass of %d %v, want 50", len(sent), e)
	}
	// What another sender settled meanwhile is said and does not stop the rest; a store that fails does.
	b = &box{claims: claims(2), fail: r.ErrLease}
	s, _ = labels.NewSender(b, &printer{})
	if sent, e := s.Pass(t.Context(), always); e != nil || len(sent) != 2 || !sent[0].Lost || sent[1].Lost {
		t.Errorf("a lost claim: %+v %v", sent, e)
	}
	b = &box{claims: claims(2), fail: r.ErrUnavailable}
	s, _ = labels.NewSender(b, &printer{})
	if sent, e := s.Pass(t.Context(), always); !errors.Is(e, r.ErrUnavailable) || len(sent) != 1 {
		t.Errorf("a store that fails: %+v %v", sent, e)
	}
	if _, e := labels.NewSender(nil, &printer{}); !errors.Is(e, r.ErrInvalid) {
		t.Error("a sender without an outbox", e)
	}
	if _, e := labels.NewSender(b, nil); !errors.Is(e, r.ErrInvalid) {
		t.Error("a sender without PHI", e)
	}
}

// Before a publication PHI draws the label with its samples for every kind of printer; one that it does not draw is not published.
func TestReadyAsksForEveryPrinter(t *testing.T) {
	l := small1(t)
	p := &printer{list: capabilities(t)}
	out, e := labels.Ready(t.Context(), p, "t", l, nil)
	if e != nil || out.Checksum == "" || len(p.asked) != 2 || !strings.HasPrefix(p.asked[0], "preview zpl ") || !strings.HasPrefix(p.asked[1], "preview tspl ") {
		t.Fatalf("%q %v", p.asked, e)
	}
	p.answer = &labels.Outage{Code: labels.CodeUnavailable}
	if _, e = labels.Ready(t.Context(), p, "t", l, nil); !errors.Is(e, r.ErrUnavailable) {
		t.Fatal("ready while PHI is away", e)
	}
}

// PHI's words are shown to a person: one line, without control characters, and not without an end.
func TestPHIsWordsArePlain(t *testing.T) {
	if got := labels.PlainReason("a\nb\x00\u202ec"); strings.ContainsAny(got, "\n\x00\u202e") || !strings.HasPrefix(got, "a") {
		t.Errorf("%q", got)
	}
	if got := labels.PlainReason(strings.Repeat("字", 5000)); utf8.RuneCountInString(got) > labels.MaxReasonRunes || !utf8.ValidString(got) {
		t.Errorf("%d runes", utf8.RuneCountInString(got))
	}
}

func TestTheStatusInOneWord(t *testing.T) {
	for want, s := range map[string]labels.Standing{
		"waiting":     {Action: labels.Publish, State: labels.StateWaiting},
		"in_phi":      {Action: labels.Publish, State: labels.StateDone},
		"refused":     {Action: labels.Publish, State: labels.StateRefused},
		"withdrawing": {Action: labels.Withdraw, State: labels.StateWaiting},
		"withdrawn":   {Action: labels.Withdraw, State: labels.StateDone},
	} {
		if got := s.Status(); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
}
