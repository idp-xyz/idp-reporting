package reporting

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
)

const (
	// summariesAtOnce is how many requests may sum up a large result at a time in one server, each with summaryReaders parts in hand.
	summariesAtOnce = 2
	summaryReaders  = 4
)

// Summaries sums up the caller's snapshot, small or large, in every way asked for (ADR 0036). The checks are those of a page of its rows, and
// for a large result, which takes a while, the source is asked once more before anything is told.
func (s *Service) Summaries(ctx context.Context, p Principal, id string, asked []Summary) ([]SummaryResult, error) {
	release, e := s.admitRead(p)
	if e != nil {
		return nil, e
	}
	defer release()
	snap, e := s.frozen(ctx, p, id)
	if e != nil {
		return nil, e
	}
	sum, e := NewSummarizer(snap.Query, snap.Result, asked)
	if e != nil {
		return nil, e
	}
	if !snap.Result.Large() {
		if e = sum.Add(snap.Result.Rows); e != nil {
			return nil, e
		}
		return sum.Results(SummaryAnswer)
	}
	ctx, cancel := context.WithTimeout(ctx, WorkTimeout)
	defer cancel()
	select {
	case s.summing <- struct{}{}:
		defer func() { <-s.summing }()
	case <-ctx.Done():
		return nil, ErrBudget
	}
	if e = s.addParts(ctx, p.Identity, snap, sum); e != nil {
		return nil, e
	}
	out, e := sum.Results(SummaryAnswer)
	if e != nil {
		return nil, e
	}
	if e = s.currentScope(ctx, snap.Owner, snap.Query, snap.Prepared); e != nil {
		return nil, e
	}
	return out, nil
}

// addParts adds the rows of a large snapshot, some parts at a time side by side: which one has which row does not matter to a sum.
func (s *Service) addParts(ctx context.Context, i Identity, snap Snapshot, sum *Summarizer) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	readers := min(summaryReaders, runtime.GOMAXPROCS(0), len(snap.Result.Parts))
	sums := make([]*Summarizer, readers)
	var next atomic.Int64
	var wait sync.WaitGroup
	for n := range sums {
		sums[n] = sum.Another()
		wait.Go(func() {
			for ctx.Err() == nil {
				part := int(next.Add(1)) - 1
				if part >= len(snap.Result.Parts) {
					return
				}
				rows, e := s.part(ctx, i, snap, part)
				if e == nil {
					e = sums[n].Add(rows)
				}
				if e != nil {
					cancel(e)
					return
				}
			}
		})
	}
	wait.Wait()
	if ctx.Err() != nil {
		if e := context.Cause(ctx); e != context.DeadlineExceeded && e != context.Canceled {
			return e
		}
		return ErrBudget
	}
	for _, some := range sums {
		if e := sum.Merge(some); e != nil {
			return e
		}
	}
	return nil
}
