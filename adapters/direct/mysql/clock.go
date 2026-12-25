package mysql

import (
	"time"
)

// MySQL turns a time without a zone into an instant only by tables an operator may not have loaded, and answers the input itself where they
// end. So a clock of the dataset's timezone is worked out here: what a query asks of instants becomes what it asks of the column as it is,
// which an index of the column serves, and the instants themselves are made of the texts that were read (direct.OnClock).

// stretch is the wall times, from up to to (as if they were UTC; the zero time leaves that side open), that the zone's clocks read at one
// offset.
type stretch struct {
	from, to time.Time
	offset   time.Duration
}

// stretches lists them in order from the instant a to the instant b, each beginning where the one before ends. The first reaches back and
// the last ahead without a bound when the zone's rules do. A clock set back or forward at T to the offset after it reads every wall time from
// T+after with that offset: of an hour that is shown twice the second, and what is skipped still with the offset before (direct.OnClock).
func stretches(zone *time.Location, a, b time.Time) []stretch {
	var out []stretch
	for at := a.In(zone); ; {
		start, end := at.ZoneBounds()
		_, seconds := at.Zone()
		s := stretch{offset: time.Duration(seconds) * time.Second}
		if len(out) > 0 {
			s.from = out[len(out)-1].to
		} else if !start.IsZero() {
			s.from = start.UTC().Add(s.offset)
		}
		if end.IsZero() {
			return append(out, s)
		}
		// Beyond a zone's list of changes, by its rule, the bounds of the last day of a leap year end before that day: a step always goes on.
		if !end.After(at) {
			end = at.Add(24 * time.Hour)
		}
		s.to = wallAfter(end)
		out = append(out, s)
		if end.After(b) {
			return out
		}
		at = end
	}
}

// wallAfter is what the clocks show at a change once they are changed.
func wallAfter(change time.Time) time.Time {
	_, after := change.Zone()
	return change.UTC().Add(time.Duration(after) * time.Second)
}

// span is wall times from up to to; a nil side is open.
type span struct{ from, to *time.Time }

// margin is more than any clock is away from UTC, twice over.
const margin = 48 * time.Hour

// walls is the wall times whose instants are at or after lo and before hi, either of which may be open.
func walls(zone *time.Location, lo, hi *time.Time) []span {
	if lo == nil && hi == nil {
		return []span{{}}
	}
	var list []stretch
	switch {
	case lo == nil:
		list = stretches(zone, hi.Add(-margin), hi.Add(margin))
		list[0].from = time.Time{}
	case hi == nil:
		list = stretches(zone, lo.Add(-margin), lo.Add(margin))
		list[len(list)-1].to = time.Time{}
	default:
		list = stretches(zone, lo.Add(-margin), hi.Add(margin))
	}
	var out []span
	for _, s := range list {
		var v span
		if !s.from.IsZero() {
			v.from = &s.from
		}
		if !s.to.IsZero() {
			v.to = &s.to
		}
		if lo != nil {
			if w := lo.UTC().Add(s.offset); v.from == nil || w.After(*v.from) {
				v.from = &w
			}
		}
		if hi != nil {
			if w := hi.UTC().Add(s.offset); v.to == nil || w.Before(*v.to) {
				v.to = &w
			}
		}
		if v.from != nil && v.to != nil && !v.from.Before(*v.to) {
			continue
		}
		if n := len(out); n > 0 && out[n-1].to != nil && v.from != nil && out[n-1].to.Equal(*v.from) {
			out[n-1].to = v.to
			continue
		}
		out = append(out, v)
	}
	return out
}

// gap is wall times that the zone's clocks skip, and how much later the clocks show the same instants.
type gap struct {
	from, to time.Time
	by       time.Duration
}

// The years whose skipped hours a grouped statement knows. Outside them a time that no clock ever showed makes a group of its own.
const (
	firstGapYear = 1900
	lastGapYear  = 2100
)

func gaps(zone *time.Location) []gap {
	var out []gap
	list := stretches(zone, time.Date(firstGapYear, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(lastGapYear+1, 1, 1, 0, 0, 0, 0, time.UTC))
	for i := 1; i < len(list); i++ {
		if by := list[i].offset - list[i-1].offset; by > 0 {
			out = append(out, gap{list[i].from.Add(-by), list[i].from, by})
		}
	}
	return out
}
