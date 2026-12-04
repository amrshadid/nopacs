// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"strconv"
	"time"
)

// MaxSealedStudyIdentity bounds a sealed study identity: a Patient ID, its
// issuer and qualifiers, and the receiver's namespace, sealed. An identity
// whose seal would be longer is not kept, and its study's later files are
// judged without it.
const MaxSealedStudyIdentity = 8192

// StudyIdentityKind is which identity of a study a row keeps.
type StudyIdentityKind string

// The kinds of a study's identity.
const (
	// StudyIdentityNamed is the identity the study's patient label was
	// named by, kept once the study's files are first committed.
	StudyIdentityNamed StudyIdentityKind = "named"
	// StudyIdentityJoined is, for a study named by an identity with no
	// issuer, the first identity naming an issuer that a file of the same
	// Patient ID joined it with: a later file naming another issuer is
	// another patient's, and is held.
	StudyIdentityJoined StudyIdentityKind = "joined"
)

// StudyIdentities keeps, for each study a receiver that de-identifies
// archived, the patient identities it was named and joined by, each sealed
// by the caller with a key of the tenant's (the store never holds one
// readable), so a later file of the study that names the same Patient ID
// with or without the issuer can be given the study's identity, and one
// naming a second issuer is held. A row is written once and never
// replaced; a delete's purge removes a study's rows with it, and a
// rebuild's activation those of a study the new catalog neither shows nor
// hides.
type StudyIdentities interface {
	// StudyIdentity answers the sealed identity of that kind of the study
	// of archived Study Instance UID studyUID, and false when none is kept.
	StudyIdentity(ctx context.Context, studyUID string, kind StudyIdentityKind) ([]byte, bool, error)
	// KeepStudyIdentity keeps sealed as the study's identity of that kind
	// unless one is kept, and answers the one kept, so the first writer's
	// wins.
	KeepStudyIdentity(ctx context.Context, studyUID string, kind StudyIdentityKind, sealed []byte, at time.Time) ([]byte, error)
}

// ValidateStudyIdentity returns an Invalid error unless studyUID is a UID,
// kind is one of the kinds, and sealed is 1 to MaxSealedStudyIdentity bytes.
func ValidateStudyIdentity(studyUID string, kind StudyIdentityKind, sealed []byte) error {
	if err := ValidateStudyUID(studyUID); err != nil {
		return err
	}
	if err := ValidateStudyIdentityKind(kind); err != nil {
		return err
	}
	if len(sealed) == 0 || len(sealed) > MaxSealedStudyIdentity {
		return invalid("a sealed study identity is 1 to " + strconv.Itoa(MaxSealedStudyIdentity) + " bytes")
	}
	return nil
}

// ValidateStudyIdentityKind returns an Invalid error unless kind is named
// or joined.
func ValidateStudyIdentityKind(kind StudyIdentityKind) error {
	if kind != StudyIdentityNamed && kind != StudyIdentityJoined {
		return invalid("a study identity's kind is named or joined")
	}
	return nil
}
