// Package fills keeps what people fill in of the templates that ask for values instead of reading them (ADR 0041, doctemplates/fill.go). A record
// is of the person who filled it in and of nobody else: no role, not even an administrator's, opens another person's. It has no end of its own;
// it stays until that person deletes it, and an operator's erasure of the person or of the tenant takes it along (S33-A).
package fills

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"idp.local/reporting/doctemplates"
	r "idp.local/reporting/reporting"
)

// The bounds of what one person keeps.
const (
	MaxFills     = 500       // that are not deleted
	MaxBytes     = 256 << 10 // of the documents of one record
	MaxNameRunes = 120
)

// The spaces a template is in: the person's own, or the tenant's shared one.
const (
	SpaceOwn  = "own"
	SpaceTeam = "team"
)

// Template is the template that was filled in: where it is, and which version of it was open when the record was saved. The name is what it was
// called then, for a record whose template is gone.
type Template struct {
	Space   string `json:"space"`
	ID      string `json:"id"`
	Version int    `json:"version"`
	Name    string `json:"name"`
}

// Head is what a listing says of a record.
type Head struct {
	Name     string   `json:"name"`
	Template Template `json:"template"`
	// Documents is how many documents were filled in.
	Documents int `json:"documents"`
}

// Fill is one record. Revision counts its changes from 1.
type Fill struct {
	Head
	ID        string
	Revision  int
	CreatedAt time.Time
	UpdatedAt time.Time
	// Content is what was filled in; a listing leaves it out.
	Content []doctemplates.FillDocument
}

// Store keeps the records. Every call is the person's and sees the person's records alone: any other is ErrNotFound.
//
// CreateFill keeps a new record (ErrBudget at MaxFills). With an id (RecordID) it is made once: when the person has a record of that id, it is
// answered as it is if it says the same (Same), and is ErrConflict if it does not, or if the person deleted it. ReplaceFill replaces the name, the template and the content of the one with the id, when
// expected is its revision (ErrConflict otherwise). Fills answers all of them without their content, the last changed first. DeleteFill removes one
// with its content; nothing brings it back.
type Store interface {
	CreateFill(ctx context.Context, i r.Identity, v Fill) (Fill, error)
	ReplaceFill(ctx context.Context, i r.Identity, id string, expected int, v Fill) (Fill, error)
	Fill(ctx context.Context, i r.Identity, id string) (Fill, error)
	Fills(ctx context.Context, i r.Identity) ([]Fill, error)
	DeleteFill(ctx context.Context, i r.Identity, id string) error
}

// RecordID is the id of the record that a request with the key makes: the same for the same person and the same key, and nobody else's. So a
// request whose answer was lost can be sent again and makes no second record.
func RecordID(i r.Identity, key string) string {
	raw, _ := json.Marshal([]string{"fill", i.Tenant, i.Issuer, i.Subject, key})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

// Same says whether two records say the same: the name, the version of the template and what was typed.
func Same(a, b Fill) bool {
	a.Template.Name, b.Template.Name = "", "" // what the template was called then is not what the person says
	ah, ac, ae := Encode(a)
	bh, bc, be := Encode(b)
	return ae == nil && be == nil && bytes.Equal(ah, bh) && bytes.Equal(ac, bc)
}

var idPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// CheckOwner is what every store holds a call to: a person, and not the shared space of a tenant.
func CheckOwner(i r.Identity) error {
	if !i.Valid() || i.IsTeam() {
		return r.ErrDenied
	}
	return nil
}

// Encode checks a record and answers its two parts as a store keeps them. What was filled in may be unfinished and may be wrong for the template:
// it is held to the template when a document is made of it (doctemplates.FillIn), and not when it is kept.
func Encode(v Fill) (head, content []byte, err error) {
	t := v.Template
	if !line(v.Name, MaxNameRunes) || t.Name != "" && !line(t.Name, MaxNameRunes) || t.Space != SpaceOwn && t.Space != SpaceTeam || !idPattern.MatchString(t.ID) || t.Version < 1 {
		return nil, nil, r.ErrInvalid
	}
	if len(v.Content) < 1 || len(v.Content) > doctemplates.MaxFillDocuments {
		return nil, nil, r.ErrInvalid
	}
	for _, d := range v.Content {
		if d.Values == nil || !d.Storable() {
			return nil, nil, r.ErrInvalid
		}
	}
	v.Documents = len(v.Content)
	if head, err = json.Marshal(v.Head); err != nil {
		return nil, nil, err
	}
	if content, err = json.Marshal(v.Content); err != nil {
		return nil, nil, err
	}
	if len(content) > MaxBytes {
		return nil, nil, fmt.Errorf("a record of what was filled in is larger than one may be: %w", r.ErrBudget)
	}
	return head, content, nil
}

// Decode reads the two parts back.
func Decode(head, content []byte) (Fill, error) {
	var v Fill
	if json.Unmarshal(head, &v.Head) != nil || json.Unmarshal(content, &v.Content) != nil {
		return Fill{}, r.ErrIntegrity
	}
	if _, _, e := Encode(v); e != nil || v.Documents != len(v.Content) {
		return Fill{}, r.ErrIntegrity
	}
	return v, nil
}

// ValidID says whether an id has the form of a record's; no store has one of another form.
func ValidID(id string) bool { return idPattern.MatchString(id) }

func line(s string, most int) bool {
	return strings.TrimSpace(s) != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= most && !strings.ContainsFunc(s, func(c rune) bool { return c < 32 || c == 0x7F })
}
