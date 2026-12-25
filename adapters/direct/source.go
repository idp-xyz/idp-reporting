package direct

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	r "idp.local/reporting/reporting"
)

// Platform is what a direct source needs of the platform it runs in, which the other adapters do not: the source has nobody of its own to
// ask who a person is, and nothing of its own to keep a read in.
type Platform struct {
	// SourceTenant is the connection's: a context of another is refused.
	SourceTenant string
	// Reads keeps the prepared reads.
	Reads ReadStore
	// Rights answers what the bindings in force let the owner read of the owner's product; false for nobody, and for a product without an
	// entry. It is asked at every call, so that a changed binding is in force at the next one.
	Rights func(owner r.Owner) (Rights, bool)
	// Datasets answers the published datasets of a connection that names no file.
	Datasets Datasets
	// Shelf is where the files of the connection are, when its relations are files (S31-F).
	Shelf Shelf
	// Report is told of a read that failed on the definition or the data: names and a code, no value (a dataset's id, a column's id).
	Report func(Failure)
	Now    func() time.Time
	// StoredRows is how many rows one person may hold in parts (reporting.Quotas); 0 is the default.
	StoredRows int
}

// Failure is a read of a direct source that failed for a reason the reader is not told and the operator needs.
type Failure struct {
	Tenant, Integration string
	Dataset             r.Ref
	Code                string
	Column              string // the dataset's column id, when the failure is of one
}

// The codes of a failure that are not a Problem's.
const (
	CodeUnavailable = "SOURCE_UNAVAILABLE"
	CodeTooSlow     = "STATEMENT_TIMED_OUT"
	CodeTooManyRows = "TOO_MANY_ROWS"
	CodeWritable    = "ACCOUNT_CAN_WRITE"
	CodeStatement   = "STATEMENT_FAILED"
	CodeRefused     = "KEY_REFUSED"
	CodeBusy        = "LARGE_READS_BUSY"
)

// Source is a direct source: the adapter of a connection declared `"adapter": "direct"`. Until UsePlatform it serves nothing.
type Source struct {
	backend   Backend
	schemas   []string
	queries   []string
	directory *DirectoryOptions
	file      Datasets // nil: the platform's own definitions
	platform  atomic.Pointer[Platform]
	recent    recent
	large     chan struct{} // the places of large reads
}

var (
	_ r.Adapter          = (*Source)(nil)
	_ r.ClassedAdapter   = (*Source)(nil)
	_ r.CompanyDirectory = (*Source)(nil)
	_ r.KeepingAdapter   = (*Source)(nil)
)

// New is a source over a backend. schemas are the schemas whose relations a definition may name and queries the names of the operator's
// own; datasets are the connection's, or nil for the platform's.
func New(b Backend, schemas, queries []string, directory *DirectoryOptions, datasets []Published) *Source {
	s := &Source{backend: b, schemas: slices.Clone(schemas), queries: slices.Clone(queries), directory: directory, large: make(chan struct{}, largeReads)}
	if datasets != nil {
		s.file = fixed(slices.Clone(datasets))
	}
	return s
}

// UsePlatform gives the source what it needs of the platform. The server calls it once, before it serves.
func (s *Source) UsePlatform(p Platform) error {
	if p.SourceTenant == "" || p.Reads == nil || p.Rights == nil || p.Datasets == nil && s.file == nil {
		return r.ErrInvalid
	}
	if b, ok := s.backend.(Filed); ok {
		if e := b.UseShelf(p.Shelf); e != nil {
			return e
		}
	}
	if p.Now == nil {
		p.Now = time.Now
	}
	if p.StoredRows == 0 {
		p.StoredRows = r.DefaultStoredRows
	}
	if p.Report == nil {
		p.Report = func(Failure) {}
	}
	s.platform.Store(&p)
	return nil
}

// Close closes the connections to the database.
func (s *Source) Close() { s.backend.Close() }

// DataClass: read by the platform, by what the operator told it (ADR 0032 decision 9), unless the rows are of a kind of their own, which the
// backend then says: a file that people filled in, a demonstration.
func (s *Source) DataClass() string {
	if own, ok := s.backend.(r.ClassedAdapter); ok && own.DataClass() != "" {
		return own.DataClass()
	}
	return r.DataClassDirect
}

// KeptResults: a result of a direct read may be kept beyond the read, because whom it may be shown to is asked of the bindings in force.
func (s *Source) KeptResults() bool { return true }

// OwnDatasets says whether the connection's datasets are the operator's file's and not the platform's.
func (s *Source) OwnDatasets() bool { return s.file != nil }

// FileDatasets are the datasets of the connection's own file, none when it has none.
func (s *Source) FileDatasets() []Published {
	own, _ := s.file.(fixed)
	return slices.Clone(own)
}

// Check asks the database whether the account only reads.
func (s *Source) Check(ctx context.Context) error { return s.backend.Check(ctx) }

// Relations lists what a definition may be made over.
func (s *Source) Relations(ctx context.Context) ([]SourceRelation, error) {
	return s.backend.Relations(ctx)
}

// Describe is the columns of a relation the connection allows.
func (s *Source) Describe(ctx context.Context, rel Relation) ([]SourceColumn, error) {
	if s.allowed(rel) != "" {
		return nil, ErrRelation
	}
	return s.backend.Describe(ctx, rel, nil)
}

// allowed says why a relation is not one of the connection's, as a code; "" for one that is.
func (s *Source) allowed(rel Relation) string {
	if rel.Query != "" {
		if s.Files() {
			return "" // there or not is the shelf's to say, and changes while the server runs
		}
		if !slices.Contains(s.queries, rel.Query) {
			return CodeQueryUnknown
		}
		return ""
	}
	if !slices.Contains(s.schemas, rel.Schema) {
		return CodeSchemaDenied
	}
	return ""
}

// Fit lists what is wrong between a definition and the source as it is now: the relation not allowed or not there, a column gone, a type that
// cannot fill what the definition declares. The definition is one Check found nothing wrong with. An error is a source that cannot be asked.
func (s *Source) Fit(ctx context.Context, d Definition) ([]Problem, error) {
	if code := s.allowed(d.Relation); code != "" {
		return []Problem{{Path: "relation", Code: code}}, nil
	}
	found, err := s.backend.Describe(ctx, d.Relation, d.Sources())
	var gone MissingColumns
	switch {
	case errors.As(err, &gone):
		return missing(d, gone), nil
	case errors.Is(err, ErrRelation):
		return []Problem{{Path: "relation", Code: CodeRelationMissing}}, nil
	case err != nil:
		return nil, err
	}
	out := FitTypes(d, found)
	if b, ok := s.backend.(Requester); ok && len(out) == 0 {
		out = b.Suits(d)
	}
	return out, nil
}

// MissingColumns is what a backend's Describe answers when the relation is there and columns of it are not.
type MissingColumns []string

func (m MissingColumns) Error() string { return "columns of the relation are missing" }
func (m MissingColumns) Is(target error) bool {
	return target == ErrRelation
}

func missing(d Definition, gone []string) []Problem {
	var out []Problem
	if d.Scope != "" && slices.Contains(gone, d.Scope) {
		out = append(out, Problem{Path: "scope", Code: CodeColumnMissing})
	}
	if d.AsOf != nil && slices.Contains(gone, d.AsOf.Column) {
		out = append(out, Problem{Path: "as_of.column", Code: CodeColumnMissing})
	}
	for i, c := range d.Columns {
		if c.Source != "" && slices.Contains(gone, c.Source) {
			out = append(out, Problem{Path: fmt.Sprintf("columns[%d].source", i), Column: c.ID, Code: CodeColumnMissing})
		}
	}
	return out
}

// FitTypes holds the types of the source's columns to the definition. Every backend calls it before it reads, on what the database says in
// the very transaction of the read.
func FitTypes(d Definition, found []SourceColumn) []Problem {
	families := map[string]Family{}
	for _, c := range found {
		families[c.Name] = c.Family
	}
	var gone []string
	for _, name := range d.Sources() {
		if _, ok := families[name]; !ok {
			gone = append(gone, name)
		}
	}
	if len(gone) > 0 {
		return missing(d, gone)
	}
	var out []Problem
	if f := families[d.Scope]; d.Scope != "" && f != FamilyString && f != FamilyInteger {
		out = append(out, Problem{Path: "scope", Code: CodeTypeMismatch})
	}
	clock := func(path, column string, f Family, said string) {
		if f == FamilyTime && said == "" {
			out = append(out, Problem{Path: path, Column: column, Code: CodeClockNeeded})
		}
		if f != FamilyTime && said != "" {
			out = append(out, Problem{Path: path, Column: column, Code: CodeClockUnneeded})
		}
	}
	if a := d.AsOf; a != nil {
		f := families[a.Column]
		if f != FamilyDate && f != FamilyTime && f != FamilyInstant {
			out = append(out, Problem{Path: "as_of.column", Code: CodeTypeMismatch})
		} else {
			clock("as_of.clock", "", f, a.Clock)
		}
	}
	for i, c := range d.Columns {
		if c.Fold == FoldCount {
			continue
		}
		f := families[c.Source]
		if !f.takes(c.Type) {
			out = append(out, Problem{Path: fmt.Sprintf("columns[%d].type", i), Column: c.ID, Code: CodeTypeMismatch})
			continue
		}
		clock(fmt.Sprintf("columns[%d].clock", i), c.ID, f, c.Clock)
	}
	return out
}

// authority is the owner's rights now, and the platform they are asked of.
func (s *Source) authority(ctx context.Context, sc r.SourceContext) (*Platform, Rights, error) {
	if e := ctx.Err(); e != nil {
		return nil, Rights{}, e
	}
	p := s.platform.Load()
	if p == nil {
		return nil, Rights{}, fmt.Errorf("the direct source has no platform yet: %w", r.ErrUnavailable)
	}
	if !sc.Owner.Identity.Valid() || sc.Owner.Integration == "" || sc.SourceTenant != p.SourceTenant {
		return nil, Rights{}, r.ErrDenied
	}
	rights, ok := p.Rights(sc.Owner)
	if !ok || !rights.All && len(rights.Companies) == 0 {
		return nil, Rights{}, fmt.Errorf("the bindings give the person no company of the product: %w", r.ErrDenied)
	}
	return p, rights, nil
}

func (s *Source) published(ctx context.Context, p *Platform, sc r.SourceContext) ([]Published, error) {
	from := s.file
	if from == nil {
		from = p.Datasets
	}
	return from.Published(ctx, sc.Owner.Tenant, sc.Owner.Integration)
}

func (s *Source) dataset(ctx context.Context, p *Platform, sc r.SourceContext, ref r.Ref) (Definition, bool, error) {
	list, e := s.published(ctx, p, sc)
	if e != nil {
		return Definition{}, false, e
	}
	i := slices.IndexFunc(list, func(v Published) bool { return v.Ref() == ref })
	if i < 0 {
		return Definition{}, false, nil
	}
	return list[i].Definition, true, nil
}

// DescribeCatalog lists the published datasets: everyone bound to the product sees every one of them, except that a dataset without a scope
// column is shown only to who may read it.
func (s *Source) DescribeCatalog(ctx context.Context, sc r.SourceContext) ([]r.Dataset, error) {
	p, rights, e := s.authority(ctx, sc)
	if e != nil {
		return nil, e
	}
	list, e := s.published(ctx, p, sc)
	if e != nil {
		return nil, e
	}
	out := make([]r.Dataset, 0, len(list))
	for _, v := range list {
		if v.Definition.Scope == "" && !rights.All {
			continue
		}
		out = append(out, v.Definition.Dataset(v.Version))
	}
	return out, nil
}

// PrepareRead runs the one statement of the read, holds what comes back to the definition and to the query, and keeps it.
func (s *Source) PrepareRead(ctx context.Context, sc r.SourceContext, q r.QuerySpec, hash string) (r.PreparedRead, error) {
	p, rights, e := s.authority(ctx, sc)
	if e != nil {
		return r.PreparedRead{}, e
	}
	d, ok, e := s.dataset(ctx, p, sc, q.Dataset)
	if e != nil {
		return r.PreparedRead{}, e
	}
	if !ok {
		return r.PreparedRead{}, fmt.Errorf("the dataset version is not published: %w", r.ErrUnsupported)
	}
	dataset := d.Dataset(q.Dataset.Version)
	if hash != r.QueryHash(q) {
		return r.PreparedRead{}, r.ErrInvalid
	}
	if e = r.ValidateQuery(q, dataset); e != nil {
		return r.PreparedRead{}, e
	}
	if !rights.covers(d, q.Companies) {
		return r.PreparedRead{}, r.ErrDenied
	}
	failed := func(code, column string, e error) (r.PreparedRead, error) {
		p.Report(Failure{Tenant: sc.Owner.Tenant, Integration: sc.Owner.Integration, Dataset: q.Dataset, Code: code, Column: column})
		return r.PreparedRead{}, e
	}
	if code := s.allowed(d.Relation); code != "" {
		return failed(code, "", r.ErrIntegrity)
	}
	plan, e := s.plan(p, d, q)
	if e != nil {
		return r.PreparedRead{}, e
	}
	if d.MaxRows > 0 {
		// The rows are kept before the platform admits a job for them, so the quota is asked here too, before anything is read.
		held, e := p.Reads.HeldRows(ctx, sc.Owner.Identity)
		if e != nil {
			return r.PreparedRead{}, e
		}
		if held >= p.StoredRows {
			return r.PreparedRead{}, &r.QuotaError{Quota: r.QuotaStoredRows}
		}
		done, e := s.place(ctx)
		if e != nil {
			return failed(CodeBusy, "", e)
		}
		defer done()
	}
	got, e := s.backend.Read(ctx, plan)
	var gone MissingColumns
	if errors.As(e, &gone) {
		e = &ColumnError{Problem: missing(d, gone)[0], Err: ErrRelation}
	}
	if e != nil {
		return failed(code(e), columnOf(e), Public(ctx, e))
	}
	if len(got.Rows) >= plan.Limit {
		return failed(CodeTooManyRows, "", r.ErrBudget)
	}
	if got.Misfit != "" {
		return failed(CodeValueMisfit, got.Misfit, r.ErrIntegrity)
	}
	rows, problem := cells(d, plan, got)
	if problem != nil {
		return failed(problem.Code, problem.Column, r.ErrIntegrity)
	}
	order(rows, dataset, q.Sort)
	now := p.Now().UTC().Truncate(time.Microsecond)
	mark := got.Mark
	if mark == "" {
		mark = watermark(got.At)
	}
	read := Read{Ref: r.NewID(), Dataset: q.Dataset, QueryHash: hash, Watermark: mark, Rows: rows, Totals: map[string]r.Cell{}, ExpiresAt: now.Add(ReadLifetime)}
	for i, c := range d.Columns {
		if c.Role == RoleMetric {
			read.Totals[c.ID] = total(c, rows, i)
		}
	}
	small := len(rows) <= r.MaxRows
	if small {
		b, e := json.Marshal(read)
		if small = e == nil && len(b) <= r.MaxResultBytes; !small && d.MaxRows == 0 {
			return failed(CodeTooManyRows, "", r.ErrBudget)
		}
	}
	var parts [][]byte
	if !small {
		if read.Parts, parts, e = r.SplitRows(rows); e != nil {
			return failed(CodeTooManyRows, "", r.ErrBudget)
		}
		read.Rows = [][]r.Cell{}
	}
	if e = p.Reads.KeepRead(ctx, sc.Owner, read, parts...); e != nil {
		return r.PreparedRead{}, e
	}
	s.recent.put(sc.Owner, read)
	out := r.PreparedRead{Context: sc, Ref: read.Ref, QueryHash: hash, Dataset: q.Dataset, Companies: slices.Clone(q.Companies), Timezone: q.Timezone, CurrencyPolicy: q.CurrencyPolicy,
		Watermark: read.Watermark, ExpiresAt: read.ExpiresAt, ScopeExpiresAt: now.Add(ScopeLifetime)}
	out.ScopeHandle = handle(out, d)
	return out, nil
}

// Large reads of one connection hold their rows in memory while they are ordered and added up: so many at once in this process, and the next
// waits this long for its place.
const (
	largeReads = 2
	placeWait  = 5 * time.Second
)

func (s *Source) place(ctx context.Context) (func(), error) {
	ctx, cancel := context.WithTimeout(ctx, placeWait)
	defer cancel()
	select {
	case s.large <- struct{}{}:
		return func() { <-s.large }, nil
	case <-ctx.Done():
		return nil, r.ErrUnavailable
	}
}

// handle is what a read is known by after its rows are gone: the digest of the read as it was made and of the definition it was made by. A
// read that says anything else than it did (other companies, another time) is not a read this source made. What the platform keeps for a year
// is authorized by it, so its form, like a definition's (Definition.Digest), is not changed: a field added to either is left out when empty.
func handle(p r.PreparedRead, d Definition) string {
	return r.Digest([]any{p.Context, p.Ref, p.QueryHash, p.Dataset, p.Companies, p.Timezone, p.CurrencyPolicy, p.Watermark, p.ExpiresAt.UTC(), p.ScopeExpiresAt.UTC(), d.Digest()})
}

// plan is the query as the backend is asked. A dataset without a business date is the state at the moment of the read, so the only date it
// can be asked for is today's, on its own calendar: any other date would put today's rows under it.
func (s *Source) plan(p *Platform, d Definition, q r.QuerySpec) (Plan, error) {
	all, e := everything(q.Companies)
	if e != nil {
		return Plan{}, e
	}
	if d.Scope == "" && !all {
		return Plan{}, fmt.Errorf("a dataset without a scope column is read whole or not at all: %w", r.ErrUnsupported)
	}
	from, to, e := d.day(q.AsOf)
	if e != nil {
		return Plan{}, e
	}
	if now := p.Now(); d.AsOf == nil && (now.Before(from) || !now.Before(to)) {
		return Plan{}, fmt.Errorf("a dataset without a business date answers for today only: %w", r.ErrUnsupported)
	}
	plan := Plan{Definition: d, AsOf: q.AsOf, From: from, To: to, Filters: q.Filters, Limit: r.MaxRows + 1, Bytes: r.MaxResultBytes}
	if d.MaxRows > 0 {
		plan.Limit, plan.Bytes = d.MaxRows+1, MaxLargeBytes
	}
	if !all {
		plan.Scopes = q.Companies
	}
	return plan, nil
}

// PreviewRows is how many rows a preview shows at most.
const PreviewRows = 50

// Preview is a look at what a definition would give.
type Preview struct {
	Columns []r.Column `json:"columns"`
	Rows    [][]r.Cell `json:"rows"`
	More    bool       `json:"more"` // the source has more rows than are shown
	At      time.Time  `json:"at"`
	Problem *Problem   `json:"problem,omitempty"` // what stopped the reading: no row is shown then
}

// Preview reads the first rows a definition gives, for a person who works on it: with the rights the person has as a reader, and of
// nothing kept. The rows are the first the database answers and no more is said of them: they are not in the dataset's order and have no
// total. A value that does not fit is a problem of the definition, which is what a preview is for; the definition is one Check found nothing
// wrong with.
func (s *Source) Preview(ctx context.Context, sc r.SourceContext, d Definition, companies []string, asOf string) (Preview, error) {
	p, rights, e := s.authority(ctx, sc)
	if e != nil {
		return Preview{}, e
	}
	if len(d.Check()) > 0 {
		return Preview{}, r.ErrInvalid
	}
	dataset := d.Dataset("1")
	q := r.Normalize(r.QuerySpec{SchemaVersion: "1.0", Integration: sc.Owner.Integration, Dataset: dataset.Ref, Companies: companies, Metrics: dataset.Metrics, Dimensions: dataset.Dimensions, AsOf: asOf, Timezone: d.Timezone, Page: r.PageSpec{Limit: PreviewRows}})
	unasked := dataset
	unasked.Filters = slices.Clone(dataset.Filters)
	for i := range unasked.Filters {
		unasked.Filters[i].Required = false // a preview asks for no filter
	}
	if e = r.ValidateQuery(q, unasked); e != nil {
		return Preview{}, e
	}
	if !rights.covers(d, q.Companies) {
		return Preview{}, r.ErrDenied
	}
	if code := s.allowed(d.Relation); code != "" {
		return Preview{Columns: dataset.Columns, Rows: [][]r.Cell{}, At: p.Now().UTC(), Problem: &Problem{Path: "relation", Code: code}}, nil
	}
	plan, e := s.plan(p, d, q)
	if e != nil {
		return Preview{}, e
	}
	plan.Limit, plan.Bytes = PreviewRows+1, r.MaxResultBytes
	got, e := s.backend.Read(ctx, plan)
	out := Preview{Columns: dataset.Columns, Rows: [][]r.Cell{}, At: got.At}
	if out.At.IsZero() {
		out.At = p.Now()
	}
	out.At = out.At.UTC().Truncate(time.Second)
	stopped := func(v Problem) (Preview, error) {
		v = d.located(v)
		out.Problem = &v
		return out, nil
	}
	var gone MissingColumns
	var misfit *ColumnError
	switch {
	case errors.As(e, &gone):
		return stopped(missing(d, gone)[0])
	case errors.As(e, &misfit):
		return stopped(misfit.Problem)
	case errors.Is(e, ErrRelation), errors.Is(e, ErrStatement), errors.Is(e, ErrTooSlow), errors.Is(e, ErrTooLarge):
		return stopped(Problem{Code: code(e)})
	case e != nil:
		return Preview{}, Public(ctx, e)
	}
	if got.Misfit != "" {
		return stopped(Problem{Column: got.Misfit, Code: CodeValueMisfit})
	}
	rows, problem := cells(d, plan, got)
	if problem != nil {
		return stopped(*problem)
	}
	if out.More = len(rows) > PreviewRows; out.More {
		rows = rows[:PreviewRows]
	}
	out.Rows = rows
	return out, nil
}

// located gives a problem that was found in the rows its place in the definition.
func (d Definition) located(v Problem) Problem {
	if v.Path == "" && v.Column != "" {
		v.Path = fmt.Sprintf("columns[%d]", slices.IndexFunc(d.Columns, func(c Column) bool { return c.ID == v.Column }))
	}
	if v.Path == "" {
		v.Path = "relation"
	}
	return v
}

// cells makes the raw rows the dataset's, and holds each row to the query: the scope it has must be one that was asked for, and it must
// satisfy every filter as the platform reads it. The statement says the same; this is what is left if a statement, a driver or a collation
// does not mean what the platform does.
func cells(d Definition, p Plan, got Rows) ([][]r.Cell, *Problem) {
	rows := make([][]r.Cell, 0, len(got.Rows))
	for n, raw := range got.Rows {
		if len(raw) != len(d.Columns) {
			return nil, &Problem{Code: CodeRowOutside}
		}
		if !d.Grouped && p.Scopes != nil {
			if len(got.Scopes) != len(got.Rows) || got.Scopes[n] == nil || !slices.Contains(p.Scopes, *got.Scopes[n]) {
				return nil, &Problem{Code: CodeRowOutside}
			}
		}
		row := make([]r.Cell, len(raw))
		for i, c := range d.Columns {
			cell, code := fit(c, raw[i])
			if code != "" {
				return nil, &Problem{Column: c.ID, Code: code}
			}
			row[i] = cell
		}
		for _, f := range p.Filters {
			i := slices.IndexFunc(d.Columns, func(c Column) bool { return c.ID == f.Field })
			if i < 0 {
				return nil, &Problem{Column: f.Field, Code: CodeRowOutside}
			}
			if ok, e := r.MatchesFilter(d.Columns[i].published(), f, row[i]); e != nil || !ok {
				return nil, &Problem{Column: f.Field, Code: CodeRowOutside}
			}
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// order puts the rows in the order the query asks for, and rows that tie in the order of their cells from the first column, so that the same
// data is the same document every time.
func order(rows [][]r.Cell, d r.Dataset, keys []r.Sort) {
	type key struct {
		at   int
		desc bool
	}
	var by []key
	for _, k := range keys {
		by = append(by, key{slices.IndexFunc(d.Columns, func(c r.Column) bool { return c.ID == k.Field }), k.Direction == "desc"})
	}
	for i := range d.Columns {
		by = append(by, key{at: i})
	}
	slices.SortStableFunc(rows, func(a, b []r.Cell) int {
		for _, k := range by {
			n := r.CompareCells(d.Columns[k.at], a[k.at], b[k.at])
			if k.desc {
				n = -n
			}
			if n != 0 {
				return n
			}
		}
		return 0
	})
}

// ColumnError is a backend's error about one column of the definition.
type ColumnError struct {
	Problem Problem
	Err     error
}

func (e *ColumnError) Error() string { return e.Problem.Error() }
func (e *ColumnError) Unwrap() error { return e.Err }

func columnOf(e error) string {
	var c *ColumnError
	if errors.As(e, &c) {
		return c.Problem.Column
	}
	return ""
}

// CodeOf is code for the commands an operator runs, with the column when the error is of one.
func CodeOf(e error) (string, string) { return code(e), columnOf(e) }

// code is what the operator is told of a backend's error.
func code(e error) string {
	var c *ColumnError
	switch {
	case errors.As(e, &c):
		return c.Problem.Code
	case errors.Is(e, ErrWritable):
		return CodeWritable
	case errors.Is(e, ErrRefused):
		return CodeRefused
	case errors.Is(e, ErrRelation):
		return CodeRelationMissing
	case errors.Is(e, ErrTooSlow):
		return CodeTooSlow
	case errors.Is(e, ErrTooLarge):
		return CodeTooManyRows
	case errors.Is(e, ErrStatement):
		return CodeStatement
	}
	return CodeUnavailable
}

// Public is what the platform is told: a definition that no longer fits, or data the statement cannot get through, is a source that does not
// agree with its catalogue; more than a result may hold is the platform's budget; everything else is a source that cannot be asked now.
func Public(ctx context.Context, e error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	switch {
	case errors.Is(e, ErrRelation), errors.Is(e, ErrStatement):
		return r.ErrIntegrity
	case errors.Is(e, ErrTooLarge):
		return r.ErrBudget
	}
	return r.ErrUnavailable
}

// ReadPage serves the kept rows from the row the cursor names.
func (s *Source) ReadPage(ctx context.Context, sc r.SourceContext, v r.PreparedRead, cursor string, limit int) (r.SourcePage, error) {
	if e := s.AuthorizeCurrent(ctx, sc, v); e != nil {
		return r.SourcePage{}, e
	}
	p := s.platform.Load()
	read, ok := s.recent.get(sc.Owner, v.Ref, p.Now())
	if !ok {
		var e error
		if read, e = p.Reads.KeptRead(ctx, sc.Owner, v.Ref); e != nil {
			return r.SourcePage{}, e
		}
		s.recent.put(sc.Owner, read)
	}
	if read.Ref != v.Ref || read.Dataset != v.Dataset || read.QueryHash != v.QueryHash || read.Watermark != v.Watermark {
		return r.SourcePage{}, r.ErrIntegrity
	}
	all := len(read.Rows)
	for _, part := range read.Parts {
		all += part.Rows
	}
	at := 0
	if cursor != "" {
		n, e := strconv.Atoi(cursor)
		if e != nil || n < 1 || n >= all || strconv.Itoa(n) != cursor {
			return r.SourcePage{}, r.ErrInvalid
		}
		at = n
	}
	if limit < 1 {
		return r.SourcePage{}, r.ErrInvalid
	}
	rows, first := read.Rows, 0
	if len(read.Parts) > 0 {
		// The part the page begins in; the page ends with it, if not before.
		var e error
		if rows, first, e = partAt(ctx, p.Reads, sc.Owner, read, at); e != nil {
			return r.SourcePage{}, e
		}
	}
	end := min(at+limit, first+len(rows))
	page := r.SourcePage{Ref: read.Ref, QueryHash: read.QueryHash, Watermark: read.Watermark, Rows: rows[at-first : end-first], Totals: read.Totals}
	if end < all {
		page.NextCursor = strconv.Itoa(end)
	}
	return page, nil
}

// partAt is the part of a read that has the row, and the number of its first.
func partAt(ctx context.Context, store ReadStore, owner r.Owner, read Read, row int) ([][]r.Cell, int, error) {
	first := 0
	for n, ref := range read.Parts {
		if row >= first+ref.Rows {
			first += ref.Rows
			continue
		}
		b, e := store.KeptPart(ctx, owner, read.Ref, n)
		if e != nil {
			return nil, 0, e
		}
		rows, e := r.JoinRows(b, ref)
		return rows, first, e
	}
	return nil, 0, r.ErrIntegrity
}

// AuthorizeCurrent asks the bindings in force: the person still has the product, still has every company of the read, and the dataset version is
// still published and still says what it said when the read was made.
func (s *Source) AuthorizeCurrent(ctx context.Context, sc r.SourceContext, v r.PreparedRead) error {
	p, rights, e := s.authority(ctx, sc)
	if e != nil {
		return e
	}
	if v.Context != sc {
		return r.ErrDenied
	}
	d, ok, e := s.dataset(ctx, p, sc, v.Dataset)
	if e != nil {
		return e
	}
	if !ok || handle(v, d) != v.ScopeHandle || !rights.covers(d, v.Companies) {
		return r.ErrDenied
	}
	return nil
}
