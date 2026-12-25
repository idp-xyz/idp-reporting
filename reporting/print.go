package reporting

import (
	"context"
	"slices"
	"time"
)

// A print (S32-A, docs/S32A_SCOPE.md, docs/ADR_0034_DAILY_PRINTING.md) is a PDF of documents made from the run of a report through one of the
// report's templates, without a number. It is an export job in everything: the snapshot, the source's authorization, the quotas and the
// lifetime are an export's. It is no issue: no product is asked for a number, and no record of an issued document is made. Which report
// allows it is not the core's to know; the caller has checked it, as it has checked a layout.

// The bounds of one print, and of what may be printed from.
const (
	// MaxPrintDocuments documents and MaxPrintPages pages are one file at most: a stack of paper that a person can still look through, and
	// what the renderer makes within its time.
	MaxPrintDocuments = 500
	MaxPrintPages     = 1000
	// MaxPrintPlan is how many documents a run may be for somebody to choose among them.
	MaxPrintPlan = 2000
	// MaxPrintRows rows, and MaxPrintRowBytes bytes of them, are what a run may have to be printed from: they are held in memory at once,
	// because the rows of one document need not lie together.
	MaxPrintRows     = 20000
	MaxPrintRowBytes = 16 << 20
)

// DocumentPrint is what a print job freezes: the template's version with its canonical configuration, as an issue job freezes it, and which of
// the documents the run makes under it, by their place in the order of the result, from 0, ascending.
type DocumentPrint struct {
	TemplateID      string
	TemplateVersion int
	TemplateSHA256  string
	Template        string
	Documents       []int
}

func (v *DocumentPrint) clone() *DocumentPrint {
	if v == nil {
		return nil
	}
	out := *v
	out.Documents = slices.Clone(v.Documents)
	return &out
}

func (v DocumentPrint) valid() bool {
	if !validID(v.TemplateID) || v.TemplateVersion < 1 || len(v.Template) < 2 || len(v.Template) > MaxTemplateBytes || v.TemplateSHA256 != bytesDigest([]byte(v.Template)) {
		return false
	}
	return ValidPrintSelection(v.Documents)
}

// ValidPrintSelection says whether the places name 1 to MaxPrintDocuments documents that a run can have, ascending, each once.
func ValidPrintSelection(documents []int) bool {
	if len(documents) == 0 || len(documents) > MaxPrintDocuments {
		return false
	}
	before := -1
	for _, n := range documents {
		if n <= before || n >= MaxPrintRows {
			return false
		}
		before = n
	}
	return true
}

// PrintSummary is what the view of a print job says of it: the template and how many documents are in the file. It names no document.
type PrintSummary struct {
	TemplateID      string `json:"template_id"`
	TemplateVersion int    `json:"template_version"`
	Documents       int    `json:"documents"`
}

// PrintRequestHash binds a print job to the snapshot, the report's version, the template's version and the documents, so that a replay of its
// key with any other of them is a conflict.
func PrintRequestHash(snapshotID string, run ReportRun, v DocumentPrint) string {
	return Digest(struct {
		SnapshotID, ReportID, ReportSpace string
		ReportVersion                     int
		TemplateID                        string
		TemplateVersion                   int
		TemplateSHA256                    string
		Documents                         []int
	}{snapshotID, run.ID, run.Space, run.Version, v.TemplateID, v.TemplateVersion, v.TemplateSHA256, v.Documents})
}

// AuditReportPrint is the audit action of a print: its object is the print job, whose id stands on every page of the paper.
const AuditReportPrint = "report.print"

// PrintStamp is what stands in the strip of every page of a print, where a preview has its banner and an issued document its number: when it
// was printed, in the timezone of the report with its offset, and the job, which leads to who printed it.
func PrintStamp(at time.Time, timezone, id string) string {
	zone, e := time.LoadLocation(timezone)
	if e != nil {
		zone = time.UTC
	}
	return "PRINTED " + at.In(zone).Format("2006-01-02 15:04:05 -07:00") + " - " + id
}

// Printer makes the file of a print job.
type Printer interface {
	Print(context.Context, PrintRequest) (IssueResult, error)
}

// PrintRequest is a print job's file to be made: Snapshot has all rows of the run, however large it is.
type PrintRequest struct {
	Print    DocumentPrint
	Owner    Owner
	Snapshot Snapshot
	Stamp    string
	At       time.Time // UTC, whole second: the PDF's creation date
}

// CanPrint says whether the deployment makes prints.
func (s *Service) CanPrint() bool { return s.printer != nil && s.writers["pdf"] != nil }

// whole is the snapshot with all of its rows, for what is printed from it; ErrTooLarge for a run of more than MaxPrintRows of them.
func (s *Service) whole(ctx context.Context, i Identity, snap Snapshot) (Snapshot, error) {
	if !snap.Result.Large() {
		return snap, nil
	}
	size := 0
	for _, p := range snap.Result.Parts {
		size += p.Bytes
	}
	if snap.Result.RowCount() > MaxPrintRows || size > MaxPrintRowBytes {
		return Snapshot{}, ErrTooLarge
	}
	rows := make([][]Cell, 0, snap.Result.RowCount())
	for n := range snap.Result.Parts {
		if e := ctx.Err(); e != nil {
			return Snapshot{}, e
		}
		some, e := s.part(ctx, i, snap, n)
		if e != nil {
			return Snapshot{}, e
		}
		rows = append(rows, some...)
	}
	snap.Result.Rows, snap.Result.Parts = rows, nil
	return snap, nil
}

// PrintableSnapshot is the caller's snapshot with all of its rows, for the caller that plans a print or admits one (the HTTP layer, which owns
// the reports and the templates). The checks are those of an export: the snapshot is the caller's and the source allows it now. ErrUnsupported
// for a deployment that prints nothing and a snapshot that is no report's run, ErrTooLarge for one with too many rows. Never expose it over
// HTTP.
func (s *Service) PrintableSnapshot(ctx context.Context, p Principal, id string) (Snapshot, error) {
	if !s.CanPrint() {
		return Snapshot{}, ErrUnsupported
	}
	snap, e := s.frozen(ctx, p, id)
	if e != nil {
		return Snapshot{}, e
	}
	if snap.Report == nil {
		return Snapshot{}, ErrUnsupported
	}
	return s.whole(ctx, p.Identity, snap)
}

// SubmitPrint admits a print of the caller's snapshot of a report's run. The caller has checked that the report allows the template to be
// printed, that the principal may use it and that the run has the documents; the job freezes the template, so that what was checked is what
// is printed.
func (s *Service) SubmitPrint(ctx context.Context, p Principal, id string, in DocumentPrint, key string) (JobView, error) {
	if !s.CanPrint() {
		return JobView{}, ErrUnsupported
	}
	in.TemplateSHA256 = bytesDigest([]byte(in.Template))
	if !validKey(key) || !in.valid() {
		return JobView{}, ErrInvalid
	}
	snap, e := s.frozen(ctx, p, id)
	if e != nil {
		return JobView{}, e
	}
	if snap.Report == nil {
		return JobView{}, ErrUnsupported
	}
	keep, e := s.keepFile(snap)
	if e != nil {
		return JobView{}, e
	}
	j, e := s.repo.Admit(ctx, Job{ID: NewID(), Owner: snap.Owner, Kind: "export", State: "queued", Key: key, RequestHash: PrintRequestHash(id, *snap.Report, in), Query: snap.Query, Prepared: snap.Prepared, SnapshotID: id, Format: "pdf", KeepUntil: keep, Report: snap.Report.Clone(), Print: in.clone()}, s.quotas)
	if e != nil {
		return JobView{}, e
	}
	return view(j), nil
}

// print makes the file of a print job from its verified snapshot.
func (s *Service) print(ctx context.Context, j Job, snap Snapshot) ([]byte, error) {
	if !s.CanPrint() {
		return nil, ErrUnsupported
	}
	whole, e := s.whole(ctx, j.Owner.Identity, snap)
	if e != nil {
		return nil, e
	}
	at := s.now().UTC().Truncate(time.Second)
	out, e := s.printer.Print(ctx, PrintRequest{Print: *j.Print.clone(), Owner: j.Owner, Snapshot: whole, Stamp: PrintStamp(at, snap.Query.Timezone, j.ID), At: at})
	if e != nil {
		return nil, e
	}
	if out.Pages < len(j.Print.Documents) || out.Pages > MaxPrintPages {
		return nil, ErrIntegrity
	}
	return out.PDF, nil
}
