// SPDX-License-Identifier: Apache-2.0

package tenant

// The receiver fields that set whether a result an application derived from
// an archived study joins that study (Receiver.JoinArchived), and what is
// done with one that cannot (Receiver.JoinUnknown).
const (
	FieldJoinArchived ReceiverField = "join_archived"
	FieldJoinUnknown  ReceiverField = "join_unknown"
)

// JoinUnknownMode is what a receiver that joins results to archived studies
// does with a file it cannot join.
type JoinUnknownMode string

// The modes.
const (
	// JoinUnknownRefuse answers the sender a failure and holds the file
	// (QuarantineJoinRefused). The zero value.
	JoinUnknownRefuse JoinUnknownMode = ""
	// JoinUnknownNewStudy files it as a new study, every UID remapped.
	JoinUnknownNewStudy JoinUnknownMode = "new_study"
)

// MessageJoinAsReceived is the refusal of join_archived on a receiver that
// archives as received, and of a change to as received while it is set.
const MessageJoinAsReceived = "receiver.join_archived: only a receiver that de-identifies joins results to archived studies: " +
	"it keeps an archived study's UIDs only because they are already the archive's de-identified ones, and remaps the rest; " +
	"a receiver that archives as received keeps every value as sent"

// validateJoin returns a precondition failure for join_archived on a
// receiver that archives as received, and an Invalid error for a mode that
// is not one.
func (r Receiver) validateJoin() error {
	switch r.JoinUnknown {
	case JoinUnknownRefuse, JoinUnknownNewStudy:
	default:
		return invalid("receiver.join_unknown is refuse or new_study")
	}
	if r.JoinArchived && !r.Deidentifies() {
		return Precondition(MessageJoinAsReceived)
	}
	return nil
}

// MessageJoinRetainsUIDs is the refusal of join_archived on a receiver whose
// profile retains UIDs, and of such a profile on a receiver that joins.
const MessageJoinRetainsUIDs = "receiver.join_archived: a receiver whose profile retains UIDs (PS3.15 E.3.9 Retain UIDs) does not join results to archived studies: " +
	"the join keeps only the UIDs the archive gave and remaps the rest, and such a profile keeps every UID a result holds as it was sent; " +
	"name a profile without Retain UIDs, or turn join_archived off"

// ValidateJoinProfile returns a precondition failure for join_archived on a
// receiver whose profile retains UIDs (retainsUIDs, which the caller reads
// from the profile version the receiver names): under it an application's
// own UIDs, and every UID of another study it names, would be archived as
// sent beside the archive's, a result's study no longer the only one it
// names.
func (r Receiver) ValidateJoinProfile(retainsUIDs bool) error {
	if r.JoinArchived && retainsUIDs {
		return Precondition(MessageJoinRetainsUIDs)
	}
	return nil
}
