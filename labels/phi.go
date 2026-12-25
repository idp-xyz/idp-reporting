package labels

import (
	"context"
	"strings"
	"unicode"

	r "idp.local/reporting/reporting"
)

// Gateway is what this platform asks of PHI. tenant is this platform's tenant; which tenant that is in PHI, and at which of its sites it may
// print, is the operator's to say. Every error is a *Refusal of this package (the tenant has no PHI, or no site), a *Refused or an *Outage.
//
// PHI is a way to a printer and keeps no design (ADR 0037): whoever prints brings the label and its values with the request.
type Gateway interface {
	// Serves says whether the tenant has a PHI.
	Serves(tenant string) bool
	// Prints says whether the tenant may print there: it has a site.
	Prints(tenant string) bool
	Capabilities(ctx context.Context, tenant string) (Capabilities, error)
	// Preview is PHI's picture (PNG) of the label with these values, for one of its printer languages.
	Preview(ctx context.Context, tenant string, p Publication, values map[string]string, format string) ([]byte, error)
	// Printers are those at the tenant's sites, by site and name.
	Printers(ctx context.Context, tenant string) ([]Printer, error)
	// Print hands a label over. After an *Outage nobody knows whether PHI has it: the same order may be sent again and is printed once.
	Print(ctx context.Context, tenant string, o Order) (Job, error)
	// Jobs are the latest prints of a label, the newest first.
	Jobs(ctx context.Context, tenant, label string) ([]Job, error)
}

// The codes of what PHI did not serve.
const (
	// CodeUnavailable: PHI did not answer, or said that it cannot now.
	CodeUnavailable = "PHI_UNAVAILABLE"
	// CodeDenied: PHI does not accept the key, the tenant or the role. The operator has to look at the configuration.
	CodeDenied = "PHI_DENIED"
	// CodeAnswer: what answered did not answer as PHI does: a redirect, a page, another service at the address.
	CodeAnswer = "PHI_ANSWER"
	// CodeRefused: PHI does not print this label. Its words name the element.
	CodeRefused = "PHI_REFUSED"
	// CodeConflict: PHI has another print under this key.
	CodeConflict = "PHI_CONFLICT"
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

// NoPHI is the refusal of a tenant that has none, NoSites of one that has a PHI and no site to print at.
func NoPHI() error   { return unsupported(Detail{Reason: ReasonNoPHI}) }
func NoSites() error { return unsupported(Detail{Reason: ReasonNoSites}) }

// Ready is what a publication starts with: the version as it will be handed to PHI with every print, after PHI has drawn it with its sample
// values for every kind of printer. What PHI does not print is told to the person who publishes, with the element's name, and not to whoever
// stands at the printer later. While PHI does not answer nothing is published.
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
