package reporting

import (
	"reflect"
	"slices"
	"unicode/utf8"
)

// ReportRun says which report a snapshot is a run of (S28-B, docs/ADR_0031_THE_REPORT.md decision 3): the version that was run, in whose space
// it is, its name, and the parameters as they were resolved. It is provenance and nothing else: the query of the job is what was asked, and
// the source decides the read by it alone. The core knows nothing of reports beyond this.
//
// Retention clears the parameters with the query they are part of (ReduceJob); which report was run stays.
type ReportRun struct {
	ID         string            `json:"id"`
	Version    int               `json:"version"`
	Space      string            `json:"space,omitempty"` // "team" for the tenant's shared space, "" for one's own
	Name       string            `json:"name"`
	Parameters []ReportParameter `json:"parameters,omitempty"`
}

// ReportParameter is one parameter of a run: its id and label in the report, and the literal values it had.
type ReportParameter struct {
	ID     string   `json:"id"`
	Label  string   `json:"label"`
	Values []string `json:"values"`
}

// ReportTeamSpace is the word of the tenant's shared space in a ReportRun.
const ReportTeamSpace = "team"

// The bounds of a run's provenance: a query's filters, its companies and its date, each with at most a hundred values.
const (
	maxRunParameters = MaxQueryFilters + 2
	maxRunValues     = 100
	maxRunValueBytes = 4096
)

// Clone is a run that shares nothing with the one it was taken from.
func (v *ReportRun) Clone() *ReportRun {
	if v == nil {
		return nil
	}
	out := *v
	out.Parameters = slices.Clone(v.Parameters)
	for i := range out.Parameters {
		out.Parameters[i].Values = slices.Clone(v.Parameters[i].Values)
	}
	return &out
}

func (v *ReportRun) valid() bool {
	if v == nil {
		return true
	}
	if !validID(v.ID) || v.Version < 1 || v.Space != "" && v.Space != ReportTeamSpace || !ValidScheduleName(v.Name) || len(v.Parameters) > maxRunParameters {
		return false
	}
	seen := map[string]bool{}
	for _, p := range v.Parameters {
		if p.ID == "" || len(p.ID) > 64 || seen[p.ID] || !Literal(p.Label, MaxColumnLabelRunes) || len(p.Values) == 0 || len(p.Values) > maxRunValues {
			return false
		}
		seen[p.ID] = true
		for _, x := range p.Values {
			if len(x) > maxRunValueBytes || !utf8.ValidString(x) {
				return false
			}
		}
	}
	return true
}

// SnapshotRequestHash binds a snapshot job to its query and, for a run, to the report's version and parameters, so that a key used for one is
// not answered for the other. Without a report it is the query's digest, as every snapshot job admitted before reports carries.
func SnapshotRequestHash(q QuerySpec, run *ReportRun) string {
	if run == nil {
		return Digest(Normalize(q))
	}
	return Digest(struct {
		Query  QuerySpec
		Report ReportRun
	}{Normalize(q), *run})
}

// ExportRequestHashOfReport binds an export of a run through its report's table: the snapshot, the format, the report's version and, when the
// file has any, the summaries, which the reader may have made others than the report's (S30-C).
func ExportRequestHashOfReport(snapshotID, format string, run ReportRun, summaries []PresentedSummary) string {
	plain := struct {
		SnapshotID, Format, ReportID, ReportSpace string
		ReportVersion                             int
	}{snapshotID, format, run.ID, run.Space, run.Version}
	if len(summaries) == 0 {
		return Digest(plain)
	}
	return Digest(struct {
		Export    any
		Summaries []PresentedSummary
	}{plain, summaries})
}

func sameRun(a, b *ReportRun) bool { return reflect.DeepEqual(a, b) }
