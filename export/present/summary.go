package present

import (
	"fmt"
	"strconv"
	"strings"

	r "idp.local/reporting/reporting"
)

// The words of a summary in a file. They are data to the writers, as the labels of a table are.
const (
	NoValueLabel = "（空）"
	restBefore   = "其余 "
	restAfter    = " 项"
)

// Grouping is a summary as the files show it (S30-C, ADR 0036 decision 8): the columns of its groups, then the figures of each group across and
// at the end those over all of them; a row for every line, a subtotal in bold; and the total row, whose figures are the source's.
type Grouping struct {
	Title, Footnote string
	// Caption says what the rows are grouped by, and what the figures are where the headings do not.
	Caption string
	Columns []Column
	// Keys is how many of Columns are the groups', and Width how many figures there are of each group across and of all of them.
	Keys, Width int
	Rows        []Row
	Totals      []Cell
}

// SummariesOf makes the summaries of a presentation from the rows that are added to it.
type SummariesOf struct {
	s   r.Snapshot
	p   r.Presentation
	sum *r.Summarizer
}

// NewSummaries is the summaries of a snapshot whose rows are still to come; nil for a presentation without any.
func NewSummaries(s r.Snapshot, p r.Presentation) (*SummariesOf, error) {
	if len(p.Summaries) == 0 {
		return nil, nil
	}
	if e := p.Validate(); e != nil {
		return nil, e
	}
	if e := p.Fits(s.Result.Columns, s.Query.Dimensions); e != nil {
		return nil, fmt.Errorf("the frozen presentation does not fit the frozen snapshot: %w", r.ErrIntegrity)
	}
	sum, e := r.NewSummarizer(s.Query, s.Result, p.Asked())
	return &SummariesOf{s: s, p: p, sum: sum}, e
}

// Add adds some rows; without summaries it does nothing.
func (v *SummariesOf) Add(rows [][]r.Cell) error {
	if v == nil {
		return nil
	}
	return v.sum.Add(rows)
}

// Groupings are the summaries as they are shown, within the bounds of what they are written to.
func (v *SummariesOf) Groupings(within r.SummaryBounds) ([]Grouping, error) {
	if v == nil {
		return nil, nil
	}
	results, e := v.sum.Results(within)
	if e != nil {
		return nil, e
	}
	out := make([]Grouping, len(results))
	for i, result := range results {
		if out[i], e = groupingOf(v.s, v.p.Summaries[i], result); e != nil {
			return nil, e
		}
	}
	return out, nil
}

func groupingOf(s r.Snapshot, p r.PresentedSummary, v r.SummaryResult) (Grouping, error) {
	columns := map[string]r.Column{}
	for _, c := range s.Result.Columns {
		columns[c.ID] = c
	}
	clock, e := r.ClockFor(s.Query.Timezone, s.Result.Columns)
	if e != nil {
		return Grouping{}, e
	}
	out := Grouping{Title: p.Title, Footnote: p.Footnote, Keys: len(p.Summary.Rows)}
	// key is the column a group's key is shown in: the field's own, or the text of its period.
	key := func(g r.GroupBy, label string) Column {
		c := Column{Index: -1, Source: columns[g.Field], Label: label, Align: r.AlignLeft, Format: r.PlainNumberFormat}
		if label == "" {
			c.Label = c.Source.Label
		}
		switch {
		case c.Source.Instant() && g.By == "":
			c.Clock, c.Form = clock, r.InstantSecond
		case c.Source.Instant():
			c.Label, c.Source.Type = clock.Label(c.Label), "string"
		case g.By != "":
			c.Source.Type = "string"
		case c.Numeric():
			c.Align = r.AlignRight
		}
		return c
	}
	var grouped []string
	for i, g := range p.Summary.Rows {
		c := key(g, p.Labels[i])
		out.Columns, grouped = append(out.Columns, c), append(grouped, c.Header()+periodWords[g.By])
	}
	// The figures: the metrics and then the number of rows.
	var figures []Column
	for i, id := range p.Summary.Metrics {
		c := Column{Index: -1, Source: columns[id], Label: p.Metrics[i].Label, Align: r.AlignRight, Format: r.DefaultNumberFormat, Metric: true, Summed: true}
		if c.Label == "" {
			c.Label = c.Source.Label + unitOf(c.Source)
		}
		if p.Metrics[i].Format != nil {
			c.Format = *p.Metrics[i].Format
		}
		figures = append(figures, c)
	}
	if p.Count != "" {
		figures = append(figures, Column{Index: -1, Source: r.Column{ID: "count", Label: p.Count, Type: "integer"}, Label: p.Count, Align: r.AlignRight, Format: r.DefaultNumberFormat, Metric: true})
	}
	out.Width = len(figures)
	out.Caption = "按 " + strings.Join(grouped, "、") + " 汇总"
	if across := p.Summary.Across; across != nil {
		c := key(*across, p.Labels[len(p.Labels)-1])
		out.Caption += "，横向按 " + c.Header() + periodWords[across.By]
		for _, group := range append(append([]r.Cell{}, v.Across...), r.Text(TotalLabel)) {
			cell := Cell{Text: TotalLabel}
			if len(out.Columns) < out.Keys+len(v.Across)*out.Width {
				if cell, e = c.key(group); e != nil {
					return Grouping{}, e
				}
			}
			for _, f := range figures {
				if len(figures) > 1 {
					f.Label = cell.Text + " " + f.Label
				} else {
					f.Label = cell.Text
				}
				out.Columns = append(out.Columns, f)
			}
		}
		if len(figures) == 1 {
			out.Caption += "；数字是 " + figures[0].Label
		}
	} else {
		out.Columns = append(out.Columns, figures...)
	}
	out.Caption += "。共 " + GroupDigits(strconv.Itoa(v.Rows)) + " 行。"
	write := func(count int, sums []r.Cell) ([]Cell, error) {
		cells := make([]Cell, 0, out.Width)
		for i, sum := range sums {
			var cell Cell
			if text, has := sum.Value(); has {
				if cell, e = figures[i].cell(text); e != nil {
					return nil, e
				}
			}
			cells = append(cells, cell)
		}
		if p.Count != "" {
			cell, e := figures[len(figures)-1].cell(strconv.Itoa(count))
			if e != nil {
				return nil, e
			}
			cells = append(cells, cell)
		}
		return cells, nil
	}
	line := func(l r.SummaryLine) ([]Cell, error) {
		cells := make([]Cell, out.Keys, len(out.Columns))
		for i, k := range l.Key {
			if cells[i], e = out.Columns[i].key(k); e != nil {
				return nil, e
			}
		}
		switch l.Kind {
		case r.LineSubtotal:
			cells[len(l.Key)] = Cell{Text: SubtotalLabel}
		case r.LineRest:
			cells[0] = Cell{Text: restBefore + strconv.Itoa(l.Groups) + restAfter}
		case r.LineTotal:
			cells[0] = Cell{Text: TotalLabel}
		}
		for _, a := range l.Across {
			some, e := write(a.Count, a.Sums)
			if e != nil {
				return nil, e
			}
			cells = append(cells, some...)
		}
		all, e := write(l.Count, l.Sums)
		return append(cells, all...), e
	}
	for _, l := range v.Lines {
		cells, e := line(l)
		if e != nil {
			return Grouping{}, e
		}
		out.Rows = append(out.Rows, Row{Index: -1, Subtotal: l.Kind == r.LineSubtotal, Cells: cells})
	}
	out.Totals, e = line(v.Total)
	return out, e
}

// key is the printed cell of a group's key: a value of the column, or the words for none.
func (c Column) key(v r.Cell) (Cell, error) {
	text, has := v.Value()
	if !has {
		return Cell{Text: NoValueLabel}, nil
	}
	return c.cell(text)
}

var periodWords = map[string]string{r.PeriodDay: "（按日）", r.PeriodWeek: "（按周）", r.PeriodMonth: "（按月）", r.PeriodQuarter: "（按季度）", r.PeriodYear: "（按年）"}

func unitOf(c r.Column) string {
	switch {
	case c.Currency != "" && c.Unit != "":
		return "（" + c.Currency + " · " + c.Unit + "）"
	case c.Currency != "" || c.Unit != "":
		return "（" + c.Currency + c.Unit + "）"
	}
	return ""
}
