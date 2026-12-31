// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"errors"

	"github.com/amrshadid/nopacs/internal/fault"
)

// Whose files a prepared patient holds. A label the naming rule makes at a
// receiver that de-identifies is a keyed hash of the patient's identity, so
// two people never share one; a label a person gave proves nothing. The
// patient's record then says who the patient is: the digest of the identity
// its first files were de-identified by.

// CommitIdentity is the patient identity the files of a commit were
// de-identified by, kept in the commit's transaction: a study then has an
// identity from the moment it has files, whatever stops the reception next.
type CommitIdentity struct {
	// Study is the identity sealed as the study's StudyIdentityNamed, which
	// the commit keeps unless the study has one; empty keeps none.
	Study []byte
	// Patient is the keyed digest of the identity, given when it is the
	// prepared patient's record, and not the label the naming rule makes, that
	// the files were found to be the patient's by; empty otherwise. The commit
	// is refused with ErrPatientIdentity unless the record has the digest, or
	// takes it from this commit (JudgePatientIdentity).
	Patient string
}

// Validate returns an Invalid error unless i can be kept for the study.
func (i CommitIdentity) Validate(studyUID string) error {
	if len(i.Study) > 0 {
		if err := ValidateStudyIdentity(studyUID, StudyIdentityNamed, i.Study); err != nil {
			return err
		}
	}
	if i.Patient != "" && !isHex64(i.Patient) {
		return invalid("a patient's identity is given as its digest")
	}
	return nil
}

// ErrPatientIdentity is in the chain of the refusal of a commit whose files
// are of another person than the prepared patient they would be archived under.
var ErrPatientIdentity = errors.New("the files are of another person than their prepared patient")

// JudgeAsReceivedPatient returns the refusal of files archived as received
// under a prepared patient whose record keeps the identity kept, nil when it
// keeps none. The identity says the patient's files were de-identified: one as
// received beside them would show under the same label the name they no longer
// carry, and its own dates beside the ones moved. Nor is it compared with the
// patient's, since a person's label alone says it is the same one.
func JudgeAsReceivedPatient(kept string) error {
	if kept == "" {
		return nil
	}
	return LabelConflictError("patient", FaultPatientDeidentified)
}

// JudgePatientIdentity decides a commit whose files were found to be a
// prepared patient's by the identity's digest given: found says the patient has
// a record, kept is the digest the record has, empty for none, and made that
// this commit makes the patient. It answers whether the record takes the
// digest, or ErrPatientIdentity's refusal. Only the commit that makes the
// patient gives its record an identity: files archived before with none (as
// received, or named by the rule) may be of anyone.
func JudgePatientIdentity(given, kept string, found, made bool) (bool, error) {
	switch {
	case found && kept == given:
		return false, nil
	case found && kept == "" && made:
		return true, nil
	}
	return false, fault.Wrap(fault.Conflict, ErrPatientIdentity, "the files are of another person than the prepared patient they were given the label of")
}
