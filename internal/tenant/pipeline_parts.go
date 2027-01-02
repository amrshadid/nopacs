// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// The pipeline's narrower interfaces, each one concern, which Pipeline
// embeds (PipelineParts). A caller that needs only one depends on it alone;
// each is proved by the contract suite's pipeline groups.

// StorageSecrets hands back what a storage needs to be opened and Storage
// never answers.
type StorageSecrets interface {
	// StorageSecret returns the sealed secret access key of the S3 storage
	// of that name, the bytes CreateStorage or UpdateStorage was given, still
	// sealed: the store neither opens nor logs them, and only the caller
	// that holds the installation key can. A storage not there, or not of
	// type S3, is NotFound.
	StorageSecret(ctx context.Context, name string) ([]byte, error)
}

// SecretName names one of a tenant's own secrets (Secrets).
type SecretName string

// The tenant's secrets.
const (
	// SecretNaming is the key of the keyed hash a naming rule's {#X} uses
	// (HMAC-SHA-256, core/naming), so a label made from a sender's
	// identifier cannot be turned back into it without the tenant's secret.
	SecretNaming SecretName = "naming"
	// SecretUID is the key of a de-identified file's UIDs: each UID is
	// remapped to one derived from its HMAC-SHA-256 under it, so a study
	// sent twice, after a restart or to two receivers of the tenant, maps
	// to the same UIDs, and two tenants never share one.
	SecretUID SecretName = "uid"
	// SecretDate is the key of a patient's date shift: the number of days
	// is derived from HMAC-SHA-256 of the patient's identifier under it.
	// Kept apart from the others, so it can be destroyed alone when a
	// data set is closed.
	SecretDate SecretName = "date"
)

// SecretNames returns the tenant's secrets, in the order they are made.
func SecretNames() []SecretName { return []SecretName{SecretNaming, SecretUID, SecretDate} }

// ValidateSecretName returns an Invalid error unless n is a secret the port
// keeps.
func ValidateSecretName(n SecretName) error {
	if !slices.Contains(SecretNames(), n) {
		return invalid("no tenant secret has this name")
	}
	return nil
}

// Secrets keeps the tenant's own secrets, each sealed by the caller
// with the installation key before it reaches the store: the store never
// sees, opens or logs a plaintext, and no other method answers one.
type Secrets interface {
	// TenantSecret returns the sealed bytes of the secret named name, as
	// KeepTenantSecret stored them, or NotFound when it has none.
	TenantSecret(ctx context.Context, name SecretName) ([]byte, error)
	// KeepTenantSecret stores sealed as the secret named name unless one
	// is stored already, and returns the sealed bytes stored, the first
	// writer's: two callers that make a secret at once both end with the
	// same one, and a secret once kept is never replaced, since what was
	// made with it (labels, remapped UIDs, shifted dates) depends on it. sealed is 1 to
	// MaxSealedSecretLength bytes (Invalid otherwise); at is when it was
	// made.
	KeepTenantSecret(ctx context.Context, name SecretName, sealed []byte, at time.Time) ([]byte, error)
}

// ValidateSealedSecret returns an Invalid error unless sealed is a sealed
// secret's length the store keeps.
func ValidateSealedSecret(sealed []byte) error {
	if len(sealed) == 0 || len(sealed) > MaxSealedSecretLength {
		return invalid("a sealed secret is 1 to " + strconv.Itoa(MaxSealedSecretLength) + " bytes")
	}
	return nil
}

// QuarantineReleases releases a held file with what a release records.
type QuarantineReleases interface {
	// ReleaseFile is ReleaseQuarantined with the reason the person gave,
	// kept on the record (QuarantinedFile.ReleaseReason). Its rules are
	// ReleaseQuarantined's, with these: an empty reason records none, and
	// one given follows ValidateDiscardReason's rule (Invalid otherwise);
	// a file already released is returned as it stands, with the reason
	// of its first release. The store adds the detail
	// DetailReleaseReception, the reception the file joined, to the audit
	// entry when it joined one, also when the release is answered as it
	// stands.
	ReleaseFile(ctx context.Context, r Release, audit master.AuditEntry, guard Guard) (QuarantinedFile, error)
}

// Release is what a release of a held file asks (QuarantineReleases).
type Release struct {
	// ID names the record.
	ID string
	// Mode is how the file runs again: ReleaseAsIs.
	Mode ReleaseMode
	// Receiver is the receiver to run it by, or empty for the one it came
	// to.
	Receiver string
	// ReceptionID is the id of the reception it opens when it joins none
	// that is receiving.
	ReceptionID string
	// Reason is the person's reason, or empty for none.
	Reason string
	// Storage, when not empty, is the storage the reception the file
	// joins is archived to, in place of the storage its receiver's routing
	// would choose (the routing still chooses the profile and the
	// senders): a file held as unrouted is released naming one. It must be
	// the tenant's, and the one an earlier release into the same reception
	// named, if any (a precondition failure otherwise). It is kept with the
	// record (QuarantinedFile.ReleaseStorage), so a file that joins no
	// reception keeps it when it lands again. A study that already has
	// files on a storage keeps them there.
	Storage string
	// Profile, when not zero, is the profile version the reception the
	// file joins is de-identified with, in place of the one its route or
	// its receiver names (ReceptionRoute.ReleasedProfile): a file held by
	// a profile that could not process it is released through a fixed
	// version. Only through a receiver that de-identifies (a precondition
	// failure otherwise); the version must be the one an earlier release
	// into the same reception named, if any; it is kept with the record
	// (QuarantinedFile.ReleaseProfile), so a file that joins no reception
	// keeps it when it lands again. That the version exists and can
	// de-identify a receiver's files is the caller's to check.
	Profile ProfileRef
	// Undefaced says the file is archived as it came where defacing would
	// hold it (QuarantineDefaceFailed): the reception it joins keeps its SOP
	// Instance UID (ReceptionRoute.ReleasedUndefaced) and the archive step
	// does not deface it. Only for a file held deface_failed (a precondition
	// failure otherwise), and only an admin of the installation, who sets
	// the tenant's setting deface, may ask it: that is the caller's to check,
	// in the guard. A file that joins no reception is not kept so: it lands
	// again, and defacing holds it again.
	Undefaced bool
	// Now is when the release is made.
	Now time.Time
}

// Validate returns an Invalid error unless the release is well formed.
func (r Release) Validate() error {
	if err := ValidateRelease(r.ID, r.Mode, r.Receiver, r.ReceptionID, r.Now); err != nil {
		return err
	}
	if r.Storage != "" {
		if err := ValidateName("storage", r.Storage); err != nil {
			return err
		}
	}
	if !r.Profile.IsZero() {
		if err := r.Profile.Validate(); err != nil {
			return err
		}
	}
	if r.Reason != "" {
		return validateReason("release reason", r.Reason)
	}
	return nil
}

// WorkClaims claims work and says what the claim did on the way.
type WorkClaims interface {
	// ClaimNextWork is ClaimWork that also says which units it held as
	// failed on the way (their last attempt's lease ended) and which
	// receptions that failed, so the caller can report them and act on
	// their bytes at once rather than when it next looks. Nothing due is
	// not an error: the claim's Found is false, and GaveUp still lists
	// what was held as failed, which is committed either way.
	ClaimNextWork(ctx context.Context, kind, owner string, now time.Time, lease time.Duration) (WorkClaim, error)
}

// WorkReclaim gives back the work a dead process held.
type WorkReclaim interface {
	// ReclaimWorkOfKinds queues again, due at now, every unit of one of
	// kinds (1 to MaxReclaimKinds names, each a work kind) leased now, and
	// returns how many: their owner is a process that is gone. A unit keeps
	// its attempts, so the next claim takes its next one and the fence of
	// the lease that ended can no longer write. Only the part of a process
	// that works those kinds alone may call it, at the start of its work
	// and before its own workers of those kinds run: a server holds its
	// installation's data directory's lock, so any lease of those kinds
	// there when that part starts belongs to one that ended without
	// letting go; the units of other kinds, which other parts of the same
	// server may hold live, are not touched.
	ReclaimWorkOfKinds(ctx context.Context, kinds []string, now time.Time) (int, error)
}

// MaxReclaimKinds bounds the kinds one ReclaimWorkOfKinds names.
const MaxReclaimKinds = 1000

// ValidateReclaimKinds returns an Invalid error unless kinds holds 1 to
// MaxReclaimKinds names, each a work kind (ValidateName), as
// WorkReclaim.ReclaimWorkOfKinds takes them.
func ValidateReclaimKinds(kinds []string) error {
	if len(kinds) == 0 || len(kinds) > MaxReclaimKinds {
		return fault.New(fault.Invalid, "a reclaim names 1 to "+strconv.Itoa(MaxReclaimKinds)+" kinds of work")
	}
	for _, k := range kinds {
		if err := ValidateName("work kind", k); err != nil {
			return err
		}
	}
	return nil
}

// WorkClaim is the answer of ClaimNextWork.
type WorkClaim struct {
	// Work is the unit leased, with its new attempt; zero when Found is
	// false.
	Work Work
	// Found says a unit was leased.
	Found bool
	// GaveUp lists the units held as failed on the way, in the order the
	// claim met them, at most MaxGaveUp.
	GaveUp []GaveUpWork
}

// MaxGaveUp bounds the units one claim holds as failed on the way, and so
// its GaveUp list: a claim that meets more leaves the rest for the next.
const MaxGaveUp = 1024

// GaveUpWork is one unit a claim held as failed.
type GaveUpWork struct {
	// WorkID names the unit.
	WorkID string
	// ReceptionID names the reception the unit carried, empty for none.
	ReceptionID string
	// ReceptionFailed says that reception took the Fail step
	// (FailureWorkGaveUp) in the claim's transaction; false when it had
	// ended already or is not there.
	ReceptionFailed bool
}

// SeriesContents lists what a series of the catalog holds.
type SeriesContents interface {
	// SeriesInstances returns a page of the instances held in the series of
	// the series, in order of SOP Instance UID, whichever reception
	// confirmed each: the catalog's own list of the series, from which a
	// manifest is written and against which a reception checks that no
	// instance is missing from it. A claim not confirmed is never listed.
	// A series with no series has none, and its list is empty. The cursor is
	// bound to the series and the tenant.
	SeriesInstances(ctx context.Context, seriesUID string, page master.Page) ([]SeriesInstance, string, error)
}

// SeriesInstance is one instance a series holds, as the catalog keeps it.
type SeriesInstance struct {
	// SOPInstanceUID names the instance.
	SOPInstanceUID string
	// ReceptionID is the reception that confirmed it.
	ReceptionID string
	// Storage is the storage its file is on, its study's.
	Storage string
	// Key, Offset and Length are where it is on the storage.
	Key            string
	Offset, Length int64
	// Size is the file's size in bytes.
	Size int64
	// SHA256 is the checksum it was received with; ArchivedSHA256 that of
	// what was written and read back.
	SHA256, ArchivedSHA256 SHA256
	// Held is when its reception confirmed it.
	Held time.Time
	// Profile is the profile version that de-identified it; the zero ref
	// for one archived as received. Answered by a job's stream
	// (JobWork.JobSeriesInstances) and the catalog's reads of instances
	// (InstanceReads); zero in the pipeline's own SeriesInstances.
	Profile ProfileRef
	// PixelRiskAccepted says its image was at risk of burned-in text and a
	// pixel rule accepted it as it is (SendRefusal). Answered where Profile
	// is; false in the pipeline's own SeriesInstances.
	PixelRiskAccepted bool
	// Damaged says a scrub found the instance's bytes missing or not what
	// was archived and marked it (Scrubbing): a reader answers data loss
	// before it reads a byte. Answered by the catalog's reads of instances
	// and a job's stream; false in the pipeline's own SeriesInstances, which
	// writes manifests from the catalog's rows.
	Damaged bool
}

// SeriesValueFill gives the catalog the header values a series was archived
// without.
type SeriesValueFill interface {
	// FillSeriesValues gives the series of the Series Instance UID, and its study, the
	// values of v they hold empty, by the rule a commit follows
	// (SeriesValues): a value held is never changed, so a call with values a
	// row has already, or with none, changes nothing. A modality given to
	// the series is added to its study's modalities. No total and no
	// update time moves: no instance is added. It is for a series archived
	// before the catalog kept these values, whose files still say them. A
	// series with no series is NotFound; v must pass SeriesValues.Validate
	// (Invalid otherwise).
	FillSeriesValues(ctx context.Context, seriesUID string, v SeriesValues) error
}

// SidecarRewrites records a series' metadata file rewritten without a new
// manifest: the pass that gives metadata files written before frame tables
// their tables rewrites each such file whole, and nothing else tells the
// catalog or the replicas.
type SidecarRewrites interface {
	// RecordSidecarRewritten records that the metadata file of the series of
	// the series, on the storage named, was rewritten as bytes of digest
	// sidecar while its manifest was the series' manifest digest now: the
	// digest is kept with the series (CatalogSeries.SidecarSHA256), and every
	// replica of the storage that holds a row of the series is queued to copy
	// it again, counted as a change of the series, so a copy claimed before
	// does not end in step with the old file. It answers whether it
	// recorded: a series the catalog does not hold, a series now on another
	// storage, or one with no manifest digest records nothing, and so does
	// a series an instance delete's purge is rewriting (its purge puts its own
	// file next), and a series a replace or relabel prepared touches (its
	// publish keeps the digest of the file it wrote).
	RecordSidecarRewritten(ctx context.Context, seriesUID, storage string, sidecar SHA256, now time.Time) (bool, error)
	// RecordSidecarResealed records, as RecordSidecarRewritten does, a
	// metadata file rewritten as bytes of digest sidecar, together with the
	// manifest written again beside it, whose seal covers the file's digest
	// (record.SealManifest): the series' manifest digest becomes manifest
	// and the metadata file's digest is kept with it, in one transaction,
	// and the replicas are queued to copy both. It records only while the
	// series' manifest digest is still was, the manifest the writer read
	// and checked before it wrote; it records nothing in every case
	// RecordSidecarRewritten records nothing. A zero sidecar, manifest or
	// was is Invalid.
	RecordSidecarResealed(ctx context.Context, seriesUID, storage string, sidecar, was, manifest SHA256, now time.Time) (bool, error)
	// ForgetSidecar drops the digest kept of the metadata file of the series
	// of the series while it is on the storage named, and answers whether
	// there was one: what a writer calls before it puts a new file whose
	// digest it records after, so a record that fails leaves the file
	// unchecked rather than checked against the file it replaced. While a
	// replace or relabel prepared touches the series, or an instance
	// delete's purge is rewriting its files, it is refused (Unavailable)
	// and the writer puts nothing: the correction's publish, or the purge's
	// end, keeps the digest of the file it wrote, which a file put between
	// its write and that record would no longer be.
	ForgetSidecar(ctx context.Context, seriesUID, storage string) (bool, error)
}

// The passes over every series a start runs until one ends with nothing
// left to do (PassMarks).
const (
	// PassFrames is the pass that gives metadata files written before frame
	// tables their tables, and series archived before the catalog kept
	// their header values those values.
	PassFrames = "frames"
	// PassUpgrade is the pass that rewrites metadata files of the form
	// before the series' header with the catalog's values.
	PassUpgrade = "upgrade"
	// PassDefacing is the pass that writes each series' defacing record
	// into the header of a metadata file written before the header held
	// it, so a rebuild from the storage keeps the record.
	PassDefacing = "defacing"
	// MaxUnrecordedPage is the most series one SidecarsUnrecorded call
	// answers.
	MaxUnrecordedPage = 1000
)

// PassMarks keeps which of the passes over every series a start runs
// (PassFrames, PassUpgrade, PassDefacing) has ended once with every series
// done: every series archived after a pass starts is written in the form it
// gives, so a
// pass that ended so has nothing left to find, and a start need not read
// each series' metadata again on its storage (one request a series, many on
// S3). A catalog made anew by a rebuild or a restore names series whose
// metadata may be of any form: its activation clears every mark.
type PassMarks interface {
	// PassEnded answers whether the pass named has ended with every series
	// done in this catalog. A name not one of the passes is Invalid.
	PassEnded(ctx context.Context, pass string) (bool, error)
	// MarkPassEnded records that the pass named ended at now with every
	// series done; marked again it keeps the first time.
	MarkPassEnded(ctx context.Context, pass string, now time.Time) error
	// SidecarsUnrecorded returns up to limit (1 to MaxUnrecordedPage) of the
	// series held with a manifest digest whose metadata file's digest the
	// catalog keeps none of (CatalogSeries.SidecarSHA256 zero), in order of
	// Series Instance UID after after ("" for the first), each with its
	// labels, Series Instance UID and storage: the only series a pass over
	// a catalog marked ended reads, to record the digest again.
	SidecarsUnrecorded(ctx context.Context, after string, limit int) ([]CatalogSeries, error)
}

// ValidatePass returns an Invalid error unless pass names one of the
// passes PassMarks keeps.
func ValidatePass(pass string) error {
	if pass != PassFrames && pass != PassUpgrade && pass != PassDefacing {
		return invalid("a pass is frames, upgrade or defacing")
	}
	return nil
}

// ValidateFillSeriesValues returns an Invalid error unless a FillSeriesValues
// call is well formed.
func ValidateFillSeriesValues(seriesUID string, v SeriesValues) error {
	if err := ValidateSeriesUID(seriesUID); err != nil {
		return err
	}
	return v.Validate()
}

// ValidateSeriesUID returns an Invalid error unless s is a Series Instance
// UID (PS3.5 9.1).
func ValidateSeriesUID(s string) error { return validateUID("Series Instance UID", s) }

// PipelineParts is every narrower interface of the pipeline, which Pipeline
// embeds, so a driver implements them whole.
type PipelineParts interface {
	StorageSecrets
	Secrets
	QuarantineReleases
	WorkClaims
	WorkReclaim
	SeriesContents
	CatalogReads
	InstanceCRCs
	InstanceSeriesPaths
	ArchivedUIDs
	StorageSeriesReads
	Searching
	SeriesValueFill
	NamingCounters
	SidecarRewrites
	PassMarks
	Sending
	Routing
	Discarding
	Deidentification
	SeriesDefacings
	Importing
	Scrubbing
	Rebuilding
	Corrections
	EverCorrected
	JobRevisions
	Replication
	Recalls
	Repairs
	Switching
	Retention
	Holds
	Disposal
	DeleteBatches
	SearchBackfills
	SearchExtras
	SearchOwing
	DeidCoverages
	QueryRetrieveJobs
	Transfers
	TransferTargets
	WebhookStore
	Nodes
	Retrieves
	Commitments
	Worklists
	MPPSRecords
	SavedSearches
	Topics
	TopicBatches
	MaskedSeen
	Packages
	StudyLinks
	Prepared
	Datasets
}
