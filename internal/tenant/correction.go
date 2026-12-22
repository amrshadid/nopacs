// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/search"
)

// Corrections is what the tenant's database keeps of corrections: recorded
// changes to archived data, a delete, a relabel or a replace. The storage
// side (the correction records, the copies, the new revisions, the purge
// of objects) is the caller's; the store holds the one authority on how
// far each correction got while the database lives.
//
// # The state machine
//
// A correction moves forward only (record.State.CanFollow): prepared to
// committed or abandoned, committed to purging or (a delete) undone,
// purging to purged. PrepareCorrection commits its row, prepared, with the
// operation id the caller made (ValidateCorrectionID), its target, its
// reason and its audit entry, before the caller writes anything to a
// storage. CommitCorrection is the publishing transaction: what the
// correction changes becomes visible to every read at once, with an
// EventCatalogChanged. A transition a correction's state does not allow is
// a precondition failure that changes nothing; asked of a correction
// already in the state it would reach, it is answered as it stands, so a
// step run again after a crash changes nothing more.
//
// # What a delete hides
//
// A delete's publishing transaction moves the catalog's rows of its target
// out of every read: the patient, study and series rows it removes whole
// (a series whose last instance it removes, a study whose last series, a
// patient whose last study, go with it), the instances, their series'
// receptions' counts, the studies' modalities; the running totals of the
// rows that stay, of the catalog and of each storage move with them. An
// undo puts every row back as it was, its integer id kept when no row has
// taken it since. Its purge, once its objects are removed, drops the rows
// for good, and keeps for each instance its revision and checksum
// (ResolveInstances answers it deleted).
//
// What names the deleted data is kept from the prepare on
// (DeletedMatches): the patient's label for a patient's delete, and each
// label the patient had before a relabel; each study's Study Instance UID
// for a study's or a patient's, each series' Series Instance UID, the
// instance's SOP Instance UID. It stays after the purge: a withdrawal
// holds. An abandoned or undone delete keeps nothing; AllowArrivals stops
// one value of a purged delete from matching.
//
// # What a correction owns
//
// The publishing transaction fixes the objects the correction may remove
// at its purge (PurgeTargets): the objects of the instances it hides,
// relabels or supersedes, by their labels then, and the manifest and
// metadata of each series it hides or relabels, with the SHA-256 the caller
// read of them before the publish (CorrectionCommit.Snapshots). A purge
// never decides what to remove from what a storage holds now. While a
// delete or relabel has not ended, the labels and UIDs it holds (a delete's
// hidden rows; a relabel's old labels, and its new ones while prepared) are
// taken for arrivals (HeldByCorrection): the archive step holds a file that
// would land on them as a label conflict naming the correction, and the
// commit refuses it.
//
// # The clock
//
// A purge is refused while the server's clock reads earlier than the
// latest commit, purge or trusted time the corrections recorded (a clock
// set back would purge early); an automatic purge is also paused while the
// clock reads more than retention.max-clock-step (as the last check of
// retention's clock stored it) past the last time it was trusted (a clock
// that jumped forward would end every grace at once). An admin's
// purge trusts the clock it runs at.
//
// # Relabel and replace
//
// A relabel's publishing transaction changes the labels of the whole
// target at once: the patient, study and series rows and the copies of
// their labels in the rows beneath, and the keys of the instances whose
// revision is past the first (whose key the catalog holds whole). A
// replace's gives its instance the next revision, at its revision key, with
// the new checksums, size and reception; keeps the revision it superseded
// (instance_revisions); clears the instance's damage mark; and marks the
// quarantined file released. Both give each series they touch the SHA-256 of
// the manifest written for it.
//
// # Every copy
//
// A correction reaches the replicas of its series' storages too
// (correction_copies.go): its record is owed to each in its publishing
// transaction, in its purge's start and end and in a later attach, until
// the replica holds it, and an owed record keeps the purge from every
// copy; the purge removes each object from the primary and from each
// replica at the same key, records what each did, and checks every
// removed key absent on every copy before it ends. A purge and a switch of
// its storages exclude each other, and no replica is attached to a
// primary while a correction on it is purging.
//
// # Overlap
//
// A correction is refused (precondition) while another not yet ended
// covers any of the series its target covers, under the old labels or a
// relabel's new ones, compared case folded (label.Fold), but a delete of
// one instance alongside a published delete of another instance of the
// same series (as a rejection note that names some instances of a series
// makes, whose deletes wait for a person's purge); and a delete or
// relabel while a reception of any of its studies, or of its patient, has
// not ended.
//
// While a rebuild of the tenant is queued or running (Rebuilding's
// RebuildRunning), a new correction (PrepareCorrection), the publish of one
// prepared before (CommitCorrection), an undo, the start of a purge whoever
// asks it (StartPurge of a committed correction, the server's as an
// admin's), each page of a purge's objects settled (SettlePurgeTargets) and
// each older version of a manifest or metadata recorded
// (RecordPurgedObject while purging), and a purge's end (FinishPurge) are
// refused (precondition),
// changing nothing: the shadow the rebuild builds from the storages would
// miss a change made while it reads them, or read a series' manifest and
// metadata torn, and a replace would make that the catalog at its
// activation. A purge refused part way goes on from where it stopped once
// the rebuild has ended. Each check is made under the tenant's
// configuration lock, as the making of a rebuild is.
//
// A correction's prepare, publish, purge's start, a purged object's record
// and the purge's end are refused with SeriesRepairingError, writing
// nothing, while a repair holds a series the correction touches at the
// step's time (Repairs): the repair is putting an object of it back, and
// the step is retried once it ended.
type Corrections interface {
	// PreviewDelete answers what a delete of target would remove, as the
	// catalog holds it now, and the token a delete must carry (Confirm):
	// a digest of the answer and of now.
	PreviewDelete(ctx context.Context, target CorrectionTarget, now time.Time) (DeletePreview, error)
	// PrepareCorrection commits a new correction, prepared, with its audit
	// entry; it returns the correction, and false when an existing one is
	// answered instead: a delete whose confirm token made one already, a
	// replace of a quarantined file a replace not abandoned used, a
	// relabel of the same target to the same label prepared or committed
	// (one purged is done, and the same relabel asked later is new). A
	// delete's token that does not match the preview made in this
	// transaction, or is more than MaxConfirmAge old, is a precondition
	// failure, as is a correction while a switch of the storage of a series
	// it touches runs (Switching).
	PrepareCorrection(ctx context.Context, p CorrectionPrepare, audit master.AuditEntry, guard Guard) (Correction, bool, error)
	// CorrectionSeries returns the series the correction touches, by the
	// labels they had when it was made, in order of storage then Series
	// Instance UID.
	CorrectionSeries(ctx context.Context, id string) ([]CorrectionSeries, error)
	// CommitCorrection publishes a prepared correction (the publishing
	// transaction above), fixing its CommitTime and PurgeAfter from
	// c.Now and c.Grace.
	CommitCorrection(ctx context.Context, c CorrectionCommit) (Correction, error)
	// AbandonCorrection ends a prepared correction as abandoned, with why
	// (a phrase of at most MaxStateReasonLength bytes); what names a
	// delete's data stops matching.
	AbandonCorrection(ctx context.Context, id, why string, now time.Time) (Correction, error)
	// KeepRolledBack keeps, for a prepared replace or edit whose writes the
	// caller rolled back, the digests of the manifest and metadata file it
	// wrote back on the series of series (a zero metadata digest keeps none)
	// as the catalog's: a reception that committed the series between the
	// correction's write and its rollback left the catalog naming the
	// reception's manifest, which the rollback wrote over. The caller holds
	// the series' lock from its write until this answers, so no reception
	// commits between the two. A correction not prepared, of another kind,
	// or not of that series is a precondition failure.
	KeepRolledBack(ctx context.Context, id, seriesUID string, manifest, metadata SHA256) error
	// UndoCorrection undoes a committed delete, showing its rows again as
	// they were, with the reason given and an EventCatalogChanged, or a
	// committed move (Moves), or abandons a prepared relabel or move. A row
	// of the catalog that has taken one of the delete's labels since is a
	// precondition failure.
	UndoCorrection(ctx context.Context, id, reason string, now time.Time, audit master.AuditEntry, guard Guard) (Correction, error)
	// UndoDelete is UndoCorrection given line, for a delete of one
	// instance: that instance's line of its series' metadata, nil when it
	// could not be read. A series whose search values were read from the
	// instance has them read again from the line. Without it the series has
	// the values kept at the delete, and none of an attribute filled since
	// from another of its files.
	UndoDelete(ctx context.Context, id, reason string, line []byte, now time.Time, audit master.AuditEntry, guard Guard) (Correction, error)
	// StartPurge moves a committed correction to purging. With audit nil it
	// is the server's, and only a correction whose PurgeAfter has come and
	// that is not unresolved moves (never one with ManualPurge, whose
	// PurgeAfter never comes); with an audit entry it is an admin's,
	// and moves now (confirming an unresolved one). Both are refused while
	// the clock reads earlier than a time recorded; the server's is also
	// refused while the clock jumped (CheckPurgeClock). Moving to purging
	// ends the lease of every replica's row of its series being copied, and
	// keeps the latest due among them, plus ReplicaPutGrace, as the
	// correction's CopiesInFlightUntil when it is later than the one kept.
	StartPurge(ctx context.Context, id string, now time.Time, audit *master.AuditEntry, guard Guard) (Correction, error)
	// CheckPurgeClock answers a precondition failure when an automatic
	// purge may not run at now: the clock reads earlier than the latest
	// commit, purge or trusted time recorded (changing nothing), or more than
	// retention.max-clock-step after the trusted time, which also pauses
	// retention, committed before the refusal; else it records now as
	// trusted.
	CheckPurgeClock(ctx context.Context, now time.Time) error
	// PurgeTargets returns, in order (every instance, then each series'
	// metadata, then its manifest), at most limit objects of a purging
	// correction not yet settled, each saying whether a row of the catalog
	// resolves to it now. A correction an active hold covers answers the
	// hold's refusal (HoldRefusalError) and no page; the holds are read
	// once for the page, so a hold placed while its objects are being
	// removed does not stop that page. A caller therefore asks
	// CorrectionHeld again before removing each object (a read of the few
	// active holds, no write) and stops, leaving the rest unsettled, when
	// it answers a hold. While a switch of the storage of one of the
	// correction's series runs (accepted or swapped) it is a precondition
	// failure, retried later: a switch and a purge exclude each other.
	// A target's Done names the copies whose removal is recorded at the
	// switch generation each copy is at now; when one copy's generation
	// moved since, Done is empty, and every copy is asked again.
	PurgeTargets(ctx context.Context, id string, limit int) ([]PurgeTarget, error)
	// PurgedTargets returns, in PurgeTargets' order and after the target
	// given (the zero PurgeTarget for the first page), at most limit
	// objects of a purging correction settled as purged: what the purge's
	// last pass checks absent on every copy before the correction is
	// purged. While a switch of the storage of one of the correction's
	// series runs it is a precondition failure, as PurgeTargets is.
	PurgedTargets(ctx context.Context, id string, after PurgeTarget, limit int) ([]PurgeTarget, error)
	// AddPurgeTargets records objects a purging correction owns that its
	// publish did not fix (a correction known only from its record, after a
	// restore); one recorded already is left as it is.
	AddPurgeTargets(ctx context.Context, id string, targets []PurgeTarget) error
	// SettlePurgeTargets records, in one transaction, what became of each
	// of at most MaxPurgeTargets objects of a purging correction, and what
	// its storage did with each version of those purged; one settled
	// already, or a version recorded already, is left as it is. Each
	// removal is recorded at its storage's switch generation now, the one
	// it was made at: a switch is not begun while a purge of its storages
	// has an object not settled, and this is refused, as PurgeTargets is,
	// while one runs.
	SettlePurgeTargets(ctx context.Context, id string, settled []PurgeSettled) error
	// RecordPurgedObject records one object of a purging correction removed
	// from a storage, and what the storage did; recording the same object
	// and version again changes nothing. For a purged correction it records
	// what a later pass did with a version the storage retained. For a
	// purging one it is refused, as PurgeTargets is, while a switch runs.
	RecordPurgedObject(ctx context.Context, o PurgedObject) error
	// RetainedDue returns at most limit versions purged corrections
	// recorded retained whose retention has ended by now, oldest end first,
	// and then those retained with no end stated (a legal hold) that were
	// last recorded at least RetainedRetryInterval before now, oldest
	// first: a pass that records such a version retained again moves it
	// back by that interval, so every one is asked in turn.
	RetainedDue(ctx context.Context, now time.Time, limit int) ([]PurgedObject, error)
	// ClearWithdrawn removes, for a purging delete, what else names its
	// data: the quarantined files of its target (records, any reason and
	// state) and, for a study or patient, the received files of its
	// ended receptions, whose patient, study and study it gives the
	// correction's id. It returns the incoming paths whose bytes the caller
	// removes; a run again finds nothing.
	ClearWithdrawn(ctx context.Context, id string) ([]string, error)
	// FinishPurge ends a purging correction as purged: a delete's hidden
	// rows dropped (each instance's revision kept), a superseded revision
	// marked purged; for an instance delete, the series given the SHA-256 of
	// the manifest written without the instance, when its manifest is still
	// the one the purge read (ManifestBefore).
	FinishPurge(ctx context.Context, f PurgeFinish) (Correction, error)
	// RecordCopied sets how many objects a prepared relabel has copied.
	RecordCopied(ctx context.Context, id string, copied int64) error
	// MarkRecords records that every correction record of the correction
	// was written with state on the storages of its series.
	MarkRecords(ctx context.Context, id string, state record.State) error
	// CorrectionCopies answers the copies a correction reaches besides the
	// storages of its series: each replica of those storages now, by
	// primary then name, with the correction's series it is in step for at
	// the catalog's manifest digest. A replica attached after the
	// correction was made is among them; one detached is not.
	CorrectionCopies(ctx context.Context, id string) ([]CorrectionCopy, error)
	// OweRecord records that the replica could not take the correction's
	// record as its row says now, at now; one owed already is left as it
	// is. The transaction that publishes a correction owes its record to
	// every replica of its series' storages itself.
	OweRecord(ctx context.Context, id, replica string, now time.Time) error
	// MarkRecordWritten records that the replica holds the correction's
	// record written with state: what the replica was owed is cleared when
	// state is the correction's state now, and left otherwise (the
	// correction moved on since, and its record is owed at its new state).
	MarkRecordWritten(ctx context.Context, id, replica string, state record.State) error
	// RecordsOwed answers at most limit records owed, in order of
	// correction then replica, after the pair given (the zero RecordOwed
	// for the first page).
	RecordsOwed(ctx context.Context, after RecordOwed, limit int) ([]RecordOwed, error)
	// DropRecordOwed removes the record of the correction owed to the
	// storage named when that storage is not a replica of the storage of
	// any of the correction's series now, and answers whether it did; one
	// still a copy keeps what it is owed. Nothing is written to a storage
	// that is not a copy, so its row would stay owed for ever.
	DropRecordOwed(ctx context.Context, id, storage string) (bool, error)
	// NotePurge sets the state reason of a purging correction to why it
	// waits (StateReasonStorage, StateReasonHeld,
	// StateReasonCopiesInFlight), or clears it with "";
	// a correction that is not purging is left as it is.
	NotePurge(ctx context.Context, id, why string) error
	// Correction returns the correction of that id, or NotFound.
	Correction(ctx context.Context, id string) (Correction, error)
	// ReplaceOf returns the newest replace not abandoned that used the
	// quarantined file of that id, as Correction reads it, or NotFound for
	// none: one read by the file, never a page through every replace.
	ReplaceOf(ctx context.Context, quarantineID string) (Correction, error)
	// ListCorrections returns a page of the corrections the filter keeps,
	// newest first.
	ListCorrections(ctx context.Context, filter CorrectionFilter, page master.Page) ([]Correction, string, error)
	// PendingCorrections returns, in order of id after the id given, at
	// most limit corrections a start has to take up: those not ended, those
	// whose records were not written with their state, and abandoned
	// relabels whose copies were not swept.
	PendingCorrections(ctx context.Context, after string, limit int) ([]Correction, error)
	// MarkSwept records that an abandoned relabel's copies were removed.
	MarkSwept(ctx context.Context, id string) error
	// SweepableSeries answers, by Series Instance UID, which series of a
	// relabel no longer prepared may have their copies under the new labels
	// removed: those whose new path no live series and no other correction
	// not ended holds.
	SweepableSeries(ctx context.Context, id string) (map[string]bool, error)
	// DueCorrections returns, in order of PurgeAfter, at most limit
	// committed corrections whose PurgeAfter is not after now, unresolved
	// ones left out, then the purging ones a stop or a failure left.
	DueCorrections(ctx context.Context, now time.Time, limit int) ([]Correction, error)
	// AllowArrivals lets one value a purged delete holds (Correction.Holds)
	// arrive again. A delete not yet purged is a precondition failure, as is
	// a correction that is not a delete or holds nothing.
	AllowArrivals(ctx context.Context, id string, value HeldValue, reason string, now time.Time, audit master.AuditEntry,
		guard Guard) (Correction, error)
	// DeletedMatches answers which of what p names a delete not undone,
	// abandoned or allowed names, and which of those deletes a rejection note
	// made (DeletedMatch.Rejected). A rejection's delete that purges by
	// itself (a retention-expired note's) stops matching once purged: such
	// instances may be stored again (IHE RAD TF-2 4.66.4.4.3).
	DeletedMatches(ctx context.Context, p DeletedProbe) (DeletedMatch, error)
	// HeldByCorrection answers the correction not ended, and the level,
	// that holds the series path p or its study or series for arrivals, or
	// the zero value.
	HeldByCorrection(ctx context.Context, p label.Path, studyUID, seriesUID string) (CorrectionHold, error)
	// ResolveInstances answers each pair, in the order given.
	ResolveInstances(ctx context.Context, refs []InstanceRef) ([]ResolvedInstance, error)
	RelabelPointers
	Moves
}

// The bounds of corrections.
const (
	// MaxStateReasonLength is the longest state reason, the contract's.
	MaxStateReasonLength = 256
	// MaxConfirmAge is how long a delete's confirm token holds.
	MaxConfirmAge = time.Hour
	// MaxPreviewJobs is the most jobs a preview names.
	MaxPreviewJobs = 100
	// MaxResolve is the most pairs one ResolveInstances answers.
	MaxResolve = 1000
	// MaxDeletedProbe is the most series or instances one DeletedMatches
	// looks up.
	MaxDeletedProbe = 1000
	// MaxGrace is the longest grace period, the contract's 90 days.
	MaxGrace = 90 * 24 * time.Hour
	// DefaultGrace is delete.grace when the tenant sets none.
	DefaultGrace = 7 * 24 * time.Hour
	// MaxClockStep is retention.max-clock-step's built-in default: how far
	// past the last trusted time the clock may read for an automatic purge
	// to run before any check of retention's clock stored the setting. Two
	// days lets a server be stopped over a weekend without an admin.
	MaxClockStep = 48 * time.Hour
	// MaxPurgeTargets is the most objects one PurgeTargets answers.
	MaxPurgeTargets = 1000
)

// OriginPerson is the origin of a correction a person asked for;
// OriginRetention of a delete a disposal of a retention rule made.
const (
	OriginPerson    = "person"
	OriginRetention = "retention"
)

// StateReasonUnresolved is the state reason of a correction found on a
// storage with no row.
const StateReasonUnresolved = "found on storage without its row"

// StateReasonFromRecord is the state reason of a correction a restore found
// prepared in its backup and moved to the state its record says
// (Restoring.AdoptCorrection).
const StateReasonFromRecord = "moved by a restore to the state its record says"

// StateReasonRestoreHeld is the state reason of a delete a restore kept
// committed as its backup holds it, unresolved until an admin confirms it
// (Restoring.HoldCommittedDeletes): a record lagging an undo made after the
// backup cannot be told apart, and a purge cannot be undone.
const StateReasonRestoreHeld = "kept by a restore: undo it, or purge it to confirm it"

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

// The answers of ResolveInstances.
const (
	ResolvedCurrent    = "current"
	ResolvedSuperseded = "superseded"
	ResolvedDeleted    = "deleted"
	ResolvedUnknown    = "unknown"
)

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
