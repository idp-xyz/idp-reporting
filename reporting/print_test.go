package reporting_test

// Prints (S32-A, docs/S32A_SCOPE.md, ADR 0034): an export job whose file is documents through a template, without a number.

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/export/xlsx"
	r "idp.local/reporting/reporting"
)

// press is the printer of the tests: it keeps what it was asked and answers a page for each document, or what it is told to.
type press struct {
	asked []r.PrintRequest
	out   *r.IssueResult
	err   error
}

func (p *press) Print(_ context.Context, req r.PrintRequest) (r.IssueResult, error) {
	p.asked = append(p.asked, req)
	if p.out != nil || p.err != nil {
		if p.out == nil {
			return r.IssueResult{}, p.err
		}
		return *p.out, p.err
	}
	return r.IssueResult{PDF: []byte("%PDF-1.7 " + req.Stamp), Pages: len(req.Print.Documents)}, nil
}

func printing(p *press) func(*r.Config) {
	return func(c *r.Config) {
		c.Printer = p
		c.Formats = map[string]r.WorkbookWriter{"pdf": xlsx.Writer{}}
	}
}

var aRun = r.ReportRun{ID: strings.Repeat("ab", 16), Version: 3, Space: r.ReportTeamSpace, Name: "波次拣货单", Parameters: []r.ReportParameter{{ID: "wave", Label: "波次", Values: []string{"W-7"}}}}

func aPrint(documents ...int) r.DocumentPrint {
	return r.DocumentPrint{TemplateID: strings.Repeat("cd", 16), TemplateVersion: 2, Template: `{"a":1}`, Documents: documents}
}

// run freezes a run of the report and gives its snapshot's id.
func (l *large) run(key string) string {
	l.t.Helper()
	j, e := l.SubmitReportRun(l.t.Context(), l.p, contractsim.LinesQuery(), aRun, key)
	if e != nil {
		l.t.Fatal(e)
	}
	_, _ = l.RunOne(l.t.Context())
	if j, e = l.Job(l.t.Context(), l.p, j.ID); e != nil || j.SnapshotID == "" {
		l.t.Fatalf("%+v %v", j, e)
	}
	return j.SnapshotID
}

func (l *large) print(snapshot string, in r.DocumentPrint, key string) r.JobView {
	l.t.Helper()
	j, e := l.SubmitPrint(l.t.Context(), l.p, snapshot, in, key)
	if e != nil {
		l.t.Fatal(e)
	}
	_, _ = l.RunOne(l.t.Context())
	if j, e = l.Job(l.t.Context(), l.p, j.ID); e != nil {
		l.t.Fatal(e)
	}
	return j
}

// The printer gets the frozen template, the documents by their places, every row of the run however many parts it is stored in, and the stamp;
// the file is the owner's to download, as an export's is.
func TestAPrintIsAFileOfTheRun(t *testing.T) {
	for name, lines := range map[string]int{"a small run": 40, "a large one": 2500} {
		t.Run(name, func(t *testing.T) {
			p := &press{}
			l := newLarge(t, lines, 5000, printing(p))
			id := l.run("run")
			j := l.print(id, aPrint(0, 2, 7), "print")
			if j.State != "succeeded" || j.Kind != "export" || j.Format != "pdf" || j.Issue != nil || j.Print == nil || *j.Print != (r.PrintSummary{TemplateID: aPrint().TemplateID, TemplateVersion: 2, Documents: 3}) || j.Report == nil || j.Report.ID != aRun.ID || j.Layout != nil {
				t.Fatalf("%+v", j)
			}
			if len(p.asked) != 1 {
				t.Fatalf("the printer was asked %d times", len(p.asked))
			}
			got := p.asked[0]
			rows := got.Snapshot.Result.Rows
			if len(rows) != lines || got.Snapshot.Result.Large() || !slices.Equal(got.Print.Documents, []int{0, 2, 7}) || got.Print.Template != `{"a":1}` || got.Owner.Identity != l.p.Identity {
				t.Fatalf("%d rows of %d, %+v", len(rows), lines, got.Print)
			}
			if first, last := rows[0][0].Text(), rows[lines-1][0].Text(); first != "SL-0000001" || last != "SL-000"+map[int]string{40: "0040", 2500: "2500"}[lines] {
				t.Errorf("the rows are from %s to %s", first, last)
			}
			// 09:00 UTC is 17:00 in the report's timezone.
			if zone := contractsim.LinesQuery().Timezone; zone != "Asia/Shanghai" {
				t.Fatalf("the test's dataset is of %s", zone)
			}
			if want := "PRINTED 2026-12-24 17:00:00 +08:00 - " + j.ID; got.Stamp != want || !got.At.Equal(time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)) {
				t.Errorf("the stamp is %q at %v, want %q", got.Stamp, got.At, want)
			}
			a, e := l.Download(t.Context(), l.p, j.ArtifactID)
			if e != nil || string(a.Content) != "%PDF-1.7 "+got.Stamp || a.Issue != "" || a.SnapshotID != id {
				t.Errorf("%+v %v", a, e)
			}
			// No issue came of it.
			if issues, e := l.Issues(t.Context(), l.p, 10); e != nil || len(issues) != 0 {
				t.Errorf("%v %v", issues, e)
			}
			other := l.p
			other.Subject = "somebody-else"
			if _, e := l.Download(t.Context(), other, j.ArtifactID); !errors.Is(e, r.ErrNotFound) {
				t.Errorf("another person's download: %v", e)
			}
		})
	}
}

func TestAKeyIsOnePrint(t *testing.T) {
	l := newLarge(t, 40, 5000, printing(&press{}))
	id := l.run("run")
	first := l.print(id, aPrint(0, 1), "print")
	again, e := l.SubmitPrint(t.Context(), l.p, id, aPrint(0, 1), "print")
	if e != nil || again.ID != first.ID {
		t.Fatalf("the same request: %+v %v", again, e)
	}
	changed := map[string]r.DocumentPrint{"other documents": aPrint(0, 2), "fewer documents": aPrint(0), "another version": aPrint(0, 1), "another template": aPrint(0, 1), "another content": aPrint(0, 1)}
	v := changed["another version"]
	v.TemplateVersion = 3
	changed["another version"] = v
	v = changed["another template"]
	v.TemplateID = strings.Repeat("ef", 16)
	changed["another template"] = v
	v = changed["another content"]
	v.Template = `{"a":2}`
	changed["another content"] = v
	for name, in := range changed {
		if _, e := l.SubmitPrint(t.Context(), l.p, id, in, "print"); !errors.Is(e, r.ErrConflict) {
			t.Errorf("%s under the same key: %v", name, e)
		}
	}
	if _, e := l.SubmitPrint(t.Context(), l.p, l.run("again"), aPrint(0, 1), "print"); !errors.Is(e, r.ErrConflict) {
		t.Errorf("another run under the same key: %v", e)
	}
}

func TestWhatCannotBePrintedIsRefusedBeforeAJob(t *testing.T) {
	l := newLarge(t, 40, 5000, printing(&press{}))
	id := l.run("run")
	many := make([]int, r.MaxPrintDocuments+1)
	for i := range many {
		many[i] = i
	}
	for name, documents := range map[string][]int{"none": nil, "too many": many, "out of order": {2, 1}, "one twice": {1, 1}, "before the first": {-1, 0}, "beyond any run": {r.MaxPrintRows}} {
		if _, e := l.SubmitPrint(t.Context(), l.p, id, aPrint(documents...), "k"); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("%s: %v", name, e)
		}
	}
	for name, change := range map[string]func(*r.DocumentPrint){
		"no template":     func(v *r.DocumentPrint) { v.Template = "" },
		"no version":      func(v *r.DocumentPrint) { v.TemplateVersion = 0 },
		"no template id":  func(v *r.DocumentPrint) { v.TemplateID = "x" },
		"a huge template": func(v *r.DocumentPrint) { v.Template = strings.Repeat("a", r.MaxTemplateBytes+1) },
	} {
		in := aPrint(0)
		change(&in)
		if _, e := l.SubmitPrint(t.Context(), l.p, id, in, "k"); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("%s: %v", name, e)
		}
	}
	// A snapshot of a query is no run of a report: nobody has said that it may be printed.
	plain := l.freeze(contractsim.LinesQuery(), "plain").SnapshotID
	if _, e := l.SubmitPrint(t.Context(), l.p, plain, aPrint(0), "k"); !errors.Is(e, r.ErrUnsupported) {
		t.Errorf("a snapshot of no report: %v", e)
	}
	if _, e := l.PrintableSnapshot(t.Context(), l.p, plain); !errors.Is(e, r.ErrUnsupported) {
		t.Errorf("the plan of a snapshot of no report: %v", e)
	}
	other := l.p
	other.Subject = "somebody-else"
	if _, e := l.SubmitPrint(t.Context(), other, id, aPrint(0), "k"); !errors.Is(e, r.ErrNotFound) {
		t.Errorf("another person's run: %v", e)
	}
	if _, e := l.PrintableSnapshot(t.Context(), other, id); !errors.Is(e, r.ErrNotFound) {
		t.Errorf("the plan of another person's run: %v", e)
	}
	// A deployment that renders no documents prints nothing.
	none := newLarge(t, 40, 5000, nil)
	run := none.run("run")
	if _, e := none.SubmitPrint(t.Context(), none.p, run, aPrint(0), "k"); !errors.Is(e, r.ErrUnsupported) || none.CanPrint() || !l.CanPrint() {
		t.Errorf("without a printer: %v", e)
	}
	if _, e := none.PrintableSnapshot(t.Context(), none.p, run); !errors.Is(e, r.ErrUnsupported) {
		t.Errorf("a plan without a printer: %v", e)
	}
	jobs, e := l.Jobs(t.Context(), l.p, r.JobListing{Limit: 10, Kind: "export"})
	if e != nil || len(jobs) != 0 {
		t.Errorf("%v %v", jobs, e)
	}
}

func TestARunOfTooManyRowsIsNotPrinted(t *testing.T) {
	p := &press{}
	l := newLarge(t, r.MaxPrintRows+1, 50000, printing(p))
	id := l.run("run")
	if _, e := l.PrintableSnapshot(t.Context(), l.p, id); !errors.Is(e, r.ErrTooLarge) {
		t.Errorf("the plan: %v", e)
	}
	if j := l.print(id, aPrint(0), "k"); j.State != "failed" || j.ErrorCode != r.ErrTooLarge.Error() || len(p.asked) != 0 {
		t.Errorf("the print: %+v, the printer was asked %d times", j, len(p.asked))
	}
}

// The bytes of the rows are bounded as well as their number, by what the parts say of themselves: none is read to find out.
func TestARunOfTooManyBytesIsNotPrinted(t *testing.T) {
	l := newLarge(t, 40, 5000, printing(&press{}))
	const half = r.MaxPrintRowBytes / 2
	for name, c := range map[string]struct {
		bytes int
		want  error
	}{"as much as is held, and then read: the store has no such part": {half, r.ErrIntegrity}, "a byte more": {half + 1, r.ErrTooLarge}} {
		v := r.Snapshot{Result: r.Result{Parts: []r.PartRef{{Rows: 10, Bytes: half}, {Rows: 10, Bytes: c.bytes}}}}
		if _, e := l.Whole(t.Context(), l.p.Identity, v); !errors.Is(e, c.want) {
			t.Errorf("%s: %v, want %v", name, e, c.want)
		}
	}
}

// The source is asked again when the print is made and when it is handed out.
func TestAPrintIsAuthorizedNow(t *testing.T) {
	p := &press{}
	l := newLarge(t, 40, 5000, printing(p))
	id := l.run("run")
	done := l.print(id, aPrint(0), "one")
	j, e := l.SubmitPrint(t.Context(), l.p, id, aPrint(1), "two")
	if e != nil {
		t.Fatal(e)
	}
	l.source.Revoke(contractsim.DemoOwner(l.p, contractsim.LinesIntegration))
	_, _ = l.RunOne(t.Context())
	stored, e := l.store.Job(t.Context(), l.p.Identity, j.ID)
	if e != nil || stored.State != "failed" || stored.ErrorCode != r.ErrDenied.Error() || len(p.asked) != 1 {
		t.Errorf("a print after the right was taken: %+v %v, the printer was asked %d times", stored, e, len(p.asked))
	}
	if _, e := l.Download(t.Context(), l.p, done.ArtifactID); !errors.Is(e, r.ErrDenied) {
		t.Errorf("the download after the right was taken: %v", e)
	}
	if _, e := l.SubmitPrint(t.Context(), l.p, id, aPrint(2), "three"); !errors.Is(e, r.ErrDenied) {
		t.Errorf("a new print after the right was taken: %v", e)
	}
}

func TestAFileThatIsNoPrintIsNotPublished(t *testing.T) {
	for name, c := range map[string]struct {
		p    press
		code error
	}{
		"nothing":                       {press{out: &r.IssueResult{Pages: 2}}, r.ErrBudget},
		"no PDF":                        {press{out: &r.IssueResult{PDF: []byte("hello, world"), Pages: 2}}, r.ErrIntegrity},
		"fewer pages than documents":    {press{out: &r.IssueResult{PDF: []byte("%PDF-1.7"), Pages: 1}}, r.ErrIntegrity},
		"more pages than a print has":   {press{out: &r.IssueResult{PDF: []byte("%PDF-1.7"), Pages: r.MaxPrintPages + 1}}, r.ErrIntegrity},
		"a file larger than a file may": {press{out: &r.IssueResult{PDF: append([]byte("%PDF-1.7"), make([]byte, r.MaxArtifactBytes)...), Pages: 2}}, r.ErrBudget},
		"a document that does not fit":  {press{err: r.ErrUnsupported}, r.ErrUnsupported},
	} {
		l := newLarge(t, 40, 5000, printing(&c.p))
		if j := l.print(l.run("run"), aPrint(0, 1), "print"); j.State != "failed" || j.ErrorCode != c.code.Error() || j.ArtifactID != "" {
			t.Errorf("%s: %+v, want %v", name, j, c.code)
		}
	}
}

// What a store admits: a print is whole, is a PDF export of a report's run and has a hash that binds it. An export that is no print is encoded
// as it was.
func TestAPrintJobIsWhole(t *testing.T) {
	l := newLarge(t, 40, 5000, printing(&press{}))
	id := l.run("run")
	view, e := l.SubmitPrint(t.Context(), l.p, id, aPrint(0, 1), "print")
	if e != nil {
		t.Fatal(e)
	}
	good, e := l.store.Job(t.Context(), l.p.Identity, view.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e := r.ValidateAdmission(good); e != nil {
		t.Fatal(e)
	}
	if e := r.ValidateReduced(r.ReduceJob(good)); e != nil {
		t.Errorf("reduced: %v", e)
	}
	again := func(j *r.Job) { j.RequestHash = r.PrintRequestHash(j.SnapshotID, *j.Report, *j.Print) }
	for name, change := range map[string]func(*r.Job){
		"another hash":            func(j *r.Job) { j.RequestHash = strings.Repeat("0", 64) },
		"another document":        func(j *r.Job) { j.Print.Documents[1] = 5 },
		"no document":             func(j *r.Job) { j.Print.Documents = nil; again(j) },
		"a template that differs": func(j *r.Job) { j.Print.Template = `{"a":3}`; again(j) },
		"a workbook":              func(j *r.Job) { j.Format = "" },
		"no report":               func(j *r.Job) { j.Report = nil },
		"a table too":             func(j *r.Job) { j.Presentation = &r.Presentation{} },
		"a large file":            func(j *r.Job) { j.LargeRows = 2000 },
		"an issue's template":     func(j *r.Job) { j.TemplateID = j.Print.TemplateID },
		"a snapshot job": func(j *r.Job) {
			j.Kind, j.Format, j.SnapshotID, j.RequestHash = "snapshot", "", "", r.SnapshotRequestHash(j.Query, j.Report)
		},
	} {
		b, _ := json.Marshal(good)
		var j r.Job
		if e := json.Unmarshal(b, &j); e != nil {
			t.Fatal(e)
		}
		change(&j)
		if e := r.ValidateAdmission(j); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("%s: %v", name, e)
		}
		if name == "a snapshot job" {
			j = r.ReduceJob(j)
			if e := r.ValidateReduced(j); !errors.Is(e, r.ErrInvalid) {
				t.Errorf("%s, reduced: %v", name, e)
			}
		}
	}
	good.Print = nil
	if b, _ := json.Marshal(good); regexp.MustCompile(`"Print"`).Match(b) {
		t.Errorf("an export without a print says %s", b)
	}
}

func TestTheStampOfAPrint(t *testing.T) {
	at := time.Date(2026, 7, 1, 3, 4, 5, 0, time.UTC)
	for zone, want := range map[string]string{
		"Asia/Shanghai":    "PRINTED 2026-07-01 11:04:05 +08:00 - x",
		"America/New_York": "PRINTED 2026-06-30 23:04:05 -04:00 - x",
		"UTC":              "PRINTED 2026-07-01 03:04:05 +00:00 - x",
		"Nowhere/Land":     "PRINTED 2026-07-01 03:04:05 +00:00 - x",
	} {
		if got := r.PrintStamp(at, zone, "x"); got != want {
			t.Errorf("%s: %q, want %q", zone, got, want)
		}
	}
}
