package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"idp.local/reporting/adapters/direct"
	"idp.local/reporting/adapters/direct/api"
	"idp.local/reporting/adapters/direct/directtest"
)

const testKey = "API-KEY-Zq7-never-shown"

// product is a business system with an API of its own: a table is a request, GET /v1/NAME, whose answer counts its rows. It knows nothing of the
// platform. An obedient one narrows by the company it is asked for; the other answers everything whatever it is asked.
type product struct {
	*directtest.World
	obedient bool
	mu       sync.Mutex
	tables   map[string]*table
}

type table struct {
	fields []directtest.Field
	rows   [][]string
}

// The types an operator would declare for a directtest.Field.
var types = map[string]string{"code": "string", "text": "string", "uuid": "string", "state": "string", "char4": "string", "long": "integer", "int": "integer", "flag": "boolean", "date": "date",
	"instant": "instant", "clock": "time", "quantity": "decimal", "money": "decimal", "price": "decimal", "number": "decimal"}

func newProduct(t *testing.T, obedient bool) *product {
	t.Helper()
	p := &product{obedient: obedient, tables: map[string]*table{}}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	p.World = (&directtest.World{T: t, Schema: "no_schema_of_an_api", Password: testKey, Engines: engines, Requests: map[string]direct.Request{},
		Connect: direct.Options{Engine: direct.APIEngine, BaseURL: srv.URL + "/v1/", Auth: "bearer"}}).Prepare()
	p.Create, p.RawRows = p.create, p.rawRows
	p.Exec = func(text string, _ ...any) {
		name, ok := strings.CutPrefix(text, "DROP TABLE S.")
		if !ok {
			t.Fatalf("an api has no word for %q", text)
		}
		p.mu.Lock()
		delete(p.tables, name)
		p.mu.Unlock()
	}
	return p
}

var engines = map[string]direct.Open{direct.APIEngine: api.Open}

func (p *product) create(name string, fields []directtest.Field, rows [][]string) {
	q := direct.Request{Path: name + "?size=100000", Rows: "result.items", Whole: direct.Whole{Count: "result.total"}}
	for _, f := range fields {
		q.Columns = append(q.Columns, direct.RequestColumn{Name: f.Name, Path: "values." + f.Name, Type: types[f.Kind], Nullable: f.Nullable})
		if f.Name == "warehouse" {
			q.Companies = &direct.CompanyParameter{Column: "warehouse", Parameter: "warehouse"}
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tables[name], p.Requests[name] = &table{fields, rows}, q
}

func (p *product) rawRows(name string, columns []direct.SourceColumn) [][]*string {
	out := [][]*string{}
	for _, row := range p.tables[name].rows {
		if len(row) != len(columns) {
			p.T.Fatal("the columns are not the table's")
		}
		raw := make([]*string, len(row))
		for i := range row {
			if row[i] != directtest.None {
				raw[i] = &row[i]
			}
		}
		out = append(out, raw)
	}
	return out
}

func (p *product) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	name, ok := strings.CutPrefix(req.URL.Path, "/v1/")
	t := p.tables[name]
	if req.Header.Get("Authorization") != "Bearer "+testKey {
		http.Error(w, "who are you", 401)
		return
	}
	if !ok || t == nil || req.Method != "GET" || req.URL.Query().Get("size") != "100000" {
		http.Error(w, "no such thing", 404)
		return
	}
	items, wanted := []any{}, req.URL.Query()["warehouse"]
	for n, row := range t.rows {
		if p.obedient && wanted != nil && !slices.Contains(wanted, row[0]) {
			continue
		}
		values := map[string]any{}
		for i, f := range t.fields {
			if row[i] == directtest.None {
				if n%2 == 0 { // some systems write null, some leave the name out
					values[f.Name] = nil
				}
				continue
			}
			values[f.Name] = written(f.Kind, row[i], n)
		}
		items = append(items, map[string]any{"values": values, "links": []any{}})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"total": len(items), "items": items}})
}

// written is a value as programs write it into JSON: numbers as numbers or as texts, times with whatever offset.
func written(kind, text string, n int) any {
	switch kind {
	case "long", "int", "quantity", "money", "number":
		return json.Number(text)
	case "flag":
		return text == "true"
	case "instant":
		at, _ := time.Parse(time.RFC3339, text)
		return at.In(time.FixedZone("", (n%5-2)*3600+1800)).Format(time.RFC3339Nano)
	case "clock":
		if n%2 == 0 {
			return strings.Replace(text, "T", " ", 1)
		}
	}
	return text
}

// The suite of every backend, on an API that narrows by the company and on one that does not care what it is asked.
func TestAnAPIMeansWhatThePlatformMeans(t *testing.T) {
	for name, obedient := range map[string]bool{"an api that narrows": true, "an api that answers everything": false} {
		t.Run(name, func(t *testing.T) {
			directtest.Run(t, func(t *testing.T) *directtest.World { return newProduct(t, obedient).World })
		})
	}
}
