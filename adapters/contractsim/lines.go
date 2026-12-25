package contractsim

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	r "idp.local/reporting/reporting"
)

const LinesIntegration = "lines-contract-demo"

// LinesQuery is the whole read of the dataset of Lines.
func LinesQuery() r.QuerySpec {
	metrics := []r.Ref{{ID: "line.pieces", Version: "1.0.0"}, {ID: "line.weight_kg", Version: "1.0.0"}, {ID: "line.charge", Version: "1.0.0"}}
	return r.QuerySpec{SchemaVersion: "1.0", Integration: LinesIntegration, Dataset: r.Ref{ID: "shipments.lines", Version: "1.0.0"}, Companies: []string{"company_demo"}, Metrics: metrics, Dimensions: []string{"line.no", "line.booked_on", "line.service_code", "line.destination_country"}, Filters: []r.Filter{}, Sort: []r.Sort{}, AsOf: "2026-10-31", Timezone: "Asia/Shanghai", Page: r.PageSpec{Limit: 50}}
}

// LinesGrant covers the company of LinesQuery.
func LinesGrant() Grant {
	return Grant{Companies: []string{"company_demo"}, Timezone: "Asia/Shanghai"}
}

// LineSource is the simulator of a dataset that declares a large read (S29-A, ADR 0033): the lines of shipments, as many as it was made with. A
// line is made from its number and from nothing else, so that a test can say what any line has to be without reading it from the source
// (LineAt). Everything but the pages is the Simulator's.
type LineSource struct {
	*Simulator
	lines int
	mu    sync.Mutex
	reads map[string]*lineRead
	all   *lineRead
}

// lineRead is the rows and totals of one frozen read, made when its first page is asked for.
type lineRead struct {
	rows    [][]r.Cell
	totals  map[string]r.Cell
	expires time.Time
}

var (
	lineServices  = []string{"economy", "express", "standard"}
	lineCountries = []string{"AU", "CA", "DE", "FR", "GB", "JP", "US"}
)

// LineAt is the n-th line, from 0:
//
//	line.no     line.booked_on  line.service_code  line.destination_country  line.pieces  line.weight_kg  line.charge
//	SL-0000001  2026-10-01      economy            AU                        1            0.137           12.34
//	SL-0000002  2026-10-02      express            CA                        2            0.274           24.68
func LineAt(n int) []r.Cell {
	grams, cents := (n%997+1)*137, (n%4999+1)*1234
	return []r.Cell{r.Text(fmt.Sprintf("SL-%07d", n+1)), r.Text(fmt.Sprintf("2026-10-%02d", n%31+1)), r.Text(lineServices[n%len(lineServices)]), r.Text(lineCountries[n%len(lineCountries)]), r.Text(strconv.Itoa(n%9 + 1)), r.Text(fmt.Sprintf("%d.%03d", grams/1000, grams%1000)), r.Text(fmt.Sprintf("%d.%02d", cents/100, cents%100))}
}

// Lines is a source of so many lines, of a dataset that declares maxRows (0: none, and a read of it is a small one's).
func Lines(lines, maxRows int) *LineSource {
	q := LinesQuery()
	either := []string{"asc", "desc"}
	bounds := []string{r.OpEq, r.OpGe, r.OpLe, r.OpBetween}
	d := r.Dataset{Ref: q.Dataset, Dimensions: q.Dimensions, Metrics: q.Metrics, Timezone: q.Timezone, MaxRows: maxRows, Columns: []r.Column{
		{ID: "line.no", Label: "明细号", Type: "string"},
		{ID: "line.booked_on", Label: "下单日期", Type: "date"},
		{ID: "line.service_code", Label: "服务", Type: "string"},
		{ID: "line.destination_country", Label: "目的国", Type: "string"},
		{ID: "line.pieces", Label: "件数", Type: "integer", Aggregation: r.AggregateSum},
		{ID: "line.weight_kg", Label: "重量", Type: "decimal", Scale: 3, Unit: "kg", Aggregation: r.AggregateSum},
		{ID: "line.charge", Label: "运费", Type: "decimal", Scale: 2, Currency: "CNY", Aggregation: r.AggregateSum},
	},
		Filters: []r.FilterSpec{
			{Field: "line.no", Operators: []string{r.OpEq, r.OpPrefix}},
			{Field: "line.booked_on", Operators: bounds},
			{Field: "line.service_code", Operators: []string{r.OpEq, r.OpIn}, Values: lineServices},
			{Field: "line.destination_country", Operators: []string{r.OpEq, r.OpIn}, Values: lineCountries},
		},
		Sorts: []r.SortSpec{{Field: "line.no", Directions: either}, {Field: "line.booked_on", Directions: either}, {Field: "line.charge", Directions: either}}}
	return &LineSource{Simulator: New(d, nil), lines: lines, reads: map[string]*lineRead{}}
}

// ReadPage implements r.Adapter: the simulator authorizes, and the page is of the lines the frozen query names. A page of a dataset that
// declares a large read has up to r.LargePageSize lines.
func (s *LineSource) ReadPage(ctx context.Context, sc r.SourceContext, p r.PreparedRead, cursor string, limit int) (r.SourcePage, error) {
	s.Simulator.mu.Lock()
	f, e := s.authorizeRead(sc, p)
	s.Simulator.reads++
	d, now := s.dataset, s.now()
	s.Simulator.mu.Unlock()
	if e != nil {
		return r.SourcePage{}, e
	}
	most := 100
	if d.MaxRows > 0 {
		most = r.LargePageSize
	}
	if limit < 1 || limit > most {
		return r.SourcePage{}, r.ErrInvalid
	}
	start := 0
	if cursor != "" {
		rest, ours := strings.CutPrefix(cursor, p.Ref+":")
		if start, e = strconv.Atoi(rest); !ours || e != nil || start < 0 {
			return r.SourcePage{}, r.ErrInvalid
		}
	}
	read, e := s.read(ctx, p, f.query, d, now)
	if e != nil {
		return r.SourcePage{}, e
	}
	if start > len(read.rows) {
		return r.SourcePage{}, r.ErrInvalid
	}
	end := min(start+limit, len(read.rows))
	page := r.SourcePage{Ref: p.Ref, QueryHash: p.QueryHash, Watermark: p.Watermark, Rows: read.rows[start:end:end], Totals: read.totals}
	if end < len(read.rows) {
		page.NextCursor = p.Ref + ":" + strconv.Itoa(end)
	}
	return page, nil
}

func (s *LineSource) read(ctx context.Context, p r.PreparedRead, q r.QuerySpec, d r.Dataset, now time.Time) (*lineRead, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v := s.reads[p.Ref]; v != nil {
		return v, nil
	}
	for ref, v := range s.reads {
		if !now.Before(v.expires) {
			delete(s.reads, ref)
		}
	}
	whole := len(q.Filters) == 0 && len(q.Sort) == 0
	if whole && s.all != nil {
		return s.all, nil
	}
	rows := make([][]r.Cell, s.lines)
	for n := range rows {
		if n%10000 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		rows[n] = LineAt(n)
	}
	rows, e := narrow(d, q, rows)
	if e != nil {
		return nil, e
	}
	v := &lineRead{rows: slices.Clip(rows), totals: map[string]r.Cell{}, expires: p.ExpiresAt}
	for i, m := range q.Metrics {
		at := len(q.Dimensions) + i
		values := make([]r.Cell, len(rows))
		for n, row := range rows {
			values[n] = row[at]
		}
		if v.totals[m.ID], e = overall(values, d.Columns[at]); e != nil {
			return nil, e
		}
	}
	if whole {
		s.all = v // the same lines for every read of all of them
	} else {
		s.reads[p.Ref] = v
	}
	return v, nil
}
