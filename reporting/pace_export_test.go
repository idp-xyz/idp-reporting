package reporting

import "time"

// SetPace makes a test's large jobs stall and renew by other times than WorkTimeout and renewEvery.
func (s *Service) SetPace(stall, renew time.Duration) { s.stall, s.renew = stall, renew }
