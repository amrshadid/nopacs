// SPDX-License-Identifier: Apache-2.0

package tenant

import "context"

// MaxCorrectedProbe is the most SOP Instance UIDs one EverCorrected call
// looks up.
const MaxCorrectedProbe = 1000

// EverCorrected is what a tenant's database keeps of the instances whose
// bytes a correction replaced (a replace, or an edit), for the tenant's
// life: written in the transaction that publishes the new revision, and
// kept when the correction is undone, when the old revision's bytes are
// purged and when the instance is deleted. An undone edit puts the first
// revision's file back under the same SOP Instance UID, so the stored
// file's revision alone no longer says whether a peer may hold another
// copy under that UID; this record does. It holds no bytes, only the SOP
// Instance UID, the correction that first replaced it and when.
type EverCorrected interface {
	// EverCorrected answers which of uids, 1 to MaxCorrectedProbe valid
	// SOP Instance UIDs, a correction ever replaced the bytes of: each such
	// UID maps to the id of the first correction that did, any other is not
	// in the map. A UID the tenant never held is not in it.
	EverCorrected(ctx context.Context, uids []string) (map[string]string, error)
}

// ValidateCorrectedProbe returns an Invalid error unless uids is 1 to
// MaxCorrectedProbe valid SOP Instance UIDs.
func ValidateCorrectedProbe(uids []string) error {
	if len(uids) < 1 || len(uids) > MaxCorrectedProbe {
		return invalid("an ever-corrected lookup names 1 to 1000 instances")
	}
	for _, u := range uids {
		if err := ValidateInstanceUID(u); err != nil {
			return err
		}
	}
	return nil
}
