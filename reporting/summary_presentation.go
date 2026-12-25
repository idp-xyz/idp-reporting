package reporting

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// PresentedSummary is a summary as a file shows it (S30-C, ADR 0036 decision 8): what is asked of the rows, and how the answer is written. A
// report's run brings those of the report, or those the reader has made of them on the page.
type PresentedSummary struct {
	Title    string
	Footnote string `json:",omitempty"`
	Summary  Summary
	// Labels are the headings of the fields of the groups and then of the one across; "" keeps the dataset's.
	Labels []string
	// Metrics are the headings and formats of the summary's metrics, in their order.
	Metrics []PresentedMetric `json:",omitempty"`
	// Count is the heading of the number of rows; "" leaves it out.
	Count string `json:",omitempty"`
	// Chart is the chart above the table, of the first metric, or of the number of rows when there is none; "" is no chart.
	Chart string `json:",omitempty"`
}

// PresentedMetric is one metric of a PresentedSummary: "" keeps the dataset's label, and nil the default format.
type PresentedMetric struct {
	Label  string        `json:",omitempty"`
	Format *NumberFormat `json:",omitempty"`
}

// The charts of a summary: bars, a line, or the parts of a whole.
const (
	ChartBar  = "bar"
	ChartLine = "line"
	ChartPie  = "pie"
)

// Validate holds it to its shape. The refusal is a SummaryRefusal whose entry is a place in the summary.
func (v PresentedSummary) Validate() error {
	if e := v.Summary.Validate(); e != nil {
		return e
	}
	bad := func(entry string) error { return refuseSummary(ErrInvalid, SummaryShape, entry) }
	if !Literal(v.Title, MaxTitleRunes) || strings.TrimSpace(v.Title) == "" {
		return bad("title")
	}
	if !Literal(v.Footnote, MaxFootnoteRunes) {
		return bad("footnote")
	}
	if len(v.Labels) != len(v.Summary.groups()) || len(v.Metrics) != len(v.Summary.Metrics) {
		return bad("rows")
	}
	for i, label := range v.Labels {
		if !Literal(label, MaxColumnLabelRunes) {
			return bad(v.Summary.place(i))
		}
	}
	for i, m := range v.Metrics {
		if !Literal(m.Label, MaxColumnLabelRunes) || m.Format != nil && !m.Format.Valid() {
			return bad("metrics." + strconv.Itoa(i))
		}
	}
	// Something has to be told of the groups.
	if !Literal(v.Count, MaxColumnLabelRunes) || v.Count == "" && len(v.Metrics) == 0 {
		return bad("count")
	}
	switch v.Chart {
	case "":
	case ChartBar, ChartLine, ChartPie:
		if len(v.Summary.Rows) != 1 || v.Chart == ChartPie && v.Summary.Across != nil {
			return bad("chart")
		}
	default:
		return bad("chart")
	}
	return nil
}

// Clone shares nothing with its origin.
func (v PresentedSummary) Clone() PresentedSummary {
	v.Summary, v.Labels, v.Metrics = v.Summary.Clone(), slices.Clone(v.Labels), slices.Clone(v.Metrics)
	for i, m := range v.Metrics {
		if m.Format != nil {
			format := *m.Format
			v.Metrics[i].Format = &format
		}
	}
	return v
}

// place names the i-th of groups().
func (v Summary) place(i int) string {
	if i < len(v.Rows) {
		return "rows." + strconv.Itoa(i)
	}
	return "across"
}

// summaries holds the summaries of a presentation to their shape, and of columns, when there are any, to the result.
func (p Presentation) summaries(columns []Column, dimensions []string) error {
	if len(p.Summaries) > MaxSummaries {
		return fmt.Errorf("more than %d summaries: %w", MaxSummaries, ErrInvalid)
	}
	for i, v := range p.Summaries {
		var e error
		if columns == nil {
			e = v.Validate()
		} else {
			e = v.Summary.Fits(columns, dimensions)
		}
		if e != nil {
			return at(e, i)
		}
	}
	return nil
}

// Asked is the summaries of the presentation as a Summarizer takes them.
func (p Presentation) Asked() []Summary {
	out := make([]Summary, len(p.Summaries))
	for i, v := range p.Summaries {
		out[i] = v.Summary
	}
	return out
}

// SummaryFile is a LargeWriter whose file of a large result is of its summaries alone (the PDF): one without summaries has none.
type SummaryFile interface {
	LargeWriter
	SummariesOnly()
}

// SummaryRefusalOf is the refusal in an error's chain.
func SummaryRefusalOf(e error) (SummaryRefusal, bool) {
	var refusal *SummaryRefusal
	if errors.As(e, &refusal) {
		return *refusal, true
	}
	return SummaryRefusal{}, false
}
