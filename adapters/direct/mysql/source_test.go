package mysql_test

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

func (w *world) stock() direct.Definition {
	w.Create("stock", []directtest.Field{{Name: "warehouse", Kind: "code"}, {Name: "item", Kind: "text"}, {Name: "qty", Kind: "money"}}, [][]string{{"1000", "x", "1.50"}})
	return direct.Definition{ID: "stock", Name: "stock", Relation: w.Rel("stock"), Timezone: "Asia/Shanghai", Scope: "warehouse", Columns: []direct.Column{
		{ID: "item", Label: "i", Role: "dimension", Type: "string", Source: "item"},
		{ID: "qty", Label: "q", Role: "metric", Type: "decimal", Scale: 2, Source: "qty", Aggregation: "sum"},
	}}
}

// The account is held to reading only, whatever way it could write: by a grant on everything, on a database, on a table or on a column, by one
// to run what others wrote, and by a role, active or not. A listing, a description and a read through such an account answer nothing.
func TestMySQLAnAccountThatCanWriteIsRefused(t *testing.T) {
	w := newWorld(t)
	d := w.stock()
	role, user := "role_"+w.Schema[7:], w.Connect.User
	w.Exec("CREATE ROLE " + role + ", " + role + "_2")
	t.Cleanup(func() { _, _ = w.admin.Exec("DROP ROLE " + role + ", " + role + "_2") })
	w.Exec("CREATE PROCEDURE S.note() SELECT 1")
	if e := w.Source(d).Check(context.Background()); e != nil {
		t.Fatal("an account that reads:", e)
	}
	w.Exec("GRANT SELECT ON S.* TO " + role + "_2")
	w.Exec("GRANT " + role + "_2 TO " + user)
	if e := w.Source(d).Check(context.Background()); e != nil {
		t.Fatal("a role that reads:", e)
	}
	// The role may be all that opens the database.
	database := "`" + strings.ReplaceAll(w.Schema, "_", `\_`) + "`.*"
	w.Exec("REVOKE SELECT ON " + database + " FROM " + user)
	if got, e := directtest.Ask(w.Source(d), "all", d, directtest.Query(d, "*")); e != nil || len(got.Rows) != 1 {
		t.Fatal("what only a role may read:", e)
	}
	w.Exec("GRANT SELECT ON " + database + " TO " + user)
	for name, c := range map[string]struct {
		do, undo []string
		says     string
	}{
		"everything":      {[]string{"GRANT ALL ON *.* TO U"}, []string{"REVOKE ALL ON *.* FROM U"}, " on *.*"},
		"a database":      {[]string{"GRANT INSERT ON S.* TO U"}, []string{"REVOKE INSERT ON S.* FROM U"}, "INSERT on `"},
		"a table":         {[]string{"GRANT DELETE ON S.stock TO U"}, []string{"REVOKE DELETE ON S.stock FROM U"}, "DELETE on `" + w.Schema + "`.`stock`"},
		"a column":        {[]string{"GRANT UPDATE (qty) ON S.stock TO U"}, []string{"REVOKE UPDATE (qty) ON S.stock FROM U"}, "UPDATE on `" + w.Schema + "`.`stock`"},
		"making tables":   {[]string{"GRANT CREATE ON S.* TO U"}, []string{"REVOKE CREATE ON S.* FROM U"}, "CREATE on"},
		"a procedure":     {[]string{"GRANT EXECUTE ON PROCEDURE S.note TO U"}, []string{"REVOKE EXECUTE ON PROCEDURE S.note FROM U"}, "EXECUTE on PROCEDURE"},
		"files":           {[]string{"GRANT FILE ON *.* TO U"}, []string{"REVOKE FILE ON *.* FROM U"}, "FILE on *.*"},
		"a newer grant":   {[]string{"GRANT BACKUP_ADMIN ON *.* TO U"}, []string{"REVOKE BACKUP_ADMIN ON *.* FROM U"}, "BACKUP_ADMIN on *.*"},
		"handing it on":   {[]string{"GRANT SELECT ON S.stock TO U WITH GRANT OPTION"}, []string{"REVOKE GRANT OPTION ON S.stock FROM U", "REVOKE SELECT ON S.stock FROM U"}, "GRANT OPTION on"},
		"a role it has":   {[]string{"GRANT INSERT ON S.stock TO ROLE", "GRANT ROLE TO U"}, []string{"REVOKE ROLE FROM U", "REVOKE INSERT ON S.stock FROM ROLE"}, "INSERT on"},
		"a role's role":   {[]string{"GRANT INSERT ON S.stock TO ROLE", "GRANT ROLE TO ROLE_2"}, []string{"REVOKE ROLE FROM ROLE_2", "REVOKE INSERT ON S.stock FROM ROLE"}, "INSERT on"},
		"handing a role":  {[]string{"GRANT ROLE TO U WITH ADMIN OPTION"}, []string{"REVOKE ROLE FROM U"}, "ADMIN OPTION"},
		"becoming others": {[]string{"GRANT PROXY ON 'root'@'%' TO U"}, []string{"REVOKE PROXY ON 'root'@'%' FROM U"}, "PROXY on"},
	} {
		run := func(list []string) {
			for _, x := range list {
				w.Exec(strings.TrimSpace(strings.NewReplacer(" U ", " "+user+" ", " ROLE_2 ", " "+role+"_2 ", " ROLE ", " "+role+" ").Replace(x + " ")))
			}
		}
		run(c.do)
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
		run(c.undo)
		if got, e := directtest.Ask(s, "all", d, directtest.Query(d, "*")); e != nil || len(got.Rows) != 1 {
			t.Errorf("%s, taken back: %v", name, e)
		}
	}
}

// A view that would write, by a function of its owner's, is stopped by the transaction.
func TestMySQLTheTransactionCannotWrite(t *testing.T) {
	w := newWorld(t)
	w.Exec("CREATE TABLE S.log (n int)")
	w.Exec("CREATE FUNCTION S.note() RETURNS INT DETERMINISTIC BEGIN INSERT INTO S.log VALUES (1); RETURN 1; END")
	w.Exec("CREATE VIEW S.sly AS SELECT S.note() AS n")
	d := direct.Definition{ID: "sly", Name: "sly", Relation: w.Rel("sly"), Timezone: "Asia/Shanghai", Columns: []direct.Column{{ID: "n", Label: "n", Role: "metric", Type: "integer", Source: "n"}}}
	s := w.Source(d)
	if _, e := directtest.Ask(s, "all", d, directtest.Query(d, "*")); !errors.Is(e, r.ErrIntegrity) || w.Fails[0].Code != direct.CodeRelationMissing {
		t.Fatal(e, w.Fails)
	}
	var n int
	if e := w.admin.QueryRow("SELECT COUNT(*) FROM " + w.Schema + ".log").Scan(&n); e != nil || n != 0 {
		t.Fatal("the view wrote", n, e)
	}
}

// The source is looked at again at every read, and what MySQL would make up is an answer that says so to the operator.
func TestMySQLASourceThatChangedIsNotReadAsIfItHadNot(t *testing.T) {
	w := newWorld(t)
	d := w.stock()
	w.Exec("ALTER TABLE S.stock ADD seen TIMESTAMP NULL, ADD weight DOUBLE, ADD body JSON, ADD paid TINYINT(1) NOT NULL DEFAULT 1, ADD small TINYINT(4) NOT NULL DEFAULT 2, ADD tag SET('a','b') NOT NULL DEFAULT 'a', ADD day TIME, ADD raw_id BINARY(16), ADD old_no INT(6) ZEROFILL NOT NULL DEFAULT 42")
	s := w.Source(d)
	read := func() (string, error) {
		w.Fails = nil
		got, e := directtest.Ask(s, "all", d, directtest.Query(d, "*"))
		return strings.Join(directtest.Texts(got.Rows), ","), e
	}
	if rows, e := read(); e != nil || rows != "x|1.50" {
		t.Fatal(rows, e)
	}
	user := w.Connect.User
	for _, c := range []struct{ name, do, undo, code, column string }{
		{"more digits than declared", "ALTER TABLE S.stock MODIFY qty DECIMAL(20,3) DEFAULT 1.505", "UPDATE S.stock SET qty=1.5", direct.CodeValueMisfit, "qty"},
		{"no value", "UPDATE S.stock SET qty=NULL", "UPDATE S.stock SET qty=1.5", direct.CodeValueMissing, "qty"},
		{"a control character", "UPDATE S.stock SET item=CHAR(1)", "UPDATE S.stock SET item='x'", direct.CodeValueMisfit, "item"},
		{"a text too long", "ALTER TABLE S.stock MODIFY item TEXT", "UPDATE S.stock SET item='x'", direct.CodeValueMisfit, "item"},
		{"a renamed column", "ALTER TABLE S.stock RENAME COLUMN qty TO quantity", "ALTER TABLE S.stock RENAME COLUMN quantity TO qty", direct.CodeColumnMissing, "qty"},
		{"another type", "ALTER TABLE S.stock MODIFY qty DOUBLE", "ALTER TABLE S.stock MODIFY qty DECIMAL(20,2)", direct.CodeTypeMismatch, "qty"},
		{"a renamed scope", "ALTER TABLE S.stock RENAME COLUMN warehouse TO wh", "ALTER TABLE S.stock RENAME COLUMN wh TO warehouse", direct.CodeColumnMissing, ""},
		{"a renamed table", "RENAME TABLE S.stock TO S.stocks", "RENAME TABLE S.stocks TO S.stock", direct.CodeRelationMissing, ""},
	} {
		w.Exec(c.do)
		switch c.name {
		case "more digits than declared":
			w.Exec("UPDATE S.stock SET qty=1.505")
		case "a text too long":
			w.Exec("UPDATE S.stock SET item=REPEAT('库',5000)")
		}
		_, e := read()
		if !errors.Is(e, r.ErrIntegrity) || len(w.Fails) != 1 || w.Fails[0].Code != c.code || w.Fails[0].Column != c.column {
			t.Errorf("%s: %v %+v", c.name, e, w.Fails)
		}
		w.Exec(c.undo)
		if rows, e := read(); e != nil || rows != "x|1.50" {
			t.Fatalf("%s, put back: %s %v", c.name, rows, e)
		}
	}
	// A grant on some columns is enough for a dataset of those columns, and nothing is read without one.
	database := "`" + strings.ReplaceAll(w.Schema, "_", `\_`) + "`.*"
	w.Exec("REVOKE SELECT ON " + database + " FROM " + user)
	if _, e := read(); !errors.Is(e, r.ErrIntegrity) || w.Fails[0].Code != direct.CodeRelationMissing {
		t.Error("a revoked grant:", e, w.Fails)
	}
	w.Exec("GRANT SELECT (warehouse, item, qty) ON S.stock TO " + user)
	if rows, e := read(); e != nil || rows != "x|1.50" {
		t.Error("columns granted:", rows, e)
	}
	if found, e := s.Describe(context.Background(), d.Relation); e != nil || len(found) != 3 {
		t.Errorf("columns granted: %+v %v", found, e)
	}
	w.Exec("GRANT SELECT ON " + database + " TO " + user)
	found, e := s.Describe(context.Background(), d.Relation)
	have := []string{}
	for _, c := range found {
		have = append(have, c.Name+" "+c.Type+" "+string(c.Family))
	}
	if want := "warehouse varchar(8) string,item text string,qty decimal(20,2) decimal,seen timestamp instant,weight double other,body json other,paid tinyint(1) boolean,small tinyint integer,tag set string,day time other,raw_id binary(16) other,old_no int(6) unsigned zerofill integer"; e != nil || strings.Join(have, ",") != want {
		t.Errorf("%v\n got %s\nwant %s", e, strings.Join(have, ","), want)
	}
	// A number kept with leading zeros names itself with them, and counts without.
	old := d
	old.ID, old.Scope, old.Columns = "old", "old_no", []direct.Column{{ID: "no", Label: "n", Role: "dimension", Type: "string", Source: "old_no"}, {ID: "n", Label: "n", Role: "metric", Type: "integer", Source: "old_no"}}
	s = w.Source(old)
	w.Rights["old"] = direct.Rights{Companies: []string{"000042", "42"}}
	if got, e := directtest.Ask(s, "old", old, directtest.Query(old, "000042")); e != nil || strings.Join(directtest.Texts(got.Rows), ",") != "000042|42" {
		t.Errorf("a number with zeros: %v %v", got.Rows, e)
	}
	if got, e := directtest.Ask(s, "old", old, directtest.Query(old, "42")); e != nil || len(got.Rows) != 0 {
		t.Errorf("another text of the number: %v %v", got.Rows, e)
	}
}

// Texts are the same when their bytes are, whatever the column's collation or character set holds for equal; and a value that the column's
// character set does not have is simply not there.
func TestMySQLTextsAreComparedAsTheyAre(t *testing.T) {
	w := newWorld(t)
	w.Exec("CREATE TABLE S.names (general VARCHAR(40), latin VARCHAR(40) CHARACTER SET latin1, chinese VARCHAR(40) CHARACTER SET gbk, three VARCHAR(40) CHARACTER SET utf8mb3, exact VARCHAR(40) COLLATE utf8mb4_bin, n INT NOT NULL, KEY(general), KEY(latin), KEY(chinese), KEY(three), KEY(exact))")
	for i, v := range [][]string{{"a", "a", "上海", "上海", "a"}, {"A", "A", "上海 ", "上海 ", "A"}, {"a ", "a ", "北京", "北京", "a "}, {"á", "á", "?", "?", "á"}, {"?", "?", "a", "a", "?"}} {
		w.Exec("INSERT INTO S.names VALUES (?,?,?,?,?,?)", v[0], v[1], v[2], v[3], v[4], i)
	}
	w.Rights["some"] = direct.Rights{Companies: []string{"a", "A", "上海", "😀", "?", "a "}}
	for column, want := range map[string]map[string]string{
		"general": {"a": "0", "A": "1", "a ": "2", "?": "4", "上海": "", "😀": ""},
		"latin":   {"a": "0", "A": "1", "a ": "2", "?": "4", "上海": "", "😀": ""},
		"chinese": {"a": "4", "A": "", "a ": "", "?": "3", "上海": "0", "😀": ""},
		"three":   {"a": "4", "A": "", "a ": "", "?": "3", "上海": "0", "😀": ""},
		"exact":   {"a": "0", "A": "1", "a ": "2", "?": "4", "上海": "", "😀": ""},
	} {
		d := direct.Definition{ID: "names", Name: "names", Relation: w.Rel("names"), Timezone: "Asia/Shanghai", Scope: column, Columns: []direct.Column{{ID: "name", Label: "n", Role: "dimension", Type: "string", Source: column}, {ID: "n", Label: "n", Role: "metric", Type: "integer", Source: "n"}},
			Filters: []r.FilterSpec{{Field: "name", Operators: []string{"eq", "in"}}}}
		g := d
		g.ID, g.Grouped, g.Filters = "grouped", true, nil
		g.Columns = []direct.Column{d.Columns[0], {ID: "n", Label: "n", Role: "metric", Type: "integer", Fold: "count", Aggregation: "sum"}}
		s := w.Source(d, g)
		for company, rows := range want {
			got, e := directtest.Ask(s, "some", d, directtest.Query(d, company))
			q := directtest.Query(d, "*")
			q.Filters = []r.Filter{{Field: "name", Operator: "eq", Value: company}}
			filtered, ef := directtest.Ask(s, "all", d, q)
			for what, found := range map[string]directtest.Result{"the company": got, "the filter": filtered} {
				have := ""
				for _, row := range found.Rows {
					have += directtest.Text(row[1])
				}
				if e != nil || ef != nil || have != rows {
					t.Errorf("%s: %s %q reads %q, want %q (%v %v)", column, what, company, have, rows, e, ef)
				}
			}
		}
		if got, e := directtest.Ask(s, "all", g, directtest.Query(g, "*")); e != nil || len(got.Rows) != 5 {
			t.Errorf("%s: the groups %q (%v)", column, directtest.Texts(got.Rows), e)
		}
	}
	// Long texts that differ at their end are two groups.
	w.Exec("CREATE TABLE S.long_ones (body TEXT NOT NULL)")
	w.Exec("INSERT INTO S.long_ones VALUES (CONCAT(REPEAT('a',3000),'x')),(CONCAT(REPEAT('a',3000),'y')),(CONCAT(REPEAT('a',3000),'y'))")
	d := direct.Definition{ID: "long", Name: "long", Relation: w.Rel("long_ones"), Timezone: "Asia/Shanghai", Grouped: true, Columns: []direct.Column{{ID: "body", Label: "b", Role: "dimension", Type: "string", Source: "body"}, {ID: "n", Label: "n", Role: "metric", Type: "integer", Fold: "count", Aggregation: "sum"}}}
	if got, e := directtest.Ask(w.Source(d), "all", d, directtest.Query(d, "*")); e != nil || len(got.Rows) != 2 || directtest.Text(got.Rows[1][1]) != "2" {
		t.Errorf("long texts: %d groups (%v)", len(got.Rows), e)
	}
}

// What MySQL answers in place of a value it does not have, with a warning at most, is no figure of a report: a text taken for the number 0, a
// list cut at its limit, the day 0000-00-00, a flag that is neither 0 nor 1.
func TestMySQLWhatTheDatabaseMakesUpIsNotShown(t *testing.T) {
	w := newWorld(t)
	d := w.stock()
	w.Exec("INSERT INTO S.stock VALUES ('1100','12',2)")
	w.Exec("CREATE VIEW S.numbers AS SELECT warehouse, item, CAST(item AS SIGNED) AS qty FROM S.stock")
	w.Exec("CREATE VIEW S.lists AS SELECT s.warehouse, GROUP_CONCAT(REPEAT('x', 900)) AS item, SUM(s.qty) AS qty FROM S.stock s JOIN (SELECT 1 n UNION ALL SELECT 2) two GROUP BY s.warehouse")
	w.Exec("CREATE VIEW S.shares AS SELECT warehouse, item, qty / (qty * qty - 4) AS qty FROM S.stock")
	w.Exec("CREATE TABLE S.days (warehouse VARCHAR(20) NOT NULL, day DATE, at DATETIME, seen TIMESTAMP NULL, paid TINYINT(1))")
	w.admin.SetMaxOpenConns(1)
	w.Exec("SET SESSION sql_mode = ''")
	for _, v := range []string{"('zero-day','0000-00-00',NULL,NULL,1)", "('part-day','2026-00-00',NULL,NULL,1)", "('zero-time',NULL,'0000-00-00 00:00:00',NULL,1)", "('zero-at',NULL,NULL,'0000-00-00 00:00:00',1)", "('two',NULL,NULL,NULL,2)", "('good','2026-12-24','2026-12-24 08:00:00','2026-12-24 00:00:00',0)"} {
		w.Exec("INSERT INTO S.days VALUES " + v)
	}
	w.Exec("SET SESSION sql_mode = DEFAULT")
	view := func(name string) direct.Definition {
		x := d
		x.ID, x.Relation = name, w.Rel(name)
		return x
	}
	days := direct.Definition{ID: "days", Name: "days", Relation: w.Rel("days"), Timezone: "Asia/Shanghai", Scope: "warehouse", Columns: []direct.Column{
		{ID: "day", Label: "d", Role: "dimension", Type: "date", Source: "day", Nullable: true}, {ID: "at", Label: "a", Role: "dimension", Type: "datetime", Source: "at", Nullable: true, Clock: "local"},
		{ID: "seen", Label: "s", Role: "dimension", Type: "datetime", Source: "seen", Nullable: true}, {ID: "paid", Label: "p", Role: "dimension", Type: "boolean", Source: "paid"},
		{ID: "n", Label: "n", Role: "metric", Type: "integer", Fold: "count", Aggregation: "sum"}}, Grouped: true}
	s := w.Source(view("numbers"), view("lists"), view("shares"), days)
	w.Rights["some"] = direct.Rights{Companies: []string{"1000", "1100", "zero-day", "part-day", "zero-time", "zero-at", "two", "good"}}
	read := func(d direct.Definition, company string) (string, string) {
		w.Fails = nil
		got, e := directtest.Ask(s, "some", d, directtest.Query(d, company))
		if e == nil {
			return strings.Join(directtest.Texts(got.Rows), ","), ""
		}
		if !errors.Is(e, r.ErrIntegrity) || len(w.Fails) != 1 {
			t.Errorf("%s of %s: %v %+v", d.ID, company, e, w.Fails)
			return "", "?"
		}
		return "", w.Fails[0].Code + " " + w.Fails[0].Column
	}
	for _, c := range []struct {
		d                  direct.Definition
		company, row, code string
	}{
		{view("numbers"), "1100", "12|12.00", ""},
		{view("numbers"), "1000", "", direct.CodeStatement + " "}, // 'x' is no number
		{view("lists"), "1000", "", direct.CodeStatement + " "},
		{view("shares"), "1000", "", direct.CodeValueMisfit + " qty"},  // 1.5/-1.75 has more digits
		{view("shares"), "1100", "", direct.CodeValueMissing + " qty"}, // nothing is divided by 0
		{days, "good", "2026-12-24|2026-12-24T00:00:00Z|2026-12-24T00:00:00Z|false|1", ""},
		{days, "zero-day", "", direct.CodeValueMisfit + " day"},
		{days, "part-day", "", direct.CodeValueMisfit + " day"},
		{days, "zero-time", "", direct.CodeValueMisfit + " at"},
		{days, "zero-at", "", direct.CodeValueMisfit + " seen"},
		{days, "two", "", direct.CodeValueMisfit + " paid"},
	} {
		if row, code := read(c.d, c.company); row != c.row || code != c.code {
			t.Errorf("%s of %s: %q %q, want %q %q", c.d.ID, c.company, row, code, c.row, c.code)
		}
	}
}

// Names are quoted whatever they are, and nothing of a query is ever part of the statement; a server that takes a backslash or a double quote
// for something else is told not to.
func TestMySQLNamesAreQuoted(t *testing.T) {
	w := newWorld(t)
	table, column := "we`ird; DROP TABLE \"x", "sel`ect\\; --"
	quoted := func(s string) string { return "`" + strings.ReplaceAll(s, "`", "``") + "`" }
	w.Exec(fmt.Sprintf("CREATE TABLE S.%s (%s VARCHAR(40), `user` VARCHAR(40), `Order` DECIMAL(10,2))", quoted(table), quoted(column)))
	w.Exec(fmt.Sprintf("INSERT INTO S.%s VALUES (?,'me',1)", quoted(table)), `\' OR 1=1 -- `)
	d := direct.Definition{ID: "weird", Name: "weird", Relation: w.Rel(table), Timezone: "Asia/Shanghai", Scope: column, Columns: []direct.Column{
		{ID: "user", Label: `'"; --`, Role: "dimension", Type: "string", Source: "user"},
		{ID: "order", Label: "o", Role: "metric", Type: "integer", Source: "Order", Aggregation: "sum"},
	}}
	s := w.Source(d)
	w.Rights["one"] = direct.Rights{Companies: []string{`\' OR 1=1 --`, `\' OR 1=1 -- `, "x"}}
	for company, rows := range map[string]int{`\' OR 1=1 -- `: 1, `\' OR 1=1 --`: 0, "x": 0} {
		if got, e := directtest.Ask(s, "one", d, directtest.Query(d, company)); e != nil || len(got.Rows) != rows {
			t.Errorf("%q: %v (%v)", company, directtest.Texts(got.Rows), e)
		}
	}
}

// The operator's own queries are read like relations, whatever they end with, and only by their names.
func TestMySQLNamedQueries(t *testing.T) {
	w := newWorld(t)
	w.stock()
	w.Exec("INSERT INTO S.stock VALUES ('1000','x',2),('1100','y',5)")
	w.Exec("CREATE VIEW S.goods AS SELECT * FROM S.stock")
	w.Exec("ALTER TABLE S.stock COMMENT '库存', MODIFY qty DECIMAL(12,2) COMMENT '数量'")
	w.Queries = map[string]string{
		"stock-by-item": "SELECT warehouse, item, SUM(qty) AS qty, SYSDATE() AS at, CAST(1 AS UNSIGNED) AS one FROM stock GROUP BY 1, 2 -- by item",
		"broken":        "SELECT nothing FROM nowhere",
		"two":           "SELECT 1 AS a; SELECT 2 AS b",
		"writes":        "DELETE FROM stock",
	}
	def := func(name string) direct.Definition {
		return direct.Definition{ID: name, Name: name, Relation: direct.Relation{Query: name}, Timezone: "Asia/Shanghai", Scope: "warehouse", Columns: []direct.Column{
			{ID: "item", Label: "i", Role: "dimension", Type: "string", Source: "item"}, {ID: "qty", Label: "q", Role: "metric", Type: "decimal", Scale: 2, Source: "qty", Aggregation: "sum"}}}
	}
	s := w.Source(def("stock-by-item"), def("broken"), def("two"), def("writes"))
	w.Rights["one"] = direct.Rights{Companies: []string{"1000"}}
	d := def("stock-by-item")
	got, e := directtest.Ask(s, "one", d, directtest.Query(d, "1000"))
	if e != nil {
		t.Fatal(e)
	}
	directtest.Same(t, "a query", directtest.Texts(got.Rows), []string{"x|3.50"})
	for _, name := range []string{"broken", "two", "writes"} {
		w.Fails = nil
		d := def(name)
		if _, e = directtest.Ask(s, "all", d, directtest.Query(d, "*")); !errors.Is(e, r.ErrIntegrity) || len(w.Fails) != 1 || w.Fails[0].Code != direct.CodeRelationMissing {
			t.Errorf("%s: %v %+v", name, e, w.Fails)
		}
	}
	list, e := s.Relations(context.Background())
	if e != nil || len(list) != 6 || list[0].Query != "broken" || list[0].Kind != "query" || list[4].Name != "goods" || list[4].Kind != "view" || list[4].Comment != "" || list[5].Name != "stock" || list[5].Kind != "table" || list[5].Comment != "库存" {
		t.Fatalf("relations: %+v %v", list, e)
	}
	columns, e := s.Describe(context.Background(), w.Rel("goods"))
	if e != nil || len(columns) != 3 || columns[2].Comment != "数量" || !slices.ContainsFunc(columns, func(c direct.SourceColumn) bool { return c.Name == "item" }) {
		t.Fatalf("a view's columns: %+v %v", columns, e)
	}
	if columns, e = s.Describe(context.Background(), direct.Relation{Query: "stock-by-item"}); e != nil || len(columns) != 5 || columns[2].Family != direct.FamilyDecimal || columns[3].Family != direct.FamilyTime || columns[4].Family != direct.FamilyInteger {
		t.Fatalf("a query's columns: %+v %v", columns, e)
	}
}

// A result has at most a thousand rows and a mebibyte, and a statement its time; the reader is told which, and the connection goes on.
func TestMySQLTheBounds(t *testing.T) {
	w := newWorld(t)
	w.Exec("CREATE TABLE S.many (warehouse VARCHAR(8) NOT NULL, n INT NOT NULL, body TEXT NOT NULL)")
	for company, c := range map[string]struct {
		rows int
		body string
	}{"1000": {1000, "''"}, "1100": {1001, "''"}, "1200": {400, "REPEAT('x',4000)"}} {
		w.Exec(fmt.Sprintf("INSERT INTO S.many WITH RECURSIVE g(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM g WHERE n < %d) SELECT '%s', n, %s FROM g", min(c.rows, 1000), company, c.body))
		if c.rows > 1000 {
			w.Exec("INSERT INTO S.many VALUES (?,1001,'')", company)
		}
	}
	w.Exec("CREATE VIEW S.slow AS SELECT a.warehouse, COUNT(*) AS n, MAX(CONCAT(a.body, b.body, c.n)) AS body FROM S.many a JOIN S.many b JOIN S.many c GROUP BY a.warehouse")
	d := direct.Definition{ID: "many", Name: "many", Relation: w.Rel("many"), Timezone: "Asia/Shanghai", Scope: "warehouse", Columns: []direct.Column{
		{ID: "body", Label: "b", Role: "dimension", Type: "string", Source: "body"}, {ID: "n", Label: "n", Role: "metric", Type: "integer", Source: "n", Aggregation: "sum"}}}
	w.Configure = func(o *direct.Options) { o.StatementTimeout, o.MaxStatements = 1, 1 }
	slow := d
	slow.ID, slow.Relation = "slow", w.Rel("slow")
	s := w.Source(d, slow)
	w.Rights["one"] = direct.Rights{Companies: []string{"1000", "1100", "1200"}}
	whole := func() {
		got, e := directtest.Ask(s, "one", d, directtest.Query(d, "1000"))
		if e != nil || len(got.Rows) != 1000 || directtest.Text(got.Totals["n"]) != "500500" || directtest.Text(got.Rows[999][1]) != "1000" {
			t.Fatalf("a thousand rows: %d (%v)", len(got.Rows), e)
		}
	}
	whole()
	for _, company := range []string{"1100", "1200"} {
		w.Fails = nil
		if _, e := directtest.Ask(s, "one", d, directtest.Query(d, company)); !errors.Is(e, r.ErrBudget) || len(w.Fails) != 1 || w.Fails[0].Code != direct.CodeTooManyRows {
			t.Errorf("%s: %v %+v", company, e, w.Fails)
		}
	}
	w.Fails = nil
	start := time.Now()
	if _, e := directtest.Ask(s, "one", slow, directtest.Query(slow, "1000")); !errors.Is(e, r.ErrUnavailable) || len(w.Fails) != 1 || w.Fails[0].Code != direct.CodeTooSlow || time.Since(start) > 10*time.Second {
		t.Errorf("a slow view: %v %+v after %s", e, w.Fails, time.Since(start))
	}
	// A reader who goes away takes the statement's connection along, and the next one has another.
	ctx, stop := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer stop()
	q := directtest.Query(slow, "1000")
	if _, e := s.PrepareRead(ctx, directtest.ContextOf("one"), q, r.QueryHash(q)); !errors.Is(e, context.DeadlineExceeded) {
		t.Errorf("a reader that went away: %v", e)
	}
	whole()
}

// Without TLS the password is not sent anywhere: a server whose certificate is not known is a database that cannot be asked, and so is a wrong
// password; neither answer says where the database is or who asked.
func TestMySQLThePasswordNeedsTLS(t *testing.T) {
	w := newWorld(t)
	d := w.stock()
	for name, change := range map[string]func(*direct.Options){"an unknown certificate": func(o *direct.Options) { o.LoopbackPlaintext = false }, "another account": func(o *direct.Options) { o.User = "nobody_there" }, "no server": func(o *direct.Options) { o.Port = 1 }} {
		w.Configure = change
		s := w.Source(d)
		if e := s.Check(context.Background()); !errors.Is(e, r.ErrUnavailable) || strings.Contains(e.Error(), w.Connect.Host) || strings.Contains(e.Error(), "nobody") {
			t.Fatal(name, e)
		}
		w.Fails = nil
		if _, e := directtest.Ask(s, "all", d, directtest.Query(d, "*")); !errors.Is(e, r.ErrUnavailable) || w.Fails[0].Code != direct.CodeUnavailable {
			t.Fatal(name, e, w.Fails)
		}
	}
}
