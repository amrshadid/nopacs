// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/record"
)

// CorrectionTarget names what a correction acts on, by labels and, for one
// instance, its SOP Instance UID.
type CorrectionTarget struct {
	// Patient is the patient's label; required.
	Patient string
	// Study and Series are the study's and series' labels, empty for the
	// level above.
	Study, Series string
	// Instance is one instance's SOP Instance UID; empty for the whole
	// series.
	Instance string
}

// Path returns the target's labels.
func (t CorrectionTarget) Path() label.Path {
	return label.Path{Patient: t.Patient, Study: t.Study, Series: t.Series}
}

// Level returns the level the target names (record.LevelPatient and the
// others).
func (t CorrectionTarget) Level() string {
	switch {
	case t.Instance != "":
		return record.LevelInstance
	case t.Series != "":
		return record.LevelSeries
	case t.Study != "":
		return record.LevelStudy
	}
	return record.LevelPatient
}

// CorrectionCounts are what a correction covers and how far it got.
type CorrectionCounts struct {
	// Patients, Studies, Series and Instances are what it covers, Bytes
	// those instances' bytes.
	Patients, Studies, Series, Instances, Bytes int64
	// ObjectsRemoved and BytesRemoved count what its purge recorded.
	ObjectsRemoved, BytesRemoved int64
	// ObjectsCopied counts what a relabel copied.
	ObjectsCopied int64
	// ObjectsSuperseded counts what a relabel or replace keeps until its
	// purge.
	ObjectsSuperseded int64
	// ObjectsKept counts the objects its purge left because a live row
	// resolves to them or their bytes changed since the publish;
	// ObjectsOwned counts every object it owns (PurgeTargets), settled or
	// not.
	ObjectsKept, ObjectsOwned int64
}

// PeerCopy is one sender a correction's data was sent to.
type PeerCopy struct {
	// Sender is the sender's name.
	Sender string
	// Instances counts the instances it answered sent.
	Instances int64
	// LastSend is when the last of its jobs that sent any changed state.
	LastSend time.Time
}

// DeletePreview is what a delete would remove.
type DeletePreview struct {
	// Target is what was asked, and Level what the delete removes: the
	// target's, or a series' for an instance that is its series' last.
	Target CorrectionTarget
	// Counts is what it covers.
	Counts CorrectionCounts
	// Storages are the storages that hold any of it, by name.
	Storages []string
	// Replicas are the replicas of those storages, by primary then name:
	// the purge removes the data from each of them too.
	Replicas []ReplicaCopy
	// SentTo are the senders any of it was sent to, by name: for one
	// instance, those its series was sent to.
	SentTo []PeerCopy
	// Jobs are the ids of at most MaxPreviewJobs jobs not ended that name
	// its patient (and its study and series, when they name one), newest
	// first; JobsNotListed counts the rest. TenantJobs counts the jobs not
	// ended over the whole tenant, which may reach it too; they start and
	// end without changing the token.
	Jobs          []string
	JobsNotListed int64
	TenantJobs    int64
	// Quarantined and Receptions count what its purge clears besides its
	// objects: the quarantined files of its target, and the receptions of
	// its studies whose labels and study it blanks.
	Quarantined, Receptions int64
	// HeldAfterPurge are the patient labels arrivals stay held under after
	// the purge: a patient's label and its labels before a relabel.
	HeldAfterPurge []string
	// Holds are the ids of the active holds that cover any of it, in
	// order; a delete of it is refused while any is.
	Holds []string
	// BlockedBy are the ids, in order, of the corrections not ended that
	// cover any of it: a delete of it is refused while any is (ErrOverlap),
	// until it is purged or its grace period ends. Not in the token's
	// digest: a delete that one blocks cannot be made, whatever the token.
	BlockedBy []string
	// StudiesUnderMinimum counts its studies a rule keeps at least until
	// a time to come, KeepUntil the latest such time (zero for none): a
	// person's delete of them needs OverrideRetention.
	StudiesUnderMinimum int64
	KeepUntil           time.Time
	// Series are the catalog's id and manifest SHA-256 of every series under
	// the target, ordered by id: what names the rows the delete takes and
	// their content, so a token (DeleteConfirm) or a batch's fingerprint
	// (DeleteFingerprint) of one set of rows never matches another with the
	// same labels and counts (studies swapped by relabels, an instance
	// replaced or edited). In the digest only; never answered.
	Series []SeriesIdentity
	// Issued is when the preview was made; Confirm its token.
	Issued  time.Time
	Confirm string
}
