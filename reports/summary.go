package reports

import (
	"strconv"

	"idp.local/reporting/layouts"
	r "idp.local/reporting/reporting"
)

// Grouped is the rows of a run in groups, with the sums of the metrics that may be added (S30-B, ADR 0036 decision 7): what is asked
// (reporting.Summary) and how the answer is shown. On the page the reader may choose other groups and metrics for it; the report stays what it
// is.
type Grouped struct {
	Rows    []Group `json:"rows"`
	Across  *Group  `json:"across,omitempty"`
	Metrics []Added `json:"metrics,omitempty"`
	// Count is the heading of the number of rows; "" does not show it. A summary without metrics has one.
	Count    string          `json:"count,omitempty"`
	Order    *r.SummaryOrder `json:"order,omitempty"`
	Top      int             `json:"top,omitempty"`
	Chart    string          `json:"chart,omitempty"`
	Footnote string          `json:"footnote,omitempty"`
}

// Group is a dimension the rows are grouped by, a date's or an instant's period, and the heading that replaces the dataset's.
type Group struct {
	Field string `json:"field"`
	By    string `json:"by,omitempty"`
	Label string `json:"label,omitempty"`
}

// Added is a metric that is added up, its heading and how its digits are shown, as a layout's column says it.
type Added struct {
	ID     string          `json:"id"`
	Label  string          `json:"label,omitempty"`
	Format *layouts.Format `json:"format,omitempty"`
}

// Presented is the summary as the platform makes it and a file shows it.
func (s Grouped) Presented(title string) r.PresentedSummary {
	out := r.PresentedSummary{Title: title, Footnote: s.Footnote, Count: s.Count, Chart: s.Chart, Summary: r.Summary{Order: s.Order, Top: s.Top}}
	for _, g := range s.Rows {
		out.Summary.Rows, out.Labels = append(out.Summary.Rows, r.GroupBy{Field: g.Field, By: g.By}), append(out.Labels, g.Label)
	}
	if g := s.Across; g != nil {
		out.Summary.Across, out.Labels = &r.GroupBy{Field: g.Field, By: g.By}, append(out.Labels, g.Label)
	}
	for _, m := range s.Metrics {
		out.Summary.Metrics, out.Metrics = append(out.Summary.Metrics, m.ID), append(out.Metrics, r.PresentedMetric{Label: m.Label, Format: m.Format.Number()})
	}
	return out.Clone()
}

func (s Grouped) validate(title string) error {
	for _, m := range s.Metrics {
		if m.Format != nil && m.Format.Datetime != "" {
			return r.ErrInvalid // the form of an instant, which no sum is
		}
	}
	return s.Presented(title).Validate()
}

// refusedSummary gives a refusal of a summary the place it has in the report.
func refusedSummary(e, sentinel error, at string) error {
	refusal, ok := r.SummaryRefusalOf(e)
	if !ok {
		return Refuse(sentinel, ReasonShape, at)
	}
	if refusal.Entry != "" {
		at += "." + refusal.Entry
	}
	return Refuse(sentinel, refusal.Reason, at)
}

// Chosen is a summary as the reader has it on the page, for the file they ask for.
type Chosen struct {
	Label   string  `json:"label"`
	Summary Grouped `json:"summary"`
}

// WithSummaries is the file of a run, whose columns and dimensions these are, with the reader's summaries in place of the report's.
func WithSummaries(p r.Presentation, chosen []Chosen, columns []r.Column, dimensions []string) (r.Presentation, error) {
	if len(chosen) > r.MaxSummaries || len(chosen) == 0 && len(p.Columns) == 0 {
		return p, Refuse(r.ErrInvalid, ReasonShape, "summaries")
	}
	p.Summaries = nil
	for i, v := range chosen {
		if e := v.Summary.validate(v.Label); e != nil {
			return p, refusedSummary(e, r.ErrInvalid, "summaries."+strconv.Itoa(i))
		}
		presented := v.Summary.Presented(v.Label)
		if e := presented.Summary.Fits(columns, dimensions); e != nil {
			return p, refusedSummary(e, r.ErrUnsupported, "summaries."+strconv.Itoa(i))
		}
		p.Summaries = append(p.Summaries, presented)
	}
	return p, nil
}
