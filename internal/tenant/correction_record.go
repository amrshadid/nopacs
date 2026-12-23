// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/master"
)

// Disposition is what a storage did with an object a purge removed.
type Disposition string

// The dispositions, the contract's ObjectDisposition.
const (
	DispositionRemoved  Disposition = "removed"
	DispositionHidden   Disposition = "hidden"
	DispositionRetained Disposition = "retained"
	DispositionUnknown  Disposition = "unknown"
)

// RetainedRetryInterval is how long a version a storage retained with no
// end stated waits before a purge asks for it again: a legal hold ends when
// a person lifts it, at no time the storage can name.
const RetainedRetryInterval = time.Hour

// PurgedObject is one object a purge removed.
type PurgedObject struct {
	// ID is the correction's.
	ID string
	// Storage and Key name the object; Version its version on a versioned
	// bucket, "" for none.
	Storage, Key, Version string
	// Size and SHA256 are what the manifest or the catalog held of it.
	Size   int64
	SHA256 SHA256
	// Disposition is what the storage did; RetainUntil when its retention
	// ends, when it said.
	Disposition Disposition
	RetainUntil time.Time
	// Now is when.
	Now time.Time
}

// PurgeFinish ends a purge.
type PurgeFinish struct {
	// ID names the correction; Now is when.
	ID  string
	Now time.Time
	// Manifest is, for an instance delete, the SHA-256 of the series'
	// manifest written without the instance, and ManifestBefore that of the
	// manifest it was made from: the series takes Manifest only while the
	// catalog still holds ManifestBefore, so a reception that wrote the
	// series since keeps its own. ManifestBefore is zero when the rewrite
	// changed nothing (a purge run again after a stop found the manifest
	// already without the instance): the series then takes Manifest.
	Manifest, ManifestBefore SHA256
	// Audit is the server's entry for the purge's end, or nil.
	Audit *master.AuditEntry
}

// StorageDisposition sums what one storage did with a correction's purged
// objects, at one place: a purge that spans a switch has one per storage
// and switch generation.
type StorageDisposition struct {
	// Storage is its name.
	Storage string
	// SwitchGeneration is the storage's switch generation when the purge
	// acted on it; ReplicaOf names the primary it was a replica of then,
	// empty for a primary.
	SwitchGeneration int64
	ReplicaOf        string
	// Removed, Hidden, Retained and Unknown count objects by disposition.
	Removed, Hidden, Retained, Unknown int64
	// VersionsRemoved counts versions deleted by version id.
	VersionsRemoved int64
	// RetainUntil is the latest retention end a storage stated.
	RetainUntil time.Time
}

// Correction is one correction and how far it got.
type Correction struct {
	// ID is its operation id; Kind what it does; State where it is.
	ID    string
	Kind  record.Kind
	State record.State
	// Level is what a delete removes (possibly above its target's level,
	// for a last instance), a relabel's level, or instance for a replace.
	Level string
	// Target is what it acts on, by the labels it had.
	Target CorrectionTarget
	// TargetIDs are the stable ids of its target and the rows above it, to
	// the target's level (a series' for an instance), and ToID the stable id
	// of the patient a move files its studies under, each read when it was
	// prepared: its events name the rows by them whatever the labels are
	// when each is written. Empty for a correction a restore made from its
	// record, whose events then name no id.
	TargetIDs CatalogIDs
	ToID      string
	// ToLabel is a relabel's new label, or the patient a move files its
	// studies under; Quarantine a replace's file.
	ToLabel, Quarantine string
	// Reason, KeyID and Origin say who asked and why.
	Reason, KeyID, Origin string
	// Created, CommitTime, PurgeAfter and Ended are its times; zero when not
	// reached.
	Created, CommitTime, PurgeAfter, Ended time.Time
	// StateReason says why it is not moving or was abandoned.
	StateReason string
	// RecordsState is the state its records were last written with.
	RecordsState record.State
	// OldRevision, NewRevision, OldSHA256, NewSHA256 are a replace's;
	// ReceivedSHA256 and NewSize the new file's; InstanceKey and
	// InstanceSize the old revision's object, or an instance delete's.
	OldRevision, NewRevision    int
	OldSHA256, NewSHA256        SHA256
	ReceivedSHA256              SHA256
	NewSize                     int64
	InstanceKey                 string
	InstanceSize                int64
	ArrivalsAllowed, Unresolved bool
	UndoReason                  string
	Counts                      CorrectionCounts
	Storages                    []string
	Dispositions                []StorageDisposition
	// SentTo are the senders a delete's data was sent to when it was
	// prepared, as its preview listed them; empty for another kind. Only
	// Corrections.Correction reads it, not a list.
	SentTo []PeerCopy
	// CopiesAbandoned are the replicas detached with abandon_purges while
	// the correction counted them among its copies, by name: their objects
	// not removed by then are recorded unknown, and the bytes may be there.
	CopiesAbandoned []string
	// RecordsOwed are the replicas still owed its record, by name.
	RecordsOwed []string
	RestoreLine []byte
	// Swept says an abandoned relabel's copies were removed.
	Swept bool
	// Holds are the values a delete holds arrivals by, read with one
	// correction (Correction), not with a list.
	Holds []HeldValue
	// RetentionRule and RetentionDue are, for origin retention, the rule
	// and the due time its study was listed under.
	RetentionRule string
	RetentionDue  time.Time
	// OverrideRetention says the delete went over a rule's keep-at-least,
	// for OverrideReason.
	OverrideRetention bool
	OverrideReason    string
	// CopiesInFlightUntil is, once its start or its delete's publish ended
	// copies to a replica of its series that were under way, the last moment
	// a put of one of them can land; its purge removes nothing before it.
	// Zero when it ended none ("Every copy").
	CopiesInFlightUntil time.Time
	// Edits are an edit's instances, read with one correction (Correction),
	// not with a list.
	Edits []EditedInstance
	// RewriteIdentity says a move's identity rewrite was asked and is not
	// yet made (Moves.IdentityRewritten): a start makes it for a move
	// published before the stop.
	RewriteIdentity bool
	// IdentityRefused is, once a move's identity rewrite was refused for
	// good (Moves.IdentityRefused), one of the fixed phrases that says why;
	// empty otherwise.
	IdentityRefused string
	// IdentityMove is, for an edit made for a move's identity rewrite, the
	// move's id (CorrectionPrepare.IdentityMove); empty for every other
	// correction.
	IdentityMove string
	// RejectionID is, for a delete a rejection note made, the rejection's
	// id (Rejections); empty for every other correction.
	RejectionID string
	// ManualPurge says it is published with ManualPurgeAfter as its
	// PurgeAfter: no automatic purge ends it, only a person's (StartPurge
	// with an audit entry) or an undo.
	ManualPurge bool
}

// HasEnded reports whether the correction reached an end.
func (c Correction) HasEnded() bool {
	return c.State == record.StatePurged || c.State == record.StateUndone || c.State == record.StateAbandoned
}

// CorrectionFilter keeps the corrections a list answers.
type CorrectionFilter struct {
	// Kinds and States keep those of these; empty keeps all.
	Kinds  []record.Kind
	States []record.State
}

// DeletedProbe is what an arrival names, to match against deletes.
type DeletedProbe struct {
	// Patient is the patient label it would be archived under, "" for
	// none known.
	Patient string
	// StudyUID is its study.
	StudyUID string
	// Series and Instances are its series' and instances' UIDs, at most
	// MaxDeletedProbe each.
	Series, Instances []string
}

// DeletedMatch is which of a probe a delete names, each with the delete's
// id; empty and absent for none.
type DeletedMatch struct {
	// Patient and Study are the delete that names the probe's patient
	// label and study.
	Patient, Study string
	// Series and Instances are, by UID, the delete that names each.
	Series, Instances map[string]string
	// Rejected names, by id, the deletes among those that a rejection note
	// made: a file they match is held as was_rejected, not was_deleted.
	Rejected map[string]bool
}

// Of returns the id of a delete that matches a file of that series and
// instance (or its study or patient), or "".
func (m DeletedMatch) Of(seriesUID, instance string) string {
	switch {
	case m.Instances[instance] != "":
		return m.Instances[instance]
	case m.Series[seriesUID] != "":
		return m.Series[seriesUID]
	case m.Study != "":
		return m.Study
	}
	return m.Patient
}

// InstanceRef is an instance and one of its revisions.
type InstanceRef struct {
	// UID is its SOP Instance UID; Revision from 1.
	UID      string
	Revision int
}

// ResolvedInstance is what became of one pair.
type ResolvedInstance struct {
	// Ref is the pair asked.
	Ref InstanceRef
	// Disposition is one of the Resolved words.
	Disposition string
	// CurrentRevision is the instance's current revision, when held.
	CurrentRevision int
	// SHA256 is the asked revision's checksum, when known.
	SHA256 SHA256
	// Correction is the correction that superseded or deleted it.
	Correction string
	// BytesKept says the asked revision's bytes are still stored.
	BytesKept bool
	// Path is the instance's series, by its labels now, for current and
	// superseded.
	Path label.Path
}
