package memory

import (
	"cmp"
	"context"
	"slices"
	"time"

	"idp.local/reporting/fills"
	r "idp.local/reporting/reporting"
)

// What people fill in (ADR 0041), under the store's mutex and by its clock, by the rules PostgreSQL keeps (029).

// storedFill is a record in the two parts a durable store keeps.
type storedFill struct {
	owner            r.Identity
	id               string
	revision         int
	created, updated time.Time
	order            uint64 // of its last change among those of the store
	head, content    []byte
}

var _ fills.Store = (*Store)(nil)

func (v *storedFill) read() (fills.Fill, error) {
	out, e := fills.Decode(v.head, v.content)
	out.ID, out.Revision, out.CreatedAt, out.UpdatedAt = v.id, v.revision, v.created, v.updated
	return out, e
}

// fill finds a person's record; the caller holds the mutex.
func (s *Store) fill(ctx context.Context, i r.Identity, id string) (*storedFill, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if e := fills.CheckOwner(i); e != nil {
		return nil, e
	}
	v, ok := s.fills[id]
	if !ok || v.owner != i {
		return nil, r.ErrNotFound
	}
	return v, nil
}

func (s *Store) CreateFill(ctx context.Context, i r.Identity, v fills.Fill) (fills.Fill, error) {
	if e := fills.CheckOwner(i); e != nil {
		return fills.Fill{}, e
	}
	head, content, e := fills.Encode(v)
	if e != nil {
		return fills.Fill{}, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e = ctx.Err(); e != nil {
		return fills.Fill{}, e
	}
	if v.ID != "" {
		if s.fillsGone[v.ID] {
			return fills.Fill{}, r.ErrConflict
		}
		if n, ok := s.fills[v.ID]; ok {
			have, e := n.read()
			if e == nil && (n.owner != i || !fills.Same(have, v)) {
				e = r.ErrConflict
			}
			if e != nil {
				return fills.Fill{}, e
			}
			return have, nil
		}
	}
	held := 0
	for _, o := range s.fills {
		if o.owner == i {
			held++
		}
	}
	if held >= fills.MaxFills {
		return fills.Fill{}, r.ErrBudget
	}
	if s.fills == nil {
		s.fills = map[string]*storedFill{}
	}
	now := s.now().UTC()
	s.fillOrder++
	n := &storedFill{owner: i, id: cmp.Or(v.ID, r.NewID()), revision: 1, created: now, updated: now, order: s.fillOrder, head: head, content: content}
	s.fills[n.id] = n
	return n.read()
}

func (s *Store) ReplaceFill(ctx context.Context, i r.Identity, id string, expected int, v fills.Fill) (fills.Fill, error) {
	head, content, e := fills.Encode(v)
	if e != nil {
		return fills.Fill{}, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n, e := s.fill(ctx, i, id)
	if e != nil {
		return fills.Fill{}, e
	}
	if n.revision != expected {
		return fills.Fill{}, r.ErrConflict
	}
	s.fillOrder++
	n.revision, n.updated, n.order, n.head, n.content = n.revision+1, s.now().UTC(), s.fillOrder, head, content
	return n.read()
}

func (s *Store) Fill(ctx context.Context, i r.Identity, id string) (fills.Fill, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, e := s.fill(ctx, i, id)
	if e != nil {
		return fills.Fill{}, e
	}
	return n.read()
}

func (s *Store) Fills(ctx context.Context, i r.Identity) ([]fills.Fill, error) {
	if e := fills.CheckOwner(i); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	mine := []*storedFill{}
	for _, o := range s.fills {
		if o.owner == i {
			mine = append(mine, o)
		}
	}
	slices.SortFunc(mine, func(a, b *storedFill) int { return cmp.Compare(b.order, a.order) })
	out := []fills.Fill{}
	for _, o := range mine {
		v, e := o.read()
		if e != nil {
			return nil, e
		}
		v.Content = nil
		out = append(out, v)
	}
	return out, nil
}

func (s *Store) DeleteFill(ctx context.Context, i r.Identity, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, e := s.fill(ctx, i, id); e != nil {
		return e
	}
	delete(s.fills, id)
	if s.fillsGone == nil {
		s.fillsGone = map[string]bool{}
	}
	s.fillsGone[id] = true
	return nil
}
