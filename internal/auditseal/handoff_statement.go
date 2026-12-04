// SPDX-License-Identifier: Apache-2.0

package auditseal

import (
	"crypto/ed25519"
	"encoding/hex"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/secret"
)

// The audit log's signed checkpoints vouch only for the log. Every other
// row of a tenant's export (its holds, corrections, secrets, hidden marks)
// is under the transfer key alone, which whoever holds it can open, edit
// and seal again. So the exporting installation also signs, with its newest
// audit key, one statement over the whole
// export: what it is, who made it, of which tenant, when, the SHA-256 of
// its database's section (every row, every count, its recovery point) and
// what it found of the audit log (HandOff). The import verifies it under
// the key whose fingerprint it checked (HandOff.Fingerprint) before
// writing anything, so a match of that fingerprint vouches for every row,
// not only for the log.

// statementDomain begins the text a statement's signature covers, so a
// signature over it can never be taken for one over a checkpoint, whose
// signed text begins with a length (auditchain.Checkpoint.SignedText), or
// over anything else the key signs.
const statementDomain = "nopacs tenant export statement v1\n"

// StatementSignature is the exporting installation's signature over an
// export's statement: the version of its audit key that signed and the
// pure Ed25519 signature (RFC 8032 5.1.6), hex.
type StatementSignature struct {
	KeyVersion uint32 `json:"key_version"`
	Signature  string `json:"signature"`
}

// signingVersion returns the version of the HandOff's newest key, the key
// Fingerprint names and the statement is signed with: the one `nopacs audit
// public-key` writes on the exporting installation, so the fingerprint an
// operator learns there is the one the import checks. The statement covers
// the HandOff's whole list of keys, so its signature vouches for every
// older key the log's checkpoints were signed with.
func (h HandOff) signingVersion() (uint32, error) {
	keys, err := h.publicKeys()
	if err != nil {
		return 0, err
	}
	version := uint32(0)
	for v := range keys {
		version = max(version, v)
	}
	if h.Last != nil && h.Last.KeyVersion > version {
		return 0, fault.New(fault.Invalid, "the export carries no audit public key of the version that signs its last checkpoint")
	}
	return version, nil
}

// SignStatement signs statement, the text of an export (the caller builds
// it from everything the export holds), with the key file's audit key of
// the version h's Fingerprint names, so the one fingerprint an importer
// checks covers both the log and the statement.
func SignStatement(keys *secret.Keys, h HandOff, statement []byte) (StatementSignature, error) {
	version, err := h.signingVersion()
	if err != nil {
		return StatementSignature{}, err
	}
	d, err := keys.DeriveVersion(secret.AuditSeal, version)
	if err != nil {
		return StatementSignature{}, err
	}
	s, err := d.Signer()
	if err != nil {
		return StatementSignature{}, err
	}
	sig, err := s.Sign(append([]byte(statementDomain), statement...))
	if err != nil {
		return StatementSignature{}, fault.Wrap(fault.Internal, err, "auditseal: the export's statement cannot be signed")
	}
	return StatementSignature{KeyVersion: version, Signature: hex.EncodeToString(sig)}, nil
}

// VerifyStatement checks sig over statement under h's key that its
// Fingerprint names. Anything else, a signature missing, of another
// version or not checking, is Invalid: the file is not what the
// installation of that key exported.
func (h HandOff) VerifyStatement(sig *StatementSignature, statement []byte) error {
	bad := fault.New(fault.Invalid, "the export's signature does not check under its installation's audit key: "+
		"the file was changed after the export, and is not imported")
	if sig == nil {
		return fault.New(fault.Invalid, "the export carries no signature of its installation over its contents, and is not imported")
	}
	version, err := h.signingVersion()
	if err != nil {
		return err
	}
	keys, err := h.publicKeys()
	if err != nil {
		return err
	}
	raw, err := hex.DecodeString(sig.Signature)
	if err != nil || sig.KeyVersion != version || len(raw) != ed25519.SignatureSize {
		return bad
	}
	if !ed25519.Verify(keys[version], append([]byte(statementDomain), statement...), raw) {
		return bad
	}
	return nil
}
