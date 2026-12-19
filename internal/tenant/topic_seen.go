// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"strconv"
)

// MaxSeenIDs bounds how many ids one SeenByMasked call reads: a page of a
// tenant's event feed (MaxEventPage) with a row per event is judged in one
// call, and one of events that name several (a study moved) in a few.
const MaxSeenIDs = MaxEventPage

// MaskedSeen tells which of the catalog's rows a masked key may see, many
// rows at once, so a stream of events that names rows (a change of topics
// by search writes one event per row) is judged a page at a time rather
// than a read per event.
type MaskedSeen interface {
	// SeenByMasked returns the ids, of those given (stable ids of
	// patients, studies and series, mixed, at most MaxSeenIDs), whose row
	// the catalog holds now and a masked caller may see, each mapped to
	// true: the rule a masked caller's topics follow (Topics), by which a
	// series or a study archived as received is hidden, and a patient none
	// of whose studies is seen. An id the catalog does not hold, and one
	// of a row hidden, is absent; a text that is not an id is Invalid.
	SeenByMasked(ctx context.Context, ids []string) (map[string]bool, error)
}

// ValidateSeenIDs returns an Invalid error unless ids holds 1 to
// MaxSeenIDs texts, each a stable id of a patient, a study or a series.
func ValidateSeenIDs(ids []string) error {
	if len(ids) == 0 || len(ids) > MaxSeenIDs {
		return invalid("a read of the rows seen names 1 to " + strconv.Itoa(MaxSeenIDs) + " ids")
	}
	for _, id := range ids {
		if err := ValidateCatalogID("", id); err != nil {
			return err
		}
	}
	return nil
}
