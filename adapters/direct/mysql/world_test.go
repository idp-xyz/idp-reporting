package mysql_test

import (
	"database/sql"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"

	my "github.com/go-sql-driver/mysql"

	"idp.local/reporting/adapters/direct"
	"idp.local/reporting/adapters/direct/directtest"
	"idp.local/reporting/adapters/direct/mysql"
	r "idp.local/reporting/reporting"
)

// world is a business database of a test's own and an account that can read it and nothing else, on a throwaway server.
type world struct {
	*directtest.World
	admin *sql.DB
}

func newWorld(t *testing.T) *world {
	t.Helper()
	address := os.Getenv("REPORTING_MYSQL_TEST_ADDRESS")
	if address == "" {
		if os.Getenv("REPORTING_MYSQL_REQUIRE") == "1" {
			t.Fatal("the required MySQL address is missing")
		}
		t.Skip("the MySQL direct source was not run: REPORTING_MYSQL_TEST_ADDRESS is required")
	}
	host, text, e := net.SplitHostPort(address)
	port, bad := strconv.Atoi(text)
	if e != nil || bad != nil || host != "127.0.0.1" {
		t.Fatal("the MySQL address must be a throwaway server on 127.0.0.1")
	}
	c := my.NewConfig()
	c.Net, c.Addr, c.User = "tcp", address, "root"
	if e = c.Apply(my.Charset("utf8mb4", "")); e != nil {
		t.Fatal(e)
	}
	c.Params = map[string]string{"time_zone": "'+00:00'"}
	connector, e := my.NewConnector(c)
	if e != nil {
		t.Fatal(e)
	}
	admin := sql.OpenDB(connector)
	admin.SetMaxOpenConns(4)
	id := r.NewID()[:12]
	w := &world{admin: admin, World: (&directtest.World{T: t, Schema: "direct_" + id, Password: "direct-test", Engines: map[string]direct.Open{mysql.Engine: mysql.Open},
		Connect: direct.Options{Engine: mysql.Engine, Host: host, Port: port, Database: "direct_" + id, User: "direct_ro_" + id}}).Prepare()}
	w.Exec, w.Create, w.RawRows = w.exec, w.create, w.rawRows
	t.Cleanup(func() {
		_, _ = admin.Exec("DROP DATABASE IF EXISTS " + w.Schema)
		_, _ = admin.Exec("DROP USER IF EXISTS " + w.Connect.User)
		_ = admin.Close()
	})
	w.Exec("CREATE DATABASE " + w.Schema)
	w.Exec("CREATE USER " + w.Connect.User + " IDENTIFIED BY 'direct-test'")
	w.Exec("GRANT SELECT ON `" + strings.ReplaceAll(w.Schema, "_", `\_`) + "`.* TO " + w.Connect.User)
	return w
}

// exec runs a statement as the owner of the database; S. stands for the test's schema.
func (w *world) exec(text string, args ...any) {
	w.T.Helper()
	if _, e := w.admin.Exec(strings.ReplaceAll(text, "S.", w.Schema+"."), args...); e != nil {
		w.T.Fatalf("%s: %v", text, e)
	}
}

// The kinds of a directtest.Field. A uuid is a text here, and a flag is what BOOLEAN makes.
var kinds = map[string]string{"code": "VARCHAR(8)", "text": "VARCHAR(200)", "long": "BIGINT", "uuid": "CHAR(36) CHARACTER SET ascii", "state": "ENUM('draft','shipped')", "flag": "BOOLEAN", "char4": "CHAR(4)", "date": "DATE",
	"instant": "TIMESTAMP(6)", "clock": "DATETIME(6)", "int": "INT", "quantity": "DECIMAL(20,6)", "money": "DECIMAL(40,2)", "price": "DECIMAL(12,4)", "number": "DECIMAL(12,1)"}

func (w *world) create(table string, fields []directtest.Field, rows [][]string) {
	w.T.Helper()
	columns := []string{}
	for _, f := range fields {
		kind := kinds[f.Kind] + " NULL"
		if !f.Nullable {
			kind = kinds[f.Kind] + " NOT NULL"
		}
		columns = append(columns, f.Name+" "+kind)
	}
	w.exec("CREATE TABLE S." + table + " (" + strings.Join(columns, ", ") + ")")
	for _, row := range rows {
		args := []any{}
		for i, v := range row {
			switch kind := fields[i].Kind; {
			case v == directtest.None:
				args = append(args, nil)
			case kind == "flag":
				args = append(args, v == "true")
			case kind == "instant" || kind == "clock":
				args = append(args, strings.TrimSuffix(strings.Replace(v, "T", " ", 1), "Z"))
			default:
				args = append(args, v)
			}
		}
		w.exec("INSERT INTO S."+table+" VALUES (?"+strings.Repeat(",?", len(row)-1)+")", args...)
	}
}

func (w *world) rawRows(table string, columns []direct.SourceColumn) [][]*string {
	w.T.Helper()
	selected := []string{}
	for _, c := range columns {
		name := "`" + c.Name + "`"
		switch c.Family {
		case direct.FamilyInstant:
			name = "DATE_FORMAT(" + name + ", '%Y-%m-%dT%H:%i:%s.%fZ')"
		case direct.FamilyTime:
			name = "DATE_FORMAT(" + name + ", '%Y-%m-%dT%H:%i:%s.%f')"
		case direct.FamilyBoolean:
			name = "IF(" + name + ", 'true', IF(" + name + " IS NULL, NULL, 'false'))"
		}
		selected = append(selected, name)
	}
	rows, e := w.admin.Query("SELECT " + strings.Join(selected, ",") + " FROM " + w.Schema + "." + table)
	if e != nil {
		w.T.Fatal(e)
	}
	defer rows.Close()
	var out [][]*string
	for rows.Next() {
		row, into := make([]*string, len(columns)), make([]any, len(columns))
		for i := range row {
			into[i] = &row[i]
		}
		if e = rows.Scan(into...); e != nil {
			w.T.Fatal(e)
		}
		out = append(out, row)
	}
	if e = rows.Err(); e != nil {
		w.T.Fatal(e)
	}
	return out
}

// TestMySQLMeansWhatThePlatformMeans is the suite of every backend.
func TestMySQLMeansWhatThePlatformMeans(t *testing.T) {
	newWorld(t) // without a database this test skips, and not only its parts
	directtest.Run(t, func(t *testing.T) *directtest.World { return newWorld(t).World })
}
