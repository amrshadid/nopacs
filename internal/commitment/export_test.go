package commitment

import "time"

// SetPoll sets how often a request held on its association is decided
// again.
func SetPoll(s *Service, d time.Duration) { s.seams.poll = d }
