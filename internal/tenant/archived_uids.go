// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"strconv"
)

// MaxArchivedLookup is the most UIDs one ArchivedUIDs call looks up: the
// most a file joining an archived study may hold (JoinRefusedTooManyUIDs
// past it), so a file's look-up is one bounded read.
const MaxArchivedLookup = 1000

// UIDLevel is the level of the catalog a UID is archived at.
type UIDLevel string

// The levels.
const (
	// UIDStudy is a Study Instance UID.
	UIDStudy UIDLevel = "study"
	// UIDSeries is a Series Instance UID.
	UIDSeries UIDLevel = "series"
	// UIDInstance is a SOP Instance UID.
	UIDInstance UIDLevel = "instance"
)

// ArchivedUID is one UID the catalog holds, as ArchivedUIDs answers it.
type ArchivedUID struct {
	// UID is the UID looked up.
	UID string
	// Level is what the catalog holds it as.
	Level UIDLevel
	// StudyUID is the Study Instance UID of the study it is in: the UID
	// itself for a study.
	StudyUID string
	// AsReceived says the row holds something archived as received: a study
	// or series one of whose instances records no profile version, an
	// instance that records none. Its UID is then the sender's own.
	AsReceived bool
}

// ArchivedUIDs looks UIDs up in the catalog for a reception that joins a
// file to an archived study: which of them name an archived study, series or
// instance of this tenant, and whether each holds anything archived as
// received. A UID only claimed by a reception, not yet committed, is not
// archived.
type ArchivedUIDs interface {
	// ArchivedUIDs returns the UIDs of uids the catalog holds, in no
	// order; one it does not hold is absent. At most MaxArchivedLookup.
	ArchivedUIDs(ctx context.Context, uids []string) ([]ArchivedUID, error)
}

// ValidateArchivedLookup returns an Invalid error unless uids is a look-up
// ArchivedUIDs takes: at most MaxArchivedLookup UIDs, each well formed.
func ValidateArchivedLookup(uids []string) error {
	if len(uids) > MaxArchivedLookup {
		return invalid("at most " + strconv.Itoa(MaxArchivedLookup) + " UIDs are looked up at once")
	}
	for _, u := range uids {
		if err := validateUID("UID", u); err != nil {
			return err
		}
	}
	return nil
}

// QuarantineJoinRefused is a file a receiver that joins results to archived
// studies (Receiver.JoinArchived) could not join and refuses
// (JoinUnknownRefuse): why under "cause" (JoinRefusedCauses). Its sender
// is answered a failure when its header shows the cause; a cause found only
// once the whole file is read (too_many_uids, a study changed since) is held
// after the sender was told Received. Its bytes are kept for a person, and a
// release files it as a new study, every UID remapped.
const QuarantineJoinRefused QuarantineReason = "join_refused"

// The causes of a file refused or held as join_refused
// (QuarantineJoinRefused): the one list, which the contract and the hold
// record name.
const (
	// JoinRefusedStudyUnknown: the file's Study Instance UID is no study
	// the tenant holds.
	JoinRefusedStudyUnknown = "study_unknown"
	// JoinRefusedStudyAsReceived: the study holds something archived as
	// received, whose UIDs and values are the sender's own: a result never
	// joins it, or its UIDs would pass through a receiver that
	// de-identifies as they came.
	JoinRefusedStudyAsReceived = "study_as_received"
	// JoinRefusedInstanceExists: the file's SOP Instance UID is an instance
	// the tenant holds de-identified, so a result never replaces a source.
	JoinRefusedInstanceExists = "instance_exists"
	// JoinRefusedTooManyUIDs: the file holds more UIDs than
	// MaxArchivedLookup.
	JoinRefusedTooManyUIDs = "too_many_uids"
	// JoinRefusedNoIdentity: the study keeps no sealed patient identity
	// (StudyIdentities), or one that does not open, or no archived data set
	// of it could be read, so the file could not be given its study's date
	// shift, codes and values.
	JoinRefusedNoIdentity = "no_identity"
	// JoinRefusedRejectionNote: the file is a rejection note (a Key Object
	// Selection titled with a CID 7010 rejection or its withdrawal) whose
	// rows were placed joined, its header having read as no note: a note is
	// never joined, so it is held rather than filed naming archived
	// instances by the archive's own UIDs.
	JoinRefusedRejectionNote = "rejection_note"
)

// JoinRefusedCauses are the causes of a join_refused record, in order.
var JoinRefusedCauses = []string{JoinRefusedStudyUnknown, JoinRefusedStudyAsReceived, JoinRefusedInstanceExists,
	JoinRefusedTooManyUIDs, JoinRefusedNoIdentity, JoinRefusedRejectionNote}

// Join is what JoinArchived decides of a file's placing UIDs.
type Join struct {
	// Cause is why the file joins no study, one of JoinRefusedCauses; empty
	// when it joins.
	Cause string
	// Kept are the UIDs the file keeps as they are: those the catalog holds
	// de-identified in the joined study itself, its study, series and
	// instances. Nil with a cause. The file's own Series and SOP Instance
	// UIDs are placed remapped whatever Kept holds (a result is a new series
	// of its study, IHE RAD AI Results); Kept speaks of their values where
	// the file names them as references.
	Kept map[string]bool
}

// JoinArchived decides whether a file of study studyUID and instance sopUID
// joins the study the catalog holds under studyUID,
// from found, the answer of ArchivedUIDs to a look-up of every UID the file
// holds. It joins when studyUID is an archived study with nothing archived
// as received and sopUID is no instance the tenant holds de-identified. It
// then keeps a UID only when the catalog holds it de-identified in that same
// study: the archive's own value, no original, and one the file names to
// say where it was derived from (PS3.3 C.7.6.1.1.4). A UID of another study
// is remapped as for any file, even one the archive gave: a result never
// carries a reference into a study it did not join, where it could link two
// patients' records. A UID found as received is never kept: it is the
// sender's. An instance found as received does not refuse the file either:
// the file's own SOP Instance UID is placed remapped anyway, so it cannot
// collide with the sender's, and a refusal would tell the sender that the
// archive holds that UID as sent. One rule for every caller: a masked key
// sees no study archived as received, and none is ever joined.
func JoinArchived(studyUID, sopUID string, found []ArchivedUID) Join {
	by := make(map[string]ArchivedUID, len(found))
	for _, f := range found {
		by[f.UID] = f
	}
	study, ok := by[studyUID]
	switch {
	case !ok || study.Level != UIDStudy:
		return Join{Cause: JoinRefusedStudyUnknown}
	case study.AsReceived:
		return Join{Cause: JoinRefusedStudyAsReceived}
	}
	if held, ok := by[sopUID]; ok && !held.AsReceived {
		return Join{Cause: JoinRefusedInstanceExists}
	}
	kept := map[string]bool{}
	for _, f := range found {
		if f.AsReceived || f.StudyUID != studyUID {
			continue
		}
		kept[f.UID] = true
	}
	return Join{Kept: kept}
}
