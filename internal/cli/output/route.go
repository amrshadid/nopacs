// SPDX-License-Identifier: Apache-2.0

package output

import (
	"fmt"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// DiscardSummary says in a sentence or more what a dry run's discard rules
// would have done with the studies' instances: how many of them they would
// have dropped, how many studies they would have dropped whole, and what
// cannot be known. It is empty for a version without discard rules.
func DiscardSummary(r *v1.DryRunRoutesResponse) string {
	if len(r.GetDiscardRules()) == 0 {
		return ""
	}
	if r.GetInstances() == 0 {
		return "No instance could be judged, so what the discard rules would drop is not known."
	}
	whole, unread := 0, 0
	for _, s := range r.GetStudies() {
		switch {
		case s.GetUnreadable() != "":
			unread++
		case s.GetInstances() > 0 && s.GetInstances() == s.GetDroppedInstances():
			whole++
		}
	}
	out := fmt.Sprintf("%d of %d instances would have been dropped, and %d of the studies whole.", r.GetDroppedInstances(), r.GetInstances(), whole)
	if n := r.GetUnknownInstances(); n > 0 {
		out += fmt.Sprintf(" For %d it cannot be known: the archive did not keep a value the rules read. A file that arrives with the value is judged by it.", n)
	}
	if unread > 0 {
		out += fmt.Sprintf(" Not judged: %d of the studies.", unread)
	}
	return out
}
