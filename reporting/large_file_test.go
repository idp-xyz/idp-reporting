package reporting_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"iter"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"idp.local/reporting/adapters/contractsim"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/objects"
)

// Files of large results (S29-B, ADR 0033 decision 7) in the core, on the memory store.

// file runs one export of the snapshot to its end and gives its view.
func (l *large) file(snapshot string, o r.ExportOptions, key string) r.JobView {
	l.t.Helper()
	j, e := l.SubmitExportWith(l.t.Context(), l.p, snapshot, o, key)
	if e != nil {
		l.t.Fatal(e)
	}
	_, _ = l.RunOne(l.t.Context())
	if j, e = l.Job(l.t.Context(), l.p, j.ID); e != nil {
		l.t.Fatal(e)
	}
	return j
}

func (l *large) content(a r.Artifact) ([]byte, error) {
	var out []byte
	for part, e := range l.ArtifactContent(l.t.Context(), l.p, a) {
		if e != nil {
			return out, e
		}
		out = append(out, part...)
	}
	return out, nil
}

func byDay() r.Presentation {
	p := r.Presentation{LayoutID: strings.Repeat("ab", 16), LayoutVersion: 2, SubtotalBy: "line.booked_on"}
	for _, id := range []string{"line.booked_on", "line.no", "line.charge"} {
		p.Columns = append(p.Columns, r.PresentedColumn{ID: id, Align: r.AlignLeft})
	}
	return p
}

func TestTheWorkbookOfALargeResultHasEveryRow(t *testing.T) {
	const n = 2345
	for _, stored := range []string{"in the database", "with an object store"} {
		bucket := objects.NewMemory(time.Now)
		l := newLarge(t, n, 5000, func(c *r.Config) {
			if stored == "with an object store" {
				c.Objects = bucket
			}
		})
		j := l.file(l.freeze(contractsim.LinesQuery(), "whole").SnapshotID, r.ExportOptions{}, "file")
		if j.State != "succeeded" {
			t.Fatalf("%+v", j)
		}
		a, e := l.Download(t.Context(), l.p, j.ArtifactID)
		if e != nil || len(a.Parts) != 1 || len(a.Content) != 0 || a.Object != "" || a.Parts[0].Rows != n {
			t.Fatalf("%+v %v", a.Parts, e)
		}
		b, e := l.content(a)
		if e != nil || len(b) != a.Size || fmt.Sprintf("%x", sha256.Sum256(b)) != a.SHA256 {
			t.Fatalf("%d of %d bytes, %v", len(b), a.Size, e)
		}
		f, e := excelize.OpenReader(bytes.NewReader(b))
		if e != nil {
			t.Fatal(e)
		}
		rows, e := f.GetRows("Data", excelize.Options{RawCellValue: true})
		if e != nil || len(rows) != n+1 {
			t.Fatalf("%d rows, %v", len(rows), e)
		}
		for i := range n {
			want := contractsim.LineAt(i)
			got := rows[i+1]
			// Text columns, then each number with its exact text beside it.
			exact := []string{got[0], got[1], got[2], got[3], got[5], got[7], got[9]}
			for k := range want {
				if exact[k] != want[k].Text() {
					t.Fatalf("row %d, column %d: %q, want %q", i, k, exact[k], want[k].Text())
				}
			}
		}
		totals, _ := f.GetCellValue("Totals", "C4")
		if want := sums(n)["line.charge"].Text(); totals != want {
			t.Errorf("the total is %q, want %q", totals, want)
		}
		if e = f.Close(); e != nil {
			t.Error(e)
		}
		if keys, _, e := bucket.List(t.Context(), r.ObjectPrefix, "", 10); e != nil || len(keys) != 0 {
			t.Errorf("the object store has %v (%v)", keys, e)
		}
	}
}

func TestWhichFilesALargeResultHas(t *testing.T) {
	l := newLarge(t, 2000, 5000, func(c *r.Config) { c.Formats = map[string]r.WorkbookWriter{"pdf": pdfOf{}} })
	whole := l.freeze(contractsim.LinesQuery(), "whole").SnapshotID
	submit := func(snapshot, format string, p *r.Presentation) error {
		_, e := l.SubmitExportWith(t.Context(), l.p, snapshot, r.ExportOptions{Format: format, Presentation: p}, r.NewID())
		return e
	}
	if e := submit(whole, "pdf", nil); !errors.Is(e, r.ErrTooLarge) {
		t.Errorf("a PDF: %v", e)
	}
	// Subtotals need the rows of a group together, and the rows are in the order the query asked for.
	p := byDay()
	if e := submit(whole, "", &p); !errors.Is(e, r.ErrSubtotalOrder) {
		t.Errorf("subtotals of rows in no order: %v", e)
	}
	q := contractsim.LinesQuery()
	q.Sort = []r.Sort{{Field: "line.charge", Direction: "asc"}, {Field: "line.booked_on", Direction: "asc"}}
	if e := submit(l.freeze(q, "by charge").SnapshotID, "", &p); !errors.Is(e, r.ErrSubtotalOrder) {
		t.Errorf("subtotals of rows in another order: %v", e)
	}
	q.Sort = []r.Sort{{Field: "line.booked_on", Direction: "desc"}}
	j := l.file(l.freeze(q, "by day").SnapshotID, r.ExportOptions{Presentation: &p}, "by day")
	if j.State != "succeeded" {
		t.Fatalf("%+v", j)
	}
	a, e := l.Download(t.Context(), l.p, j.ArtifactID)
	if e != nil {
		t.Fatal(e)
	}
	b, e := l.content(a)
	if e != nil {
		t.Fatal(e)
	}
	f, e := excelize.OpenReader(bytes.NewReader(b))
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	rows, e := f.GetRows("Data")
	if e != nil || len(rows) != 1+2000+31 || rows[1][0] != "2026-10-31" {
		t.Errorf("%d rows, %v", len(rows), e)
	}
	// Without subtotals the order is nobody's business.
	p.SubtotalBy = ""
	if e := submit(whole, "", &p); e != nil {
		t.Error(e)
	}
}

type pdfOf struct{}

func (pdfOf) Write(context.Context, r.Snapshot) ([]byte, error) { return []byte("%PDF"), nil }

// bytesWriter makes a file of so many bytes, each piece of them a step.
type bytesWriter struct {
	size, piece int
	rows        *[]int
	during      func()
}

func (bytesWriter) Write(context.Context, r.Snapshot) ([]byte, error) { return []byte("small"), nil }
func (w bytesWriter) WriteLarge(ctx context.Context, out io.Writer, s r.Snapshot, _ *r.Presentation, rows iter.Seq2[[][]r.Cell, error]) error {
	if len(s.Result.Rows) != 0 {
		return errors.New("the rows are held")
	}
	for some, e := range rows {
		if e != nil {
			return e
		}
		if w.rows != nil {
			*w.rows = append(*w.rows, len(some))
		}
	}
	if w.during != nil {
		w.during()
	}
	for left := w.size; left > 0; left -= w.piece {
		if _, e := out.Write(bytes.Repeat([]byte{byte(left)}, min(left, w.piece))); e != nil {
			return e
		}
	}
	return ctx.Err()
}

func TestALargeFileIsInPartsOfFourMegabytes(t *testing.T) {
	for _, c := range []struct {
		size, piece int
		parts       []int
	}{{1, 10, []int{1}}, {4 << 20, 1 << 20, []int{4 << 20}}, {4<<20 + 1, 5 << 20, []int{4 << 20, 1}}, {10 << 20, 3<<20 + 7, []int{4 << 20, 4 << 20, 2 << 20}}} {
		var seen []int
		l := newLarge(t, 1500, 5000, func(s *r.Config) { s.Writer = bytesWriter{size: c.size, piece: c.piece, rows: &seen} })
		j := l.file(l.freeze(contractsim.LinesQuery(), "k").SnapshotID, r.ExportOptions{}, "file")
		a, e := l.Download(t.Context(), l.p, j.ArtifactID)
		if e != nil {
			t.Fatalf("%d: %+v %v", c.size, j, e)
		}
		var sizes []int
		for _, p := range a.Parts {
			sizes = append(sizes, p.Bytes)
		}
		if !slices.Equal(sizes, c.parts) || a.Size != c.size || a.Parts[0].Rows != 1500 || !slices.Equal(seen, []int{1000, 500}) {
			t.Errorf("%d: parts of %v, %d bytes, rows %v", c.size, sizes, a.Size, seen)
		}
		if b, e := l.content(a); e != nil || len(b) != c.size || r.BytesDigestForTests(b) != a.SHA256 {
			t.Errorf("%d: %d bytes, %v", c.size, len(b), e)
		}
	}
	l := newLarge(t, 1500, 5000, func(s *r.Config) { s.Writer = bytesWriter{size: r.MaxLargeArtifactBytes + 1, piece: 8 << 20} })
	if j := l.file(l.freeze(contractsim.LinesQuery(), "k").SnapshotID, r.ExportOptions{}, "file"); j.State != "failed" || j.ErrorCode != "BUDGET_EXCEEDED" {
		t.Errorf("a byte more than a file may have: %+v", j)
	}
	l = newLarge(t, 1500, 5000, func(s *r.Config) { s.Writer = bytesWriter{} })
	if j := l.file(l.freeze(contractsim.LinesQuery(), "k").SnapshotID, r.ExportOptions{}, "file"); j.State != "failed" {
		t.Errorf("a file of nothing: %+v", j)
	}
}

func TestACancelledLargeFileIsNotPublishedAndDoesNotStay(t *testing.T) {
	var l *large
	var id string
	l = newLarge(t, 1500, 5000, func(s *r.Config) {
		s.Writer = bytesWriter{size: 9 << 20, piece: 1 << 20, during: func() {
			if _, e := l.Cancel(t.Context(), l.p, id); e != nil {
				t.Error(e)
			}
		}}
	})
	l.source.SetScopeLifetime(48 * time.Hour)
	snapshot := l.freeze(contractsim.LinesQuery(), "k").SnapshotID
	j, e := l.SubmitExportWith(t.Context(), l.p, snapshot, r.ExportOptions{}, "file")
	if e != nil {
		t.Fatal(e)
	}
	id = j.ID
	if _, e = l.RunOne(t.Context()); !errors.Is(e, r.ErrLease) {
		t.Errorf("the worker ends with %v", e)
	}
	if j, e = l.Job(t.Context(), l.p, id); e != nil || j.State != "cancelled" || j.ArtifactID != "" {
		t.Errorf("%+v %v", j, e)
	}
}

func TestAPartOfAFileThatIsNotWhatItsRowSaysIsNotServed(t *testing.T) {
	for name, change := range map[string]func([]byte) ([]byte, error){
		"another byte": func(b []byte) ([]byte, error) { b[len(b)-1]++; return b, nil },
		"a byte fewer": func(b []byte) ([]byte, error) { return b[1:], nil },
		"gone":         func([]byte) ([]byte, error) { return nil, r.ErrNotFound },
	} {
		served := 0
		l := newLarge(t, 1500, 5000, func(c *r.Config) {
			c.Writer = bytesWriter{size: 9 << 20, piece: 1 << 20}
			c.Repository = tampered{c.Repository, func(b []byte) ([]byte, error) {
				// The rows are read as they are, and so is the first part of the file.
				if served++; served <= 3 {
					return b, nil
				}
				return change(b)
			}}
		})
		j := l.file(l.freeze(contractsim.LinesQuery(), "k").SnapshotID, r.ExportOptions{}, "file")
		a, e := l.Download(t.Context(), l.p, j.ArtifactID)
		if e != nil {
			t.Fatal(name, j, e)
		}
		if b, e := l.content(a); !errors.Is(e, r.ErrIntegrity) || len(b) != 4<<20 {
			t.Errorf("%s: %d bytes, then %v", name, len(b), e)
		}
	}
}

// The file stays as long as any file, after its rows are gone, and counts by the rows that went into it.
func TestALargeFileOutlivesItsRows(t *testing.T) {
	l := newLarge(t, 1500, 5000, func(c *r.Config) { c.Quotas.StoredRows = 3000 })
	l.source.SetScopeLifetime(48 * time.Hour)
	j := l.file(l.freeze(contractsim.LinesQuery(), "k").SnapshotID, r.ExportOptions{}, "file")
	if j.State != "succeeded" {
		t.Fatalf("%+v", j)
	}
	if _, e := l.SubmitSnapshot(t.Context(), l.p, contractsim.LinesQuery(), "again"); r.QuotaOf(e) != r.QuotaStoredRows {
		t.Errorf("1500 rows and a file of them: %v", e)
	}
	l.clock.add(20 * time.Hour)
	if res, e := l.Sweep(t.Context(), r.SweepOptions{}); e != nil || res.Parts != 2 {
		t.Errorf("a day later: %+v %v", res, e)
	}
	a, e := l.Download(t.Context(), l.p, j.ArtifactID)
	if e != nil {
		t.Fatal(e)
	}
	if b, e := l.content(a); e != nil || len(b) != a.Size {
		t.Errorf("%d bytes, %v", len(b), e)
	}
	l.clock.add(30 * time.Hour)
	if _, e = l.content(a); !errors.Is(e, r.ErrIntegrity) {
		t.Errorf("a part of a file that is over: %v", e)
	}
	if res, e := l.Sweep(t.Context(), r.SweepOptions{}); e != nil || res.Parts != 1 {
		t.Errorf("after its time: %+v %v", res, e)
	}
}
