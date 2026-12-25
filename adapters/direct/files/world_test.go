package files_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"idp.local/reporting/adapters/direct"
	"idp.local/reporting/adapters/direct/directtest"
	"idp.local/reporting/adapters/direct/files"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/memory"
)

// shelf is a product whose tables are files: ada saves them and bob confirms them.
type shelf struct {
	*directtest.World
	store *memory.Store
	space r.Owner
}

var engines = map[string]direct.Open{direct.FilesEngine: files.Open}

var families = map[string]direct.Family{"code": "string", "text": "string", "uuid": "string", "state": "string", "char4": "string", "long": "integer", "int": "integer", "flag": "boolean", "date": "date",
	"instant": "instant", "clock": "time", "quantity": "decimal", "money": "decimal", "price": "decimal", "number": "decimal"}

func newShelf(t *testing.T) *shelf {
	t.Helper()
	w := &shelf{World: (&directtest.World{T: t, Schema: "no_schema_of_a_file", Engines: engines, Connect: direct.Options{Engine: direct.FilesEngine}}).Prepare()}
	w.store = w.Reads
	w.space = r.Owner{Identity: r.TeamOf(directtest.ContextOf("all").Owner.Identity), Integration: "wms"}
	w.Shelf = direct.Shelf{Store: w.store, Space: w.space}
	w.Create = func(name string, fields []directtest.Field, rows [][]string) {
		if len(rows) == 0 {
			return // there is no file without a row
		}
		c := direct.FileContent{}
		for _, f := range fields {
			c.Columns = append(c.Columns, direct.SourceColumn{Name: f.Name, Type: string(families[f.Kind]), Family: families[f.Kind], Nullable: f.Nullable})
		}
		for _, row := range rows {
			raw := make([]*string, len(row))
			for i, text := range row {
				if text != directtest.None {
					v, ok := direct.Raw(families[fields[i].Kind], text)
					if !ok {
						t.Fatal(name, text)
					}
					raw[i] = &v
				}
			}
			c.Rows = append(c.Rows, raw)
		}
		w.keep(name, c)
	}
	w.RawRows = func(name string, _ []direct.SourceColumn) [][]*string {
		v, e := w.store.CurrentFile(context.Background(), w.space, name)
		if e != nil {
			t.Fatal(e)
		}
		return v.Content.Rows
	}
	w.Exec = func(text string, _ ...any) {
		name, ok := strings.CutPrefix(text, "DROP TABLE S.")
		if !ok {
			t.Fatalf("a file has no word for %q", text)
		}
		w.release(name, direct.Suspend, w.state(name).Current)
	}
	return w
}

func (w *shelf) state(id string) direct.FileRelease {
	v, e := w.store.FileRelease(context.Background(), w.space, id)
	if e != nil {
		w.T.Fatal(e)
	}
	return v
}

func (w *shelf) release(id, action string, version int) {
	w.T.Helper()
	if _, e := w.store.ReleaseFile(context.Background(), w.space, "bob", id, action, version, w.state(id).Revision); e != nil {
		w.T.Fatal(e)
	}
}

// keep saves a version of a file and puts it in force.
func (w *shelf) keep(id string, c direct.FileContent) int {
	w.T.Helper()
	version := w.save(id, c)
	w.release(id, direct.Confirm, version)
	return version
}

func (w *shelf) save(id string, c direct.FileContent) int {
	w.T.Helper()
	latest := 0
	if v, e := w.store.File(context.Background(), w.space, id, 0); e == nil {
		latest = v.Version
	} else {
		w.Files = append(w.Files, id)
	}
	v, e := w.store.SaveFile(context.Background(), w.space, "ada", id, "文件 "+id, latest, c)
	if e != nil {
		w.T.Fatal(e)
	}
	return v.Version
}

func (w *shelf) read(text string) direct.FileContent {
	w.T.Helper()
	v := files.Read(text, files.Choice{})
	if v.Count > 0 {
		w.T.Fatal(said(v))
	}
	return v.Content
}

// The suite of every backend, on files.
func TestAFileMeansWhatThePlatformMeans(t *testing.T) {
	directtest.Run(t, func(t *testing.T) *directtest.World { return newShelf(t).World })
}

func budget() direct.Definition {
	return direct.Definition{ID: "budget", Name: "预算", Relation: direct.FileRelation("budget"), Timezone: "Asia/Shanghai", Scope: "仓库", Columns: []direct.Column{
		{ID: "month", Label: "月份", Role: "dimension", Type: "date", Source: "月份"},
		{ID: "amount", Label: "预算", Role: "metric", Type: "decimal", Scale: 2, Source: "预算", Aggregation: "sum"}}}
}

// Readers see the version in force and nothing else; the evidence names it; what was read stays what it was.
func TestAReaderSeesTheVersionInForce(t *testing.T) {
	w := newShelf(t)
	d := budget()
	s := w.Source(d)
	w.Rights["one"] = direct.Rights{Companies: []string{"SH01"}}
	ask := func(subject, company string) string {
		got, e := directtest.Ask(s, subject, d, directtest.Query(d, company))
		if e != nil {
			return e.Error()
		}
		return strings.Join(directtest.Texts(got.Rows), " ") + " = " + directtest.Text(got.Totals["amount"]) + " of " + got.Read.Watermark
	}
	if s.DataClass() != r.DataClassManual || !s.Files() {
		t.Error(s.DataClass())
	}
	missing := ask("all", "*")
	w.save("budget", w.read("仓库\t月份\t预算\nSH01\t2026-01-31\t1,200.5\nCD01\t2026-01-31\t80\n"))
	if got := ask("all", "*"); got != missing || !strings.Contains(fmt.Sprint(w.Fails), direct.CodeRelationMissing) {
		t.Errorf("a file nobody confirmed: %s, before it was there %s; %v", got, missing, w.Fails)
	}
	list, e := s.Relations(context.Background())
	if e != nil || len(list) != 0 {
		t.Error("a file nobody confirmed is offered:", list, e)
	}
	w.release("budget", direct.Confirm, 1)
	if got := ask("all", "*"); got != "2026-01-31|80.00 2026-01-31|1200.50 = 1280.50 of budget@1" {
		t.Error(got)
	}
	if got := ask("one", "SH01"); got != "2026-01-31|1200.50 = 1200.50 of budget@1" {
		t.Error(got)
	}
	if list, e = s.Relations(context.Background()); e != nil || len(list) != 1 || list[0] != (direct.SourceRelation{Relation: direct.Relation{Query: "budget"}, Kind: "file", Comment: "文件 budget"}) {
		t.Error(list, e)
	}
	before, e := directtest.Ask(s, "all", d, directtest.Query(d, "*"))
	if e != nil {
		t.Fatal(e)
	}
	w.save("budget", w.read("仓库\t月份\t预算\nSH01\t2026-01-31\t7\n"))
	if got := ask("all", "*"); got != "2026-01-31|80.00 2026-01-31|1200.50 = 1280.50 of budget@1" {
		t.Error("a draft is read:", got)
	}
	w.release("budget", direct.Confirm, 2)
	if got := ask("all", "*"); got != "2026-01-31|7.00 = 7.00 of budget@2" {
		t.Error(got)
	}
	page, e := s.ReadPage(context.Background(), directtest.ContextOf("all"), before.Read, "", 50)
	if e != nil || len(page.Rows) != 2 || page.Watermark != "budget@1" {
		t.Errorf("a read of the version before: %+v %v", page, e)
	}
	w.release("budget", direct.Confirm, 1) // back to what was there before
	if got := ask("one", "SH01"); got != "2026-01-31|1200.50 = 1200.50 of budget@1" {
		t.Error(got)
	}
	w.release("budget", direct.Suspend, 1)
	if got := ask("all", "*"); got != missing {
		t.Error("out of force:", got)
	}
	if e = w.store.DeleteFile(context.Background(), w.space, "budget"); e != nil {
		t.Fatal(e)
	}
	if got := ask("all", "*"); got != missing {
		t.Error("deleted:", got)
	}
}

// A version is held to the datasets that are read from the file before it is put under them: its columns, and every value.
func TestAVersionThatWouldStopAReportIsFound(t *testing.T) {
	w := newShelf(t)
	d := budget()
	d.AsOf = &direct.AsOf{Column: "月份", Match: "on"}
	count := d
	count.ID, count.Grouped, count.Columns = "by-warehouse", true, []direct.Column{{ID: "w", Label: "w", Role: "dimension", Type: "string", Source: "仓库"}, {ID: "amount", Label: "a", Role: "metric", Type: "decimal", Scale: 1, Source: "预算", Fold: "sum", Aggregation: "sum"}}
	other := d
	other.ID, other.Relation = "other", direct.FileRelation("other")
	s := w.Source(d, count, other)
	used, e := s.UsedBy(context.Background(), directtest.ContextOf("all"), "budget")
	if e != nil || len(used) != 2 {
		t.Fatal(used, e)
	}
	for text, want := range map[string][]string{
		"仓库\t月份\t预算\nSH01\t2026-01-31\t1.5\n":                        nil,
		"预算\t备注\t月份\t仓库\n1.5\tx\t2026-01-31\tSH01\n":                 nil,
		"仓库\t月份\t预算\nSH01\t2026-01-31\t1.25\n":                       {"by-warehouse columns[1] VALUE_DOES_NOT_FIT"},
		"仓库\t月份\t预算\nSH01\t2026-01-31\t1.255\n":                      {"budget columns[1] VALUE_DOES_NOT_FIT", "by-warehouse columns[1] VALUE_DOES_NOT_FIT"},
		"仓库\t月份\t预算\nSH01\t2026-01-31\t\nSH01\t2026-01-31\t1\n":      {"budget columns[1] VALUE_MISSING", "by-warehouse columns[1] VALUE_DOES_NOT_FIT"},
		"仓库\t月份\t金额\nSH01\t2026-01-31\t1\n":                          {"budget columns[1].source COLUMN_MISSING", "by-warehouse columns[1].source COLUMN_MISSING"},
		"仓库\t月份\t预算\nSH01\t一月\t1\n":                                  {"budget as_of.column SOURCE_TYPE_DOES_NOT_FIT", "budget columns[0].type SOURCE_TYPE_DOES_NOT_FIT", "by-warehouse as_of.column SOURCE_TYPE_DOES_NOT_FIT"},
		"仓库\t月份\t预算\nSH01\t2026-01-31\t1\nSH01\t2026-02-28\t1.999\n": {"budget columns[1] VALUE_DOES_NOT_FIT", "by-warehouse columns[1] VALUE_DOES_NOT_FIT"},
	} {
		got := []string{}
		for _, p := range direct.FitContent(used, w.read(text)) {
			got = append(got, p.Dataset+" "+p.Problem.Path+" "+p.Problem.Code)
		}
		if !slices.Equal(got, want) && len(got)+len(want) > 0 {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

// Only who may read everything keeps the files.
func TestWhoKeepsTheFiles(t *testing.T) {
	w := newShelf(t)
	s := w.Source(budget())
	w.Rights["one"] = direct.Rights{Companies: []string{"SH01"}}
	for subject, want := range map[string]error{"all": nil, "one": r.ErrDenied, "nobody": r.ErrDenied} {
		if e := s.Keeper(context.Background(), directtest.ContextOf(subject)); !errors.Is(e, want) {
			t.Errorf("%s: %v, want %v", subject, e, want)
		}
	}
	tables := direct.New(&direct.Tables{}, nil, nil, nil, []direct.Published{})
	if e := tables.UsePlatform(direct.Platform{SourceTenant: "wms", Reads: w.Reads, Rights: func(r.Owner) (direct.Rights, bool) { return direct.Rights{All: true}, true }}); e != nil {
		t.Fatal(e)
	}
	if e := tables.Keeper(context.Background(), directtest.ContextOf("all")); !errors.Is(e, r.ErrDenied) || tables.Files() {
		t.Error("a database has files:", e)
	}
}

// The connection has nothing to be reached at, and a server that gives it no shelf does not start.
func TestTheOptionsOfFiles(t *testing.T) {
	open := func(options string) (*direct.Source, error) {
		a, e := direct.Factory(engines)(json.RawMessage(options), func(string) string { return "x" })
		if e != nil {
			return nil, e
		}
		return a.(*direct.Source), nil
	}
	for _, options := range []string{`{"engine":"files","host":"db"}`, `{"engine":"files","schemas":["wms"]}`, `{"engine":"files","queries":{"a":"SELECT 1"}}`, `{"engine":"files","auth_env":"X"}`, `{"engine":"files","base_url":"https://x/"}`, `{"engine":"files","statement_timeout":5}`, `{"engine":"files","loopback_plaintext":true}`, `{"engine":"file"}`} {
		var refused *direct.ConfigError
		if _, e := open(options); !errors.As(e, &refused) {
			t.Errorf("%s: %v", options, e)
		}
	}
	s, e := open(`{"engine":"files","companies":{"relation":{"query":"warehouses"},"id":"代码","name":"名称"}}`)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Relations(context.Background()); !errors.Is(e, r.ErrUnavailable) {
		t.Error("files without a shelf:", e)
	}
	p := direct.Platform{SourceTenant: "wms", Reads: memory.New(nil), Datasets: direct.StoredDatasets(memory.New(nil), "i"), Rights: func(r.Owner) (direct.Rights, bool) { return direct.Rights{All: true}, true }}
	if e = s.UsePlatform(p); !errors.Is(e, r.ErrInvalid) {
		t.Error("no shelf:", e)
	}
	p.Shelf = direct.Shelf{Store: memory.New(nil), Space: directtest.ContextOf("ada").Owner}
	if e = s.UsePlatform(p); !errors.Is(e, r.ErrDenied) {
		t.Error("a person's own shelf:", e)
	}
}
