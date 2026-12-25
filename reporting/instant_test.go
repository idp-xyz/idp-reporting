package reporting_test

import (
	"errors"
	"testing"
	"time"

	r "idp.local/reporting/reporting"
)

// One instant has one text (S26-C, ADR 0028 decision 2): twenty characters, UTC, whole seconds, years 1 to 9999.
func TestAnInstantHasOneText(t *testing.T) {
	column := r.Column{ID: "at", Label: "时间", Type: "datetime"}
	for _, v := range []string{"2026-12-24T07:30:00Z", "0001-01-01T00:00:00Z", "9999-12-31T23:59:59Z", "2024-02-29T00:00:00Z"} {
		if at, ok := r.ParseInstant(v); !ok || at.UTC().Format(time.RFC3339) != v || !r.ValidFilterValue(v, column) {
			t.Errorf("%s is an instant", v)
		}
	}
	for _, v := range []string{"", "2026-12-24", "2026-12-24T07:30:00", "2026-12-24T07:30Z", "2026-12-24 07:30:00Z", "2026-12-24t07:30:00z", "2026-12-24T07:30:00+00:00", "2026-12-24T15:30:00+08:00", "2026-12-24T07:30:00.5Z", "2026-12-24T07:30:0.Z", "2026-12-24T7:30:00.1Z", "2026-02-29T00:00:00Z", "2026-12-24T24:00:00Z", "2026-12-24T07:30:60Z", "0000-01-01T00:00:00Z", "10000-01-01T00:00:00Z", " 2026-12-24T07:30:00Z"} {
		if _, ok := r.ParseInstant(v); ok || r.ValidFilterValue(v, column) {
			t.Errorf("%q is no instant", v)
		}
	}
	// The texts sort as the instants do, and a filter's bounds compare so.
	if r.CompareValues(column, "2026-10-25T17:05:30Z", "2026-10-26T03:00:00Z") >= 0 || r.CompareValues(column, "2026-10-25T17:05:30Z", "2026-10-25T17:05:30Z") != 0 {
		t.Error("the order of two instants")
	}
	for _, op := range r.FilterOperators {
		want := op != r.OpPrefix && op != r.OpContains && op != r.OpNull && op != r.OpNotNull
		if r.OperatorFits(op, column) != want {
			t.Errorf("%s fits a datetime column: %v", op, !want)
		}
	}
}

// An instant is shown as the local time of the dataset's timezone, in three forms; a local time the clocks show twice says which it is.
func TestAClockShowsTheLocalTime(t *testing.T) {
	for _, c := range []struct{ zone, v, second, minute, date string }{
		{"Asia/Shanghai", "2026-10-25T17:05:30Z", "2026-10-26 01:05:30", "2026-10-26 01:05", "2026-10-26"},
		{"UTC", "2026-10-25T17:05:30Z", "2026-10-25 17:05:30", "2026-10-25 17:05", "2026-10-25"},
		{"America/New_York", "2026-07-01T03:59:59Z", "2026-06-30 23:59:59", "2026-06-30 23:59", "2026-06-30"},
		// The clocks of Berlin go back at 01:00 UTC on 25 October 2026: 02:00 to 02:59:59 comes twice, and nothing else does.
		{"Europe/Berlin", "2026-10-24T23:59:59Z", "2026-10-25 01:59:59", "2026-10-25 01:59", "2026-10-25"},
		{"Europe/Berlin", "2026-10-25T00:00:00Z", "2026-10-25 02:00:00+02:00", "2026-10-25 02:00+02:00", "2026-10-25"},
		{"Europe/Berlin", "2026-10-25T00:59:59Z", "2026-10-25 02:59:59+02:00", "2026-10-25 02:59+02:00", "2026-10-25"},
		{"Europe/Berlin", "2026-10-25T01:00:00Z", "2026-10-25 02:00:00+01:00", "2026-10-25 02:00+01:00", "2026-10-25"},
		{"Europe/Berlin", "2026-10-25T01:59:59Z", "2026-10-25 02:59:59+01:00", "2026-10-25 02:59+01:00", "2026-10-25"},
		{"Europe/Berlin", "2026-10-25T02:00:00Z", "2026-10-25 03:00:00", "2026-10-25 03:00", "2026-10-25"},
		// They go forward at 01:00 UTC on 29 March: 01:59:59 is followed by 03:00:00, and no time comes twice.
		{"Europe/Berlin", "2026-03-29T00:59:59Z", "2026-03-29 01:59:59", "2026-03-29 01:59", "2026-03-29"},
		{"Europe/Berlin", "2026-03-29T01:00:00Z", "2026-03-29 03:00:00", "2026-03-29 03:00", "2026-03-29"},
		// Half an hour back, on Lord Howe Island.
		{"Australia/Lord_Howe", "2026-04-04T14:45:00Z", "2026-04-05 01:45:00+11:00", "2026-04-05 01:45+11:00", "2026-04-05"},
		{"Australia/Lord_Howe", "2026-04-04T15:15:00Z", "2026-04-05 01:45:00+10:30", "2026-04-05 01:45+10:30", "2026-04-05"},
	} {
		clock, e := r.NewClock(c.zone)
		if e != nil {
			t.Fatal(c.zone, e)
		}
		for form, want := range map[string]string{"": c.second, r.InstantSecond: c.second, r.InstantMinute: c.minute, r.InstantDate: c.date} {
			if got, e := clock.Show(c.v, form); e != nil || got != want {
				t.Errorf("%s in %s as %q: %q, %v; want %q", c.v, c.zone, form, got, e, want)
			}
		}
	}
	clock, _ := r.NewClock("Asia/Shanghai")
	if _, e := clock.Show("2026-10-25", ""); !errors.Is(e, r.ErrIntegrity) {
		t.Errorf("a text that is no instant: %v", e)
	}
	if _, e := clock.Show("2026-10-25T17:05:30Z", "hour"); !errors.Is(e, r.ErrIntegrity) {
		t.Errorf("a form outside the set: %v", e)
	}
	if clock.Zone() != "Asia/Shanghai" || clock.Label("签收时间") != "签收时间（Asia/Shanghai）" {
		t.Error(clock.Zone(), clock.Label("签收时间"))
	}
	for _, zone := range []string{"", "Local", "Asia/Nowhere"} {
		if _, e := r.NewClock(zone); !errors.Is(e, r.ErrIntegrity) {
			t.Errorf("a clock of %q: %v", zone, e)
		}
	}
	if clock, e := r.ClockFor("", []r.Column{{ID: "a", Type: "date"}}); clock != nil || e != nil {
		t.Errorf("columns without an instant need no clock: %v %v", clock, e)
	}
}

// What a metric says of its sums: the closed set, on a metric only, `sum` on a number only; and a metric that says nothing is not summed.
func TestAMetricSaysWhetherItMayBeSummed(t *testing.T) {
	query := r.QuerySpec{SchemaVersion: "1.0", Integration: "p", Dataset: r.Ref{ID: "d", Version: "1"}, Companies: []string{"c"}, Metrics: []r.Ref{{ID: "m", Version: "1"}}, Dimensions: []string{"k"}, AsOf: "2026-10-26", Timezone: "Asia/Shanghai", Page: r.PageSpec{Limit: 50}}
	dataset := func(k, m r.Column, zone string) (r.QuerySpec, r.Dataset) {
		q := query
		q.Timezone = zone
		k.ID, k.Label, m.ID, m.Label = "k", "K", "m", "M"
		return q, r.Dataset{Ref: q.Dataset, Columns: []r.Column{k, m}, Metrics: q.Metrics, Dimensions: q.Dimensions, Timezone: zone}
	}
	text := r.Column{Type: "string"}
	for name, c := range map[string]struct {
		k, m   r.Column
		zone   string
		valid  bool
		summed bool
	}{
		"nothing":                     {text, r.Column{Type: "decimal", Scale: 2}, "Asia/Shanghai", true, false},
		"sum of a decimal":            {text, r.Column{Type: "decimal", Scale: 2, Aggregation: r.AggregateSum}, "Asia/Shanghai", true, true},
		"sum of an integer":           {text, r.Column{Type: "integer", Aggregation: r.AggregateSum}, "Asia/Shanghai", true, true},
		"none":                        {text, r.Column{Type: "decimal", Scale: 2, Aggregation: r.AggregateNone}, "Asia/Shanghai", true, false},
		"none of an instant":          {text, r.Column{Type: "datetime", Aggregation: r.AggregateNone}, "Asia/Shanghai", true, false},
		"sum of a text":               {text, r.Column{Type: "string", Aggregation: r.AggregateSum}, "Asia/Shanghai", false, false},
		"sum of a date":               {text, r.Column{Type: "date", Aggregation: r.AggregateSum}, "Asia/Shanghai", false, false},
		"sum of an instant":           {text, r.Column{Type: "datetime", Aggregation: r.AggregateSum}, "Asia/Shanghai", false, false},
		"a word outside the set":      {text, r.Column{Type: "decimal", Scale: 2, Aggregation: "average"}, "Asia/Shanghai", false, false},
		"a dimension that says sum":   {r.Column{Type: "integer", Aggregation: r.AggregateSum}, r.Column{Type: "integer"}, "Asia/Shanghai", false, false},
		"a dimension that says none":  {r.Column{Type: "integer", Aggregation: r.AggregateNone}, r.Column{Type: "integer"}, "Asia/Shanghai", false, false},
		"an instant with a scale":     {r.Column{Type: "datetime", Scale: 3}, r.Column{Type: "integer"}, "Asia/Shanghai", false, false},
		"an instant without a zone":   {r.Column{Type: "datetime"}, r.Column{Type: "integer"}, "", false, false},
		"an instant in a local zone":  {r.Column{Type: "datetime"}, r.Column{Type: "integer"}, "Local", false, false},
		"no instant, and a local one": {text, r.Column{Type: "integer"}, "Local", true, false},
	} {
		q, d := dataset(c.k, c.m, c.zone)
		e := r.ValidateQuery(q, d)
		if c.valid && e != nil || !c.valid && !errors.Is(e, r.ErrIntegrity) {
			t.Errorf("%s: %v", name, e)
		}
		if c.valid && d.Columns[1].Summed() != c.summed {
			t.Errorf("%s: summed %v", name, !c.summed)
		}
	}
}

// A presentation may say to what an instant is shown, on a column that holds instants and on no other.
func TestAPresentationShowsAnInstantInAKnownForm(t *testing.T) {
	columns := []r.Column{{ID: "at", Label: "时间", Type: "datetime"}, {ID: "n", Label: "N", Type: "integer"}}
	p := func(id, form string, f *r.NumberFormat) r.Presentation {
		return r.Presentation{Columns: []r.PresentedColumn{{ID: id, Align: r.AlignLeft, Instant: form, Format: f}}}
	}
	for _, form := range []string{"", r.InstantSecond, r.InstantMinute, r.InstantDate} {
		if v := p("at", form, nil); v.Validate() != nil || v.Fits(columns, []string{"at"}) != nil {
			t.Errorf("%q on an instant is refused", form)
		}
	}
	if e := p("at", "hour", nil).Validate(); !errors.Is(e, r.ErrInvalid) {
		t.Errorf("an unknown form: %v", e)
	}
	if e := p("n", r.InstantDate, nil).Fits(columns, nil); !errors.Is(e, r.ErrUnsupported) {
		t.Errorf("a form on a number: %v", e)
	}
	if e := p("at", "", &r.DefaultNumberFormat).Fits(columns, nil); !errors.Is(e, r.ErrUnsupported) {
		t.Errorf("a number's format on an instant: %v", e)
	}
	// A mark on an instant is one on a text: equal, not equal, blank; never an order (as on a date).
	mark := func(when, v string) r.Presentation {
		q := p("at", "", nil)
		q.Marks = []r.Mark{{Column: "at", When: when, Value: v, Mark: r.MarkBad}}
		return q
	}
	if e := mark(r.WhenEqual, "2026-10-25T17:05:30Z").Fits(columns, nil); e != nil {
		t.Error(e)
	}
	if e := mark(r.WhenLess, "5").Fits(columns, nil); !errors.Is(e, r.ErrUnsupported) {
		t.Errorf("an order: %v", e)
	}
}
