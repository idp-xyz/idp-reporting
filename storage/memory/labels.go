package memory

import (
	"context"
	"slices"
	"strings"
	"time"

	"idp.local/reporting/doctemplates"
	"idp.local/reporting/labels"
	r "idp.local/reporting/reporting"
)

// The labels and what PHI is to be told of them (L2), under the store's mutex and by its clock, by the rules PostgreSQL keeps under its
// locks (025).

type labelKey struct {
	team r.Identity
	id   string
}

type storedLabel struct {
	versions []labels.Entry
	history  []labels.Event
	messages []*labelMessage // by version, ascending
	deleted  bool
}

// labelMessage is a version's standing with what is to be sent and who holds it.
type labelMessage struct {
	labels.Standing
	publication labels.Publication
	checkAt     time.Time
	generation  int64
	leaseUntil  time.Time
}

var (
	_ labels.Store  = (*Store)(nil)
	_ labels.Outbox = (*Store)(nil)
)

func copyLabel(v labels.Entry) (labels.Entry, error) {
	t, e := clone(v.Template)
	v.Template = t
	return v, e
}

// label finds a space's label; the caller holds the mutex.
func (s *Store) label(ctx context.Context, team r.Identity, id string) (*storedLabel, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if e := labels.CheckSpace(team); e != nil {
		return nil, e
	}
	v, ok := s.labels[labelKey{team, id}]
	if !ok || v.deleted {
		return nil, r.ErrNotFound
	}
	return v, nil
}

func (v *storedLabel) standings() []labels.Standing {
	out := []labels.Standing{}
	for _, m := range v.messages {
		out = append(out, m.Standing)
	}
	return out
}

func (v *storedLabel) release() labels.Release {
	return labels.Release{Revision: len(v.history), Standings: v.standings(), History: append([]labels.Event{}, v.history...)}
}

// SaveLabel implements labels.Store.
func (s *Store) SaveLabel(ctx context.Context, team r.Identity, saver, id string, expected int, t labels.Template) (labels.Entry, error) {
	if e := labels.CheckSave(team, saver, id, expected, t); e != nil {
		return labels.Entry{}, e
	}
	b, e := labels.Canonical(t)
	if e != nil {
		return labels.Entry{}, e
	}
	kept, e := labels.Decode(b)
	if e != nil {
		return labels.Entry{}, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var v *storedLabel
	if expected == 0 {
		if e := ctx.Err(); e != nil {
			return labels.Entry{}, e
		}
		held := 0
		for k, o := range s.labels {
			if k.team == team && !o.deleted {
				held++
			}
		}
		if held >= labels.MaxLabels {
			return labels.Entry{}, r.ErrBudget
		}
		id, v = r.NewID(), &storedLabel{}
	} else {
		if v, e = s.label(ctx, team, id); e != nil {
			return labels.Entry{}, e
		}
		if len(v.versions) != expected {
			return labels.Entry{}, r.ErrConflict
		}
		if expected >= labels.MaxVersions {
			return labels.Entry{}, r.ErrBudget
		}
		if e = labels.CheckName(t.Name, v.standings()); e != nil {
			return labels.Entry{}, e
		}
	}
	if e = labels.CheckImages(kept, func(ref doctemplates.ImageRef) (bool, error) {
		return slices.ContainsFunc(s.labelImages[team], func(v labelImage) bool { return v.ID == ref.ID && v.SHA256 == ref.SHA256 }), nil
	}); e != nil {
		return labels.Entry{}, e
	}
	entry := labels.Entry{ID: id, Version: expected + 1, Template: kept, SavedBy: saver, SavedAt: s.now().UTC()}
	v.versions = append(v.versions, entry)
	if s.labels == nil {
		s.labels = map[labelKey]*storedLabel{}
	}
	s.labels[labelKey{team, id}] = v
	return copyLabel(entry)
}

// Label implements labels.Store.
func (s *Store) Label(ctx context.Context, team r.Identity, id string, version int) (labels.Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.label(ctx, team, id)
	if e != nil {
		return labels.Entry{}, e
	}
	if version == 0 {
		version = len(v.versions)
	}
	if version < 1 || version > len(v.versions) {
		return labels.Entry{}, r.ErrNotFound
	}
	return copyLabel(v.versions[version-1])
}

// Labels implements labels.Store.
func (s *Store) Labels(ctx context.Context, team r.Identity) ([]labels.Summary, error) {
	if e := labels.CheckSpace(team); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	out := []labels.Summary{}
	for k, v := range s.labels {
		if k.team != team || v.deleted {
			continue
		}
		last := v.versions[len(v.versions)-1]
		out = append(out, labels.Summary{ID: k.id, Name: last.Template.Name, Latest: last.Version, Revision: len(v.history), SavedAt: last.SavedAt, Standings: v.standings()})
	}
	slices.SortFunc(out, func(a, b labels.Summary) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

// LabelRelease implements labels.Store.
func (s *Store) LabelRelease(ctx context.Context, team r.Identity, id string) (labels.Release, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.label(ctx, team, id)
	if e != nil {
		return labels.Release{}, e
	}
	return v.release(), nil
}

// PublishLabel implements labels.Store.
func (s *Store) PublishLabel(ctx context.Context, team r.Identity, by, id string, version, expected int, p labels.Publication) (labels.Release, error) {
	if e := labels.CheckPublication(p); e != nil {
		return labels.Release{}, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.label(ctx, team, id)
	if e != nil {
		return labels.Release{}, e
	}
	state, e := labels.CheckRelease(by, labels.Publish, version, expected, len(v.history), len(v.versions), v.standings())
	if e != nil {
		return labels.Release{}, e
	}
	name := v.versions[version-1].Template.Name
	if e = labels.CheckName(name, v.standings()); e != nil {
		return labels.Release{}, e
	}
	held := len(p.Source)
	for k, o := range s.labels {
		for _, m := range o.messages {
			if k.team == team && !(o == v && m.Version == version) {
				held += len(m.publication.Source)
			}
		}
	}
	if held > labels.MaxStoredSource {
		return labels.Release{}, r.ErrBudget
	}
	p.Schema = slices.Clone(p.Schema)
	now := s.now().UTC()
	m := v.message(version)
	if m == nil {
		m = &labelMessage{Standing: labels.Standing{Version: version}}
		v.messages = append(v.messages, m)
		slices.SortFunc(v.messages, func(a, b *labelMessage) int { return a.Version - b.Version })
	}
	m.Standing = labels.Standing{Version: version, Name: name, Action: labels.Publish, State: state, Checksum: p.Checksum, Reached: m.Reached, AskedAt: now}
	m.publication, m.checkAt, m.generation = p, now, m.generation+1
	v.history = append(v.history, labels.Event{Revision: expected + 1, Action: labels.Publish, Version: version, By: by, At: now})
	return v.release(), nil
}

func (v *storedLabel) message(version int) *labelMessage {
	for _, m := range v.messages {
		if m.Version == version {
			return m
		}
	}
	return nil
}

// WithdrawLabel implements labels.Store.
func (s *Store) WithdrawLabel(ctx context.Context, team r.Identity, by, id string, version, expected int) (labels.Release, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.label(ctx, team, id)
	if e != nil {
		return labels.Release{}, e
	}
	state, e := labels.CheckRelease(by, labels.Withdraw, version, expected, len(v.history), len(v.versions), v.standings())
	if e != nil {
		return labels.Release{}, e
	}
	now := s.now().UTC()
	m := v.message(version)
	m.Action, m.State, m.Code, m.Reason, m.Attempts, m.AskedAt, m.SettledAt = labels.Withdraw, state, "", "", 0, now, time.Time{}
	m.publication = labels.Publication{}
	if state == labels.StateDone {
		m.SettledAt = now
	}
	// The lease stays: whoever is sending the publication right now has finished before the withdrawal goes out, and what they find out no
	// longer counts.
	m.checkAt, m.generation = now, m.generation+1
	v.history = append(v.history, labels.Event{Revision: expected + 1, Action: labels.Withdraw, Version: version, By: by, At: now})
	return v.release(), nil
}

// DeleteLabel implements labels.Store.
func (s *Store) DeleteLabel(ctx context.Context, team r.Identity, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, e := s.label(ctx, team, id)
	if e != nil {
		return e
	}
	if e = labels.CheckDelete(v.standings()); e != nil {
		return e
	}
	v.deleted = true
	for _, m := range v.messages {
		m.publication = labels.Publication{}
	}
	return nil
}

// ClaimLabels implements labels.Outbox.
func (s *Store) ClaimLabels(ctx context.Context, lease time.Duration, limit int) ([]labels.Claim, error) {
	if e := labels.CheckClaim(lease, limit); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	now := s.now()
	type due struct {
		key labelKey
		m   *labelMessage
	}
	var found []due
	for k, v := range s.labels {
		for _, m := range v.messages {
			if m.State == labels.StateWaiting && !m.checkAt.After(now) && !m.leaseUntil.After(now) {
				found = append(found, due{k, m})
			}
		}
	}
	slices.SortFunc(found, func(a, b due) int {
		if c := a.m.checkAt.Compare(b.m.checkAt); c != 0 {
			return c
		}
		if c := strings.Compare(a.key.id, b.key.id); c != 0 {
			return c
		}
		return a.m.Version - b.m.Version
	})
	out := []labels.Claim{}
	for _, d := range found[:min(limit, len(found))] {
		m := d.m
		m.generation++
		m.Attempts++
		m.leaseUntil = now.Add(lease)
		p := m.publication
		p.Schema = slices.Clone(p.Schema)
		out = append(out, labels.Claim{Team: d.key.team, Label: d.key.id, Version: m.Version, Name: m.Name, Action: m.Action, Attempt: m.Attempts, Generation: m.generation, Publication: p})
	}
	return out, nil
}

// SettleLabel implements labels.Outbox.
func (s *Store) SettleLabel(ctx context.Context, c labels.Claim, o labels.Outcome) error {
	if e := labels.CheckOutcome(c, o); e != nil {
		return e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return e
	}
	v := s.labels[labelKey{c.Team, c.Label}]
	if v == nil {
		return r.ErrLease
	}
	m, now := v.message(c.Version), s.now()
	if m == nil || m.generation != c.Generation || m.State != labels.StateWaiting || !m.leaseUntil.After(now) {
		return r.ErrLease
	}
	m.State, m.Code, m.Reason, m.Reached = o.State, o.Code, o.Reason, m.Reached || o.Reached
	m.checkAt, m.leaseUntil = now.Add(o.Again), time.Time{}
	if o.State != labels.StateWaiting {
		m.SettledAt = now.UTC()
	}
	if o.State == labels.StateRefused {
		m.publication = labels.Publication{}
	}
	return nil
}

// labelImage is an image of labels with its bytes.
type labelImage struct {
	labels.Image
	data []byte
}

// SaveLabelImage implements labels.Store.
func (s *Store) SaveLabelImage(ctx context.Context, team r.Identity, data []byte) (labels.Image, error) {
	v, kept, e := labels.CheckImage(team, data)
	if e != nil {
		return labels.Image{}, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e = ctx.Err(); e != nil {
		return labels.Image{}, e
	}
	all := s.labelImages[team]
	if at := slices.IndexFunc(all, func(o labelImage) bool { return o.SHA256 == v.SHA256 }); at >= 0 {
		return all[at].Image, nil
	}
	if len(all) >= labels.MaxImages {
		return labels.Image{}, r.ErrBudget
	}
	v.ID, v.SavedAt = r.NewID(), s.now().UTC()
	if s.labelImages == nil {
		s.labelImages = map[r.Identity][]labelImage{}
	}
	s.labelImages[team] = append(all, labelImage{v, kept})
	return v, nil
}

// LabelImages implements labels.Store.
func (s *Store) LabelImages(ctx context.Context, team r.Identity) ([]labels.Image, error) {
	if e := labels.CheckSpace(team); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []labels.Image{}
	for _, v := range slices.Backward(s.labelImages[team]) {
		out = append(out, v.Image)
	}
	return out, ctx.Err()
}

// LabelImage implements labels.Store.
func (s *Store) LabelImage(ctx context.Context, team r.Identity, id string) (labels.Image, []byte, error) {
	if e := labels.CheckSpace(team); e != nil {
		return labels.Image{}, nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.labelImages[team] {
		if v.ID == id {
			return v.Image, slices.Clone(v.data), ctx.Err()
		}
	}
	return labels.Image{}, nil, r.ErrNotFound
}

// DeleteLabelImage implements labels.Store.
func (s *Store) DeleteLabelImage(ctx context.Context, team r.Identity, id string) error {
	if e := labels.CheckSpace(team); e != nil {
		return e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return e
	}
	at := slices.IndexFunc(s.labelImages[team], func(v labelImage) bool { return v.ID == id })
	if at < 0 {
		return r.ErrNotFound
	}
	for k, v := range s.labels {
		if k.team != team || v.deleted {
			continue
		}
		for _, version := range v.versions {
			if slices.ContainsFunc(version.Template.Elements, func(el labels.Element) bool { return el.Image != nil && el.Image.ID == id }) {
				return r.ErrConflict
			}
		}
	}
	s.labelImages[team] = slices.Delete(s.labelImages[team], at, at+1)
	return nil
}
