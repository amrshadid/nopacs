// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestStudySealOpensOnlyForItsStudy guards the seal itself: it opens to
// the identity sealed, with every field, only under its own study's UID,
// its own kind and the tenant's key; a byte changed, another study's UID,
// the other kind or another key does not open it.
func TestStudySealOpensOnlyForItsStudy(t *testing.T) {
	id := naming.PatientIdentity{PatientID: "P1", Issuer: "HOSP_A", Namespace: "site-b"}
	id.Qualifiers[0] = "urn:oid:1.2.3"
	named := tenant.StudyIdentityNamed
	sealed, err := sealStudyIdentity(testDeidKeys, "2.25.1", named, id)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := openStudyIdentity(testDeidKeys, "2.25.1", named, sealed); err != nil || got != id {
		t.Errorf("opened %+v (%v), want %+v", got, err, id)
	}
	if _, err := openStudyIdentity(testDeidKeys, "2.25.2", named, sealed); !errors.Is(err, errStudySeal) {
		t.Errorf("under another study's UID: %v, want errStudySeal", err)
	}
	if _, err := openStudyIdentity(testDeidKeys, "2.25.1", tenant.StudyIdentityJoined, sealed); !errors.Is(err, errStudySeal) {
		t.Errorf("as the other kind: %v, want errStudySeal", err)
	}
	other := testDeidKeys
	other.UID = bytes.Repeat([]byte{7}, len(testDeidKeys.UID))
	if _, err := openStudyIdentity(other, "2.25.1", named, sealed); !errors.Is(err, errStudySeal) {
		t.Errorf("under another key: %v, want errStudySeal", err)
	}
	changed := bytes.Clone(sealed)
	changed[len(changed)-1] ^= 1
	if _, err := openStudyIdentity(testDeidKeys, "2.25.1", named, changed); !errors.Is(err, errStudySeal) {
		t.Errorf("a byte changed: %v, want errStudySeal", err)
	}
}

// TestStudySealLengthSaysNothing guards the padding: the seals of a short
// identity and of a long one are one length, and an identity too long to
// pad is refused, not sealed at another length.
func TestStudySealLengthSaysNothing(t *testing.T) {
	short := naming.PatientIdentity{PatientID: "P"}
	long := naming.PatientIdentity{PatientID: strings.Repeat("P", 64), Issuer: strings.Repeat("I", 64), Namespace: "site-b"}
	long.Qualifiers[0] = strings.Repeat("Q", 500)
	a, err := sealStudyIdentity(testDeidKeys, "2.25.1", tenant.StudyIdentityNamed, short)
	if err != nil {
		t.Fatal(err)
	}
	b, err := sealStudyIdentity(testDeidKeys, "2.25.1", tenant.StudyIdentityNamed, long)
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != len(b) || len(a) > tenant.MaxSealedStudyIdentity {
		t.Errorf("the seals are %d and %d bytes, want one length within %d", len(a), len(b), tenant.MaxSealedStudyIdentity)
	}
	huge := short
	huge.Qualifiers[1] = strings.Repeat("Q", studySealPlain)
	if _, err := sealStudyIdentity(testDeidKeys, "2.25.1", tenant.StudyIdentityNamed, huge); !errors.Is(err, errStudySealLong) {
		t.Errorf("an identity too long to pad: %v, want errStudySealLong", err)
	}
}

// TestStudySealKeyIsNoRemappedUID guards the seal key's derivation: a file
// whose UI value is any label the seal key could be an HMAC of under the
// tenant's UID key would have its remapping archived, and that remapping
// would give the key's bytes; the key is made by HKDF, so no remapping of
// the salt, the info or the earlier label equals its first bytes.
func TestStudySealKeyIsNoRemappedUID(t *testing.T) {
	aead, err := studySealAEAD(testDeidKeys)
	if err != nil {
		t.Fatal(err)
	}
	// The cipher does not export its key: a seal is tried under each key a
	// remapping could give, and must open under none.
	for _, v := range []string{studySealSalt, studySealInfo, "nopacs study identity seal v1"} {
		remap := engine.RemapUID(testDeidKeys.UID, v)
		m := hmac.New(sha256.New, testDeidKeys.UID)
		m.Write([]byte(v))
		guess, err := sealWithKey(m.Sum(nil))
		if err != nil {
			t.Fatal(err)
		}
		sealed, err := sealStudyIdentity(testDeidKeys, "2.25.1", tenant.StudyIdentityNamed, naming.PatientIdentity{PatientID: "P"})
		if err != nil {
			t.Fatal(err)
		}
		nonce := sealed[1 : 1+aead.NonceSize()]
		if _, err := guess.Open(nil, nonce, sealed[1+aead.NonceSize():], studySealData("2.25.1", tenant.StudyIdentityNamed)); err == nil {
			t.Errorf("a seal opens under HMAC(UID key, %q), whose remapping %s a file can have archived", v, remap)
		}
	}
}

// sealWithKey returns the AES-256-GCM cipher of a raw key, as a seal key
// derived some other way would make it.
func sealWithKey(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// TestSecondIssuerCannotJoinAStudyNamedWithNone guards the issuer that
// joined a study: a study named from a file of no issuer, then a reception
// of two files of its Patient ID from HOSP_A and HOSP_B, archives one of
// them and holds the other as patient_mismatch, whichever wins; and a later
// reception's file of the losing issuer is held too, while one of the
// winning issuer is archived.
func TestSecondIssuerCannotJoinAStudyNamedWithNone(t *testing.T) {
	e := newEnv(t, envOptions{deid: &deidOptions{doc: shiftingProfile()}})
	const studyUID = "2.25.90901"
	e.sendTo("dimse", "SCANNER", issuedAs(t, studyUID, "2.25.909011", "2.25.9090111", "", "LO"))
	first := e.settle(1)[0]
	e.clock.Advance(time.Minute)
	e.sendTo("dimse", "SCANNER",
		issuedAs(t, studyUID, "2.25.909012", "2.25.9090121", "HOSP_A", "LO"),
		issuedAs(t, studyUID, "2.25.909012", "2.25.9090122", "HOSP_B", "LO"))
	var later tenant.Reception
	for _, r := range e.settle(2) {
		if r.ID != first.ID {
			later = r
		}
	}
	_, a := archivedDate(t, e, later, "2.25.9090121")
	_, b := archivedDate(t, e, later, "2.25.9090122")
	if a == b {
		t.Fatalf("HOSP_A archived %v, HOSP_B archived %v: want exactly one of two issuers under the study's patient", a, b)
	}
	win, lose := "HOSP_A", "HOSP_B"
	if b {
		win, lose = lose, win
	}
	e.clock.Advance(time.Minute)
	e.sendTo("dimse", "SCANNER",
		issuedAs(t, studyUID, "2.25.909013", "2.25.9090131", win, "LO"),
		issuedAs(t, studyUID, "2.25.909013", "2.25.9090132", lose, "LO"))
	var third tenant.Reception
	for _, r := range e.settle(3) {
		if r.ID != first.ID && r.ID != later.ID {
			third = r
		}
	}
	if _, ok := archivedDate(t, e, third, "2.25.9090131"); !ok {
		t.Errorf("a later file of the issuer that joined (%s) was not archived", win)
	}
	held := heldBy(e)
	for _, u := range []string{"2.25.9090132", map[bool]string{true: "2.25.9090122", false: "2.25.9090121"}[a]} {
		if q, ok := held[remapped(u)]; !ok || q.Details["cause"] != patientMismatch {
			t.Errorf("%s, of the issuer %s that did not join, held as %+v, want patient_mismatch", u, lose, q)
		}
	}
}

// TestSealedIssuerTakenOnlyInItsNamespace guards the namespace of a study
// named with an issuer: a later file of its Patient ID with no issuer,
// through a receiver of another namespace, is that namespace's patient and
// is held as patient_mismatch, never given the study's issuer.
func TestSealedIssuerTakenOnlyInItsNamespace(t *testing.T) {
	e := newEnv(t, envOptions{deid: &deidOptions{doc: shiftingProfile()}})
	const studyUID = "2.25.90902"
	e.sendTo("dimse", "SCANNER", issuedAs(t, studyUID, "2.25.909021", "2.25.9090211", "HOSP_A", "LO"))
	first := e.settle(1)[0]
	if _, err := e.store.CreateReceiver(e.ctx, tenant.Receiver{
		Name: "dimse2", Type: tenant.ReceiverDIMSE, Enabled: true, Storage: "main", Namespace: "site-b", Profile: testProfile,
		QuietPeriod: 5 * time.Second, MaxOpenTime: time.Minute, MaxFileBytes: 1 << 34,
		DIMSE: tenant.DIMSEReceiver{Port: 11115, AETitle: "ARCHIVE2", AnyCaller: true},
	}, e.clock.Now(), e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(time.Minute)
	e.sendTo("dimse2", "SCANNER", issuedAs(t, studyUID, "2.25.909022", "2.25.9090221", "", "LO"))
	var later tenant.Reception
	for _, r := range e.settle(2) {
		if r.ID != first.ID {
			later = r
		}
	}
	if _, ok := archivedDate(t, e, later, "2.25.9090221"); ok {
		t.Errorf("a file of no issuer through namespace site-b took the study's issuer")
	}
	if q, ok := heldBy(e)[remapped("2.25.9090221")]; !ok || q.Details["cause"] != patientMismatch {
		t.Errorf("the site-b file held as %+v, want patient_mismatch", q)
	}
}
