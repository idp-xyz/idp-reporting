package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"idp.local/reporting/adapters/direct"
	"idp.local/reporting/identity/accessjwt"
	r "idp.local/reporting/reporting"
)

// The direct sources in the server (S31-A, docs/ADR_0032_DIRECT_SOURCES.md, docs/S31A_SCOPE.md): what the platform gives each, the check of
// their accounts, and the loop that empties their expired reads.

// directConnection is a connection whose adapter is a direct source.
type directConnection struct {
	tenant, integration, sourceTenant string
	source                            *direct.Source
}

func directOf(connections []r.Connection) []directConnection {
	var out []directConnection
	for _, c := range connections {
		if s, ok := c.Adapter.(*direct.Source); ok {
			out = append(out, directConnection{c.Tenant, c.Integration, c.SourceTenant, s})
		}
	}
	return out
}

// rightsOf reads a person's companies from the bindings in force.
func rightsOf(v *accessjwt.Verifier) func(r.Owner) (direct.Rights, bool) {
	return func(o r.Owner) (direct.Rights, bool) {
		list, ok := v.Companies(o.Identity, o.Integration)
		if !ok {
			return direct.Rights{}, false
		}
		if slices.Contains(list, accessjwt.EveryCompany) {
			return direct.Rights{All: true}, true
		}
		return direct.Rights{Companies: list}, true
	}
}

const (
	accountCheckTimeout = 10 * time.Second
	clearInterval       = time.Minute
)

// connectDirect gives every direct source its platform and asks each database whether the account can only read. An account that can write
// refuses the start. A database that does not answer does not: the platform's other products go on without it, and the account is asked
// about before anything is read of it.
func (s *Server) connectDirect(ctx context.Context, v *accessjwt.Verifier, issuer string, quotas r.Quotas) error {
	s.direct = directOf(s.connections)
	for _, c := range s.direct {
		p := direct.Platform{SourceTenant: c.sourceTenant, Reads: s.store, Rights: rightsOf(v), Datasets: direct.StoredDatasets(s.store, issuer), Now: s.now, Report: s.directFailed, StoredRows: quotas.StoredRows,
			Shelf: direct.Shelf{Store: s.store, Space: r.Owner{Identity: r.TeamOf(r.Identity{Tenant: c.tenant, Issuer: issuer}), Integration: c.integration}}}
		if err := c.source.UsePlatform(p); err != nil {
			return fmt.Errorf("the direct connection of integration %q cannot be composed", c.integration)
		}
	}
	for i, err := range checkAccounts(ctx, s.direct) {
		c := s.direct[i]
		if errors.Is(err, direct.ErrWritable) {
			return fmt.Errorf("the account of the direct connection of integration %q must only read: %s", c.integration, accountText(err))
		}
		if err != nil {
			s.log.warn("direct_source", map[string]any{"integration": c.integration, "outcome": "unchecked", "code": direct.CodeUnavailable})
			continue
		}
		if n := len(c.source.Requests()); n > 0 { // an API: there is no account whose rights could be asked
			s.log.info("direct_source", map[string]any{"integration": c.integration, "outcome": "requests", "requests": n})
			continue
		}
		if c.source.Files() {
			s.log.info("direct_source", map[string]any{"integration": c.integration, "outcome": "files"})
			continue
		}
		s.log.info("direct_source", map[string]any{"integration": c.integration, "outcome": "read_only"})
	}
	return nil
}

func accountText(err error) string {
	var a *direct.AccountError
	if errors.As(err, &a) {
		return a.Why
	}
	return "it can write"
}

// checkAccounts asks every database at once, each within its own time.
func checkAccounts(ctx context.Context, list []directConnection) []error {
	out := make([]error, len(list))
	var wg sync.WaitGroup
	for i, c := range list {
		wg.Go(func() {
			asked, cancel := context.WithTimeout(ctx, accountCheckTimeout)
			defer cancel()
			out[i] = c.source.Check(asked)
		})
	}
	wg.Wait()
	return out
}

// directFailed is the line of a read that failed on the definition or the data: names and a code. The reader is told less.
func (s *Server) directFailed(f direct.Failure) {
	s.log.warn("direct_read_failed", map[string]any{"integration": f.Integration, "dataset": f.Dataset.ID, "version": f.Dataset.Version, "code": f.Code, "column": f.Column})
}

// clearLoop empties the expired reads once a minute, on every server: what the platform keeps of a direct read ends with it. The rows, by
// then without data, wait for the sweep, because the application role never deletes.
func (s *Server) clearLoop() {
	defer s.workers.Done()
	tick, stop := s.opts.clearTick(clearInterval)
	defer stop()
	for {
		select {
		case <-s.loopCtx.Done():
			return
		case <-tick:
			s.busy.Add(1)
			n, err := s.store.ClearReads(s.workCtx)
			s.busy.Add(-1)
			switch {
			case err != nil && !errors.Is(err, context.Canceled):
				s.log.warn("direct_reads_clear_failed", map[string]any{"code": codeOf(err)})
			case n > 0:
				s.log.info("direct_reads_cleared", map[string]any{"reads": n})
			}
		}
	}
}

// tryRequests sends each request of an API connection once, for today in UTC and every company, and answers how many did not do.
func tryRequests(ctx context.Context, c directConnection, out io.Writer) int {
	fmt.Fprintf(out, "%s: an api; what its key may do cannot be asked, the platform sends the configured requests and no other\n", c.integration)
	wrong, day := 0, time.Now().UTC().Format(time.DateOnly)
	for _, name := range c.source.Requests() {
		asked, cancel := context.WithTimeout(ctx, accountCheckTimeout)
		n, err := c.source.TryRequest(asked, name, day)
		cancel()
		code, column := direct.CodeOf(err)
		if column != "" {
			code += ", column " + column
		}
		switch {
		case err == nil:
			fmt.Fprintf(out, "%s: request %s: %d row(s) for %s, each as declared\n", c.integration, name, n, day)
		case errors.Is(err, direct.ErrTooLarge):
			// Not wrong by itself: it was asked for every company at once.
			fmt.Fprintf(out, "%s: request %s: %s for %s and every company; a read must be narrower\n", c.integration, name, code, day)
		default:
			wrong++
			fmt.Fprintf(out, "%s: request %s: %s\n", c.integration, name, code)
		}
	}
	return wrong
}

// CheckConnections asks the database of every direct connection whether its account can only read, sends the requests of an API once, and
// holds each dataset of the connection's file to the source as it is now. PHI is asked what it prints for each tenant of the phi section
// (L2). It prints names and codes, never a value, and returns an error
// when anything is wrong.
func CheckConnections(ctx context.Context, cfg Config, reg Registry, getenv func(string) string, out io.Writer) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	connections, closers, err := buildAdapters(&cfg, reg, getenv)
	if err != nil {
		return err
	}
	defer closeAll(closers)
	wrong := 0
	if cfg.PHI != nil {
		if wrong, err = checkPHI(ctx, cfg.PHI, getenv, out); err != nil {
			return err
		}
	}
	list := directOf(connections)
	if len(list) == 0 {
		fmt.Fprintln(out, "no direct connection is configured")
	}
	for i, err := range checkAccounts(ctx, list) {
		c := list[i]
		switch {
		case errors.Is(err, direct.ErrWritable):
			wrong++
			fmt.Fprintf(out, "%s: refused, the account must only read: %s\n", c.integration, accountText(err))
			continue
		case err != nil:
			wrong++
			fmt.Fprintf(out, "%s: the database cannot be asked (host, port, account, password or certificate; its own text is not shown)\n", c.integration)
			continue
		}
		if c.source.Files() {
			fmt.Fprintf(out, "%s: files that people keep in the platform; there is nothing outside it to ask\n", c.integration)
			continue
		}
		if len(c.source.Requests()) > 0 {
			wrong += tryRequests(ctx, c, out)
		} else {
			fmt.Fprintf(out, "%s: the account only reads\n", c.integration)
		}
		for _, d := range c.source.FileDatasets() {
			asked, cancel := context.WithTimeout(ctx, accountCheckTimeout)
			problems, err := c.source.Fit(asked, d.Definition)
			cancel()
			if err != nil {
				wrong++
				fmt.Fprintf(out, "%s: %s@%s: the source cannot be asked about it\n", c.integration, d.Definition.ID, d.Version)
				continue
			}
			for _, p := range problems {
				wrong++
				fmt.Fprintf(out, "%s: %s@%s: %s\n", c.integration, d.Definition.ID, d.Version, p.Error())
			}
			if len(problems) == 0 {
				fmt.Fprintf(out, "%s: %s@%s fits\n", c.integration, d.Definition.ID, d.Version)
			}
		}
	}
	if wrong > 0 {
		return fmt.Errorf("%d problem(s) found", wrong)
	}
	return nil
}
