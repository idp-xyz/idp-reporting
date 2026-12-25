package reporting

import (
	"context"
	"reflect"
	"slices"
	"time"
	"unicode/utf8"
)

// ScheduledReport is the report a schedule names in place of a query (S28-E, docs/ADR_0031_THE_REPORT.md decision 5): which one, and the
// values its owner gave for the parameters. A parameter that is not here takes the report's default at every run. Name and the labels are what
// the report called itself and them when the schedule was made, so that the schedule can be read without the report; the service writes them.
type ScheduledReport struct {
	ID         string               `json:"id"`
	Space      string               `json:"space,omitempty"` // "team" for the tenant's shared space, "" for one's own
	Name       string               `json:"name,omitempty"`
	Parameters []ScheduledParameter `json:"parameters,omitempty"`
}

// ScheduledParameter is one value: literal texts, or a relative date that every run resolves for its occurrence, or neither, which leaves an
// optional parameter out.
type ScheduledParameter struct {
	ID       string   `json:"id"`
	Label    string   `json:"label,omitempty"`
	Values   []string `json:"values,omitempty"`
	Relative string   `json:"relative,omitempty"`
}

// Clone is a scheduled report that shares nothing with the one it was taken from.
func (v *ScheduledReport) Clone() *ScheduledReport {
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

// valid holds a scheduled report to its bounds, which are a run's. What the values mean is the report's to say.
func (v *ScheduledReport) valid() bool {
	if !validID(v.ID) || v.Space != "" && v.Space != ReportTeamSpace || len(v.Parameters) > maxRunParameters {
		return false
	}
	seen := map[string]bool{}
	for _, p := range v.Parameters {
		if p.ID == "" || len(p.ID) > 64 || seen[p.ID] || !Literal(p.ID, 64) || !Literal(p.Label, MaxColumnLabelRunes) || len(p.Values) > maxRunValues ||
			len(p.Relative) > 32 || !Literal(p.Relative, 32) || p.Relative != "" && len(p.Values) > 0 {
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

// asked says whether an input names a report as a person may: whole, and without the names the service writes.
func (v *ScheduledReport) asked() bool {
	return v.valid() && v.Name == "" && !slices.ContainsFunc(v.Parameters, func(p ScheduledParameter) bool { return p.Label != "" })
}

// noQuery says whether a query is absent.
func noQuery(q QuerySpec) bool { return reflect.ValueOf(q).IsZero() }

// ReportPlan is what one run of a scheduled report asks: the query its parameters were resolved into, what the job says of the report, and the
// schedule's report with the names it has now.
type ReportPlan struct {
	Query  QuerySpec
	Run    ReportRun
	Report ScheduledReport
}

// ReportSource is where the scheduler finds the reports. The core knows no more of them than this: package reports implements it.
//
// Plan resolves the version that is offered at the call, for the principal, with relative dates taken at a moment; format is the file the
// schedule wants, "" for none. File is the table of the version that was run, for its file. A report that cannot be run as the schedule asks
// is a *ReportRefusal; any other error is the principal's rights or an outage.
type ReportSource interface {
	Plan(ctx context.Context, p Principal, of ScheduledReport, format string, at time.Time) (ReportPlan, error)
	File(ctx context.Context, p Principal, run ReportRun, format string) (Presentation, error)
}

// ReportRefusal is a report that cannot be run as its schedule asks. The run ends refused with the code, and the schedule stays: its owner
// decides whether to make another.
type ReportRefusal struct {
	Code string
	Err  error
}

func (e *ReportRefusal) Error() string { return e.Code + ": " + e.Err.Error() }
func (e *ReportRefusal) Unwrap() error { return e.Err }

// The codes of a run whose report could not be run as the schedule asks.
const (
	ReportWithdrawnCode  = "REPORT_WITHDRAWN"          // it is not published any more, or was deleted
	ReportParametersCode = "REPORT_PARAMETERS_CHANGED" // it needs a parameter the schedule lacks, or no longer takes one it has
	ReportFormatCode     = "REPORT_FORMAT_REMOVED"     // it is not offered as the schedule's file any more
	ReportUnfitCode      = "REPORT_DOES_NOT_FIT"       // it no longer fits its dataset
)
