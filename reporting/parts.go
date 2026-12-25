package reporting

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"iter"
	"reflect"
	"time"
)

// Large results (S29-A, ADR 0033): a result of more than MaxRows rows or MaxResultBytes bytes, of a dataset that declares how many rows a
// read of it may have. Its rows are in parts beside the snapshot, and the snapshot holds, for each part in order, how many rows it has and
// the digest of what it says; so the snapshot's own digest still stands for every value of every row.
const (
	// MaxLargeRows is the most rows a dataset may declare for a read (Dataset.MaxRows), and the most of a result.
	MaxLargeRows = 1_000_000
	// PartRows and MaxPartBytes bound one part: its rows, and their JSON.
	PartRows     = MaxRows
	MaxPartBytes = MaxResultBytes
	// MaxLargeBytes bounds the JSON of all the rows of one result.
	MaxLargeBytes = 1 << 30
	// FilePartBytes is the size of a part of a large file but its last, and MaxLargeArtifactBytes the most of the file.
	FilePartBytes         = 4 << 20
	MaxLargeArtifactBytes = 256 << 20
	// LargePageSize is how many rows the worker asks a source for at a time when the dataset declares a large read. A page may have fewer.
	LargePageSize = 1000
	// renewEvery is how often a job that may take long renews its lease while it goes forward, well inside LeaseDuration.
	renewEvery = 5 * time.Second
)

// ErrTooLarge: the result is large, and what was asked for takes only a result that is not (ADR 0033 decision 3).
var ErrTooLarge = errors.New("RESULT_TOO_LARGE")

// PartRef is what a snapshot says of one part of its rows: how many, how many bytes their JSON has, and its digest. An artifact says the same
// of a part of a large file: how many rows of the result went into it, its bytes and their digest.
type PartRef struct {
	Rows   int    `json:"rows"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// Part is a part of a large result on its way into the store: the Number-th, from 0, of the snapshot or the artifact Asset, which is
// published after its last part. A snapshot's has some consecutive rows; an artifact's has some bytes of the file, and how many rows of the
// result went into them.
type Part struct {
	Asset    string
	Number   int
	Rows     [][]Cell
	File     []byte
	FileRows int
}

// LargeWriter is a WorkbookWriter that can write the file of a large result (ADR 0033 decision 7): to out as it goes, from the snapshot without
// its rows and the rows some at a time, through the presentation when there is one. An error of rows or of out ends it and is its error.
type LargeWriter interface {
	WorkbookWriter
	WriteLarge(ctx context.Context, out io.Writer, s Snapshot, p *Presentation, rows iter.Seq2[[][]Cell, error]) error
}

// ErrSubtotalOrder: the subtotals of a large result were asked for, and its rows are not ordered by the column they are of: the rows of a
// group would have to be found in the whole result first.
var ErrSubtotalOrder = errors.New("SUBTOTAL_NEEDS_ORDER")

// Large says whether the rows are in parts.
func (v Result) Large() bool { return len(v.Parts) > 0 }

// RowCount is how many rows the result has, wherever they are.
func (v Result) RowCount() int {
	n := len(v.Rows)
	for _, p := range v.Parts {
		n += p.Rows
	}
	return n
}

// validMaxRows is the rule of Dataset.MaxRows and of the job that carries it: nothing, or more than every dataset may have anyway.
func validMaxRows(n int) bool { return n == 0 || (n > MaxRows && n <= MaxLargeRows) }

// PartKind is the kind of asset whose parts a job makes: "snapshot", "artifact", or "" for a job that makes none.
func PartKind(j Job) string {
	switch {
	case j.LargeRows == 0:
		return ""
	case j.Kind == "snapshot":
		return "snapshot"
	case j.Kind == "export":
		return "artifact"
	}
	return ""
}

// EncodePart holds a part to the job that makes it and gives what the store keeps, the JSON of the rows or the bytes of the file, and what the
// asset will say of it.
func EncodePart(j Job, p Part) (PartRef, []byte, error) {
	kind := PartKind(j)
	if kind == "" || !validID(p.Asset) || p.Number < 0 || p.Number >= MaxLargeRows {
		return PartRef{}, nil, ErrIntegrity
	}
	if kind == "artifact" {
		if p.Rows != nil || len(p.File) < 1 || len(p.File) > FilePartBytes || p.FileRows < 0 || p.FileRows > j.LargeRows {
			return PartRef{}, nil, ErrIntegrity
		}
		return PartRef{Rows: p.FileRows, Bytes: len(p.File), SHA256: bytesDigest(p.File)}, p.File, nil
	}
	if p.File != nil || p.FileRows != 0 || len(p.Rows) < 1 || len(p.Rows) > PartRows || validateRows(p.Rows, j.Columns) != nil {
		return PartRef{}, nil, ErrIntegrity
	}
	b, e := json.Marshal(p.Rows)
	if e != nil || len(b) > MaxPartBytes {
		return PartRef{}, nil, ErrBudget
	}
	return PartRef{Rows: len(p.Rows), Bytes: len(b), SHA256: bytesDigest(b)}, b, nil
}

// decodePart is EncodePart's way back: the rows of a stored part, held to what the snapshot says of it and to the columns.
func decodePart(b []byte, ref PartRef, cols []Column) ([][]Cell, error) {
	rows, e := JoinRows(b, ref)
	if e != nil || validateRows(rows, cols) != nil {
		return nil, ErrIntegrity
	}
	return rows, nil
}

// SplitRows makes parts of rows that are all there: what the parts are said to be, and the JSON of each. ErrBudget when one row alone is more
// than a part may have.
func SplitRows(rows [][]Cell) ([]PartRef, [][]byte, error) {
	var refs []PartRef
	var parts [][]byte
	part, held := []byte{'['}, 0
	end := func() {
		part = append(part, ']')
		refs, parts = append(refs, PartRef{Rows: held, Bytes: len(part), SHA256: bytesDigest(part)}), append(parts, part)
		part, held = []byte{'['}, 0
	}
	for _, row := range rows {
		b, e := json.Marshal(row)
		if e != nil {
			return nil, nil, e
		}
		if len(b)+2 > MaxPartBytes {
			return nil, nil, ErrBudget
		}
		if held == PartRows || held > 0 && len(part)+1+len(b)+1 > MaxPartBytes {
			end()
		}
		if held > 0 {
			part = append(part, ',')
		}
		part, held = append(part, b...), held+1
	}
	if held > 0 {
		end()
	}
	return refs, parts, nil
}

// JoinRows is SplitRows' way back for one part: its rows, held to what is said of it. That they are the columns' is the reader's to check.
func JoinRows(b []byte, ref PartRef) ([][]Cell, error) {
	if len(b) != ref.Bytes || bytesDigest(b) != ref.SHA256 {
		return nil, ErrIntegrity
	}
	var rows [][]Cell
	if e := json.Unmarshal(b, &rows); e != nil || len(rows) != ref.Rows {
		return nil, ErrIntegrity
	}
	return rows, nil
}

// validParts holds the list of parts of a snapshot to the job: every part has rows, no more in all than the dataset declared, within the
// bytes, and nothing beside them in the result itself. That the parts are stored as listed is the store's to check when it publishes.
func validParts(j Job, v Result) error {
	if j.LargeRows == 0 || v.Rows == nil || len(v.Rows) != 0 {
		return ErrIntegrity
	}
	rows, size := 0, 0
	for _, p := range v.Parts {
		if p.Rows < 1 || p.Rows > PartRows || p.Bytes < 1 || p.Bytes > MaxPartBytes || len(p.SHA256) != 64 {
			return ErrIntegrity
		}
		rows, size = rows+p.Rows, size+p.Bytes
	}
	if rows > j.LargeRows || size > MaxLargeBytes {
		return ErrBudget
	}
	return nil
}

// pace is what lets a job take as long as it goes forward (ADR 0033 decision 4). Every step forward puts the end of the work off by
// WorkTimeout and, when the last time is some seconds ago, renews the lease; a job without a step for WorkTimeout is cancelled. A nil pace
// is that of a small job, whose whole work has WorkTimeout and one lease.
type pace struct {
	s       *Service
	claim   Claim
	timer   *time.Timer
	renewed time.Time
}

func (p *pace) forward(ctx context.Context) error {
	if p == nil {
		return nil
	}
	p.timer.Reset(p.s.stall)
	if time.Since(p.renewed) < p.s.renew {
		return nil
	}
	if e := p.s.repo.Renew(ctx, p.claim, LeaseDuration); e != nil {
		return e
	}
	p.renewed = time.Now()
	return nil
}

// stored is forward after a step that renewed the lease itself.
func (p *pace) stored() {
	p.timer.Reset(p.s.stall)
	p.renewed = time.Now()
}

// paced gives the context a job's work runs in, and its pace. A small job has WorkTimeout; a large one has until the moment nothing could be
// published any more, as long as it goes forward.
func (s *Service) paced(ctx context.Context, claim Claim) (context.Context, *pace, context.CancelFunc) {
	if claim.Job.LargeRows == 0 {
		ctx, cancel := context.WithTimeout(ctx, WorkTimeout)
		return ctx, nil, cancel
	}
	ctx, cancel := context.WithTimeout(ctx, min(max(claim.Job.PublishDeadline().Sub(s.now()), WorkTimeout), MaxReadLifetime))
	p := &pace{s: s, claim: claim, timer: time.AfterFunc(s.stall, cancel), renewed: time.Now()}
	return ctx, p, func() { p.timer.Stop(); cancel() }
}

// claim claims the next job. A large one takes one of the service's places for large jobs and gives it back when it is done; while every
// place is taken only small jobs are claimed, so that a worker stays free for them.
func (s *Service) claim(ctx context.Context) (*Claim, func(), error) {
	done := func() {}
	select {
	case s.large <- struct{}{}:
	default:
		claim, e := s.repo.ClaimSmall(ctx, LeaseDuration)
		return claim, done, e
	}
	claim, e := s.repo.Claim(ctx, LeaseDuration)
	if e != nil || claim == nil || claim.Job.LargeRows == 0 {
		<-s.large
		return claim, done, e
	}
	return claim, func() { <-s.large }, nil
}

// gather is collect for a job of a dataset that declares a large read: the rows go into parts as they come, and are held in memory a part and
// a page at a time. A result that turns out to fit is the small one it would have been.
func (s *Service) gather(ctx context.Context, claim Claim, snapshot string, pace *pace) (Result, error) {
	j := claim.Job
	if e := s.current(ctx, j.Owner, j.Query, j.Prepared); e != nil {
		return Result{}, e
	}
	out := s.blank(j.Owner, j.Prepared, j.Columns)
	held, size := [][]Cell{}, 2 // the rows not yet in a part, and the bytes of their JSON: two brackets, and a comma after every row but one
	rows, total := 0, 0
	put := func() error {
		part := Part{Asset: snapshot, Number: len(out.Parts), Rows: held}
		ref, e := s.repo.PutPart(ctx, claim, part, LeaseDuration)
		if e != nil {
			return e
		}
		pace.stored()
		if total += ref.Bytes; total > MaxLargeBytes {
			return ErrBudget
		}
		out.Parts = append(out.Parts, ref)
		held, size = [][]Cell{}, 2
		return nil
	}
	e := s.pages(ctx, j.Owner, j.Query, j.Prepared, j.Columns, LargePageSize, func(page SourcePage) (bool, error) {
		out.Totals = page.Totals
		if rows += len(page.Rows); rows > j.LargeRows {
			return false, ErrBudget
		}
		for _, row := range page.Rows {
			b, e := json.Marshal(row)
			if e != nil {
				return false, e
			}
			if len(held) == PartRows || size+len(b) > MaxPartBytes && len(held) > 0 {
				if e := put(); e != nil {
					return false, e
				}
			}
			held, size = append(held, row), size+len(b)+1
		}
		return true, pace.forward(ctx)
	})
	if e != nil {
		return Result{}, e
	}
	if len(out.Parts) == 0 {
		out.Rows = held
		if b, e := json.Marshal(out); e == nil && len(b) <= MaxResultBytes {
			return out, nil
		}
		out.Rows = [][]Cell{}
	}
	if len(held) > 0 {
		if e := put(); e != nil {
			return Result{}, e
		}
	}
	if len(out.Parts) == 0 {
		return Result{}, ErrBudget // no rows, and still more bytes than a result may have
	}
	return out, s.current(ctx, j.Owner, j.Query, j.Prepared)
}

// pages reads the pages of a read in turn, each held to the read, the query and the columns and with the totals of the first, and gives them
// to each until it answers false or the read ends.
func (s *Service) pages(ctx context.Context, o Owner, q QuerySpec, p PreparedRead, cols []Column, size int, each func(SourcePage) (bool, error)) error {
	c, sc, e := s.sourceOwner(o)
	if e != nil {
		return e
	}
	var totals map[string]Cell
	cursor := ""
	seen := map[string]bool{}
	for n := 0; ; n++ {
		if e := ctx.Err(); e != nil {
			return e
		}
		page, e := c.Adapter.ReadPage(ctx, sc, p, cursor, size)
		if e != nil {
			return e
		}
		if page.Ref != p.Ref || page.QueryHash != p.QueryHash || page.Watermark != p.Watermark || len(page.Rows) > size {
			return ErrIntegrity
		}
		if e = validateRows(page.Rows, cols); e != nil {
			return e
		}
		if e = validateTotals(page.Totals, q, cols); e != nil {
			return e
		}
		if n == 0 {
			totals = page.Totals
		} else if !reflect.DeepEqual(totals, page.Totals) {
			return ErrIntegrity
		}
		more, e := each(page)
		if e != nil || !more || page.NextCursor == "" {
			return e
		}
		// Every page that is not the last has rows, so a read ends: after as many pages as it has rows at most.
		if len(page.Rows) == 0 || len(page.NextCursor) > 2048 || seen[page.NextCursor] {
			return ErrIntegrity
		}
		seen[page.NextCursor] = true
		cursor = page.NextCursor
	}
}

// blank is the result of a read before its first row. The evidence says where the data comes from in the word of the connection's adapter
// (S08-A): never a constant of the platform.
func (s *Service) blank(o Owner, p PreparedRead, cols []Column) Result {
	return Result{Columns: cols, Rows: [][]Cell{}, Completeness: "complete", Issues: []string{}, Evidence: Evidence{QueryHash: p.QueryHash, SourceRef: p.Ref, Watermark: p.Watermark, DataClass: s.classes[[2]string{o.Tenant, o.Integration}]}}
}

// first is a preview of a dataset that declares a large read (ADR 0033 decision 8): the first rows and the totals, and no more of the read
// than they take.
func (s *Service) first(ctx context.Context, o Owner, q QuerySpec, p PreparedRead, cols []Column) (Result, error) {
	if e := s.current(ctx, o, q, p); e != nil {
		return Result{}, e
	}
	out := s.blank(o, p, cols)
	e := s.pages(ctx, o, q, p, cols, q.Page.Limit, func(page SourcePage) (bool, error) {
		out.Totals = page.Totals
		held := out.Rows
		out.Rows = append(held[:len(held):len(held)], page.Rows...)
		b, e := json.Marshal(out)
		if e != nil {
			return false, e
		}
		if len(b) > MaxResultBytes {
			if len(held) == 0 {
				return false, ErrBudget
			}
			out.Rows, out.Completeness = held, "preview"
			return false, nil
		}
		if len(out.Rows) > q.Page.Limit {
			out.Rows, out.Completeness = out.Rows[:q.Page.Limit], "preview"
			return false, nil
		}
		if len(out.Rows) == q.Page.Limit && page.NextCursor != "" {
			out.Completeness = "preview"
			return false, nil
		}
		return true, nil
	})
	if e != nil {
		return Result{}, e
	}
	return out, s.current(ctx, o, q, p)
}

// rowsAt is some rows of a snapshot from start: limit of them, or as many as there are. The rows of a large one come from the parts they lie
// in, each held to its digest. Where a row is so long that a part has few of them there may be fewer than limit: no page reads more than two
// parts' worth of bytes, and the next one goes on from where it ended.
func (s *Service) rowsAt(ctx context.Context, i Identity, snap Snapshot, start, limit int) ([][]Cell, error) {
	if !snap.Result.Large() {
		return snap.Result.Rows[start:min(start+limit, len(snap.Result.Rows))], nil
	}
	out := [][]Cell{}
	first, read := 0, 0
	for n, ref := range snap.Result.Parts {
		if len(out) == limit || (read > 0 && read+ref.Bytes > 2*MaxPartBytes) {
			break
		}
		if first+ref.Rows > start {
			rows, e := s.part(ctx, i, snap, n)
			if e != nil {
				return nil, e
			}
			read += ref.Bytes
			from := max(start-first, 0)
			out = append(out, rows[from:min(from+limit-len(out), len(rows))]...)
		}
		first += ref.Rows
	}
	return out, nil
}

// part reads one part of a large snapshot. A part the store does not have, although the snapshot is in force, is a store that does not agree
// with itself.
func (s *Service) part(ctx context.Context, i Identity, snap Snapshot, n int) ([][]Cell, error) {
	b, e := s.repo.Part(ctx, i, snap.ID, n)
	if errors.Is(e, ErrNotFound) {
		return nil, ErrIntegrity
	}
	if e != nil {
		return nil, e
	}
	return decodePart(b, snap.Result.Parts[n], snap.Result.Columns)
}

// allRows gives the rows of a large snapshot, a part at a time. Each part is a step forward of the job.
func (s *Service) allRows(ctx context.Context, i Identity, snap Snapshot, pace *pace) iter.Seq2[[][]Cell, error] {
	return func(yield func([][]Cell, error) bool) {
		for n := range snap.Result.Parts {
			rows, e := s.part(ctx, i, snap, n)
			if e == nil {
				e = pace.forward(ctx)
			}
			if !yield(rows, e) || e != nil {
				return
			}
		}
	}
}

// writeLarge makes the artifact of an export of a large snapshot: the writer writes, and what it wrote goes into parts of FilePartBytes.
func (s *Service) writeLarge(ctx context.Context, claim Claim, snap Snapshot, w LargeWriter, pace *pace) (*Artifact, error) {
	j := claim.Job
	layoutID, layoutVersion := layoutOf(j.Presentation)
	a := withBasis(Artifact{ID: NewID(), Owner: j.Owner, SnapshotID: snap.ID, Format: j.Format, ExpiresAt: fileEnd(j, snap), LayoutID: layoutID, LayoutVersion: layoutVersion}, j)
	shown := snap
	shown.ExpiresAt = a.ExpiresAt
	out := &fileParts{ctx: ctx, s: s, claim: claim, pace: pace, id: a.ID, whole: sha256.New()}
	rows := func(yield func([][]Cell, error) bool) {
		for some, e := range s.allRows(ctx, j.Owner.Identity, snap, pace) {
			out.rows += len(some)
			if !yield(some, e) {
				return
			}
		}
	}
	if _, ok := w.(SummaryFile); ok && (j.Presentation == nil || len(j.Presentation.Summaries) == 0) {
		return nil, ErrTooLarge
	}
	if e := w.WriteLarge(ctx, out, shown, j.Presentation, rows); e != nil {
		return nil, e
	}
	if e := out.flush(); e != nil {
		return nil, e
	}
	a.Parts, a.Size, a.SHA256 = out.parts, out.size, fmt.Sprintf("%x", out.whole.Sum(nil))
	return &a, nil
}

// fileParts is what a large file is written to: the parts of the artifact id.
type fileParts struct {
	ctx   context.Context
	s     *Service
	claim Claim
	pace  *pace
	id    string
	held  []byte
	rows  int // of the result, since the last part
	size  int
	parts []PartRef
	whole hash.Hash
}

func (f *fileParts) Write(b []byte) (int, error) {
	if f.size += len(b); f.size > MaxLargeArtifactBytes {
		return 0, ErrBudget
	}
	f.whole.Write(b)
	for rest := b; len(rest) > 0; {
		n := min(FilePartBytes-len(f.held), len(rest))
		f.held, rest = append(f.held, rest[:n]...), rest[n:]
		if len(f.held) == FilePartBytes {
			if e := f.flush(); e != nil {
				return 0, e
			}
		}
	}
	return len(b), nil
}

func (f *fileParts) flush() error {
	if len(f.held) == 0 {
		return nil
	}
	ref, e := f.s.repo.PutPart(f.ctx, f.claim, Part{Asset: f.id, Number: len(f.parts), File: f.held, FileRows: f.rows}, LeaseDuration)
	if e != nil {
		return e
	}
	f.pace.stored()
	f.parts, f.held, f.rows = append(f.parts, ref), nil, 0
	return nil
}

// ArtifactContent gives the bytes of an artifact that Download answered: those it carries, or those of a large file part after part, each held
// to what the row says of it before it is given.
func (s *Service) ArtifactContent(ctx context.Context, p Principal, a Artifact) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		if len(a.Parts) == 0 {
			yield(a.Content, nil)
			return
		}
		for n, ref := range a.Parts {
			read, cancel := context.WithTimeout(ctx, WorkTimeout)
			b, e := s.repo.Part(read, p.Identity, a.ID, n)
			cancel()
			if errors.Is(e, ErrNotFound) || e == nil && (len(b) != ref.Bytes || bytesDigest(b) != ref.SHA256) {
				b, e = nil, fmt.Errorf("a part of the file does not match its row: %w", ErrIntegrity)
			}
			if !yield(b, e) || e != nil {
				return
			}
		}
	}
}
