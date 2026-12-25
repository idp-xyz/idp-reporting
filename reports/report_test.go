package reports_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/layouts"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/reports"
)

// transit is the simulator's dataset with instants, a nullable column and closed values, and the report the tests start from: the shipments
// of a period, by service, for companies the reader names.
func transit(t *testing.T) r.Dataset {
	t.Helper()
	owner := contractsim.DemoOwner(contractsim.DemoPrincipal(), contractsim.TransitIntegration)
	sim := contractsim.Transit()
	sim.Grant(owner, contractsim.TransitGrant())
	sets, e := sim.DescribeCatalog(context.Background(), r.SourceContext{Owner: owner, SourceTenant: "tenant_a"})
	if e != nil || len(sets) != 1 {
		t.Fatal(sets, e)
	}
	return sets[0]
}

func report() reports.Document {
	return reports.Document{Schema: "1.0", Name: "运单时效", Folder: "运营", Description: "按揽收时间看在途",
		Binding: layouts.Binding{Integration: contractsim.TransitIntegration, Dataset: r.Ref{ID: "shipments.transit", Version: "1.0.0"}},
		Parameters: []reports.Parameter{
			{ID: "company", Label: "公司", Required: true, Target: reports.Target{Kind: "companies"}, Default: &reports.Value{Values: []string{"company_demo"}}},
			{ID: "picked_up", Label: "揽收时间", Target: reports.Target{Kind: "filter", Field: "shipment.picked_up_at", Operator: "between"}, Default: &reports.Value{Relative: "last_month"}},
			{ID: "service", Label: "服务", Target: reports.Target{Kind: "filter", Field: "shipment.service_code", Operator: "in"}},
		},
		Fixed: reports.Fixed{AsOf: &reports.Value{Relative: "today"}, Filters: []reports.FixedFilter{{Field: "shipment.delivered_at", Operator: "not_null"}}},
		Sort:  []r.Sort{{Field: "shipment.picked_up_at", Direction: "desc"}},
		Presentations: []reports.Presentation{
			{Kind: "table", Table: &reports.Table{Title: "运单时效", Columns: []layouts.Column{{ID: "shipment.no", Align: "left"}, {ID: "shipment.service_code", Align: "left"}, {ID: "shipment.pieces", Align: "right"}}, Subtotals: &layouts.Subtotals{By: "shipment.service_code"}}},
			{Kind: "document", Label: "交接单", Template: &reports.TemplateRef{ID: strings.Repeat("a", 32), Version: 2}},
		},
		Formats: []string{"xlsx", "pdf"}}
}

func refusal(t *testing.T, e error) string {
	t.Helper()
	d, ok := reports.DetailOf(e)
	if !ok {
		t.Fatalf("no detail: %v", e)
	}
	return d.Reason + " " + d.Entry
}

func TestAReportIsHeldToItsShape(t *testing.T) {
	if e := reports.Validate(report()); e != nil {
		t.Fatal(e)
	}
	for name, c := range map[string]struct {
		change func(*reports.Document)
		want   string
	}{
		"another schema":            {func(d *reports.Document) { d.Schema = "2.0" }, "SHAPE schema_version"},
		"no name":                   {func(d *reports.Document) { d.Name = " " }, "SHAPE name"},
		"a long name":               {func(d *reports.Document) { d.Name = strings.Repeat("名", 41) }, "SHAPE name"},
		"a blank folder":            {func(d *reports.Document) { d.Folder = "\t" }, "SHAPE folder"},
		"a long description":        {func(d *reports.Document) { d.Description = strings.Repeat("长", 401) }, "SHAPE description"},
		"no dataset version":        {func(d *reports.Document) { d.Binding.Dataset.Version = "" }, "SHAPE binding"},
		"a bad parameter id":        {func(d *reports.Document) { d.Parameters[1].ID = "Period" }, "SHAPE parameters.1"},
		"an id twice":               {func(d *reports.Document) { d.Parameters[2].ID = "company" }, "SHAPE parameters.2"},
		"no label":                  {func(d *reports.Document) { d.Parameters[1].Label = "" }, "SHAPE parameters.picked_up"},
		"a long help":               {func(d *reports.Document) { d.Parameters[1].Help = strings.Repeat("a", 201) }, "SHAPE parameters.picked_up"},
		"an unknown target":         {func(d *reports.Document) { d.Parameters[1].Target.Kind = "sort" }, "SHAPE parameters.picked_up"},
		"an operator of no value":   {func(d *reports.Document) { d.Parameters[1].Target.Operator = "null"; d.Parameters[1].Default = nil }, "SHAPE parameters.picked_up"},
		"companies left out":        {func(d *reports.Document) { d.Parameters[0].Required = false }, "SHAPE parameters.company"},
		"companies with a field":    {func(d *reports.Document) { d.Parameters[0].Target.Field = "company" }, "SHAPE parameters.company"},
		"nobody decides the date":   {func(d *reports.Document) { d.Fixed.AsOf = nil }, "NOT_COVERED fixed.as_of"},
		"nobody decides a company":  {func(d *reports.Document) { d.Parameters = d.Parameters[1:] }, "NOT_COVERED fixed.company_ids"},
		"both decide the companies": {func(d *reports.Document) { d.Fixed.Companies = []string{"c"} }, "TWICE fixed.company_ids"},
		"a filter decided twice": {func(d *reports.Document) {
			d.Fixed.Filters = append(d.Fixed.Filters, reports.FixedFilter{Field: "shipment.service_code", Operator: "in", Value: &reports.Value{Values: []string{"express"}}})
		}, "TWICE fixed.filters.1"},
		"a parameter twice": {func(d *reports.Document) {
			p := d.Parameters[2]
			p.ID = "again"
			d.Parameters = append(d.Parameters, p)
		}, "TWICE parameters.again"},
		"both forms of a value":    {func(d *reports.Document) { d.Parameters[1].Default.Values = []string{"a", "b"} }, "VALUE parameters.picked_up"},
		"neither form":             {func(d *reports.Document) { d.Parameters[1].Default = &reports.Value{} }, "VALUE parameters.picked_up"},
		"a day for a period":       {func(d *reports.Document) { d.Parameters[1].Default.Relative = "today" }, "VALUE parameters.picked_up"},
		"a period for a day":       {func(d *reports.Document) { d.Fixed.AsOf.Relative = "last_month" }, "VALUE fixed.as_of"},
		"an unknown relative date": {func(d *reports.Document) { d.Fixed.AsOf.Relative = "tomorrow" }, "VALUE fixed.as_of"},
		"a date that is none":      {func(d *reports.Document) { d.Fixed.AsOf = &reports.Value{Values: []string{"2026-02-30"}} }, "VALUE fixed.as_of"},
		"a company twice":          {func(d *reports.Document) { d.Parameters[0].Default.Values = []string{"c", "c"} }, "VALUE parameters.company"},
		"one end of a period": {func(d *reports.Document) {
			d.Parameters[1].Default = &reports.Value{Values: []string{"2026-10-01T00:00:00Z"}}
		}, "VALUE parameters.picked_up"},
		"a value where none is":      {func(d *reports.Document) { d.Fixed.Filters[0].Value = &reports.Value{Values: []string{"x"}} }, "SHAPE fixed.filters.0"},
		"no value where one is":      {func(d *reports.Document) { d.Fixed.Filters[0].Operator = "le" }, "SHAPE fixed.filters.0"},
		"a sort twice":               {func(d *reports.Document) { d.Sort = append(d.Sort, d.Sort[0]) }, "SHAPE sort.1"},
		"no presentation":            {func(d *reports.Document) { d.Presentations = nil }, "SHAPE presentations"},
		"two tables":                 {func(d *reports.Document) { d.Presentations = append(d.Presentations, d.Presentations[0]) }, "SHAPE presentations.2"},
		"a document without a name":  {func(d *reports.Document) { d.Presentations[1].Label = "" }, "SHAPE presentations.1"},
		"a document of no version":   {func(d *reports.Document) { d.Presentations[1].Template.Version = 0 }, "SHAPE presentations.1"},
		"a table that is a document": {func(d *reports.Document) { d.Presentations[0].Template = d.Presentations[1].Template }, "SHAPE presentations.0"},
		"a table of no column":       {func(d *reports.Document) { d.Presentations[0].Table.Columns = nil }, "TABLE presentations"},
		"a format twice":             {func(d *reports.Document) { d.Formats = []string{"pdf", "pdf"} }, "SHAPE export_formats"},
		"an export of no table":      {func(d *reports.Document) { d.Presentations = d.Presentations[1:] }, "SHAPE export_formats"},
	} {
		t.Run(name, func(t *testing.T) {
			d := report()
			c.change(&d)
			e := reports.Validate(d)
			if !errors.Is(e, r.ErrInvalid) || refusal(t, e) != c.want {
				t.Fatalf("%v, want %s", e, c.want)
			}
		})
	}
	big := report()
	for len(big.Presentations[0].Table.Columns) < 100 {
		big.Presentations[0].Table.Columns = append(big.Presentations[0].Table.Columns, layouts.Column{ID: strings.Repeat("c", 128), Align: "left"})
	}
	big.Presentations[0].Table.Footnote = strings.Repeat("a", 128<<10)
	if e := reports.Validate(big); !errors.Is(e, r.ErrBudget) {
		t.Fatal(e)
	}
}

func TestAReportIsHeldToItsDataset(t *testing.T) {
	set := transit(t)
	if e := reports.Check(report(), set); e != nil {
		t.Fatal(e)
	}
	filter := func(field, op string, v *reports.Value) func(*reports.Document) {
		return func(d *reports.Document) {
			d.Fixed.Filters = []reports.FixedFilter{{Field: field, Operator: op, Value: v}}
		}
	}
	for name, c := range map[string]struct {
		change func(*reports.Document)
		want   string
	}{
		"a field that is not published":     {filter("shipment.no", "eq", &reports.Value{Values: []string{"TR-1"}}), "NOT_PUBLISHED fixed.filters.0"},
		"an operator that is not published": {func(d *reports.Document) { d.Parameters[2].Target.Operator = "ne" }, "NOT_PUBLISHED parameters.service"},
		"a value outside the closed list":   {func(d *reports.Document) { d.Parameters[2].Default = &reports.Value{Values: []string{"air"}} }, "VALUE parameters.service"},
		"a number of another scale":         {filter("shipment.transit_hours", "ge", &reports.Value{Values: []string{"12.25"}}), "VALUE fixed.filters.0"},
		"a period that ends before it begins": {func(d *reports.Document) {
			d.Parameters[1].Default = &reports.Value{Values: []string{"2026-10-02T00:00:00Z", "2026-10-01T00:00:00Z"}}
		}, "VALUE parameters.picked_up"},
		"a relative date for a number":   {filter("shipment.transit_hours", "ge", &reports.Value{Relative: "today"}), "VALUE fixed.filters.0"},
		"an instant equal to a day":      {filter("shipment.picked_up_at", "eq", &reports.Value{Relative: "today"}), "VALUE fixed.filters.0"},
		"a sort that is not published":   {func(d *reports.Document) { d.Sort[0].Field = "shipment.no" }, "NOT_PUBLISHED sort.0"},
		"a column that is not there":     {func(d *reports.Document) { d.Presentations[0].Table.Columns[0].ID = "shipment.weight" }, "TABLE presentations"},
		"a subtotal by a metric":         {func(d *reports.Document) { d.Presentations[0].Table.Subtotals.By = "shipment.pieces" }, "TABLE presentations"},
		"a number format on a text":      {func(d *reports.Document) { d.Presentations[0].Table.Columns[0].Format = &layouts.Format{Zero: "dash"} }, "TABLE presentations"},
		"another version of the dataset": {func(d *reports.Document) { d.Binding.Dataset.Version = "2.0.0" }, "DATASET_ABSENT binding"},
	} {
		t.Run(name, func(t *testing.T) {
			d := report()
			c.change(&d)
			if e := reports.Validate(d); e != nil {
				t.Fatalf("not a shape: %v", e)
			}
			e := reports.Check(d, set)
			if refusal(t, e) != c.want {
				t.Fatalf("%v, want %s", e, c.want)
			}
		})
	}
	// A filter the dataset requires is decided for every run: by a required parameter or a fixed value, once.
	set.Filters = slices.Clone(set.Filters)
	set.Filters[2].Required = true // shipment.picked_up_at
	d := report()
	if e := reports.Check(d, set); refusal(t, e) != "NOT_COVERED filters.shipment.picked_up_at" {
		t.Fatal(e)
	}
	d.Parameters[1].Required = true
	if e := reports.Check(d, set); e != nil {
		t.Fatal(e)
	}
	d.Fixed.Filters = append(d.Fixed.Filters, reports.FixedFilter{Field: "shipment.picked_up_at", Operator: "ge", Value: &reports.Value{Relative: "month_start"}})
	if e := reports.Check(d, set); refusal(t, e) != "NOT_COVERED filters.shipment.picked_up_at" {
		t.Fatal(e)
	}
	d.Parameters = append(d.Parameters[:1:1], d.Parameters[2])
	if e := reports.Check(d, set); e != nil {
		t.Fatal(e)
	}
}

func TestAReaderChoosesTheParametersAndNothingElse(t *testing.T) {
	set := transit(t)
	// 2026-12-24 01:30 in Shanghai, which is still the 23rd in UTC.
	now := time.Date(2026, 12, 23, 17, 30, 0, 0, time.UTC)
	q, resolved, e := reports.Resolve(report(), set, nil, now)
	if e != nil {
		t.Fatal(e)
	}
	// November in Shanghai: its first second is 16:00 of 31 October in UTC, its last 15:59:59 of 30 November.
	november := `["2026-10-31T16:00:00Z","2026-11-30T15:59:59Z"]`
	if q.AsOf != "2026-12-24" || !slices.Equal(q.Companies, []string{"company_demo"}) || q.Timezone != "Asia/Shanghai" || q.Integration != contractsim.TransitIntegration ||
		!slices.Equal(q.Filters, []r.Filter{{Field: "shipment.delivered_at", Operator: "not_null"}, {Field: "shipment.picked_up_at", Operator: "between", Value: november}}) ||
		!slices.Equal(q.Sort, []r.Sort{{Field: "shipment.picked_up_at", Direction: "desc"}}) {
		t.Fatalf("%+v", q)
	}
	if e = r.ValidateQuery(q, set); e != nil {
		t.Fatal("the platform refuses the report's query:", e)
	}
	if len(resolved) != 2 || resolved[0].ID != "company" || resolved[1].ID != "picked_up" || !slices.Equal(resolved[1].Values, []string{"2026-10-31T16:00:00Z", "2026-11-30T15:59:59Z"}) || resolved[1].Relative != "" {
		t.Fatalf("%+v", resolved)
	}
	// The reader's own values; an optional parameter is cleared by giving it none.
	q, resolved, e = reports.Resolve(report(), set, []reports.Argument{{ID: "service", Values: []string{"standard", "express"}}, {ID: "picked_up"}, {ID: "company", Values: []string{"company_b", "company_a"}}}, now)
	if e != nil {
		t.Fatal(e)
	}
	if !slices.Equal(q.Companies, []string{"company_a", "company_b"}) || !slices.Equal(q.Filters, []r.Filter{{Field: "shipment.delivered_at", Operator: "not_null"}, {Field: "shipment.service_code", Operator: "in", Value: `["standard","express"]`}}) || len(resolved) != 2 {
		t.Fatalf("%+v %+v", q, resolved)
	}
	for name, c := range map[string]struct {
		arguments []reports.Argument
		want      string
	}{
		"a parameter the report does not have": {[]reports.Argument{{ID: "country", Values: []string{"US"}}}, "UNKNOWN parameters.country"},
		"a name that is not an id":             {[]reports.Argument{{ID: "a secret value"}}, "UNKNOWN parameters"},
		"a parameter twice":                    {[]reports.Argument{{ID: "service", Values: []string{"express"}}, {ID: "service"}}, "UNKNOWN parameters.service"},
		"no company":                           {[]reports.Argument{{ID: "company"}}, "REQUIRED parameters.company"},
		"a value outside the closed list":      {[]reports.Argument{{ID: "service", Values: []string{"air"}}}, "VALUE parameters.service"},
		"a day for instants":                   {[]reports.Argument{{ID: "picked_up", Values: []string{"2026-10-01", "2026-10-31"}}}, "VALUE parameters.picked_up"},
		"both forms":                           {[]reports.Argument{{ID: "picked_up", Relative: "this_month", Values: []string{"a", "b"}}}, "VALUE parameters.picked_up"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, e := reports.Resolve(report(), set, c.arguments, now)
			if !errors.Is(e, r.ErrInvalid) || refusal(t, e) != c.want {
				t.Fatalf("%v, want %s", e, c.want)
			}
			if strings.Contains(e.Error(), "air") || strings.Contains(e.Error(), "secret") {
				t.Fatal("the refusal carries the value:", e)
			}
		})
	}
}

// The relative dates on calendars written by hand: the end of a month, of a year and of a February, in a zone ahead of UTC and one behind.
func TestRelativeDatesAreTheDatasetsCalendar(t *testing.T) {
	set := transit(t)
	set.Columns = slices.Clone(set.Columns)
	set.Columns[3].Type = "date" // shipment.picked_up_at as a date
	resolve := func(zone string, now time.Time, target reports.Target, relative string) string {
		t.Helper()
		d := report()
		set.Timezone = zone
		d.Parameters = d.Parameters[:1]
		if target.Kind == "as_of" {
			d.Fixed.AsOf = &reports.Value{Relative: relative}
			d.Fixed.Filters = nil
		} else {
			d.Fixed.Filters = []reports.FixedFilter{{Field: "shipment.picked_up_at", Operator: target.Operator, Value: &reports.Value{Relative: relative}}}
		}
		if e := errors.Join(reports.Validate(d), reports.Check(d, set)); e != nil {
			t.Fatal(e)
		}
		q, _, e := reports.Resolve(d, set, nil, now)
		if e != nil {
			t.Fatal(e)
		}
		if target.Kind == "as_of" {
			return q.AsOf
		}
		return q.Filters[0].Value
	}
	at := func(s string) time.Time { v, e := time.Parse(time.RFC3339, s); check(t, e); return v }
	asOf, between := reports.Target{Kind: "as_of"}, reports.Target{Kind: "filter", Operator: "between"}
	for _, c := range []struct{ zone, now, relative, want string }{
		{"Asia/Shanghai", "2026-12-31T16:00:00Z", "today", "2027-01-01"},
		{"America/New_York", "2027-01-01T04:59:59Z", "today", "2026-12-31"},
		{"Asia/Shanghai", "2026-12-31T16:00:00Z", "yesterday", "2026-12-31"},
		{"Asia/Shanghai", "2028-03-01T00:00:00Z", "yesterday", "2028-02-29"},
		{"Asia/Shanghai", "2027-01-15T00:00:00Z", "month_start", "2027-01-01"},
		{"Asia/Shanghai", "2027-01-15T00:00:00Z", "last_month_end", "2026-12-31"},
		{"Asia/Shanghai", "2027-03-31T00:00:00Z", "last_month_end", "2027-02-28"},
	} {
		if got := resolve(c.zone, at(c.now), asOf, c.relative); got != c.want {
			t.Errorf("%s in %s at %s: %s, want %s", c.relative, c.zone, c.now, got, c.want)
		}
	}
	for _, c := range []struct{ zone, now, relative, want string }{
		{"Asia/Shanghai", "2028-02-10T00:00:00Z", "this_month", `["2028-02-01","2028-02-29"]`},
		{"Asia/Shanghai", "2027-01-31T00:00:00Z", "last_month", `["2026-12-01","2026-12-31"]`},
		{"Asia/Shanghai", "2027-03-31T00:00:00Z", "last_month", `["2027-02-01","2027-02-28"]`},
		{"Asia/Shanghai", "2027-01-03T00:00:00Z", "last_7_days", `["2026-12-28","2027-01-03"]`},
		{"America/New_York", "2027-01-03T02:00:00Z", "last_30_days", `["2026-12-04","2027-01-02"]`},
		{"Asia/Shanghai", "2026-12-31T16:00:00Z", "this_year", `["2027-01-01","2027-12-31"]`},
	} {
		if got := resolve(c.zone, at(c.now), between, c.relative); got != c.want {
			t.Errorf("%s in %s at %s: %s, want %s", c.relative, c.zone, c.now, got, c.want)
		}
	}
	// On instants a day is whole: `le` reaches its last second and `gt` begins after it. New York on 1 November 2026 has 25 hours.
	set.Columns[3].Type = "datetime"
	now := at("2026-11-01T15:00:00Z")
	for op, want := range map[string]string{"ge": "2026-11-01T04:00:00Z", "lt": "2026-11-01T04:00:00Z", "le": "2026-11-02T04:59:59Z", "gt": "2026-11-02T04:59:59Z"} {
		if got := resolve("America/New_York", now, reports.Target{Kind: "filter", Operator: op}, "today"); got != want {
			t.Errorf("%s today: %s, want %s", op, got, want)
		}
	}
}

func check(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}

// The defaults a page shows are the values a run without arguments takes.
func TestTheDefaultsShownAreTheOnesARunTakes(t *testing.T) {
	set, d := transit(t), report()
	d.Fixed.AsOf = nil
	d.Parameters = append(d.Parameters, reports.Parameter{ID: "at", Label: "时点", Required: true, Target: reports.Target{Kind: "as_of"}, Default: &reports.Value{Relative: "last_month_end"}})
	for _, at := range []string{"2026-03-01T00:30:00+08:00", "2026-02-28T17:00:00Z", "2026-12-31T23:59:59+08:00"} {
		now, _ := time.Parse(time.RFC3339, at)
		shown, e := reports.Defaults(d, set, now)
		check(t, e)
		_, taken, e := reports.Resolve(d, set, nil, now)
		check(t, e)
		if len(shown) != 3 || r.Digest(shown) != r.Digest(taken) {
			t.Fatalf("at %s: %+v, a run takes %+v", at, shown, taken)
		}
	}
}
