// SPDX-License-Identifier: Apache-2.0

package commitment

import "time"

// SetPoll sets how often a request held on its association is decided
// again.
func SetPoll(s *Service, d time.Duration) { s.seams.poll = d }

// WaitFollows waits for every request followed after its N-ACTION's answer
// without stopping the service.
func WaitFollows(s *Service) { s.following.Wait() }
