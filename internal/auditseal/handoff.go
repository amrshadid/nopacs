// SPDX-License-Identifier: Apache-2.0

package auditseal

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/auditchain"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
)

// A tenant handed to another installation takes its audit log with it, and
// the log's checkpoints are signed with the exporting installation's key.
// The export seals the whole log under that key first (Sealer.HandOff), so
// every entry it carries is in a signed checkpoint, then verifies it whole
// against the key file's public keys and the anchor the master keeps of it
// (HandOffCheck), refusing a log that does not verify, and writes into the
// export's header what it found: the last checkpoint with its signature and
// the exporting installation's audit public keys.
//
// The transfer key is symmetric: whoever holds it can open the export, edit
// it and seal it again, so it says nothing of who made the file. What ties
// the log to the exporting installation is its signature. The import
// recomputes the whole chain from the rows the file carries (SourceChain):
// every head, range, previous digest and signature under the header's
// public keys, and refuses the file unless the chain ends at the signed
// last checkpoint the header names and holds the counts the header gives.
// An edited entry changes a head, so it no longer reaches a signed
// checkpoint; a header edited to name another key and checkpoints signed
// anew is the one case left, which the key's fingerprint answers: the
// import refuses any other than the one the exporting installation shows
// (--source-audit-key), and records it in its audit entry. That is the
// exporting installation's newest key, which signs a statement over the
// whole export and the header's list of keys (SignStatement), so that match
// vouches for every row the file carries, not only for the log; an import
// without it (--unverified-source) checks only that the file agrees with
// itself, and says so.
//
// The import then keeps every entry, writes a marker entry of its own
// (HandOffMethod) and seals the whole log again under its own key
// (SealWhole), so from the import on the target's chain vouches for every
// entry and its verification needs no other installation's keys. The
// exporting installation's last checkpoint, signed, and its key's
// fingerprint are kept in the import's audit entry, which the target's
// installation log seals, so the two chains are tied for an auditor.

// HandOffMethod is the method of the entry an import writes, as the server
// (ServerUser), at the end of a log it took from another installation,
// before it seals the log again under its own key. Verify drops the ranges
// of the prunings written before it: they name seqs of the other
// installation's chain.
const HandOffMethod = "AuditHandOff"

// HandOff is what an export found of the tenant's audit log, written into
// the export's header and checked again by the import.
type HandOff struct {
	// Installation is the exporting installation, whose key signed the
	// checkpoints.
	Installation string `json:"installation"`
	// To is the seq of the log's last checkpoint, 0 for a log never sealed.
	To int64 `json:"to_seq"`
	// Digest is that checkpoint's digest, hex; empty for none.
	Digest string `json:"digest"`
	// Entries and Checkpoints count the sealed entries the verification
	// recomputed (those retention pruned are gone) and the checkpoints.
	Entries     int64 `json:"entries"`
	Checkpoints int64 `json:"checkpoints"`
	// Unsealed counts the entries no checkpoint covered when the export
	// checked the log, which it had sealed just before: 0 unless a request
	// wrote one in between.
	Unsealed int64 `json:"unsealed"`
	// Keys are the exporting installation's audit public keys, every
	// version, so a checkpoint signed under an older one checks.
	Keys []HandOffKey `json:"keys"`
	// Last is the last checkpoint, signed; nil for a log never sealed.
	Last *HandOffCheckpoint `json:"last,omitempty"`
}

// HandOffKey is one version of the exporting installation's audit public
// key.
type HandOffKey struct {
	// Version is the installation key's version.
	Version uint32 `json:"version"`
	// Key is the Ed25519 public key (RFC 8032 5.1.5), base64.
	Key string `json:"key"`
}

// HandOffCheckpoint is a checkpoint as its signed text holds it, with its
// signature: Installation and Log are the HandOff's and the tenant's id.
type HandOffCheckpoint struct {
	From       int64     `json:"from_seq"`
	To         int64     `json:"to_seq"`
	Head       string    `json:"head"`
	Previous   string    `json:"previous"`
	Time       time.Time `json:"time"`
	KeyVersion uint32    `json:"key_version"`
	Signature  string    `json:"signature"`
}

// handOffCheckpoint returns c as a HandOff carries it.
func handOffCheckpoint(c master.AuditCheckpoint) *HandOffCheckpoint {
	return &HandOffCheckpoint{From: c.From, To: c.To, Head: hex.EncodeToString(c.Head[:]), Previous: hex.EncodeToString(c.Previous[:]),
		Time: c.Time.UTC(), KeyVersion: c.KeyVersion, Signature: hex.EncodeToString(c.Signature)}
}

// checkpoint returns c as the chain signs it, for the installation and log
// given; an error when a field does not decode.
func (c HandOffCheckpoint) checkpoint(installation, log string) (auditchain.Checkpoint, error) {
	head, err1 := hex.DecodeString(c.Head)
	prev, err2 := hex.DecodeString(c.Previous)
	sig, err3 := hex.DecodeString(c.Signature)
	if err1 != nil || err2 != nil || err3 != nil || len(head) != 32 || len(prev) != 32 || c.From < 1 || c.To < c.From {
		return auditchain.Checkpoint{}, fault.New(fault.Invalid, "the export's last audit checkpoint is not in its form")
	}
	return auditchain.Checkpoint{Installation: installation, Log: log, From: uint64(c.From), To: uint64(c.To), //nolint:gosec // G115: checked above.
		Head: auditchain.Digest(head), Previous: auditchain.Digest(prev), Time: c.Time, KeyVersion: c.KeyVersion, Signature: sig}, nil
}

// publicKeys returns the HandOff's keys by version; an error when one does
// not decode.
func (h HandOff) publicKeys() (auditchain.PublicKeys, error) {
	out := auditchain.PublicKeys{}
	for _, k := range h.Keys {
		b, err := base64.StdEncoding.DecodeString(k.Key)
		if err != nil || len(b) != ed25519.PublicKeySize {
			return nil, fault.New(fault.Invalid, "an audit public key of the export is not an Ed25519 key")
		}
		out[k.Version] = ed25519.PublicKey(b)
	}
	if len(out) == 0 {
		return nil, fault.New(fault.Invalid, "the export carries no audit public key of its installation")
	}
	return out, nil
}

// Fingerprint returns the fingerprint (KeyFingerprint) of the HandOff's
// newest key, which signs the export's statement (SignStatement): the key
// `nopacs audit public-key` writes on the exporting installation. The
// statement covers the HandOff's list of keys and its last checkpoint, so
// a match vouches for the older keys and, through them, the whole chain.
func (h HandOff) Fingerprint() (string, error) {
	version, err := h.signingVersion()
	if err != nil {
		return "", err
	}
	keys, err := h.publicKeys()
	if err != nil {
		return "", err
	}
	return KeyFingerprint(keys[version])
}

// KeyFingerprint returns the SHA-256, hex, of an audit public key's
// SubjectPublicKeyInfo in DER (RFC 8410): what
// `openssl pkey -pubin -outform DER | sha256sum` gives for the key's PEM,
// so a person compares the two installations' keys with a tool of their own.
func KeyFingerprint(pub ed25519.PublicKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", fault.Wrap(fault.Invalid, err, "the audit public key cannot be encoded")
	}
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:]), nil
}

// maxHandOffProblems is how many problems a refused hand-off names.
const maxHandOffProblems = 5

// HandOffCheck verifies the whole of a tenant's audit log before it is
// handed over: every checkpoint and entry, with the public keys of keys
// (never read from the database checked), against anchors, the anchors the
// master keeps of the log (nil when the caller has none to give). A log
// with any problem but a stalled seal is refused as Precondition, naming
// the first problems by kind and seq, never an entry's content. It returns
// what it found, with the public keys and the last checkpoint signed.
func HandOffCheck(ctx context.Context, st master.AuditSealReads, keys *secret.Keys, installation, log string,
	anchors []master.AuditAnchor) (HandOff, error) {
	pub, err := PublicKeys(keys, installation)
	if err != nil {
		return HandOff{}, err
	}
	out := HandOff{Installation: installation}
	for _, k := range pub {
		out.Keys = append(out.Keys, HandOffKey{Version: k.Version, Key: base64.StdEncoding.EncodeToString(k.Key)})
	}
	var problems []Problem
	o := VerifyOptions{Installation: installation, Log: log, Keys: pub, Anchors: anchors, Now: time.Now()}
	for {
		r, err := Verify(ctx, st, o)
		if err != nil {
			return HandOff{}, err
		}
		out.Entries += r.EntriesChecked
		out.Checkpoints += r.CheckpointsChecked
		out.Unsealed = r.Unsealed
		if r.Last != nil {
			out.To, out.Digest, out.Last = r.Last.To, hex.EncodeToString(r.Last.Digest[:]), handOffCheckpoint(*r.Last)
		}
		for _, p := range r.Problems {
			if p.Kind != SealingStalled {
				problems = append(problems, p)
			}
		}
		if r.NextSeq == 0 {
			break
		}
		// The anchors and the values kept outside are of the whole log:
		// checked once, by the first call.
		o.From, o.Anchors = r.NextSeq, nil
	}
	if len(problems) > 0 {
		return HandOff{}, fault.New(fault.Precondition, "the tenant's audit log does not verify, so it is not handed over: "+
			describe(problems)+"; verify the log (nopacs audit verify) and settle it first")
	}
	return out, nil
}

// describe names problems by kind and seq, at most maxHandOffProblems.
func describe(ps []Problem) string {
	var b strings.Builder
	for i, p := range ps {
		if i == maxHandOffProblems {
			b.WriteString(", and " + strconv.Itoa(len(ps)-i) + " more")
			break
		}
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(kindName(p.Kind) + " at seq " + strconv.FormatInt(p.Seq, 10) + " (" + p.Detail + ")")
	}
	return b.String()
}

// kindName names a problem's kind as the contract does, in words.
func kindName(k ProblemKind) string {
	switch k {
	case ChainBroken:
		return "chain broken"
	case EntryMissing:
		return "entry missing"
	case BadSignature:
		return "bad signature"
	case OutOfLine:
		return "out of line"
	case AnchorDisagrees:
		return "anchor disagrees"
	case RolledBack:
		return "rolled back"
	case SealingStalled:
		return "sealing stalled"
	}
	return "unknown"
}

// Signer returns the installation's audit signer: the key derived from the
// key file's newest version, which the sealing pass signs with.
func Signer(keys *secret.Keys) (auditchain.Signer, error) {
	derived, err := keys.Derive(secret.AuditSeal)
	if err != nil {
		return nil, err
	}
	return derived.Signer()
}

// SealWhole seals every entry of a log not yet sealed, checkpoint after
// checkpoint, until none is left, and returns the log's latest checkpoint
// and whether it has one. An entry that cannot be encoded is an
// *UnencodableError and seals nothing past it.
func SealWhole(ctx context.Context, st master.AuditSeals, installation, log string, signer auditchain.Signer,
	now func() time.Time) (master.AuditCheckpoint, bool, error) {
	before := int64(-1)
	for {
		last, ok, err := SealLog(ctx, st, installation, log, signer, now, nil)
		if err != nil {
			return last, ok, err
		}
		left, err := st.CountUnsealedAudit(ctx)
		if err != nil || left == 0 {
			return last, ok, err
		}
		if last.To == before {
			return last, ok, fault.New(fault.Internal, "auditseal: the log's unsealed entries are not being sealed")
		}
		before = last.To
		if err := ctx.Err(); err != nil {
			return last, ok, err
		}
	}
}

// HandOffMarker returns the entry an import writes at the end of the log
// it took over, before it seals the log again: made by the server, naming
// the installation the log came from, that installation's last checkpoint,
// and whether the export's signing key was checked against a fingerprint
// learned from that installation (verified, with key the fingerprint it
// matched; key is empty when it was not). The tenant's own log so says, as
// the installation's does, whether its source was proven.
func HandOffMarker(id string, at time.Time, tenantName string, h HandOff, verified bool, key string) master.AuditEntry {
	if !verified {
		key = ""
	}
	return master.AuditEntry{ID: id, Time: at, LocalUser: ServerUser, RemoteAddress: "local", Method: HandOffMethod, TenantName: tenantName,
		Object: "audit", Outcome: master.OutcomeDone,
		Reason: "the log was taken over from installation " + h.Installation + " and is sealed again from here under this installation's key",
		Details: map[string]string{"from_installation": h.Installation, "source_to_seq": strconv.FormatInt(h.To, 10), "source_digest": h.Digest,
			"source_verified": strconv.FormatBool(verified), "source_key": key}}
}
