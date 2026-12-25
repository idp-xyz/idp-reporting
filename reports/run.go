package reports

import (
	"context"
	"errors"
	"slices"
	"time"

	"idp.local/reporting/layouts"
	r "idp.local/reporting/reporting"
)

// Held finds a dataset in a catalogue: the version itself, and whether the catalogue has any version of it.
func Held(catalog []r.Dataset, ref r.Ref) (set r.Dataset, exact, known bool) {
	for _, d := range catalog {
		if d.Ref == ref {
			return d, true, true
		}
		known = known || d.Ref.ID == ref.ID
	}
	return r.Dataset{}, false, known
}

// Plan makes a run of a version for whoever's catalogue is given: the query its parameters are resolved into at a moment, and what the job
// says of the report. team says that the version is of the shared space. The refusals name their place (Detail): ErrDenied for a catalogue
// without the dataset version, ErrUnsupported for a report that its dataset no longer fits, ErrInvalid for the arguments.
func Plan(entry Entry, team bool, catalog []r.Dataset, arguments []Argument, at time.Time) (r.QuerySpec, r.ReportRun, error) {
	d := entry.Report
	set, exact, _ := Held(catalog, d.Binding.Dataset)
	if !exact {
		return r.QuerySpec{}, r.ReportRun{}, Refuse(r.ErrDenied, ReasonDatasetAbsent, "binding")
	}
	if e := Check(d, set); e != nil {
		// The report was accepted against this version of the dataset, which has changed since: the report's fault and not the reader's.
		if detail, ok := DetailOf(e); ok {
			e = Refuse(r.ErrUnsupported, detail.Reason, detail.Entry)
		}
		return r.QuerySpec{}, r.ReportRun{}, e
	}
	q, resolved, e := Resolve(d, set, arguments, at)
	if e != nil {
		return r.QuerySpec{}, r.ReportRun{}, e
	}
	run := r.ReportRun{ID: entry.ID, Version: entry.Version, Name: d.Name}
	if team {
		run.Space = r.ReportTeamSpace
	}
	for _, a := range resolved {
		run.Parameters = append(run.Parameters, r.ReportParameter{ID: a.ID, Label: d.label(a.ID), Values: a.Values})
	}
	return q, run, nil
}

func (d Document) label(parameter string) string {
	if i := slices.IndexFunc(d.Parameters, func(p Parameter) bool { return p.ID == parameter }); i >= 0 {
		return d.Parameters[i].Label
	}
	return ""
}

// Offers says whether a run of the report can be had as a file of the format: it lists the format, which only a report with a table or a summary
// does (ErrUnsupported otherwise).
func (d Document) Offers(format string) error {
	if !slices.Contains(d.Formats, format) {
		return Refuse(r.ErrUnsupported, ReasonFormat, "export_formats")
	}
	return nil
}

// FileOf is the report's summaries and its table as the presentation of a file in the format.
func FileOf(d Document, format string) (r.Presentation, error) {
	if e := d.Offers(format); e != nil {
		return r.Presentation{}, e
	}
	var p r.Presentation
	if table, ok := d.Layout(); ok {
		p = layouts.Presentation(table, "", 0)
	}
	if p.Title == "" {
		p.Title = d.Name
	}
	for _, v := range d.Presentations {
		if v.Summary != nil {
			p.Summaries = append(p.Summaries, v.Summary.Presented(v.Label))
		}
	}
	return p, nil
}

// Scheduled is where the scheduler finds the reports it runs (S28-E, ADR 0031 decision 5): reporting.ReportSource over a store and the
// catalogues of the service.
type Scheduled struct {
	Store   Store
	Catalog func(ctx context.Context, p r.Principal, integration string) ([]r.Dataset, error)
}

// refused gives a refusal of the report itself the code its run ends with, and leaves every other error (the reader's rights, an outage) as
// it is.
func refused(e error) error {
	if errors.Is(e, r.ErrNotFound) {
		return &r.ReportRefusal{Code: r.ReportWithdrawnCode, Err: e}
	}
	detail, ok := DetailOf(e)
	if !ok || errors.Is(e, r.ErrDenied) {
		return e
	}
	switch detail.Reason {
	case ReasonRequired, ReasonUnknown, ReasonValue:
		return &r.ReportRefusal{Code: r.ReportParametersCode, Err: e}
	case ReasonFormat:
		return &r.ReportRefusal{Code: r.ReportFormatCode, Err: e}
	}
	return &r.ReportRefusal{Code: r.ReportUnfitCode, Err: e}
}

// Plan implements reporting.ReportSource: of a shared report the version published now, of one's own the latest, as a run by hand takes.
func (s Scheduled) Plan(ctx context.Context, p r.Principal, of r.ScheduledReport, format string, at time.Time) (r.ReportPlan, error) {
	none := func(e error) (r.ReportPlan, error) { return r.ReportPlan{}, refused(e) }
	team := of.Space == r.ReportTeamSpace
	var entry Entry
	var e error
	if team {
		entry, e = s.Store.PublishedReport(ctx, r.TeamOf(p.Identity), of.ID)
	} else {
		entry, e = s.Store.Report(ctx, p.Identity, of.ID, 0)
	}
	if e != nil {
		return none(e)
	}
	if format != "" {
		if e = entry.Report.Offers(format); e != nil {
			return none(e)
		}
	}
	catalog, e := s.Catalog(ctx, p, entry.Report.Binding.Integration)
	if e != nil {
		return none(e)
	}
	arguments := make([]Argument, 0, len(of.Parameters))
	for _, a := range of.Parameters {
		arguments = append(arguments, Argument{ID: a.ID, Values: a.Values, Relative: a.Relative})
	}
	q, run, e := Plan(entry, team, catalog, arguments, at)
	if e != nil {
		return none(e)
	}
	named := *of.Clone()
	named.Name = entry.Report.Name
	for i := range named.Parameters {
		named.Parameters[i].Label = entry.Report.label(named.Parameters[i].ID)
	}
	return r.ReportPlan{Query: q, Run: run, Report: named}, nil
}

// File implements reporting.ReportSource: the table of the version that was run, whatever is published now.
func (s Scheduled) File(ctx context.Context, p r.Principal, run r.ReportRun, format string) (r.Presentation, error) {
	owner := p.Identity
	if run.Space == r.ReportTeamSpace {
		owner = r.TeamOf(owner)
	}
	entry, e := s.Store.Report(ctx, owner, run.ID, run.Version)
	if e != nil {
		return r.Presentation{}, refused(e)
	}
	file, e := FileOf(entry.Report, format)
	if e != nil {
		return r.Presentation{}, refused(e)
	}
	return file, nil
}
