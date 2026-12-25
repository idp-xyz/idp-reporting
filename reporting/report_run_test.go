package reporting_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	r "idp.local/reporting/reporting"
)

func reportRun() r.ReportRun {
	return r.ReportRun{ID: strings.Repeat("ab", 16), Version: 3, Space: "team", Name: "应收账龄", Parameters: []r.ReportParameter{{ID: "company", Label: "公司", Values: []string{"company_demo"}}}}
}

// S28-B: the job of a run says which report it is a run of; its snapshot and its export say it too; retention keeps which report it was and not
// what it was run with; and a job without a report is encoded and hashed as it always was.
func TestARunIsProvenanceOfItsJobItsSnapshotAndItsExport(t *testing.T) {
	ctx := context.Background()
	v := newIssueEnv(t, envOpts{})
	q, run := snapshotQuery2(), reportRun()
	j, e := v.s.SubmitReportRun(ctx, v.p, q, run, "run")
	if e != nil || !reflect.DeepEqual(*j.Report, run) {
		t.Fatalf("%+v %v", j, e)
	}
	// The run is the caller's to change afterwards; the job's word is not.
	run.Parameters[0].Values[0] = "changed"
	run = reportRun()
	stored := v.stored(j.ID)
	if !reflect.DeepEqual(*stored.Report, run) || r.ValidateAdmission(stored) != nil {
		t.Fatalf("%+v", stored.Report)
	}
	if _, e = v.s.SubmitSnapshot(ctx, v.p, q, "run"); !errors.Is(e, r.ErrConflict) {
		t.Fatal("the key of a run names a plain snapshot", e)
	}
	other := reportRun()
	other.Version = 4
	if _, e = v.s.SubmitReportRun(ctx, v.p, q, other, "run"); !errors.Is(e, r.ErrConflict) {
		t.Fatal("the key of a run names a run of another version", e)
	}
	if r.SnapshotRequestHash(q, nil) != r.Digest(r.Normalize(q)) {
		t.Fatal("the hash of a snapshot job without a report changed")
	}
	if ok, e := v.run(); !ok || e != nil {
		t.Fatal(ok, e)
	}
	done := v.job(j.ID)
	snap, e := v.s.AuthorizedSnapshot(ctx, v.p, done.SnapshotID)
	if e != nil || !reflect.DeepEqual(*snap.Report, run) {
		t.Fatalf("%+v %v", snap.Report, e)
	}
	table := r.Presentation{Title: "应收账龄", Columns: []r.PresentedColumn{{ID: snap.Result.Columns[0].ID, Align: "left"}}}
	for name, c := range map[string]struct {
		snapshot string
		options  r.ExportOptions
		want     error
	}{
		"a presentation that names nothing": {done.SnapshotID, r.ExportOptions{Presentation: &table}, r.ErrInvalid},
		"a report's without a table":        {done.SnapshotID, r.ExportOptions{OfReport: true}, r.ErrInvalid},
		"a snapshot that is no run":         {v.snapshot, r.ExportOptions{Presentation: &table, OfReport: true}, r.ErrUnsupported},
	} {
		if _, e := v.s.SubmitExportWith(ctx, v.p, c.snapshot, c.options, "bad"); !errors.Is(e, c.want) {
			t.Errorf("%s: %v", name, e)
		}
	}
	named := table
	named.LayoutID, named.LayoutVersion = strings.Repeat("cd", 16), 1
	if _, e := v.s.SubmitExportWith(ctx, v.p, done.SnapshotID, r.ExportOptions{Presentation: &named, OfReport: true}, "bad"); !errors.Is(e, r.ErrInvalid) {
		t.Error("a report's table that names a layout:", e)
	}
	x, e := v.s.SubmitExportWith(ctx, v.p, done.SnapshotID, r.ExportOptions{Presentation: &table, OfReport: true}, "export")
	if e != nil || !reflect.DeepEqual(*x.Report, run) || x.Layout != nil {
		t.Fatalf("%+v %v", x, e)
	}
	for _, id := range []string{j.ID, x.ID} {
		job := v.stored(id)
		job.State, job.Generation, job.ArtifactID = "queued", 0, ""
		if job.Kind == "snapshot" {
			job.SnapshotID = ""
		}
		reduced := r.ReduceJob(job)
		if reduced.Report == nil || reduced.Report.Parameters != nil || reduced.Report.Name != "应收账龄" || job.Report.Parameters == nil {
			t.Fatalf("%s reduced: %+v", job.Kind, reduced.Report)
		}
		if e := r.ValidateReduced(reduced); e != nil {
			t.Fatal(job.Kind, e)
		}
		kept := reduced
		kept.Report = job.Report
		if e := r.ValidateReduced(kept); !errors.Is(e, r.ErrInvalid) {
			t.Fatal(job.Kind, "the parameters outlive the query", e)
		}
		for what, change := range map[string]func(*r.ReportRun){
			"another version": func(v *r.ReportRun) { v.Version++ },
			"no name":         func(v *r.ReportRun) { v.Name = "" },
			"another space":   func(v *r.ReportRun) { v.Space = "mine" },
			"no id":           func(v *r.ReportRun) { v.ID = "" },
			"no value":        func(v *r.ReportRun) { v.Parameters[0].Values = nil },
		} {
			bad := job
			bad.Report = job.Report.Clone()
			change(bad.Report)
			if e := r.ValidateAdmission(bad); !errors.Is(e, r.ErrInvalid) {
				t.Errorf("%s with %s was admitted: %v", job.Kind, what, e)
			}
		}
	}
	issue := v.stored(v.submit(1, "issue").ID)
	issue.Report = &run
	if e := r.ValidateAdmission(issue); !errors.Is(e, r.ErrInvalid) {
		t.Error("an issue job names a report:", e)
	}
	for _, bad := range []r.ReportRun{{}, {ID: strings.Repeat("ab", 16), Version: 0, Name: "x"}} {
		if _, e := v.s.SubmitReportRun(ctx, v.p, q, bad, "bad"); !errors.Is(e, r.ErrInvalid) {
			t.Errorf("%+v: %v", bad, e)
		}
	}
}
