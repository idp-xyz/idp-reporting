package labels_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"idp.local/reporting/labels"
	r "idp.local/reporting/reporting"
)

// printer is a PHI that says what it is told to say.
type printer struct {
	list   labels.Capabilities
	answer error
	asked  []string
}

func (p *printer) Serves(string) bool { return true }
func (p *printer) Capabilities(context.Context, string) (labels.Capabilities, error) {
	return p.list, p.answer
}
func (p *printer) Preview(_ context.Context, _ string, _ labels.Publication, values map[string]string, format string) ([]byte, error) {
	p.asked = append(p.asked, "preview "+format+" "+values["sku"])
	return []byte("png"), p.answer
}
func (p *printer) Prints(string) bool { return true }
func (p *printer) Printers(context.Context, string) ([]labels.Printer, error) {
	return nil, errors.New("not asked for here")
}
func (p *printer) Print(context.Context, string, labels.Order) (labels.Job, error) {
	return labels.Job{}, errors.New("not asked for here")
}
func (p *printer) Jobs(context.Context, string, string) ([]labels.Job, error) {
	return nil, errors.New("not asked for here")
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
		"published": {Action: labels.Publish},
		"withdrawn": {Action: labels.Withdraw},
		"refused":   {Action: labels.Publish, Refused: true},
	} {
		if got := s.Status(); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
}
