// Package contractsim provides explicit synthetic product-side contracts.
// No real Brant/Parcel API or database is queried by this package.
package contractsim

import (
	"context"
	"encoding/json"
	r "idp.local/reporting/reporting"
	"math/big"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Record is one row of a fixture: the company and the row key a grant names, and the row's cells in the dataset's columns. A cell without a
// value (S26-B) belongs in a column the dataset declares nullable; the platform refuses the page otherwise.
type Record struct {
	Company string
	Key     string
	Values  []r.Cell
}
type Grant struct {
	Companies      []string
	Rows           []string
	Timezone       string
	CurrencyPolicy *r.Ref
	// IssueDocuments lets the principal issue formal documents (S03-H). A grant stored without
	// it, or no grant at all, does not.
	IssueDocuments bool
}
type frozen struct {
	prepared r.PreparedRead
	query    r.QuerySpec
	grant    Grant
	records  []Record
}
type Simulator struct {
	mu          sync.Mutex
	dataset     r.Dataset
	records     []Record
	grants      map[r.Owner]Grant
	frozen      map[string]frozen
	unavailable bool
	reads       int
	revision    int
	// The lifetimes of a read (ADR 0026): readLife is how long its pages are served (zero: DefaultReadLifetime), scopeLife how long, from
	// its preparation, the simulator goes on answering AuthorizeCurrent for it (zero, or not longer than the read: it declares no scope).
	readLife, scopeLife time.Duration
	// The product-authority capability (authority.go): the number prefix, the last number given
	// out and the record of every job per source, the approval switch and the clock.
	prefix       string
	numbers      map[source]int64
	issues       map[issueKey]IssueRecord
	issueRefused bool
	clock        func() time.Time
}

func copyValue[T any](v T) T {
	b, e := json.Marshal(v)
	if e != nil {
		panic(e)
	}
	var out T
	if e = json.Unmarshal(b, &out); e != nil {
		panic(e)
	}
	return out
}
func New(d r.Dataset, records []Record) *Simulator {
	return &Simulator{dataset: copyValue(d), records: copyValue(records), grants: map[r.Owner]Grant{}, frozen: map[string]frozen{}, revision: 1, prefix: DefaultNumberPrefix, numbers: map[source]int64{}, issues: map[issueKey]IssueRecord{}}
}

// Explicit fixture controls are Go-only. They are never exposed as HTTP admin
// endpoints and cannot be used to mutate a production source.
func (s *Simulator) Grant(o r.Owner, g Grant) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.grants[o] = copyValue(g)
}
func (s *Simulator) Revoke(o r.Owner)      { s.mu.Lock(); defer s.mu.Unlock(); delete(s.grants, o) }
func (s *Simulator) SetUnavailable(v bool) { s.mu.Lock(); defer s.mu.Unlock(); s.unavailable = v }
func (s *Simulator) ReplaceRecords(v []Record) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = copyValue(v)
	s.revision++
}
func (s *Simulator) ReadCalls() int { s.mu.Lock(); defer s.mu.Unlock(); return s.reads }

// DefaultReadLifetime is how long the simulators serve the pages of a read they prepared.
const DefaultReadLifetime = 10 * time.Minute

// MaxScopes bounds the scopes the simulator remembers after their reads' pages are gone: beyond it PrepareRead answers ErrBudget, as it
// does for the reads it holds.
const MaxScopes = 100000

// SetReadLifetime sets how long the pages of the reads prepared from now on are served (zero: DefaultReadLifetime). A Go-only fixture
// control, like the others: a test that must outlive a read by the real clock makes it short.
func (s *Simulator) SetReadLifetime(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readLife = d
}

// SetScopeLifetime makes the simulator vouch for the scope of the reads prepared from now on (ADR 0026 decision 2): for d from a read's
// preparation it goes on answering AuthorizeCurrent for it, also after the read's pages are gone, and the read says so
// (ScopeExpiresAt). Zero, or a time not longer than the read's own, declares no scope: the simulator as it was.
func (s *Simulator) SetScopeLifetime(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scopeLife = d
}
func (s *Simulator) catalog(sc r.SourceContext) (Grant, error) {
	if s.unavailable {
		return Grant{}, r.ErrUnavailable
	}
	g, ok := s.grants[sc.Owner]
	if !ok || sc.SourceTenant != "tenant_a" {
		return Grant{}, r.ErrDenied
	}
	return g, nil
}
func (s *Simulator) DescribeCatalog(ctx context.Context, sc r.SourceContext) ([]r.Dataset, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, e := s.catalog(sc); e != nil {
		return nil, e
	}
	return []r.Dataset{copyValue(s.dataset)}, nil
}
func (s *Simulator) PrepareRead(ctx context.Context, sc r.SourceContext, q r.QuerySpec, hash string) (r.PreparedRead, error) {
	if e := ctx.Err(); e != nil {
		return r.PreparedRead{}, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	g, e := s.catalog(sc)
	if e != nil {
		return r.PreparedRead{}, e
	}
	// The query's shape, filters and sort are checked against what this source published (ADR 0023 decision 4): the platform's own
	// validation is not a substitute, and a filter or a sort the dataset version does not declare is unsupported here too.
	if e = r.ValidateQuery(q, s.dataset); e != nil {
		return r.PreparedRead{}, e
	}
	if q.Integration != sc.Owner.Integration || hash != r.QueryHash(q) {
		return r.PreparedRead{}, r.ErrIntegrity
	}
	for _, c := range q.Companies {
		if !slices.Contains(g.Companies, c) {
			return r.PreparedRead{}, r.ErrDenied
		}
	}
	if g.Timezone != q.Timezone || !reflect.DeepEqual(g.CurrencyPolicy, q.CurrencyPolicy) {
		return r.PreparedRead{}, r.ErrDenied
	}
	now := s.now()
	// A read is forgotten when its scope ends (its own expiry, when it declared none). One whose pages are over and whose scope goes on
	// keeps what the scope needs, the grant it was frozen on, and lets go of the data version (ADR 0026 decision 2).
	live := 0
	for id, v := range s.frozen {
		switch {
		case !now.Before(v.prepared.ScopeEnd()):
			delete(s.frozen, id)
		case now.Before(v.prepared.ExpiresAt):
			live++
		case v.records != nil:
			v.records = nil
			s.frozen[id] = v
		}
	}
	if live >= 10000 || len(s.frozen) >= MaxScopes {
		return r.PreparedRead{}, r.ErrBudget
	}
	readLife := s.readLife
	if readLife <= 0 {
		readLife = DefaultReadLifetime
	}
	p := r.PreparedRead{Context: sc, Ref: r.NewID(), ScopeHandle: r.NewID(), QueryHash: hash, Dataset: q.Dataset, Companies: slices.Clone(q.Companies), Timezone: q.Timezone, CurrencyPolicy: copyValue(q.CurrencyPolicy), Watermark: "fixture-v" + strconv.Itoa(s.revision), ExpiresAt: now.Add(readLife)}
	if s.scopeLife > readLife {
		p.ScopeExpiresAt = now.Add(s.scopeLife)
	}
	// Immutable version pointer; admission does not enumerate or query rows.
	s.frozen[p.Ref] = frozen{prepared: copyValue(p), query: copyValue(q), grant: copyValue(g), records: s.records}
	return p, nil
}

// authorize says whether the context's current grant still covers the read, as AuthorizeCurrent answers it: for as long as the read's
// scope lasts. authorizeRead is the same for what needs the read itself, its pages or its frozen rows: only while the read lasts.
func (s *Simulator) authorize(sc r.SourceContext, p r.PreparedRead) (frozen, error) {
	return s.authorizeAt(s.now(), sc, p, false)
}
func (s *Simulator) authorizeRead(sc r.SourceContext, p r.PreparedRead) (frozen, error) {
	return s.authorizeAt(s.now(), sc, p, true)
}

// authorizeAt is authorize (read false) or authorizeRead (read true) at the given time, for a caller that reads the clock once.
func (s *Simulator) authorizeAt(now time.Time, sc r.SourceContext, p r.PreparedRead, read bool) (frozen, error) {
	g, e := s.catalog(sc)
	if e != nil {
		return frozen{}, e
	}
	end := p.ScopeEnd()
	if read {
		end = p.ExpiresAt
	}
	f, ok := s.frozen[p.Ref]
	if !ok || r.Digest(f.prepared) != r.Digest(p) || sc != p.Context || !now.Before(end) {
		return frozen{}, r.ErrDenied
	}
	if g.Timezone != f.grant.Timezone || !reflect.DeepEqual(g.CurrencyPolicy, f.grant.CurrencyPolicy) {
		return frozen{}, r.ErrDenied
	}
	for _, c := range p.Companies {
		if !slices.Contains(g.Companies, c) {
			return frozen{}, r.ErrDenied
		}
	}
	// Covers the original authorized row universe, not an opaque policy hash.
	for _, row := range f.grant.Rows {
		if !slices.Contains(g.Rows, row) {
			return frozen{}, r.ErrDenied
		}
	}
	return f, nil
}
func (s *Simulator) AuthorizeCurrent(ctx context.Context, sc r.SourceContext, p r.PreparedRead) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, e := s.authorize(sc, p)
	return e
}
func (s *Simulator) ReadPage(ctx context.Context, sc r.SourceContext, p r.PreparedRead, cursor string, limit int) (r.SourcePage, error) {
	if e := ctx.Err(); e != nil {
		return r.SourcePage{}, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, e := s.authorizeRead(sc, p)
	if e != nil {
		return r.SourcePage{}, e
	}
	s.reads++
	return ReadFrozenPage(ctx, Fixture{Dataset: s.dataset, Records: f.records}, f.query, f.grant, p, cursor, limit)
}

// overall is the simulator's figure of a metric for a whole read. A metric that declares `none` is not added up (S26-C, ADR 0028 decision 3),
// and neither is one that is no number: its figure is the greatest value (the longest hours, the latest scan), which is no sum and which
// the platform could not have known. Every other is the exact sum. A cell without a value is left out, and never a zero; where none of a
// nullable column's cells has a value, the rows being none among them, the total has none either (decision 1, as SQL's SUM and MAX).
func overall(cells []r.Cell, c r.Column) (r.Cell, error) {
	if c.Aggregation != r.AggregateNone && r.NumericColumnType(c.Type) {
		return sum(cells, c)
	}
	greatest, some := "", false
	for _, cell := range cells {
		v, ok := cell.Value()
		if !ok && !c.Nullable {
			return r.Cell{}, r.ErrIntegrity
		}
		if ok && (!some || r.CompareValues(c, v, greatest) > 0) {
			greatest, some = v, true
		}
	}
	switch {
	case some:
		return r.Text(greatest), nil
	case c.Nullable:
		return r.NoValue(), nil
	}
	return sum(nil, c) // no rows and a column that always has a value: a zero, there being nothing greater
}

// sum is the exact sum of a metric's cells, by the rules of overall.
func sum(cells []r.Cell, c r.Column) (r.Cell, error) {
	values := []string{}
	for _, cell := range cells {
		if v, ok := cell.Value(); ok {
			values = append(values, v)
		} else if !c.Nullable {
			return r.Cell{}, r.ErrIntegrity
		}
	}
	if len(values) == 0 && c.Nullable {
		return r.NoValue(), nil
	}
	total, e := sumTexts(values, c.Scale)
	return r.Text(total), e
}

func sumTexts(values []string, scale int) (string, error) {
	total := new(big.Int)
	for _, v := range values {
		parts := strings.Split(v, ".")
		if scale > 0 && (len(parts) != 2 || len(parts[1]) != scale) {
			return "", r.ErrIntegrity
		}
		if scale == 0 && len(parts) != 1 {
			return "", r.ErrIntegrity
		}
		n, ok := new(big.Int).SetString(strings.ReplaceAll(v, ".", ""), 10)
		if !ok {
			return "", r.ErrIntegrity
		}
		total.Add(total, n)
	}
	negative := total.Sign() < 0
	digits := new(big.Int).Abs(total).String()
	if scale > 0 {
		for len(digits) <= scale {
			digits = "0" + digits
		}
		digits = digits[:len(digits)-scale] + "." + digits[len(digits)-scale:]
	}
	if negative {
		digits = "-" + digits
	}
	return digits, nil
}

// IsSimulator says the adapter is a contract simulator: the production server refuses it unless its configuration allows simulators
// explicitly (S05-A). An adapter of a real product does not have this method, or answers false.
func (s *Simulator) IsSimulator() bool { return true }

// DataClass says what the simulator serves (reporting.ClassedAdapter, S08-A, ADR 0012 decision 6): synthetic data, never real business
// data. Every result read through it carries the word in its evidence, and the exports print it.
func (s *Simulator) DataClass() string { return r.DataClassSimulator }

var _ r.Adapter = (*Simulator)(nil)
var _ r.ClassedAdapter = (*Simulator)(nil)
