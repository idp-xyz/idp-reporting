package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"idp.local/reporting/adapters/direct"
	r "idp.local/reporting/reporting"
)

// newAPIWorld is a world whose one connection asks an API itself (S31-E): one request, stock, that answers every company's rows and says how
// many there are. status is what the API answers with, rows its rows.
func newAPIWorld(t *testing.T) (d *directWorld, rows *atomic.Pointer[string], status *atomic.Int32) {
	t.Helper()
	rows, status = &atomic.Pointer[string]{}, &atomic.Int32{}
	status.Store(200)
	text := `{"warehouse":"1000","item":"螺栓","qty":1.5},{"warehouse":"1000","item":"垫片","qty":9007199254740993.01},{"warehouse":"1100","item":"轴承","qty":"7"}`
	rows.Store(&text)
	erp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if code := int(status.Load()); code != 200 || req.Header.Get("X-Api-Key") != testReaderPass || req.URL.RequestURI() != "/erp/stock?size=5000" {
			http.Error(w, "no", max(code, 401))
			return
		}
		list := *rows.Load()
		_, _ = fmt.Fprintf(w, `{"total":%d,"items":[%s]}`, strings.Count(list, `"warehouse"`), list)
	}))
	t.Cleanup(erp.Close)
	d = &directWorld{world: newWorld(t), schema: "no_schema", role: "no_account"}
	d.options = map[string]any{"engine": "api", "base_url": erp.URL + "/erp/", "loopback_plaintext": true, "auth": "header", "auth_header": "X-Api-Key", "auth_env": "WMS_READER", "datasets_file": filepath.Join(d.dir, "datasets.json"),
		"requests": map[string]any{"stock": map[string]any{"path": "stock?size=5000", "rows": "items", "whole": map[string]any{"count": "total"}, "columns": []any{
			map[string]any{"name": "warehouse", "type": "string"}, map[string]any{"name": "item", "type": "string"}, map[string]any{"name": "qty", "type": "decimal"}}}}}
	def := d.stock()
	def.Relation = direct.Relation{Query: "stock"}
	d.datasets(t, def)
	d.finance, d.env, d.reg = "wms", map[string]string{"WMS_READER": testReaderPass}, DefaultRegistry()
	d.cfg.AllowSimulator = false
	d.connect()
	d.bind(t, map[string][]string{"wms": {"1000"}})
	return d, rows, status
}

// The shipped server on an API, with no code of the host's own.
func TestTheShippedServerAsksAnAPIItself(t *testing.T) {
	d, rows, status := newAPIWorld(t)
	if rep, err := Check(d.cfg, d.reg, d.getenv); err != nil || rep.Direct != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	s := startWorld(t, d.world)
	// It is not said to have an account that only reads: nobody could ask.
	if ev := s.log.events(t, "direct_source"); len(ev) != 1 || ev[0]["outcome"] != "requests" || fmt.Sprint(ev[0]["requests"]) != "1" {
		t.Fatalf("%v", ev)
	}
	token := mint(t, d.keys[0], claims{})
	ask := func(want int, holds string, companies ...string) r.Result {
		t.Helper()
		got, _, body := s.do(t, "POST", api+"/queries", token, d.query(companies...))
		var result r.Result
		_ = json.Unmarshal(body, &result)
		if got != want || !strings.Contains(string(body), holds) {
			t.Errorf("%v: %d %s, want %d %s", companies, got, body, want, holds)
		}
		return result
	}
	if v := ask(200, `[["螺栓","1.50"],["垫片","9007199254740993.01"]]`, "1000"); v.Totals["qty"] != r.Text("9007199254740994.51") {
		t.Errorf("%v", v.Totals)
	}
	if _, _, body := s.do(t, "GET", api+"/catalog?integration_id=wms", token, nil); !strings.Contains(string(body), `"data_class":"direct-read"`) {
		t.Errorf("catalog: %s", body)
	}
	ask(403, "AUTH_SCOPE_DENIED", "1100")
	other := `{"warehouse":"1000","item":"螺栓","qty":"5081726354819 pcs"}`
	rows.Store(&other)
	ask(409, "INTEGRITY_FAILURE", "1000")
	status.Store(401)
	ask(503, "AUTHORITY_UNAVAILABLE", "1000")
	ev := s.log.events(t, "direct_read_failed")
	if len(ev) != 2 || ev[0]["code"] != direct.CodeValueMisfit || ev[0]["column"] != "qty" || ev[1]["code"] != direct.CodeRefused {
		t.Errorf("the operator's lines: %v", ev)
	}
	for _, secret := range []string{testReaderPass, "/erp/", "5081726354819", "螺栓"} { // a value long enough not to turn up in an id or a time by chance
		if strings.Contains(s.log.String(), secret) {
			t.Errorf("the log carries %q", secret)
		}
	}
}

// check-connections sends every request once and says what came of it; it does not say that a key only reads.
func TestCheckConnectionsTriesTheRequestsOfAnAPI(t *testing.T) {
	d, rows, status := newAPIWorld(t)
	path := writeConfigFile(t, d.world)
	run := func() (int, string) {
		var out bytes.Buffer
		code := Execute(context.Background(), []string{"reporting-server", "check-connections", "-config", path}, d.reg, d.getenv, &out, &out, nil)
		return code, strings.ReplaceAll(out.String(), time.Now().UTC().Format(time.DateOnly), "TODAY")
	}
	const head = "wms: an api; what its key may do cannot be asked, the platform sends the configured requests and no other\nwms: request stock: "
	const fits = "\nwms: stock@1 fits\n"
	if code, text := run(); code != 0 || text != head+"3 row(s) for TODAY, each as declared"+fits {
		t.Errorf("%d %s", code, text)
	}
	good := *rows.Load()
	for name, c := range map[string]struct {
		rows   string
		status int32
		code   int
		says   string
	}{
		"a column that is gone":  {`{"warehouse":"1200","item":"x"}`, 200, 1, "COLUMN_MISSING, column qty"},
		"a key it does not take": {good, 403, 1, "KEY_REFUSED"},
		"an api that is down":    {good, 502, 1, "SOURCE_UNAVAILABLE"},
		"a request that is gone": {good, 404, 1, "RELATION_NOT_READABLE"},
		"more than one read":     {strings.Repeat(`{"pad":"`+strings.Repeat("x", 1<<20)+`"},`, 8) + good, 200, 0, "TOO_MANY_ROWS for TODAY and every company; a read must be narrower"},
	} {
		rows.Store(&c.rows)
		status.Store(c.status)
		if code, text := run(); code != c.code || !strings.HasPrefix(text, head+c.says+fits) || strings.Contains(text, testReaderPass) {
			t.Errorf("%s: %d %s", name, code, text)
		}
	}
}
