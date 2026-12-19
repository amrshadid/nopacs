// SPDX-License-Identifier: Apache-2.0

package secret

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"strconv"

	"github.com/amrshadid/nopacs/internal/fault"
)

// Purpose names what a derived key is for. Each purpose has one fixed label,
// the HKDF info string (RFC 5869 2.3), so two purposes never derive the same
// key from one installation key, and a key derived for one use is refused by
// the code of another. The set is closed: a value outside the constants below
// derives nothing, so no caller can pass a label of its own and collide with
// one of these.
type Purpose uint8

// The purposes. A label is never changed once a key derived under it has
// been used: the audit's signatures and the backups made under it would no
// longer verify or open. A new use, or a new version of one, takes a new
// constant and a new label.
const (
	// AuditSeal derives the Ed25519 seed (RFC 8032 5.1.5) that signs the
	// audit log's checkpoints.
	AuditSeal Purpose = iota + 1
	// Backup derives the key from which each backup file's own key is
	// derived, with the file's random salt (see NewBackupWriter).
	Backup
	// ConfirmToken derives the HMAC-SHA-256 key (RFC 2104) of the token a
	// delete's preview gives (see MAC), so only the server makes one.
	ConfirmToken
	// CorrectionRecord derives the HMAC-SHA-256 key (RFC 2104) that
	// authenticates each correction record a correction writes on a
	// storage (see RecordMAC), so a record written by anyone who can write
	// to the storage but does not hold the key file is told apart.
	CorrectionRecord
	// OwnerRecord derives the HMAC-SHA-256 key (RFC 2104) that
	// authenticates the owner record of a tenant on each of its storages
	// (see OwnerMAC), so a record naming this installation that someone
	// who can write to the storage but does not hold the key file put
	// there is told apart, and treated as another owner's.
	OwnerRecord
	// HoldRecord derives the HMAC-SHA-256 key (RFC 2104) that authenticates
	// each hold record on a storage (see HoldMAC): a key of its own, so a
	// hold record's MAC is never a correction record's, whatever the two
	// encodings have in common.
	HoldRecord
	// DownloadLink derives the HMAC-SHA-256 key (RFC 2104) that signs a
	// download link (see LinkMAC): a key of its own, so a link's signature
	// is never a delete's confirm token, which a caller holding one could
	// otherwise present as the other.
	DownloadLink
	// AuditURL derives the HMAC-SHA-256 key (RFC 2104) of the digest an
	// audit entry records in place of a peer URL's path and query (see
	// URLMAC), where a platform may have put a token: keyed, so a short
	// token cannot be recovered from an exported entry by trying every
	// value, while two entries of one URL still carry the same digest.
	AuditURL
	// RequestFingerprint derives the HMAC-SHA-256 key (RFC 2104) of the
	// fingerprint a claim of an idempotency key keeps of its request (see
	// FingerprintMAC): keyed, so a request that carried a secret or a
	// patient's values is never kept as a plain hash anyone holding the
	// database could test guesses against, while the same request sent
	// again still gives the same fingerprint.
	RequestFingerprint
	// RetrieveStudy derives the HMAC-SHA-256 key (RFC 2104) of the key a
	// retrieve keeps for each study it asks for (see DerivedKey.StudyMAC):
	// a key of its own, so a study key is never a delete's confirm token
	// or any other MAC, whatever the messages have in common.
	RetrieveStudy
	// KeyRequestCode derives the HMAC-SHA-256 key (RFC 2104) a key request's
	// code is made with, from the request's id (see RequestCodeMAC): keyed,
	// so the code can be made again for the asker while a copy of the
	// database without the key file cannot tell it.
	KeyRequestCode
	// KeyRequestDigest derives the HMAC-SHA-256 key (RFC 2104) of the digest
	// the master keeps of a key request's code (see RequestDigestMAC): keyed,
	// so the 34.5 bits of a code cannot be tried one by one against a copy
	// of the database, and a key of its own, so the digest is never the code.
	KeyRequestDigest
	// SearchCursor derives the key from which each sealed page token's own
	// AES-256-GCM key (NIST SP 800-38D) is derived, with the token's random
	// salt (see SealCursor): a page token of an ordered search holds the
	// sort values of a row, read from its files, and tokens end up in logs
	// and URLs, so it is sealed, both unreadable and tamper-proof.
	SearchCursor
	// MaskDateShift derives the HMAC-SHA-256 key (RFC 2104) of each masked
	// key's own secret, from which the shift of a patient's dates that key
	// is shown is made (see MaskShiftSecret): one secret per key, so two
	// keys are never shown the same shift and cannot learn a date by
	// comparing what each was shown, and none from the tenant's own date
	// key, so a mask's shift never tells a reception's.
	MaskDateShift
)

// labels holds each purpose's HKDF info string, in ASCII.
var labels = map[Purpose]string{ //nolint:gosec // G101: public HKDF info strings (RFC 5869 2.3), not credentials.
	AuditSeal:          "nopacs/audit-seal/v1",
	Backup:             "nopacs/backup/v1",
	ConfirmToken:       "nopacs/confirm-token/v1",
	CorrectionRecord:   "nopacs/correction-record/v1",
	OwnerRecord:        "nopacs/owner-record/v1",
	HoldRecord:         "nopacs/hold-record/v1",
	DownloadLink:       "nopacs/download-link/v1",
	AuditURL:           "nopacs/audit-url/v1",
	RequestFingerprint: "nopacs/request-fingerprint/v1",
	RetrieveStudy:      "nopacs/retrieve-study/v1",
	KeyRequestCode:     "nopacs/key-request-code/v1",
	KeyRequestDigest:   "nopacs/key-request-digest/v1",
	SearchCursor:       "nopacs/search-cursor/v1",
	MaskDateShift:      "nopacs/mask-date-shift/v1",
}

// derivedSize is the length of every derived key: 32 bytes, which is the
// Ed25519 seed's length and AES-256's key length.
const derivedSize = 32

// Label returns p's HKDF info string, or "" for a value that is not one of
// the purposes.
func (p Purpose) Label() string { return labels[p] }

// extract is HKDF-Extract with SHA-256 and no salt (RFC 5869 2.2): the salt
// is then HashLen zero bytes. A salt adds strength when the input keying
// material is not uniformly random; a key file's key is 32 bytes from the
// system's random source, so the extract only puts it in the form Expand
// takes.
func extract(key []byte) ([]byte, error) {
	return hkdf.Extract(sha256.New, key, nil)
}

// DerivedKey is a key derived from one version of the installation key for
// one purpose. It is made only by Keys.Derive and Keys.DeriveVersion and used
// only through this package's functions for its purpose, so the key's bytes
// never leave the package. Like Keys, it prints a fixed text in every form,
// and its key sits two pointers deep (see Keys for why one is not enough).
type DerivedKey struct {
	d *derived
}

// derived is what DerivedKey points to. The key is behind a pointer of its
// own, so fmt, once it has followed the pointer to derived, prints an
// address for it.
type derived struct {
	purpose Purpose
	version uint32
	key     *[derivedSize]byte
}

// text is the fixed text DerivedKey prints as.
func (d DerivedKey) text() string {
	if d.d == nil {
		return "secret.DerivedKey{}"
	}
	return "secret.DerivedKey{" + d.d.purpose.Label() + ", version " + strconv.FormatUint(uint64(d.d.version), 10) + "}"
}

// Format writes a fixed text in place of the key, for every verb.
func (d DerivedKey) Format(f fmt.State, _ rune) {
	_, _ = io.WriteString(f, d.text())
}

// LogValue gives log/slog the same fixed text.
func (d DerivedKey) LogValue() slog.Value {
	return slog.StringValue(d.text())
}

// Purpose returns what the key was derived for.
func (d *DerivedKey) Purpose() Purpose {
	if d == nil || d.d == nil {
		return 0
	}
	return d.d.purpose
}

// Version returns the version of the installation key it was derived from.
// A record made with a derived key stores this number, so the right key is
// derived again after a newer version has been added to the key file.
func (d *DerivedKey) Version() uint32 {
	if d == nil || d.d == nil {
		return 0
	}
	return d.d.version
}

// pinned are the purposes whose key must stay what it was when a version is
// added to the key file, because what is made with it is compared with what
// was made before and keeps no version of its own: a masked key is shown one
// shift of a patient's dates, and a second shift beside it would let the two
// be compared (MaskDateShift); and a retrieve is refused while another that
// has not ended asks for the same study, which is told by their study keys
// (RetrieveStudy). Every other purpose either keeps its version beside what
// it made, which is checked with that version for good, or makes what is good
// for a short time only, is taken under the newest version alone and is made
// again (ConfirmToken, and those of onlyNewest).
var pinned = map[Purpose]bool{MaskDateShift: true, RetrieveStudy: true}

// Derive returns the key for purpose p derived from the installation key's
// highest version, the one Seal uses, or, for a purpose pinned to the version
// it began with, from the lowest the file holds:
//
//	HKDF-SHA-256(IKM = the version's 32-byte key, salt = none,
//	             info = p.Label(), L = 32)
//
// as RFC 5869 defines it. The same key file gives the same key on every run,
// so a signature made before a restart verifies after it.
func (k *Keys) Derive(p Purpose) (*DerivedKey, error) {
	if pinned[p] {
		return k.DeriveVersion(p, k.firstVersion())
	}
	return k.DeriveVersion(p, k.SealVersion())
}

// firstVersion returns the lowest key version the file holds, or 0 for none.
// No command removes a line from a key file, so it is the version the
// installation began with.
func (k *Keys) firstVersion() uint32 {
	if v := k.VersionNumbers(); len(v) > 0 {
		return v[0]
	}
	return 0
}

// DeriveVersion is Derive from a given version of the installation key, for
// checking or opening what an older version made. A version the key file
// does not hold is NotFound; a value that is not a purpose is Internal, a
// mistake in the calling code.
func (k *Keys) DeriveVersion(p Purpose, version uint32) (*DerivedKey, error) {
	label, ok := labels[p]
	if !ok {
		return nil, fault.New(fault.Internal, "secret: "+strconv.Itoa(int(p))+" is not a purpose a key is derived for")
	}
	r := k.ring()
	if r == nil {
		return nil, fault.New(fault.Internal, "secret: no key is loaded")
	}
	prk, ok := r.prks[version]
	if !ok {
		return nil, fault.New(fault.NotFound, "secret: the key file holds no key version "+strconv.FormatUint(uint64(version), 10))
	}
	out, err := hkdf.Expand(sha256.New, prk[:], label, derivedSize)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "secret: a key cannot be derived")
	}
	d := &derived{purpose: p, version: version, key: new([derivedSize]byte)}
	copy(d.key[:], out)
	clear(out)
	return &DerivedKey{d: d}, nil
}

// need returns d's contents when d was derived for p, and an Internal error
// otherwise: a key derived for one purpose is never used for another.
func (d *DerivedKey) need(p Purpose) (*derived, error) {
	if d == nil || d.d == nil {
		return nil, fault.New(fault.Internal, "secret: no derived key")
	}
	if d.d.purpose != p {
		return nil, fault.New(fault.Internal, "secret: a key derived for "+d.d.purpose.Label()+" is used for "+p.Label())
	}
	return d.d, nil
}

// MAC returns the HMAC-SHA-256 (RFC 2104) of message under d, which must
// have been derived for ConfirmToken.
func (d *DerivedKey) MAC(message []byte) ([]byte, error) {
	dd, err := d.need(ConfirmToken)
	if err != nil {
		return nil, err
	}
	return hmacSHA256(dd.key, message), nil
}

// StudyMAC returns the HMAC-SHA-256 (RFC 2104) of message under d, which
// must have been derived for RetrieveStudy: a key a confirm token's key
// cannot make or check.
func (d *DerivedKey) StudyMAC(message []byte) ([]byte, error) {
	dd, err := d.need(RetrieveStudy)
	if err != nil {
		return nil, err
	}
	return hmacSHA256(dd.key, message), nil
}

// hmacSHA256 returns the HMAC-SHA-256 (RFC 2104) of message under key.
func hmacSHA256(key *[derivedSize]byte, message []byte) []byte {
	m := hmac.New(sha256.New, key[:])
	m.Write(message)
	return m.Sum(nil)
}

// RecordMAC returns the HMAC-SHA-256 (RFC 2104) of message under the key
// derived for CorrectionRecord from the given version of the installation
// key. A writer passes SealVersion and stores the version beside the MAC; a
// reader passes the stored version, so a record written before a newer key
// version was added still verifies. A version the key file does not hold is
// NotFound. The derived key is made for the call and cleared after it, so
// its bytes never leave the package.
func (k *Keys) RecordMAC(version uint32, message []byte) ([]byte, error) {
	d, err := k.DeriveVersion(CorrectionRecord, version)
	if err != nil {
		return nil, err
	}
	dd, err := d.need(CorrectionRecord)
	if err != nil {
		return nil, err
	}
	defer clear(dd.key[:])
	return hmacSHA256(dd.key, message), nil
}

// OwnerMAC returns the HMAC-SHA-256 (RFC 2104) of message under the key
// derived for OwnerRecord from the given version of the installation key,
// as RecordMAC does for a correction record: a writer passes SealVersion
// and stores it beside the MAC, a reader passes the stored version. A
// version the key file does not hold is NotFound.
func (k *Keys) OwnerMAC(version uint32, message []byte) ([]byte, error) {
	d, err := k.DeriveVersion(OwnerRecord, version)
	if err != nil {
		return nil, err
	}
	dd, err := d.need(OwnerRecord)
	if err != nil {
		return nil, err
	}
	defer clear(dd.key[:])
	return hmacSHA256(dd.key, message), nil
}

// HoldMAC returns the HMAC-SHA-256 (RFC 2104) of message under the key
// derived for HoldRecord from the given version of the installation key,
// as RecordMAC does for a correction record: a writer passes SealVersion
// and stores it beside the MAC, a reader passes the stored version. A
// version the key file does not hold is NotFound.
func (k *Keys) HoldMAC(version uint32, message []byte) ([]byte, error) {
	d, err := k.DeriveVersion(HoldRecord, version)
	if err != nil {
		return nil, err
	}
	dd, err := d.need(HoldRecord)
	if err != nil {
		return nil, err
	}
	defer clear(dd.key[:])
	return hmacSHA256(dd.key, message), nil
}

// LinkMAC returns the HMAC-SHA-256 (RFC 2104) of message under the key
// derived for DownloadLink from the given version of the installation key,
// which must be the newest: the maker of a link passes SealVersion and puts
// it in the link, its checker the version the link names. An older version
// is NotFound, as one the key file does not hold is (see onlyNewest).
func (k *Keys) LinkMAC(version uint32, message []byte) ([]byte, error) {
	return k.newestMAC(DownloadLink, version, message)
}

// URLMAC returns the HMAC-SHA-256 (RFC 2104) of message under the key
// derived for AuditURL from the given version of the installation key, as
// RecordMAC does for a correction record: a writer passes SealVersion and
// records it beside the MAC, so a person holding the URL can have the
// server compute it again under the same version. A version the key file
// does not hold is NotFound.
func (k *Keys) URLMAC(version uint32, message []byte) ([]byte, error) {
	d, err := k.DeriveVersion(AuditURL, version)
	if err != nil {
		return nil, err
	}
	dd, err := d.need(AuditURL)
	if err != nil {
		return nil, err
	}
	defer clear(dd.key[:])
	return hmacSHA256(dd.key, message), nil
}

// FingerprintMAC returns the HMAC-SHA-256 (RFC 2104) of message under the
// key derived for RequestFingerprint from the given version of the
// installation key: a writer passes SealVersion and keeps it beside the
// MAC, so a request sent again is digested under the same version and
// compared, after a rotation too. A version the key file does not hold is
// NotFound.
func (k *Keys) FingerprintMAC(version uint32, message []byte) ([]byte, error) {
	d, err := k.DeriveVersion(RequestFingerprint, version)
	if err != nil {
		return nil, err
	}
	dd, err := d.need(RequestFingerprint)
	if err != nil {
		return nil, err
	}
	defer clear(dd.key[:])
	return hmacSHA256(dd.key, message), nil
}

// RequestCodeMAC returns the HMAC-SHA-256 (RFC 2104) of message under the
// key derived for KeyRequestCode from the given version of the
// installation key, which must be the newest: the bytes a key request's
// code is drawn from. Any other version is NotFound (see onlyNewest).
func (k *Keys) RequestCodeMAC(version uint32, message []byte) ([]byte, error) {
	return k.newestMAC(KeyRequestCode, version, message)
}

// RequestDigestMAC returns the HMAC-SHA-256 (RFC 2104) of message under
// the key derived for KeyRequestDigest from the given version of the
// installation key, which must be the newest: the digest of a key request's
// code the master keeps and compares. Any other version is NotFound (see
// onlyNewest).
func (k *Keys) RequestDigestMAC(version uint32, message []byte) ([]byte, error) {
	return k.newestMAC(KeyRequestDigest, version, message)
}

// onlyNewest returns nil for the version that seals and NotFound for any
// other. It guards what is good for a short time and grants something to
// whoever presents it: a download link, a key request's code, a page token.
// The key file is given a new version because someone may have seen the old
// one, and that person can make any of these under the version they saw, so
// nothing the server is handed over the network may be taken under it. What
// an honest caller held from before is asked for again.
func (k *Keys) onlyNewest(version uint32) error {
	if version == 0 || version != k.SealVersion() {
		return fault.New(fault.NotFound, "secret: key version "+strconv.FormatUint(uint64(version), 10)+" is not the newest the key file holds")
	}
	return nil
}

// newestMAC is purposeMAC for a purpose only the newest version is taken for.
func (k *Keys) newestMAC(p Purpose, version uint32, message []byte) ([]byte, error) {
	if err := k.onlyNewest(version); err != nil {
		return nil, err
	}
	return k.purposeMAC(p, version, message)
}

// MaskShiftSecret returns the HMAC-SHA-256 (RFC 2104) of message under the
// key derived for MaskDateShift from the lowest version of the installation
// key the file holds: a masked key's own secret, its shift of a patient's
// dates made from it, the same after a new version is added, so a key is
// shown the same dates before and after a rotation. A file with no key is an
// Internal error.
func (k *Keys) MaskShiftSecret(message []byte) ([]byte, error) {
	low := k.firstVersion()
	if low == 0 {
		return nil, fault.New(fault.Internal, "secret: no key is loaded")
	}
	return k.purposeMAC(MaskDateShift, low, message)
}

// purposeMAC returns the HMAC-SHA-256 of message under the key derived for
// p from version, made for the call and cleared after it, so its bytes
// never leave the package.
func (k *Keys) purposeMAC(p Purpose, version uint32, message []byte) ([]byte, error) {
	d, err := k.DeriveVersion(p, version)
	if err != nil {
		return nil, err
	}
	dd, err := d.need(p)
	if err != nil {
		return nil, err
	}
	defer clear(dd.key[:])
	return hmacSHA256(dd.key, message), nil
}

// Signer signs with an Ed25519 private key (RFC 8032) whose 32-byte seed is
// a key derived for AuditSeal. It prints a fixed text in every form, and the
// private key never leaves it: Public returns the public half, which is not
// secret and is what a verifier holds.
type Signer struct {
	s *signer
}

// signer is what Signer points to. The private key is behind a pointer of
// its own, as DerivedKey's is, so it sits two pointers deep.
type signer struct {
	version uint32
	private *[ed25519.PrivateKeySize]byte
}

// text is the fixed text Signer prints as.
func (s Signer) text() string {
	if s.s == nil {
		return "secret.Signer{}"
	}
	return "secret.Signer{Ed25519, key version " + strconv.FormatUint(uint64(s.s.version), 10) + "}"
}

// Format writes a fixed text in place of the key, for every verb.
func (s Signer) Format(f fmt.State, _ rune) {
	_, _ = io.WriteString(f, s.text())
}

// LogValue gives log/slog the same fixed text.
func (s Signer) LogValue() slog.Value {
	return slog.StringValue(s.text())
}

// Signer returns the Ed25519 signer whose seed is d (RFC 8032 5.1.5). d must
// have been derived for AuditSeal.
func (d *DerivedKey) Signer() (*Signer, error) {
	dd, err := d.need(AuditSeal)
	if err != nil {
		return nil, err
	}
	private := ed25519.NewKeyFromSeed(dd.key[:])
	s := &signer{version: dd.version, private: new([ed25519.PrivateKeySize]byte)}
	copy(s.private[:], private)
	clear(private)
	return &Signer{s: s}, nil
}

// KeyVersion returns the version of the installation key the signer's seed
// was derived from, which a signed record stores so a verifier picks the
// matching public key.
func (s *Signer) KeyVersion() uint32 {
	if s == nil || s.s == nil {
		return 0
	}
	return s.s.version
}

// Public returns the signer's Ed25519 public key, 32 bytes (RFC 8032 5.1.5).
func (s *Signer) Public() ed25519.PublicKey {
	if s == nil || s.s == nil {
		return nil
	}
	// The second half of an Ed25519 private key is its public key (RFC 8032
	// 5.1.5, as crypto/ed25519 lays it out).
	return ed25519.PublicKey(bytes.Clone(s.s.private[ed25519.SeedSize:]))
}

// Sign returns the 64-byte pure Ed25519 signature of message (RFC 8032
// 5.1.6; not Ed25519ph, so a verifier such as openssl pkeyutl -rawin checks
// it over the message itself).
func (s *Signer) Sign(message []byte) ([]byte, error) {
	if s == nil || s.s == nil {
		return nil, fault.New(fault.Internal, "secret: no signer")
	}
	return ed25519.Sign(s.s.private[:], message), nil
}
