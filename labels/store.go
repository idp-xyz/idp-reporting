package labels

import (
	"context"
	"regexp"
	"slices"
	"time"

	r "idp.local/reporting/reporting"
)

// The labels a tenant keeps (L2, ADR 0035; L4, ADR 0038). Labels live in the tenant's shared space and nowhere else: PHI keeps none. A version
// is published by anyone who may publish, whoever saved it: the product owner's answer to question 2 of ADR 0035, which sets ADR 0018's second
// person aside for labels alone.
//
// What is published is kept as it was converted, so that every print of a version hands PHI the same bytes, whatever a later version of this
// program would make of the template.

// The bounds of a tenant's labels.
const (
	MaxLabels   = 500 // that are not deleted
	MaxVersions = 50  // of one label
	// MaxPublications is how often versions of one label are published. A withdrawal is not counted against it: a label that must stop
	// being printed can always be withdrawn.
	MaxPublications = 200
	// MaxStoredSource is the most bytes of converted labels a tenant keeps, images included. A version that was withdrawn keeps none.
	MaxStoredSource = 256 << 20
)

// The two actions of a release.
const (
	Publish  = "publish"
	Withdraw = "withdraw"
)

// Entry is one version of a label as a store keeps it. SavedBy is who saved it (reporting.ActorDigest).
type Entry struct {
	ID       string
	Version  int
	Template Template
	SavedBy  string
	SavedAt  time.Time
}

// Standing is where a version stands that was published at least once: the last thing that was done with it, and when.
type Standing struct {
	Version  int
	Action   string
	Checksum string
	At       time.Time
	// Refused: PHI did not take the version when publications were still sent there (before L4), and nothing of it was kept. It counts as one
	// that was never published.
	Refused bool
}

// Summary is what a listing says of a label: the name of the latest version and the versions that were ever published, ascending.
type Summary struct {
	ID        string
	Name      string
	Latest    int
	Revision  int
	SavedAt   time.Time
	Standings []Standing
}

// Event is one publication or withdrawal, in the order they were made. By is who made it (reporting.ActorDigest).
type Event struct {
	Revision int
	Action   string
	Version  int
	By       string
	At       time.Time
}

// Release is where the versions of a label stand and how that came to be.
type Release struct {
	Revision  int
	Standings []Standing
	History   []Event
}

// Store keeps the labels of every tenant's shared space (reporting.TeamOf); a call sees the rows of its space alone.
//
// SaveLabel adds a version: the first of a new label when id is empty and expected 0 (ErrBudget at MaxLabels), else the one after expected
// (ErrConflict when that is not the latest, ErrBudget at MaxVersions). The images it names must be there (CheckImages).
//
// Label answers a version, the latest for 0.
//
// PublishLabel records that a version is published, and keeps p, which every print of it hands over; WithdrawLabel that it is not printed any
// more; both when expected is the revision the caller saw (ErrConflict otherwise). CheckRelease has the rules.
//
// LabelPublication answers what was published (ErrUnpublished for a version that is not, or not any more).
//
// DeleteLabel removes a label of which no version is published (ErrConflict otherwise) from every answer of the store.
//
// SaveLabelImage keeps an image (ErrBudget at MaxImages); one that is there already is answered and not kept twice. LabelImages answers them,
// the latest first. DeleteLabelImage removes one that no version of a label names (ErrConflict otherwise): a version that was saved can always
// be drawn and published again.
type Store interface {
	SaveLabel(ctx context.Context, team r.Identity, saver, id string, expected int, t Template) (Entry, error)
	Label(ctx context.Context, team r.Identity, id string, version int) (Entry, error)
	Labels(ctx context.Context, team r.Identity) ([]Summary, error)
	LabelRelease(ctx context.Context, team r.Identity, id string) (Release, error)
	PublishLabel(ctx context.Context, team r.Identity, by, id string, version, expected int, p Publication) (Release, error)
	WithdrawLabel(ctx context.Context, team r.Identity, by, id string, version, expected int) (Release, error)
	LabelPublication(ctx context.Context, team r.Identity, id string, version int) (Publication, error)
	DeleteLabel(ctx context.Context, team r.Identity, id string) error
	SaveLabelImage(ctx context.Context, team r.Identity, data []byte) (Image, error)
	LabelImages(ctx context.Context, team r.Identity) ([]Image, error)
	LabelImage(ctx context.Context, team r.Identity, id string) (Image, []byte, error)
	DeleteLabelImage(ctx context.Context, team r.Identity, id string) error
}

var idPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// CheckSpace is what every store holds a call to: the shared space of a tenant.
func CheckSpace(team r.Identity) error {
	if !team.Valid() || !team.IsTeam() {
		return r.ErrDenied
	}
	return nil
}

// CheckSave is what every store holds a save to before it looks for the label.
func CheckSave(team r.Identity, saver, id string, expected int, t Template) error {
	if e := CheckSpace(team); e != nil {
		return e
	}
	if saver == "" {
		return r.ErrDenied
	}
	if expected < 0 || (id == "") != (expected == 0) || id != "" && !idPattern.MatchString(id) {
		return r.ErrInvalid
	}
	if e := Validate(t); e != nil {
		return e
	}
	if t.Name == "" {
		return refuse(Detail{Reason: ReasonName})
	}
	return nil
}

// CheckRelease holds a release to the state of the label.
//
// A version is published once and withdrawn for good: a number that stood on paper means one label. The same template saved as a new version
// may be published again.
func CheckRelease(by, action string, version, expected, revision, latest int, standings []Standing) error {
	if by == "" {
		return r.ErrDenied
	}
	if version < 1 || version > latest || expected < 0 || action != Publish && action != Withdraw {
		return r.ErrInvalid
	}
	if expected != revision {
		return r.ErrConflict
	}
	at := slices.IndexFunc(standings, func(s Standing) bool { return s.Version == version })
	if action == Publish {
		if at >= 0 && !standings[at].Refused {
			return r.ErrConflict
		}
		if revision >= MaxPublications {
			return r.ErrBudget
		}
		return nil
	}
	if at < 0 || standings[at].Action != Publish {
		return r.ErrConflict
	}
	return nil
}

// CheckPublication holds what is to be handed over to what it says of itself.
func CheckPublication(p Publication) error {
	if p.Source == "" || len(p.Source) > MaxSourceBytes || p.CompilerVersion != CompilerVersion || len(p.Schema) == 0 || p.Checksum != checksum([]byte(p.Source)) {
		return r.ErrIntegrity
	}
	return nil
}

// CheckRecord holds where the versions stand to the releases that led there: the last thing asked of each is what its standing is about.
func CheckRecord(v Release) error {
	last := map[int]string{}
	for i, h := range v.History {
		if h.Revision != i+1 {
			return r.ErrIntegrity
		}
		last[h.Version] = h.Action
	}
	if len(v.History) != v.Revision || len(last) != len(v.Standings) {
		return r.ErrIntegrity
	}
	for _, s := range v.Standings {
		if last[s.Version] != s.Action {
			return r.ErrIntegrity
		}
	}
	return nil
}

// CheckDelete refuses to delete a label that somebody may be printing.
func CheckDelete(standings []Standing) error {
	for _, s := range standings {
		if s.Status() == StatusPublished {
			return r.ErrConflict
		}
	}
	return nil
}

// The words for where a version stands.
const (
	StatusPublished = "published"
	StatusWithdrawn = "withdrawn"
	StatusRefused   = "refused" // see Standing.Refused
)

// Status is the standing in one word.
func (s Standing) Status() string {
	switch {
	case s.Action == Withdraw:
		return StatusWithdrawn
	case s.Refused:
		return StatusRefused
	}
	return StatusPublished
}
