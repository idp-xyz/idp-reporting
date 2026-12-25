package reporting

import (
	"context"
	"time"
)

// SetPace makes a test's large jobs stall and renew by other times than WorkTimeout and renewEvery.
func (s *Service) SetPace(stall, renew time.Duration) { s.stall, s.renew = stall, renew }

// Whole is whole: the snapshot with all of its rows, or the refusal of one with too many.
func (s *Service) Whole(ctx context.Context, i Identity, v Snapshot) (Snapshot, error) {
	return s.whole(ctx, i, v)
}
