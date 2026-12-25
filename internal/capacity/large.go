package capacity

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"runtime/debug"
	"slices"
	"sync/atomic"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/export/xlsx"
	"idp.local/reporting/internal/fixturedb"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/postgres"
)

// Large measures results of more than a thousand rows (S29, ADR 0033) through the real service on the fixture database: how long the read, a
// page of it, the workbook and its download take, how much memory the platform needs beside what the source holds, and what stays in the
// database. The rows are contractsim.Lines': seven columns. What it makes is removed.
func Large(ctx context.Context, cfg Config, sizes []int) error {
	cfg.DSN = noParallel(cfg.DSN)
	admin, err := fixturedb.OpenSized(ctx, cfg.DSN, 8, "reporting_test_s01")
	if err != nil {
		return err
	}
	defer admin.Close()
	if port, err := dsnPort(cfg.DSN); err != nil || port == 55432 {
		return fmt.Errorf("refusing this DSN")
	}
	store, err := postgres.Open(ctx, cfg.DSN, true)
	if err != nil {
		return err
	}
	defer store.Close()
	hostLines(ctx, admin, cfg.Out)
	fmt.Fprintln(cfg.Out, "| Rows | read and store | memory | a page: p50 / p95 | a summary: p50 / p95 | memory | four of up to 651 groups: p50 / p95 | memory | workbook | memory | file | sent in | rows in the database | file in the database |\n|---|---|---|---|---|---|---|---|---|---|---|---|---|---|")
	for _, n := range sizes {
		if err := largeCase(ctx, store, n, cfg.Out, func(sql string, into ...any) error {
			return admin.QueryRow(ctx, sql).Scan(into...)
		}); err != nil {
			return err
		}
		if _, err := admin.Exec(ctx, "DELETE FROM reporting_s01.asset_parts WHERE subject='large'"); err != nil {
			return err
		}
		for _, table := range []string{"assets", "jobs"} {
			if _, err := admin.Exec(ctx, "DELETE FROM reporting_s01."+table+" WHERE subject='large'"); err != nil {
				return err
			}
		}
	}
	return nil
}

// using runs what is measured and answers how long it took and the most heap in use meanwhile, beyond what was in use before.
func using(work func() error) (time.Duration, uint64, error) {
	debug.FreeOSMemory()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	var most atomic.Uint64
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			var now runtime.MemStats
			runtime.ReadMemStats(&now)
			most.Store(max(most.Load(), now.HeapInuse))
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	start := time.Now()
	err := work()
	took := time.Since(start)
	close(stop)
	<-stopped
	return took, max(most.Load(), before.HeapInuse) - before.HeapInuse, err
}

func largeCase(ctx context.Context, store *postgres.Store, rows int, w io.Writer, scan func(string, ...any) error) error {
	source := contractsim.Lines(rows, rows)
	p := contractsim.DemoPrincipal()
	p.Subject, p.Integrations = "large", []string{contractsim.LinesIntegration}
	source.Grant(contractsim.DemoOwner(p, contractsim.LinesIntegration), contractsim.LinesGrant())
	s, err := r.NewService(r.Config{Repository: store, Connections: []r.Connection{{Tenant: p.Tenant, Integration: contractsim.LinesIntegration, SourceTenant: "tenant_a", Adapter: source}}, CursorKey: []byte("01234567890123456789012345678901"), Writer: xlsx.Writer{}})
	if err != nil {
		return err
	}
	q := contractsim.LinesQuery()
	// The source makes its rows when it is first asked; a preview is not what is measured.
	if _, err = s.Query(ctx, p, q); err != nil {
		return err
	}
	run := func(j r.JobView, err error) (r.JobView, error) {
		if err != nil {
			return j, err
		}
		if _, err = s.RunOne(ctx); err != nil {
			return j, err
		}
		if j, err = s.Job(ctx, p, j.ID); err == nil && j.State != "succeeded" {
			err = fmt.Errorf("the job ended %s %s", j.State, j.ErrorCode)
		}
		return j, err
	}
	var snapshot, export r.JobView
	reading, readingHeap, err := using(func() (e error) {
		snapshot, e = run(s.SubmitSnapshot(ctx, p, q, r.NewID()))
		return e
	})
	if err != nil {
		return err
	}
	pages := make([]time.Duration, 300)
	for i := range pages {
		start := time.Now()
		page, err := s.RowsFrom(ctx, p, snapshot.SnapshotID, 100, i*7919%(rows-100))
		if err != nil || len(page.Rows) != 100 {
			return fmt.Errorf("a page: %d rows, %w", len(page.Rows), err)
		}
		pages[i] = time.Since(start)
	}
	slices.Sort(pages)
	services := r.Summary{Rows: []r.GroupBy{{Field: "line.service_code"}}, Across: &r.GroupBy{Field: "line.booked_on", By: r.PeriodWeek}, Metrics: []string{"line.pieces", "line.weight_kg", "line.charge"}}
	days := services
	days.Rows, days.Across = []r.GroupBy{{Field: "line.booked_on"}, {Field: "line.destination_country"}, {Field: "line.service_code"}}, nil
	countries := services
	countries.Rows = []r.GroupBy{{Field: "line.destination_country"}}
	top := services
	top.Rows, top.Across, top.Top = []r.GroupBy{{Field: "line.booked_on"}}, nil, 10
	one, oneHeap, err := summaries(ctx, s, p, snapshot.SnapshotID, rows, services)
	if err != nil {
		return err
	}
	four, fourHeap, err := summaries(ctx, s, p, snapshot.SnapshotID, rows, services, days, countries, top)
	if err != nil {
		return err
	}
	writing, writingHeap, err := using(func() (e error) {
		export, e = run(s.SubmitExport(ctx, p, snapshot.SnapshotID, r.NewID()))
		return e
	})
	if err != nil {
		return err
	}
	file, err := s.Download(ctx, p, export.ArtifactID)
	if err != nil {
		return err
	}
	start, sent := time.Now(), 0
	for part, err := range s.ArtifactContent(ctx, p, file) {
		if err != nil {
			return err
		}
		sent += len(part)
	}
	sending := time.Since(start)
	if sent != file.Size {
		return fmt.Errorf("%d bytes were sent of %d", sent, file.Size)
	}
	var kept, filed int64
	if err = scan(`SELECT coalesce(sum(pg_column_size(p.*)) FILTER (WHERE kind='snapshot'),0), coalesce(sum(pg_column_size(p.*)) FILTER (WHERE kind='artifact'),0) FROM reporting_s01.asset_parts p WHERE subject='large'`, &kept, &filed); err != nil {
		return err
	}
	mb := func(n uint64) string { return fmt.Sprintf("%.0f MB", float64(n)/1e6) }
	fmt.Fprintf(w, "| %d | %.1f s | %s | %s / %s ms | %s / %s ms | %s | %s / %s ms | %s | %.1f s | %s | %s | %.2f s | %s | %s |\n", rows, reading.Seconds(), mb(readingHeap), ms(pages[150]), ms(pages[285]), ms(one[20]), ms(one[38]), mb(oneHeap), ms(four[20]), ms(four[38]), mb(fourHeap), writing.Seconds(), mb(writingHeap), mb(uint64(file.Size)), sending.Seconds(), mb(uint64(kept)), mb(uint64(filed)))
	return nil
}

// summaries asks for the same summaries forty times, one request after the other (S30-A), and answers how long each took, the shortest first.
func summaries(ctx context.Context, s *r.Service, p r.Principal, snapshot string, rows int, asked ...r.Summary) ([]time.Duration, uint64, error) {
	took := make([]time.Duration, 40)
	_, heap, err := using(func() error {
		for i := range took {
			start := time.Now()
			got, err := s.Summaries(ctx, p, snapshot, asked)
			if err != nil {
				return err
			}
			for _, v := range got {
				if v.Rows != rows {
					return fmt.Errorf("a summary of %d rows of %d", v.Rows, rows)
				}
			}
			took[i] = time.Since(start)
		}
		return nil
	})
	slices.Sort(took)
	return took, heap, err
}
