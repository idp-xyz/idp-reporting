package xlsx_test

import (
	"context"
	"testing"

	"idp.local/reporting/export/present"
	"idp.local/reporting/export/xlsx"
	r "idp.local/reporting/reporting"
)

// An absent value is an empty cell, in the numeric column and in the exact text column beside it, and so is the total of a metric that has
// none (S26-B, ADR 0028 decision 1). It is never a zero, and it is not counted among the inexact cells.
func TestAnAbsentValueIsAnEmptyCell(t *testing.T) {
	s := ledger()
	for j := range s.Result.Columns {
		s.Result.Columns[j].Nullable = true
		s.Result.Rows[2][j] = r.NoValue()
	}
	s.Result.Totals["count"] = r.NoValue()
	const inexact = "1" // the total of the amount: the two cells of Data and the other total are not there
	for name, write := range map[string]func() ([]byte, error){
		"plain": func() ([]byte, error) { return (xlsx.Writer{}).Write(context.Background(), s) },
		"presented": func() ([]byte, error) {
			return (xlsx.Writer{}).WritePresented(context.Background(), s, present.Whole(s))
		},
	} {
		b, e := write()
		if e != nil {
			t.Fatal(name, e)
		}
		f := open(t, b)
		rows, e := f.GetRows("Data")
		if e != nil || len(rows) != len(s.Result.Rows)+1 {
			t.Fatal(name, len(rows), e)
		}
		for i, v := range rows[3] {
			if v != "" {
				t.Errorf("%s: cell %d of the row without values is %q", name, i, v)
			}
		}
		if got := metadata(t, f)["inexact_cells"]; got != inexact {
			t.Errorf("%s: %s inexact cells, want %s: an absent value is not one", name, got, inexact)
		}
		totals, e := f.GetRows("Totals")
		if e != nil {
			t.Fatal(e)
		}
		for _, row := range totals {
			if row[0] == "count" && (row[1] != "" || row[2] != "") {
				t.Errorf("%s: the total without a value: %q", name, row)
			}
			if row[0] == "amount" && row[2] == "" {
				t.Errorf("%s: the total beside it: %q", name, row)
			}
		}
	}
}
