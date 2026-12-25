package memory

import (
	"context"
	"slices"
	"time"

	r "idp.local/reporting/reporting"
)

// The parts of large results and of their files (S29-A, S29-B), under the store's mutex and by its clock, by the rules PostgreSQL keeps (021).

type partKey struct {
	asset  string
	number int
}

type storedPart struct {
	owner   r.Owner
	ref     r.PartRef
	content []byte
	read    bool // of a read the platform made itself (S29-C), and not of a result
	expires time.Time
}

// held gives the job of a claim that may still go on with it. Called under the mutex.
func (s *Store) held(c r.Claim) (r.Job, error) {
	j, ok := s.jobs[c.Job.ID]
	if !ok || !r.ClaimValid(j, c, s.now()) {
		return r.Job{}, r.ErrLease
	}
	if !s.now().Before(j.PublishDeadline()) {
		return r.Job{}, r.ErrDenied
	}
	return j, nil
}

// Renew implements r.Repository.
func (s *Store) Renew(ctx context.Context, c r.Claim, lease time.Duration) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if !r.ValidLease(lease) {
		return r.ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	j, e := s.held(c)
	if e != nil {
		return e
	}
	j.LeaseUntil = s.now().Add(lease)
	s.jobs[j.ID] = j
	return nil
}

// PutPart implements r.Repository.
func (s *Store) PutPart(ctx context.Context, c r.Claim, p r.Part, lease time.Duration) (r.PartRef, error) {
	if e := ctx.Err(); e != nil {
		return r.PartRef{}, e
	}
	if !r.ValidLease(lease) {
		return r.PartRef{}, r.ErrInvalid
	}
	ref, b, e := r.EncodePart(c.Job, p)
	if e != nil {
		return r.PartRef{}, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	j, e := s.held(c)
	if e != nil {
		return r.PartRef{}, e
	}
	key := partKey{p.Asset, p.Number}
	if _, taken := s.parts[key]; taken {
		return r.PartRef{}, r.ErrConflict
	}
	if s.parts == nil {
		s.parts = map[partKey]*storedPart{}
	}
	// Until its asset is published a part lives as long as the job could go on, and no longer: the file of an export may be kept for years.
	expires := s.now().Add(r.MaxReadLifetime)
	if end := j.PublishDeadline(); end.Before(expires) {
		expires = end
	}
	s.parts[key] = &storedPart{owner: j.Owner, ref: ref, content: b, expires: expires}
	j.LeaseUntil = s.now().Add(lease)
	s.jobs[j.ID] = j
	return ref, nil
}

// Part implements r.Repository.
func (s *Store) Part(ctx context.Context, i r.Identity, asset string, number int) ([]byte, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.parts[partKey{asset, number}]
	if !ok || p.read || p.owner.Identity != i || !s.now().Before(p.expires) {
		return nil, r.ErrNotFound
	}
	return slices.Clone(p.content), nil
}

// keepParts holds the stored parts of a snapshot or an artifact that is being published to what it says of them, and gives them its time.
// Called under the mutex.
func (s *Store) keepParts(id string, o r.Owner, parts []r.PartRef, expires time.Time) error {
	n := 0
	for key, p := range s.parts {
		if key.asset != id {
			continue
		}
		if n++; key.number >= len(parts) || parts[key.number] != p.ref || p.owner != o {
			return r.ErrIntegrity
		}
	}
	if n != len(parts) {
		return r.ErrIntegrity
	}
	for n := range parts {
		s.parts[partKey{id, n}].expires = expires
	}
	return nil
}

// storedRows is how many rows of large results an identity holds. Called under the mutex.
func (s *Store) storedRows(i r.Identity) int {
	n := 0
	for _, p := range s.parts {
		if p.owner.Identity == i && s.now().Before(p.expires) {
			n += p.ref.Rows
		}
	}
	return n
}

// deleteExpiredParts is the sweep's step: the expired parts go, without a grace; with dry, they are counted.
func (s *Store) deleteExpiredParts(dry bool) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for key, p := range s.parts {
		if s.now().Before(p.expires) {
			continue
		}
		n++
		if !dry {
			delete(s.parts, key)
		}
	}
	return n
}

// StoredParts is how many parts the store has, whosever and of whatever time: for tests.
func (s *Store) StoredParts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.parts)
}
