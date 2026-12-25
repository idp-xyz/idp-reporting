package reporting_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"idp.local/reporting/adapters/contractsim"
	r "idp.local/reporting/reporting"
)

// S26-B (ADR 0028 decision 1): a column may declare that its value may be absent, and the absent value is null wherever it goes.

func sparseDataset() r.Dataset { return contractsim.Sparse().Fixture().Dataset }

// A null is taken in each column that declares nullable, as a cell and as a metric's total, and refused in every other.
func TestANullIsAValueOfANullableColumnAlone(t *testing.T) {
	d := sparseDataset()
	row := r.Cells("INV-1", "east", "2026-11-05", "100.25", "2")
	totals := r.CellTotals(map[string]string{"promise.amount": "100.25", "promise.calls": "2"})
	if e := r.ValidateSourcePage([][]r.Cell{row}, totals, d); e != nil {
		t.Fatal(e)
	}
	for j, c := range d.Columns {
		holed := slices.Clone(row)
		holed[j] = r.NoValue()
		if e := r.ValidateSourcePage([][]r.Cell{holed}, totals, d); (e == nil) != c.Nullable || e != nil && !errors.Is(e, r.ErrIntegrity) {
			t.Errorf("a null in %s (nullable %v): %v", c.ID, c.Nullable, e)
		}
	}
	for _, c := range d.Columns[len(d.Dimensions):] {
		none := r.CellTotals(map[string]string{"promise.amount": "100.25", "promise.calls": "2"})
		none[c.ID] = r.NoValue()
		if e := r.ValidateSourcePage([][]r.Cell{row}, none, d); (e == nil) != c.Nullable {
			t.Errorf("a null total of %s (nullable %v): %v", c.ID, c.Nullable, e)
		}
	}
	// A nullable column still holds a value that is there to its type.
	bad := slices.Clone(row)
	bad[2] = r.Text("")
	if e := r.ValidateSourcePage([][]r.Cell{bad}, totals, d); !errors.Is(e, r.ErrIntegrity) {
		t.Errorf("the empty text in a nullable date: %v", e)
	}
}

// The two operators: declared on a nullable column of any type and on no other, and sent without a value.
func TestNullAndNotNullAreDeclaredForNullableColumns(t *testing.T) {
	for _, typ := range []string{"string", "date", "integer", "decimal", "boolean"} {
		for _, op := range []string{r.OpNull, r.OpNotNull} {
			if !r.OperatorFits(op, r.Column{Type: typ, Nullable: true}) || r.OperatorFits(op, r.Column{Type: typ}) {
				t.Errorf("%s on a %s column", op, typ)
			}
		}
	}
	d, q := sparseDataset(), contractsim.SparseQuery()
	ask := func(d r.Dataset, f r.Filter) error {
		q := q
		q.Filters = []r.Filter{f}
		return r.ValidateQuery(q, d)
	}
	for _, op := range []string{r.OpNull, r.OpNotNull} {
		if e := ask(d, r.Filter{Field: "promise.date", Operator: op}); e != nil {
			t.Errorf("%s: %v", op, e)
		}
		for _, v := range []string{"2026-11-05", " ", "null", "[]"} {
			if e := ask(d, r.Filter{Field: "promise.date", Operator: op, Value: v}); !errors.Is(e, r.ErrUnsupported) {
				t.Errorf("%s with the value %q: %v", op, v, e)
			}
		}
	}
	// Declared on a column that always has a value, the catalogue is one the platform cannot run.
	wrong := sparseDataset()
	wrong.Filters = append(wrong.Filters, r.FilterSpec{Field: "promise.calls", Operators: []string{r.OpNull}})
	if e := ask(wrong, r.Filter{Field: "promise.date", Operator: r.OpNull}); !errors.Is(e, r.ErrIntegrity) {
		t.Errorf("null declared on a column that is not nullable: %v", e)
	}
}

// Every operator but the two matches only cells that have a value, ne among them, and the empty text is a value.
func TestAnAbsentValueMatchesNullAlone(t *testing.T) {
	c := r.Column{Type: "string", Nullable: true}
	filters := map[string]string{r.OpEq: "a", r.OpNe: "a", r.OpLt: "a", r.OpLe: "a", r.OpGt: "a", r.OpGe: "a", r.OpIn: `["a","b"]`, r.OpBetween: `["a","b"]`, r.OpPrefix: "a", r.OpContains: "a", r.OpNull: "", r.OpNotNull: ""}
	if len(filters) != len(r.FilterOperators) {
		t.Fatal("an operator is not in this test")
	}
	for op, v := range filters {
		f := r.Filter{Operator: op, Value: v}
		if got, e := r.MatchesFilter(c, f, r.NoValue()); e != nil || got != (op == r.OpNull) {
			t.Errorf("%s matches an absent value: %v %v", op, got, e)
		}
		want := op != r.OpNull && op != r.OpNe && op != r.OpLt && op != r.OpGt
		if got, e := r.MatchesFilter(c, f, r.Text("a")); e != nil || got != want {
			t.Errorf("%s matches a: %v %v, want %v", op, got, e, want)
		}
	}
	if got, _ := r.MatchesFilter(c, r.Filter{Operator: r.OpNull}, r.Text("")); got {
		t.Error("null matches the empty text")
	}
	if _, e := r.MatchesFilter(c, r.Filter{Operator: "like", Value: "a"}, r.Text("a")); !errors.Is(e, r.ErrUnsupported) {
		t.Errorf("an operator outside the set: %v", e)
	}
	cells := []r.Cell{r.NoValue(), r.Text("b"), r.Text(""), r.NoValue(), r.Text("a")}
	slices.SortStableFunc(cells, func(a, b r.Cell) int { return r.CompareCells(c, a, b) })
	if want := []r.Cell{r.Text(""), r.Text("a"), r.Text("b"), r.NoValue(), r.NoValue()}; !slices.Equal(cells, want) {
		t.Errorf("ascending: %v", cells)
	}
}

// The rows without a value in a group field are one group, whose key is null in the digest of its rows and in the group's own form; it is
// not the group of the empty text, and it exists only where the dimension is nullable.
func TestTheRowsWithoutAValueAreAGroup(t *testing.T) {
	q := contractsim.SparseQuery()
	d := sparseDataset()
	rows := [][]r.Cell{{r.Text("INV-1"), r.NoValue(), r.NoValue(), r.NoValue(), r.Text("1")}, {r.Text("INV-2"), r.Text(""), r.NoValue(), r.NoValue(), r.Text("2")}, {r.Text("INV-3"), r.NoValue(), r.NoValue(), r.NoValue(), r.Text("3")}}
	snap := r.Snapshot{Query: q, Result: r.Result{Columns: d.Columns, Rows: rows}}
	g, e := r.NewIssueGroup(snap, []string{"customer.region"}, []r.Cell{r.NoValue()}, []int{0, 2})
	if e != nil || g.RowsSHA256 != r.Digest([]any{[]any{"INV-1", nil, nil, nil, "1"}, []any{"INV-3", nil, nil, nil, "3"}}) {
		t.Fatal(g, e)
	}
	if _, e := r.NewIssueGroup(snap, []string{"customer.region"}, r.Cells(""), []int{1}); e != nil {
		t.Errorf("the group of the empty text: %v", e)
	}
	for name, at := range map[string][]int{"with the empty text's row": {0, 1, 2}, "not whole": {0}} {
		if _, e := r.NewIssueGroup(snap, []string{"customer.region"}, []r.Cell{r.NoValue()}, at); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("the group without a value %s: %v", name, e)
		}
	}
	strict := snap
	strict.Result.Columns = slices.Clone(d.Columns)
	strict.Result.Columns[1].Nullable = false
	if e := r.VerifyGroup(strict, g); !errors.Is(e, r.ErrInvalid) {
		t.Errorf("a null key of a dimension that always has a value: %v", e)
	}
	var out struct {
		Group []r.Cell `json:"group"`
	}
	if e := r.DecodeStrict(strings.NewReader(`{"group":[null,"a"]}`), &out); e != nil || !slices.Equal(out.Group, []r.Cell{r.NoValue(), r.Text("a")}) {
		t.Errorf("a request's key: %v %v", out.Group, e)
	}
}
