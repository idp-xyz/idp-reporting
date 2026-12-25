package files

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"
	"time"

	"idp.local/reporting/adapters/direct"
	r "idp.local/reporting/reporting"
)

// Backend answers a direct source from the files of its product: a relation is a file, and what is read of it is the version in force. Until the
// platform gives it its shelf nothing can be read.
type Backend struct {
	shelf atomic.Pointer[direct.Shelf]
}

var (
	_ direct.Backend   = (*Backend)(nil)
	_ direct.Filed     = (*Backend)(nil)
	_ r.ClassedAdapter = (*Backend)(nil)
)

// Open implements direct.Open.
func Open(direct.Access) (direct.Backend, error) { return &Backend{}, nil }

// UseShelf implements direct.Filed.
func (b *Backend) UseShelf(s direct.Shelf) error {
	if s.Store == nil {
		return r.ErrInvalid
	}
	if e := direct.CheckDatasetSpace(s.Space); e != nil {
		return e
	}
	b.shelf.Store(&s)
	return nil
}

// DataClass: what people typed or pasted, whoever they had it from (ADR 0012 decision 6).
func (b *Backend) DataClass() string { return r.DataClassManual }

// Check: there is no account that could do more than read.
func (b *Backend) Check(ctx context.Context) error { return ctx.Err() }

// Close implements direct.Backend.
func (b *Backend) Close() {}

func (b *Backend) current(ctx context.Context, rel direct.Relation) (direct.FileEntry, error) {
	s := b.shelf.Load()
	if s == nil {
		return direct.FileEntry{}, r.ErrUnavailable
	}
	v, e := s.Store.CurrentFile(ctx, s.Space, rel.Query)
	switch {
	case errors.Is(e, r.ErrNotFound):
		return v, direct.ErrRelation
	case errors.Is(e, r.ErrIntegrity):
		return v, direct.ErrStatement
	case e != nil && ctx.Err() == nil:
		return v, r.ErrUnavailable
	}
	return v, e
}

// Relations implements direct.Backend: the files that have a version in force, by the name people gave them.
func (b *Backend) Relations(ctx context.Context) ([]direct.SourceRelation, error) {
	s := b.shelf.Load()
	if s == nil {
		return nil, r.ErrUnavailable
	}
	list, e := s.Store.Files(ctx, s.Space)
	if e != nil {
		return nil, e
	}
	out := []direct.SourceRelation{}
	for _, v := range list {
		if v.Current > 0 {
			out = append(out, direct.SourceRelation{Relation: direct.FileRelation(v.ID), Kind: "file", Comment: v.Name})
		}
	}
	return out, nil
}

// Describe implements direct.Backend.
func (b *Backend) Describe(ctx context.Context, rel direct.Relation, names []string) ([]direct.SourceColumn, error) {
	v, e := b.current(ctx, rel)
	if e != nil {
		return nil, e
	}
	return direct.Named(v.Content.Columns, names)
}

// Read implements direct.Backend. The evidence names the file and its version: the rows of it are never changed.
func (b *Backend) Read(ctx context.Context, p direct.Plan) (direct.Rows, error) {
	v, e := b.current(ctx, p.Definition.Relation)
	if e != nil {
		return direct.Rows{}, e
	}
	out, e := direct.Select(p, direct.Table{Columns: v.Content.Columns, Rows: v.Content.Rows})
	out.At, out.Mark = time.Now(), p.Definition.Relation.Query+"@"+strconv.Itoa(v.Version)
	return out, e
}
