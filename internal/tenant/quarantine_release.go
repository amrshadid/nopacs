// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"time"

	"github.com/amrshadid/nopacs/internal/core/uid"
	"github.com/amrshadid/nopacs/internal/master"
)

// Receivable reports whether the quarantined file carries what a received
// file needs (every UID valid, a checksum and its place in the incoming
// area), so a release can put it into a reception of its study. A file
// that is not receivable joins no reception when released, and is checked
// again by its receiver's rules as a file that just arrived.
func (q QuarantinedFile) Receivable() bool {
	for _, u := range []string{q.SOPInstanceUID, q.SeriesUID, q.StudyUID, q.SOPClassUID, q.TransferSyntaxUID} {
		if !uid.Valid(u) {
			return false
		}
	}
	return !q.SHA256.IsZero() && q.Incoming != ""
}

// JoinsAt reports whether a release of q through a receiver that
// de-identifies (deidentifies) or not puts it into a reception of its
// study as a received file: when it is receivable, unless it was recorded
// as received and the receiver de-identifies now. Such a record holds the
// original's UIDs and checksum, which a row of a receiver that
// de-identifies must never hold; it joins nothing, and the pipeline checks
// its bytes again as a file that just arrived, which records it remapped
// and keyed, and so de-identifies it. A record made de-identified is
// released only through a receiver that de-identifies (ReleasableAt) and
// joins with its flag; a receiver changed to archive as received after
// the release holds it (deid_failed, no_profile), never archives it as it
// was.
func (q QuarantinedFile) JoinsAt(deidentifies bool) bool {
	return q.Receivable() && (q.Deidentified || !deidentifies)
}

// ReleasableAt returns a precondition failure when q may not be released
// through a receiver that de-identifies (deidentifies) or not, nil
// otherwise: a record made at a receiver that de-identifies is released
// only through one that does. Released through one that archives as
// received, a file that joins no reception (a header past the bound, not
// DICOM, a placing UID missing) would land again under it and be archived
// as it was received, identified.
func (q QuarantinedFile) ReleasableAt(deidentifies bool) error {
	if q.Deidentified && !deidentifies {
		return Precondition("a file held at a receiver that de-identifies is released only through one that does")
	}
	return nil
}

// ReleaseAllowed returns a precondition failure when rel may not release q
// through a receiver that de-identifies (deidentifies) or not, nil
// otherwise: q is not releasable there (QuarantinedFile.ReleasableAt), or
// rel names a profile version and the receiver archives as received (a
// version named replaces a profile; it never turns de-identification on,
// since the receiver's choice decided how the file landed).
func ReleaseAllowed(q QuarantinedFile, rel Release, deidentifies bool) error {
	if err := q.ReleasableAt(deidentifies); err != nil {
		return err
	}
	if !rel.Profile.IsZero() && !deidentifies {
		return Precondition("a release names a profile version only through a receiver that de-identifies")
	}
	if rel.Undefaced && q.Reason != QuarantineDefaceFailed {
		// Archiving undefaced lifts a hold of defacing; any other hold is
		// decided by its own release.
		return Precondition("a release archives a file undefaced only when defacing holds it (deface_failed)")
	}
	if rel.Undefaced && !q.JoinsAt(deidentifies) {
		// A file that lands again is checked as one that just arrived, and
		// the mark would not go with it: the release would say undefaced
		// of a file the archive step defaces or holds again.
		return Precondition("a release archives a file undefaced only into a reception it joins as held; through this receiver it would land again")
	}
	return nil
}

// RepeatAllowed decides a release repeated on a file already released. A
// plain repeat is allowed. One that asks the file archived undefaced
// (Release.Undefaced) is allowed only when marked: the reception its
// release joined keeps the file's key among those released undefaced, so
// it repeats a release undefaced that was made (an answer lost to a client
// that asks again), and is answered as it stands with nothing written. Any
// other is a precondition failure: the mark is made only while defacing
// holds the file, so a repeat is never recorded as a release undefaced it
// did not make.
func RepeatAllowed(rel Release, marked bool) error {
	if rel.Undefaced && !marked {
		return Precondition("the file was already released; a release archives a file undefaced only while defacing holds it (deface_failed)")
	}
	return nil
}

// ValidateRelease returns an Invalid error unless the arguments of
// ReleaseQuarantined are well formed.
func ValidateRelease(id string, mode ReleaseMode, receiver, receptionID string, now time.Time) error {
	if err := master.ValidateID("quarantine id", id); err != nil {
		return err
	}
	if mode != ReleaseAsIs {
		return invalid("a release's mode is as_is")
	}
	if receiver != "" {
		if err := ValidateName("receiver", receiver); err != nil {
			return err
		}
	}
	if err := master.ValidateID("reception id", receptionID); err != nil {
		return err
	}
	return master.ValidateTime("release time", now)
}
