package reports_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"idp.local/reporting/layouts"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/reports"
)

// byService is the pieces of the shipments by service, and across by the month of their pick-up.
func byService() reports.Presentation {
	return reports.Presentation{Kind: "summary", Label: "按服务", Summary: &reports.Grouped{
		Rows:    []reports.Group{{Field: "shipment.service_code", Label: "服务类型"}},
		Across:  &reports.Group{Field: "shipment.picked_up_at", By: "month"},
		Metrics: []reports.Added{{ID: "shipment.pieces", Label: "件", Format: &layouts.Format{Zero: "dash"}}},
		Count:   "票数", Chart: "bar", Footnote: "按揽收时间"}}
}

func withSummary(change func(*reports.Presentation)) reports.Document {
	d, p := report(), byService()
	change(&p)
	d.Presentations = append(d.Presentations, p)
	return d
}

func TestASummaryOfAReportIsHeldToItsShapeAndItsDataset(t *testing.T) {
	set := transit(t)
	for name, c := range map[string]struct {
		change func(*reports.Presentation)
		shape  string
		fits   string
	}{
		"as it is":                     {func(p *reports.Presentation) {}, "", ""},
		"no name":                      {func(p *reports.Presentation) { p.Label = "" }, "SHAPE presentations.2", ""},
		"a summary of nothing":         {func(p *reports.Presentation) { p.Summary = nil }, "SHAPE presentations.2", ""},
		"a summary that is printed":    {func(p *reports.Presentation) { p.Print = true }, "SHAPE presentations.2", ""},
		"no groups":                    {func(p *reports.Presentation) { p.Summary.Rows = nil }, "SHAPE presentations.2.rows", ""},
		"a period that is none":        {func(p *reports.Presentation) { p.Summary.Across.By = "hour" }, "SHAPE presentations.2.across", ""},
		"the same groups twice":        {func(p *reports.Presentation) { p.Summary.Across = &p.Summary.Rows[0] }, "TWICE presentations.2.across", ""},
		"nothing to show":              {func(p *reports.Presentation) { p.Summary.Metrics, p.Summary.Count = nil, "" }, "SHAPE presentations.2.count", ""},
		"a sum as an instant":          {func(p *reports.Presentation) { p.Summary.Metrics[0].Format = &layouts.Format{Datetime: "date"} }, "SHAPE presentations.2", ""},
		"a chart that is none":         {func(p *reports.Presentation) { p.Summary.Chart = "radar" }, "SHAPE presentations.2.chart", ""},
		"a pie of a cross-tab":         {func(p *reports.Presentation) { p.Summary.Chart = "pie" }, "SHAPE presentations.2.chart", ""},
		"a metric that is not summed":  {func(p *reports.Presentation) { p.Summary.Metrics[0].ID = "shipment.transit_hours" }, "", "NOT_SUMMED presentations.2.metrics.0"},
		"groups by a metric":           {func(p *reports.Presentation) { p.Summary.Rows[0].Field = "shipment.pieces" }, "", "NOT_A_DIMENSION presentations.2.rows.0"},
		"groups by what is not there":  {func(p *reports.Presentation) { p.Summary.Across.Field = "shipment.weight" }, "", "NOT_A_DIMENSION presentations.2.across"},
		"the month of a text":          {func(p *reports.Presentation) { p.Summary.Rows[0].By = "month" }, "", "NOT_A_DATE presentations.2.rows.0"},
		"every instant is a group too": {func(p *reports.Presentation) { p.Summary.Across.By = "" }, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			d := withSummary(c.change)
			e := reports.Validate(d)
			if c.shape != "" {
				if !errors.Is(e, r.ErrInvalid) || refusal(t, e) != c.shape {
					t.Fatalf("%v, want %s", e, c.shape)
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			if e = reports.Check(d, set); c.fits == "" && e != nil || c.fits != "" && refusal(t, e) != c.fits {
				t.Fatalf("%v, want %s", e, c.fits)
			}
		})
	}
	// A report is shown in at most so many ways, whichever they are.
	many := report()
	for len(many.Presentations) < reports.MaxPresentations {
		many.Presentations = append(many.Presentations, byService())
	}
	if e := reports.Validate(many); e != nil {
		t.Fatal(e)
	}
	many.Presentations = append(many.Presentations, byService())
	if e := reports.Validate(many); refusal(t, e) != "SHAPE presentations" {
		t.Fatal(e)
	}
}

// The file of a report has its summaries in their order and then its table; a report without a table has a file of summaries.
func TestTheFileOfAReportHasItsSummaries(t *testing.T) {
	d := withSummary(func(*reports.Presentation) {})
	p, e := reports.FileOf(d, "xlsx")
	if e != nil || len(p.Summaries) != 1 || len(p.Columns) != 3 {
		t.Fatalf("%+v (%v)", p, e)
	}
	got := p.Summaries[0]
	want := r.PresentedSummary{Title: "按服务", Footnote: "按揽收时间", Count: "票数", Chart: "bar", Labels: []string{"服务类型", ""},
		Summary: r.Summary{Rows: []r.GroupBy{{Field: "shipment.service_code"}}, Across: &r.GroupBy{Field: "shipment.picked_up_at", By: "month"}, Metrics: []string{"shipment.pieces"}},
		Metrics: []r.PresentedMetric{{Label: "件", Format: &r.NumberFormat{Grouping: true, Negative: r.NegativeMinus, Zero: r.ZeroDash}}}}
	if r.Digest(got) != r.Digest(want) {
		t.Errorf("%+v\nwant %+v", got, want)
	}
	d.Presentations = d.Presentations[1:]
	if e = reports.Validate(d); e != nil {
		t.Fatal(e)
	}
	if p, e = reports.FileOf(d, "pdf"); e != nil || len(p.Summaries) != 1 || len(p.Columns) != 0 || p.Validate() != nil {
		t.Fatalf("%+v (%v)", p, e)
	}
	// The reader's summaries take the place of the report's; a file of summaries keeps one.
	other := *byService().Summary
	other.Across, other.Chart = nil, "pie"
	set := transit(t)
	mine, e := reports.WithSummaries(p, []reports.Chosen{{Label: "我的", Summary: other}, {Label: "按服务", Summary: *byService().Summary}}, set.Columns, set.Dimensions)
	if e != nil || len(mine.Summaries) != 2 || mine.Summaries[0].Title != "我的" || mine.Summaries[0].Summary.Across != nil || len(p.Summaries) != 1 || p.Summaries[0].Summary.Across == nil {
		t.Fatalf("%+v (%v)", mine.Summaries, e)
	}
	if _, e = reports.WithSummaries(p, []reports.Chosen{}, set.Columns, set.Dimensions); refusal(t, e) != "SHAPE summaries" {
		t.Error(e)
	}
	many := slices.Repeat([]reports.Chosen{{Label: "x", Summary: *byService().Summary}}, r.MaxSummaries+1)
	if _, e = reports.WithSummaries(p, many, set.Columns, set.Dimensions); refusal(t, e) != "SHAPE summaries" {
		t.Error(e)
	}
	if most, e := reports.WithSummaries(p, many[1:], set.Columns, set.Dimensions); e != nil || len(most.Summaries) != r.MaxSummaries {
		t.Errorf("%+v (%v)", most, e)
	}
	with, _ := reports.FileOf(withSummary(func(*reports.Presentation) {}), "xlsx")
	if none, e := reports.WithSummaries(with, []reports.Chosen{}, set.Columns, set.Dimensions); e != nil || len(none.Summaries) != 0 || len(none.Columns) != 3 {
		t.Errorf("%+v (%v)", none, e)
	}
	other.Rows = nil
	if _, e = reports.WithSummaries(p, []reports.Chosen{{Label: "x", Summary: *byService().Summary}, {Label: "x", Summary: other}}, set.Columns, set.Dimensions); refusal(t, e) != "SHAPE summaries.1.rows" {
		t.Error(e)
	}
	for name, label := range map[string]string{"no name": "", "a long one": strings.Repeat("长", 200), "two lines": "a\nb"} {
		if _, e = reports.WithSummaries(p, []reports.Chosen{{Label: label, Summary: *byService().Summary}}, set.Columns, set.Dimensions); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("%s: %v", name, e)
		}
	}
}
