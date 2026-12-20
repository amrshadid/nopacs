// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/master"
)

// Where a masked key's send job may go. A masked key (one never answered a
// value that is not in its archived, de-identified form, PS3.15 E.1) may
// make a send job only to a sender a person listed for it in the tenant's
// mask.send-to, and never to one marked AllowIdentified, which would move
// instances archived as received the key may not read. A job outlives the
// state it was made in, so the rule is asked again while the job sends,
// never only when it is made: a sender taken off the list, or marked, after
// the job was queued stops it (JobReasonMaskedSender).

// MaskedRefusal is why a masked key's send job may not send to a sender;
// its text is what the server's audit entry records.
type MaskedRefusal string

// The refusals of MaskedSendRefusal.
const (
	// MaskedNotListed is a sender the tenant's mask.send-to does not list.
	MaskedNotListed MaskedRefusal = "not_listed"
	// MaskedAllowIdentified is a listed sender marked AllowIdentified.
	MaskedAllowIdentified MaskedRefusal = "allow_identified"
)

// JobReasonMaskedSender is the reason of a masked key's send job the
// server stopped because its sender is no longer one the key may send to:
// taken off the tenant's mask.send-to, or marked AllowIdentified, after the
// job was made. It names the rule, never a value.
const JobReasonMaskedSender = "canceled: its sender is no longer one a masked key may send to"

// MaskedJob reports whether the change whose audit entry is audit is a
// masked key's, so the job it makes is (Job.Masked).
func MaskedJob(audit master.AuditEntry) bool { return audit.MaskedCaller() }

// MaskedSendRefusal returns why a send job a masked key made may not send
// to s, given the senders the tenant's mask.send-to lists now, and true;
// "" and false when it may. Not listed is told first: the list is the
// person's choice, and the mark only narrows it.
func MaskedSendRefusal(s Sender, listed []string) (MaskedRefusal, bool) {
	switch {
	case !slices.Contains(listed, s.Name):
		return MaskedNotListed, true
	case s.AllowIdentified:
		return MaskedAllowIdentified, true
	}
	return "", false
}
