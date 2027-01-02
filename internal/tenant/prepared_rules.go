// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"slices"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// Validate returns an Invalid error unless s is a state.
func (s PreparedState) Validate() error {
	if !slices.Contains([]PreparedState{PreparedWaiting, PreparedFilled, PreparedExpired}, s) {
		return invalid("a prepared record is waiting, filled or expired")
	}
	return nil
}

// Validate returns an Invalid error unless u holds two digests and the two
// UIDs they are of. It never repeats a value.
func (u PreparedUID) Validate() error {
	if !isHex64(u.joinKey) || !isHex64(u.joinKeyAsReceived) {
		return invalid("a prepared study's Study Instance UID is given as its two digests")
	}
	if validateUID("Study Instance UID", u.remapped) != nil || validateUID("Study Instance UID", u.asReceived) != nil {
		return invalid("a prepared study's Study Instance UID is a UID: 1 to 64 of digits and dots (PS3.5 9.1)")
	}
	return nil
}

// valid reports whether s is a source.
func (s PreparedSource) valid() bool {
	return slices.Contains([]PreparedSource{PreparedByAPI, PreparedByUpload, PreparedByRetrieve}, s)
}

// validatePreparedMaker returns an Invalid error unless what both kinds of
// record are made with is well formed.
func validatePreparedMaker(source PreparedSource, keyID string, expires, now time.Time, most int64) error {
	if !source.valid() {
		return invalid("a prepared record is made by api, upload or retrieve")
	}
	if keyID != "" && !validKeyID(keyID) {
		return invalid("a prepared record's maker is a key's id")
	}
	if err := master.ValidateTime("prepared record's creation time", now); err != nil {
		return err
	}
	if err := master.ValidateTime("prepared record's expiry", expires); err != nil {
		return err
	}
	if !expires.After(now) {
		return invalid("a prepared record expires after it is made")
	}
	if most < 0 {
		return invalid("the bound of waiting records is not negative")
	}
	return nil
}

// Validate returns an Invalid error unless p can be stored.
func (p NewPreparedPatient) Validate() error {
	if err := ValidateCatalogID("patient", p.ID); err != nil {
		return err
	}
	if err := ValidateLabel("patient", p.Label); err != nil {
		return err
	}
	return validatePreparedMaker(p.Source, p.KeyID, p.Expires, p.Now, p.MaxWaiting)
}

// Validate returns an Invalid error unless s can be stored.
func (s NewPreparedStudy) Validate() error {
	if err := ValidateCatalogID("study", s.ID); err != nil {
		return err
	}
	if err := ValidateCatalogID("patient", s.NewPatientID); err != nil {
		return err
	}
	if err := ValidateLabel("patient", s.PatientLabel); err != nil {
		return err
	}
	if s.Label != "" {
		if err := ValidateLabel("study", s.Label); err != nil {
			return err
		}
	}
	if err := s.UID.Validate(); err != nil {
		return err
	}
	if s.MaxUnderPatient < 0 {
		return invalid("the bound of studies waiting under a patient is not negative")
	}
	if s.MaxOfMaker < 0 || slices.ContainsFunc(s.MakerKeys, func(id string) bool { return !validKeyID(id) }) {
		return invalid("the bound of studies one maker prepares is not negative, and its keys are keys' ids")
	}
	if s.OwnKey != "" && !validKeyID(s.OwnKey) {
		return invalid("a prepared record's maker is a key's id")
	}
	return validatePreparedMaker(s.Source, s.KeyID, s.Expires, s.Now, s.MaxWaiting)
}

// Validate returns an Invalid error unless f can filter a list.
func (f PreparedFilter) Validate() error {
	if f.State != "" {
		if err := f.State.Validate(); err != nil {
			return err
		}
	}
	if f.KeyID != "" && !validKeyID(f.KeyID) {
		return invalid("a prepared record's maker is a key's id")
	}
	if f.PatientLabel != "" {
		return ValidateLabel("patient", f.PatientLabel)
	}
	return nil
}

// ValidatePreparedJoinKey returns an Invalid error unless key is a digest a
// prepared study is found by.
func ValidatePreparedJoinKey(key string) error {
	if !isHex64(key) {
		return invalid("a prepared study is found by a digest: 64 of 0-9 and a-f")
	}
	return nil
}

// ValidatePreparedSweep returns an Invalid error unless a pass at now of at
// most limit records is well formed.
func ValidatePreparedSweep(now time.Time, limit int) error {
	if limit < 1 || limit > MaxPreparedSweep {
		return invalid("a pass over the prepared records takes 1 to " + strconv.Itoa(MaxPreparedSweep))
	}
	return master.ValidateTime("time prepared records are ended at", now)
}

// PreparedFacts is what the tenant holds, read in one transaction, that a new
// prepared record could clash with.
type PreparedFacts struct {
	// ArchivedPatient and ArchivedStudy are the labels, in their own case, the
	// catalog holds where the record's would be; empty for none.
	ArchivedPatient, ArchivedStudy string
	// PreparedPatient and PreparedStudy are the labels the waiting records
	// hold there.
	PreparedPatient, PreparedStudy string
	// UIDPrepared, UIDArchived and UIDArriving say a waiting record, the
	// catalog, or a reception not ended has the study's UID.
	UIDPrepared, UIDArchived, UIDArriving bool
	// LabelsArriving says a reception not ended was given the study's labels,
	// for another Study Instance UID: its commit takes them.
	LabelsArriving bool
	// Hold is the correction not ended that holds the labels or the UID.
	Hold CorrectionHold
	// Deleted is the delete that still names the patient's label or the
	// study's UID, and the level it names.
	Deleted CorrectionHold
	// WaitingPatients and WaitingStudies count the records waiting, and
	// StudiesUnderPatient the studies waiting under a new study's patient.
	WaitingPatients, WaitingStudies, StudiesUnderPatient int64
	// StudiesOfMaker counts the studies waiting that the keys of
	// NewPreparedStudy.MakerKeys made.
	StudiesOfMaker int64
}

// labelClash returns the Conflict of a label wanted where held is, nil when
// nothing holds it.
func labelClash(level, where, held, wanted string) error {
	switch held {
	case "":
		return nil
	case wanted:
		return fault.New(fault.Conflict, "the tenant already has "+where+" "+level+" with this label")
	}
	return LabelConflictError(level, FaultCaseCollision)
}

// atPreparedBound returns the precondition failure of a record past the
// tenant's bound, nil while there is room.
func atPreparedBound(what string, waiting, most int64) error {
	if most <= 0 || waiting < most {
		return nil
	}
	return Precondition("the tenant holds " + strconv.FormatInt(waiting, 10) + " prepared " + what +
		" waiting, and its prepared.max-waiting allows " + strconv.FormatInt(most, 10) + ": remove one, or wait for files to arrive")
}

// JudgePreparedPatient returns why p cannot be stored beside what the tenant
// holds, nil when it can. What a waiting record holds is judged first, so a
// request sent again meets a Conflict, by which its first answer is looked
// for, whatever else has changed since.
func JudgePreparedPatient(p NewPreparedPatient, f PreparedFacts) error {
	if err := labelClash("patient", "a prepared", f.PreparedPatient, p.Label); err != nil {
		return err
	}
	if err := labelClash("patient", "a", f.ArchivedPatient, p.Label); err != nil {
		return err
	}
	if f.Hold.Correction != "" {
		return HeldError(f.Hold)
	}
	if f.Deleted.Correction != "" {
		return PreparedDeleted(f.Deleted)
	}
	return atPreparedBound("patients", f.WaitingPatients, p.MaxWaiting)
}

// JudgePreparedUID returns why a study cannot be prepared for a UID, nil when
// it can. It says nothing of the UID but that the tenant has it.
func JudgePreparedUID(f PreparedFacts) error {
	switch {
	case f.UIDPrepared:
		return fault.New(fault.Conflict, "the tenant already has a prepared study with this Study Instance UID")
	case f.UIDArchived:
		return fault.New(fault.Conflict, "the study with this Study Instance UID is already archived")
	case f.Hold.Correction != "":
		return HeldError(f.Hold)
	case f.Deleted.Correction != "":
		return PreparedDeleted(f.Deleted)
	case f.UIDArriving:
		return Precondition("files of the study with this Study Instance UID are arriving now; its labels are the naming rule's")
	}
	return nil
}

// JudgePreparedStudy returns why s cannot be stored beside what the tenant
// holds, nil when it can. The label of a patient the tenant has, archived or
// prepared, is no clash: the study joins that patient, unless the label
// differs from it in case, which would be one directory on a file system that
// ignores case.
func JudgePreparedStudy(s NewPreparedStudy, f PreparedFacts) error {
	if err := labelClash("study", "a prepared", f.PreparedStudy, s.Label); err != nil {
		return err
	}
	if err := labelClash("study", "a", f.ArchivedStudy, s.Label); err != nil {
		return err
	}
	for _, held := range []string{f.ArchivedPatient, f.PreparedPatient} {
		if held != "" && held != s.PatientLabel {
			return LabelConflictError("patient", FaultCaseCollision)
		}
	}
	if err := JudgePreparedUID(f); err != nil {
		return err
	}
	if f.LabelsArriving {
		return labelsArriving()
	}
	if s.MaxUnderPatient > 0 && f.StudiesUnderPatient >= s.MaxUnderPatient {
		return Precondition(strconv.FormatInt(f.StudiesUnderPatient, 10) + " prepared studies wait under this patient, the most one patient can have: " +
			"remove one, or wait for files to arrive")
	}
	if s.MaxOfMaker > 0 && f.StudiesOfMaker >= s.MaxOfMaker {
		return Precondition(strconv.FormatInt(f.StudiesOfMaker, 10) + " prepared studies of this key wait, the most a key that can only upload can have: " +
			"remove one, or wait for files to arrive")
	}
	if err := atPreparedBound("studies", f.WaitingStudies, s.MaxWaiting); err != nil {
		return err
	}
	if f.ArchivedPatient != "" || f.PreparedPatient != "" {
		return nil
	}
	return atPreparedBound("patients", f.WaitingPatients, s.MaxWaiting)
}

// labelsArriving is the precondition failure of labels a reception not ended
// was given for another study.
func labelsArriving() error {
	return Precondition("files of another study are being archived under these labels now")
}

// JudgeGivenLabels returns the Conflict of labels an upload or a retrieve gives
// a study that has others, nil when it has them: patient and study are the labels it has,
// and where says where it stands. A study whose own label was not given is
// compared by its patient's alone. The text names no label.
func JudgeGivenLabels(s NewPreparedStudy, patient, study, where string) error {
	if s.PatientLabel == patient && (s.Label == "" || s.Label == study) {
		return nil
	}
	giver := "an upload"
	if s.Source == PreparedByRetrieve {
		giver = "a retrieve"
	}
	return fault.New(fault.Conflict, "the study is "+where+" with other labels than those given, and "+giver+" does not relabel a study")
}

// JudgePreparedBind returns whether the waiting study s takes the UID of a
// bind at now, given that it already has that UID (same): false with no error
// when it has it as given, and an error when it can take none.
func JudgePreparedBind(s PreparedStudy, same bool, now time.Time) (bool, error) {
	switch {
	case s.State != PreparedWaiting:
		return false, PreparedNotWaiting("study", s.State)
	case !now.Before(s.Expires):
		return false, Precondition("the prepared study's expiry has passed")
	case s.UIDGiven && same:
		return false, nil
	case s.UIDGiven:
		return false, fault.New(fault.Conflict, "the prepared study was given another Study Instance UID: a study is one Study Instance UID")
	}
	return true, nil
}

// PreparedNotWaiting is the precondition failure of a change that only a
// waiting record takes.
func PreparedNotWaiting(level string, s PreparedState) error {
	return Precondition("the prepared " + level + " is " + string(s) + "; only one waiting can be changed or removed")
}

// PreparedPatientInUse is the precondition failure of removing a patient a
// study waits under.
func PreparedPatientInUse() error {
	return Precondition("studies are prepared under this patient; remove them first")
}

// PreparedArriving is the precondition failure of removing a record whose id a
// reception not ended was given: the rest of the study's files would then be
// named by the naming rule, and one study would have two names.
func PreparedArriving(level string) error {
	return Precondition("files of this prepared " + level + " are being archived now; it cannot be removed")
}

// MintedFiles is where files sent with the UID made for a prepared study are,
// not archived yet and still to be archived by a step or a person.
type MintedFiles int

const (
	// MintedNone is no such file.
	MintedNone MintedFiles = iota
	// MintedArriving is a reception not ended.
	MintedArriving
	// MintedFailed is a reception that failed and was neither retried nor
	// discarded: a retry archives its files.
	MintedFailed
	// MintedHeld is a file held in quarantine with its bytes: a release
	// archives it.
	MintedHeld
	// MintedReleased is a file released from quarantine into no reception,
	// which its receiver's rules have not checked again yet.
	MintedReleased
	// MintedUndecided is a file the server took whose study it could not tell
	// yet, so it may be one of them. Only the reception pipeline knows of it.
	MintedUndecided
)

// MaxReleasedWait is how long after its release, by the server's clock, a file
// released into no reception is taken to be still on its way to one. The check
// follows the release within moments, or at the next start after a crash, and
// leaves a reception or another quarantine record; where neither shows, the
// file is lost from the disk or a clock was set back, and the study would
// otherwise be refused another UID for good.
const MaxReleasedWait = time.Hour

// Refusal is the precondition failure of giving the study another UID while
// its files are at f, with what a person does about them, and nil for none:
// archived after it, they would be under the naming rule's labels.
func (f MintedFiles) Refusal() error {
	const files = "files sent with the Study Instance UID made for this prepared study are "
	switch f {
	case MintedNone:
		return nil
	case MintedArriving:
		return Precondition(files + "arriving now, so it does not take another")
	case MintedFailed:
		return Precondition(files + "in a reception that failed, so it does not take another; retry or discard that reception first")
	case MintedHeld:
		return Precondition(files + "held in quarantine, so it does not take another; release them to a receiver that accepts given labels, or reject them, first")
	case MintedReleased:
		return Precondition(files + "released from quarantine and being checked again now, so it does not take another; try again shortly")
	case MintedUndecided:
		return Precondition("a file that arrived could not be checked yet and may be one sent with the Study Instance UID made for this prepared study, " +
			"so it does not take another; try again shortly")
	}
	return fault.New(fault.Internal, "the files of a prepared study are at a place that has no name")
}

// PreparedDeleted is the precondition failure of preparing what the delete d
// still names. It names the correction and the level, never the label or the
// UID.
func PreparedDeleted(d CorrectionHold) error {
	what := "this patient label"
	if d.Level != "patient" {
		what = "this Study Instance UID"
	}
	return Precondition("the correction " + d.Correction + " deleted data of " + what +
		", and what it names may not arrive; allow it to arrive again (AllowArrivals), then prepare it")
}

// PreparedNotFound is the answer for a prepared record the tenant does not
// hold.
func PreparedNotFound(level string) error {
	return fault.New(fault.NotFound, "the tenant has no prepared "+level+" with that id")
}

// PreparedIDTaken is the answer for a record whose id the tenant holds, in
// the catalog or prepared.
func PreparedIDTaken() error {
	return fault.New(fault.Conflict, "the tenant already has a patient or a study with that id")
}

// PreparedHoldsLabel is the Conflict of a relabel, at the level given, to a
// label a waiting record holds: taken, it would leave the files the record
// waits for to the naming rule. It names no label.
func PreparedHoldsLabel(level string) error {
	const patient = "a prepared patient, or a study prepared under one, has this label and waits for its files"
	const study = "a study prepared under this patient has this label and waits for its files"
	what, records := study, "the prepared study"
	if level == "patient" {
		what, records = patient, "what is prepared under it"
	}
	return fault.Wrap(fault.Conflict, &LabelConflict{Label: level, Fault: FaultHeldByPrepared},
		what+": change the label of "+records+" or remove it (nopacs prepared), or choose another label")
}

// PreparedHoldsMoved is PreparedHoldsLabel for a move: a study that waits
// under the patient it files studies under has the label of one of them.
func PreparedHoldsMoved() error {
	return fault.Wrap(fault.Conflict, &LabelConflict{Label: "study", Fault: FaultHeldByPrepared},
		"a study prepared under the patient to move to has the label of a study that moves, and waits for its files: "+
			"change the label of the prepared study or remove it (nopacs prepared study), or relabel the study that moves first")
}

// PreparedWouldEnd is the Conflict of a merge while a study that waits under
// the patient merged has a label the other patient has: it follows its patient
// there, and with its label taken it would be ended, its files left to the
// naming rule.
func PreparedWouldEnd() error {
	return fault.Wrap(fault.Conflict, &LabelConflict{Label: "study", Fault: FaultHeldByPrepared},
		"a study prepared under the patient merged waits for its files, and the patient merged into has a study of its label: "+
			"change the label of the prepared study or remove it (nopacs prepared study) first")
}
