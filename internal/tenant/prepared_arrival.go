// SPDX-License-Identifier: Apache-2.0

package tenant

import "github.com/amrshadid/nopacs/internal/core/label"

// What becomes of files that arrive for a prepared study, or that the naming
// rule names as a prepared record is named.

// FieldAcceptGivenLabels is the receiver field that sets whether files of a
// prepared study are archived under the labels it was prepared with
// (Receiver.AcceptGivenLabels).
const FieldAcceptGivenLabels ReceiverField = "accept_given_labels"

// The faults of files a prepared record keeps from being archived, the words
// a quarantine record's details carry under "fault".
const (
	// FaultGivenLabelsNotAccepted is a file of a prepared study at a receiver
	// that does not accept given labels (QuarantineBadLabel). The naming
	// rule's labels would file it quietly where nobody looks for it, so it
	// waits until the receiver accepts them or the study is no longer
	// prepared.
	FaultGivenLabelsNotAccepted = "given_labels_not_accepted"
	// FaultGivenLabelsDeidentified is a file of a prepared study at a receiver
	// that de-identifies (QuarantineBadLabel), whatever it accepts: a label a
	// person gave may name the patient, and what the receiver removes from the
	// file is not looked for in it.
	FaultGivenLabelsDeidentified = "given_labels_at_deidentifying_receiver"
	// FaultTwoPreparedStudies is a file whose Study Instance UID two prepared
	// studies match, one as received and one as remapped
	// (QuarantineLabelConflict).
	FaultTwoPreparedStudies = "two_prepared_studies"
	// FaultHeldByPrepared is a study label the naming rule made that a study
	// prepared for another Study Instance UID holds in the same patient
	// (QuarantineLabelConflict).
	FaultHeldByPrepared = "held_by_prepared_study"
	// FaultPatientRelabeled is a file of a prepared study whose patient was
	// given another label, or merged into another patient, after the file was
	// given its labels (QuarantineLabelConflict): archived under them it would
	// make a second patient. A release gives it the patient's label of then.
	FaultPatientRelabeled = "patient_relabeled"
)

// PreparedIDs are the stable ids a reception's commit gives the patient and
// the study it makes, those of the records prepared for them. Kept with the
// reception, they are the same however often its steps run, and whatever
// becomes of the records meanwhile: who prepared the study was told its id.
type PreparedIDs struct {
	// Patient is the id a patient the commit makes takes, empty for a new one.
	Patient string
	// Study is the id a study the commit makes takes, empty for a new one. Set,
	// the reception's labels are those of a prepared study.
	Study string
}

// Validate returns an Invalid error unless each id given is one of its level,
// and the study's comes with its patient's.
func (p PreparedIDs) Validate() error {
	if p.Patient != "" {
		if err := ValidateCatalogID("patient", p.Patient); err != nil {
			return err
		}
	}
	if p.Study == "" {
		return nil
	}
	if p.Patient == "" {
		return invalid("a prepared study's id comes with its patient's")
	}
	return ValidateCatalogID("study", p.Study)
}

// PreparedPatientNow is where the patient of a prepared record is in the
// catalog now (Prepared.PreparedPatientNow). The zero value is one the catalog
// has no trace of: it waits for its first files, or was purged.
type PreparedPatientNow struct {
	// Label and ID are the catalog's patient: the one of the id asked, or the
	// one it was merged into for good, whose id is then another.
	Label, ID string
	// Hold is the correction that has the patient while it can still be
	// undone: a delete, or a merge into another patient. Label and ID are then
	// empty, since neither the patient there was nor the one it was merged
	// into is certain to be the study's.
	Hold CorrectionHold
}

// PreparedHold is why files wait in quarantine instead of being archived:
// the reason, the level of the label, the fault, and the correction when one
// holds them.
type PreparedHold struct {
	Reason       QuarantineReason
	Label, Fault string
	Correction   string
}

// Details returns the details of the files' quarantine records.
func (h PreparedHold) Details() map[string]string {
	d := map[string]string{"label": h.Label, "fault": h.Fault}
	if h.Correction != "" {
		d["correction"] = h.Correction
	}
	return d
}

// HeldByCorrection returns the hold of files whose labels or UIDs the
// correction h holds.
func HeldByCorrection(h CorrectionHold) *PreparedHold {
	return &PreparedHold{Reason: QuarantineLabelConflict, Label: h.Level, Fault: FaultHeldByCorrection, Correction: h.Correction}
}

// JudgePreparedPatientNow returns why files given the patient label cannot be
// archived under it, now being where their prepared patient is; nil when they
// can. A patient merged or relabeled for good since is not followed here: the
// files were named, and what names them again is the identify step.
func JudgePreparedPatientNow(patientLabel string, now PreparedPatientNow) *PreparedHold {
	switch {
	case now.Hold.Correction != "":
		return HeldByCorrection(now.Hold)
	case now.Label != "" && now.Label != patientLabel:
		return &PreparedHold{Reason: QuarantineLabelConflict, Label: "patient", Fault: FaultPatientRelabeled}
	}
	return nil
}

// JudgePreparedArrival returns why files the prepared studies found match
// (Prepared.WaitingPreparedStudies) cannot be archived at a receiver, nil when
// they can or when none matches. deidentifies says the receiver, or the way
// the files were recorded, de-identifies them; accepts is its
// AcceptGivenLabels.
func JudgePreparedArrival(found []PreparedStudy, accepts, deidentifies bool) *PreparedHold {
	switch {
	case len(found) == 0:
		return nil
	case deidentifies:
		return &PreparedHold{Reason: QuarantineBadLabel, Label: "study", Fault: FaultGivenLabelsDeidentified}
	case len(found) > 1:
		return &PreparedHold{Reason: QuarantineLabelConflict, Label: "study", Fault: FaultTwoPreparedStudies}
	case !accepts:
		return &PreparedHold{Reason: QuarantineBadLabel, Label: "study", Fault: FaultGivenLabelsNotAccepted}
	}
	return nil
}

// JudgePreparedPatientLabel returns why a patient label the naming rule made,
// which no archived patient has, cannot be used beside the prepared patient
// holding it whatever the case of its letters; nil when it is that patient's
// own, whose id the archived patient then takes.
func JudgePreparedPatientLabel(made string, holds PreparedPatient) *PreparedHold {
	if holds.Label == made {
		return nil
	}
	return &PreparedHold{Reason: QuarantineLabelConflict, Label: "patient", Fault: FaultCaseCollision}
}

// JudgePreparedStudyLabel returns why a study label the naming rule made
// cannot be used: the prepared study holds it, or one that differs only in
// the case of its letters, for another Study Instance UID.
func JudgePreparedStudyLabel(made string, holds PreparedStudy) *PreparedHold {
	h := &PreparedHold{Reason: QuarantineLabelConflict, Label: "study", Fault: FaultHeldByPrepared}
	if holds.Label != made && label.Fold(holds.Label) == label.Fold(made) {
		h.Fault = FaultCaseCollision
	}
	return h
}
