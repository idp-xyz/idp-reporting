package xlsx_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"iter"
	"slices"
	"strings"
	"testing"

	"idp.local/reporting/export/xlsx"
	r "idp.local/reporting/reporting"
)

// parted is a snapshot as a large one is given to the writer: without its rows, and the rows some at a time.
func parted(s r.Snapshot, size int) (r.Snapshot, iter.Seq2[[][]r.Cell, error]) {
	rows := s.Result.Rows
	s.Result.Rows = [][]r.Cell{}
	s.Result.Parts = []r.PartRef{{Rows: len(rows), Bytes: 1, SHA256: strings.Repeat("0", 64)}}
	return s, func(yield func([][]r.Cell, error) bool) {
		for some := range slices.Chunk(rows, size) {
			if !yield(some, nil) {
				return
			}
		}
	}
}

func writeLarge(t *testing.T, s r.Snapshot, p *r.Presentation, size int) []byte {
	t.Helper()
	bare, rows := parted(s, size)
	var out bytes.Buffer
	if e := (xlsx.Writer{}).WriteLarge(context.Background(), &out, bare, p, rows); e != nil {
		t.Fatal(e)
	}
	return out.Bytes()
}

// The workbook of a large result is, cell by cell, the workbook the same rows make when they are few (S29-B): the same texts, numbers, formats,
// fills, headings, totals and metadata. Only where a text is kept differs, in its cell and not in the table of shared strings.
func TestTheWorkbookOfALargeResultIsTheWorkbook(t *testing.T) {
	s := ledger()
	slices.SortStableFunc(s.Result.Rows, func(a, b []r.Cell) int { return strings.Compare(a[0].Text(), b[0].Text()) })
	odd := ledger()
	odd.Result.Columns[0].Nullable, odd.Result.Columns[2].Nullable = true, true
	odd.Result.Rows = nil
	for _, v := range []string{" spaces ", "two\nlines\tand a tab", "<a href=\"x\">&amp;</a>", "", "'quoted", "🚚 卡车", "=1+1", "]]>"} {
		odd.Result.Rows = append(odd.Result.Rows, []r.Cell{r.Text(v), r.Text("2026"), r.Text("-1234567.80"), r.Text("7")})
	}
	odd.Result.Rows = append(odd.Result.Rows, []r.Cell{r.NoValue(), r.Text("0"), r.NoValue(), r.Text("0")})
	times := transit()
	presented := ledgerPresentation()
	for name, c := range map[string]struct {
		s r.Snapshot
		p *r.Presentation
	}{"plain": {s, nil}, "presented": {s, &presented}, "odd texts": {odd, nil}, "odd texts presented": {odd, &presented}, "instants": {times, nil}} {
		var small []byte
		var e error
		if c.p == nil {
			small, e = xlsx.Writer{}.Write(context.Background(), c.s)
		} else {
			small, e = xlsx.Writer{}.WritePresented(context.Background(), c.s, *c.p)
		}
		if e != nil {
			t.Fatal(name, e)
		}
		want := cells(t, small)
		for i := range want {
			if strings.HasPrefix(want[i], "Data!") && !headingOf(want[i]) {
				want[i] = strings.Replace(want[i], ": shared ", ": inline ", 1)
			}
		}
		for _, size := range []int{1, 3, 1000} {
			if got := cells(t, writeLarge(t, c.s, c.p, size)); !slices.Equal(got, want) {
				for i := range min(len(got), len(want)) {
					if got[i] != want[i] {
						t.Errorf("%s, %d at a time: %s\nwant %s", name, size, got[i], want[i])
					}
				}
				t.Errorf("%s, %d at a time: %d facts, want %d", name, size, len(got), len(want))
			}
		}
	}
}

// headingOf says whether the fact is of a cell of the first row.
func headingOf(fact string) bool {
	ref, _, _ := strings.Cut(strings.TrimPrefix(fact, "Data!"), ":")
	return strings.TrimLeft(ref, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == "1"
}

// A text that looks like one of the format's own escapes is escaped, also where two of them share an underscore: what a spreadsheet makes of it
// is the text.
func TestATextThatLooksLikeAnEscapeStaysWhatItIs(t *testing.T) {
	s := ledger()
	texts := []string{"_x0041_", "_x0041_x0042_", "_x004G_", "_x0041", "a_x000D_b", "_x005F_"}
	for len(s.Result.Rows) < len(texts) {
		s.Result.Rows = append(s.Result.Rows, slices.Clone(s.Result.Rows[0]))
	}
	for i, v := range texts {
		s.Result.Rows[i][0] = r.Text(v)
	}
	b := writeLarge(t, s, nil, 2)
	sheet := partOf(t, b, "xl/worksheets/sheet1.xml")
	for _, want := range []string{">_x005F_x0041_<", ">_x005F_x0041_x005F_x0042_<", ">_x004G_<", ">_x0041<", ">a_x005F_x000D_b<", ">_x005F_x005F_<"} {
		if !strings.Contains(sheet, want) {
			t.Errorf("the sheet does not have %s", want)
		}
	}
	rows, e := open(t, b).GetRows("Data")
	if e != nil {
		t.Fatal(e)
	}
	for i, v := range texts {
		if rows[i+1][0] != v {
			t.Errorf("%q is read as %q", v, rows[i+1][0])
		}
	}
}

func partOf(t *testing.T, b []byte, name string) string {
	t.Helper()
	z, e := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if e != nil {
		t.Fatal(e)
	}
	f, e := z.Open(name)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	var out bytes.Buffer
	if _, e = out.ReadFrom(f); e != nil {
		t.Fatal(e)
	}
	return out.String()
}

func TestThePackageBeginsAsAWorkbookDoesAndHasEachPartOnce(t *testing.T) {
	b := writeLarge(t, ledger(), nil, 2)
	z, e := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if e != nil {
		t.Fatal(e)
	}
	seen := map[string]int{}
	for _, f := range z.File {
		seen[f.Name]++
	}
	if z.File[0].Name != "[Content_Types].xml" || z.File[1].Name != "_rels/.rels" || z.File[2].Name != "xl/worksheets/sheet1.xml" {
		t.Errorf("it begins with %s, %s, %s", z.File[0].Name, z.File[1].Name, z.File[2].Name)
	}
	small, e := xlsx.Writer{}.Write(context.Background(), ledger())
	if e != nil {
		t.Fatal(e)
	}
	y, e := zip.NewReader(bytes.NewReader(small), int64(len(small)))
	if e != nil {
		t.Fatal(e)
	}
	for _, f := range y.File {
		if seen[f.Name] != 1 {
			t.Errorf("%s is there %d times", f.Name, seen[f.Name])
		}
		delete(seen, f.Name)
	}
	if len(seen) != 0 {
		t.Errorf("and there is %v", seen)
	}
	if strings.Contains(partOf(t, b, "xl/worksheets/sheet1.xml"), "<dimension") {
		t.Error("the sheet says how far it goes, and it was not known")
	}
}

type refusing struct{ after int }

var errFull = errors.New("full")

func (w *refusing) Write(b []byte) (int, error) {
	if w.after -= len(b); w.after < 0 {
		return 0, errFull
	}
	return len(b), nil
}

func TestWhatStopsTheRowsOrTheFileStopsTheWorkbook(t *testing.T) {
	ctx := context.Background()
	s, rows := parted(ledger(), 2)
	lost := errors.New("lost")
	n := 0
	broken := func(yield func([][]r.Cell, error) bool) {
		for some := range rows {
			if n++; n == 2 {
				yield(nil, lost)
				return
			}
			if !yield(some, nil) {
				return
			}
		}
	}
	if e := (xlsx.Writer{}).WriteLarge(ctx, &bytes.Buffer{}, s, nil, broken); !errors.Is(e, lost) {
		t.Errorf("rows that end with an error: %v", e)
	}
	for _, after := range []int{0, 500, 3000} {
		if e := (xlsx.Writer{}).WriteLarge(ctx, &refusing{after}, s, nil, rows); !errors.Is(e, errFull) {
			t.Errorf("a file that takes %d bytes: %v", after, e)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if e := (xlsx.Writer{}).WriteLarge(cancelled, &bytes.Buffer{}, s, nil, rows); !errors.Is(e, context.Canceled) {
		t.Errorf("a cancelled job: %v", e)
	}
	s.Result.Evidence.DataClass = "?"
	if e := (xlsx.Writer{}).WriteLarge(ctx, &bytes.Buffer{}, s, nil, rows); !errors.Is(e, r.ErrIntegrity) {
		t.Errorf("a data class nobody knows: %v", e)
	}
	// And the other way: the writer of small ones does not take a large result for an empty one.
	s, _ = parted(ledger(), 2)
	if _, e := (xlsx.Writer{}).Write(ctx, s); !errors.Is(e, r.ErrBudget) {
		t.Errorf("a large result as a small one: %v", e)
	}
}
