package reporting

import (
	"fmt"
	"slices"
	"time"
)

// An instant is the value of a `datetime` column (S26-C, docs/ADR_0028_CATALOGUE_SEMANTICS.md decision 2). Its text is
// `YYYY-MM-DDTHH:MM:SSZ`: UTC, whole seconds, twenty characters, years 0001 to 9999. One instant has one text, and the texts sort as the
// instants do, so that the platform compares, groups and digests them as texts and never converts one to store it. What converts is
// showing one: a Clock says it as the local time of the dataset's timezone.

// instantText is the one form of an instant.
const instantText = "2006-01-02T15:04:05Z"

// ParseInstant reads the text of an instant, and says whether it is one: exactly the text the instant is written as.
func ParseInstant(v string) (time.Time, bool) {
	t, e := time.Parse(instantText, v)
	if e != nil || t.Year() < 1 || t.Format(instantText) != v {
		return time.Time{}, false
	}
	return t, true
}

// The closed set of forms an instant is shown in: to the second, to the minute it falls in, or as the day it falls on, each in the
// dataset's timezone. A form changes what is shown and never the value.
const (
	InstantSecond = "second"
	InstantMinute = "minute"
	InstantDate   = "date"
)

var instantForms = []string{InstantSecond, InstantMinute, InstantDate}

// ValidInstantForm says whether form is one of the closed set.
func ValidInstantForm(form string) bool { return slices.Contains(instantForms, form) }

// Clock shows instants as the local time of one timezone.
type Clock struct {
	zone string
	loc  *time.Location
}

// NewClock is the clock of a dataset's timezone. It must be a named zone: an empty name and "Local" are the machine's business, not the
// dataset's (ErrIntegrity, as for a dataset the platform cannot run).
func NewClock(zone string) (*Clock, error) {
	if !namedZone(zone) {
		return nil, fmt.Errorf("a dataset that holds instants needs a named timezone: %w", ErrIntegrity)
	}
	loc, _ := time.LoadLocation(zone)
	return &Clock{zone: zone, loc: loc}, nil
}

func namedZone(zone string) bool {
	if zone == "" || zone == "Local" {
		return false
	}
	_, e := time.LoadLocation(zone)
	return e == nil
}

// ClockFor is the clock of the timezone when one of the columns holds instants, and nil when none does: a dataset without them is shown
// without its zone, as it always was.
func ClockFor(zone string, columns []Column) (*Clock, error) {
	if !slices.ContainsFunc(columns, Column.Instant) {
		return nil, nil
	}
	return NewClock(zone)
}

// Zone is the IANA name of the clock's timezone.
func (c *Clock) Zone() string { return c.zone }

// Local is the instant of a cell's text as the clock's local time; ErrIntegrity for a text that is not an instant.
func (c *Clock) Local(v string) (time.Time, error) {
	t, ok := ParseInstant(v)
	if !ok {
		return time.Time{}, fmt.Errorf("a value of a datetime column is not an instant: %w", ErrIntegrity)
	}
	return t.In(c.loc), nil
}

// Show is an instant as a person reads it, in the clock's timezone: `2026-12-24 15:30:00`, `2026-12-24 15:30` or `2026-12-24` ("" is
// InstantSecond). A local time that the zone's clocks show twice, when they are set back, is followed by its offset from UTC, so that
// no two instants are shown as one time (two of one minute, or of one day, are what those forms are for).
func (c *Clock) Show(v, form string) (string, error) {
	t, e := c.Local(v)
	if e != nil {
		return "", e
	}
	switch form {
	case InstantDate:
		return t.Format("2006-01-02"), nil
	case InstantMinute:
		return t.Format("2006-01-02 15:04") + repeated(t), nil
	case InstantSecond, "":
		return t.Format("2006-01-02 15:04:05") + repeated(t), nil
	}
	return "", fmt.Errorf("an unknown form of an instant: %w", ErrIntegrity)
}

// repeated is the offset of a local time that another instant has too, and "" for every other.
func repeated(t time.Time) string {
	_, offset := t.Zone()
	start, end := t.ZoneBounds()
	twice := false
	if !end.IsZero() {
		_, next := end.Zone()
		twice = !t.Add(time.Duration(offset-next) * time.Second).Before(end)
	}
	if !twice && !start.IsZero() {
		_, before := start.Add(-time.Second).Zone()
		twice = t.Add(time.Duration(offset-before) * time.Second).Before(start)
	}
	if !twice {
		return ""
	}
	if offset%60 != 0 {
		return t.Format("-07:00:00")
	}
	return t.Format("-07:00")
}

// Label is a column's label with what its values are read in, as every reader of an instant is told it: `发运时间（Asia/Shanghai）`.
func (c *Clock) Label(label string) string { return label + "（" + c.zone + "）" }
