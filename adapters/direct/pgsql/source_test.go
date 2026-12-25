package pgsql_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"idp.local/reporting/adapters/direct"
	"idp.local/reporting/adapters/direct/directtest"
	r "idp.local/reporting/reporting"
)

// The account is held to reading only, whatever way it could write: by its own attributes, by what it owns, by a grant on a table or on one
// column of one, and by a role it could become. What it may read, and what everyone may write in the database's own schemas, is nothing
// against it.
func TestAnAccountThatCanWriteIsRefused(t *testing.T) {
	w := newWorld(t)
	w.Exec("CREATE TABLE S.stock (warehouse text, pieces int)")
	w.Exec("INSERT INTO S.stock VALUES ('1000', 1)")
	d := direct.Definition{ID: "stock", Name: "stock", Relation: w.Rel("stock"), Timezone: "Asia/Shanghai", Scope: "warehouse", Columns: []direct.Column{{ID: "pieces", Label: "p", Role: "metric", Type: "integer", Source: "pieces", Aggregation: "sum"}}}
	other := w.Connect.User + "_w"
	w.Exec("CREATE ROLE " + other)
	w.T.Cleanup(func() {
		_, _ = w.admin.Exec(context.Background(), "DROP OWNED BY "+other+"; DROP ROLE "+other)
	})
	if e := w.Source(d).Check(context.Background()); e != nil {
		t.Fatal("an account that reads:", e)
	}
	table := w.Schema + ".stock"
	for name, c := range map[string]struct{ do, undo, says string }{
		"superuser":           {"ALTER ROLE R SUPERUSER", "ALTER ROLE R NOSUPERUSER", "the account is a superuser"},
		"makes roles":         {"ALTER ROLE R CREATEROLE", "ALTER ROLE R NOCREATEROLE", "a role that makes roles"},
		"makes databases":     {"ALTER ROLE R CREATEDB", "ALTER ROLE R NOCREATEDB", "a role that makes databases"},
		"replication":         {"ALTER ROLE R REPLICATION", "ALTER ROLE R NOREPLICATION", "a replication role"},
		"insert":              {"GRANT INSERT ON S.stock TO R", "REVOKE INSERT ON S.stock FROM R", "can write " + table},
		"update":              {"GRANT UPDATE ON S.stock TO R", "REVOKE UPDATE ON S.stock FROM R", "can write " + table},
		"delete":              {"GRANT DELETE ON S.stock TO R", "REVOKE DELETE ON S.stock FROM R", "can write " + table},
		"truncate":            {"GRANT TRUNCATE ON S.stock TO R", "REVOKE TRUNCATE ON S.stock FROM R", "can write " + table},
		"one column":          {"GRANT UPDATE (pieces) ON S.stock TO R", "REVOKE UPDATE (pieces) ON S.stock FROM R", "can write " + table},
		"everyone may":        {"GRANT DELETE ON S.stock TO PUBLIC", "REVOKE DELETE ON S.stock FROM PUBLIC", "can write " + table},
		"owns it":             {"ALTER TABLE S.stock OWNER TO R", "ALTER TABLE S.stock OWNER TO postgres; GRANT SELECT ON S.stock TO R", "owns " + table},
		"could become":        {"GRANT INSERT ON S.stock TO W; ALTER ROLE R NOINHERIT; GRANT W TO R", "REVOKE W FROM R; ALTER ROLE R INHERIT; REVOKE INSERT ON S.stock FROM W", "can write " + table},
		"writes all the data": {"GRANT pg_write_all_data TO R", "REVOKE pg_write_all_data FROM R", "member of pg_write_all_data"},
		"runs programs":       {"GRANT pg_execute_server_program TO R", "REVOKE pg_execute_server_program FROM R", "member of pg_execute_server_program"},
	} {
		sql := func(s string) string {
			return strings.NewReplacer(" R ", " "+w.Connect.User+" ", " W ", " "+other+" ").Replace(strings.NewReplacer(";", " ;").Replace(s) + " ")
		}
		w.Exec(sql(c.do))
		s := w.Source(d) // a connection that has not been checked
		e := s.Check(context.Background())
		if !errors.Is(e, direct.ErrWritable) || !strings.Contains(e.Error(), c.says) {
			t.Errorf("%s: %v", name, e)
		}
		w.Fails = nil
		if _, e = directtest.Ask(s, "all", d, directtest.Query(d, "*")); !errors.Is(e, r.ErrUnavailable) || len(w.Fails) != 1 || w.Fails[0].Code != direct.CodeWritable {
			t.Errorf("%s: a read through it: %v %+v", name, e, w.Fails)
		}
		if _, e = s.Relations(context.Background()); !errors.Is(e, direct.ErrWritable) {
			t.Errorf("%s: a listing through it: %v", name, e)
		}
		if _, e = s.Describe(context.Background(), d.Relation); !errors.Is(e, direct.ErrWritable) {
			t.Errorf("%s: a description through it: %v", name, e)
		}
		w.Exec(sql(c.undo))
		if got, e := directtest.Ask(s, "all", d, directtest.Query(d, "*")); e != nil || len(got.Rows) != 1 {
			t.Errorf("%s, taken back: %v", name, e)
		}
	}
}

// A view that would write, by a function of its owner's, is stopped by the transaction.
func TestTheTransactionCannotWrite(t *testing.T) {
	w := newWorld(t)
	w.Exec("CREATE TABLE S.log (n int)")
	w.Exec("CREATE FUNCTION S.note() RETURNS int LANGUAGE plpgsql SECURITY DEFINER AS $$ BEGIN INSERT INTO S.log VALUES (1); RETURN 1; END $$")
	w.Exec("CREATE VIEW S.sly AS SELECT S.note() AS n")
	d := direct.Definition{ID: "sly", Name: "sly", Relation: w.Rel("sly"), Timezone: "Asia/Shanghai", Columns: []direct.Column{{ID: "n", Label: "n", Role: "metric", Type: "integer", Source: "n"}}}
	s := w.Source(d)
	if _, e := directtest.Ask(s, "all", d, directtest.Query(d, "*")); !errors.Is(e, r.ErrIntegrity) {
		t.Fatal(e)
	}
	var n int
	if e := w.admin.QueryRow(context.Background(), "SELECT count(*) FROM "+w.Schema+".log").Scan(&n); e != nil || n != 0 {
		t.Fatal("the view wrote", n, e)
	}
}

// A time with a fraction of a second does not fit unless the definition cuts it off, and then a filter reads it as what is shown; times
// no calendar holds never fit, and never pass for a missing value.
func TestInstants(t *testing.T) {
	w := newWorld(t)
	w.Exec("CREATE TABLE S.events (warehouse text NOT NULL, id text NOT NULL, at timestamptz, day date)")
	for _, v := range [][]any{{"a", "2026-12-24T01:00:00.000Z"}, {"b", "2026-12-24T01:00:00.999999Z"}, {"c", "2026-12-24T01:00:01Z"}, {"d", nil}} {
		w.Exec("INSERT INTO S.events VALUES ('1000', $1::text, $2::text::timestamptz, NULL)", v...)
	}
	d := direct.Definition{ID: "events", Name: "events", Relation: w.Rel("events"), Timezone: "Asia/Shanghai", Scope: "warehouse", Columns: []direct.Column{
		{ID: "id", Label: "id", Role: "dimension", Type: "string", Source: "id"},
		{ID: "at", Label: "at", Role: "dimension", Type: "datetime", Source: "at", Nullable: true, CutFraction: true},
	}, Filters: []r.FilterSpec{{Field: "at", Operators: []string{"eq", "ne", "lt", "le", "gt", "ge", "in", "between"}}, {Field: "id", Operators: []string{"in"}}}}
	s := w.Source(d)
	got, e := directtest.Ask(s, "all", d, directtest.Query(d, "*"))
	if e != nil {
		t.Fatal(e)
	}
	directtest.Same(t, "cut", directtest.Texts(got.Rows), []string{"a|2026-12-24T01:00:00Z", "b|2026-12-24T01:00:00Z", "c|2026-12-24T01:00:01Z", "d|∅"})
	for op, want := range map[string]string{"eq": "ab", "ne": "c", "lt": "", "le": "ab", "gt": "c", "ge": "abc"} {
		q := directtest.Query(d, "*")
		q.Filters = []r.Filter{{Field: "at", Operator: op, Value: "2026-12-24T01:00:00Z"}}
		got, e := directtest.Ask(s, "all", d, q)
		have := ""
		for _, row := range got.Rows {
			have += directtest.Text(row[0])
		}
		if e != nil || have != want {
			t.Errorf("%s: %q, want %q (%v)", op, have, want, e)
		}
	}
	// Grouped, the two times of one second are one group.
	g := d
	g.ID, g.Grouped, g.Filters = "by-second", true, nil
	g.Columns = []direct.Column{d.Columns[1], {ID: "n", Label: "n", Role: "metric", Type: "integer", Fold: "count", Aggregation: "sum"}}
	s = w.Source(g)
	if got, e = directtest.Ask(s, "all", g, directtest.Query(g, "*")); e != nil {
		t.Fatal(e)
	}
	directtest.Same(t, "grouped by the second", directtest.Texts(got.Rows), []string{"2026-12-24T01:00:00Z|2", "2026-12-24T01:00:01Z|1", "∅|1"})
	whole := d
	whole.ID, whole.Columns = "whole", slices.Clone(d.Columns)
	whole.Columns[1].CutFraction = false
	s = w.Source(whole)
	fits := func(d direct.Definition, id string) error {
		q := directtest.Query(d, "*")
		q.Filters = []r.Filter{{Field: "id", Operator: "in", Value: `["` + id + `"]`}}
		w.Fails = nil
		_, e := directtest.Ask(s, "all", d, q)
		return e
	}
	if e = fits(whole, "a"); e != nil {
		t.Error("a whole second:", e)
	}
	if e = fits(whole, "b"); !errors.Is(e, r.ErrIntegrity) || w.Fails[0].Column != "at" || w.Fails[0].Code != direct.CodeValueMisfit {
		t.Error("a fraction:", e, w.Fails)
	}
	dated := whole
	dated.ID, dated.Columns = "dated", append(slices.Clone(whole.Columns), direct.Column{ID: "day", Label: "day", Role: "dimension", Type: "date", Source: "day", Nullable: true})
	s = w.Source(dated)
	for id, v := range map[string][2]any{"x": {"infinity", nil}, "y": {"-infinity", nil}, "z": {"0044-03-15 12:00:00 BC", nil}, "v": {"12000-01-01T00:00:00Z", nil}, "p": {nil, "infinity"}, "q": {nil, "0044-03-15 BC"}, "s": {nil, "12000-01-01"}} {
		w.Exec("INSERT INTO S.events VALUES ('1000', $1::text, $2::text::timestamptz, $3::text::date)", id, v[0], v[1])
		if e = fits(dated, id); !errors.Is(e, r.ErrIntegrity) || len(w.Fails) != 1 || w.Fails[0].Code != direct.CodeValueMisfit {
			t.Errorf("%s: %v %+v", id, e, w.Fails)
		}
	}
}

// The source is looked at again at every read: a column that went, a type that changed, a relation that is gone or no longer granted is an
// answer that says so to the operator and gives the reader nothing.
func TestASourceThatChangedIsNotReadAsIfItHadNot(t *testing.T) {
	w := newWorld(t)
	w.Exec("CREATE TABLE S.stock (warehouse text NOT NULL, item text NOT NULL, qty numeric NOT NULL, seen timestamptz NOT NULL DEFAULT '2026-12-24T00:00:00Z', weight float8 NOT NULL DEFAULT 1, body jsonb)")
	w.Exec("INSERT INTO S.stock(warehouse,item,qty) VALUES ('1000', 'x', 1.5)")
	d := direct.Definition{ID: "stock", Name: "stock", Relation: w.Rel("stock"), Timezone: "Asia/Shanghai", Scope: "warehouse", Columns: []direct.Column{
		{ID: "item", Label: "i", Role: "dimension", Type: "string", Source: "item"},
		{ID: "qty", Label: "q", Role: "metric", Type: "decimal", Scale: 2, Source: "qty", Aggregation: "sum"},
	}}
	s := w.Source(d)
	read := func() (string, error) {
		w.Fails = nil
		got, e := directtest.Ask(s, "all", d, directtest.Query(d, "*"))
		return strings.Join(directtest.Texts(got.Rows), ","), e
	}
	if rows, e := read(); e != nil || rows != "x|1.50" {
		t.Fatal(rows, e)
	}
	for _, c := range []struct{ name, do, undo, code, column string }{
		{"more digits than declared", "UPDATE S.stock SET qty=1.505", "UPDATE S.stock SET qty=1.5", direct.CodeValueMisfit, "qty"},
		{"not a number", "UPDATE S.stock SET qty='NaN'", "UPDATE S.stock SET qty=1.5", direct.CodeValueMisfit, "qty"},
		{"no value", "ALTER TABLE S.stock ALTER qty DROP NOT NULL; UPDATE S.stock SET qty=NULL", "UPDATE S.stock SET qty=1.5; ALTER TABLE S.stock ALTER qty SET NOT NULL", direct.CodeValueMissing, "qty"},
		{"a control character", "UPDATE S.stock SET item=chr(1)", "UPDATE S.stock SET item='x'", direct.CodeValueMisfit, "item"},
		{"a text too long", "UPDATE S.stock SET item=repeat('x',5000)", "UPDATE S.stock SET item='x'", direct.CodeValueMisfit, "item"},
		{"a renamed column", "ALTER TABLE S.stock RENAME qty TO quantity", "ALTER TABLE S.stock RENAME quantity TO qty", direct.CodeColumnMissing, "qty"},
		{"another type", "ALTER TABLE S.stock ALTER qty TYPE float8", "ALTER TABLE S.stock ALTER qty TYPE numeric", direct.CodeTypeMismatch, "qty"},
		{"a renamed scope", "ALTER TABLE S.stock RENAME warehouse TO wh", "ALTER TABLE S.stock RENAME wh TO warehouse", direct.CodeColumnMissing, ""},
		{"a renamed table", "ALTER TABLE S.stock RENAME TO stocks", "ALTER TABLE S.stocks RENAME TO stock", direct.CodeRelationMissing, ""},
		{"a revoked grant", "REVOKE SELECT ON S.stock FROM " + w.Connect.User, "GRANT SELECT ON S.stock TO " + w.Connect.User, direct.CodeRelationMissing, ""},
		{"a revoked schema", "REVOKE USAGE ON SCHEMA " + w.Schema + " FROM " + w.Connect.User, "GRANT USAGE ON SCHEMA " + w.Schema + " TO " + w.Connect.User, direct.CodeRelationMissing, ""},
	} {
		w.Exec(c.do)
		_, e := read()
		if !errors.Is(e, r.ErrIntegrity) || len(w.Fails) != 1 || w.Fails[0].Code != c.code || w.Fails[0].Column != c.column {
			t.Errorf("%s: %v %+v", c.name, e, w.Fails)
		}
		w.Exec(c.undo)
		if rows, e := read(); e != nil || rows != "x|1.50" {
			t.Fatalf("%s, put back: %s %v", c.name, rows, e)
		}
	}
	// A grant on some columns is enough for a dataset of those columns, and not for another.
	w.Exec("REVOKE SELECT ON S.stock FROM " + w.Connect.User + "; GRANT SELECT (warehouse, item, qty) ON S.stock TO " + w.Connect.User)
	if rows, e := read(); e != nil || rows != "x|1.50" {
		t.Fatal("columns granted:", rows, e)
	}
	w.Exec("GRANT SELECT ON S.stock TO " + w.Connect.User)
	// What a definition may say of each kind of column.
	problems := func(change func(*direct.Definition)) string {
		x := d
		x.Columns = slices.Clone(d.Columns)
		change(&x)
		list, e := s.Fit(context.Background(), x)
		if e != nil {
			return e.Error()
		}
		out := []string{}
		for _, p := range list {
			out = append(out, p.Error())
		}
		return strings.Join(out, "; ")
	}
	for name, c := range map[string]struct {
		change func(*direct.Definition)
		want   string
	}{
		"as it is":                        {func(*direct.Definition) {}, ""},
		"a float":                         {func(x *direct.Definition) { x.Columns[1].Source = "weight" }, "columns[1].type (qty): SOURCE_TYPE_DOES_NOT_FIT"},
		"a document":                      {func(x *direct.Definition) { x.Columns[0].Source = "body" }, "columns[0].type (item): SOURCE_TYPE_DOES_NOT_FIT"},
		"a clock that is not needed":      {func(x *direct.Definition) { x.AsOf = &direct.AsOf{Column: "seen", Match: "on", Clock: "utc"} }, "as_of.clock: CLOCK_NOT_NEEDED"},
		"a business date that is a text":  {func(x *direct.Definition) { x.AsOf = &direct.AsOf{Column: "item", Match: "on"} }, "as_of.column: SOURCE_TYPE_DOES_NOT_FIT"},
		"a scope that is a time":          {func(x *direct.Definition) { x.Scope = "seen" }, "scope: SOURCE_TYPE_DOES_NOT_FIT"},
		"two columns that are not there":  {func(x *direct.Definition) { x.Scope, x.Columns[0].Source = "nope", "nor this" }, "scope: COLUMN_MISSING; columns[0].source (item): COLUMN_MISSING"},
		"another schema":                  {func(x *direct.Definition) { x.Relation.Schema = "pg_catalog" }, "relation: SCHEMA_NOT_ALLOWED"},
		"a query that is not configured":  {func(x *direct.Definition) { x.Relation = direct.Relation{Query: "nope"} }, "relation: QUERY_NOT_CONFIGURED"},
		"a relation that is not there":    {func(x *direct.Definition) { x.Relation.Name = "nope" }, "relation: RELATION_NOT_READABLE"},
		"a date of an instant":            {func(x *direct.Definition) { x.Columns[0].Source, x.Columns[0].Type = "seen", "date" }, "columns[0].type (item): SOURCE_TYPE_DOES_NOT_FIT"},
		"the text of a number is a label": {func(x *direct.Definition) { x.Columns[0].Source = "qty" }, ""},
	} {
		if have := problems(c.change); have != c.want {
			t.Errorf("%s: %q, want %q", name, have, c.want)
		}
	}
}

// Names are quoted whatever they are, and nothing of a query is ever part of the statement.
func TestNamesAreQuoted(t *testing.T) {
	w := newWorld(t)
	table, column := `we"ird; DROP TABLE "x`, `sel"ect; --`
	w.Exec(fmt.Sprintf(`CREATE TABLE S.%s (%s text, "user" text, "Order" numeric)`, `"`+strings.ReplaceAll(table, `"`, `""`)+`"`, `"`+strings.ReplaceAll(column, `"`, `""`)+`"`))
	w.Exec(fmt.Sprintf(`INSERT INTO S.%s VALUES ('1000','me',1)`, `"`+strings.ReplaceAll(table, `"`, `""`)+`"`))
	d := direct.Definition{ID: "weird", Name: "weird", Relation: w.Rel(table), Timezone: "Asia/Shanghai", Scope: column, Columns: []direct.Column{
		{ID: "user", Label: `'"; --`, Role: "dimension", Type: "string", Source: "user"},
		{ID: "order", Label: "o", Role: "metric", Type: "integer", Source: "Order", Aggregation: "sum"},
	}}
	s := w.Source(d)
	w.Rights["one"] = direct.Rights{Companies: []string{"1000"}}
	got, e := directtest.Ask(s, "one", d, directtest.Query(d, "1000"))
	if e != nil {
		t.Fatal(e)
	}
	directtest.Same(t, "a weird table", directtest.Texts(got.Rows), []string{"me|1"})
}

// The operator's own queries are read like relations, whatever they end with, and only by their names.
func TestNamedQueries(t *testing.T) {
	w := newWorld(t)
	w.Exec("CREATE TABLE S.stock (warehouse text NOT NULL, item text NOT NULL, qty numeric NOT NULL)")
	w.Exec("INSERT INTO S.stock VALUES ('1000','x',1),('1000','x',2),('1100','y',5)")
	w.Queries = map[string]string{
		"stock-by-item": "SELECT warehouse, item, sum(qty)::numeric(18,2) AS qty FROM " + w.Schema + ".stock GROUP BY 1, 2 -- by item",
		"broken":        "SELECT nothing FROM nowhere",
		"two":           "SELECT 1 AS a; SELECT 2 AS b",
		"writes":        "WITH x AS (DELETE FROM " + w.Schema + ".stock RETURNING *) SELECT * FROM x",
		"divides":       "SELECT warehouse, item, 1/(qty-1)::numeric(18,2) AS qty FROM " + w.Schema + ".stock",
	}
	def := func(name string) direct.Definition {
		return direct.Definition{ID: name, Name: name, Relation: direct.Relation{Query: name}, Timezone: "Asia/Shanghai", Scope: "warehouse", Columns: []direct.Column{
			{ID: "item", Label: "i", Role: "dimension", Type: "string", Source: "item"}, {ID: "qty", Label: "q", Role: "metric", Type: "decimal", Scale: 2, Source: "qty", Aggregation: "sum"}}}
	}
	w.Configure = func(o *direct.Options) { o.Schemas = []string{w.Schema} }
	s := w.Source(def("stock-by-item"), def("broken"), def("two"), def("writes"), def("divides"))
	w.Rights["one"] = direct.Rights{Companies: []string{"1000"}}
	d := def("stock-by-item")
	got, e := directtest.Ask(s, "one", d, directtest.Query(d, "1000"))
	if e != nil {
		t.Fatal(e)
	}
	directtest.Same(t, "a query", directtest.Texts(got.Rows), []string{"x|3.00"})
	for name, code := range map[string]string{"broken": direct.CodeRelationMissing, "two": direct.CodeRelationMissing, "writes": direct.CodeRelationMissing, "divides": direct.CodeStatement} {
		w.Fails = nil
		d := def(name)
		if _, e = directtest.Ask(s, "all", d, directtest.Query(d, "*")); !errors.Is(e, r.ErrIntegrity) || len(w.Fails) != 1 || w.Fails[0].Code != code {
			t.Errorf("%s: %v %+v", name, e, w.Fails)
		}
	}
	list, e := s.Relations(context.Background())
	if e != nil || len(list) != 6 || list[0].Query != "broken" || list[0].Kind != "query" || list[5].Name != "stock" || list[5].Kind != "table" {
		t.Fatalf("relations: %+v %v", list, e)
	}
}

// A result has at most a thousand rows and a mebibyte, and a statement its time; the reader is told which, and nothing is cut short.
func TestTheBounds(t *testing.T) {
	w := newWorld(t)
	w.Exec("CREATE TABLE S.many (warehouse text NOT NULL, n int NOT NULL, body text NOT NULL)")
	w.Exec("INSERT INTO S.many SELECT '1000', g, '' FROM generate_series(1,1000) g")
	w.Exec("INSERT INTO S.many SELECT '1100', g, '' FROM generate_series(1,1001) g")
	w.Exec("INSERT INTO S.many SELECT '1200', g, repeat('x',4000) FROM generate_series(1,400) g")
	w.Exec("CREATE VIEW S.slow AS SELECT warehouse, n, body FROM S.many, pg_sleep(30) WHERE n = 1")
	d := direct.Definition{ID: "many", Name: "many", Relation: w.Rel("many"), Timezone: "Asia/Shanghai", Scope: "warehouse", Columns: []direct.Column{
		{ID: "body", Label: "b", Role: "dimension", Type: "string", Source: "body"}, {ID: "n", Label: "n", Role: "metric", Type: "integer", Source: "n", Aggregation: "sum"}}}
	w.Configure = func(o *direct.Options) { o.StatementTimeout = 1 }
	s := w.Source(d)
	w.Rights["one"] = direct.Rights{Companies: []string{"1000", "1100", "1200"}}
	got, e := directtest.Ask(s, "one", d, directtest.Query(d, "1000"))
	if e != nil || len(got.Rows) != 1000 || directtest.Text(got.Totals["n"]) != "500500" || directtest.Text(got.Rows[999][1]) != "1000" {
		t.Fatalf("a thousand rows: %d (%v)", len(got.Rows), e)
	}
	for _, company := range []string{"1100", "1200"} {
		w.Fails = nil
		if _, e = directtest.Ask(s, "one", d, directtest.Query(d, company)); !errors.Is(e, r.ErrBudget) || len(w.Fails) != 1 || w.Fails[0].Code != direct.CodeTooManyRows {
			t.Errorf("%s: %v %+v", company, e, w.Fails)
		}
	}
	slow := d
	slow.ID, slow.Relation = "slow", w.Rel("slow")
	s = w.Source(slow)
	w.Fails = nil
	start := time.Now()
	if _, e = directtest.Ask(s, "one", slow, directtest.Query(slow, "1000")); !errors.Is(e, r.ErrUnavailable) || w.Fails[0].Code != direct.CodeTooSlow || time.Since(start) > 10*time.Second {
		t.Errorf("a slow view: %v %+v after %s", e, w.Fails, time.Since(start))
	}
}

// Without TLS the password is not sent anywhere: a server that has none is a database that cannot be asked, and only a loopback address
// may be declared to go without.
func TestThePasswordNeedsTLS(t *testing.T) {
	w := newWorld(t)
	w.Exec("CREATE TABLE S.stock (warehouse text NOT NULL, qty int NOT NULL)")
	d := direct.Definition{ID: "stock", Name: "stock", Relation: w.Rel("stock"), Timezone: "Asia/Shanghai", Scope: "warehouse", Columns: []direct.Column{{ID: "qty", Label: "q", Role: "metric", Type: "integer", Source: "qty"}}}
	w.Configure = func(o *direct.Options) { o.LoopbackPlaintext = false }
	s := w.Source(d)
	if e := s.Check(context.Background()); !errors.Is(e, r.ErrUnavailable) || strings.Contains(e.Error(), w.Connect.Host) || strings.Contains(e.Error(), w.Connect.User) {
		t.Fatal(e)
	}
	if _, e := directtest.Ask(s, "all", d, directtest.Query(d, "*")); !errors.Is(e, r.ErrUnavailable) || w.Fails[0].Code != direct.CodeUnavailable {
		t.Fatal(e, w.Fails)
	}
}
