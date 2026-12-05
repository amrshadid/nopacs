// SPDX-License-Identifier: Apache-2.0

package checkedread

import (
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
)

// WrapStores makes s wrap each storage it opens with wrap, so a test can
// make one misbehave.
func WrapStores(s *Stores, wrap func(name string, st blob.Store) blob.Store) { s.seams.wrap = wrap }

// UseReplicas makes s ask r, rather than its pipeline, of the replicas.
func UseReplicas(s *Stores, r Replicas) { s.replicas = r }

// UseRecalls makes s ask r, rather than its pipeline, of the recalls.
func UseRecalls(s *Stores, r Recalls) { s.recalls = r }

// CountsClock makes c read the time of its warnings' limit from now.
func CountsClock(c *Counts, now func() time.Time) { c.seams.now = now }

// SettleConfirms waits for the confirms of reads' damage that c runs now
// to end, without ending them as Stop does.
func SettleConfirms(c *Counts) { c.running.Wait() }

// HoldConfirms fills c's confirms with others under way, as MaxConfirms
// reads of other objects confirming at once would, and returns their end.
func HoldConfirms(c *Counts) func() {
	var ends []func()
	for i := range MaxConfirms {
		if _, end, ok := c.beginConfirm("held", "held/"+strconv.Itoa(i)); ok {
			ends = append(ends, end)
		}
	}
	return func() {
		for _, end := range ends {
			end()
		}
	}
}
