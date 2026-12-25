package server

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"idp.local/reporting/adapters/direct"
)

// newFilesWorld is a server whose one connection has no system behind it: its tables are what people give the platform (S31-F).
func newFilesWorld(t *testing.T) *directWorld {
	d := &directWorld{world: newWorld(t), options: map[string]any{"engine": "files"}}
	d.finance, d.reg = "wms", DefaultRegistry()
	d.cfg.AllowSimulator = false
	d.connect()
	bindings := []any{}
	for _, b := range []struct {
		subject   string
		roles     []string
		companies []string
	}{{"ada", []string{"modeler"}, []string{"*"}}, {"bob", []string{"viewer", "modeler"}, []string{"*"}}, {"cleo", []string{"modeler"}, []string{"1000"}}, {"vera", []string{"viewer"}, []string{"1100"}}} {
		bindings = append(bindings, map[string]any{"subject": b.subject, "client_id": testClient, "tenant": testTenant, "integrations": []string{"wms"}, "roles": b.roles, "companies": map[string][]string{"wms": b.companies}})
	}
	raw, _ := json.Marshal(bindings)
	replaceFile(t, d.binds, raw, 0o644)
	return d
}

// The shipped server with a connection of files: a table is given, confirmed by the second person, made a dataset and read by a person with that
// person's own rows; nothing of it is in the log.
func TestTheShippedServerKeepsTheTablesPeopleGiveIt(t *testing.T) {
	d := newFilesWorld(t)
	if rep, err := Check(d.cfg, d.reg, d.getenv); err != nil || rep.Direct != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	s := startWorld(t, d.world)
	if ev := s.log.events(t, "direct_source"); len(ev) != 1 || ev[0]["outcome"] != "files" || ev[0]["integration"] != "wms" {
		t.Fatalf("%v", ev)
	}
	want := func(who, method, path string, body any, status int, holds ...string) {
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
	}
	const product = "/data-sources/wms"
	const table = "仓库,物料,数量\n1000,螺栓,1.5\n1000,垫片,\"9,007,199,254,740,993.01\"\n1100,轴承,7\n"
	want("cleo", "GET", "/data-sources", nil, 200, `{"integration_id":"wms","datasets":"platform","files":true}`)
	want("cleo", "POST", product+"/file-checks", map[string]any{"text": table}, 403, "AUTH_SCOPE_DENIED")
	want("ada", "GET", "/data-sources", nil, 200, `"files":true,"keeper":true`)
	want("ada", "POST", product+"/file-checks", map[string]any{"text": table}, 200, `"code":"MOSTLY_ANOTHER_TYPE","rows":[3]`) // sixteen digits may be an account's: a person says they are a number
	types := map[string]string{"数量": "decimal"}
	want("ada", "POST", product+"/file-checks", map[string]any{"text": table, "types": types}, 200, `"total":"9007199254741001.51"`)
	want("ada", "POST", product+"/files", map[string]any{"id": "count", "name": "盘点", "expected_version": 0, "text": table, "types": types}, 201, `"version":1`)
	confirm := map[string]any{"action": "confirm", "version": 1, "expected_revision": 0}
	want("ada", "POST", product+"/files/count/release", confirm, 409, "APPROVAL_REQUIRED")
	want("bob", "POST", product+"/files/count/release", confirm, 200, `"current_version":1`)
	def := d.stock()
	def.Relation, def.Scope, def.Columns[0].Source, def.Columns[1].Source = direct.FileRelation("count"), "仓库", "物料", "数量"
	want("cleo", "POST", product+"/datasets", map[string]any{"expected_version": 0, "definition": def}, 201)
	want("bob", "POST", product+"/datasets/stock/release", map[string]any{"action": "publish", "version": 1, "expected_revision": 0}, 200)
	want("vera", "POST", "/queries", d.query("1100"), 200, `[["轴承","7.00"]]`, `"data_class":"manual-entry"`, `"source_watermark":"count@1"`)
	want("vera", "POST", "/queries", d.query("1000"), 403)
	want("bob", "POST", "/queries", d.query("*"), 200, `"9007199254741001.51"`)
	for _, secret := range []string{"轴承", "9007199254740993", "仓库"} {
		if strings.Contains(s.log.String(), secret) {
			t.Errorf("the log carries %q", secret)
		}
	}
}

// What the operator's commands say of such a connection, and what stops it: nothing outside is asked, and it takes no address and no password.
func TestTheOperatorsWordsForAConnectionOfFiles(t *testing.T) {
	d := newFilesWorld(t)
	run := func(command string) (int, string) {
		var out, errs bytes.Buffer
		code := Execute(context.Background(), []string{"reporting-server", command, "-config", writeConfigFile(t, d.world)}, d.reg, d.getenv, &out, &errs, nil)
		return code, out.String() + errs.String()
	}
	if code, text := run("check-connections"); code != 0 || text != "wms: files that people keep in the platform; there is nothing outside it to ask\n" {
		t.Errorf("%d %s", code, text)
	}
	if code, text := run("check-config"); code != 0 {
		t.Errorf("%d %s", code, text)
	}
	for _, key := range []string{"host", "auth_env"} {
		d.options = map[string]any{"engine": "files", key: "x"}
		d.connect()
		if code, text := run("check-config"); code == 0 || !strings.Contains(text, "options of files are engine, datasets_file and companies, and no others") {
			t.Errorf("%s: %d %s", key, code, text)
		}
	}
	d.options = map[string]any{"engine": "files"}
	d.connect()
	d.bind(t, map[string][]string{})
	if code, _ := run("check-config"); code == 0 {
		t.Error("a binding that does not say whose rows a person reads")
	}
}
