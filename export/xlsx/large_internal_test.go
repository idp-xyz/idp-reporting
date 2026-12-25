package xlsx

import (
	"bufio"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/xuri/excelize/v2"

	"idp.local/reporting/export/present"
	r "idp.local/reporting/reporting"
)

func TestASheetEndsWhereTheFormatDoes(t *testing.T) {
	s := r.Snapshot{Query: r.QuerySpec{Dimensions: []string{"a"}, Timezone: "UTC"}, Result: r.Result{Columns: []r.Column{{ID: "a", Label: "A", Type: "string"}}, Evidence: r.Evidence{DataClass: r.DataClassSimulator}}}
	b, e := newBook(context.Background(), s, present.Whole(s), func() (*present.Table, error) { return present.Build(s, present.Whole(s)) })
	if e != nil {
		t.Fatal(e)
	}
	defer b.f.Close()
	one := []present.Row{{Cells: []present.Cell{{Exact: "x", Text: "x"}}}}
	last := &sheet{b: b, w: bufio.NewWriter(io.Discard), row: excelize.TotalRows - 1}
	if e = last.rows(one); e != nil {
		t.Errorf("the last row of a sheet: %v", e)
	}
	if e = last.rows(one); !errors.Is(e, r.ErrBudget) {
		t.Errorf("a row after the last: %v", e)
	}
	full := &sheet{b: b, w: bufio.NewWriter(io.Discard), size: maxSheetBytes - 10}
	if e = full.rows(one); !errors.Is(e, r.ErrBudget) {
		t.Errorf("more bytes than a sheet has: %v", e)
	}
}
