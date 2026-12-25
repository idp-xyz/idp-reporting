package reporting_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"math/rand/v2"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	r "idp.local/reporting/reporting"
)

// Summaries (S30-A, ADR 0036). What a sum has to be is worked out by hand in the small cases, and by rational numbers in the large ones.

// entries is a small result: a customer (which may be absent), an instant, a day, an amount that may be added and may be absent, a count that
// may be added, and a price that may not.
func entries(rows ...[]r.Cell) (r.QuerySpec, r.Result) {
	q := r.QuerySpec{Timezone: "Asia/Shanghai", Dimensions: []string{"customer", "at", "day", "line"}, Metrics: []r.Ref{{ID: "amount", Version: "1"}, {ID: "pieces", Version: "1"}, {ID: "price", Version: "1"}}}
	v := r.Result{Columns: []r.Column{
		{ID: "customer", Type: "string", Nullable: true}, {ID: "at", Type: "datetime"}, {ID: "day", Type: "date", Nullable: true}, {ID: "line", Type: "integer"},
		{ID: "amount", Type: "decimal", Scale: 2, Nullable: true, Aggregation: r.AggregateSum}, {ID: "pieces", Type: "integer", Aggregation: r.AggregateSum},
		{ID: "price", Type: "decimal", Scale: 2, Aggregation: r.AggregateNone},
	}, Rows: rows}
	return q, v
}

func entry(customer, at, day, line, amount, pieces string) []r.Cell {
	cell := func(v string) r.Cell {
		if v == "-" {
			return r.NoValue()
		}
		return r.Text(v)
	}
	return []r.Cell{cell(customer), cell(at), cell(day), cell(line), cell(amount), cell(pieces), r.Text("9.99")}
}

func fourEntries() (r.QuerySpec, r.Result) {
	q, v := entries(
		entry("乙", "2026-01-31T16:00:00Z", "2026-02-01", "10", "0.10", "1"), // the first of February in Shanghai
		entry("甲", "2026-01-31T15:59:59Z", "2026-01-31", "9", "-", "2"),
		entry("-", "2026-12-31T15:59:59Z", "-", "10", "0.20", "3"),
		entry("乙", "2025-12-31T16:00:00Z", "2026-01-01", "-9", "-0.35", "4"),
	)
	v.Totals = map[string]r.Cell{"amount": r.Text("-0.05"), "pieces": r.Text("10"), "price": r.Text("9.99")}
	return q, v
}

func summarize(q r.QuerySpec, v r.Result, asked ...r.Summary) ([]r.SummaryResult, error) {
	s, e := r.NewSummarizer(q, v, asked)
	if e != nil {
		return nil, e
	}
	if e = s.Add(v.Rows); e != nil {
		return nil, e
	}
	return s.Results(r.SummaryAnswer)
}

// said writes a result for a person: a line each, its kind, key, count, sums, and after a bar those of each group across.
func said(v r.SummaryResult) string {
	var b strings.Builder
	if v.Across != nil {
		fmt.Fprintf(&b, "across %v\n", v.Across)
	}
	for _, l := range append(slices.Clone(v.Lines), v.Total) {
		fmt.Fprintf(&b, "%s %v %d %v", l.Kind, l.Key, l.Count, l.Sums)
		if l.Groups > 0 {
			fmt.Fprintf(&b, " of %d", l.Groups)
		}
		for _, a := range l.Across {
			fmt.Fprintf(&b, " | %d %v", a.Count, a.Sums)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func by(field, period string) r.GroupBy { return r.GroupBy{Field: field, By: period} }

func TestTheGroupsOfAResult(t *testing.T) {
	month := by("at", r.PeriodMonth)
	q, v := fourEntries()
	for _, c := range []struct {
		name  string
		asked r.Summary
		want  string
	}{
		{"by a field, the absent value a group of its own and last; no value among them is no sum", r.Summary{Rows: []r.GroupBy{by("customer", "")}, Metrics: []string{"amount", "pieces"}}, `
group ["乙"] 2 ["-0.25" "5"]
group ["甲"] 1 [null "2"]
group [null] 1 ["0.20" "3"]
total [] 4 ["-0.05" "10"]
`},
		{"no metric: the rows alone", r.Summary{Rows: []r.GroupBy{by("customer", "")}}, `
group ["乙"] 2 []
group ["甲"] 1 []
group [null] 1 []
total [] 4 []
`},
		{"numbers in the order of numbers", r.Summary{Rows: []r.GroupBy{by("line", "")}, Metrics: []string{"pieces"}}, `
group ["-9"] 1 ["4"]
group ["9"] 1 ["2"]
group ["10"] 2 ["4"]
total [] 4 ["10"]
`},
		{"descending, the absent value still last", r.Summary{Rows: []r.GroupBy{by("customer", "")}, Metrics: []string{"pieces"}, Order: &r.SummaryOrder{By: r.OrderByKey, Direction: "desc"}}, `
group ["甲"] 1 ["2"]
group ["乙"] 2 ["5"]
group [null] 1 ["3"]
total [] 4 ["10"]
`},
		{"by the sum, smallest first, without a sum last", r.Summary{Rows: []r.GroupBy{by("customer", "")}, Metrics: []string{"pieces", "amount"}, Order: &r.SummaryOrder{By: r.OrderByMetric, Metric: 1, Direction: "asc"}}, `
group ["乙"] 2 ["5" "-0.25"]
group [null] 1 ["3" "0.20"]
group ["甲"] 1 ["2" null]
total [] 4 ["10" "-0.05"]
`},
		{"by the sum, largest first, without a sum last", r.Summary{Rows: []r.GroupBy{by("customer", "")}, Metrics: []string{"amount"}, Order: &r.SummaryOrder{By: r.OrderByMetric, Direction: "desc"}}, `
group [null] 1 ["0.20"]
group ["乙"] 2 ["-0.25"]
group ["甲"] 1 [null]
total [] 4 ["-0.05"]
`},
		{"the first, and the rest in one line", r.Summary{Rows: []r.GroupBy{by("customer", "")}, Metrics: []string{"amount", "pieces"}, Top: 1, Order: &r.SummaryOrder{By: r.OrderByCount, Direction: "desc"}}, `
group ["乙"] 2 ["-0.25" "5"]
rest [] 2 ["0.20" "5"] of 2
total [] 4 ["-0.05" "10"]
`},
		{"as many as there are leave no rest", r.Summary{Rows: []r.GroupBy{by("customer", "")}, Top: 3}, `
group ["乙"] 2 []
group ["甲"] 1 []
group [null] 1 []
total [] 4 []
`},
		{"an instant in the month it falls in where the dataset is", r.Summary{Rows: []r.GroupBy{month}, Metrics: []string{"pieces"}}, `
group ["2026-01"] 2 ["6"]
group ["2026-02"] 1 ["1"]
group ["2026-12"] 1 ["3"]
total [] 4 ["10"]
`},
		{"one inside the other, each with its subtotal after it", r.Summary{Rows: []r.GroupBy{by("customer", ""), month}, Metrics: []string{"pieces"}, Order: &r.SummaryOrder{By: r.OrderByMetric, Direction: "desc"}}, `
group ["乙" "2026-01"] 1 ["4"]
group ["乙" "2026-02"] 1 ["1"]
subtotal ["乙"] 2 ["5"]
group [null "2026-12"] 1 ["3"]
subtotal [null] 1 ["3"]
group ["甲" "2026-01"] 1 ["2"]
subtotal ["甲"] 1 ["2"]
total [] 4 ["10"]
`},
		{"across, with nothing where there is nothing", r.Summary{Rows: []r.GroupBy{by("customer", "")}, Across: &month, Metrics: []string{"amount"}, Top: 1}, `
across ["2026-01" "2026-02" "2026-12"]
group ["乙"] 2 ["-0.25"] | 1 ["-0.35"] | 1 ["0.10"] | 0 [null]
rest [] 2 ["0.20"] of 2 | 1 [null] | 0 [null] | 1 ["0.20"]
total [] 4 ["-0.05"] | 2 ["-0.35"] | 1 ["0.10"] | 1 ["0.20"]
`},
	} {
		got, e := summarize(q, v, c.asked)
		if e != nil {
			t.Errorf("%s: %v", c.name, e)
			continue
		}
		if s := said(got[0]); s != strings.TrimPrefix(c.want, "\n") || got[0].Rows != 4 {
			t.Errorf("%s: of %d rows\n%s", c.name, got[0].Rows, s)
		}
	}
}

// A group is of one value: neither an empty text and none, nor two fields whose texts run together the same way, are one.
func TestValuesThatLookAlikeAreGroupsOfTheirOwn(t *testing.T) {
	q, v := entries(
		entry("", "2026-01-01T00:00:00Z", "-", "1", "-", "1"), entry("-", "2026-01-01T00:00:00Z", "-", "1", "-", "2"),
		entry("a1", "2026-01-01T00:00:00Z", "-", "1", "-", "4"), entry("a", "2026-01-01T00:00:00Z", "-", "11", "-", "8"),
	)
	v.Totals = map[string]r.Cell{"pieces": r.Text("15")}
	got, e := summarize(q, v, r.Summary{Rows: []r.GroupBy{by("customer", "")}, Metrics: []string{"pieces"}, Order: &r.SummaryOrder{By: r.OrderByCount, Direction: "desc"}}, r.Summary{Rows: []r.GroupBy{by("customer", ""), by("line", "")}, Metrics: []string{"pieces"}})
	if e != nil {
		t.Fatal(e)
	}
	if s := said(got[0]); s != `group [""] 1 ["1"]
group ["a"] 1 ["8"]
group ["a1"] 1 ["4"]
group [null] 1 ["2"]
total [] 4 ["15"]
` {
		t.Error(s)
	}
	if s := said(got[1]); !strings.Contains(s, `group ["a" "11"] 1 ["8"]`) || !strings.Contains(s, `group ["a1" "1"] 1 ["4"]`) {
		t.Error(s)
	}
}

func TestThePeriodsOfADay(t *testing.T) {
	for day, want := range map[string][]string{
		"2026-12-31": {"2026-12-31", "2026-W53", "2026-12", "2026-Q4", "2026"},
		"2027-01-03": {"2027-01-03", "2026-W53", "2027-01", "2027-Q1", "2027"}, // a Sunday: its week began in the year before
		"2024-12-30": {"2024-12-30", "2025-W01", "2024-12", "2024-Q4", "2024"},
		"2026-03-31": {"2026-03-31", "2026-W14", "2026-03", "2026-Q1", "2026"},
		"2026-04-01": {"2026-04-01", "2026-W14", "2026-04", "2026-Q2", "2026"},
	} {
		q, v := entries(entry("甲", "2026-01-01T00:00:00Z", day, "1", "1.00", "1"))
		for i, period := range r.Periods {
			got, e := summarize(q, v, r.Summary{Rows: []r.GroupBy{by("day", period)}})
			if e != nil || got[0].Lines[0].Key[0] != r.Text(want[i]) {
				t.Errorf("%s by %s: %v %v", day, period, got, e)
			}
		}
	}
}

func TestASummaryThatCannotBeIsRefusedWithItsPlace(t *testing.T) {
	q, v := fourEntries()
	customer := []r.GroupBy{by("customer", "")}
	good := r.Summary{Rows: customer}
	for _, c := range []struct {
		asked  r.Summary
		err    error
		reason string
		entry  string
	}{
		{r.Summary{}, r.ErrInvalid, r.SummaryShape, "1.rows"},
		{r.Summary{Rows: []r.GroupBy{by("customer", ""), by("day", ""), by("at", ""), by("line", "")}}, r.ErrInvalid, r.SummaryShape, "1.rows"},
		{r.Summary{Rows: []r.GroupBy{by("day", "decade")}}, r.ErrInvalid, r.SummaryShape, "1.rows.0"},
		{r.Summary{Rows: []r.GroupBy{by("", "")}}, r.ErrInvalid, r.SummaryShape, "1.rows.0"},
		{r.Summary{Rows: customer, Across: &r.GroupBy{Field: "customer"}}, r.ErrInvalid, r.SummaryTwice, "1.across"},
		{r.Summary{Rows: customer, Metrics: []string{"pieces", "pieces"}}, r.ErrInvalid, r.SummaryTwice, "1.metrics.1"},
		{r.Summary{Rows: customer, Order: &r.SummaryOrder{By: r.OrderByMetric, Direction: "asc"}}, r.ErrInvalid, r.SummaryShape, "1.order"},
		{r.Summary{Rows: customer, Order: &r.SummaryOrder{By: r.OrderByKey, Direction: "up"}}, r.ErrInvalid, r.SummaryShape, "1.order"},
		{r.Summary{Rows: customer, Top: 101}, r.ErrInvalid, r.SummaryShape, "1.top"},
		{r.Summary{Rows: customer, Top: -1}, r.ErrInvalid, r.SummaryShape, "1.top"},
		{r.Summary{Rows: []r.GroupBy{by("customer", ""), by("day", "")}, Top: 3}, r.ErrInvalid, r.SummaryShape, "1.top"},
		{r.Summary{Rows: []r.GroupBy{by("nobody", "")}}, r.ErrUnsupported, r.SummaryNotADimension, "1.rows.0"},
		{r.Summary{Rows: []r.GroupBy{by("amount", "")}}, r.ErrUnsupported, r.SummaryNotADimension, "1.rows.0"},
		{r.Summary{Rows: customer, Across: &r.GroupBy{Field: "line", By: r.PeriodDay}}, r.ErrUnsupported, r.SummaryNotADate, "1.across"},
		{r.Summary{Rows: customer, Metrics: []string{"amount", "price"}}, r.ErrUnsupported, r.SummaryNotSummed, "1.metrics.1"},
		{r.Summary{Rows: customer, Metrics: []string{"line"}}, r.ErrUnsupported, r.SummaryNotSummed, "1.metrics.0"},
	} {
		_, e := summarize(q, v, good, c.asked)
		var refusal *r.SummaryRefusal
		if !errors.Is(e, c.err) || !errors.As(e, &refusal) || refusal.Reason != c.reason || refusal.Entry != c.entry {
			t.Errorf("%+v: %v", c.asked, e)
		}
	}
	for _, asked := range [][]r.Summary{nil, slices.Repeat([]r.Summary{good}, r.MaxSummaries+1)} {
		if _, e := summarize(q, v, asked...); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("%d summaries: %v", len(asked), e)
		}
	}
}

// The sums over all groups are the source's total, or nothing is told.
func TestASummaryAddsUpToTheSourcesTotal(t *testing.T) {
	asked := r.Summary{Rows: []r.GroupBy{by("customer", "")}, Metrics: []string{"amount"}}
	q, v := fourEntries()
	for _, total := range []r.Cell{r.Text("-0.04"), r.Text("0.05"), r.NoValue(), r.Text("0.00")} {
		v.Totals["amount"] = total
		if got, e := summarize(q, v, asked); !errors.Is(e, r.ErrIntegrity) {
			t.Errorf("a total of %v: %v %v", total, got, e)
		}
	}
	// A price has no sum to be held to, and is not asked for.
	v.Totals["amount"] = r.Text("-0.05")
	if _, e := summarize(q, v, asked); e != nil {
		t.Error(e)
	}
	// Of rows that have no value the source may say that there is no total, or zero: the total is told in its words.
	q, v = entries(entry("甲", "2026-01-01T00:00:00Z", "2026-01-01", "1", "-", "1"))
	for _, total := range []r.Cell{r.NoValue(), r.Text("0.00")} {
		v.Totals = map[string]r.Cell{"amount": total}
		got, e := summarize(q, v, asked)
		if e != nil || got[0].Total.Sums[0] != total || !got[0].Lines[0].Sums[0].IsNull() {
			t.Errorf("a total of %v: %v %v", total, got, e)
		}
	}
	// And of no rows.
	q, v = entries()
	v.Totals = map[string]r.Cell{"amount": r.Text("0.00")}
	got, e := summarize(q, v, asked)
	if b, _ := json.Marshal(got); e != nil || string(b) != `[{"rows":0,"lines":[],"total":{"kind":"total","key":[],"count":0,"sums":["0.00"]}}]` {
		t.Errorf("no rows: %s %v", b, e)
	}
}

// Numbers that no machine word holds are added as exactly as small ones, in whatever order they come.
func TestSumsAreExactAtEverySize(t *testing.T) {
	seed := rand.Uint64()
	random := rand.New(rand.NewPCG(seed, 1))
	digits := func(n int) string {
		b := []byte{byte('1' + random.IntN(9))}
		for range n - 1 {
			b = append(b, byte('0'+random.IntN(10)))
		}
		return string(b)
	}
	var rows [][]r.Cell
	want, all := map[string]*big.Rat{}, new(big.Rat)
	for range 4000 {
		size := []int{1, 5, 15, 16, 17, 18, 19, 40}[random.IntN(8)]
		amount := digits(size) + fmt.Sprintf(".%02d", random.IntN(100))
		if random.IntN(2) == 0 {
			amount = "-" + amount
		}
		customer := string(rune('a' + random.IntN(5)))
		rows = append(rows, entry(customer, "2026-01-01T00:00:00Z", "2026-01-01", "1", amount, "1"))
		x, _ := new(big.Rat).SetString(amount)
		if want[customer] == nil {
			want[customer] = new(big.Rat)
		}
		want[customer].Add(want[customer], x)
		all.Add(all, x)
	}
	q, v := entries(rows...)
	v.Totals = map[string]r.Cell{"amount": r.Text(all.FloatString(2))}
	asked := []r.Summary{{Rows: []r.GroupBy{by("customer", "")}, Metrics: []string{"amount"}, Order: &r.SummaryOrder{By: r.OrderByMetric, Direction: "desc"}}}
	whole, e := r.NewSummarizer(q, v, asked)
	if e != nil {
		t.Fatal(e)
	}
	// In three parts, put together at the end.
	parts := []*r.Summarizer{whole.Another(), whole.Another(), whole.Another()}
	for i, row := range rows {
		if e = parts[i%3].Add([][]r.Cell{row}); e != nil {
			t.Fatal(e)
		}
	}
	for _, part := range parts {
		if e = whole.Merge(part); e != nil {
			t.Fatal(e)
		}
	}
	got, e := whole.Results(r.SummaryAnswer)
	if e != nil {
		t.Fatalf("seed %d: %v", seed, e)
	}
	order := slices.SortedFunc(maps.Keys(want), func(a, b string) int { return cmp.Or(want[b].Cmp(want[a]), strings.Compare(a, b)) })
	for i, customer := range order {
		if l := got[0].Lines[i]; l.Key[0] != r.Text(customer) || l.Sums[0] != r.Text(want[customer].FloatString(2)) {
			t.Errorf("seed %d: line %d is %v, not %s %s", seed, i, l, customer, want[customer].FloatString(2))
		}
	}
	other, _ := r.NewSummarizer(q, v, asked)
	if e = whole.Merge(other); !errors.Is(e, r.ErrIntegrity) {
		t.Errorf("the sums of another request were put in: %v", e)
	}
}

func TestTheBoundsOfASummary(t *testing.T) {
	count := func(n int, asked r.Summary, within r.SummaryBounds) error {
		var rows [][]r.Cell
		for i := range n {
			rows = append(rows, entry("甲", "2026-01-01T00:00:00Z", "2026-01-01", fmt.Sprint(i), "1.00", "1"))
		}
		q, v := entries(rows...)
		v.Totals = map[string]r.Cell{"pieces": r.Text(fmt.Sprint(n)), "amount": r.Text(fmt.Sprint(n) + ".00")}
		s, e := r.NewSummarizer(q, v, []r.Summary{asked})
		if e == nil {
			e = s.Add(rows)
		}
		if e == nil {
			_, e = s.Results(within)
		}
		return e
	}
	line, customer := by("line", ""), by("customer", "")
	small := r.SummaryBounds{Lines: 10, Values: 60}
	for _, c := range []struct {
		name   string
		n      int
		asked  r.Summary
		within r.SummaryBounds
		reason string
		limit  int
	}{
		{"as many lines as there may be", 10, r.Summary{Rows: []r.GroupBy{line}}, small, "", 0},
		{"one more", 11, r.Summary{Rows: []r.GroupBy{line}}, small, r.SummaryManyLines, 10},
		{"one more, of which the first are asked", 11, r.Summary{Rows: []r.GroupBy{line}, Top: 9}, small, "", 0},
		{"a subtotal is a line", 10, r.Summary{Rows: []r.GroupBy{customer, line}}, small, r.SummaryManyLines, 10},
		{"a subtotal is a line, and fits", 9, r.Summary{Rows: []r.GroupBy{customer, line}}, small, "", 0},
		{"figures", 6, r.Summary{Rows: []r.GroupBy{line}, Across: &customer, Metrics: []string{"pieces", "amount"}}, r.SummaryBounds{Lines: 10, Values: 24}, "", 0},
		{"figures, one line more", 7, r.Summary{Rows: []r.GroupBy{line}, Across: &customer, Metrics: []string{"pieces", "amount"}}, r.SummaryBounds{Lines: 10, Values: 24}, r.SummaryManyLines, 6},
		{"across", r.MaxSummaryAcross, r.Summary{Rows: []r.GroupBy{customer}, Across: &line}, r.SummaryAnswer, "", 0},
		{"across, one more", r.MaxSummaryAcross + 1, r.Summary{Rows: []r.GroupBy{customer}, Across: &line}, r.SummaryAnswer, r.SummaryManyAcross, r.MaxSummaryAcross},
		{"groups", r.MaxSummaryGroups, r.Summary{Rows: []r.GroupBy{line}}, r.SummarySheet, "", 0},
		{"groups, one more", r.MaxSummaryGroups + 1, r.Summary{Rows: []r.GroupBy{line}, Top: 5}, r.SummarySheet, r.SummaryManyGroups, r.MaxSummaryGroups},
	} {
		e := count(c.n, c.asked, c.within)
		var refusal *r.SummaryRefusal
		if c.reason == "" && e != nil || c.reason != "" && (!errors.Is(e, r.ErrBudget) || !errors.As(e, &refusal) || refusal.Reason != c.reason || refusal.Limit != c.limit) {
			t.Errorf("%s: %v", c.name, e)
		}
	}
	// The figures are those of all summaries of a request together: two of twelve each, and one too few.
	q, v := entries(entry("甲", "2026-01-01T00:00:00Z", "-", "1", "1.00", "1"), entry("甲", "2026-01-01T00:00:00Z", "-", "2", "1.00", "1"), entry("甲", "2026-01-01T00:00:00Z", "-", "3", "1.00", "1"))
	v.Totals = map[string]r.Cell{"pieces": r.Text("3"), "amount": r.Text("3.00")}
	twelve := r.Summary{Rows: []r.GroupBy{line}, Across: &customer, Metrics: []string{"pieces", "amount"}}
	for values, limit := range map[int]int{24: 0, 23: 2} {
		s, _ := r.NewSummarizer(q, v, []r.Summary{twelve, twelve})
		_ = s.Add(v.Rows)
		_, e := s.Results(r.SummaryBounds{Lines: 10, Values: values})
		var refusal *r.SummaryRefusal
		if limit == 0 && e != nil || limit > 0 && (!errors.As(e, &refusal) || refusal.Entry != "1" || refusal.Reason != r.SummaryManyLines || refusal.Limit != limit) {
			t.Errorf("two of twelve figures in %d: %v", values, e)
		}
	}
	// What two parts hold together is bounded as what one holds.
	q, v = entries()
	whole, _ := r.NewSummarizer(q, v, []r.Summary{{Rows: []r.GroupBy{line}}})
	a, b := whole.Another(), whole.Another()
	for i := range r.MaxSummaryGroups {
		_ = a.Add([][]r.Cell{entry("甲", "2026-01-01T00:00:00Z", "-", fmt.Sprint(i), "-", "1")})
	}
	_ = b.Add([][]r.Cell{entry("甲", "2026-01-01T00:00:00Z", "-", "-1", "-", "1")})
	if e := whole.Merge(a); e != nil {
		t.Error(e)
	}
	if e := whole.Merge(b); !errors.Is(e, r.ErrBudget) {
		t.Errorf("one group more in the second part: %v", e)
	}
}

// Rows that are not the columns' are a store that does not agree with itself, and never a sum.
func TestASummaryOfWhatNoSourcePublishes(t *testing.T) {
	asked := r.Summary{Rows: []r.GroupBy{by("day", r.PeriodMonth), by("at", r.PeriodDay), by("line", "")}, Metrics: []string{"amount"}}
	good := entry("甲", "2026-01-01T00:00:00Z", "2026-01-01", "1", "1.00", "1")
	for i, wrong := range map[int]r.Cell{1: r.Text("2026-01-01"), 2: r.Text("2026-13-01"), 3: r.NoValue(), 4: r.Text("1.0")} {
		row := slices.Clone(good)
		row[i] = wrong
		q, v := entries(row)
		if _, e := summarize(q, v, asked); !errors.Is(e, r.ErrIntegrity) {
			t.Errorf("%v at %d: %v", wrong, i, e)
		}
	}
	q, v := entries(good[:6])
	if _, e := summarize(q, v, asked); !errors.Is(e, r.ErrIntegrity) {
		t.Errorf("a short row: %v", e)
	}
}

func byService() r.Summary {
	return r.Summary{Rows: []r.GroupBy{by("line.service_code", "")}, Across: &r.GroupBy{Field: "line.booked_on", By: r.PeriodMonth}, Metrics: []string{"line.charge", "line.pieces"}}
}

func TestALargeResultIsSummedUpWhole(t *testing.T) {
	const n = 23_456
	l := newLarge(t, n, 50_000, nil)
	j := l.freeze(contractsim.LinesQuery(), "k")
	got, e := l.Summaries(t.Context(), l.p, j.SnapshotID, []r.Summary{byService(), {Rows: []r.GroupBy{by("line.destination_country", "")}}})
	if e != nil {
		t.Fatal(e)
	}
	charge, pieces, countries := map[string]*big.Rat{}, map[string]int{}, map[string]int{}
	for i := range n {
		row := contractsim.LineAt(i)
		service := row[2].Text()
		if charge[service] == nil {
			charge[service] = new(big.Rat)
		}
		x, _ := new(big.Rat).SetString(row[6].Text())
		charge[service].Add(charge[service], x)
		pieces[service] += int(row[4].Text()[0] - '0')
		countries[row[3].Text()]++
	}
	if len(got) != 2 || got[0].Rows != n || !slices.Equal(got[0].Across, r.Cells("2026-10")) || len(got[0].Lines) != 3 || len(got[1].Lines) != 7 {
		t.Fatalf("%+v", got)
	}
	for i, service := range []string{"economy", "express", "standard"} {
		want := r.Cells(charge[service].FloatString(2), fmt.Sprint(pieces[service]))
		if v := got[0].Lines[i]; v.Key[0] != r.Text(service) || !slices.Equal(v.Sums, want) || !slices.Equal(v.Across[0].Sums, want) {
			t.Errorf("%s: %+v, not %v", service, v, want)
		}
	}
	total := sums(n)
	if v := got[0].Total; v.Count != n || v.Sums[0] != total["line.charge"] || v.Sums[1] != total["line.pieces"] {
		t.Errorf("the total: %+v", v)
	}
	for _, v := range got[1].Lines {
		if v.Count != countries[v.Key[0].Text()] {
			t.Errorf("%v: %d rows, not %d", v.Key, v.Count, countries[v.Key[0].Text()])
		}
	}
}

func TestASummaryIsOfWhatTheReaderMaySeeNow(t *testing.T) {
	for _, n := range []int{100, 2500} {
		l := newLarge(t, n, 5000, nil)
		j := l.freeze(contractsim.LinesQuery(), "k")
		ask := func(p r.Principal, id string) error {
			_, e := l.Summaries(t.Context(), p, id, []r.Summary{byService()})
			return e
		}
		if e := ask(l.p, j.SnapshotID); e != nil {
			t.Fatal(e)
		}
		other := l.p
		other.Subject = "somebody-else"
		if e := ask(other, j.SnapshotID); !errors.Is(e, r.ErrNotFound) {
			t.Errorf("%d rows, another person: %v", n, e)
		}
		if e := ask(l.p, r.NewID()); !errors.Is(e, r.ErrNotFound) {
			t.Errorf("%d rows, no such snapshot: %v", n, e)
		}
		l.source.Revoke(contractsim.DemoOwner(l.p, contractsim.LinesIntegration))
		if e := ask(l.p, j.SnapshotID); !errors.Is(e, r.ErrDenied) {
			t.Errorf("%d rows, after the source took the right away: %v", n, e)
		}
	}
}

// reading is a store whose parts a test counts, holds or spoils as they are read.
type reading struct {
	r.Repository
	before func(ctx context.Context, n int) error
}

func (s reading) Part(ctx context.Context, i r.Identity, id string, n int) ([]byte, error) {
	if e := s.before(ctx, n); e != nil {
		return nil, e
	}
	return s.Repository.Part(ctx, i, id, n)
}

func TestARightTakenAwayWhileTheRowsAreAddedTellsNothing(t *testing.T) {
	var before atomic.Pointer[func(context.Context, int) error]
	pass := func(context.Context, int) error { return nil }
	before.Store(&pass)
	l := newLarge(t, 6000, 10_000, func(c *r.Config) {
		c.Repository = reading{c.Repository, func(ctx context.Context, n int) error { return (*before.Load())(ctx, n) }}
	})
	j := l.freeze(contractsim.LinesQuery(), "k")
	ask := func(ctx context.Context) ([]r.SummaryResult, error) {
		return l.Summaries(ctx, l.p, j.SnapshotID, []r.Summary{byService()})
	}
	for name, c := range map[string]struct {
		do   func(context.Context, int) error
		want error
	}{
		"a part is gone":            {func(_ context.Context, n int) error { return map[bool]error{true: r.ErrNotFound}[n == 3] }, r.ErrIntegrity},
		"the database is not there": {func(_ context.Context, n int) error { return map[bool]error{true: r.ErrUnavailable}[n == 5] }, r.ErrUnavailable},
	} {
		before.Store(&c.do)
		if v, e := ask(t.Context()); !errors.Is(e, c.want) || v != nil {
			t.Errorf("%s: %v %v", name, v, e)
		}
	}
	// Two are made at a time; a third waits, and gives up with its caller.
	held, free := make(chan struct{}, 100), make(chan struct{})
	hold := func(ctx context.Context, _ int) error { held <- struct{}{}; <-free; return nil }
	before.Store(&hold)
	done := make(chan error, 2)
	for range 2 {
		go func() { _, e := ask(t.Context()); done <- e }()
	}
	for range 5 { // more than one of them reads at once
		<-held
	}
	third, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, e := ask(third); !errors.Is(e, r.ErrBudget) {
		t.Errorf("a third beside two: %v", e)
	}
	close(free)
	for range 2 {
		if e := <-done; e != nil {
			t.Error(e)
		}
	}
	revoke := func(_ context.Context, n int) error {
		if n == 5 {
			l.source.Revoke(contractsim.DemoOwner(l.p, contractsim.LinesIntegration))
		}
		return nil
	}
	before.Store(&revoke)
	if v, e := ask(t.Context()); !errors.Is(e, r.ErrDenied) || v != nil {
		t.Errorf("a right taken away meanwhile: %v %v", v, e)
	}
}
