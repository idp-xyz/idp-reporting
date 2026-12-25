package pgsql_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"idp.local/reporting/adapters/direct"
	"idp.local/reporting/adapters/direct/directtest"
	"idp.local/reporting/adapters/direct/pgsql"
	r "idp.local/reporting/reporting"
)

// world is a business database of a test's own: a schema and an account in the source fixture database, both with names of its own, so that
// tests of several packages use the one server at once. The account can read the schema and nothing else.
type world struct {
	*directtest.World
	admin *pgxpool.Pool
}

func newWorld(t *testing.T) *world {
	t.Helper()
	dsn := os.Getenv("REPORTING_S01_SOURCE_DSN")
	if dsn == "" {
		if os.Getenv("REPORTING_S01_REQUIRE_PG") == "1" {
			t.Fatal("the required source PostgreSQL DSN is missing")
		}
		t.Skip("the PostgreSQL direct source was not run: REPORTING_S01_SOURCE_DSN is required")
	}
	c, e := pgxpool.ParseConfig(dsn)
	if e != nil || c.ConnConfig.Host != "127.0.0.1" || !strings.HasPrefix(c.ConnConfig.Database, "reporting_source_test_s01") {
		t.Fatal("the source DSN must be a fixture database on 127.0.0.1")
	}
	c.MaxConns = 4
	admin, e := pgxpool.NewWithConfig(context.Background(), c)
	if e != nil {
		t.Fatal(e)
	}
	id := r.NewID()[:12]
	w := &world{admin: admin, World: (&directtest.World{T: t, Schema: "direct_" + id, Password: "direct-test", Engines: map[string]direct.Open{pgsql.Engine: pgsql.Open},
		Connect: direct.Options{Engine: pgsql.Engine, Host: c.ConnConfig.Host, Port: int(c.ConnConfig.Port), Database: c.ConnConfig.Database, User: "direct_ro_" + id}}).Prepare()}
	w.Exec, w.Create, w.RawRows = w.exec, w.create, w.rawRows
	role := w.Connect.User
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE; DROP OWNED BY %s; DROP ROLE IF EXISTS %s", w.Schema, role, role))
		admin.Close()
	})
	w.Exec("CREATE ROLE " + role + " LOGIN PASSWORD 'direct-test'")
	w.Exec("CREATE SCHEMA " + w.Schema)
	w.Exec("GRANT USAGE ON SCHEMA " + w.Schema + " TO " + role)
	w.Exec("ALTER DEFAULT PRIVILEGES IN SCHEMA " + w.Schema + " GRANT SELECT ON TABLES TO " + role)
	return w
}

// exec runs a statement as the owner of the database; S. stands for the test's schema.
func (w *world) exec(sql string, args ...any) {
	w.T.Helper()
	if _, e := w.admin.Exec(context.Background(), strings.ReplaceAll(sql, "S.", w.Schema+"."), args...); e != nil {
		w.T.Fatalf("%s: %v", sql, e)
	}
}

// The kinds of a directtest.Field: an enumeration, a domain and a uuid among them, which PostgreSQL has.
var kinds = map[string]string{"code": "varchar(8)", "text": "text", "long": "bigint", "uuid": "uuid", "state": "S.state", "flag": "boolean", "char4": "char(4)", "date": "date", "instant": "timestamptz", "clock": "timestamp",
	"int": "int", "quantity": "S.quantity", "money": "numeric", "price": "numeric(12,4)", "number": "numeric"}

func (w *world) create(table string, fields []directtest.Field, rows [][]string) {
	w.T.Helper()
	columns, values := []string{}, []string{}
	for i, f := range fields {
		switch f.Kind {
		case "state":
			w.exec("CREATE TYPE S.state AS ENUM ('draft','shipped')")
		case "quantity":
			w.exec("CREATE DOMAIN S.quantity AS numeric(20,6) CHECK (VALUE > -100)")
		}
		kind := kinds[f.Kind]
		if !f.Nullable {
			kind += " NOT NULL"
		}
		columns = append(columns, f.Name+" "+kind)
		values = append(values, fmt.Sprintf("$%d::text::%s", i+1, kinds[f.Kind]))
	}
	w.exec("CREATE TABLE S." + table + " (" + strings.Join(columns, ", ") + ")")
	for _, row := range rows {
		args := []any{}
		for _, v := range row {
			if v == directtest.None {
				args = append(args, nil)
			} else {
				args = append(args, v)
			}
		}
		w.exec("INSERT INTO S."+table+" VALUES ("+strings.Join(values, ",")+")", args...)
	}
}

func (w *world) rawRows(table string, columns []direct.SourceColumn) [][]*string {
	w.T.Helper()
	selected := []string{}
	for _, c := range columns {
		name := `"` + c.Name + `"`
		switch c.Family {
		case direct.FamilyInstant:
			name = `to_char(` + name + ` AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US')||'Z'`
		case direct.FamilyTime:
			name = `to_char(` + name + `, 'YYYY-MM-DD"T"HH24:MI:SS.US')`
		default:
			name += "::text"
		}
		selected = append(selected, name)
	}
	rows, e := w.admin.Query(context.Background(), "SELECT "+strings.Join(selected, ",")+" FROM "+w.Schema+"."+table)
	if e != nil {
		w.T.Fatal(e)
	}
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

// TestTheStatementMeansWhatThePlatformMeans is the suite of every backend.
func TestTheStatementMeansWhatThePlatformMeans(t *testing.T) {
	newWorld(t) // without a database this test skips, and not only its parts
	directtest.Run(t, func(t *testing.T) *directtest.World { return newWorld(t).World })
}
