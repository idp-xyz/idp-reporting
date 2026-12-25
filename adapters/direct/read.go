package direct

import (
	"context"
	"regexp"
	"slices"
	"sync"
	"time"

	r "idp.local/reporting/reporting"
)

// Lifetimes of what a direct source answers.
const (
	// ReadLifetime is how long the rows of a read are kept and served (ADR 0032 decision 7): the most any source may say.
	ReadLifetime = r.MaxReadLifetime - time.Minute
	// ScopeLifetime is how long the adapter goes on answering AuthorizeCurrent for a read: it asks the bindings in force, which are
	// there as long as the platform is, so it covers the longest a result may be kept.
	ScopeLifetime = r.MaxResultsRetention + r.MaxReadLifetime
)

// MaxKeptReads is how many reads of one person the platform keeps at once: with one more, the oldest is let go before its time. It is more
// than the schedules a person may hold, which can all be due at the same minute, each with a read whose pages wait for a worker.
const MaxKeptReads = r.MaxSchedulesPerIdentity + 56

// Read is one prepared read as the platform's store keeps it: the exact rows and totals, for the pages that follow. It is the reader's own.
type Read struct {
	Ref       string            `json:"ref"`
	Dataset   r.Ref             `json:"dataset"`
	QueryHash string            `json:"query_hash"`
	Watermark string            `json:"watermark"`
	Rows      [][]r.Cell        `json:"rows"`
	Totals    map[string]r.Cell `json:"totals"`
	ExpiresAt time.Time         `json:"expires_at"`
}

// ReadStore keeps the reads of the direct sources until they expire: the platform's own store, shared by every server on it, because the
// worker that reads the pages need not be the server that prepared them.
type ReadStore interface {
	// KeepRead stores a read of the owner's, and lets the owner's oldest go when there are more than MaxKeptReads.
	KeepRead(ctx context.Context, owner r.Owner, v Read) error
	// KeptRead answers a read of the owner's that has not expired; reporting.ErrDenied for every other: an expired read, a read that was
	// let go, another person's, one that never was.
	KeptRead(ctx context.Context, owner r.Owner, ref string) (Read, error)
	// ClearReads removes the rows of every read that has expired, whoever's, and says of how many: what the platform keeps of a direct
	// read ends with the read, not with the next sweep.
	ClearReads(ctx context.Context) (int, error)
}

// CheckRead holds a read to what a store may keep: a whole owner, an id the platform made, and rows that are within a result's budget.
func CheckRead(owner r.Owner, v Read) error {
	if !owner.Identity.Valid() || owner.Integration == "" || !refPattern.MatchString(v.Ref) || v.ExpiresAt.IsZero() || v.Rows == nil || v.Totals == nil || len(v.Rows) > r.MaxRows {
		return r.ErrInvalid
	}
	return nil
}

var refPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// recent keeps the last reads in this process, so that the pages of a read just made, and the twenty pages of a thousand rows, do not each
// load it whole. It is bounded, and an entry is used only for its own owner and until it expires.
type recent struct {
	mu      sync.Mutex
	entries []recentRead
}

type recentRead struct {
	owner r.Owner
	read  Read
}

const maxRecent = 16

func (c *recent) put(owner r.Owner, v Read) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = append(c.entries, recentRead{owner, v})
	if len(c.entries) > maxRecent {
		c.entries = slices.Clone(c.entries[1:])
	}
}

func (c *recent) get(owner r.Owner, ref string, now time.Time) (Read, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = slices.DeleteFunc(c.entries, func(e recentRead) bool { return !now.Before(e.read.ExpiresAt) })
	for _, e := range c.entries {
		if e.owner == owner && e.read.Ref == ref {
			return e.read, true
		}
	}
	return Read{}, false
}
