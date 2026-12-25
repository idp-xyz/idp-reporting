package reports

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"idp.local/reporting/layouts"
	"idp.local/reporting/privatedocs"
	r "idp.local/reporting/reporting"
)

// The bounds of a space (ADR 0031 decision 7): one person's own, or the tenant's shared space (reporting.TeamOf).
const (
	MaxReports  = 1000 // reports that are not deleted
	MaxVersions = 50   // of one report
	MaxReleases = 200  // publications and withdrawals of one report
)

// Entry is one version of a report as a store keeps it. SavedBy is who saved it in a shared space (an actor digest, reporting.ActorDigest),
// "" in one's own.
type Entry struct {
	ID      string
	Version int
	Report  Document
	SavedBy string
	SavedAt time.Time
}

// Summary is what a listing says of a report: the texts and the dataset of the version it shows, the latest or the published one.
type Summary struct {
	ID               string
	Version          int // the version shown
	Latest           int
	PublishedVersion int // 0 when none is
	Revision         int
	Name             string
	Description      string
	Folder           string
	Binding          layouts.Binding
	SavedAt          time.Time
}

// ReleaseEvent is one publication or withdrawal, in the order they were made.
type ReleaseEvent struct {
	Revision int       `json:"revision"`
	Action   string    `json:"action"`
	Version  int       `json:"version"`
	At       time.Time `json:"at"`
}

// ReleaseState is what is published of a report, and how it came to be.
type ReleaseState struct {
	Revision         int            `json:"revision"`
	PublishedVersion int            `json:"published_version"`
	History          []ReleaseEvent `json:"history"`
}

// The two actions of a release.
const (
	Publish  = "publish"
	Withdraw = "withdraw"
)

// Store keeps the reports of every space, under the isolation of the jobs: a call is one owner's and sees that owner's rows alone. The owner
// is a person, or the shared space of a tenant.
//
// SaveReport adds a version: the first of a new report when id is "" (expected is then 0; ErrBudget at MaxReports), else the one after
// expected (ErrConflict when that is not the latest; ErrBudget at MaxVersions). A report stays with its product and its dataset; the version
// of the dataset may change (ErrInvalid otherwise).
//
// Report answers a version, the latest for 0; PublishedReport the published one (ErrNotFound when there is none).
//
// ReleaseReport publishes a version or withdraws the published one, when expected is the revision the caller saw (ErrConflict otherwise). An
// approver ("" in one's own space) cannot publish a version that approver saved (privatedocs.ErrApprovalRequired).
//
// DeleteReport removes a report that is not published (ErrConflict otherwise) from every answer of the store. Its versions stay in the
// database, as every row does that the application role wrote.
type Store interface {
	SaveReport(ctx context.Context, owner r.Identity, saver, id string, expected int, d Document) (Entry, error)
	Report(ctx context.Context, owner r.Identity, id string, version int) (Entry, error)
	PublishedReport(ctx context.Context, owner r.Identity, id string) (Entry, error)
	Reports(ctx context.Context, owner r.Identity, published bool) ([]Summary, error)
	ReportRelease(ctx context.Context, owner r.Identity, id string) (ReleaseState, error)
	ReleaseReport(ctx context.Context, owner r.Identity, approver, id, action string, version, expected int) (ReleaseState, error)
	DeleteReport(ctx context.Context, owner r.Identity, id string) error
}

// CheckSave is what both stores hold a save to before they look for the report.
func CheckSave(owner r.Identity, id string, expected int, d Document) error {
	if !owner.Valid() {
		return r.ErrDenied
	}
	if (id == "") != (expected == 0) || expected < 0 || id != "" && !layouts.ValidID(id) {
		return r.ErrInvalid
	}
	return Validate(d)
}

// CheckNext says whether d may follow a version of the report that is bound to b: the same product and the same dataset.
func CheckNext(b layouts.Binding, d Document) error {
	if b.Integration != d.Binding.Integration || b.Dataset.ID != d.Binding.Dataset.ID {
		return Refuse(r.ErrInvalid, ReasonShape, "binding")
	}
	return nil
}

// CheckRelease holds a release to the state of the report: revision, published version, the number of versions, and who saved the version
// that would be published.
func CheckRelease(approver, action string, version, expected, revision, published, latest int, savedBy func(version int) (string, error)) error {
	if expected < 0 || action != Publish && action != Withdraw || action == Withdraw && version != 0 {
		return r.ErrInvalid
	}
	if expected != revision {
		return r.ErrConflict
	}
	if revision >= MaxReleases {
		return r.ErrBudget
	}
	if action == Withdraw {
		if published == 0 {
			return r.ErrInvalid
		}
		return nil
	}
	if version < 1 || version > latest {
		return r.ErrInvalid
	}
	if approver == "" {
		return nil
	}
	saver, e := savedBy(version)
	if e != nil {
		return e
	}
	if saver == "" || saver == approver {
		return privatedocs.ErrApprovalRequired
	}
	return nil
}

// SortSummaries orders a listing as both stores answer it: by folder, those without one last, then by name, then by id.
func SortSummaries(all []Summary) {
	slices.SortFunc(all, func(a, b Summary) int {
		if (a.Folder == "") != (b.Folder == "") {
			if a.Folder == "" {
				return 1
			}
			return -1
		}
		return cmp.Or(strings.Compare(a.Folder, b.Folder), strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
}
