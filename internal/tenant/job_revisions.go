// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"

	"github.com/amrshadid/nopacs/internal/master"
)

// MinReplacedRevision is the lowest revision of a replaced instance:
// revision 1 is the instance as first archived, and only a replaced
// instance has a later one.
const MinReplacedRevision = 2

// JobRevision is the revision of an instance that a send job's unit sent.
type JobRevision struct {
	// SOPInstanceUID is the instance, as the tenant archives it.
	SOPInstanceUID string
	// Revision is the revision the send carried: MinReplacedRevision or
	// later, or 1 for an instance ever corrected (EverCorrected).
	Revision int
}

// JobRevisions is what a tenant's database keeps of the revision each send
// of a job carried, for the instances a correction ever replaced: the job's
// counts say only that an instance was answered, never which of its
// revisions the peer was given.
type JobRevisions interface {
	// ListJobRevisions returns a page of the replaced instances the job
	// sent at a replaced revision (MinReplacedRevision or later), in order
	// of series and SOP Instance UID: each with the revision its send
	// carried. An instance never replaced, or sent at its first revision, is
	// not listed. A job not there is NotFound.
	ListJobRevisions(ctx context.Context, id string, page master.Page) ([]JobRevision, string, error)
	// ListSentRevisions returns a page of every revision the job recorded
	// as sent, as ListJobRevisions does, with the first revision of an
	// instance ever corrected among them: an edit undone puts revision 1
	// back, and a later send of it is told apart from one of the edited
	// copy only by this record. A job not there is NotFound.
	ListSentRevisions(ctx context.Context, id string, page master.Page) ([]JobRevision, string, error)
}

// validateRevisions returns an Invalid error unless the revisions the
// write names are those of instances it counts as answered: at most as many
// as it counts sent or warned, each a valid UID past the cursor and no
// later than the new one (or one of settled), with a revision of 1 or
// later. A store keeps a first revision only for an instance ever
// corrected (EverCorrected), so a write may name the revision of every
// instance it counts sent and the record still grows only by those.
func (p JobProgress) validateRevisions(settled map[string]bool) error {
	if len(p.Revisions) > int(p.Sent+p.Warned) {
		return invalid("a progress write names the revision of an instance it counts as sent, once")
	}
	for u, rev := range p.Revisions {
		if err := ValidateInstanceUID(u); err != nil {
			return err
		}
		if rev < 1 {
			return invalid("a progress write records a revision of 1 or later")
		}
		if !settled[u] && (u <= p.From || u > p.To) {
			return invalid("a revision is of an instance the progress write moves the cursor past, or settles")
		}
	}
	return nil
}
