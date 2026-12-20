// SPDX-License-Identifier: Apache-2.0

package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/amrshadid/nopacs/internal/core/layout"
)

// Format is the version of both records' form.
const Format = 1

// The bounds of a record, which keep what a hostile or damaged storage
// object can make a reader hold.
const (
	// MaxBytes is the most bytes a record is read from.
	MaxBytes = 16 << 20
	// MaxSeries is the most series a correction record names.
	MaxSeries = 100000
	// MaxInstances is the most instance UIDs an instance delete's record
	// names.
	MaxInstances = 100000
	// MaxEdits is the most instances an edit's record names: the most one
	// edit changes (tenant.MaxEditInstances), with room to spare.
	MaxEdits = 10000
)

// ErrFormat is returned, wrapped, for a record that is not in the form this
// package writes or that breaks one of its rules.
var ErrFormat = errors.New("record: not a valid record")

// Kind is what a correction does.
type Kind string

// The kinds of correction.
const (
	// KindDelete hides and, after its grace, removes a patient, study,
	// series or instance.
	KindDelete Kind = "delete"
	// KindRelabel gives a patient, study or series another label.
	KindRelabel Kind = "relabel"
	// KindReplace swaps one instance's bytes for a later revision.
	KindReplace Kind = "replace"
	// KindEdit gives each instance of a patient, study, series or instance
	// a later revision whose named attributes were set, changed or removed.
	KindEdit Kind = "edit"
)

// The levels a correction targets: Correction.Level for a delete,
// Relabel.Level for a relabel.
const (
	LevelPatient  = "patient"
	LevelStudy    = "study"
	LevelSeries   = "series"
	LevelInstance = "instance"
)

// Series names a series a correction touches, by the labels it had when the
// correction was made, its Series Instance UID and its study's Study
// Instance UID, which never change: a restore that applies the record
// knows by them which arrivals are of what the correction removed.
type Series struct {
	// Patient, Study and Series are the labels.
	Patient string `json:"patient"`
	Study   string `json:"study"`
	Series  string `json:"series"`
	// StudyUID is the Study Instance UID of the series' study.
	StudyUID string `json:"study_uid"`
	// SeriesUID is the series' Series Instance UID.
	SeriesUID string `json:"series_uid"`
}

// Relabel says which label a relabel changes.
type Relabel struct {
	// Level is LevelPatient, LevelStudy or LevelSeries.
	Level string `json:"level"`
	// From and To are the label before and after at that level.
	From string `json:"from"`
	To   string `json:"to"`
}

// Replacement says which instance a replace changes and how.
type Replacement struct {
	// SOPInstanceUID names the instance.
	SOPInstanceUID string `json:"sop_instance_uid"`
	// OldRevision and NewRevision are the revisions before and after.
	OldRevision int `json:"old_revision"`
	NewRevision int `json:"new_revision"`
	// OldSHA256 and NewSHA256 are the checksums of the two revisions'
	// bytes, in lowercase hex. An edit's NewSHA256 is empty until it is
	// published: its new revisions are written after its record.
	OldSHA256 string `json:"old_sha256"`
	NewSHA256 string `json:"new_sha256"`
	// SeriesUID is, for an edit, the Series Instance UID of the instance's
	// series, one of the record's; empty for a replace, which is of one series.
	SeriesUID string `json:"series_uid,omitempty"`
}

// Purge sums what a purge did on this storage, by what the storage said of
// each object it was asked to remove.
type Purge struct {
	// Removed counts objects whose bytes are gone from this storage.
	Removed int64 `json:"removed"`
	// Hidden counts objects a versioned bucket no longer lists while it
	// keeps older versions.
	Hidden int64 `json:"hidden"`
	// Retained counts objects the storage's own retention refused to remove.
	Retained int64 `json:"retained"`
	// Unknown counts objects whose outcome the storage did not say.
	Unknown int64 `json:"unknown"`
	// RetainUntil is when the storage's retention ends, when it said.
	RetainUntil time.Time `json:"retain_until,omitzero"`
}

// Correction is the record of one correction on one storage.
type Correction struct {
	// Format is Format.
	Format int `json:"format"`
	// ID is the operation id, a ULID in lowercase (layout.ValidOperationID).
	ID string `json:"id"`
	// Kind says what the correction does.
	Kind Kind `json:"kind"`
	// Level is what a delete removes, or what an edit names: LevelPatient,
	// LevelStudy, LevelSeries or LevelInstance. Empty for a relabel or a
	// move, whose level is its Relabel's or Move's, and for a replace, which
	// is of one instance.
	Level string `json:"level,omitempty"`
	// State says how far it got.
	State State `json:"state"`
	// ReasonSHA256 is the SHA-256 of the reason text, in lowercase hex.
	ReasonSHA256 string `json:"reason_sha256"`
	// Created is when the correction was made.
	Created time.Time `json:"created"`
	// CommittedAt is when it was published; zero until then. The grace runs
	// from it.
	CommittedAt time.Time `json:"committed_at,omitzero"`
	// PurgeAfter is when what it replaced may be removed, fixed when it was
	// published.
	PurgeAfter time.Time `json:"purge_after,omitzero"`
	// Series are the series on this storage the correction touches.
	Series []Series `json:"series"`
	// Instances are the SOP Instance UIDs an instance delete removes, in
	// byte order; empty for a delete of a whole series or more.
	Instances []string `json:"instances,omitempty"`
	// Relabel is set for a relabel.
	Relabel *Relabel `json:"relabel,omitempty"`
	// Replace is set for a replace.
	Replace *Replacement `json:"replace,omitempty"`
	// Move is set for a move.
	Move *Move `json:"move,omitempty"`
	// Edits are, for an edit, the instances of the record's series it gives a
	// new revision, in byte order of SOP Instance UID.
	Edits []Replacement `json:"edits,omitempty"`
	// Purge is what the purge did here, set once it has begun.
	Purge *Purge `json:"purge,omitempty"`
	// TargetIDs are the stable ids of the correction's target and the rows
	// above it, as the database recorded them when the correction was
	// made, so a correction a restore rebuilds from this record, with no
	// row, names the ids its events carry. Nil in a record written before
	// they were kept, and for a target the catalog gave no ids.
	TargetIDs *CatalogIDs `json:"target_ids,omitempty"`
	// ToID is the id of the patient a move or a merge goes to, or of the
	// study a move's destination names; empty for any other correction.
	ToID string `json:"to_id,omitempty"`
	// RejectionID is, for a delete a rejection note made, the rejection's id,
	// so a restore that makes the delete from this record, with no row, keeps
	// it the rejection's: undone with it, and no longer naming its instances
	// once a purge that ran by itself removed them. Empty for any other
	// correction, and in a record written before it was kept.
	RejectionID string `json:"rejection_id,omitempty"`
	// ManualPurge says only a person purges such a delete.
	ManualPurge bool `json:"manual_purge,omitempty"`
	// KeyVersion is the version of the installation key the MAC's key is
	// derived from, so a record written before a newer version was added
	// still verifies.
	KeyVersion uint32 `json:"mac_key_version,omitempty"`
	// MAC is the record's HMAC-SHA-256 in lowercase hex (auth.go), set by
	// EncodeCorrection and checked by DecodeCorrection. It is the last
	// field, so the record's bytes without it are the bytes it covers.
	MAC string `json:"mac,omitempty"`
}

// CatalogIDs are the stable ids of a series, its study and its patient, as a
// correction record keeps them: each empty, or an id of its level.
type CatalogIDs struct {
	// Patient, Study and Series are the ids of the three levels.
	Patient string `json:"patient,omitempty"`
	Study   string `json:"study,omitempty"`
	Series  string `json:"series,omitempty"`
}

// ReasonDigest returns the SHA-256 of a reason, as a record holds it.
func ReasonDigest(reason string) string {
	sum := sha256.Sum256([]byte(reason))
	return hex.EncodeToString(sum[:])
}

// Key returns the key of the record on a storage.
func (c Correction) Key() (string, error) { return layout.CorrectionKey(c.ID) }

// EncodeCorrection returns the record's bytes, authenticated for the tenant
// whose id is tenantID under keys' seal version (auth.go), or an error
// wrapping ErrFormat if it is not valid. Times are written in UTC. Whatever
// KeyVersion and MAC c holds are replaced.
func EncodeCorrection(c Correction, tenantID string, keys Keyring) ([]byte, error) {
	if err := checkAuth(tenantID, keys); err != nil {
		return nil, err
	}
	c.Created, c.CommittedAt, c.PurgeAfter = c.Created.UTC(), c.CommittedAt.UTC(), c.PurgeAfter.UTC()
	if c.Purge != nil {
		p := *c.Purge
		p.RetainUntil = p.RetainUntil.UTC()
		c.Purge = &p
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	c, err := sign(c, tenantID, keys)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(c)
	if err != nil {
		return nil, bad("it cannot be encoded")
	}
	if len(b) > MaxBytes {
		return nil, bad("it is longer than %d bytes", MaxBytes)
	}
	return append(b, '\n'), nil
}

// DecodeCorrection reads one correction record from r, which must hold
// nothing after it, within MaxBytes, and checks that keys authenticate it
// for the tenant whose id is tenantID. A record not in the form is an error
// wrapping ErrFormat; one in the form that does not verify (auth.go) is an
// error wrapping ErrUnauthenticated, and its content is not returned, so no
// caller can apply it by mistake. No keys, or no tenant id, is an error of
// neither kind: verification is never skipped.
func DecodeCorrection(r io.Reader, tenantID string, keys Keyring) (Correction, error) {
	if err := checkAuth(tenantID, keys); err != nil {
		return Correction{}, err
	}
	var c Correction
	if err := decode(r, &c); err != nil {
		return Correction{}, err
	}
	if err := c.Validate(); err != nil {
		return Correction{}, err
	}
	if err := verify(c, tenantID, keys); err != nil {
		return Correction{}, err
	}
	return c, nil
}

// decode reads exactly one JSON value into v, refusing unknown fields and
// anything after it.
func decode(r io.Reader, v any) error {
	b, err := io.ReadAll(io.LimitReader(r, MaxBytes+1))
	if err != nil {
		return fmt.Errorf("record: read: %w", err)
	}
	if len(b) > MaxBytes {
		return bad("it is longer than %d bytes", MaxBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return bad("it is not JSON of the record's form")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return bad("bytes after the record")
	}
	return nil
}
