package memory

import (
	"context"
	"slices"
	"time"

	"idp.local/reporting/adapters/direct"
	r "idp.local/reporting/reporting"
)

// The reads of the direct sources (S31-A), under the store's mutex and by its clock, by the rules PostgreSQL keeps (018).

type storedRead struct {
	owner   r.Owner
	read    *direct.Read // nil once it was emptied
	expires time.Time
	order   uint64
}

var _ direct.ReadStore = (*Store)(nil)

// KeepRead implements direct.ReadStore.
func (s *Store) KeepRead(ctx context.Context, owner r.Owner, v direct.Read, parts ...[]byte) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if e := direct.CheckRead(owner, v, parts...); e != nil {
		return e
	}
	c, e := clone(v)
	if e != nil {
		return e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.directReads == nil {
		s.directReads = map[string]*storedRead{}
	}
	if _, taken := s.directReads[v.Ref]; taken {
		return r.ErrConflict
	}
	latest := s.now().Add(r.MaxReadLifetime)
	if c.ExpiresAt.After(latest) {
		c.ExpiresAt = latest
	}
	s.directOrder++
	s.directReads[v.Ref] = &storedRead{owner: owner, read: &c, expires: c.ExpiresAt, order: s.directOrder}
	for n, part := range parts {
		if s.parts == nil {
			s.parts = map[partKey]*storedPart{}
		}
		s.parts[partKey{v.Ref, n}] = &storedPart{owner: owner, ref: v.Parts[n], content: slices.Clone(part), expires: c.ExpiresAt, read: true}
	}
	var held []*storedRead
	for _, o := range s.directReads {
		if o.owner.Identity == owner.Identity && o.read != nil {
			held = append(held, o)
		}
	}
	slices.SortFunc(held, func(a, b *storedRead) int { return int(b.order) - int(a.order) })
	for _, o := range held[min(len(held), direct.MaxKeptReads):] {
		o.read = nil
	}
	return nil
}

// KeptRead implements direct.ReadStore.
func (s *Store) KeptRead(ctx context.Context, owner r.Owner, ref string) (direct.Read, error) {
	if e := ctx.Err(); e != nil {
		return direct.Read{}, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.directReads[ref]
	if !ok || o.owner != owner || o.read == nil || !s.now().Before(o.expires) {
		return direct.Read{}, r.ErrDenied
	}
	return clone(*o.read)
}

// KeptPart implements direct.ReadStore.
func (s *Store) KeptPart(ctx context.Context, owner r.Owner, ref string, number int) ([]byte, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.parts[partKey{ref, number}]
	if !ok || !p.read || p.owner != owner || p.content == nil || !s.now().Before(p.expires) {
		return nil, r.ErrDenied
	}
	return slices.Clone(p.content), nil
}

// HeldRows implements direct.ReadStore.
func (s *Store) HeldRows(ctx context.Context, i r.Identity) (int, error) {
	if e := ctx.Err(); e != nil {
		return 0, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.storedRows(i), nil
}

// ClearReads implements direct.ReadStore.
func (s *Store) ClearReads(ctx context.Context) (int, error) {
	if e := ctx.Err(); e != nil {
		return 0, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.parts {
		if p.read && !s.now().Before(p.expires) {
			p.content = nil
		}
	}
	n := 0
	for _, o := range s.directReads {
		if o.read != nil && !s.now().Before(o.expires) {
			o.read, n = nil, n+1
		}
	}
	return n, nil
}

// deleteExpiredReads is the sweep's step: the expired reads go, without a grace; with dry, they are counted.
func (s *Store) deleteExpiredReads(dry bool) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for id, o := range s.directReads {
		if s.now().Before(o.expires) {
			continue
		}
		n++
		if !dry {
			delete(s.directReads, id)
		}
	}
	return n
}
