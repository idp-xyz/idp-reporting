package labels

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	r "idp.local/reporting/reporting"
)

// Gateway is what this platform asks of PHI. tenant is this platform's tenant; which tenant that is in PHI is the operator's to say. Every
// error is a *Refusal of this package (the tenant has no PHI), a *Refused or an *Outage.
type Gateway interface {
	// Serves says whether the tenant has a PHI.
	Serves(tenant string) bool
	Capabilities(ctx context.Context, tenant string) (Capabilities, error)
	// Preview is PHI's picture (PNG) of the label with these values, for one of its printer languages.
	Preview(ctx context.Context, tenant string, p Publication, values map[string]string, format string) ([]byte, error)
	// Publish returns nil only when PHI said that it has exactly this version. Sending it again is harmless.
	Publish(ctx context.Context, tenant, id string, version int, name string, p Publication) error
	// Withdraw answers whether PHI had the version; a version it never had is as good as withdrawn.
	Withdraw(ctx context.Context, tenant, id string, version int) (had bool, err error)
}

// The codes of a message that waits or was refused, and of a preview or a publication that PHI did not serve.
const (
	// CodeUnavailable: PHI did not answer, or said that it cannot now.
	CodeUnavailable = "PHI_UNAVAILABLE"
	// CodeDenied: PHI does not accept the key, the tenant or the role. The operator has to look at the configuration.
	CodeDenied = "PHI_DENIED"
	// CodeAnswer: what answered did not answer as PHI does: a redirect, a page, another service at the address.
	CodeAnswer = "PHI_ANSWER"
	// CodeRefused: PHI does not print this label. Its words name the element.
	CodeRefused = "PHI_REFUSED"
	// CodeConflict: PHI has something else under this name or number. Nothing there is ever overwritten.
	CodeConflict = "PHI_CONFLICT"
	// CodeIntegrity: what was stored to be sent is not what was published.
	CodeIntegrity = "INTEGRITY_FAILURE"
	// CodeNotConfigured: the tenant has no PHI any more.
	CodeNotConfigured = "PHI_NOT_CONFIGURED"
)

// MaxReasonRunes bounds what is kept and shown of PHI's words.
const MaxReasonRunes = 500

// Refused is PHI's no to a label. It wraps ErrUnsupported, or ErrConflict for CodeConflict.
type Refused struct {
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

func (e *Refused) Error() string { return e.Code }
func (e *Refused) Unwrap() error {
	if e.Code == CodeConflict {
		return r.ErrConflict
	}
	return r.ErrUnsupported
}

// Outage is no usable answer: nothing is known of the label, and the same request may be sent again.
type Outage struct {
	Code string `json:"code"`
}

func (e *Outage) Error() string { return e.Code }
func (e *Outage) Unwrap() error { return r.ErrUnavailable }

// PlainReason makes PHI's words fit to be kept and shown: one line, bounded, without the characters that nobody sees and that can turn the
// order of the others around.
func PlainReason(s string) string {
	s = strings.Join(strings.FieldsFunc(strings.ToValidUTF8(s, "\uFFFD"), func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) || unicode.Is(unicode.Cf, c) }), " ")
	if runes := []rune(s); len(runes) > MaxReasonRunes {
		s = string(runes[:MaxReasonRunes-1]) + "…"
	}
	return s
}

// NoPHI is the refusal of a tenant that has none.
func NoPHI() error { return unsupported(Detail{Reason: ReasonNoPHI}) }

// SenderLease is how long a sender holds a message: longer than the longest request to PHI takes, so that a second sender never sends beside
// the first.
const SenderLease = 90 * time.Second

// Sent is one attempt, for the log and the metrics: which version, and never its name, content or PHI's words.
type Sent struct {
	Label   string
	Version int
	Action  string
	Attempt int
	State   string
	Code    string
	Lost    bool // the outcome was not recorded, because the message was claimed or changed meanwhile
}

// Sender sends what waits.
type Sender struct {
	outbox Outbox
	phi    Gateway
}

// NewSender composes one.
func NewSender(outbox Outbox, phi Gateway) (*Sender, error) {
	if outbox == nil || phi == nil {
		return nil, r.ErrInvalid
	}
	return &Sender{outbox, phi}, nil
}

// passLimit is the most messages of one pass.
const passLimit = 50

// Pass sends what is due, one after the other, until nothing is, more returns false, or PHI turns out to be away: the rest would only wait
// for the same silence. ctx is for the requests and the store; more is asked before each message.
func (s *Sender) Pass(ctx context.Context, more func() bool) ([]Sent, error) {
	var out []Sent
	for len(out) < passLimit && more() {
		claims, e := s.outbox.ClaimLabels(ctx, SenderLease, 1)
		if e != nil || len(claims) == 0 {
			return out, e
		}
		c := claims[0]
		o := s.send(ctx, c)
		sent := Sent{Label: c.Label, Version: c.Version, Action: c.Action, Attempt: c.Attempt, State: o.State, Code: o.Code}
		e = s.outbox.SettleLabel(ctx, c, o)
		sent.Lost = errors.Is(e, r.ErrLease)
		out = append(out, sent)
		if e != nil && !sent.Lost {
			return out, e
		}
		if o.Code == CodeUnavailable {
			return out, nil
		}
	}
	return out, nil
}

func (s *Sender) send(ctx context.Context, c Claim) Outcome {
	var e error
	had := true
	if c.Action == Withdraw {
		had, e = s.phi.Withdraw(ctx, c.Team.Tenant, c.Label, c.Version)
	} else {
		e = s.phi.Publish(ctx, c.Team.Tenant, c.Label, c.Version, c.Name, c.Publication)
	}
	if e == nil {
		return Outcome{State: StateDone, Reached: had}
	}
	waiting := Outcome{State: StateWaiting, Code: CodeUnavailable, Again: retryAfter(c.Attempt)}
	var refused *Refused
	var outage *Outage
	switch detail, own := DetailOf(e); {
	case errors.As(e, &refused) && c.Action == Publish:
		return Outcome{State: StateRefused, Code: refused.Code, Reason: refused.Reason}
	case errors.As(e, &refused):
		// PHI's contract has no refusal of a withdrawal. Whatever this was, the version may still be printed there: it goes on being asked.
		waiting.Code = CodeAnswer
	case errors.As(e, &outage):
		waiting.Code = outage.Code
	case own && detail.Reason == ReasonNoPHI:
		waiting.Code = CodeNotConfigured
	}
	return waiting
}

// retryAfter is the wait after the nth attempt: ten seconds, doubled each time, at most ten minutes. There is no last attempt. A published
// label is wanted in PHI however long PHI was away, and a withdrawn one must not stay printable because somebody gave up.
func retryAfter(attempt int) time.Duration {
	wait := 10 * time.Second
	for n := 1; n < attempt && wait < 10*time.Minute; n++ {
		wait *= 2
	}
	return min(wait, 10*time.Minute)
}

// Ready is what a publication starts with: the version as PHI is to be sent it, after PHI has drawn it with its sample values for every kind
// of printer. PHI checks a publication again when it gets it. Asking first tells the person who publishes at once, and with the element's
// name, what would otherwise come back as a refusal a moment later. While PHI does not answer nothing is published.
func Ready(ctx context.Context, phi Gateway, tenant string, t Template, images ImageSource) (Publication, error) {
	c, e := phi.Capabilities(ctx, tenant)
	if e != nil {
		return Publication{}, e
	}
	p, e := Convert(t, c, images)
	if e != nil {
		return Publication{}, e
	}
	for _, format := range c.OutputFormats {
		if _, e = phi.Preview(ctx, tenant, p, t.SampleParameters(), format); e != nil {
			return Publication{}, e
		}
	}
	return p, nil
}
