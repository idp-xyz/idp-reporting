package direct

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"idp.local/reporting/privatedocs"
	r "idp.local/reporting/reporting"
)

// The datasets made in the platform (S31-B, ADR 0032 decision 6): definitions in versions, in the shared space of a tenant, for one directly
// read product. A version is published by a second person and withdrawn on its own; several may be published at once, because a report
// names the version it was made on.

// The bounds of a product's datasets made in the platform.
const (
	MaxStoredDatasets  = 200 // that are not deleted
	MaxDatasetVersions = 50  // of one dataset
	MaxDatasetReleases = 200 // publications and withdrawals of one dataset
)

// DatasetEntry is one version of a dataset as a store keeps it. SavedBy is who saved it (reporting.ActorDigest).
type DatasetEntry struct {
	Version    int
	Definition Definition
	SavedBy    string
	SavedAt    time.Time
}

// DatasetSummary is what a listing says of a dataset: the texts of the latest version and which versions are published, ascending.
type DatasetSummary struct {
	ID          string
	Name        string
	Description string
	Latest      int
	Published   []int
	Revision    int
	SavedAt     time.Time
}

// The two actions of a release.
const (
	Publish  = "publish"
	Withdraw = "withdraw"
)

// DatasetEvent is one publication or withdrawal of one version, in the order they were made.
type DatasetEvent struct {
	Revision int       `json:"revision"`
	Action   string    `json:"action"`
	Version  int       `json:"version"`
	At       time.Time `json:"at"`
}

// DatasetRelease is which versions of a dataset are published, and how that came to be.
type DatasetRelease struct {
	Revision  int            `json:"revision"`
	Published []int          `json:"published_versions"`
	History   []DatasetEvent `json:"history"`
}

// DatasetStore keeps the datasets of every space, a product of a tenant (reporting.TeamOf the identity, and the product), under the isolation of
// the reports: a call sees the rows of its space alone.
//
// SaveDataset adds a version: the first of a new dataset when expected is 0 (ErrConflict when the id is taken, by a deleted one too, because
// results made from it name it; ErrBudget at MaxStoredDatasets), else the one after expected (ErrConflict when that is not the latest;
// ErrBudget at MaxDatasetVersions).
//
// Dataset answers a version, the latest for 0.
//
// ReleaseDataset publishes a version that is not published, or withdraws one that is, when expected is the revision the caller saw
// (ErrConflict otherwise). An approver cannot publish a version they saved (privatedocs.ErrApprovalRequired); a product has at most
// MaxDatasets published versions (ErrBudget).
//
// DeleteDataset removes a dataset of which nothing is published (ErrConflict otherwise) from every answer of the store.
//
// PublishedDatasets are the published versions of the space, by id and version.
type DatasetStore interface {
	SaveDataset(ctx context.Context, space r.Owner, saver string, expected int, d Definition) (DatasetEntry, error)
	Dataset(ctx context.Context, space r.Owner, id string, version int) (DatasetEntry, error)
	Datasets(ctx context.Context, space r.Owner) ([]DatasetSummary, error)
	DatasetRelease(ctx context.Context, space r.Owner, id string) (DatasetRelease, error)
	ReleaseDataset(ctx context.Context, space r.Owner, approver, id, action string, version, expected int) (DatasetRelease, error)
	DeleteDataset(ctx context.Context, space r.Owner, id string) error
	PublishedDatasets(ctx context.Context, space r.Owner) ([]Published, error)
}

// validSpace: the shared space of a tenant, and a product.
func validSpace(o r.Owner) bool {
	return o.Identity.Valid() && o.Identity.IsTeam() && o.Integration != ""
}

// CheckDatasetSave is what every store holds a save to before it looks for the dataset.
func CheckDatasetSave(space r.Owner, saver string, expected int, d Definition) error {
	if !validSpace(space) || saver == "" {
		return r.ErrDenied
	}
	if expected < 0 || len(d.Check()) > 0 {
		return r.ErrInvalid
	}
	return nil
}

// CheckDatasetSpace is what every store holds any other call to.
func CheckDatasetSpace(space r.Owner) error {
	if !validSpace(space) {
		return r.ErrDenied
	}
	return nil
}

// CheckDatasetRelease holds a release to the state of the dataset, and answers the versions published after it.
func CheckDatasetRelease(approver, action string, version, expected, revision, latest int, published []int, savedBy func(version int) (string, error)) ([]int, error) {
	if approver == "" {
		return nil, r.ErrDenied
	}
	if version < 1 || version > latest || expected < 0 || action != Publish && action != Withdraw {
		return nil, r.ErrInvalid
	}
	if expected != revision || slices.Contains(published, version) != (action == Withdraw) {
		return nil, r.ErrConflict
	}
	if revision >= MaxDatasetReleases {
		return nil, r.ErrBudget
	}
	if action == Withdraw {
		return slices.DeleteFunc(slices.Clone(published), func(v int) bool { return v == version }), nil
	}
	saver, e := savedBy(version)
	if e != nil {
		return nil, e
	}
	if saver == "" || saver == approver {
		return nil, privatedocs.ErrApprovalRequired
	}
	out := append(slices.Clone(published), version)
	slices.Sort(out)
	return out, nil
}

// ReplayDatasetEvents is what a history leaves published, ascending; false when it is not a history a store wrote.
func ReplayDatasetEvents(history []DatasetEvent) ([]int, bool) {
	out := []int{}
	for i, h := range history {
		at := slices.Index(out, h.Version)
		if h.Revision != i+1 || (h.Action == Publish) != (at < 0) || h.Action != Publish && h.Action != Withdraw {
			return nil, false
		}
		if at < 0 {
			out = append(out, h.Version)
		} else {
			out = slices.Delete(out, at, at+1)
		}
	}
	slices.Sort(out)
	return out, true
}

// VersionName is a stored version's as a query names it.
func VersionName(version int) string { return strconv.Itoa(version) }

// stored answers the platform's own datasets to a source. Every person of a tenant comes from the one issuer the server trusts.
type stored struct {
	store  DatasetStore
	issuer string
}

// StoredDatasets are the datasets a store keeps, for the people of one issuer.
func StoredDatasets(store DatasetStore, issuer string) Datasets { return stored{store, issuer} }

func (s stored) Published(ctx context.Context, tenant, integration string) ([]Published, error) {
	list, e := s.store.PublishedDatasets(ctx, r.Owner{Identity: r.TeamOf(r.Identity{Tenant: tenant, Issuer: s.issuer}), Integration: integration})
	if e != nil && ctx.Err() == nil && !errors.Is(e, r.ErrIntegrity) {
		return nil, r.ErrUnavailable
	}
	return list, e
}
