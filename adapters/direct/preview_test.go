package direct_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"idp.local/reporting/adapters/direct"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/memory"
)

// A preview shows the first rows as they would be read, with the person's own companies, and keeps nothing; what does not fit is a problem of
// the definition, named by its field and never by its value.
func TestAPreviewShowsRowsOrWhatStoppedThem(t *testing.T) {
	x := newStage(t)
	ctx := context.Background()
	d := x.list[0].Definition
	d.Filters = []r.FilterSpec{{Field: "item", Operators: []string{"eq"}, Required: true}}
	look := func(subject string, d direct.Definition, companies ...string) (direct.Preview, error) {
		return x.Preview(ctx, as(subject), d, companies, "2026-12-24")
	}
	v, e := look("ada", d, "1000", "1100")
	if e != nil || v.Problem != nil || v.More || len(v.Rows) != 2 || v.Rows[0][1] != r.Text("1.500") || v.Rows[1][2] != r.NoValue() || len(v.Columns) != 3 || v.At.Format("15:04:05") != "03:59:58" {
		t.Fatalf("%+v %v", v, e)
	}
	plan := x.backend.plans[0]
	if plan.Limit != direct.PreviewRows+1 || !slices.Equal(plan.Scopes, []string{"1000", "1100"}) || len(plan.Filters) != 0 {
		t.Errorf("the plan: %+v", plan)
	}
	if n, _ := x.store.ClearReads(ctx); n != 0 || len(x.fails) != 0 {
		t.Error("a preview was kept or reported", n, x.fails)
	}
	many := make([]string, direct.PreviewRows+1)
	for i := range many {
		many[i] = fmt.Sprintf("1000|a%d|1|1", i)
	}
	x.backend.rows = table(many...)
	if v, e = look("ada", d, "1000"); e != nil || !v.More || len(v.Rows) != direct.PreviewRows {
		t.Errorf("%d rows, more %t, %v", len(v.Rows), v.More, e)
	}
	misfit := table("1000|a|1|1")
	misfit.Misfit = "qty"
	for name, c := range map[string]struct {
		rows direct.Rows
		err  error
		want direct.Problem
	}{
		"digits too many":     {table("1000|a|1.0001|1"), nil, direct.Problem{Path: "columns[1]", Column: "qty", Code: direct.CodeValueMisfit}},
		"no value":            {table("1000|a|∅|1"), nil, direct.Problem{Path: "columns[1]", Column: "qty", Code: direct.CodeValueMissing}},
		"a hidden misfit":     {misfit, nil, direct.Problem{Path: "columns[1]", Column: "qty", Code: direct.CodeValueMisfit}},
		"another's row":       {table("1100|a|1|1"), nil, direct.Problem{Path: "relation", Code: direct.CodeRowOutside}},
		"a column gone":       {direct.Rows{}, direct.MissingColumns{"price"}, direct.Problem{Path: "columns[2].source", Column: "price", Code: direct.CodeColumnMissing}},
		"a type changed":      {direct.Rows{}, &direct.ColumnError{Problem: direct.Problem{Path: "columns[2].type", Column: "price", Code: direct.CodeTypeMismatch}, Err: direct.ErrRelation}, direct.Problem{Path: "columns[2].type", Column: "price", Code: direct.CodeTypeMismatch}},
		"a relation gone":     {direct.Rows{}, direct.ErrRelation, direct.Problem{Path: "relation", Code: direct.CodeRelationMissing}},
		"a view that divides": {direct.Rows{}, fmt.Errorf("SQLSTATE 22012: %w", direct.ErrStatement), direct.Problem{Path: "relation", Code: direct.CodeStatement}},
		"a slow statement":    {direct.Rows{}, direct.ErrTooSlow, direct.Problem{Path: "relation", Code: direct.CodeTooSlow}},
	} {
		x.backend.rows, x.backend.err = c.rows, c.err
		if v, e = look("ada", d, "1000"); e != nil || v.Problem == nil || *v.Problem != c.want || len(v.Rows) != 0 || v.At.IsZero() {
			t.Errorf("%s: %+v %v", name, v.Problem, e)
		}
	}
	elsewhere := d
	elsewhere.Relation.Schema = "hr"
	if v, e = look("ada", elsewhere, "1000"); e != nil || v.Problem == nil || v.Problem.Code != direct.CodeSchemaDenied {
		t.Errorf("%+v %v", v, e)
	}
	x.backend.plans, x.backend.err = nil, nil
	open, bad := d, d
	open.Scope, bad.Name = "", ""
	for name, c := range map[string]struct {
		subject   string
		d         direct.Definition
		companies []string
		want      error
	}{
		"another's company":               {"bob", d, []string{"1100"}, r.ErrDenied},
		"everything, of a few":            {"bob", d, []string{"*"}, r.ErrDenied},
		"no scope, of a few":              {"bob", open, []string{"1000"}, r.ErrDenied},
		"nobody the bindings know":        {"eve", d, []string{"1000"}, r.ErrDenied},
		"no company":                      {"ada", d, nil, r.ErrInvalid},
		"a definition that is not one":    {"ada", bad, []string{"1000"}, r.ErrInvalid},
		"no scope and one company of all": {"root", open, []string{"1000"}, r.ErrUnsupported},
	} {
		if _, e = look(c.subject, c.d, c.companies...); !errors.Is(e, c.want) {
			t.Errorf("%s: %v, want %v", name, e, c.want)
		}
	}
	if _, e = x.Preview(ctx, as("ada"), d, []string{"1000"}, "2026-12-23"); !errors.Is(e, r.ErrUnsupported) {
		t.Error("yesterday of a state:", e)
	}
	if len(x.backend.plans) != 0 {
		t.Error("the source was read")
	}
	for name, err := range map[string]error{"away": r.ErrUnavailable, "of its own words": errors.New("password=hunter2"), "an account that writes": &direct.AccountError{Why: "owns x"}} {
		x.backend.err = err
		if _, e = look("ada", d, "1000"); !errors.Is(e, r.ErrUnavailable) || strings.Contains(e.Error(), "hunter2") || strings.Contains(e.Error(), "owns") {
			t.Errorf("%s: %v", name, e)
		}
	}
}

type brokenStore struct {
	direct.DatasetStore
	err error
}

func (b brokenStore) PublishedDatasets(context.Context, r.Owner) ([]direct.Published, error) {
	return nil, b.err
}

// The datasets of the platform's store are those of the tenant's shared space, for the one issuer; a store that fails is a source that cannot
// answer now, and what it finds changed is said to be so.
func TestTheDatasetsOfTheStore(t *testing.T) {
	ctx := context.Background()
	s := memory.New(nil)
	i := r.Identity{Tenant: "t", Issuer: "https://i", Subject: "ada"}
	space := r.Owner{Identity: r.TeamOf(i), Integration: "wms"}
	if _, e := s.SaveDataset(ctx, space, r.ActorDigest(i), 0, stock()); e != nil {
		t.Fatal(e)
	}
	from := direct.StoredDatasets(s, "https://i")
	if list, e := from.Published(ctx, "t", "wms"); e != nil || len(list) != 0 {
		t.Fatal("saved and not published:", list, e)
	}
	if _, e := s.ReleaseDataset(ctx, space, "bob", "stock", direct.Publish, 1, 0); e != nil {
		t.Fatal(e)
	}
	if list, e := from.Published(ctx, "t", "wms"); e != nil || len(list) != 1 || list[0].Ref() != (r.Ref{ID: "stock", Version: "1"}) {
		t.Fatal(list, e)
	}
	for name, other := range map[string]direct.Datasets{"another issuer": direct.StoredDatasets(s, "https://j")} {
		if list, e := other.Published(ctx, "t", "wms"); e != nil || len(list) != 0 {
			t.Error(name, list, e)
		}
	}
	for err, want := range map[error]error{errors.New("dsn"): r.ErrUnavailable, r.ErrIntegrity: r.ErrIntegrity} {
		if _, e := direct.StoredDatasets(brokenStore{err: err}, "https://i").Published(ctx, "t", "wms"); !errors.Is(e, want) || strings.Contains(e.Error(), "dsn") {
			t.Error(e, "want", want)
		}
	}
	if _, ok := direct.ReplayDatasetEvents([]direct.DatasetEvent{{Revision: 1, Action: direct.Withdraw, Version: 1}}); ok {
		t.Error("a history that begins with a withdrawal")
	}
	if left, ok := direct.ReplayDatasetEvents([]direct.DatasetEvent{{Revision: 1, Action: direct.Publish, Version: 2}, {Revision: 2, Action: direct.Publish, Version: 1}}); !ok || !slices.Equal(left, []int{1, 2}) {
		t.Error(left, ok)
	}
}
