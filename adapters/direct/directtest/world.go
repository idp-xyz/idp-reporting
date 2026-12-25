// Package directtest is what the tests of a direct source's backends share (S31-D): a business database of a test's own, the questions a
// service asks of a source over it, and one suite (Run) that every backend passes. Only tests import it.
package directtest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"idp.local/reporting/adapters/direct"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/memory"
)

// None stands in the rows of a table for no value.
const None = "∅"

// Field is a column of a table that Create makes. The kinds are what a dialect must have a type for:
//
//	code (a text of 8, may be absent), text, long, uuid, state (an enumeration of draft and shipped), flag, char4 (a text of a fixed
//	length), date, instant, clock (a time without a zone), int, quantity (six decimals), money (two decimals), price (four), number (one)
type Field struct {
	Name, Kind string
	Nullable   bool
}

// World is a business database of a test's own, and an account of it that can only read. A backend's tests make one, with the first five
// fields and the three functions.
type World struct {
	T         *testing.T
	Schema    string
	Password  string
	Engines   map[string]direct.Open
	Connect   direct.Options
	Exec      func(sql string, args ...any)                       // as the owner; S. stands for the test's schema
	Create    func(table string, fields []Field, rows [][]string) // instants are written YYYY-MM-DDTHH:MM:SS[.ffffff]Z, clocks without the Z
	RawRows   func(table string, columns []direct.SourceColumn) [][]*string
	Now       time.Time
	Rights    map[string]direct.Rights // by subject
	Fails     []direct.Failure
	Reads     *memory.Store
	Queries   map[string]string
	Requests  map[string]direct.Request // of an API: they take the place of the schema's tables
	Shelf     direct.Shelf              // of files: they take the place of the schema's tables, and the engine takes no other option
	Files     []string                  // the names of those that were made
	Configure func(*direct.Options)
}

// Prepare fills in what every world begins with.
func (w *World) Prepare() *World {
	w.Now, w.Rights = time.Date(2026, 12, 24, 4, 0, 0, 0, time.UTC), map[string]direct.Rights{"all": {All: true}}
	w.Reads = memory.New(func() time.Time { return w.Now })
	return w
}

// Rel is the relation of the name: a table of the test's schema, an API's request, or a file.
func (w *World) Rel(name string) direct.Relation {
	if w.Requests != nil || w.Shelf.Store != nil {
		return direct.Relation{Query: name}
	}
	return direct.Relation{Schema: w.Schema, Name: name}
}

// Source is the connection as a server makes it from its options, with the datasets in a file.
func (w *World) Source(datasets ...direct.Definition) *direct.Source {
	w.T.Helper()
	type entry struct {
		Version    string            `json:"version"`
		Definition direct.Definition `json:"definition"`
	}
	file := struct {
		SchemaVersion string  `json:"schema_version"`
		Datasets      []entry `json:"datasets"`
	}{SchemaVersion: "1.0"}
	for _, d := range datasets {
		file.Datasets = append(file.Datasets, entry{"1", d})
	}
	b, _ := json.Marshal(file)
	path := w.T.TempDir() + "/datasets.json"
	if e := os.WriteFile(path, b, 0o600); e != nil {
		w.T.Fatal(e)
	}
	o := w.Connect
	o.AuthEnv, o.LoopbackPlaintext, o.Schemas, o.Queries, o.DatasetsFile = "WMS_READER", true, []string{w.Schema}, w.Queries, path
	if w.Requests != nil {
		o.Schemas, o.Requests = nil, map[string]json.RawMessage{}
		for name, q := range w.Requests {
			o.Requests[name], _ = json.Marshal(q)
		}
	}
	if w.Shelf.Store != nil {
		o = direct.Options{Engine: w.Connect.Engine, DatasetsFile: path}
	}
	if w.Configure != nil {
		w.Configure(&o)
	}
	raw, _ := json.Marshal(o)
	raw = withoutNulls(raw)
	a, e := direct.Factory(w.Engines)(raw, func(name string) string { return map[string]string{"WMS_READER": w.Password}[name] })
	if e != nil {
		w.T.Fatal(e)
	}
	s := a.(*direct.Source)
	w.T.Cleanup(s.Close)
	if e = s.UsePlatform(w.platform()); e != nil {
		w.T.Fatal(e)
	}
	return s
}

// withoutNulls leaves out what an operator would not write: a file of the configuration has no null.
func withoutNulls(raw []byte) []byte {
	var walk func(any) any
	walk = func(v any) any {
		if m, ok := v.(map[string]any); ok {
			for k, x := range m {
				if x == nil {
					delete(m, k)
				} else {
					m[k] = walk(x)
				}
			}
		}
		if list, ok := v.([]any); ok {
			for i, x := range list {
				list[i] = walk(x)
			}
		}
		return v
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if e := d.Decode(&v); e != nil {
		panic(e)
	}
	out, _ := json.Marshal(walk(v))
	return out
}

func (w *World) platform() direct.Platform {
	return direct.Platform{SourceTenant: "wms", Reads: w.Reads, Shelf: w.Shelf, Now: func() time.Time { return w.Now }, Report: func(f direct.Failure) { w.Fails = append(w.Fails, f) },
		Rights: func(o r.Owner) (direct.Rights, bool) { v, ok := w.Rights[o.Subject]; return v, ok }}
}

// InHand is the same source over the same rows held in memory (direct.Tables): the relations are described by the database, and their
// values are read as the raw texts of the evaluator, by a statement of the test's own.
func (w *World) InHand(s *direct.Source, definitions ...direct.Definition) *direct.Source {
	w.T.Helper()
	b, published := &direct.Tables{}, []direct.Published{}
	for _, d := range definitions {
		published = append(published, direct.Published{Version: "1", Definition: d})
		if slices.ContainsFunc(b.List, func(t direct.Table) bool { return t.Relation.Relation == d.Relation }) {
			continue
		}
		columns, e := s.Describe(context.Background(), d.Relation)
		if e != nil {
			w.T.Fatal(e)
		}
		b.List = append(b.List, direct.Table{Relation: direct.SourceRelation{Relation: d.Relation, Kind: "table"}, Columns: columns, Rows: w.RawRows(d.Relation.Name+d.Relation.Query, columns)})
	}
	out := direct.New(b, []string{w.Schema}, append(slices.Collect(maps.Keys(w.Requests)), w.Files...), nil, published)
	if e := out.UsePlatform(w.platform()); e != nil {
		w.T.Fatal(e)
	}
	return out
}

// ContextOf is a person's request of the source.
func ContextOf(subject string) r.SourceContext {
	return r.SourceContext{Owner: r.Owner{Identity: r.Identity{Tenant: "t", Issuer: "https://issuer", Subject: subject}, Integration: "wms"}, SourceTenant: "wms"}
}

// Query is a whole query of the definition, as the service passes one on.
func Query(d direct.Definition, companies ...string) r.QuerySpec {
	ds := d.Dataset("1")
	return r.Normalize(r.QuerySpec{SchemaVersion: "1.0", Integration: "wms", Dataset: ds.Ref, Companies: companies, Metrics: ds.Metrics, Dimensions: ds.Dimensions, AsOf: "2026-12-24", Timezone: ds.Timezone, Page: r.PageSpec{Limit: 50}})
}

// Result is what a reader gets.
type Result struct {
	Rows   [][]r.Cell
	Totals map[string]r.Cell
	Read   r.PreparedRead
}

// Ask validates the query as the service does, prepares the read and collects its pages.
func Ask(s *direct.Source, subject string, d direct.Definition, q r.QuerySpec) (Result, error) {
	ctx, sc := context.Background(), ContextOf(subject)
	if e := r.ValidateQuery(q, d.Dataset("1")); e != nil {
		return Result{}, fmt.Errorf("the query does not validate: %w", e)
	}
	p, e := s.PrepareRead(ctx, sc, q, r.QueryHash(q))
	if e != nil {
		return Result{}, e
	}
	out, cursor := Result{Read: p}, ""
	for {
		page, e := s.ReadPage(ctx, sc, p, cursor, r.SourcePageSize)
		if e != nil {
			return Result{}, e
		}
		if e = r.ValidateSourcePage(page.Rows, page.Totals, d.Dataset("1")); e != nil {
			return Result{}, fmt.Errorf("a page does not verify: %w", e)
		}
		out.Rows, out.Totals = append(out.Rows, page.Rows...), page.Totals
		if cursor = page.NextCursor; cursor == "" {
			return out, nil
		}
	}
}

// Texts writes rows for comparison.
func Texts(rows [][]r.Cell) []string {
	out := []string{}
	for _, row := range rows {
		line := []string{}
		for _, c := range row {
			line = append(line, Text(c))
		}
		out = append(out, strings.Join(line, "|"))
	}
	return out
}

// Text is a cell's text, None without one.
func Text(c r.Cell) string {
	if v, ok := c.Value(); ok {
		return v
	}
	return None
}

// Same compares two lists of rows.
func Same(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got %s\nwant %s", what, strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}
