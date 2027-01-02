// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/search"
)

// CorrectionPrepare is a correction to record, prepared.
type CorrectionPrepare struct {
	// ID is its operation id (ValidateCorrectionID).
	ID string
	// Kind is what it does.
	Kind record.Kind
	// Target is what it acts on: for a relabel a patient, study or series;
	// for a replace, filled by the store from the quarantined file.
	Target CorrectionTarget
	// ToLabel is a relabel's new label, or the label of the patient a move
	// files its studies under (Moves).
	ToLabel string
	// Quarantine is a replace's quarantined file; NewSHA256 and NewSize the
	// bytes it puts (after de-identification); RestoreLine the instance's
	// line of the series' metadata as it was, kept while it is prepared so
	// a stop can write it back.
	Quarantine  string
	NewSHA256   SHA256
	NewSize     int64
	RestoreLine []byte
	// Reason is the person's reason; Confirm a delete's token.
	Reason, Confirm string
	// KeyID is the key that asked, empty for the local operator.
	KeyID string
	// Retention, for a delete a disposal makes (origin retention), is the
	// rule and due time it was listed under; nil for a person's.
	Retention *RetentionOrigin
	// Batch, for a delete a batch delete job makes, is the job and the
	// target's place in it: the prepare refuses the delete
	// (ErrBatchStopped) when the job has ended or is paused, or when the
	// target was met already, and records the delete on the target in its
	// transaction (DeleteBatches). Nil for any other delete.
	Batch *BatchOrigin
	// Rejection, for a delete a rejection note makes, is the rejection and
	// the targets it covers: the prepare records the delete on them in its
	// transaction (Rejections), keeps the rejection's id on the delete
	// (Correction.RejectionID), and, with ManualPurge, the publish gives it
	// ManualPurgeAfter as its PurgeAfter. Nil for any other delete.
	Rejection *RejectionOrigin
	// PurgeVersions maps a storage's name to its purge_versions setting at
	// the preview the person confirmed; the store records it on each series
	// the correction touches there (CorrectionSeries.PurgeVersions). A
	// storage not in the map is recorded as off.
	PurgeVersions map[string]bool
	// OverrideRetention says a person's delete goes over a rule's
	// keep-at-least, with its own OverrideReason. Who may ask it is
	// checked before the store; the store records it and KeyID.
	OverrideRetention bool
	OverrideReason    string
	// Edits are an edit's instances, each with what the catalog held of it
	// when the edit read it (EditPrepared); the store refuses the edit when
	// any differs now. Confirm is then the edit preview's token.
	Edits []EditPrepared
	// EditSubset says an edit's instances are some of its target's, not
	// every one: a profile re-run's batch of one series, of whose instances
	// the newer version changes only some. The store then checks each
	// instance named against the catalog (ErrTargetChanged for one that
	// differs or is not the target's) and leaves the target's others alone;
	// without it an edit names every instance of its target. An edit of a
	// series only, never one made for a move's identity rewrite. Such an
	// edit is not refused for a committed edit of the series, not being
	// undone, that names none of its instances (a re-run publishes a large
	// series in several); and an edit is not undone while a later edit of
	// one of its series is prepared or committed, so each undo puts back
	// the series' values and search row it found.
	EditSubset bool
	// RewriteIdentity says a move asks that its instances be given the
	// destination's archived patient identity once it is published
	// (Correction.RewriteIdentity). A move's only.
	RewriteIdentity bool
	// IdentityMove is, for an edit made for a committed move's identity
	// rewrite, the move's id: the edit is then found again by it
	// (Moves.IdentityEdit), not by paging every edit. The move must be
	// committed and the edit's patient the one the move filed its studies
	// under; an edit's only (ValidateCorrectionPrepare).
	IdentityMove string
	// TargetID and ToID are the stable ids a request named its target and
	// a move's destination by, empty for a request that named them by
	// labels: the store refuses the correction (ErrTargetChanged) unless
	// the rows at the labels hold them when it is prepared, so a correction
	// acts only on the rows the ids named. TargetID is a series' for an
	// instance's target.
	TargetID, ToID string
	// Now is when.
	Now time.Time
}

// CorrectionCommit is a correction to publish.
type CorrectionCommit struct {
	// ID names it.
	ID string
	// Now is the publishing time, Grace the tenant's delete.grace then.
	Now   time.Time
	Grace time.Duration
	// Manifests are, by Series Instance UID, the SHA-256 of the manifest a
	// relabel or replace wrote for each series it touches.
	Manifests map[string]SHA256
	// Sidecars are, by Series Instance UID, the SHA-256 of the metadata
	// file written with the manifest of Manifests, kept with it
	// (CatalogSeries.SidecarSHA256). A series whose manifest is given without
	// its sidecar's digest keeps none, and its metadata file is not checked
	// against one.
	Sidecars map[string]SHA256
	// Snapshots are, by Series Instance UID, what a delete of series or a
	// relabel read of each series' manifest and metadata under the old labels
	// before the publish: the objects its purge may remove, and only while
	// their bytes are these.
	Snapshots map[string]SeriesSnapshot
	// ReplicaManifests are, by replica then Series Instance UID, the
	// SHA-256 of the manifest a relabel wrote under the new labels on a
	// replica it found in step for the series and copied to before the
	// publish. A replica's row of such a series stays in step, at this
	// digest, when it is the series' new manifest digest and the row is in
	// step still; every other replica's row is queued (the replicator
	// copies the series under its new labels).
	ReplicaManifests map[string]map[string]SHA256
	// Edits are, for an edit, the new revision written of each of its
	// instances, every one of them.
	Edits []EditWritten
	// Values are, for an edit, by Series Instance UID, the values the
	// catalog holds of each series whose instances it set them on
	// (EditCatalogValues).
	Values map[string]EditValues
	// Search is, for an edit or a replace, by Series Instance UID, the
	// search row the new revision's header gives each series, read from the
	// file of the series with the lowest UID that was changed. The publish
	// writes it when the series' row was read from that file or from one
	// with a higher UID, keeping the row it replaces for an undo. For a
	// delete of one instance it is the row of the lowest instance left,
	// written when the series' row was read from the instance deleted; a
	// series without one is then left with no search value.
	Search map[string]search.Row
	// SearchUnread says Search does not name the series of a delete of one
	// instance because its values were not read, a storage not answering:
	// the series then owes them (SearchOwing). It stays false when there
	// was nothing to read.
	SearchUnread bool
	// Replaced is, for a replace, how its new revision was archived: the
	// profile version that de-identified it (zero for bytes archived as
	// received, which the tenant must otherwise have) and whether a pixel
	// rule of it accepted an image at risk of burned-in text. The publish
	// writes both to the instance's row, so the catalog judges the bytes it
	// points to (SendRefusal), never the revision they replace; a replace
	// published without it is Invalid. Nil for every other kind.
	Replaced *InstanceProvenance
	// InstanceSearch is, for an edit, by SOP Instance UID, the instance
	// search row of each new revision whose line could not keep its data set
	// (sidecar.MaxDataset), read by the caller from the new file's header and
	// cut to the elements a search can name. The publish writes it in place
	// of the row the line gives, which for such a line is empty: without it a
	// correction would blank the values a long header's instance was found by.
	InstanceSearch map[string]search.InstanceRow
	// ReplacedSearch is, for a replace, what the instance search table holds
	// of its new revision, read from the line written for it in the series'
	// metadata file (search.ExtractInstanceJSON); the publish writes it over
	// the instance's row. The zero row gives the row the catalog's columns
	// only. An edit needs none: its publish reads each instance's row from
	// the new line it is given (EditWritten.Line), and its undo from the line
	// it kept (EditPrepared.RestoreLine).
	ReplacedSearch search.InstanceRow
}

// CorrectionSeries is a series a correction touches.
type CorrectionSeries struct {
	// Storage is the storage it is on.
	Storage string
	// Path is its labels when the correction was made; NewPath a
	// relabel's, the same as Path otherwise.
	Path, NewPath label.Path
	// StudyUID and SeriesUID name it.
	StudyUID, SeriesUID string
	// Instances and Bytes are what it held.
	Instances, Bytes int64
	// PurgeVersions is what its storage's purge_versions setting was when the
	// correction was prepared (CorrectionPrepare.PurgeVersions): whether the
	// purge was expected to remove every version of an object, not the live
	// one alone. A purge that finds the setting changed since can tell it
	// from what the person confirmed.
	PurgeVersions bool
}
