package reporting

import (
	"encoding/binary"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Summaries (S30-A, docs/ADR_0036_SUMMARIES.md): the rows of one frozen result in groups, with the exact sums of the metrics their source says
// may be added and the number of rows. The platform computes nothing else.

// The bounds of summaries (ADR 0036 decision 6).
const (
	// MaxSummaries of one request, which are made in one pass over the rows.
	MaxSummaries       = 12
	MaxSummaryRows     = 3 // the fields of the groups, one inside the other
	MaxSummaryMetrics  = 8
	MaxSummaryTop      = 100
	MaxSummaryAcross   = 60      // the groups across
	MaxSummaryGroups   = 100_000 // the groups held for one request
	maxPeriodsRemember = 50_000
)

// SummaryBounds are what summaries may be written as: the lines of each, and the figures of all of them, which are a summary's lines by its
// groups across by its metrics.
type SummaryBounds struct{ Lines, Values int }

// An answer is what a page can show, a workbook has every group there is, and a printed file is one that somebody may still leaf through.
var (
	SummaryAnswer = SummaryBounds{Lines: 5000, Values: 200_000}
	SummarySheet  = SummaryBounds{Lines: MaxSummaryGroups, Values: 1_000_000}
	SummaryPages  = SummaryBounds{Lines: 2000, Values: 40_000}
)

// Summary is what a person asks of a result: the groups, one inside the other, those across, and the metrics to add. The number of rows is
// always given.
type Summary struct {
	Rows    []GroupBy     `json:"rows"`
	Across  *GroupBy      `json:"across,omitempty"`
	Metrics []string      `json:"metrics,omitempty"`
	Order   *SummaryOrder `json:"order,omitempty"`
	// Top keeps so many groups, the first of the order, and one line for the rest. It is for groups by one field.
	Top int `json:"top,omitempty"`
}

// GroupBy is a dimension of the result, and for a date or an instant the period it is grouped by; without one every value is a group.
type GroupBy struct {
	Field string `json:"field"`
	By    string `json:"by,omitempty"`
}

// SummaryOrder orders the groups of every level: by their keys (OrderByKey), by how many rows they are of (OrderByCount) or by the sum of the
// metric at the place Metric of the summary's (OrderByMetric). Without one it is by the keys, ascending.
type SummaryOrder struct {
	By        string `json:"by"`
	Metric    int    `json:"metric,omitempty"`
	Direction string `json:"direction"`
}

// The words of a summary.
const (
	OrderByKey    = "key"
	OrderByCount  = "count"
	OrderByMetric = "metric"

	PeriodDay     = "day"
	PeriodWeek    = "week"
	PeriodMonth   = "month"
	PeriodQuarter = "quarter"
	PeriodYear    = "year"

	// The kinds of a line: a group; the sum of the groups inside one of a level above, after them; the groups that Top leaves out; everything.
	LineGroup    = "group"
	LineSubtotal = "subtotal"
	LineRest     = "rest"
	LineTotal    = "total"
)

// Periods are the periods a date or an instant may be grouped by.
var Periods = []string{PeriodDay, PeriodWeek, PeriodMonth, PeriodQuarter, PeriodYear}

// SummaryResult is the answer to a Summary. Rows is how many rows it was made from, Across the keys of the groups across, in their order, and
// Lines the groups in print order: every group of the last level, and after the groups inside one of a level above its subtotal.
type SummaryResult struct {
	Rows   int           `json:"rows"`
	Across []Cell        `json:"across,omitempty"`
	Lines  []SummaryLine `json:"lines"`
	Total  SummaryLine   `json:"total"`
}

// SummaryLine is one line: its kind, its key (the group's value in each field; of a subtotal in the fields it is of; none of the rest and the
// total), its figures over every group across, and those of each group across.
type SummaryLine struct {
	Kind   string           `json:"kind"`
	Key    []Cell           `json:"key"`
	Groups int              `json:"groups,omitempty"` // of the rest: how many groups it is
	Count  int              `json:"count"`
	Sums   []Cell           `json:"sums"`
	Across []SummaryFigures `json:"across,omitempty"`
}

// SummaryFigures are how many rows, and the sum of each metric: no value where none of the rows has one.
type SummaryFigures struct {
	Count int    `json:"count"`
	Sums  []Cell `json:"sums"`
}

// The reasons a summary is refused.
const (
	SummaryShape         = "SHAPE"           // the request is not whole
	SummaryTwice         = "TWICE"           // the same groups or the same metric twice
	SummaryNotADimension = "NOT_A_DIMENSION" // the result has no such dimension
	SummaryNotADate      = "NOT_A_DATE"      // a period of something that is neither a date nor an instant
	SummaryNotSummed     = "NOT_SUMMED"      // the source does not say that the metric may be added, or the result does not have it
	SummaryManyGroups    = "TOO_MANY_GROUPS"
	SummaryManyAcross    = "TOO_MANY_ACROSS"
	SummaryManyLines     = "TOO_MANY_LINES"
)

// SummaryRefusal says why, and at which entry of the request (`0.rows.1`, the first its place among the summaries). Limit is the bound that
// was passed. It holds no value of the data.
type SummaryRefusal struct {
	Reason string `json:"reason"`
	Entry  string `json:"entry,omitempty"`
	Limit  int    `json:"limit,omitempty"`
	err    error
}

func (e *SummaryRefusal) Error() string { return e.Reason + " at " + e.Entry + ": " + e.err.Error() }
func (e *SummaryRefusal) Unwrap() error { return e.err }

func refuseSummary(err error, reason, entry string) error {
	return &SummaryRefusal{Reason: reason, Entry: entry, err: err}
}

// Validate holds a summary to its shape: what can be said without the result.
func (v Summary) Validate() error {
	if len(v.Rows) < 1 || len(v.Rows) > MaxSummaryRows {
		return refuseSummary(ErrInvalid, SummaryShape, "rows")
	}
	seen := map[GroupBy]bool{}
	for i, g := range v.groups() {
		at := v.place(i)
		if g.Field == "" || len(g.Field) > 128 || g.By != "" && !slices.Contains(Periods, g.By) {
			return refuseSummary(ErrInvalid, SummaryShape, at)
		}
		if seen[g] {
			return refuseSummary(ErrInvalid, SummaryTwice, at)
		}
		seen[g] = true
	}
	if len(v.Metrics) > MaxSummaryMetrics {
		return refuseSummary(ErrInvalid, SummaryShape, "metrics")
	}
	for i, m := range v.Metrics {
		at := "metrics." + strconv.Itoa(i)
		if m == "" || len(m) > 128 {
			return refuseSummary(ErrInvalid, SummaryShape, at)
		}
		if slices.Contains(v.Metrics[:i], m) {
			return refuseSummary(ErrInvalid, SummaryTwice, at)
		}
	}
	if o := v.Order; o != nil {
		known := o.By == OrderByMetric && o.Metric >= 0 && o.Metric < len(v.Metrics) || (o.By == OrderByKey || o.By == OrderByCount) && o.Metric == 0
		if !known || !slices.Contains(SortDirections, o.Direction) {
			return refuseSummary(ErrInvalid, SummaryShape, "order")
		}
	}
	if v.Top < 0 || v.Top > MaxSummaryTop || v.Top > 0 && len(v.Rows) != 1 {
		return refuseSummary(ErrInvalid, SummaryShape, "top")
	}
	return nil
}

// Fits says whether a result of these columns, of which dimensions are the dimensions, can be summed up so.
func (v Summary) Fits(columns []Column, dimensions []string) error {
	for i, g := range v.groups() {
		at := v.place(i)
		c, ok := columnOf(columns, g.Field)
		if !ok || !slices.Contains(dimensions, g.Field) {
			return refuseSummary(ErrUnsupported, SummaryNotADimension, at)
		}
		if g.By != "" && c.Type != "date" && !c.Instant() {
			return refuseSummary(ErrUnsupported, SummaryNotADate, at)
		}
	}
	for i, m := range v.Metrics {
		c, ok := columnOf(columns, m)
		if !ok || !c.Summed() || slices.Contains(dimensions, m) {
			return refuseSummary(ErrUnsupported, SummaryNotSummed, "metrics."+strconv.Itoa(i))
		}
	}
	return nil
}

// Clone shares nothing with its origin.
func (v Summary) Clone() Summary {
	v.Rows, v.Metrics = slices.Clone(v.Rows), slices.Clone(v.Metrics)
	if v.Across != nil {
		across := *v.Across
		v.Across = &across
	}
	if v.Order != nil {
		order := *v.Order
		v.Order = &order
	}
	return v
}

// groups are the fields of the groups and then the one across.
func (v Summary) groups() []GroupBy {
	if v.Across == nil {
		return v.Rows
	}
	return append(slices.Clone(v.Rows), *v.Across)
}

func columnOf(columns []Column, id string) (Column, bool) {
	i := slices.IndexFunc(columns, func(c Column) bool { return c.ID == id })
	if i < 0 {
		return Column{}, false
	}
	return columns[i], true
}

// Summarizer adds up the rows of one result in the groups of one or more summaries. The rows are given to Add in any order, some at a time;
// several Summarizers of one plan may each take some of them and be put together with Merge. It is not safe for two callers at once.
type Summarizer struct {
	plan  *summaryPlan
	held  int // the groups of all summaries
	parts []map[string]*summed
	buf   []byte
	// periods remembers the period of a date or an instant, by its place in the plan: a million rows have few days.
	periods []map[string]string
}

type summaryPlan struct {
	asked  []Summary
	groups [][]groupColumn // of each summary
	sums   [][]Column      // the columns of its metrics
	places [][]int         // and where they are
	totals map[string]Cell
	width  int
}

type groupColumn struct {
	at     int // in the row
	column Column
	by     string
	clock  *Clock
	memory int // its place in periods, -1 without a period
}

// summed is one group while it is added up.
type summed struct {
	key   []Cell
	count int
	sums  []exactSum
}

// NewSummarizer is the sum of nothing yet of a result with these columns, dimensions, metrics, timezone and totals: of v everything but its
// rows. Every summary must fit.
func NewSummarizer(q QuerySpec, v Result, asked []Summary) (*Summarizer, error) {
	if len(asked) < 1 || len(asked) > MaxSummaries {
		return nil, &SummaryRefusal{Reason: SummaryShape, err: ErrInvalid}
	}
	plan := &summaryPlan{totals: v.Totals, width: len(v.Columns)}
	memories := 0
	for n, one := range asked {
		e := one.Validate()
		if e == nil {
			e = one.Fits(v.Columns, q.Dimensions)
		}
		if e != nil {
			return nil, at(e, n)
		}
		plan.asked = append(plan.asked, one.Clone())
		var groups []groupColumn
		for _, g := range one.groups() {
			c := groupColumn{at: slices.IndexFunc(v.Columns, func(c Column) bool { return c.ID == g.Field }), by: g.By, memory: -1}
			c.column = v.Columns[c.at]
			if g.By != "" {
				c.memory, memories = memories, memories+1
			}
			if c.column.Instant() {
				if c.clock, e = NewClock(q.Timezone); e != nil {
					return nil, e
				}
			}
			groups = append(groups, c)
		}
		var sums []Column
		var places []int
		for _, m := range one.Metrics {
			i := slices.IndexFunc(v.Columns, func(c Column) bool { return c.ID == m })
			sums, places = append(sums, v.Columns[i]), append(places, i)
		}
		plan.groups, plan.sums, plan.places = append(plan.groups, groups), append(plan.sums, sums), append(plan.places, places)
	}
	return plan.empty(memories), nil
}

func (p *summaryPlan) empty(memories int) *Summarizer {
	s := &Summarizer{plan: p, parts: make([]map[string]*summed, len(p.asked)), periods: make([]map[string]string, memories)}
	for i := range s.parts {
		s.parts[i] = map[string]*summed{}
	}
	for i := range s.periods {
		s.periods[i] = map[string]string{}
	}
	return s
}

// Another is a sum of nothing yet of the same plan, for another part of the rows.
func (s *Summarizer) Another() *Summarizer { return s.plan.empty(len(s.periods)) }

// at says which summary of the request a refusal is of.
func at(e error, n int) error {
	if refusal, ok := e.(*SummaryRefusal); ok {
		said := *refusal
		said.Entry = strings.TrimSuffix(strconv.Itoa(n)+"."+said.Entry, ".")
		return &said
	}
	return e
}

func tooMany(reason string, n, limit int) error {
	return at(&SummaryRefusal{Reason: reason, Limit: limit, err: ErrBudget}, n)
}

// Add adds some rows.
func (s *Summarizer) Add(rows [][]Cell) error {
	p := s.plan
	for _, row := range rows {
		if len(row) != p.width {
			return ErrIntegrity
		}
		for n, groups := range p.groups {
			s.buf = s.buf[:0]
			for _, g := range groups {
				key, e := s.key(g, row[g.at])
				if e != nil {
					return e
				}
				s.buf = appendKey(s.buf, key)
			}
			one := s.parts[n][string(s.buf)]
			if one == nil {
				if s.held++; s.held > MaxSummaryGroups {
					return tooMany(SummaryManyGroups, n, MaxSummaryGroups)
				}
				one = &summed{key: make([]Cell, len(groups)), sums: make([]exactSum, len(p.sums[n]))}
				for i, g := range groups {
					one.key[i], _ = s.key(g, row[g.at])
				}
				s.parts[n][string(s.buf)] = one
			}
			one.count++
			for i, place := range p.places[n] {
				v, has, e := row[place].In(p.sums[n][i])
				if e != nil {
					return e
				}
				if !has {
					continue
				}
				if e = one.sums[i].add(v, p.sums[n][i].Scale); e != nil {
					return e
				}
			}
		}
	}
	return nil
}

// Merge adds what another Summarizer of the same plan has.
func (s *Summarizer) Merge(other *Summarizer) error {
	if other.plan != s.plan {
		return ErrIntegrity
	}
	for n, part := range other.parts {
		for key, theirs := range part {
			ours := s.parts[n][key]
			if ours == nil {
				if s.held++; s.held > MaxSummaryGroups {
					return tooMany(SummaryManyGroups, n, MaxSummaryGroups)
				}
				s.parts[n][key] = theirs
				continue
			}
			ours.merge(theirs)
		}
	}
	return nil
}

func (g *summed) merge(other *summed) {
	g.count += other.count
	for i := range g.sums {
		g.sums[i].merge(&other.sums[i])
	}
}

func appendKey(b []byte, c Cell) []byte {
	v, has := c.Value()
	if !has {
		return append(b, 0)
	}
	b = binary.AppendUvarint(b, uint64(len(v))+1)
	return append(b, v...)
}

// key is the group a value falls in: the value itself, its period, or no value.
func (s *Summarizer) key(g groupColumn, c Cell) (Cell, error) {
	v, has, e := c.In(g.column)
	if e != nil || !has || g.by == "" {
		return c, e
	}
	memory := s.periods[g.memory]
	if known, ok := memory[v]; ok {
		return Text(known), nil
	}
	var day time.Time
	if g.clock != nil {
		if day, e = g.clock.Local(v); e != nil {
			return Cell{}, e
		}
	} else if day, e = time.Parse("2006-01-02", v); e != nil {
		return Cell{}, fmt.Errorf("a value of a date column is not a date: %w", ErrIntegrity)
	}
	period := periodOf(day, g.by)
	if len(memory) < maxPeriodsRemember {
		memory[v] = period
	}
	return Text(period), nil
}

// periodOf writes the period a day falls in. The texts of one kind of period sort as the periods do.
func periodOf(day time.Time, by string) string {
	switch by {
	case PeriodWeek:
		year, week := day.ISOWeek()
		return fmt.Sprintf("%04d-W%02d", year, week)
	case PeriodMonth:
		return day.Format("2006-01")
	case PeriodQuarter:
		return fmt.Sprintf("%04d-Q%d", day.Year(), (int(day.Month())+2)/3)
	case PeriodYear:
		return day.Format("2006")
	}
	return day.Format("2006-01-02")
}

// Results are the summaries, each within the bounds. The sums over all groups are held to the totals the source gave for the read (ADR 0036
// decision 3).
func (s *Summarizer) Results(within SummaryBounds) ([]SummaryResult, error) {
	out := make([]SummaryResult, len(s.plan.asked))
	for n := range s.plan.asked {
		v, figures, e := s.result(n, within)
		if e != nil {
			return nil, e
		}
		out[n] = v
		within.Values -= figures
	}
	return out, nil
}

// branch is a group of one level while the lines are put in order: its key in that level's field, its figures over everything across, those of
// each group across (nil where it has no rows: few of many groups have rows in every one), and the groups inside it.
type branch struct {
	key    Cell
	all    summed
	across []*summed
	inside []*branch
	index  map[Cell]*branch
}

// result is the n-th summary and how many figures it has.
func (s *Summarizer) result(n int, within SummaryBounds) (SummaryResult, int, error) {
	asked, sums, groups := s.plan.asked[n], s.plan.sums[n], s.plan.groups[n]
	depth := len(asked.Rows)
	var across []Cell
	where := map[Cell]int{}
	if asked.Across != nil {
		for _, g := range s.parts[n] {
			if _, ok := where[g.key[depth]]; !ok {
				if where[g.key[depth]] = 0; len(where) > MaxSummaryAcross {
					return SummaryResult{}, 0, tooMany(SummaryManyAcross, n, MaxSummaryAcross)
				}
				across = append(across, g.key[depth])
			}
		}
		slices.SortFunc(across, groups[depth].compare)
		for i, key := range across {
			where[key] = i
		}
	}
	root := newBranch(Cell{}, len(sums), len(across))
	for _, g := range s.parts[n] {
		at := root
		at.take(g, where, depth)
		for level := range depth {
			next := at.index[g.key[level]]
			if next == nil {
				next = newBranch(g.key[level], len(sums), len(across))
				at.index[next.key], at.inside = next, append(at.inside, next)
			}
			at = next
			at.take(g, where, depth)
		}
	}
	out := SummaryResult{Rows: root.all.count, Across: across, Lines: []SummaryLine{}}
	for i, c := range sums {
		if e := root.all.sums[i].holds(s.plan.totals[c.ID], c.Scale); e != nil {
			return SummaryResult{}, 0, e
		}
	}
	size, figures := root.lines(depth, asked.Top), (len(across)+1)*max(len(sums), 1)
	if limit := min(within.Lines, within.Values/figures); size > limit {
		return SummaryResult{}, 0, tooMany(SummaryManyLines, n, limit)
	}
	line := func(kind string, key []Cell, b *branch) SummaryLine {
		v := SummaryLine{Kind: kind, Key: slices.Clone(key), Count: b.all.count, Sums: b.all.cells(sums)}
		if v.Key == nil {
			v.Key = []Cell{}
		}
		for _, one := range b.across {
			if one == nil {
				one = &summed{sums: make([]exactSum, len(sums))}
			}
			v.Across = append(v.Across, SummaryFigures{Count: one.count, Sums: one.cells(sums)})
		}
		return v
	}
	var write func(b *branch, key []Cell)
	write = func(b *branch, key []Cell) {
		level := len(key)
		if level == depth {
			out.Lines = append(out.Lines, line(LineGroup, key, b))
			return
		}
		b.order(asked.Order, groups[level])
		for i, one := range b.inside {
			if asked.Top > 0 && i == asked.Top {
				rest := newBranch(Cell{}, len(sums), len(across))
				for _, left := range b.inside[i:] {
					rest.add(left)
				}
				last := line(LineRest, nil, rest)
				last.Groups = len(b.inside) - i
				out.Lines = append(out.Lines, last)
				break
			}
			write(one, append(key, one.key))
		}
		if level > 0 {
			out.Lines = append(out.Lines, line(LineSubtotal, key, b))
		}
	}
	write(root, make([]Cell, 0, depth))
	out.Total = line(LineTotal, nil, root)
	for i, c := range sums {
		out.Total.Sums[i] = s.plan.totals[c.ID] // the source's own words for it
	}
	return out, size * figures, nil
}

func newBranch(key Cell, sums, across int) *branch {
	return &branch{key: key, all: summed{sums: make([]exactSum, sums)}, across: make([]*summed, across), index: map[Cell]*branch{}}
}

// inAcross adds figures to those of the i-th group across.
func (b *branch) inAcross(i int, g *summed) {
	if b.across[i] == nil {
		b.across[i] = &summed{sums: make([]exactSum, len(g.sums))}
	}
	b.across[i].merge(g)
}

func (b *branch) take(g *summed, where map[Cell]int, depth int) {
	b.all.merge(g)
	if len(b.across) > 0 {
		b.inAcross(where[g.key[depth]], g)
	}
}

func (b *branch) add(other *branch) {
	b.all.merge(&other.all)
	for i, one := range other.across {
		if one != nil {
			b.inAcross(i, one)
		}
	}
}

// lines is how many lines the groups inside take, down to the depth-th level.
func (b *branch) lines(depth, top int) int {
	if depth == 1 {
		if top > 0 && len(b.inside) > top {
			return top + 1
		}
		return len(b.inside)
	}
	n := 0
	for _, one := range b.inside {
		n += one.lines(depth-1, 0) + 1
	}
	return n
}

// order puts the groups inside in order. Groups that the order does not tell apart are ordered by their keys, and those without a value, in the
// key or in the sum they are ordered by, come last in either direction.
func (b *branch) order(o *SummaryOrder, g groupColumn) {
	if o == nil {
		o = &SummaryOrder{By: OrderByKey, Direction: "asc"}
	}
	sign := 1
	if o.Direction == "desc" {
		sign = -1
	}
	slices.SortFunc(b.inside, func(x, y *branch) int {
		switch o.By {
		case OrderByKey:
			if sign < 0 && !x.key.IsNull() && !y.key.IsNull() {
				return g.compare(y.key, x.key)
			}
		case OrderByCount:
			if x.all.count != y.all.count {
				return sign * (x.all.count - y.all.count)
			}
		case OrderByMetric:
			a, c := &x.all.sums[o.Metric], &y.all.sums[o.Metric]
			if a.some != c.some {
				if a.some {
					return -1
				}
				return 1
			}
			if d := a.compare(c); d != 0 {
				return sign * d
			}
		}
		return g.compare(x.key, y.key)
	})
}

// compare orders the keys of a group's field: numbers as numbers, everything else as texts, and no value last.
func (g groupColumn) compare(a, b Cell) int {
	x, hasX := a.Value()
	y, hasY := b.Value()
	if !hasX || !hasY {
		switch {
		case hasX:
			return -1
		case hasY:
			return 1
		}
		return 0
	}
	if NumericColumnType(g.column.Type) {
		var p, q exactSum
		if p.add(x, g.column.Scale) == nil && q.add(y, g.column.Scale) == nil {
			if d := p.compare(&q); d != 0 {
				return d
			}
		}
	}
	return strings.Compare(x, y)
}

func (g *summed) cells(columns []Column) []Cell {
	out := make([]Cell, len(columns))
	for i, c := range columns {
		out[i] = g.sums[i].cell(c.Scale)
	}
	return out
}

// exactSum is a sum of exact decimals of one scale, as an integer of that many fraction digits: a machine's while it fits, and a big one from
// then on.
type exactSum struct {
	some  bool
	small int64
	large *big.Int
}

func (s *exactSum) add(v string, scale int) error {
	n, ok := smallDecimal(v, scale)
	if !ok {
		x, ok := scaledInteger(v, scale)
		if !ok {
			return fmt.Errorf("a value to add is not an exact number of its column's scale: %w", ErrIntegrity)
		}
		s.grow()
		s.large.Add(s.large, x)
		s.some = true
		return nil
	}
	s.addSmall(n)
	s.some = true
	return nil
}

func (s *exactSum) addSmall(n int64) {
	if s.large == nil {
		if sum := s.small + n; (sum > s.small) == (n > 0) || n == 0 {
			s.small = sum
			return
		}
		s.grow()
	}
	s.large.Add(s.large, big.NewInt(n))
}

func (s *exactSum) grow() {
	if s.large == nil {
		s.large, s.small = big.NewInt(s.small), 0
	}
}

func (s *exactSum) merge(other *exactSum) {
	if !other.some {
		return
	}
	if other.large != nil {
		s.grow()
		s.large.Add(s.large, other.large)
	} else {
		s.addSmall(other.small)
	}
	s.some = true
}

func (s *exactSum) compare(other *exactSum) int {
	if s.large == nil && other.large == nil {
		switch {
		case s.small < other.small:
			return -1
		case s.small > other.small:
			return 1
		}
		return 0
	}
	return s.integer().Cmp(other.integer())
}

func (s *exactSum) integer() *big.Int {
	if s.large != nil {
		return s.large
	}
	return big.NewInt(s.small)
}

// cell writes the sum with the column's fraction digits, as the source writes its values; no value when nothing was added.
func (s *exactSum) cell(scale int) Cell {
	if !s.some {
		return NoValue()
	}
	n := s.integer()
	digits := new(big.Int).Abs(n).String()
	if scale > 0 {
		if short := scale + 1 - len(digits); short > 0 {
			digits = strings.Repeat("0", short) + digits
		}
		digits = digits[:len(digits)-scale] + "." + digits[len(digits)-scale:]
	}
	if n.Sign() < 0 {
		digits = "-" + digits
	}
	return Text(digits)
}

// holds compares the sum over everything with the total the source gave for the read. Of a read in which no row has a value the source may say
// that there is no total, or zero.
func (s *exactSum) holds(total Cell, scale int) error {
	var said exactSum
	if v, has := total.Value(); has {
		if e := said.add(v, scale); e != nil {
			return e
		}
	}
	if s.some && !said.some || s.compare(&said) != 0 {
		return fmt.Errorf("the groups of a summary do not add up to the source's total: %w", ErrIntegrity)
	}
	return nil
}

// smallDecimal reads an exact decimal of the scale as an integer of that many fraction digits, when it has at most eighteen of them in all.
func smallDecimal(v string, scale int) (int64, bool) {
	digits, negative := v, false
	if strings.HasPrefix(digits, "-") {
		digits, negative = digits[1:], true
	}
	point := len(digits)
	if scale > 0 {
		point = len(digits) - scale - 1
		if point < 1 || digits[point] != '.' {
			return 0, false
		}
	}
	if point < 1 || point+scale > 18 {
		return 0, false
	}
	n := int64(0)
	for i := range len(digits) {
		if i == point {
			continue
		}
		c := digits[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int64(c-'0')
	}
	if negative {
		n = -n
	}
	return n, true
}

func scaledInteger(v string, scale int) (*big.Int, bool) {
	whole, fraction, _ := strings.Cut(v, ".")
	if !exactDecimal.MatchString(v) || len(fraction) != scale {
		return nil, false
	}
	return new(big.Int).SetString(whole+fraction, 10)
}
