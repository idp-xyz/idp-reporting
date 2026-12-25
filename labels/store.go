package labels

import (
	"context"
	"regexp"
	"slices"
	"time"

	r "idp.local/reporting/reporting"
)

// The labels a tenant keeps and what became of each version in PHI (L2, ADR 0035 decisions 6 and 9). Labels live in the tenant's shared
// space and nowhere else. A version is published by anyone who may publish, whoever saved it: the product owner's answer to question 2,
// which sets ADR 0018's second person aside for labels alone.
//
// A publication or a withdrawal is recorded together with the message to PHI, in one step. The message is one row for each version: what
// PHI is to be told, and what came of it. A withdrawal therefore replaces the publication it takes back and can never overtake it.

// The bounds of a tenant's labels.
const (
	MaxLabels   = 500 // that are not deleted
	MaxVersions = 50  // of one label
	// MaxPublications is how often versions of one label are published. A withdrawal is not counted against it: a label that must stop
	// being printed can always be withdrawn.
	MaxPublications = 200
	// MaxStoredSource is the most bytes of converted labels a tenant keeps, images included. A version that was withdrawn or refused
	// keeps none.
	MaxStoredSource = 256 << 20
)

// The two things PHI is told about a version, which are also the two actions of a release.
const (
	Publish  = "publish"
	Withdraw = "withdraw"
)

// What came of it.
const (
	StateWaiting = "waiting" // PHI has not answered yet, or gave no usable answer
	StateDone    = "done"    // PHI has it, or has it no more
	StateRefused = "refused" // PHI does not take this version (a publication only)
)

// Entry is one version of a label as a store keeps it. SavedBy is who saved it (reporting.ActorDigest).
type Entry struct {
	ID       string
	Version  int
	Template Template
	SavedBy  string
	SavedAt  time.Time
}

// Standing is what became of a version that was published here.
type Standing struct {
	Version  int
	Name     string // the name it was published under
	Action   string
	State    string
	Code     string // why it waits or was refused (Code* in phi.go)
	Reason   string // PHI's own words for a refusal
	Checksum string
	// Attempts counts what was sent since the action was asked for.
	Attempts int
	// Reached: PHI said at least once that it has this version. Its template there keeps the name it came with.
	Reached   bool
	AskedAt   time.Time
	SettledAt time.Time // zero while it waits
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
// PublishLabel records that a version is published and that PHI is to be sent p, WithdrawLabel that PHI is to withdraw it, when expected is
// the revision the caller saw (ErrConflict otherwise). CheckRelease has the rules.
//
// DeleteLabel removes a label of which PHI has nothing (ErrConflict otherwise) from every answer of the store.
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
	DeleteLabel(ctx context.Context, team r.Identity, id string) error
	SaveLabelImage(ctx context.Context, team r.Identity, data []byte) (Image, error)
	LabelImages(ctx context.Context, team r.Identity) ([]Image, error)
	LabelImage(ctx context.Context, team r.Identity, id string) (Image, []byte, error)
	DeleteLabelImage(ctx context.Context, team r.Identity, id string) error
}

// Claim is a message that one sender holds until its lease ends.
type Claim struct {
	Team        r.Identity
	Label       string
	Version     int
	Name        string
	Action      string
	Attempt     int // 1 for the first since the action was asked for
	Generation  int64
	Publication Publication // of a publication; empty for a withdrawal
}

// Outcome is what a sender found out. Again is how long a message that still waits is left alone.
type Outcome struct {
	State   string
	Code    string
	Reason  string
	Reached bool
	Again   time.Duration
}

// Outbox hands the waiting messages of every tenant to the senders of every server.
//
// ClaimLabels takes at most limit messages that are due and that nobody holds, the longest due first. A message whose publication cannot be
// read whole is refused in the same step (CodeIntegrity) and not handed out.
//
// SettleLabel records an outcome, when the claim is still the last one and its lease has not ended (ErrLease otherwise): an answer that
// belongs to a publication never settles the withdrawal that replaced it.
type Outbox interface {
	ClaimLabels(ctx context.Context, lease time.Duration, limit int) ([]Claim, error)
	SettleLabel(ctx context.Context, c Claim, o Outcome) error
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

// CheckName refuses a name under which PHI would not show the label. PHI takes the name with the first version it gets and keeps it for the
// later ones, so that a label that is there, or may be, is not renamed here either: people would look for it under a name PHI does not have.
func CheckName(name string, standings []Standing) error {
	for _, s := range standings {
		if (s.Reached || s.State == StateWaiting) && s.Name != name {
			return refuse(Detail{Reason: ReasonName})
		}
	}
	return nil
}

// CheckRelease holds a release to the state of the label, and answers the state its message starts in.
//
// A version is published once. One that PHI refused may be published again: PHI does not have it, and what it refused may have been the name
// or a limit of its own. One that was withdrawn may not, because PHI does not take the number again; the same template saved as a new version
// may.
//
// A withdrawal has nothing to tell PHI when PHI refused the version or was never sent it.
func CheckRelease(by, action string, version, expected, revision, latest int, standings []Standing) (string, error) {
	if by == "" {
		return "", r.ErrDenied
	}
	if version < 1 || version > latest || expected < 0 || action != Publish && action != Withdraw {
		return "", r.ErrInvalid
	}
	if expected != revision {
		return "", r.ErrConflict
	}
	at := slices.IndexFunc(standings, func(s Standing) bool { return s.Version == version })
	if action == Publish {
		if at >= 0 && !(standings[at].Action == Publish && standings[at].State == StateRefused) {
			return "", r.ErrConflict
		}
		if revision >= MaxPublications {
			return "", r.ErrBudget
		}
		return StateWaiting, nil
	}
	if at < 0 || standings[at].Action != Publish {
		return "", r.ErrConflict
	}
	if s := standings[at]; s.State == StateRefused || s.State == StateWaiting && s.Attempts == 0 {
		return StateDone, nil
	}
	return StateWaiting, nil
}

// CheckPublication holds what is to be sent to what it says of itself.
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

// CheckDelete refuses to delete a label that PHI has or may have.
func CheckDelete(standings []Standing) error {
	for _, s := range standings {
		if s.State == StateWaiting || s.Action == Publish && s.State == StateDone {
			return r.ErrConflict
		}
	}
	return nil
}

// CheckClaim and CheckOutcome are what every store holds a sender to.
func CheckClaim(lease time.Duration, limit int) error {
	if lease < time.Second || lease > 10*time.Minute || limit < 1 || limit > 100 {
		return r.ErrInvalid
	}
	return nil
}

func CheckOutcome(c Claim, o Outcome) error {
	ok := o.Again >= 0 && o.Again <= time.Hour && len(o.Code) <= 64 && len([]rune(o.Reason)) <= MaxReasonRunes
	switch o.State {
	case StateDone:
		ok = ok && o.Code == "" && o.Reason == ""
	case StateRefused:
		ok = ok && c.Action == Publish && o.Code != ""
	case StateWaiting:
		ok = ok && o.Code != "" && o.Reason == "" && o.Again > 0
	default:
		ok = false
	}
	if !ok {
		return r.ErrInvalid
	}
	return nil
}

// The words for where a version stands, one for each pair of action and state.
const (
	StatusWaiting     = "waiting"     // published here, and PHI does not have it yet: nobody can print it
	StatusInPHI       = "in_phi"      // PHI has it and prints it
	StatusRefused     = "refused"     // PHI does not take it
	StatusWithdrawing = "withdrawing" // withdrawn here, and PHI may still print it
	StatusWithdrawn   = "withdrawn"
)

// Status is the standing in one word.
func (s Standing) Status() string {
	switch {
	case s.Action == Withdraw && s.State == StateDone:
		return StatusWithdrawn
	case s.Action == Withdraw:
		return StatusWithdrawing
	case s.State == StateDone:
		return StatusInPHI
	case s.State == StateRefused:
		return StatusRefused
	}
	return StatusWaiting
}
