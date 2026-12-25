package direct_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"idp.local/reporting/adapters/direct"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/memory"
)

func stock() direct.Definition {
	return direct.Definition{ID: "stock", Name: "库存", Relation: direct.Relation{Schema: "wms", Name: "stock"}, Timezone: "Asia/Shanghai", Scope: "warehouse", Columns: []direct.Column{
		{ID: "item", Label: "物料", Role: "dimension", Type: "string", Source: "item"},
		{ID: "qty", Label: "数量", Role: "metric", Type: "decimal", Scale: 3, Unit: "kg", Source: "qty", Aggregation: "sum"},
		{ID: "price", Label: "单价", Role: "metric", Type: "decimal", Scale: 2, Currency: "CNY", Source: "price"},
	}, Filters: []r.FilterSpec{{Field: "item", Operators: []string{"eq", "in"}, Values: []string{"a", "b"}}}, Sorts: []r.SortSpec{{Field: "qty", Directions: []string{"desc"}}}}
}

func codes(d direct.Definition) string {
	out := []string{}
	for _, p := range d.Check() {
		out = append(out, p.Error())
	}
	return strings.Join(out, "; ")
}

// What is wrong with a definition is said by the field and a code, all at once, and a definition with nothing wrong is a dataset the
// platform can run.
func TestADefinitionSaysWhatIsWrongWithIt(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*direct.Definition)
		want   string
	}{
		"nothing":             {func(*direct.Definition) {}, ""},
		"no scope":            {func(d *direct.Definition) { d.Scope = "" }, ""},
		"a query":             {func(d *direct.Definition) { d.Relation = direct.Relation{Query: "stock-now"} }, ""},
		"an id with a space":  {func(d *direct.Definition) { d.ID = "my stock" }, "id: INVALID_ID"},
		"an id too long":      {func(d *direct.Definition) { d.ID = strings.Repeat("x", 65) }, "id: INVALID_ID"},
		"no name":             {func(d *direct.Definition) { d.Name = " " }, "name: INVALID_TEXT"},
		"a name on two lines": {func(d *direct.Definition) { d.Name = "a\nb" }, "name: INVALID_TEXT"},
		"no relation":         {func(d *direct.Definition) { d.Relation = direct.Relation{} }, "relation: INVALID_RELATION"},
		"two relations":       {func(d *direct.Definition) { d.Relation.Query = "x" }, "relation: INVALID_RELATION"},
		"half a relation":     {func(d *direct.Definition) { d.Relation.Schema = "" }, "relation: INVALID_RELATION"},
		"a zone of nowhere":   {func(d *direct.Definition) { d.Timezone = "Mars/Olympus" }, "timezone: INVALID_TIMEZONE"},
		"the server's zone":   {func(d *direct.Definition) { d.Timezone = "Local" }, "timezone: INVALID_TIMEZONE"},
		"no zone":             {func(d *direct.Definition) { d.Timezone = "" }, "timezone: INVALID_TIMEZONE"},
		"a scope of blanks":   {func(d *direct.Definition) { d.Scope = " x" }, "scope: INVALID_SOURCE_NAME"},
		"a wrong match":       {func(d *direct.Definition) { d.AsOf = &direct.AsOf{Column: "day", Match: "since"} }, "as_of.match: INVALID_MATCH"},
		"a wrong clock":       {func(d *direct.Definition) { d.AsOf = &direct.AsOf{Column: "", Match: "on", Clock: "here"} }, "as_of.column: INVALID_SOURCE_NAME; as_of.clock: INVALID_CLOCK"},
		"no column":           {func(d *direct.Definition) { d.Columns = nil }, "columns: INVALID_COLUMN_COUNT"},
		"more rows":           {func(d *direct.Definition) { d.MaxRows = 1001 }, ""},
		"the most rows":       {func(d *direct.Definition) { d.MaxRows = 100_000 }, ""},
		"no more than any":    {func(d *direct.Definition) { d.MaxRows = 1000 }, "max_rows: INVALID_MAX_ROWS"},
		"fewer than none":     {func(d *direct.Definition) { d.MaxRows = -1 }, "max_rows: INVALID_MAX_ROWS"},
		"too many rows":       {func(d *direct.Definition) { d.MaxRows = 100_001 }, "max_rows: INVALID_MAX_ROWS"},
		"too many cells": {func(d *direct.Definition) {
			d.MaxRows = 100_000
			for i := range 18 {
				d.Columns = append(d.Columns, direct.Column{ID: fmt.Sprint("m", i), Label: "m", Role: "metric", Type: "integer", Source: "m"})
			}
		}, "max_rows: INVALID_MAX_ROWS"},
		"the metrics first":  {func(d *direct.Definition) { d.Columns[0], d.Columns[1] = d.Columns[1], d.Columns[0] }, "columns[1].role (item): DIMENSIONS_FIRST"},
		"a role of none":     {func(d *direct.Definition) { d.Columns[0].Role = "" }, "columns[0].role (item): INVALID_ROLE"},
		"an id twice":        {func(d *direct.Definition) { d.Columns[2].ID = "qty" }, "columns[2].id (qty): DUPLICATE_ID"},
		"a type of none":     {func(d *direct.Definition) { d.Columns[2].Type = "money" }, "columns[2].type (price): INVALID_TYPE"},
		"a scale on a text":  {func(d *direct.Definition) { d.Columns[0].Scale = 1 }, "columns[0].type (item): INVALID_TYPE"},
		"a scale too far":    {func(d *direct.Definition) { d.Columns[1].Scale = 19 }, "columns[1].type (qty): INVALID_TYPE"},
		"a clock on a text":  {func(d *direct.Definition) { d.Columns[0].Clock = "utc" }, "columns[0].clock (item): INVALID_CLOCK"},
		"a cut on a text":    {func(d *direct.Definition) { d.Columns[0].CutFraction = true }, "columns[0].cut_fraction (item): INVALID_CUT_FRACTION"},
		"a dimension summed": {func(d *direct.Definition) { d.Columns[0].Aggregation = "sum" }, "columns[0].aggregation (item): INVALID_AGGREGATION"},
		"a text summed": {func(d *direct.Definition) {
			d.Columns[2].Type, d.Columns[2].Scale, d.Columns[2].Aggregation = "string", 0, "sum"
		}, "columns[2].aggregation (price): INVALID_AGGREGATION"},
		"an average":                {func(d *direct.Definition) { d.Columns[2].Aggregation = "avg" }, "columns[2].aggregation (price): INVALID_AGGREGATION"},
		"a fold of single rows":     {func(d *direct.Definition) { d.Columns[1].Fold = "sum" }, "columns[1].fold (qty): INVALID_FOLD"},
		"groups without a fold":     {func(d *direct.Definition) { d.Grouped = true }, "columns[1].fold (qty): INVALID_FOLD; columns[2].fold (price): INVALID_FOLD"},
		"a count that is a decimal": {func(d *direct.Definition) { d.Grouped, d.Columns[1].Fold, d.Columns[2].Fold = true, "count", "sum" }, "columns[1].fold (qty): INVALID_FOLD"},
		"no source":                 {func(d *direct.Definition) { d.Columns[0].Source = "" }, "columns[0].source (item): INVALID_SOURCE_NAME"},
		"no label":                  {func(d *direct.Definition) { d.Columns[0].Label = "" }, "columns[0].label (item): INVALID_TEXT"},
		"a unit too long":           {func(d *direct.Definition) { d.Columns[1].Unit = strings.Repeat("k", 33) }, "columns[1].unit (qty): INVALID_TEXT"},
		"a filter of no column":     {func(d *direct.Definition) { d.Filters[0].Field = "nope" }, "filters: INVALID_FILTERS_OR_SORTS"},
		"a filter that cannot be":   {func(d *direct.Definition) { d.Filters[0].Operators = []string{"null"} }, "filters: INVALID_FILTERS_OR_SORTS"},
		"a sort of no direction":    {func(d *direct.Definition) { d.Sorts[0].Directions = nil }, "filters: INVALID_FILTERS_OR_SORTS"},
		"a required filter":         {func(d *direct.Definition) { d.Filters[0].Required = true }, ""},
		"a required list": {func(d *direct.Definition) {
			d.Filters[0].Required, d.Filters[0].Operators, d.Filters[0].Values = true, []string{"in"}, nil
		}, ""},
	} {
		d := stock()
		c.change(&d)
		if got := codes(d); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	// Every type can stand behind a required filter of every operator that fits it.
	for _, typ := range []string{"string", "date", "datetime", "boolean", "integer", "decimal"} {
		for _, op := range r.FilterOperators {
			c := direct.Column{ID: "c", Label: "c", Role: "dimension", Type: typ, Source: "c", Nullable: true}
			if typ == "decimal" {
				c.Scale = 2
			}
			if !r.OperatorFits(op, r.Column{Type: typ, Nullable: true}) {
				continue
			}
			d := direct.Definition{ID: "d", Name: "d", Relation: direct.Relation{Schema: "s", Name: "t"}, Timezone: "UTC", Columns: []direct.Column{c}, Filters: []r.FilterSpec{{Field: "c", Operators: []string{op}, Required: true}}}
			if got := codes(d); got != "" {
				t.Errorf("a required %s of a %s: %s", op, typ, got)
			}
		}
	}
}

// The catalogue says of a metric that is no sum that it may have no value: its total has none. It says nothing of where the data is.
func TestThePublishedDataset(t *testing.T) {
	d := stock()
	ds := d.Dataset("3")
	b, _ := json.Marshal(ds)
	const want = `{"dataset":{"id":"stock","version":"3"},"columns":[{"id":"item","label":"物料","type":"string"},{"id":"qty","label":"数量","type":"decimal","scale":3,"unit":"kg","aggregation":"sum"},{"id":"price","label":"单价","type":"decimal","scale":2,"currency":"CNY","nullable":true}],` +
		`"metrics":[{"id":"qty","version":"3"},{"id":"price","version":"3"}],"dimensions":["item"],"timezone":"Asia/Shanghai","filters":[{"field":"item","operators":["eq","in"],"values":["a","b"]}],"sorts":[{"field":"qty","directions":["desc"]}]}`
	if string(b) != want {
		t.Errorf("the entry:\n%s\nwant\n%s", b, want)
	}
	// What the platform keeps for a year is authorized by the digest of the definition it was read by. This number changes only when a
	// definition is read differently, which ends every kept result of every direct source.
	if got := d.Digest(); got != goldenDigest {
		t.Errorf("the digest of a definition is %s, was %s", got, goldenDigest)
	}
}

const goldenDigest = "fdde75bb7c46e78808c93a3f834318059ef66a7b8701b98d3a3c5d963b93fe48"

// fake is a backend that answers what it is told, and remembers what it was asked.
type fake struct {
	rows  direct.Rows
	err   error
	plans []direct.Plan
}

func (f *fake) Check(context.Context) error { return f.err }
func (f *fake) Describe(context.Context, direct.Relation, []string) ([]direct.SourceColumn, error) {
	return nil, f.err
}
func (f *fake) Relations(context.Context) ([]direct.SourceRelation, error) { return nil, f.err }
func (f *fake) Read(_ context.Context, p direct.Plan) (direct.Rows, error) {
	f.plans = append(f.plans, p)
	return f.rows, f.err
}
func (f *fake) Close() {}

func text(s string) *string { return &s }

// table answers rows whose first text is the scope.
func table(rows ...string) direct.Rows {
	out := direct.Rows{Rows: [][]*string{}, At: time.Date(2026, 12, 24, 3, 59, 58, 900e6, time.UTC)}
	for _, line := range rows {
		v := strings.Split(line, "|")
		var row []*string
		for _, x := range v[1:] {
			if x == "∅" {
				row = append(row, nil)
			} else {
				row = append(row, text(x))
			}
		}
		out.Rows = append(out.Rows, row)
		if v[0] == "∅" {
			out.Scopes = append(out.Scopes, nil)
		} else {
			out.Scopes = append(out.Scopes, text(v[0]))
		}
	}
	return out
}

type versions []direct.Published

func (v *versions) Published(context.Context, string, string) ([]direct.Published, error) {
	return *v, nil
}

type stage struct {
	*direct.Source
	backend *fake
	store   *memory.Store
	now     time.Time
	rights  map[string]direct.Rights
	list    versions
	fails   []direct.Failure
}

func newStage(t *testing.T) *stage {
	t.Helper()
	x := &stage{backend: &fake{rows: table("1000|a|1.5|2.00", "1100|b|2.25|∅")}, now: time.Date(2026, 12, 24, 4, 0, 0, 0, time.UTC), list: versions{{Version: "1", Definition: stock()}}}
	d := stock()
	d.Columns[2].Nullable = true
	x.list[0].Definition = d
	x.rights = map[string]direct.Rights{"ada": {Companies: []string{"1000", "1100"}}, "bob": {Companies: []string{"1000"}}, "root": {All: true}}
	x.store = memory.New(func() time.Time { return x.now })
	x.Source = direct.New(x.backend, []string{"wms"}, nil, nil, nil)
	if e := x.UsePlatform(x.platform()); e != nil {
		t.Fatal(e)
	}
	return x
}

func (x *stage) platform() direct.Platform {
	return direct.Platform{SourceTenant: "main", Reads: x.store, Datasets: &x.list, Now: func() time.Time { return x.now }, Report: func(f direct.Failure) { x.fails = append(x.fails, f) },
		Rights: func(o r.Owner) (direct.Rights, bool) { v, ok := x.rights[o.Subject]; return v, ok }}
}

func as(subject string) r.SourceContext {
	return r.SourceContext{Owner: r.Owner{Identity: r.Identity{Tenant: "t", Issuer: "https://i", Subject: subject}, Integration: "wms"}, SourceTenant: "main"}
}

func (x *stage) query(companies ...string) r.QuerySpec {
	ds := x.list[0].Definition.Dataset(x.list[0].Version)
	return r.Normalize(r.QuerySpec{SchemaVersion: "1.0", Integration: "wms", Dataset: ds.Ref, Companies: companies, Metrics: ds.Metrics, Dimensions: ds.Dimensions, AsOf: "2026-12-24", Timezone: ds.Timezone, Page: r.PageSpec{Limit: 50}})
}

func (x *stage) prepare(subject string, q r.QuerySpec) (r.PreparedRead, error) {
	return x.PrepareRead(context.Background(), as(subject), q, r.QueryHash(q))
}

// A read is what it was when it was made: the rows, the totals and the time come from the platform's store, for the person it was made for,
// until it expires.
func TestAReadIsFrozen(t *testing.T) {
	x := newStage(t)
	ctx := context.Background()
	p, e := x.prepare("ada", x.query("1000", "1100"))
	if e != nil {
		t.Fatal(e)
	}
	if p.Watermark != "2026-12-24T03:59:58Z" || !p.ExpiresAt.Equal(x.now.Add(14*time.Minute)) || !p.ScopeExpiresAt.After(x.now.Add(366*24*time.Hour)) || p.Context != as("ada") {
		t.Fatalf("%+v", p)
	}
	x.backend.rows = table("1000|z|9|9")
	fresh := direct.New(x.backend, []string{"wms"}, nil, nil, nil) // another server on the same store
	if e = fresh.UsePlatform(x.platform()); e != nil {
		t.Fatal(e)
	}
	for name, s := range map[string]*direct.Source{"the server that made it": x.Source, "another server": fresh} {
		page, e := s.ReadPage(ctx, as("ada"), p, "", 1)
		if e != nil || len(page.Rows) != 1 || page.NextCursor != "1" || page.Rows[0][0] != r.Text("a") || page.Totals["qty"] != r.Text("3.750") {
			t.Fatalf("%s: %+v %v", name, page, e)
		}
		if page, e = s.ReadPage(ctx, as("ada"), p, "1", 1); e != nil || len(page.Rows) != 1 || page.NextCursor != "" || page.Rows[0][0] != r.Text("b") || page.Totals["qty"] != r.Text("3.750") {
			t.Fatalf("%s: %+v %v", name, page, e)
		}
		if _, ok := page.Totals["price"].Value(); ok || len(page.Totals) != 2 {
			t.Fatalf("%s: a price has a total: %v", name, page.Totals)
		}
		for _, cursor := range []string{"0", "2", "-1", "01", "x", "1 "} {
			if _, e = s.ReadPage(ctx, as("ada"), p, cursor, 1); !errors.Is(e, r.ErrInvalid) {
				t.Errorf("%s: the cursor %q: %v", name, cursor, e)
			}
		}
		if _, e = s.ReadPage(ctx, as("bob"), p, "", 1); !errors.Is(e, r.ErrDenied) {
			t.Errorf("%s: another person: %v", name, e)
		}
		other := p
		other.Context = as("bob")
		if _, e = s.ReadPage(ctx, as("bob"), other, "", 1); !errors.Is(e, r.ErrDenied) {
			t.Errorf("%s: another person who says it is theirs: %v", name, e)
		}
	}
	if len(x.backend.plans) != 1 {
		t.Errorf("the source was read %d times", len(x.backend.plans))
	}
	// Its time over, the rows are gone, and whether the person may see what was made of them is still answered.
	x.now = p.ExpiresAt
	for _, s := range []*direct.Source{x.Source, fresh} {
		if _, e = s.ReadPage(ctx, as("ada"), p, "", 1); !errors.Is(e, r.ErrDenied) {
			t.Error("an expired read:", e)
		}
		if e = s.AuthorizeCurrent(ctx, as("ada"), p); e != nil {
			t.Error("the authority over an expired read:", e)
		}
	}
	if n, e := x.store.ClearReads(ctx); e != nil || n != 1 {
		t.Error("cleared", n, e)
	}
}

// Whom a result may be shown to is asked of the bindings and the datasets in force, at every call.
func TestAuthorityIsAskedNow(t *testing.T) {
	x := newStage(t)
	ctx := context.Background()
	p, e := x.prepare("ada", x.query("1000", "1100"))
	if e != nil {
		t.Fatal(e)
	}
	ask := func() error { return x.AuthorizeCurrent(ctx, as("ada"), p) }
	if e = ask(); e != nil {
		t.Fatal(e)
	}
	published := slices.Clone(x.list)
	for name, change := range map[string]func(){
		"the person has no binding":         func() { delete(x.rights, "ada") },
		"the binding names no company":      func() { x.rights["ada"] = direct.Rights{} },
		"a company was taken away":          func() { x.rights["ada"] = direct.Rights{Companies: []string{"1100"}} },
		"the version was withdrawn":         func() { x.list = versions{} },
		"another version is published only": func() { x.list = versions{{Version: "2", Definition: published[0].Definition}} },
		"the version says something else":   func() { d := stock(); d.Name = "x"; x.list = versions{{Version: "1", Definition: d}} },
	} {
		change()
		if e := ask(); !errors.Is(e, r.ErrDenied) {
			t.Errorf("%s: %v", name, e)
		}
		if _, e := x.ReadPage(ctx, as("ada"), p, "", 50); !errors.Is(e, r.ErrDenied) {
			t.Errorf("%s, a page: %v", name, e)
		}
		x.rights["ada"], x.list = direct.Rights{Companies: []string{"1000", "1100"}}, slices.Clone(published)
		if e := ask(); e != nil {
			t.Fatal(name, "put back:", e)
		}
	}
	x.rights["ada"] = direct.Rights{All: true}
	if e = ask(); e != nil {
		t.Error("more than before:", e)
	}
	for name, change := range map[string]func(*r.PreparedRead){
		"another ref":       func(p *r.PreparedRead) { p.Ref = r.NewID() },
		"more companies":    func(p *r.PreparedRead) { p.Companies = append(slices.Clone(p.Companies), "1200") },
		"another hash":      func(p *r.PreparedRead) { p.QueryHash = r.Digest("x") },
		"another watermark": func(p *r.PreparedRead) { p.Watermark = "2026-12-24T04:00:00Z" },
		"a longer life":     func(p *r.PreparedRead) { p.ScopeExpiresAt = p.ScopeExpiresAt.Add(time.Hour) },
		"no handle":         func(p *r.PreparedRead) { p.ScopeHandle = "" },
		"another product":   func(p *r.PreparedRead) { p.Context.Owner.Integration = "erp" },
	} {
		q := p
		change(&q)
		if e := x.AuthorizeCurrent(ctx, as("ada"), q); !errors.Is(e, r.ErrDenied) {
			t.Errorf("%s: %v", name, e)
		}
	}
	elsewhere := as("ada")
	elsewhere.SourceTenant = "other"
	if _, e = x.DescribeCatalog(ctx, elsewhere); !errors.Is(e, r.ErrDenied) {
		t.Error("another source tenant:", e)
	}
}

// Whose rows a person may ask for, of a dataset that says whose they are and of one that does not.
func TestCompaniesAndEverything(t *testing.T) {
	x := newStage(t)
	open := stock()
	open.ID, open.Scope = "rates", ""
	open.Columns[2].Nullable = true
	x.list = append(x.list, direct.Published{Version: "1", Definition: open})
	ctx := context.Background()
	for subject, want := range map[string]string{"ada": "stock", "root": "stock rates"} {
		list, e := x.DescribeCatalog(ctx, as(subject))
		names := []string{}
		for _, d := range list {
			names = append(names, d.Ref.ID)
		}
		if e != nil || strings.Join(names, " ") != want {
			t.Errorf("%s sees %v (%v)", subject, names, e)
		}
	}
	if _, e := x.DescribeCatalog(ctx, as("nobody")); !errors.Is(e, r.ErrDenied) {
		t.Error("nobody:", e)
	}
	of := func(d direct.Definition, companies ...string) r.QuerySpec {
		q := x.query(companies...)
		q.Dataset.ID = d.ID
		return q
	}
	everything := table("1000|a|1.5|2.00", "∅|b|2.25|∅")
	for _, c := range []struct {
		subject   string
		q         r.QuerySpec
		rows      direct.Rows
		want      error
		scopes    []string
		scopeless bool
	}{
		{"ada", of(stock(), "1000"), table("1000|a|1|1"), nil, []string{"1000"}, false},
		{"ada", of(stock(), "1200"), table(), r.ErrDenied, nil, false},
		{"ada", of(stock(), "1000", "1200"), table(), r.ErrDenied, nil, false},
		{"ada", of(stock(), "*"), everything, r.ErrDenied, nil, false},
		{"ada", of(open, "1000"), everything, r.ErrDenied, nil, false},
		{"root", of(stock(), "1200"), table("1200|a|1|1"), nil, []string{"1200"}, false},
		{"root", of(stock(), "*"), everything, nil, nil, false},
		{"root", of(stock(), "*", "1000"), everything, r.ErrInvalid, nil, false},
		{"root", of(open, "*"), everything, nil, nil, true},
		{"root", of(open, "1000"), everything, r.ErrUnsupported, nil, true},
	} {
		x.backend.plans, x.backend.rows = nil, c.rows
		_, e := x.prepare(c.subject, c.q)
		if c.want == nil && e != nil || c.want != nil && !errors.Is(e, c.want) {
			t.Errorf("%s asks %s for %v: %v, want %v", c.subject, c.q.Dataset.ID, c.q.Companies, e, c.want)
			continue
		}
		if c.want != nil && len(x.backend.plans) != 0 {
			t.Errorf("%s asks %s for %v: the source was read", c.subject, c.q.Dataset.ID, c.q.Companies)
		}
		if c.want == nil && !slices.Equal(x.backend.plans[0].Scopes, c.scopes) {
			t.Errorf("%s asks %s for %v: the plan reads %v", c.subject, c.q.Dataset.ID, c.q.Companies, x.backend.plans[0].Scopes)
		}
	}
}

// What a backend answers is held to the query and to the definition, whatever the statement said.
func TestWhatComesBackIsChecked(t *testing.T) {
	x := newStage(t)
	misfit, wide := table("1000|a|1|1"), table("1000|a|1|1")
	misfit.Misfit = "qty"
	wide.Rows[0] = append(wide.Rows[0], text("x"))
	unscoped := table("1000|a|1|1")
	unscoped.Scopes = nil
	filtered := x.query("1000")
	filtered.Filters = []r.Filter{{Field: "item", Operator: "eq", Value: "a"}}
	many := make([]string, 1001)
	for i := range many {
		many[i] = "1000|a|1|1"
	}
	for name, c := range map[string]struct {
		q            r.QuerySpec
		rows         direct.Rows
		err          error
		want         error
		code, column string
	}{
		"a row of another company":  {x.query("1000"), table("1000|a|1|1", "1100|b|1|1"), nil, r.ErrIntegrity, direct.CodeRowOutside, ""},
		"a row of nobody":           {x.query("1000"), table("∅|a|1|1"), nil, r.ErrIntegrity, direct.CodeRowOutside, ""},
		"rows without their scopes": {x.query("1000"), unscoped, nil, r.ErrIntegrity, direct.CodeRowOutside, ""},
		"a row the filter excludes": {filtered, table("1000|b|1|1"), nil, r.ErrIntegrity, direct.CodeRowOutside, "item"},
		"a row too wide":            {x.query("1000"), wide, nil, r.ErrIntegrity, direct.CodeRowOutside, ""},
		"too many digits":           {x.query("1000"), table("1000|a|1.0001|1"), nil, r.ErrIntegrity, direct.CodeValueMisfit, "qty"},
		"an exponent":               {x.query("1000"), table("1000|a|1e3|1"), nil, r.ErrIntegrity, direct.CodeValueMisfit, "qty"},
		"no value":                  {x.query("1000"), table("1000|a|∅|1"), nil, r.ErrIntegrity, direct.CodeValueMissing, "qty"},
		"a hidden misfit":           {x.query("1000"), misfit, nil, r.ErrIntegrity, direct.CodeValueMisfit, "qty"},
		"a row too many":            {x.query("1000"), table(many...), nil, r.ErrBudget, direct.CodeTooManyRows, ""},
		"no answer":                 {x.query("1000"), direct.Rows{}, r.ErrUnavailable, r.ErrUnavailable, direct.CodeUnavailable, ""},
		"an unknown error":          {x.query("1000"), direct.Rows{}, errors.New("password=hunter2"), r.ErrUnavailable, direct.CodeUnavailable, ""},
		"an account that writes":    {x.query("1000"), direct.Rows{}, &direct.AccountError{Why: "x"}, r.ErrUnavailable, direct.CodeWritable, ""},
	} {
		x.backend.rows, x.backend.err, x.fails = c.rows, c.err, nil
		p, e := x.prepare("ada", c.q)
		if !errors.Is(e, c.want) || p.Ref != "" || strings.Contains(e.Error(), "hunter2") {
			t.Errorf("%s: %v", name, e)
		}
		if want := (direct.Failure{Tenant: "t", Integration: "wms", Dataset: r.Ref{ID: "stock", Version: "1"}, Code: c.code, Column: c.column}); len(x.fails) != 1 || x.fails[0] != want {
			t.Errorf("%s: reported %+v, want %+v", name, x.fails, want)
		}
	}
	// A query that is not what the dataset publishes never reaches the source, nor does a hash that is not the query's.
	x.backend.plans, x.backend.err = nil, nil
	for name, change := range map[string]func(*r.QuerySpec){
		"a version nobody published": func(q *r.QuerySpec) { q.Dataset.Version = "2" },
		"a filter not declared":      func(q *r.QuerySpec) { q.Filters = []r.Filter{{Field: "qty", Operator: "gt", Value: "1.000"}} },
		"a value not on the list":    func(q *r.QuerySpec) { q.Filters = []r.Filter{{Field: "item", Operator: "eq", Value: "c"}} },
		"a sort not declared":        func(q *r.QuerySpec) { q.Sort = []r.Sort{{Field: "item", Direction: "asc"}} },
		"yesterday":                  func(q *r.QuerySpec) { q.AsOf = "2026-12-23" },
	} {
		q := x.query("1000")
		change(&q)
		if _, e := x.prepare("ada", q); !errors.Is(e, r.ErrUnsupported) {
			t.Errorf("%s: %v", name, e)
		}
	}
	q := x.query("1000")
	if _, e := x.PrepareRead(context.Background(), as("ada"), q, r.Digest("another")); !errors.Is(e, r.ErrInvalid) {
		t.Error("another query's hash:", e)
	}
	if len(x.backend.plans) != 0 {
		t.Error("the source was read")
	}
}

// Every raw form becomes the one exact text of the column's type, or nothing.
func TestValuesAreExactOrRefused(t *testing.T) {
	x := newStage(t)
	d := direct.Definition{ID: "v", Name: "v", Relation: direct.Relation{Schema: "wms", Name: "v"}, Timezone: "UTC", Scope: "w", Columns: []direct.Column{{ID: "v", Label: "v", Role: "dimension", Source: "v"}}}
	for _, c := range []struct {
		typ   string
		scale int
		cut   bool
		cases map[string]string // "" : refused
	}{
		{"integer", 0, false, map[string]string{"7": "7", "007": "7", "-0": "0", "-12": "-12", "7.000": "7", "7.5": "", "": "", "+7": "", "1e3": "", "NaN": "", "7.": "", "1,000": "", "٣": "", " 7": "", strings.Repeat("9", 128): strings.Repeat("9", 128), strings.Repeat("9", 129): ""}},
		{"decimal", 2, false, map[string]string{"1": "1.00", "1.5": "1.50", "-0.00": "0.00", "-0.001": "", "0.10000": "0.10", "-.5": "", "00.5": "0.50", "123456789012345678901234567890.12": "123456789012345678901234567890.12", "Infinity": "", "--1": ""}},
		{"decimal", 0, false, map[string]string{"1.0": "1", "1.5": ""}},
		{"date", 0, false, map[string]string{"2026-12-24": "2026-12-24", "2026-02-30": "", "infinity": "", "24.12.2026": "", "12026-01-01": ""}},
		{"datetime", 0, false, map[string]string{"2026-12-24T01:02:03Z": "2026-12-24T01:02:03Z", "2026-12-24T01:02:03.000000Z": "2026-12-24T01:02:03Z", "2026-12-24T01:02:03.000001Z": "", "2026-12-24T01:02:03": "", "2026-12-24T01:02:03+08:00": "", "2026-12-24T24:00:00Z": "", "out of range": ""}},
		{"datetime", 0, true, map[string]string{"2026-12-24T01:02:03.999999Z": "2026-12-24T01:02:03Z", "2026-12-24T01:02:03.x": "", "2026-12-24T01:02:03.xZ": ""}},
		{"boolean", 0, false, map[string]string{"true": "true", "false": "false", "t": "", "1": ""}},
		{"string", 0, false, map[string]string{"": "", "数": "数", "a\tb\nc": "a\tb\nc", "a\x00b": "", "a\x7fb": "a\x7fb", "\xff": "", strings.Repeat("x", 4096): strings.Repeat("x", 4096), strings.Repeat("x", 4097): ""}},
	} {
		d := d
		d.Columns = []direct.Column{{ID: "v", Label: "v", Role: "dimension", Type: c.typ, Scale: c.scale, CutFraction: c.cut, Source: "v"}}
		x.list = versions{{Version: "1", Definition: d}}
		for raw, want := range c.cases {
			x.backend.rows = direct.Rows{Rows: [][]*string{{text(raw)}}, Scopes: []*string{text("1000")}}
			p, e := x.prepare("ada", x.query("1000"))
			if want == "" && raw != "" || want == "" && c.typ != "string" {
				if !errors.Is(e, r.ErrIntegrity) {
					t.Errorf("%s(%d) %.40q was taken: %v", c.typ, c.scale, raw, e)
				}
				continue
			}
			if e != nil {
				t.Errorf("%s(%d) %.40q: %v", c.typ, c.scale, raw, e)
				continue
			}
			page, e := x.ReadPage(context.Background(), as("ada"), p, "", 50)
			if e != nil || page.Rows[0][0] != r.Text(want) {
				t.Errorf("%s(%d) %.40q: %v (%v), want %.40q", c.typ, c.scale, raw, page.Rows, e, want)
			}
		}
	}
}

// Before it has its platform a source answers nothing, and a platform that lacks a part is no platform.
func TestASourceNeedsItsPlatform(t *testing.T) {
	x := newStage(t)
	s := direct.New(x.backend, []string{"wms"}, nil, nil, nil)
	if _, e := s.DescribeCatalog(context.Background(), as("ada")); !errors.Is(e, r.ErrUnavailable) {
		t.Error(e)
	}
	if e := s.AuthorizeCurrent(context.Background(), as("ada"), r.PreparedRead{}); !errors.Is(e, r.ErrUnavailable) {
		t.Error(e)
	}
	for name, change := range map[string]func(*direct.Platform){"reads": func(p *direct.Platform) { p.Reads = nil }, "rights": func(p *direct.Platform) { p.Rights = nil }, "datasets": func(p *direct.Platform) { p.Datasets = nil }, "source tenant": func(p *direct.Platform) { p.SourceTenant = "" }} {
		p := x.platform()
		change(&p)
		if e := s.UsePlatform(p); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("without %s: %v", name, e)
		}
	}
	if x.DataClass() != "direct-read" || !x.KeptResults() {
		t.Error("the word of a direct source")
	}
}

// The datasets file is read strictly, and its refusal names the place and no value.
func TestTheDatasetsFile(t *testing.T) {
	entry := func(version string, change func(*direct.Definition)) string {
		d := stock()
		if change != nil {
			change(&d)
		}
		b, _ := json.Marshal(map[string]any{"version": version, "definition": d})
		return string(b)
	}
	whole := func(entries ...string) string {
		return `{"schema_version":"1.0","datasets":[` + strings.Join(entries, ",") + `]}`
	}
	list, e := direct.DatasetsFile(strings.NewReader(whole(entry("1", nil), entry("2", nil))))
	if e != nil || len(list) != 2 || list[1].Ref() != (r.Ref{ID: "stock", Version: "2"}) || list[0].Definition.Digest() != stock().Digest() {
		t.Fatal(list, e)
	}
	for name, c := range map[string][2]string{
		"nothing":              {"", "one JSON object"},
		"an unknown field":     {`{"schema_version":"1.0","datasets":[],"sql":"SELECT hunter2"}`, "one JSON object"},
		"no dataset":           {whole(), "1 to 100"},
		"another schema":       {strings.Replace(whole(entry("1", nil)), "1.0", "2.0", 1), "schema_version 1.0"},
		"a version twice":      {whole(entry("1", nil), entry("1", nil)), "datasets[1].version"},
		"a version of a space": {whole(entry("hunter2 x", nil)), "datasets[0].version"},
		"a wrong column":       {whole(entry("1", nil), entry("2", func(d *direct.Definition) { d.Columns[1].Type = "hunter2" })), "datasets[1].definition.columns[1].type is refused: INVALID_TYPE"},
		"too much":             {whole(entry("1", nil)) + strings.Repeat(" ", direct.MaxDatasetsFileBytes), "at most"},
	} {
		_, e := direct.DatasetsFile(strings.NewReader(c[0]))
		if e == nil || !strings.Contains(e.Error(), c[1]) || strings.Contains(e.Error(), "hunter2") {
			t.Errorf("%s: %v", name, e)
		}
	}
}

// The options are read strictly: what is refused is named, no value is shown, and no option holds a secret.
func TestTheOptions(t *testing.T) {
	dir := t.TempDir()
	datasets := func(name string, change func(*direct.Definition), mode os.FileMode) string {
		d := stock()
		if change != nil {
			change(&d)
		}
		b, _ := json.Marshal(map[string]any{"schema_version": "1.0", "datasets": []any{map[string]any{"version": "1", "definition": d}}})
		path := dir + "/" + name
		if e := errors.Join(os.WriteFile(path, b, 0o600), os.Chmod(path, mode)); e != nil {
			t.Fatal(e)
		}
		return path
	}
	good, open := datasets("good.json", nil, 0o600), datasets("open.json", nil, 0o622)
	elsewhere := datasets("elsewhere.json", func(d *direct.Definition) { d.Relation.Schema = "hr" }, 0o600)
	if e := os.WriteFile(dir+"/ca.pem", []byte("not a certificate"), 0o600); e != nil {
		t.Fatal(e)
	}
	var opened []direct.Access
	factory := direct.Factory(map[string]direct.Open{"fake": func(a direct.Access) (direct.Backend, error) { opened = append(opened, a); return &fake{}, nil }})
	env := func(name string) string { return map[string]string{"WMS_RO": "hunter2"}[name] }
	base := map[string]any{"engine": "fake", "host": "db.example.com", "port": 5432, "database": "wms", "user": "ro", "auth_env": "WMS_RO", "schemas": []string{"wms"}, "datasets_file": good}
	make := func(change map[string]any) (r.Adapter, error) {
		o := map[string]any{}
		for k, v := range base {
			o[k] = v
		}
		for k, v := range change {
			if v == nil {
				delete(o, k)
			} else {
				o[k] = v
			}
		}
		b, _ := json.Marshal(o)
		return factory(b, env)
	}
	a, e := make(nil)
	if e != nil {
		t.Fatal(e)
	}
	if s := a.(*direct.Source); !s.OwnDatasets() || len(s.FileDatasets()) != 1 {
		t.Error("the file's datasets")
	}
	if got := opened[0]; got.Password != "hunter2" || got.TLS == nil || got.TLS.ServerName != "db.example.com" || got.TLS.InsecureSkipVerify || got.StatementTimeout != 10*time.Second || got.MaxStatements != 4 {
		t.Errorf("%+v", got)
	}
	if a, e = make(map[string]any{"datasets_file": nil, "statement_timeout": 5, "max_statements": 2, "host": "127.0.0.1", "loopback_plaintext": true, "schemas": nil, "queries": map[string]string{"q": "SELECT 1"}}); e != nil || a.(*direct.Source).OwnDatasets() || opened[1].TLS != nil || opened[1].StatementTimeout != 5*time.Second || opened[1].MaxStatements != 2 {
		t.Errorf("%v %+v", e, opened)
	}
	opened = nil
	for name, c := range map[string]struct {
		change map[string]any
		says   string
	}{
		"another engine":              {map[string]any{"engine": "hunter2"}, "engine must be one of: fake"},
		"an unknown field":            {map[string]any{"sslmode": "disable"}, "options must be one object"},
		"no host":                     {map[string]any{"host": nil}, "host"},
		"a host with a user":          {map[string]any{"host": "hunter2@db"}, "host"},
		"a socket":                    {map[string]any{"host": "/var/run/postgresql"}, "host"},
		"no port":                     {map[string]any{"port": nil}, "port"},
		"no database":                 {map[string]any{"database": nil}, "database"},
		"no user":                     {map[string]any{"user": nil}, "user"},
		"no variable":                 {map[string]any{"auth_env": nil}, "auth_env"},
		"a variable not set":          {map[string]any{"auth_env": "OTHER"}, "auth_env names an environment variable that is not set"},
		"plaintext to elsewhere":      {map[string]any{"loopback_plaintext": true}, "loopback_plaintext"},
		"plaintext to localhost":      {map[string]any{"loopback_plaintext": true, "host": "localhost"}, "loopback_plaintext"},
		"plaintext with a CA":         {map[string]any{"loopback_plaintext": true, "host": "127.0.0.1", "ca_file": dir + "/ca.pem"}, "ca_file"},
		"a CA that is none":           {map[string]any{"ca_file": dir + "/ca.pem"}, "ca_file must hold"},
		"a CA that is not there":      {map[string]any{"ca_file": dir + "/nope"}, "ca_file"},
		"nothing to read":             {map[string]any{"schemas": nil}, "schemas, queries"},
		"a schema twice":              {map[string]any{"schemas": []string{"a", "a"}}, "schemas"},
		"a query without a text":      {map[string]any{"queries": map[string]string{"q": " "}}, "queries"},
		"a query by no name":          {map[string]any{"queries": map[string]string{"a b": "SELECT 1"}}, "queries"},
		"too long a statement":        {map[string]any{"statement_timeout": 19}, "statement_timeout"},
		"too many statements":         {map[string]any{"max_statements": 33}, "max_statements"},
		"a relative file":             {map[string]any{"datasets_file": "good.json"}, "datasets_file"},
		"a file others write":         {map[string]any{"datasets_file": open}, "datasets_file"},
		"a dataset of another schema": {map[string]any{"datasets_file": elsewhere}, "datasets[0].definition.relation"},
		"names of another schema":     {map[string]any{"companies": map[string]any{"relation": map[string]any{"schema": "hr", "name": "x"}, "id": "id", "name": "name"}}, "companies.relation"},
		"names of no column":          {map[string]any{"companies": map[string]any{"relation": map[string]any{"schema": "wms", "name": "x"}, "id": "", "name": "name"}}, "companies"},
	} {
		_, e := make(c.change)
		var refused *direct.ConfigError
		if !errors.As(e, &refused) || !strings.Contains(refused.Text, c.says) || strings.Contains(fmt.Sprint(e), "hunter2") {
			t.Errorf("%s: %v", name, e)
		}
	}
}
