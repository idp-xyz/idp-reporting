package labels

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"time"

	r "idp.local/reporting/reporting"
)

// A label is printed by handing PHI the label and its values in one request (L4, ADR 0037). Nothing of a print is kept here but the audit's
// event: the values are the caller's, and what became of the paper is PHI's to say.

// MaxCopies is the most copies of one print. More are several prints, so that a wrong number typed in haste does not empty a roll.
const MaxCopies = 500

// Printer is a print queue on a computer at one of the tenant's sites.
type Printer struct {
	Device string `json:"device"`
	Queue  string `json:"printer"`
	Name   string `json:"name"`
	Site   string `json:"site"`
	// Online: the computer answers. Whether the printer itself is switched on, PHI does not know either.
	Online bool `json:"online"`
	// Language is what the printer speaks, "" when PHI cannot tell. Whoever prints has to say it then.
	Language string `json:"language"`
}

// Order is one print. PHI prints a key once, however often it is sent.
type Order struct {
	Key         string
	Reference   string // what a person at PHI finds the print by
	Publication Publication
	Values      map[string]string
	Copies      int
	Printer     Printer
	Language    string // "": the printer's own
}

// Job is what PHI says of a print.
type Job struct {
	ID string `json:"id"`
	// Stage is PHI's word for how far it has come. SENT is not a success: the printer has taken it and says nothing of the paper.
	Stage string `json:"stage"`
	// Hold is why a STOPPED job stands still.
	Hold    string    `json:"hold,omitempty"`
	Copies  int       `json:"copies"`
	Device  string    `json:"device"`
	Printer string    `json:"printer"`
	At      time.Time `json:"at"`
}

// PrintsOf begins the key of every print of a label, by which PHI finds them again.
func PrintsOf(label string) string { return "idp-reporting-label-" + label + "-" }

// PrintKey is the key PHI gets for a person's key: the same request sent again is the same print, and two people's never are.
func PrintKey(label, by, key string) string {
	digest := sha256.Sum256([]byte(by + "\n" + key))
	return PrintsOf(label) + hex.EncodeToString(digest[:16])
}

// CheckValues holds the values of a print to the declared fields as PHI does, and names the field: a person who types them, or the system
// that sends them, is told which one is wrong in this platform's words.
func (t Template) CheckValues(values map[string]string) error {
	declared := map[string]bool{}
	for _, f := range t.Fields {
		declared[f.Name] = true
		v, there := values[f.Name]
		if there && !f.accepts(v) || !there && f.Required {
			return refuse(Detail{Reason: ReasonValue, Field: f.Name})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if !declared[name] {
			if !fieldNamePattern.MatchString(name) {
				return r.ErrInvalid
			}
			return refuse(Detail{Reason: ReasonUnknownField, Field: name})
		}
	}
	return nil
}

// Choose finds the printer somebody named among those the tenant may print at, and the language it is sent: the printer's own, or the one
// given when PHI does not know it.
func Choose(printers []Printer, device, queue, language string) (Printer, error) {
	at := slices.IndexFunc(printers, func(p Printer) bool { return p.Device == device && p.Queue == queue })
	if at < 0 {
		return Printer{}, unsupported(Detail{Reason: ReasonPrinter})
	}
	if printers[at].Language == "" && language == "" {
		return Printer{}, unsupported(Detail{Reason: ReasonLanguage})
	}
	return printers[at], nil
}
