package directtest

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"idp.local/reporting/adapters/direct"
	"idp.local/reporting/adapters/httpsource"
	"idp.local/reporting/adapters/httpsource/conformance"
	"idp.local/reporting/adapters/httpsource/sourcetest"
	r "idp.local/reporting/reporting"
)

// Run holds a backend to what the platform means, on a database of its kind: every operator of every type, the exact totals, the order, whose
// a row is, groups, the calendar, the company directory, the rules of the source protocol, and the answers of the same rows in memory.
func Run(t *testing.T, newWorld func(*testing.T) *World) {
	for _, c := range []struct {
		name string
		run  func(*World)
	}{
		{"every operator means what the platform means", everyOperator},
		{"the totals are exact and of the narrowed rows", totals},
		{"the order is the platform's", order},
		{"the scope column may be of any naming type", scopes},
		{"groups", groups},
		{"the business date", businessDate},
		{"the company directory", directory},
		{"the checker of the source protocol", checker},
		{"the rows in hand answer as the database does", rowsInHand},
		{"a dataset that declares more rows is read whole", large},
	} {
		t.Run(c.name, func(t *testing.T) { c.run(newWorld(t)) })
	}
}

// Lines is the business table of the tests: every kind of column the platform takes, with the values that are hard for one of them. A row
// here is the texts the dataset must show, in the order of shipments' columns; the first is the row's scope and is no column. ∅ is no value.
var Lines = []string{
	"1000|SO-001|77|6f2b1f0a-0000-4000-8000-000000000001|shipped|true|A1|2026-12-24|2026-12-23T16:00:00Z|2026-12-23T16:30:00Z|3|12.500000|100.10|1.2345",
	"1000|so-001|77|6f2b1f0a-0000-4000-8000-000000000002|draft|false|a1|2026-12-24|2026-12-24T15:59:59Z|2026-12-24T03:00:00Z|0|0.000001|0.00|0.0001",
	"1000|SO-010|-5|6f2b1f0a-0000-4000-8000-000000000001|shipped|∅|B|2026-12-23|2026-12-23T15:59:59Z|∅|-7|-3.250000|∅|9.0000",
	"1100|数-9|9007199254740993|6f2b1f0a-0000-4000-8000-000000000003|draft|true|B|2026-12-25|2026-12-24T16:00:00Z|2026-12-24T16:00:00Z|2147483647|99999999999.999999|12345678901234567890.12|10.0000",
	"1100|O'Brien; DROP TABLE x --|1|6f2b1f0a-0000-4000-8000-000000000001|shipped|false|C|∅|2026-01-01T00:00:00Z|2026-06-30T16:00:00Z|1|1.000000|-0.01|2.0000",
	"1100|100%_\\x|2|6f2b1f0a-0000-4000-8000-000000000001|shipped|true|D|2026-12-24|1999-12-31T23:59:59Z|∅|1|1.000000|0.01|2.0000",
	"1200|Ä|3|6f2b1f0a-0000-4000-8000-000000000009|draft|∅|D|2026-12-22|2026-12-24T04:00:00Z|2026-12-24T04:00:00Z|1|1.100000|5.00|0.5000",
	"∅|SO-NOBODY|4|6f2b1f0a-0000-4000-8000-000000000001|draft|true|D|2026-12-24|2026-12-24T04:00:01Z|∅|1|1.000000|7.00|3.0000",
}

// Shipments makes the table of Lines and answers a dataset of all of it.
func (w *World) Shipments() direct.Definition {
	fields := []Field{{"warehouse", "code", true}, {"order_no", "text", false}, {"customer", "long", false}, {"door", "uuid", false}, {"state", "state", false}, {"paid", "flag", true}, {"grade", "char4", false}, {"ship_date", "date", true},
		{"created", "instant", false}, {"picked", "clock", true}, {"pieces", "int", false}, {"quantity", "quantity", false}, {"amount", "money", true}, {"price", "price", false}}
	shanghai, e := time.LoadLocation("Asia/Shanghai")
	if e != nil {
		w.T.Fatal(e)
	}
	rows := [][]string{}
	for _, l := range Lines {
		v := strings.Split(l, "|")
		if v[9] != None { // stored as the wall clock of Shanghai, without a zone
			at, _ := time.Parse(time.RFC3339, v[9])
			v[9] = at.In(shanghai).Format("2006-01-02T15:04:05")
		}
		rows = append(rows, v)
	}
	w.Create("shipments", fields, rows)
	all := []string{r.OpEq, r.OpNe, r.OpLt, r.OpLe, r.OpGt, r.OpGe, r.OpIn, r.OpBetween}
	text, some := append(slices.Clone(all), r.OpPrefix, r.OpContains), append(slices.Clone(all), r.OpNull, r.OpNotNull)
	return direct.Definition{ID: "shipments", Name: "发货明细", Relation: w.Rel("shipments"), Timezone: "Asia/Shanghai", Scope: "warehouse",
		Columns: []direct.Column{
			{ID: "order_no", Label: "单号", Role: "dimension", Type: "string", Source: "order_no"},
			{ID: "customer", Label: "客户", Role: "dimension", Type: "string", Source: "customer"},
			{ID: "door", Label: "库门", Role: "dimension", Type: "string", Source: "door"},
			{ID: "state", Label: "状态", Role: "dimension", Type: "string", Source: "state"},
			{ID: "paid", Label: "已付", Role: "dimension", Type: "boolean", Source: "paid", Nullable: true},
			{ID: "grade", Label: "等级", Role: "dimension", Type: "string", Source: "grade"},
			{ID: "ship_date", Label: "发货日", Role: "dimension", Type: "date", Source: "ship_date", Nullable: true},
			{ID: "created", Label: "创建", Role: "dimension", Type: "datetime", Source: "created"},
			{ID: "picked", Label: "拣货", Role: "dimension", Type: "datetime", Source: "picked", Nullable: true, Clock: "local"},
			{ID: "pieces", Label: "件数", Role: "metric", Type: "integer", Source: "pieces", Aggregation: "sum"},
			{ID: "quantity", Label: "数量", Role: "metric", Type: "decimal", Scale: 6, Source: "quantity", Aggregation: "sum"},
			{ID: "amount", Label: "金额", Role: "metric", Type: "decimal", Scale: 2, Currency: "CNY", Source: "amount", Nullable: true, Aggregation: "sum"},
			{ID: "price", Label: "单价", Role: "metric", Type: "decimal", Scale: 4, Source: "price"},
		},
		Filters: []r.FilterSpec{{Field: "order_no", Operators: text}, {Field: "customer", Operators: text}, {Field: "door", Operators: text}, {Field: "state", Operators: text}, {Field: "paid", Operators: []string{"eq", "ne", "null", "not_null"}}, {Field: "grade", Operators: text},
			{Field: "ship_date", Operators: some}, {Field: "created", Operators: all}, {Field: "picked", Operators: some}, {Field: "pieces", Operators: all}, {Field: "quantity", Operators: all}, {Field: "amount", Operators: some}, {Field: "price", Operators: all}},
		Sorts: []r.SortSpec{{Field: "order_no", Directions: []string{"asc", "desc"}}, {Field: "amount", Directions: []string{"asc", "desc"}}, {Field: "created", Directions: []string{"asc", "desc"}}},
	}
}

// expected is what a read of the companies must hold, worked out from lines alone.
func expected(d direct.Definition, companies []string, filters []r.Filter) [][]r.Cell {
	out := [][]r.Cell{}
	columns := d.Dataset("1").Columns
	for _, l := range Lines {
		v := strings.Split(l, "|")
		if !slices.Contains(companies, "*") && !slices.Contains(companies, v[0]) {
			continue
		}
		row := []r.Cell{}
		for _, x := range v[1:] {
			if x == None {
				row = append(row, r.NoValue())
			} else {
				row = append(row, r.Text(x))
			}
		}
		keep := true
		for _, f := range filters {
			i := slices.IndexFunc(columns, func(c r.Column) bool { return c.ID == f.Field })
			ok, e := r.MatchesFilter(columns[i], f, row[i])
			keep = keep && ok && e == nil
		}
		if keep {
			out = append(out, row)
		}
	}
	return out
}

// unordered compares two reads as sets: the order has its own test.
func unordered(rows [][]r.Cell) []string {
	out := Texts(rows)
	slices.Sort(out)
	return out
}

// everyOperator asks every declared filter of every column with values that are there, that nearly are and that
// are not, of one company, of two and of everything, and compares the rows with those the platform's own reading of the filter keeps.
// The engine holds the rows that came back to the filter itself; what only this can find is a row that did not come back.
func everyOperator(w *World) {
	t := w.T
	d := w.Shipments()
	s := w.Source(d)
	w.Rights["two"] = direct.Rights{Companies: []string{"1000", "1100"}}
	extra := map[string][]string{
		"order_no": {"SO", "so", "so-", "S", "%", "_", `\`, "'", "Z", " SO-001", "SO-001 "}, "customer": {"7", "077", "x"}, "door": {"6f2b1f0a", "6F2B1F0A-0000-4000-8000-000000000001", "zz"},
		"state": {"ship", "SHIPPED", "z"}, "grade": {"A1  ", "a", "B   "}, "ship_date": {"2026-12-01", "9999-12-31"}, "created": {"2026-12-23T16:00:01Z", "2000-01-01T00:00:00Z"},
		"picked": {"2026-12-24T03:00:01Z"}, "pieces": {"2", "99999999999999999999", "-7"}, "quantity": {"1.000001", "99999999999999999999.000000"}, "amount": {"0.02", "99999999999999999999999.99"}, "price": {"2.0001"},
	}
	n := 0
	for _, spec := range d.Filters {
		at := slices.IndexFunc(d.Columns, func(c direct.Column) bool { return c.ID == spec.Field })
		values := slices.Clone(extra[spec.Field])
		for _, l := range Lines {
			if v := strings.Split(l, "|")[at+1]; v != None && !slices.Contains(values, v) {
				values = append(values, v)
			}
		}
		column := d.Dataset("1").Columns[at]
		var asked []r.Filter
		for _, op := range spec.Operators {
			switch {
			case r.TakesNoValue(op):
				asked = append(asked, r.Filter{Field: spec.Field, Operator: op})
			case op == r.OpIn:
				b, _ := json.Marshal(values[:min(len(values), r.MaxInValues)])
				two, _ := json.Marshal([]string{values[0], values[len(values)-1]})
				asked = append(asked, r.Filter{Field: spec.Field, Operator: op, Value: string(b)}, r.Filter{Field: spec.Field, Operator: op, Value: string(two)})
			case op == r.OpBetween:
				for _, a := range values {
					for _, b := range values {
						if r.CompareValues(column, a, b) <= 0 {
							v, _ := json.Marshal([]string{a, b})
							asked = append(asked, r.Filter{Field: spec.Field, Operator: op, Value: string(v)})
						}
					}
				}
			default:
				for _, v := range values {
					asked = append(asked, r.Filter{Field: spec.Field, Operator: op, Value: v})
				}
			}
		}
		for i, f := range asked {
			subject, companies := "all", []string{"*"}
			if i%3 == 0 {
				subject, companies = "two", []string{"1000", "1100"}
			}
			q := Query(d, companies...)
			q.Filters = []r.Filter{f}
			got, e := Ask(s, subject, d, q)
			if e != nil {
				t.Fatalf("%s %s %s: %v", f.Field, f.Operator, f.Value, e)
			}
			want := expected(d, companies, q.Filters)
			Same(t, fmt.Sprintf("%s %s %s of %v", f.Field, f.Operator, f.Value, companies), unordered(got.Rows), unordered(want))
			n++
		}
	}
	if n < 500 {
		t.Fatalf("only %d filters were asked", n)
	}
	if len(w.Fails) != 0 {
		t.Fatalf("failures were reported: %+v", w.Fails)
	}
}

// Two filters are a conjunction; the totals are those of the rows left, exact beyond what a float holds; a metric that is no sum has none.
func totals(w *World) {
	t := w.T
	d := w.Shipments()
	s := w.Source(d)
	total := func(rows [][]r.Cell, at, scale int) string {
		sum, any := new(big.Rat), false
		for _, row := range rows {
			if v, ok := row[at].Value(); ok {
				x, _ := new(big.Rat).SetString(v)
				sum.Add(sum, x)
				any = true
			}
		}
		if !any {
			return None
		}
		return sum.FloatString(scale)
	}
	for name, filters := range map[string][]r.Filter{
		"everything":        {},
		"two conditions":    {{Field: "paid", Operator: "eq", Value: "true"}, {Field: "pieces", Operator: "gt", Value: "0"}},
		"one row":           {{Field: "order_no", Operator: "eq", Value: "SO-001"}},
		"no amount at all":  {{Field: "amount", Operator: "null"}},
		"no row whatsoever": {{Field: "order_no", Operator: "eq", Value: "nothing"}},
	} {
		q := Query(d, "*")
		q.Filters = filters
		q = r.Normalize(q)
		got, e := Ask(s, "all", d, q)
		if e != nil {
			t.Fatal(name, e)
		}
		rows := expected(d, []string{"*"}, filters)
		for i, c := range []struct {
			id        string
			at, scale int
		}{{"pieces", 9, 0}, {"quantity", 10, 6}, {"amount", 11, 2}} {
			want := total(rows, c.at, c.scale)
			if want == None && c.id != "amount" {
				want = []string{"0", "0.000000"}[i]
			}
			if have := Text(got.Totals[c.id]); have != want {
				t.Errorf("%s: the total of %s is %s, want %s", name, c.id, have, want)
			}
		}
		if Text(got.Totals["price"]) != None || len(got.Totals) != 4 {
			t.Errorf("%s: totals %v", name, got.Totals)
		}
	}
}

// The order is the platform's: texts by their bytes and not by the database's collation, a row without a value last in asc and first in
// desc, and rows that tie by their other columns.
func order(w *World) {
	t := w.T
	d := w.Shipments()
	s := w.Source(d)
	for name, c := range map[string]struct {
		keys []r.Sort
		want string
	}{
		"by text":           {[]r.Sort{{Field: "order_no", Direction: "asc"}}, `100%_\x,O'Brien; DROP TABLE x --,SO-001,SO-010,SO-NOBODY,so-001,Ä,数-9`},
		"by text, reversed": {[]r.Sort{{Field: "order_no", Direction: "desc"}}, `数-9,Ä,so-001,SO-NOBODY,SO-010,SO-001,O'Brien; DROP TABLE x --,100%_\x`},
		"by amount":         {[]r.Sort{{Field: "amount", Direction: "asc"}}, `O'Brien; DROP TABLE x --,so-001,100%_\x,Ä,SO-NOBODY,SO-001,数-9,SO-010`},
		"amount, reversed":  {[]r.Sort{{Field: "amount", Direction: "desc"}}, `SO-010,数-9,SO-001,SO-NOBODY,Ä,100%_\x,so-001,O'Brien; DROP TABLE x --`},
		"none asked":        {nil, `100%_\x,O'Brien; DROP TABLE x --,SO-001,SO-010,SO-NOBODY,so-001,Ä,数-9`},
	} {
		q := Query(d, "*")
		q.Sort = c.keys
		q = r.Normalize(q)
		got, e := Ask(s, "all", d, q)
		if e != nil {
			t.Fatal(name, e)
		}
		names := []string{}
		for _, row := range got.Rows {
			names = append(names, Text(row[0]))
		}
		if strings.Join(names, ",") != c.want {
			t.Errorf("%s:\n got %s\nwant %s", name, strings.Join(names, ","), c.want)
		}
	}
}

// A company is matched in the column's own type, whatever it is, and only by exactly its own text.
func scopes(w *World) {
	t := w.T
	d := w.Shipments()
	for column, c := range map[string]struct {
		companies, none []string
		want            int
	}{
		"warehouse": {[]string{"1000", "1100"}, []string{"10", "1000 ", "1000' OR '1'='1", "%"}, 6},
		"customer":  {[]string{"77", "-5"}, []string{"077", "7", "77.0", "seventy-seven", "99999999999999999999"}, 3},
		"door":      {[]string{"6f2b1f0a-0000-4000-8000-000000000003"}, []string{"6F2B1F0A-0000-4000-8000-000000000003", "6f2b1f0a"}, 1},
		"state":     {[]string{"shipped"}, []string{"SHIPPED", "lost"}, 4},
		"grade":     {[]string{"A1", "B"}, []string{"a1  ", "A1  "}, 3},
	} {
		d := d
		d.Scope = column
		s := w.Source(d)
		w.Rights["some"] = direct.Rights{Companies: append(slices.Clone(c.companies), c.none...)}
		got, e := Ask(s, "some", d, Query(d, c.companies...))
		if e != nil || len(got.Rows) != c.want {
			t.Errorf("%s: %d rows, want %d (%v)", column, len(got.Rows), c.want, e)
		}
		for _, x := range c.none {
			if got, e = Ask(s, "some", d, Query(d, x)); e != nil || len(got.Rows) != 0 {
				t.Errorf("%s: %q read %d rows (%v)", column, x, len(got.Rows), e)
			}
		}
		// A company the person does not have is refused before anything is read.
		if _, e = Ask(s, "some", d, Query(d, c.companies[0], "9999")); !errors.Is(e, r.ErrDenied) {
			t.Errorf("%s: another's company: %v", column, e)
		}
	}
}

// A group is of the texts shown, its figures are exact, and what its rows hide fails the read.
func groups(w *World) {
	t := w.T
	base := w.Shipments()
	d := direct.Definition{ID: "by-state", Name: "按状态", Relation: base.Relation, Timezone: "Asia/Shanghai", Scope: "warehouse", Grouped: true, Columns: []direct.Column{
		{ID: "state", Label: "状态", Role: "dimension", Type: "string", Source: "state"},
		{ID: "paid", Label: "已付", Role: "dimension", Type: "boolean", Source: "paid", Nullable: true},
		{ID: "orders", Label: "单数", Role: "metric", Type: "integer", Fold: "count", Aggregation: "sum"},
		{ID: "dated", Label: "有发货日", Role: "metric", Type: "integer", Fold: "count", Source: "ship_date", Aggregation: "sum"},
		{ID: "pieces", Label: "件数", Role: "metric", Type: "integer", Fold: "sum", Source: "pieces", Aggregation: "sum"},
		{ID: "quantity", Label: "数量", Role: "metric", Type: "decimal", Scale: 6, Fold: "sum", Source: "quantity", Aggregation: "sum"},
		{ID: "amount", Label: "金额", Role: "metric", Type: "decimal", Scale: 2, Fold: "sum", Source: "amount", Nullable: true, Aggregation: "sum"},
	}, Filters: []r.FilterSpec{{Field: "state", Operators: []string{"eq"}}, {Field: "pieces", Operators: []string{"gt", "in", "between"}}, {Field: "amount", Operators: []string{"null", "lt"}}, {Field: "orders", Operators: []string{"ge"}}}}
	s := w.Source(d)
	w.Rights["two"] = direct.Rights{Companies: []string{"1000", "1100"}}
	want := []string{
		"draft|false|1|1|0|0.000001|0.00",
		"draft|true|1|1|2147483647|99999999999.999999|12345678901234567890.12",
		"shipped|false|1|0|1|1.000000|-0.01",
		"shipped|true|2|2|4|13.500000|100.11",
		"shipped|∅|1|1|-7|-3.250000|∅",
	}
	got, e := Ask(s, "two", d, Query(d, "1000", "1100"))
	if e != nil {
		t.Fatal(e)
	}
	Same(t, "grouped", Texts(got.Rows), want)
	for id, total := range map[string]string{"orders": "6", "dated": "5", "pieces": "2147483645", "quantity": "100000000011.250000", "amount": "12345678901234567990.22"} {
		if have := Text(got.Totals[id]); have != total {
			t.Errorf("the total of %s is %s, want %s", id, have, total)
		}
	}
	for name, c := range map[string]struct {
		filter r.Filter
		want   []string
	}{
		"a dimension":          {r.Filter{Field: "state", Operator: "eq", Value: "draft"}, want[:2]},
		"a sum":                {r.Filter{Field: "pieces", Operator: "gt", Value: "1"}, []string{want[1], want[3]}},
		"a list of sums":       {r.Filter{Field: "pieces", Operator: "in", Value: `["4","-7"]`}, want[3:]},
		"a range of sums":      {r.Filter{Field: "pieces", Operator: "between", Value: `["-7","1"]`}, []string{want[0], want[2], want[4]}},
		"a sum without values": {r.Filter{Field: "amount", Operator: "null"}, want[4:]},
		"a sum below":          {r.Filter{Field: "amount", Operator: "lt", Value: "0.00"}, want[2:3]},
		"a count":              {r.Filter{Field: "orders", Operator: "ge", Value: "2"}, want[3:4]},
	} {
		q := Query(d, "1000", "1100")
		q.Filters = []r.Filter{c.filter}
		got, e := Ask(s, "two", d, q)
		if e != nil {
			t.Fatal(name, e)
		}
		Same(t, name, Texts(got.Rows), c.want)
	}
	// Without a dimension the dataset is one row, and none when there is nothing to make it of.
	one := d
	one.ID, one.Columns, one.Filters = "whole", d.Columns[2:], nil
	s = w.Source(one)
	if got, e = Ask(s, "all", one, Query(one, "*")); e != nil || len(got.Rows) != 1 || Text(got.Rows[0][0]) != "8" {
		t.Fatalf("one group: %v (%v)", Texts(got.Rows), e)
	}
	w.Rights["none"] = direct.Rights{Companies: []string{"7777"}}
	if got, e = Ask(s, "none", one, Query(one, "7777")); e != nil || len(got.Rows) != 0 || Text(got.Totals["pieces"]) != "0" || Text(got.Totals["amount"]) != None {
		t.Fatalf("no group: %v %v (%v)", Texts(got.Rows), got.Totals, e)
	}
	// What a sum would hide: a row without the value it needs, and digits beyond the scale that add up to none.
	hidden := d
	hidden.ID, hidden.Columns = "hidden", slices.Clone(d.Columns)
	hidden.Columns[6].Nullable, hidden.Filters = false, nil
	s = w.Source(hidden)
	if _, e = Ask(s, "two", hidden, Query(hidden, "1000", "1100")); !errors.Is(e, r.ErrIntegrity) || len(w.Fails) != 1 || w.Fails[0].Column != "amount" || w.Fails[0].Code != direct.CodeValueMisfit {
		t.Fatalf("a hidden absence: %v %+v", e, w.Fails)
	}
	w.Create("halves", []Field{{"warehouse", "code", true}, {"v", "number", false}}, [][]string{{"1000", "0.5"}, {"1000", "0.5"}})
	halves := direct.Definition{ID: "halves", Name: "halves", Relation: w.Rel("halves"), Timezone: "Asia/Shanghai", Scope: "warehouse", Grouped: true, Columns: []direct.Column{{ID: "v", Label: "v", Role: "metric", Type: "integer", Fold: "sum", Source: "v", Aggregation: "sum"}}}
	s = w.Source(halves)
	if _, e = Ask(s, "two", halves, Query(halves, "1000")); !errors.Is(e, r.ErrIntegrity) || w.Fails[len(w.Fails)-1].Column != "v" {
		t.Fatalf("hidden digits: %v %+v", e, w.Fails)
	}
}

// The business date: the rows of a day or up to it, of a date, of an instant and of a wall clock, on the dataset's calendar, and across the
// night its clocks are set back.
func businessDate(w *World) {
	t := w.T
	// The instants are written in UTC; wall is the clock of New York.
	w.Create("moves", []Field{{"warehouse", "text", false}, {"id", "text", false}, {"day", "date", true}, {"at", "instant", true}, {"wall", "clock", true}}, [][]string{
		{"1000", "a", "2026-10-31", "2026-10-31T03:59:59Z", "2026-10-30T23:59:59"},
		{"1000", "b", "2026-10-31", "2026-10-31T04:00:00Z", "2026-10-31T00:00:00"},
		{"1000", "c", "2026-11-01", "2026-11-01T03:59:59Z", "2026-10-31T23:59:59"},
		{"1000", "d", "2026-11-01", "2026-11-01T04:00:00Z", "2026-11-01T00:00:00"}, // the day the clocks are set back: 25 hours
		{"1000", "e", "2026-11-01", "2026-11-01T06:30:00Z", "2026-11-01T01:30:00"},
		{"1000", "f", "2026-11-02", "2026-11-02T04:59:59Z", "2026-11-01T23:59:59"},
		{"1000", "g", "2026-11-02", "2026-11-02T05:00:00Z", "2026-11-02T00:00:00"},
		{"1000", "h", None, None, None},
	})
	base := direct.Definition{ID: "moves", Name: "moves", Relation: w.Rel("moves"), Timezone: "America/New_York", Scope: "warehouse", Columns: []direct.Column{
		{ID: "id", Label: "id", Role: "dimension", Type: "string", Source: "id"},
		{ID: "n", Label: "n", Role: "metric", Type: "integer", Fold: "count", Aggregation: "sum"},
	}, Grouped: true}
	for _, c := range []struct {
		as   direct.AsOf
		want map[string]string // by date
	}{
		{direct.AsOf{Column: "day", Match: "on"}, map[string]string{"2026-10-31": "ab", "2026-11-01": "cde", "2026-11-02": "fg", "2026-12-24": ""}},
		{direct.AsOf{Column: "day", Match: "up_to"}, map[string]string{"2026-10-31": "ab", "2026-11-01": "abcde", "2026-12-24": "abcdefg", "2026-10-30": ""}},
		{direct.AsOf{Column: "at", Match: "on"}, map[string]string{"2026-10-31": "bc", "2026-11-01": "def", "2026-11-02": "g", "2026-10-30": "a"}},
		{direct.AsOf{Column: "at", Match: "up_to"}, map[string]string{"2026-10-31": "abc", "2026-11-01": "abcdef", "2026-12-24": "abcdefg"}},
		{direct.AsOf{Column: "wall", Match: "on", Clock: "local"}, map[string]string{"2026-10-31": "bc", "2026-11-01": "def", "2026-11-02": "g", "2026-10-30": "a"}},
		{direct.AsOf{Column: "wall", Match: "up_to", Clock: "local"}, map[string]string{"2026-10-31": "abc", "2026-11-01": "abcdef"}},
		{direct.AsOf{Column: "wall", Match: "on", Clock: "utc"}, map[string]string{"2026-10-31": "cde", "2026-10-30": "ab", "2026-11-01": "fg"}},
	} {
		d := base
		d.AsOf = &c.as
		s := w.Source(d)
		for day, want := range c.want {
			q := Query(d, "*")
			q.AsOf = day
			got, e := Ask(s, "all", d, q)
			if e != nil {
				t.Fatal(c.as, day, e)
			}
			have := ""
			for _, row := range got.Rows {
				have += Text(row[0])
			}
			if have != want {
				t.Errorf("%+v on %s: %q, want %q", c.as, day, have, want)
			}
		}
	}
	// Without a business date only today can be asked for, on the dataset's calendar and not on the server's.
	s := w.Source(base)
	for day, ok := range map[string]bool{"2026-12-23": true, "2026-12-24": false, "2026-12-22": false} { // 04:00 UTC is still the 23rd in New York
		q := Query(base, "*")
		q.AsOf = day
		if _, e := Ask(s, "all", base, q); ok != (e == nil) || !ok && !errors.Is(e, r.ErrUnsupported) {
			t.Errorf("no business date, asked for %s: %v", day, e)
		}
	}
}

// The company directory lists what a person may ask for, by the names of the source, and never more than the binding.
func directory(w *World) {
	t := w.T
	w.Create("warehouses", []Field{{"code", "code", false}, {"title", "text", true}}, [][]string{{"1000", "上海一号仓"}, {"1100", "广州仓"}, {"1200", None}, {"*", "所有"}, {"bad\nid", "坏"}})
	w.Create("stock", []Field{{"warehouse", "code", false}, {"qty", "int", false}}, nil)
	d := direct.Definition{ID: "stock", Name: "stock", Relation: w.Rel("stock"), Timezone: "Asia/Shanghai", Scope: "warehouse", Columns: []direct.Column{{ID: "qty", Label: "q", Role: "metric", Type: "integer", Source: "qty"}}}
	w.Configure = func(o *direct.Options) {
		o.Companies = &direct.DirectoryOptions{Relation: w.Rel("warehouses"), ID: "code", Name: "title"}
	}
	s := w.Source(d)
	w.Rights["one"] = direct.Rights{Companies: []string{"1100", "9999"}}
	list := func(subject string) string {
		l, e := s.ListCompanies(context.Background(), ContextOf(subject))
		if e != nil {
			return e.Error()
		}
		if e = r.ValidateCompanyList(l); e != nil {
			t.Fatal(e)
		}
		out := []string{}
		for _, c := range l.Companies {
			out = append(out, c.ID+"="+c.Name)
		}
		return strings.Join(out, ",") + fmt.Sprint(" partial ", l.Partial)
	}
	if got := list("one"); got != "1100=广州仓,9999=9999 partial false" {
		t.Error(got)
	}
	if got := list("all"); got != "*=全部,1000=上海一号仓,1100=广州仓,1200=1200 partial true" {
		t.Error(got)
	}
	if got := list("nobody"); got != r.ErrDenied.Error() && !strings.Contains(got, r.ErrDenied.Error()) {
		t.Error(got)
	}
	w.Exec("DROP TABLE S.warehouses")
	if got := list("one"); got != "1100=1100,9999=9999 partial false" {
		t.Error("without the names:", got)
	}
}

// The checker of the source protocol, which holds every source product to the platform's rules, finds nothing wrong with a direct source put
// behind the protocol.
func checker(w *World) {
	t := w.T
	d := w.Shipments()
	s := w.Source(d)
	w.Rights["ada"] = direct.Rights{Companies: []string{"1000", "1100"}}
	token := r.NewID() + r.NewID()
	srv := httptest.NewTLSServer(sourcetest.New(s, sourcetest.Options{Token: token}))
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	// The checker's clock is the machine's.
	w.Now = time.Now()
	q := Query(d, "1000", "1100")
	q.AsOf = w.Now.In(time.FixedZone("", 8*3600)).Format("2006-01-02")
	passed := 0
	for _, x := range conformance.Run(context.Background(), conformance.Target{Config: httpsource.Config{BaseURL: srv.URL, RootCAs: pool, Token: token}, Context: ContextOf("ada"), Query: q, Companies: true, KeptResults: true}) {
		if !x.Pass && !x.Skip {
			t.Error(x.Line())
		}
		if x.Pass {
			passed++
		}
	}
	if passed < 20 {
		t.Errorf("only %d rules were checked", passed)
	}
	b, _ := json.Marshal(d.Dataset("1"))
	if strings.Contains(string(b), "warehouse") || strings.Contains(string(b), w.Schema) {
		t.Error("the catalogue says where the data is:", string(b))
	}
}

// alike asks both sources and compares everything the reader gets, or the refusal.
func alike(t *testing.T, what string, database, inHand *direct.Source, subject string, d direct.Definition, q r.QuerySpec) {
	t.Helper()
	a, ea := Ask(database, subject, d, q)
	b, eb := Ask(inHand, subject, d, q)
	if (ea == nil) != (eb == nil) || ea != nil && (errors.Is(ea, r.ErrIntegrity) != errors.Is(eb, r.ErrIntegrity)) {
		t.Errorf("%s: the database %v, the rows in hand %v", what, ea, eb)
		return
	}
	Same(t, what, Texts(b.Rows), Texts(a.Rows))
	ta, _ := json.Marshal(a.Totals)
	tb, _ := json.Marshal(b.Totals)
	if string(ta) != string(tb) {
		t.Errorf("%s: totals %s, want %s", what, tb, ta)
	}
}

// rowsInHand holds direct.Select to the statement: every operator of every column of the business table, the
// grouped dataset, the business date on each side of a clock change, and the values that do not fit.
func rowsInHand(w *World) {
	t := w.T
	d := w.Shipments()
	w.Rights["two"] = direct.Rights{Companies: []string{"1000", "1100"}}
	grouped := direct.Definition{ID: "by-state", Name: "by-state", Relation: d.Relation, Timezone: d.Timezone, Scope: "warehouse", Grouped: true, Columns: []direct.Column{
		{ID: "state", Label: "s", Role: "dimension", Type: "string", Source: "state"},
		{ID: "paid", Label: "p", Role: "dimension", Type: "boolean", Source: "paid", Nullable: true},
		{ID: "orders", Label: "o", Role: "metric", Type: "integer", Fold: "count", Aggregation: "sum"},
		{ID: "dated", Label: "d", Role: "metric", Type: "integer", Fold: "count", Source: "ship_date", Aggregation: "sum"},
		{ID: "quantity", Label: "q", Role: "metric", Type: "decimal", Scale: 6, Fold: "sum", Source: "quantity", Aggregation: "sum"},
		{ID: "amount", Label: "a", Role: "metric", Type: "decimal", Scale: 2, Fold: "sum", Source: "amount", Nullable: true, Aggregation: "sum"},
	}, Filters: []r.FilterSpec{{Field: "state", Operators: []string{"eq", "ne"}}, {Field: "paid", Operators: []string{"null", "not_null", "ne"}}, {Field: "orders", Operators: []string{"ge", "eq"}}, {Field: "quantity", Operators: []string{"gt", "between"}}, {Field: "amount", Operators: []string{"null", "lt", "in"}}}}
	database := w.Source(d, grouped)
	hand := w.InHand(database, d, grouped)
	values := map[string][]string{"order_no": {"SO", "SO-001", "%", "Ä"}, "customer": {"77", "-5", "7"}, "door": {"6f2b1f0a-0000-4000-8000-000000000001"}, "state": {"shipped", "ship"}, "paid": {"true", "false"}, "grade": {"A1", "A1  ", "B"},
		"ship_date": {"2026-12-24", "2026-12-23"}, "created": {"2026-12-24T04:00:00Z", "2026-12-23T16:00:00Z"}, "picked": {"2026-12-24T03:00:00Z", "2026-12-24T16:00:00Z"}, "pieces": {"1", "-7"}, "quantity": {"1.000000", "12.500000"}, "amount": {"0.01", "100.10", "0.00"}, "price": {"2.0000"},
		"orders": {"1", "2"}}
	n := 0
	for _, d := range []direct.Definition{d, grouped} {
		alike(t, d.ID, database, hand, "all", d, Query(d, "*"))
		alike(t, d.ID+" of two", database, hand, "two", d, Query(d, "1000", "1100"))
		for _, spec := range d.Filters {
			for _, op := range spec.Operators {
				asked := values[spec.Field]
				switch {
				case r.TakesNoValue(op):
					asked = []string{""}
				case op == r.OpIn:
					v, _ := json.Marshal(asked)
					asked = []string{string(v)}
				case op == r.OpBetween:
					v, _ := json.Marshal([]string{asked[0], asked[0]})
					asked = []string{string(v)}
				}
				for _, v := range asked {
					q := Query(d, "*")
					q.Filters = []r.Filter{{Field: spec.Field, Operator: op, Value: v}}
					alike(t, fmt.Sprintf("%s: %s %s %s", d.ID, spec.Field, op, v), database, hand, "all", d, q)
					n++
				}
			}
		}
	}
	if n < 180 {
		t.Fatalf("only %d filters were asked", n)
	}

	newYork, e := time.LoadLocation("America/New_York")
	if e != nil {
		t.Fatal(e)
	}
	moves := [][]string{}
	for i, v := range []string{"2026-10-31T03:59:59Z", "2026-10-31T04:00:00.5Z", "2026-11-01T03:59:59.999999Z", "2026-11-01T04:00:00Z", "2026-11-01T06:30:00Z", "2026-11-02T04:59:59Z", "2026-11-02T05:00:00Z"} {
		at, _ := time.Parse(time.RFC3339, v)
		wall := at.In(newYork)
		moves = append(moves, []string{"1000", fmt.Sprint(i), wall.Format("2006-01-02"), v, wall.Format("2006-01-02T15:04:05.000000"), "0.5"})
	}
	moves = append(moves, []string{"1000", "none", None, None, None, None})
	// The hour the clocks skip in spring, and the edges of the hour they show twice in autumn. A group is of an instant: the skipped 02:30
	// and 03:30 are one.
	for i, wall := range []string{"2026-03-08T01:59:59", "2026-03-08T02:00:00", "2026-03-08T02:30:00", "2026-03-08T02:59:59", "2026-03-08T03:00:00", "2026-03-08T03:30:00", "2026-11-01T00:59:59", "2026-11-01T01:00:00", "2026-11-01T01:59:59", "2026-11-01T02:00:00"} {
		moves = append(moves, []string{"1000", fmt.Sprint("w", i), None, None, wall, None})
	}
	w.Create("moves", []Field{{"warehouse", "text", false}, {"id", "text", false}, {"day", "date", true}, {"at", "instant", true}, {"wall", "clock", true}, {"v", "number", true}}, moves)
	base := direct.Definition{Name: "moves", Relation: w.Rel("moves"), Timezone: "America/New_York", Scope: "warehouse", Columns: []direct.Column{
		{ID: "id", Label: "id", Role: "dimension", Type: "string", Source: "id"},
		{ID: "at", Label: "at", Role: "dimension", Type: "datetime", Source: "at", Nullable: true, CutFraction: true},
		{ID: "wall", Label: "wall", Role: "dimension", Type: "datetime", Source: "wall", Nullable: true, CutFraction: true, Clock: "local"},
	}}
	list := []direct.Definition{}
	for i, a := range []direct.AsOf{{Column: "day", Match: "on"}, {Column: "day", Match: "up_to"}, {Column: "at", Match: "on"}, {Column: "at", Match: "up_to"}, {Column: "wall", Match: "on", Clock: "local"}, {Column: "wall", Match: "up_to", Clock: "utc"}, {Column: "wall", Match: "on", Clock: "utc"}} {
		x := base
		x.ID, x.AsOf = fmt.Sprintf("moves-%d", i), &a
		list = append(list, x)
	}
	// What does not fit fails both: a fraction that is not cut, and halves of a whole-number sum that add up.
	fraction := base
	fraction.ID, fraction.AsOf, fraction.Columns = "fraction", &direct.AsOf{Column: "at", Match: "up_to"}, slices.Clone(base.Columns[:2])
	fraction.Columns[1].CutFraction = false
	halves := base
	halves.ID, halves.AsOf, halves.Grouped = "halves", &direct.AsOf{Column: "day", Match: "on"}, true
	halves.Columns = []direct.Column{{ID: "v", Label: "v", Role: "metric", Type: "integer", Fold: "sum", Source: "v", Nullable: true, Aggregation: "sum"}}
	seconds := base
	seconds.ID, seconds.AsOf, seconds.Grouped = "seconds", &direct.AsOf{Column: "at", Match: "up_to"}, true
	seconds.Columns = []direct.Column{base.Columns[2], {ID: "n", Label: "n", Role: "metric", Type: "integer", Fold: "count", Aggregation: "sum"}}
	list = append(list, fraction, halves, seconds)
	database = w.Source(list...)
	hand = w.InHand(database, list...)
	for _, d := range list {
		for _, day := range []string{"2026-03-07", "2026-03-08", "2026-10-30", "2026-10-31", "2026-11-01", "2026-11-02", "2026-12-24"} {
			q := Query(d, "*")
			q.AsOf = day
			alike(t, d.ID+" on "+day, database, hand, "all", d, q)
		}
	}
}

// large: a read of more rows than any dataset has, of a definition that declares them (S29-C): every row in the platform's order, the exact
// totals, the pages of the large kind; one row more than declared, or none declared, and there is no read.
func large(w *World) {
	t := w.T
	const n = 2345
	rows, want, cents := [][]string{}, make([]string, n), 0
	for k := range n {
		i := k * 1009 % n // each once, in no order a database would find
		amount := (i%700 - 100) * 7
		rows = append(rows, []string{fmt.Sprint(1000 + i%2*100), fmt.Sprintf("L-%05d", i), money(amount)})
		want[i] = fmt.Sprintf("L-%05d|%s", i, money(amount))
		cents += amount
	}
	w.Create("lines", []Field{{"warehouse", "code", true}, {"line_no", "text", false}, {"amount", "money", true}}, rows)
	d := direct.Definition{ID: "lines", Name: "明细", Relation: w.Rel("lines"), Timezone: "Asia/Shanghai", Scope: "warehouse", MaxRows: 3000,
		Columns: []direct.Column{{ID: "line_no", Label: "行号", Role: "dimension", Type: "string", Source: "line_no"}, {ID: "amount", Label: "金额", Role: "metric", Type: "decimal", Scale: 2, Source: "amount", Aggregation: "sum"}},
		Filters: []r.FilterSpec{{Field: "line_no", Operators: []string{r.OpPrefix}}}, Sorts: []r.SortSpec{{Field: "line_no", Directions: []string{"asc", "desc"}}}}
	if v := d.Dataset("1"); v.MaxRows != 3000 {
		t.Fatalf("the catalogue says %d rows", v.MaxRows)
	}
	s := w.Source(d)
	got, e := Ask(s, "all", d, Query(d, "*"))
	if e != nil {
		t.Fatal(e)
	}
	Same(t, "every row", Texts(got.Rows), want)
	if v := Text(got.Totals["amount"]); v != money(cents) {
		t.Errorf("the total is %s, want %s", v, money(cents))
	}
	ctx := context.Background()
	if held, e := w.Reads.HeldRows(ctx, ContextOf("all").Owner.Identity); e != nil || held != n {
		t.Errorf("%d rows are held (%v)", held, e)
	}
	// Another server has the read from the store, a part at a time; a page ends with its part.
	other := w.Source(d)
	for at, size := range map[string]int{"": 1000, "1": 999, "999": 1, "1500": 500, "2000": 345} {
		page, e := other.ReadPage(ctx, ContextOf("all"), got.Read, at, r.LargePageSize)
		first := 0
		_, _ = fmt.Sscan(at, &first)
		if e != nil || len(page.Rows) != size || !slices.Equal(Texts(page.Rows), want[first:first+size]) || (page.NextCursor == "") != (first+size == n) {
			t.Errorf("from %q: %d rows, then %q (%v)", at, len(page.Rows), page.NextCursor, e)
		}
	}
	for _, at := range []string{"2345", "-1", "01", "x"} {
		if _, e = other.ReadPage(ctx, ContextOf("all"), got.Read, at, 10); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("from %q: %v", at, e)
		}
	}
	// Whose a row is, and the filters, are as in every read; and what is small is a small read.
	w.Rights["site"] = direct.Rights{Companies: []string{"1100"}}
	some, e := Ask(s, "site", d, Query(d, "1100"))
	if e != nil || len(some.Rows) != n/2 || Text(some.Rows[0][0]) != "L-00001" {
		t.Errorf("one warehouse: %d rows (%v)", len(some.Rows), e)
	}
	q := Query(d, "*")
	q.Filters, q.Sort = []r.Filter{{Field: "line_no", Operator: r.OpPrefix, Value: "L-00"}}, []r.Sort{{Field: "line_no", Direction: "desc"}}
	before, _ := w.Reads.HeldRows(ctx, ContextOf("all").Owner.Identity)
	if some, e = Ask(s, "all", d, r.Normalize(q)); e != nil || len(some.Rows) != 1000 || Text(some.Rows[0][0]) != "L-00999" {
		t.Errorf("a thousand of them: %d rows (%v)", len(some.Rows), e)
	}
	if after, _ := w.Reads.HeldRows(ctx, ContextOf("all").Owner.Identity); after != before {
		t.Errorf("a small answer of a large dataset is held in parts: %d rows", after-before)
	}
	w.Fails = nil
	for _, most := range []int{0, n - 1} {
		d.MaxRows = most
		if _, e = Ask(w.Source(d), "all", d, Query(d, "*")); !errors.Is(e, r.ErrBudget) {
			t.Errorf("at most %d rows: %v", most, e)
		}
	}
	if len(w.Fails) != 2 || w.Fails[0].Code != direct.CodeTooManyRows || w.Fails[1].Code != direct.CodeTooManyRows {
		t.Errorf("the operator is told %+v", w.Fails)
	}
	d.MaxRows = n
	if got, e = Ask(w.Source(d), "all", d, Query(d, "*")); e != nil || len(got.Rows) != n {
		t.Errorf("exactly as many as declared: %d rows (%v)", len(got.Rows), e)
	}
}

func money(cents int) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	return fmt.Sprintf("%s%d.%02d", sign, cents/100, cents%100)
}
