package server

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"idp.local/reporting/adapters/direct"
	"idp.local/reporting/adapters/httpsource"
	r "idp.local/reporting/reporting"
)

// The example in docs/DEPLOYMENT.md is parsed by the production loader, and says nothing the shipped example must not: no simulator allowance.
func TestDeploymentExampleIsAValidConfiguration(t *testing.T) {
	doc, err := os.ReadFile("../docs/DEPLOYMENT.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)```json\n(.*?)\n```").FindSubmatch(doc)
	if m == nil {
		t.Fatal("no JSON example in docs/DEPLOYMENT.md")
	}
	c, err := ParseConfig(m[1])
	if err != nil {
		t.Fatalf("the example is refused: %v", err)
	}
	if c.AllowSimulator || strings.Contains(string(m[1]), "allow_simulator") {
		t.Error("the shipped example allows simulators")
	}
	// The example's connections use the shipped adapter, with options it reads (S19-A), every one of which the reference lists.
	for _, conn := range c.Connections {
		var o httpsource.Options
		if conn.Adapter != HTTPAdapter || r.DecodeStrict(bytes.NewReader(conn.Options), &o) != nil || !strings.HasPrefix(o.BaseURL, "https://") {
			t.Errorf("the example's connection %q is not an http connection the adapter reads", conn.Integration)
		}
	}
	for _, option := range []string{"base_url", "loopback_http", "timeout", "ca_file", "client_cert_file", "client_key_file", "auth_env", "token_url", "client_id", "client_secret_env", "token_scope", "token_audience", "token_ca_file", "max_response_bytes", "issuance", "companies", "cancellation", "kept_results"} {
		if !strings.Contains(string(doc), "`"+option+"`") {
			t.Errorf("the http options table does not list %s", option)
		}
	}
	// The section on databases read directly (S31-A): its connection is one the shipped registry reads, with its datasets file; its bindings
	// say whose rows; the table lists every option and the codes are those of the program.
	section := string(doc)[strings.Index(string(doc), "\n## Reading a database directly"):]
	section = section[:strings.Index(section, "\n## What a start does")]
	examples := regexp.MustCompile("(?s)```json\n(.*?)\n```").FindAllStringSubmatch(section, -1)
	if len(examples) != 6 {
		t.Fatalf("%d examples of a direct connection, want the connection, the modelers, the datasets, the bindings, an api and kept tables", len(examples))
	}
	datasets := filepath.Join(t.TempDir(), "datasets.json")
	writeFile(t, datasets, []byte(examples[2][1]), 0o600)
	var conn ConnectionConfig
	dec := json.NewDecoder(strings.NewReader(strings.Replace(examples[0][1], "/etc/reporting/wms-datasets.json", datasets, 1)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&conn); err != nil || conn.Adapter != DirectAdapter {
		t.Fatalf("the direct connection: %+v %v", conn, err)
	}
	a, err := DefaultRegistry()[DirectAdapter](conn.Options, func(name string) string { return map[string]string{"REPORTING_SOURCE_WMS_PASSWORD": "x"}[name] })
	if err != nil {
		t.Fatalf("the direct connection's options: %v", err)
	}
	source := a.(*direct.Source)
	defer source.Close()
	for _, d := range source.FileDatasets() {
		if problems := d.Definition.Check(); len(problems) > 0 {
			t.Errorf("the example dataset: %v", problems)
		}
	}
	for i, modelers := range map[int]int{1: 2, 3: 0} {
		list, err := parseBindings([]byte(examples[i][1]))
		if err != nil || len(list) != 2 || misplacedCompanies(list, []ConnectionConfig{conn}) != 0 {
			t.Errorf("the example bindings: %v", err)
		}
		for _, b := range list {
			if slices.Contains(b.Roles, r.RoleModeler) {
				modelers--
			}
		}
		if modelers != 0 {
			t.Errorf("the example bindings %d name another number of modelers", i)
		}
	}
	// The API (S31-E): the shipped registry takes the example, and a dataset by its own columns fits its request.
	var erp ConnectionConfig
	dec = json.NewDecoder(strings.NewReader(examples[4][1]))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&erp); err != nil || erp.Adapter != DirectAdapter {
		t.Fatalf("the connection to an api: %+v %v", erp, err)
	}
	a, err = DefaultRegistry()[DirectAdapter](erp.Options, func(name string) string { return map[string]string{"REPORTING_SOURCE_ERP_KEY": "x"}[name] })
	if err != nil {
		t.Fatalf("the api's options: %v", err)
	}
	asked := a.(*direct.Source)
	defer asked.Close()
	receipts := direct.Definition{ID: "receipts", Name: "收货", Relation: direct.Relation{Query: "receipts"}, Timezone: "Asia/Shanghai", Scope: "site", AsOf: &direct.AsOf{Column: "booked_on", Match: "on"}, Columns: []direct.Column{
		{ID: "item", Label: "货品", Role: "dimension", Type: "string", Source: "item"}, {ID: "qty", Label: "数量", Role: "metric", Type: "decimal", Scale: 3, Source: "qty", Nullable: true, Aggregation: "sum"}}}
	if problems, err := asked.Fit(t.Context(), receipts); err != nil || len(problems) != 0 {
		t.Errorf("a dataset over the example's request: %+v %v", problems, err)
	}
	// The tables people keep (S31-F): the shipped registry takes the example without a secret.
	var planning ConnectionConfig
	dec = json.NewDecoder(strings.NewReader(examples[5][1]))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&planning); err != nil || planning.Adapter != DirectAdapter {
		t.Fatalf("the connection of kept tables: %+v %v", planning, err)
	}
	a, err = DefaultRegistry()[DirectAdapter](planning.Options, func(string) string { return "" })
	if err != nil {
		t.Fatalf("the options of kept tables: %v", err)
	}
	kept := a.(*direct.Source)
	defer kept.Close()
	if !kept.Files() {
		t.Error("the example of kept tables is a connection of another kind")
	}
	for _, of := range []reflect.Type{reflect.TypeFor[direct.Options](), reflect.TypeFor[direct.Request](), reflect.TypeFor[direct.DateParameter](), reflect.TypeFor[direct.CompanyParameter](), reflect.TypeFor[direct.Whole](), reflect.TypeFor[direct.RequestColumn]()} {
		for i := range of.NumField() {
			if name := of.Field(i).Tag.Get("json"); !strings.Contains(section, "`"+name+"`") && !strings.Contains(section, "`\""+name+"\": ") {
				t.Errorf("the direct section does not list %s of %s", name, of.Name())
			}
		}
	}
	for _, code := range []string{direct.CodeRelationMissing, direct.CodeColumnMissing, direct.CodeTypeMismatch, direct.CodeValueMissing, direct.CodeValueMisfit, direct.CodeTooManyRows, direct.CodeTooSlow, direct.CodeUnavailable, direct.CodeWritable, direct.CodeStatement, direct.CodeRowOutside, direct.CodeRefused, direct.CodeRequestDate} {
		if !strings.Contains(section, "`"+code+"`") {
			t.Errorf("the direct section does not explain %s", code)
		}
	}
	// Every field of the schema is explained in the reference table.
	for _, field := range []string{"listen", "metrics_listen", "tls_cert_file", "tls_key_file", "allow_plain_loopback", "allow_simulator", "read_header_timeout", "read_timeout", "write_timeout", "idle_timeout", "max_header_bytes", "max_in_flight", "workers", "shutdown_grace", "store.pool_max_conns", "object_store.endpoint", "issuer.issuer", "issuer.max_token_lifetime", "issuer.token_profile", "issuer.jwks_file", "cursor_key_files", "connections", "quotas.*", "retention.sweep_interval", "retention.results", "retention.reconcile_interval", "pdf.typst", "layout_directory", "dashboard_directory", "template_directory", "background_directory", "embed_origins", "profile_label", "sign_in.authorization_endpoint", "sign_in.token_endpoint", "sign_in.client_id", "sign_in.redirect_uri", "sign_in.scope", "sign_in.paste_fallback", "sign_in.ca_file", "sign_in.loopback_http", "sign_in.timeout",
		"phi", "phi.url", "phi.auth_env", "phi.ca_file", "phi.timeout", "phi.loopback_http", "phi.tenants",
		"schedules", "schedules.poll_interval", "schedules.run_retention", "schedules.webhook.url", "schedules.webhook.tenants", "schedules.email.host", "schedules.email.username", "schedules.email.starttls", "schedules.email.timeout", "schedules.email.console_url"} {
		if !strings.Contains(string(doc), "`"+field+"`") && !strings.Contains(string(doc), "`"+field+"`,") {
			t.Errorf("the reference does not list %s", field)
		}
	}
}
