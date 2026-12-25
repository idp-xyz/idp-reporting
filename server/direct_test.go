package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"idp.local/reporting/adapters/direct"
	r "idp.local/reporting/reporting"
)

const testReaderPass = "READER-PASSWORD-Zq7-never-shown"

// directWorld is a world whose one connection reads a real PostgreSQL database itself (S31-A): a schema and an account of the test's own in
// the source fixture database, a table of stock, and the datasets in a file.
type directWorld struct {
	*world
	run          func(sql string) error // as the owner of the database
	schema, role string
	options      map[string]any
}

func newDirectWorld(t *testing.T) *directWorld {
	t.Helper()
	dsn := os.Getenv("REPORTING_S01_SOURCE_DSN")
	if dsn == "" {
		if os.Getenv("REPORTING_S01_REQUIRE_PG") == "1" {
			t.Fatal("the required source PostgreSQL DSN is missing")
		}
		t.Skip("REPORTING_S01_SOURCE_DSN is required")
	}
	admin, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal("the source could not open")
	}
	id := r.NewID()[:12]
	d := &directWorld{world: newWorld(t), schema: "srv_" + id, role: "srv_ro_" + id}
	d.run = func(sql string) error { _, err := admin.Exec(context.Background(), sql); return err }
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE; DROP OWNED BY %s; DROP ROLE IF EXISTS %s", d.schema, d.role, d.role))
		admin.Close()
	})
	d.exec(t, "CREATE ROLE "+d.role+" LOGIN PASSWORD '"+testReaderPass+"'")
	c := admin.Config().ConnConfig
	d.fill(t, "postgresql", c.Host, int(c.Port), c.Database, "GRANT USAGE ON SCHEMA S TO "+d.role+"; GRANT SELECT ON S.stock TO "+d.role)
	return d
}

// newMySQLWorld is the same on a throwaway MySQL (S31-D).
func newMySQLWorld(t *testing.T) *directWorld {
	t.Helper()
	address := os.Getenv("REPORTING_MYSQL_TEST_ADDRESS")
	if address == "" {
		if os.Getenv("REPORTING_MYSQL_REQUIRE") == "1" {
			t.Fatal("the required MySQL address is missing")
		}
		t.Skip("REPORTING_MYSQL_TEST_ADDRESS is required")
	}
	host, text, err := net.SplitHostPort(address)
	port, bad := strconv.Atoi(text)
	if err != nil || bad != nil || host != "127.0.0.1" {
		t.Fatal("the MySQL address must be a throwaway server on 127.0.0.1")
	}
	admin, err := sql.Open("mysql", "root@tcp("+address+")/?charset=utf8mb4")
	if err != nil {
		t.Fatal("the source could not open")
	}
	id := r.NewID()[:12]
	d := &directWorld{world: newWorld(t), schema: "srv" + id, role: "srv_ro_" + id}
	d.run = func(text string) error { _, err := admin.Exec(text); return err }
	t.Cleanup(func() {
		_ = d.run("DROP DATABASE IF EXISTS " + d.schema)
		_ = d.run("DROP USER IF EXISTS " + d.role)
		_ = admin.Close()
	})
	d.exec(t, "CREATE USER "+d.role+" IDENTIFIED BY '"+testReaderPass+"'")
	d.fill(t, "mysql", host, port, d.schema, "GRANT SELECT ON S.stock TO "+d.role)
	return d
}

// fill makes the table, and the server's configuration of a connection to it.
func (d *directWorld) fill(t *testing.T, engine, host string, port int, database, grant string) {
	t.Helper()
	d.exec(t, "CREATE SCHEMA S")
	d.exec(t, "CREATE TABLE S.stock (warehouse varchar(20) NOT NULL, item varchar(20) NOT NULL, qty numeric(30,3) NOT NULL)")
	d.exec(t, "INSERT INTO S.stock VALUES ('1000','螺栓',1.5),('1000','垫片',9007199254740993.01),('1100','轴承',7)")
	d.exec(t, grant)
	d.options = map[string]any{"engine": engine, "host": host, "port": port, "database": database, "user": d.role, "auth_env": "WMS_READER", "loopback_plaintext": true,
		"schemas": []string{d.schema}, "datasets_file": filepath.Join(d.dir, "datasets.json")}
	d.datasets(t, d.stock())
	d.finance = "wms"
	d.env = map[string]string{"WMS_READER": testReaderPass}
	d.reg = DefaultRegistry()
	d.cfg.AllowSimulator = false
	d.connect()
	d.bind(t, map[string][]string{"wms": {"1000"}})
}

func (d *directWorld) exec(t *testing.T, sql string) {
	t.Helper()
	if err := d.run(strings.NewReplacer("SCHEMA S", "SCHEMA "+d.schema, "S.", d.schema+".").Replace(sql)); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func (d *directWorld) stock() direct.Definition {
	return direct.Definition{ID: "stock", Name: "库存", Relation: direct.Relation{Schema: d.schema, Name: "stock"}, Timezone: "Asia/Shanghai", Scope: "warehouse", Columns: []direct.Column{
		{ID: "item", Label: "物料", Role: "dimension", Type: "string", Source: "item"},
		{ID: "qty", Label: "数量", Role: "metric", Type: "decimal", Scale: 2, Source: "qty", Aggregation: "sum"}},
		Sorts: []r.SortSpec{{Field: "qty", Directions: []string{"asc", "desc"}}}}
}

func (d *directWorld) datasets(t *testing.T, list ...direct.Definition) {
	t.Helper()
	out := []any{}
	for _, x := range list {
		out = append(out, map[string]any{"version": "1", "definition": x})
	}
	b, _ := json.Marshal(map[string]any{"schema_version": "1.0", "datasets": out})
	replaceFile(t, filepath.Join(d.dir, "datasets.json"), b, 0o644)
}

func (d *directWorld) connect() {
	raw, _ := json.Marshal(d.options)
	d.cfg.Connections = []ConnectionConfig{{Tenant: testTenant, Integration: "wms", SourceTenant: "main", Adapter: DirectAdapter, Options: raw}}
}

// bind writes the bindings: the test's person with these companies.
func (d *directWorld) bind(t *testing.T, companies map[string][]string, roles ...string) {
	t.Helper()
	b := map[string]any{"subject": testSubject, "client_id": testClient, "tenant": testTenant, "integrations": []string{"wms"}}
	if companies != nil {
		b["companies"] = companies
	}
	if len(roles) > 0 {
		b["roles"] = roles
	}
	raw, _ := json.Marshal([]any{b})
	replaceFile(t, d.binds, raw, 0o644)
}

func (d *directWorld) query(companies ...string) r.QuerySpec {
	ds := d.stock().Dataset("1")
	zone, _ := time.LoadLocation(ds.Timezone)
	return r.Normalize(r.QuerySpec{SchemaVersion: "1.0", Integration: "wms", Dataset: ds.Ref, Companies: companies, Metrics: ds.Metrics, Dimensions: ds.Dimensions, AsOf: time.Now().In(zone).Format("2006-01-02"),
		Timezone: ds.Timezone, Sort: []r.Sort{{Field: "qty", Direction: "asc"}}, Page: r.PageSpec{Limit: 50}})
}

// The shipped server on a business database, with no code of the host's own: the person's companies come from the bindings, the rows are
// exact, the result says what kind of data it is, a reload changes whose rows are shown, and no line or answer carries the password, the
// address or the account.
func TestTheShippedServerReadsADatabaseItself(t *testing.T) {
	theShippedServerReads(t, newDirectWorld(t))
}

func TestTheShippedServerReadsMySQLItself(t *testing.T) {
	theShippedServerReads(t, newMySQLWorld(t))
}

func theShippedServerReads(t *testing.T, d *directWorld) {
	t.Helper()
	rep, err := Check(d.cfg, d.reg, d.getenv)
	if err != nil || rep.Direct != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	s := startWorld(t, d.world)
	if ev := s.log.events(t, "direct_source"); len(ev) != 1 || ev[0]["outcome"] != "read_only" || ev[0]["integration"] != "wms" {
		t.Fatalf("%v", ev)
	}
	token := mint(t, d.keys[0], claims{})
	status, _, body := s.do(t, "GET", api+"/catalog?integration_id=wms", token, nil)
	if status != 200 || !strings.Contains(string(body), `"data_class":"direct-read"`) || !strings.Contains(string(body), `"label":"物料"`) || strings.Contains(string(body), d.schema) || strings.Contains(string(body), "warehouse") {
		t.Fatalf("catalog: %d %s", status, body)
	}
	status, _, body = s.do(t, "GET", api+"/companies?integration_id=wms", token, nil)
	if status != 200 || strings.TrimSpace(string(body)) != `{"supported":true,"partial":false,"companies":[{"id":"1000","name":"1000"}]}` {
		t.Fatalf("companies: %d %s", status, body)
	}
	ask := func(companies ...string) (int, r.Result, string) {
		t.Helper()
		status, _, body := s.do(t, "POST", api+"/queries", token, d.query(companies...))
		var result r.Result
		_ = json.Unmarshal(body, &result)
		return status, result, string(body)
	}
	status, result, text := ask("1000")
	if status != 200 || len(result.Rows) != 2 || result.Rows[0][0] != r.Text("螺栓") || result.Rows[1][1] != r.Text("9007199254740993.01") || result.Totals["qty"] != r.Text("9007199254740994.51") {
		t.Fatalf("query: %d %s", status, text)
	}
	for _, refused := range [][]string{{"1100"}, {"1000", "1100"}, {"*"}} {
		if status, _, text = ask(refused...); status != 403 || !strings.Contains(text, "AUTH_SCOPE_DENIED") {
			t.Errorf("%v: %d %s", refused, status, text)
		}
	}
	// A reload is what a person may see from then on, of new results and of the one already made.
	d.bind(t, map[string][]string{"wms": {"1100"}})
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	if ev := s.log.events(t, "reload"); len(ev) == 0 || fmt.Sprint(ev[len(ev)-1]["bindings_changed"]) != "1" {
		t.Errorf("the reload does not count the changed companies: %v", ev)
	}
	if status, _, text = ask("1000"); status != 403 {
		t.Errorf("a company taken away: %d %s", status, text)
	}
	if status, result, text = ask("1100"); status != 200 || len(result.Rows) != 1 || result.Totals["qty"] != r.Text("7.00") {
		t.Errorf("a company given: %d %s", status, text)
	}
	// Bindings that do not say whose rows are refused as a whole; what is in force stays.
	for name, companies := range map[string]map[string][]string{"no companies": nil, "of no product of the binding": {"erp": {"1000"}}} {
		d.bind(t, companies)
		var refused *ReloadError
		if err := s.Reload(); !errors.As(err, &refused) || name == "no companies" && refused.Code != CodeIssuerBindingCompanies {
			t.Errorf("%s: %v", name, err)
		}
		if status, _, text = ask("1100"); status != 200 {
			t.Errorf("%s changed what is in force: %d %s", name, status, text)
		}
	}
	// The administrator sees whose rows each person reads.
	d.bind(t, map[string][]string{"wms": {"*"}}, "viewer", "administrator")
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	status, _, body = s.do(t, "GET", api+"/admin/configuration", token, nil)
	if status != 200 || !strings.Contains(string(body), `"companies":{"wms":["*"]}`) || strings.Contains(string(body), d.role) || strings.Contains(string(body), `"options"`) {
		t.Errorf("the administrator's view: %d %s", status, body)
	}
	if status, result, text = ask("*"); status != 200 || len(result.Rows) != 3 {
		t.Errorf("everything: %d %s", status, text)
	}
	// A source that no longer fits: the reader hears of an integrity failure, the operator's log says of which column and why.
	d.exec(t, "INSERT INTO S.stock VALUES ('1000','坏',5081726354.005)")
	if status, _, text = ask("*"); status == 200 || !strings.Contains(text, "INTEGRITY_FAILURE") || strings.Contains(text, "5081726354") || strings.Contains(text, direct.CodeValueMisfit) {
		t.Errorf("a value that does not fit: %d %s", status, text)
	}
	if ev := s.log.events(t, "direct_read_failed"); len(ev) != 1 || ev[0]["code"] != direct.CodeValueMisfit || ev[0]["column"] != "qty" || ev[0]["dataset"] != "stock" || ev[0]["integration"] != "wms" {
		t.Errorf("the operator's line: %v", ev)
	}
	for _, secret := range []string{testReaderPass, d.role, d.schema, "5081726354", "螺栓"} {
		if strings.Contains(s.log.String(), secret) {
			t.Errorf("the log carries %q", secret)
		}
	}
}

// The shipped server without a datasets file: the datasets are made over the API by the modelers the bindings name, published by the second
// of them, and read by a person with the person's own companies, until the version is withdrawn (S31-B).
func TestTheShippedServerServesTheDatasetsItsModelersPublish(t *testing.T) {
	d := newDirectWorld(t)
	delete(d.options, "datasets_file")
	d.connect()
	bindings := []any{}
	for _, b := range []struct {
		subject   string
		roles     []string
		companies []string
	}{{"ada", []string{"modeler"}, []string{"1000"}}, {"bob", []string{"viewer", "modeler"}, []string{"*"}}, {"vera", []string{"viewer"}, []string{"1100"}}} {
		bindings = append(bindings, map[string]any{"subject": b.subject, "client_id": testClient, "tenant": testTenant, "integrations": []string{"wms"}, "roles": b.roles, "companies": map[string][]string{"wms": b.companies}})
	}
	raw, _ := json.Marshal(bindings)
	replaceFile(t, d.binds, raw, 0o644)
	if rep, err := Check(d.cfg, d.reg, d.getenv); err != nil || rep.Direct != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	s := startWorld(t, d.world)
	want := func(who, method, path string, body any, status int, holds ...string) string {
		t.Helper()
		got, _, b := s.do(t, method, api+path, mint(t, d.keys[0], claims{Sub: who}), body)
		if got != status {
			t.Fatalf("%s %s %s: %d %s, want %d", who, method, path, got, b, status)
		}
		for _, h := range holds {
			if !strings.Contains(string(b), h) {
				t.Errorf("%s %s %s: %s, want %s", who, method, path, b, h)
			}
		}
		return string(b)
	}
	const product = "/data-sources/wms"
	def := d.stock()
	today := d.query("1000").AsOf
	want("vera", "GET", "/catalog?integration_id=wms", nil, 200, "[]")
	want("vera", "GET", "/data-sources", nil, 403, "AUTH_ROLE_DENIED")
	want("ada", "GET", "/data-sources", nil, 200, `{"integration_id":"wms","datasets":"platform"}`)
	want("ada", "GET", product+"/relations", nil, 200, `"name":"stock","kind":"table"`)
	want("ada", "GET", product+"/columns?schema="+d.schema+"&name=stock", nil, 200, `{"name":"qty","type":"numeric(30,3)","family":"decimal","nullable":false}`)
	want("ada", "POST", product+"/checks", map[string]any{"definition": def}, 200, `{"problems":[]}`)
	if rows := want("ada", "POST", product+"/previews", map[string]any{"definition": def, "companies": []string{"1000"}, "as_of": today}, 200, `"9007199254740993.01"`); strings.Contains(rows, "轴承") {
		t.Error("a preview shows another company's row:", rows)
	}
	want("ada", "POST", product+"/previews", map[string]any{"definition": def, "companies": []string{"1100"}, "as_of": today}, 403)
	coarse := d.stock()
	coarse.Columns = append([]direct.Column{}, coarse.Columns...)
	coarse.Columns[1].Scale = 0
	want("ada", "POST", product+"/previews", map[string]any{"definition": coarse, "companies": []string{"1000"}, "as_of": today}, 200, `"rows":[]`, `"problem":{"path":"columns[1]","column":"qty","code":"VALUE_DOES_NOT_FIT"}`)
	want("ada", "POST", product+"/datasets", map[string]any{"expected_version": 0, "definition": def}, 201)
	publish := map[string]any{"action": "publish", "version": 1, "expected_revision": 0}
	want("ada", "POST", product+"/datasets/stock/release", publish, 409, "APPROVAL_REQUIRED")
	want("vera", "POST", product+"/datasets/stock/release", publish, 403, "AUTH_ROLE_DENIED")
	want("bob", "POST", product+"/datasets/stock/release", publish, 200, `"published_versions":[1]`)
	want("vera", "GET", "/catalog?integration_id=wms", nil, 200, `"name":"库存"`)
	want("vera", "POST", "/queries", d.query("1100"), 200, `[["轴承","7.00"]]`)
	want("vera", "POST", "/queries", d.query("1000"), 403)
	// The view changes under the published version: the reading fails, and the version that is to replace it is held to what is there now.
	d.exec(t, "ALTER TABLE S.stock RENAME COLUMN qty TO on_hand")
	want("vera", "POST", "/queries", d.query("1100"), 409, "INTEGRITY_FAILURE")
	want("bob", "POST", product+"/checks", map[string]any{"definition": def}, 200, `{"path":"columns[1].source","column":"qty","code":"COLUMN_MISSING"}`)
	want("bob", "POST", product+"/datasets", map[string]any{"expected_version": 1, "definition": def}, 201)
	want("ada", "POST", product+"/datasets/stock/release", map[string]any{"action": "publish", "version": 2, "expected_revision": 1}, 400, "COLUMN_MISSING")
	def.Columns[1].Source = "on_hand"
	want("bob", "POST", product+"/datasets", map[string]any{"expected_version": 2, "definition": def}, 201)
	want("ada", "POST", product+"/datasets/stock/release", map[string]any{"action": "publish", "version": 3, "expected_revision": 1}, 200, `"published_versions":[1,3]`)
	next := d.query("1100")
	next.Dataset.Version, next.Metrics[0].Version = "3", "3"
	want("vera", "POST", "/queries", next, 200, `[["轴承","7.00"]]`)
	want("bob", "POST", product+"/datasets/stock/release", map[string]any{"action": "withdraw", "version": 3, "expected_revision": 2}, 200)
	want("vera", "POST", "/queries", next, 422, "UNSUPPORTED_COMBINATION")
	for _, secret := range []string{testReaderPass, d.role, "轴承"} {
		if strings.Contains(s.log.String(), secret) {
			t.Errorf("the log carries %q", secret)
		}
	}
}

// An account that can write refuses the start and says why; a database that does not answer does not, and says so.
func TestTheStartHoldsTheAccountToReading(t *testing.T) {
	d := newDirectWorld(t)
	start := func() (string, string, error) {
		ctx, cancel := context.WithCancel(context.Background())
		lb := &logBuffer{}
		s, err := Start(ctx, d.cfg, d.reg, d.getenv, lb, WithStoreForTests(NewMemoryStoreForTests(time.Now)))
		cancel()
		if s != nil {
			<-s.Done()
		}
		text := ""
		if err != nil {
			text = err.Error()
		}
		return text, lb.String(), err
	}
	d.exec(t, "GRANT INSERT ON S.stock TO "+d.role)
	text, log, err := start()
	if err == nil || !strings.Contains(text, "must only read") || !strings.Contains(text, d.schema+".stock") || strings.Contains(text+log, testReaderPass) {
		t.Fatalf("%v", err)
	}
	d.exec(t, "REVOKE INSERT ON S.stock FROM "+d.role)
	d.options["port"] = 1
	d.connect()
	text, log, err = start()
	if err != nil || !strings.Contains(log, `"outcome":"unchecked"`) || strings.Contains(text+log, testReaderPass) {
		t.Fatalf("a database that does not answer: %v %s", err, log)
	}
}

// check-connections asks the databases themselves: the account, and each dataset against the source as it is, all problems at once.
func TestCheckConnectionsAsksTheDatabases(t *testing.T) { checkConnections(t, newDirectWorld(t)) }

func TestCheckConnectionsAsksMySQL(t *testing.T) { checkConnections(t, newMySQLWorld(t)) }

func checkConnections(t *testing.T, d *directWorld) {
	t.Helper()
	run := func() (int, string) {
		path := writeConfigFile(t, d.world)
		var out, errs bytes.Buffer
		code := Execute(context.Background(), []string{"reporting-server", "check-connections", "-config", path}, d.reg, d.getenv, &out, &errs, nil)
		if strings.Contains(out.String()+errs.String(), testReaderPass) {
			t.Fatal("the password is printed")
		}
		return code, out.String() + errs.String()
	}
	if code, text := run(); code != 0 || text != "wms: the account only reads\nwms: stock@1 fits\n" {
		t.Fatalf("%d %s", code, text)
	}
	bad := d.stock()
	bad.ID, bad.Scope, bad.Columns[1].Source = "bad", "nowhere", "nothing"
	d.datasets(t, d.stock(), bad)
	if code, text := run(); code != 1 || !strings.Contains(text, "wms: stock@1 fits\n") || !strings.Contains(text, "wms: bad@1: scope: COLUMN_MISSING\n") || !strings.Contains(text, "wms: bad@1: columns[1].source (qty): COLUMN_MISSING\n") || !strings.Contains(text, "2 problem(s)") {
		t.Fatalf("%d %s", code, text)
	}
	d.exec(t, "GRANT DELETE ON S.stock TO "+d.role)
	if code, text := run(); code != 1 || !strings.Contains(text, "wms: refused, the account must only read: ") {
		t.Fatalf("%d %s", code, text)
	}
	d.options["port"] = 1
	d.connect()
	if code, text := run(); code != 1 || !strings.Contains(text, "wms: the database cannot be asked") {
		t.Fatalf("%d %s", code, text)
	}
	d.cfg.Connections[0].Adapter, d.cfg.Connections[0].Options = "sim", json.RawMessage(`{}`)
	d.cfg.AllowSimulator = true
	d.reg = nil
	d.reg = d.registry()
	if code, text := run(); code != 0 || text != "no direct connection is configured\n" {
		t.Fatalf("%d %s", code, text)
	}
}

// check-config says offline what a start would refuse of a direct connection: its options, its datasets file, and bindings that do not say
// whose rows. A binding says companies of a directly read product and of no other.
func TestCheckConfigReadsTheDirectConnections(t *testing.T) {
	d := newDirectWorld(t)
	refusal := func() string {
		_, err := Check(d.cfg, d.reg, d.getenv)
		if err == nil {
			return ""
		}
		if strings.Contains(err.Error(), testReaderPass) {
			t.Fatal("the password is shown")
		}
		return err.Error()
	}
	if got := refusal(); got != "" {
		t.Fatal(got)
	}
	d.bind(t, nil)
	if got := refusal(); !strings.Contains(got, "1 product(s) of the bindings say their companies wrongly") {
		t.Error(got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := Start(ctx, d.cfg, d.reg, d.getenv, &logBuffer{}, WithStoreForTests(NewMemoryStoreForTests(time.Now))); err == nil || !strings.Contains(err.Error(), "say their companies wrongly") {
		t.Errorf("the start: %v", err)
	}
	d.bind(t, map[string][]string{"wms": {"1000"}})
	d.options["schemas"] = []string{"elsewhere"}
	d.connect()
	if got := refusal(); !strings.Contains(got, `the direct connection of integration "wms"`) || !strings.Contains(got, "must be in one of the schemas") {
		t.Error(got)
	}
	w := newWorld(t)
	raw, _ := json.Marshal([]any{map[string]any{"subject": testSubject, "client_id": testClient, "tenant": testTenant, "integrations": []string{w.finance}, "companies": map[string][]string{w.finance: {"1000"}}}})
	writeFile(t, w.binds, raw, 0o644)
	if _, err := Check(w.cfg, w.registry(), w.getenv); err == nil || !strings.Contains(err.Error(), "no other product may have one") {
		t.Errorf("companies of a product that decides them itself: %v", err)
	}
}

// What the platform keeps of a direct read is emptied once it has expired, by every server, at the tick of its own loop.
func TestTheServerEmptiesExpiredReads(t *testing.T) {
	d := newDirectWorld(t)
	tick, asked := make(chan time.Time), time.Duration(0)
	clock := newFakeClock() // the server reads it while the test moves it
	store := NewMemoryStoreForTests(clock.Now)
	s := startWith(t, d.world, WithStoreForTests(store), WithPollIntervalForTests(5*time.Millisecond), WithClearTickForTests(func(every time.Duration) (<-chan time.Time, func()) { asked = every; return tick, func() {} }))
	if status, _, body := s.do(t, "POST", api+"/queries", mint(t, d.keys[0], claims{}), d.query("1000")); status != 200 {
		t.Fatalf("%d %s", status, body)
	}
	tick <- clock.Now()
	tick <- clock.Now() // the first tick was served before the second was taken
	if ev := s.log.events(t, "direct_reads_cleared"); len(ev) != 0 {
		t.Fatalf("a read in force was emptied: %v", ev)
	}
	clock.Advance(direct.ReadLifetime + time.Second)
	tick <- clock.Now()
	tick <- clock.Now()
	if ev := s.log.events(t, "direct_reads_cleared"); len(ev) != 1 || fmt.Sprint(ev[0]["reads"]) != "1" || asked != time.Minute {
		t.Fatalf("%v every %s", ev, asked)
	}
}
