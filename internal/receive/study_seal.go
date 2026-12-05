// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"

	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/tenantkey"
)

// studySealVersion starts every sealed study identity, so a later change
// of its encoding or its cipher is a new version this one never opens as
// its own.
const studySealVersion = 1

// The salt and the info of the HKDF (RFC 5869) that makes the key a study
// identity is sealed with from the tenant's UID key, kept beside every other
// derivation's (tenantkey.StudySalt, tenantkey.StudyInfo).
const (
	studySealSalt = tenantkey.StudySalt
	studySealInfo = tenantkey.StudyInfo
)

// studySealPlain is the fixed length of a sealed identity's plaintext: its
// encoding's length, the encoding, and zeros to fill. Every seal is then
// one length, which says nothing of the identity; an identity whose
// encoding does not fit (qualifiers of thousands of bytes) is not sealed.
const studySealPlain = 2048

// errStudySeal is a sealed study identity that does not open: written by
// another key, for another study or kind, or changed since it was written.
var errStudySeal = errors.New("a sealed study identity does not open")

// errStudySealLong is an identity too long to seal in studySealPlain.
var errStudySealLong = errors.New("a study identity is too long to seal")

// studySealAEAD returns the AES-256-GCM cipher a study identity is sealed
// with (NIST SP 800-38D), its key made by HKDF-SHA256 from the tenant's UID
// key.
func studySealAEAD(keys engine.Keys) (cipher.AEAD, error) {
	key, err := tenantkey.Derive(keys.UID, studySealSalt, studySealInfo)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// studySealData is the data a seal authenticates beside the identity: the
// version, the kind and the study's archived UID, so a sealed row moved to
// another study, or from one kind to the other, does not open there.
func studySealData(studyUID string, kind tenant.StudyIdentityKind) []byte {
	out := append([]byte{studySealVersion}, kind...)
	out = append(out, 0)
	return append(out, studyUID...)
}

// encodeIdentity writes an identity's fields, each length-prefixed (an
// unsigned varint of its length, then its bytes), in a fixed order: the
// Patient ID, the issuer, each qualifier, the namespace.
func encodeIdentity(id naming.PatientIdentity) []byte {
	var out []byte
	field := func(v string) {
		out = binary.AppendUvarint(out, uint64(len(v)))
		out = append(out, v...)
	}
	field(id.PatientID)
	field(id.Issuer)
	for _, q := range id.Qualifiers {
		field(q)
	}
	field(id.Namespace)
	return out
}

// readField reads one length-prefixed field from the front of b, or false.
func readField(b []byte) (string, []byte, bool) {
	n, k := binary.Uvarint(b)
	if k <= 0 {
		return "", nil, false
	}
	rest := b[k:]
	if n > uint64(len(rest)) {
		return "", nil, false
	}
	return string(rest[:n]), rest[n:], true
}

// decodeIdentity reads what encodeIdentity wrote; anything else is
// errStudySeal.
func decodeIdentity(b []byte) (naming.PatientIdentity, error) {
	var id naming.PatientIdentity
	var ok bool
	if id.PatientID, b, ok = readField(b); !ok {
		return id, errStudySeal
	}
	if id.Issuer, b, ok = readField(b); !ok {
		return id, errStudySeal
	}
	for i := range id.Qualifiers {
		if id.Qualifiers[i], b, ok = readField(b); !ok {
			return id, errStudySeal
		}
	}
	if id.Namespace, b, ok = readField(b); !ok || len(b) != 0 || id.PatientID == "" {
		return id, errStudySeal
	}
	return id, nil
}

// padIdentity returns the plaintext of id's seal: the encoding as one
// length-prefixed field, then zeros to studySealPlain bytes.
func padIdentity(id naming.PatientIdentity) ([]byte, error) {
	enc := encodeIdentity(id)
	out := binary.AppendUvarint(make([]byte, 0, studySealPlain), uint64(len(enc)))
	if len(out)+len(enc) > studySealPlain {
		return nil, errStudySealLong
	}
	out = append(out, enc...)
	return append(out, make([]byte, studySealPlain-len(out))...), nil
}

// unpadIdentity reads what padIdentity wrote, its filling zeros included.
func unpadIdentity(plain []byte) (naming.PatientIdentity, error) {
	if len(plain) != studySealPlain {
		return naming.PatientIdentity{}, errStudySeal
	}
	enc, rest, ok := readField(plain)
	if !ok {
		return naming.PatientIdentity{}, errStudySeal
	}
	for _, c := range rest {
		if c != 0 {
			return naming.PatientIdentity{}, errStudySeal
		}
	}
	return decodeIdentity([]byte(enc))
}

// sealStudyIdentity seals id as the identity of that kind of the study of
// archived UID studyUID: the version, a random nonce, and the padded
// identity encrypted and authenticated with the study's UID and the kind as
// associated data.
func sealStudyIdentity(keys engine.Keys, studyUID string, kind tenant.StudyIdentityKind, id naming.PatientIdentity) ([]byte, error) {
	plain, err := padIdentity(id)
	if err != nil {
		return nil, err
	}
	aead, err := studySealAEAD(keys)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := append([]byte{studySealVersion}, nonce...)
	return aead.Seal(out, nonce, plain, studySealData(studyUID, kind)), nil
}

// openStudyIdentity opens what sealStudyIdentity sealed for studyUID and
// kind, or answers errStudySeal.
func openStudyIdentity(keys engine.Keys, studyUID string, kind tenant.StudyIdentityKind, sealed []byte) (naming.PatientIdentity, error) {
	aead, err := studySealAEAD(keys)
	if err != nil {
		return naming.PatientIdentity{}, err
	}
	n := aead.NonceSize()
	if len(sealed) < 1+n || sealed[0] != studySealVersion {
		return naming.PatientIdentity{}, errStudySeal
	}
	plain, err := aead.Open(nil, sealed[1:1+n], sealed[1+n:], studySealData(studyUID, kind))
	if err != nil {
		return naming.PatientIdentity{}, errStudySeal
	}
	return unpadIdentity(plain)
}

// sameIssuer reports whether two identities name the same issuer: the same
// Issuer of Patient ID and the same qualifiers.
func sameIssuer(a, b naming.PatientIdentity) bool {
	return a.Issuer == b.Issuer && a.Qualifiers == b.Qualifiers
}

// sealState is what the store holds of a study's identity.
type sealState int

const (
	// sealNone: no identity is kept (or the store keeps none).
	sealNone sealState = iota
	// sealOpened: one is kept and opened.
	sealOpened
	// sealBroken: one is kept and does not open.
	sealBroken
)

// openKept opens a kept seal, answering sealBroken for one that does not
// open.
func (p *Pipeline) openKept(ctx context.Context, studyUID string, kind tenant.StudyIdentityKind, sealed []byte) (naming.PatientIdentity, sealState, error) {
	keys, err := p.deidKeys(ctx)
	if err != nil {
		return naming.PatientIdentity{}, sealNone, err
	}
	id, err := openStudyIdentity(keys, studyUID, kind, sealed)
	if errors.Is(err, errStudySeal) {
		return naming.PatientIdentity{}, sealBroken, nil
	}
	if err != nil {
		return naming.PatientIdentity{}, sealNone, err
	}
	return id, sealOpened, nil
}

// studySeal answers the identity of that kind the store keeps for the
// study of archived UID studyUID (tenant.StudyIdentities), opened.
func (p *Pipeline) studySeal(ctx context.Context, studyUID string, kind tenant.StudyIdentityKind) (naming.PatientIdentity, sealState, error) {
	si, ok := p.store.(tenant.StudyIdentities)
	if !ok {
		return naming.PatientIdentity{}, sealNone, nil
	}
	sealed, found, err := si.StudyIdentity(ctx, studyUID, kind)
	if err != nil || !found {
		return naming.PatientIdentity{}, sealNone, err
	}
	return p.openKept(ctx, studyUID, kind, sealed)
}

// joinStudy records id, which names an issuer, as the identity that joined
// the study of archived UID studyUID, named with none, unless one did
// before, and answers the one that did, opened: the store keeps the first
// writer's, so of two files of two issuers joining at once, in one
// reception or two, one wins and the other is answered with it. A store
// that keeps none, or an identity that cannot be sealed, answers
// sealBroken: no file joins what cannot be recorded.
func (p *Pipeline) joinStudy(ctx context.Context, studyUID string, id naming.PatientIdentity) (naming.PatientIdentity, sealState, error) {
	si, ok := p.store.(tenant.StudyIdentities)
	if !ok {
		return naming.PatientIdentity{}, sealBroken, nil
	}
	keys, err := p.deidKeys(ctx)
	if err != nil {
		return naming.PatientIdentity{}, sealNone, err
	}
	sealed, err := sealStudyIdentity(keys, studyUID, tenant.StudyIdentityJoined, id)
	if errors.Is(err, errStudySealLong) {
		return naming.PatientIdentity{}, sealBroken, nil
	}
	if err != nil {
		return naming.PatientIdentity{}, sealNone, err
	}
	kept, err := si.KeepStudyIdentity(ctx, studyUID, tenant.StudyIdentityJoined, sealed, p.now())
	if err != nil {
		return naming.PatientIdentity{}, sealNone, err
	}
	return p.openKept(ctx, studyUID, tenant.StudyIdentityJoined, kept)
}

// keepStudySeal keeps id as the identity the study of archived UID
// studyUID was named by, once its files are committed, unless one is
// kept: so a later reception's file of the study that lacks or adds the
// issuer can be given it. It never fails the archive the files are already
// committed by: a seal not kept is logged, and the study's later files are
// judged without it, holding what nothing proves.
func (p *Pipeline) keepStudySeal(ctx context.Context, studyUID string, id naming.PatientIdentity) {
	si, ok := p.store.(tenant.StudyIdentities)
	if !ok || id.PatientID == "" {
		return
	}
	if _, found, err := si.StudyIdentity(ctx, studyUID, tenant.StudyIdentityNamed); err != nil || found {
		if err != nil {
			p.log.Warn("a study's identity could not be read to keep it", "reason", safe(err))
		}
		return
	}
	keys, err := p.deidKeys(ctx)
	if err != nil {
		p.log.Warn("a study's identity could not be sealed", "reason", safe(err))
		return
	}
	sealed, err := sealStudyIdentity(keys, studyUID, tenant.StudyIdentityNamed, id)
	if errors.Is(err, errStudySealLong) {
		return
	}
	if err != nil {
		p.log.Warn("a study's identity could not be sealed", "reason", safe(err))
		return
	}
	if _, err := si.KeepStudyIdentity(ctx, studyUID, tenant.StudyIdentityNamed, sealed, p.now()); err != nil {
		p.log.Warn("a study's identity could not be kept", "reason", safe(err))
	}
}
