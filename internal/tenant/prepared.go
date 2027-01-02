// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
)

// A prepared patient or study is a label and a stable id set aside before
// any file arrives. It is a record beside the catalog, never a row of it: the
// catalog holds only what files are archived for, so every count, list and
// rebuild stays true. The commit that archives a prepared study's first files
// makes the catalog's rows with the prepared ids and marks the records filled
// in the same transaction.

// MaxPreparedSweep is the most records one pass of the sweep's methods ends
// or removes, and the most ArchivedElsewhere it takes.
const MaxPreparedSweep = 1000

// PreparedState is where a prepared record stands.
type PreparedState string

// The states of a prepared record.
const (
	// PreparedWaiting is a record no file has been archived for: the only
	// state files are matched to.
	PreparedWaiting PreparedState = "waiting"
	// PreparedFilled is a record whose patient or study the catalog holds
	// under its id.
	PreparedFilled PreparedState = "filled"
	// PreparedExpired is a record that can no longer be filled: what it was
	// for is in the catalog under another id (PreparedCause). It is kept, so
	// a caller can read why, until its expiry.
	PreparedExpired PreparedState = "expired"
)

// PreparedCause is why a record ended without being filled.
type PreparedCause string

// The causes a prepared record ends by.
const (
	// PreparedNothingArrived is a record whose expiry passed while it waited.
	// It is removed, so only its audit entry says so.
	PreparedNothingArrived PreparedCause = "nothing_arrived"
	// PreparedArchivedElsewhere is a record whose study, or whose patient's
	// label, was archived with an id and labels of its own: a commit already
	// on its way when the record was made.
	PreparedArchivedElsewhere PreparedCause = "archived_under_other_labels"
	// PreparedDataPurged is a filled patient's record removed after its data
	// was purged (RemovePurgedPrepared). Only the audit entry says it: the
	// record is gone, and no event tells of it.
	PreparedDataPurged PreparedCause = "data_purged"
)

// PreparedSource is what made a prepared record.
type PreparedSource string

// The sources of a prepared record.
const (
	// PreparedByAPI is a request that prepares a patient or a study.
	PreparedByAPI PreparedSource = "api"
	// PreparedByUpload is an upload that gave labels with its files.
	PreparedByUpload PreparedSource = "upload"
	// PreparedByRetrieve is a retrieve from a node that gave labels.
	PreparedByRetrieve PreparedSource = "retrieve"
)

// The details the store adds to the audit entry of a change of a prepared
// record, beside the record's id as the entry's object: never a label or a
// UID.
const (
	// DetailPreparedSource is what made the record (PreparedSource).
	DetailPreparedSource = "source"
	// DetailPreparedUIDGiven is "true" when the caller gave a study's UID.
	DetailPreparedUIDGiven = "uid_given"
)

// uidWithheld is what a PreparedUID says of itself wherever it is printed.
const uidWithheld = "[a Study Instance UID, withheld]"

// PreparedUID is a prepared study's Study Instance UID as the port takes it:
// the two keyed digests a study is found by, which are kept, and the two
// UIDs it could be archived under, which are not. The UIDs are only compared
// with the catalog in the transaction that prepares the study; a given UID is
// an identifier of the patient's exam, so it is written in no table, error or
// log. The type prints as a placeholder, so a value caught in a log line or
// an error says nothing.
type PreparedUID struct {
	joinKey, joinKeyAsReceived string
	remapped, asReceived       string
}

// NewPreparedUID returns the UID of the digests and archived forms given:
// joinKey is the digest of remapped, the UID a receiver that de-identifies
// archives it under, and joinKeyAsReceived that of asReceived, the UID as a
// receiver that archives as received keeps it.
func NewPreparedUID(joinKey, joinKeyAsReceived, remapped, asReceived string) PreparedUID {
	return PreparedUID{joinKey: joinKey, joinKeyAsReceived: joinKeyAsReceived, remapped: remapped, asReceived: asReceived}
}

// JoinKeys returns the digests, remapped first.
func (u PreparedUID) JoinKeys() (remapped, asReceived string) { return u.joinKey, u.joinKeyAsReceived }

// ArchivedForms returns the UIDs the study could be archived under, remapped
// first. A caller compares them and keeps neither.
func (u PreparedUID) ArchivedForms() (remapped, asReceived string) { return u.remapped, u.asReceived }

// Format implements fmt.Formatter: the placeholder for every verb.
func (u PreparedUID) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, uidWithheld) }

// LogValue implements slog.LogValuer: the placeholder.
func (u PreparedUID) LogValue() slog.Value { return slog.StringValue(uidWithheld) }

// MarshalJSON implements json.Marshaler: the placeholder.
func (u PreparedUID) MarshalJSON() ([]byte, error) { return json.Marshal(uidWithheld) }

// MintedUID returns the UID the server made for the prepared study of the id.
// It is made from the id with the tenant's key and kept nowhere, so the caller
// that has the key supplies it (prepared.Mint).
//
// A driver calls it once the study is about to take another UID and before it
// looks for files of this one. Its error refuses the change: the caller looks
// there for files the server took and no database shows yet, and those leave
// the server's memory only once the database shows them, so looked for in this
// order none of them is missed. A file that is in neither is not seen: one the
// disk could not give when the server started, or one whose quarantine record
// could not be written since its id was taken. It waits on the disk for the
// next start.
type MintedUID func(id string) (PreparedUID, error)

// NewPreparedPatient is a prepared patient as its maker gives it.
type NewPreparedPatient struct {
	// ID is the patient's stable id (NewPatientID), which the catalog's row
	// takes when its first files are archived.
	ID string
	// Label is the patient's label.
	Label string
	// Source is what makes it.
	Source PreparedSource
	// KeyID is the id of the key that makes it, empty for the local operator.
	KeyID string
	// Expires is when it ends if nothing arrived; after Now.
	Expires time.Time
	// MaxWaiting, when positive, is the most patients the tenant may hold
	// waiting once this one is made (prepared.max-waiting), counted in the
	// transaction that makes it.
	MaxWaiting int64
	// Now is when it is made.
	Now time.Time
}

// NewPreparedStudy is a prepared study as its maker gives it.
type NewPreparedStudy struct {
	// ID is the study's stable id (NewStudyID), which the catalog's row takes
	// when its first files are archived.
	ID string
	// NewPatientID is the stable id its patient takes when the tenant holds
	// neither an archived nor a prepared patient of the label; the study then
	// makes the prepared patient too.
	NewPatientID string
	// PatientLabel is its patient's label.
	PatientLabel string
	// Label is its own label, or empty when only the patient's is given: the
	// naming rule then makes the study's when its files arrive.
	Label string
	// UID is its Study Instance UID, given or minted.
	UID PreparedUID
	// UIDGiven says the caller gave the UID; a minted one may be replaced once
	// by an upload's (BindPreparedStudy).
	UIDGiven bool
	// Source, KeyID, Expires, MaxWaiting and Now are as NewPreparedPatient's;
	// MaxWaiting bounds the waiting studies, and the waiting patients too when
	// the study makes one.
	Source     PreparedSource
	KeyID      string
	Expires    time.Time
	MaxWaiting int64
	// MaxUnderPatient, when positive, is the most studies that may wait under
	// one patient once this one is made (MaxStudiesUnderPatient).
	MaxUnderPatient int64
	// MakerKeys and MaxOfMaker bound what one maker prepares: with keys, the
	// studies waiting that any of them made (MaxStudiesOfUploader).
	MakerKeys  []string
	MaxOfMaker int64
	// OwnKey is as PreparedChange's: with it, a study that would move the
	// expiry of a patient another prepared is refused.
	OwnKey string
	Now    time.Time
}

// MaxStudiesUnderPatient is the most prepared studies that wait under one
// patient. A new label or a merge of the patient changes each of them in one
// transaction, which other changes of the tenant wait for.
const MaxStudiesUnderPatient = 1000

// MaxStudiesOfUploader is the most prepared studies waiting that a key which
// can only upload has made, with the keys it was rotated from: such a key makes
// them with its files, and must not use up the tenant's bound for everybody.
const MaxStudiesOfUploader = 1000

// PreparedPatient is a prepared patient as the tenant keeps it.
type PreparedPatient struct {
	// ID, Label, Source, KeyID and Expires are what its maker gave; a study
	// prepared under it moves Expires to its own when that is later.
	ID, Label string
	Source    PreparedSource
	KeyID     string
	Expires   time.Time
	// State is where it stands, Cause why it expired.
	State PreparedState
	Cause PreparedCause
	// Created is when it was made and Updated when it last changed.
	Created, Updated time.Time
	// Filled is when its first files were archived, the zero time before.
	Filled time.Time
}

// PreparedStudy is a prepared study as the tenant keeps it. It carries
// neither its UID nor the digests of it: whether a study is prepared for a
// UID is asked with the UID's digest (WaitingPreparedStudies).
type PreparedStudy struct {
	// ID, PatientLabel, Label, UIDGiven, Source, KeyID and Expires are what
	// its maker gave.
	ID, PatientLabel, Label string
	UIDGiven                bool
	Source                  PreparedSource
	KeyID                   string
	Expires                 time.Time
	// PatientID is the stable id of its patient, prepared or archived.
	PatientID string
	// State is where it stands, Cause why it expired.
	State PreparedState
	Cause PreparedCause
	// Created is when it was made and Updated when it last changed.
	Created, Updated time.Time
	// Filled is when its first files were archived, the zero time before.
	Filled time.Time
}

// PreparedFilter is which prepared records a list answers.
type PreparedFilter struct {
	// State, when not empty, keeps only the records at it.
	State PreparedState
	// PatientLabel, when not empty, keeps only the patient of the label or its
	// studies, whatever the case of its letters.
	PatientLabel string
	// KeyID, when not empty, keeps only the records the key of the id made.
	KeyID string
}

// ArchivedElsewhere names a waiting prepared study and the archived Study
// Instance UID its digest matched (EndPreparedStudies).
type ArchivedElsewhere struct {
	// ID is the prepared study's.
	ID string
	// StudyUID is the UID the catalog archived the study under. It is the
	// catalog's own, never a UID a caller gave.
	StudyUID string
}

// PreparedEnd is a record the sweep ends, for the audit entry of its end.
type PreparedEnd struct {
	// ID is the prepared patient's or study's.
	ID string
	// Cause is why it ends.
	Cause PreparedCause
	// Source is what made it; UIDGiven says a study's UID was given.
	Source   PreparedSource
	UIDGiven bool
}

// PreparedAudit returns the audit entry of a record the sweep ends: it names
// the record by its id, never by a label or a UID.
type PreparedAudit func(e PreparedEnd) master.AuditEntry

// Prepared keeps a tenant's prepared patients and studies. They are in the
// tenant's database and its backup, in no storage: a rebuild of the catalog
// leaves them as they are, and a rebuild from storages with no backup has
// none.
//
// Each change writes its event in its transaction (PreparedRecordChanged), but
// a patient prepared or filled, which none tells: study_prepared and
// study_filled of its studies name it.
//
// A label, a digest or an id is held by at most one waiting record. A record
// past its expiry, by the clock retention trusts (RetentionClock.PreparedNow),
// is matched to no file from that moment, and keeps holding its labels until
// the sweep removes it.
type Prepared interface {
	// CreatePreparedPatient stores p with its audit entry, then runs guard,
	// in one transaction, and returns it as stored. A label a patient of the
	// catalog or a waiting record holds is a Conflict (a LabelConflict of
	// FaultCaseCollision when only the case of its letters differs); one a
	// correction not ended holds is the Conflict of HeldError; one a delete
	// still names (Corrections.DeletedMatches), whatever the case of its
	// letters, is a precondition failure until its arrivals are allowed, since
	// files archived under it would bring the deleted patient back; the bound
	// reached is a precondition failure. A request sent again with its claim
	// (master.DetailClientRequestID) is a Conflict as every other change's is.
	CreatePreparedPatient(ctx context.Context, p NewPreparedPatient, audit master.AuditEntry, guard Guard) (PreparedPatient, error)
	// CreatePreparedStudy stores s, and its prepared patient when the tenant
	// has none of the label, as CreatePreparedPatient does. A label held by a
	// study that waits under the patient, by the patient's label or by one the
	// patient had before a relabel or a merge, is a Conflict. A UID the catalog
	// holds, or a waiting record does, is a Conflict; one a reception not
	// ended brings, or a delete still names, is a precondition failure. JudgePreparedStudy says what is
	// refused, in which order.
	CreatePreparedStudy(ctx context.Context, s NewPreparedStudy, audit master.AuditEntry, guard Guard) (PreparedStudy, error)
	// PreparedPatient and PreparedStudy return the record of the id, or
	// NotFound.
	PreparedPatient(ctx context.Context, id string) (PreparedPatient, error)
	PreparedStudy(ctx context.Context, id string) (PreparedStudy, error)
	// PreparedPatientNow returns where the patient of the stable id is in the
	// catalog now, a merge followed only once it can no longer be undone.
	PreparedPatientNow(ctx context.Context, id string) (PreparedPatientNow, error)
	// PreparedPatientIdentity returns the keyed digest of the patient identity
	// the first files of the prepared patient of the id were de-identified by
	// (CommitIdentity.Patient), empty while it has none, and false when no
	// record has the id.
	PreparedPatientIdentity(ctx context.Context, id string) (string, bool, error)
	// StudyIDTaken reports whether a study of the catalog has the stable id, or
	// one a delete that can be undone hides: the undo brings it back with it.
	StudyIDTaken(ctx context.Context, id string) (bool, error)
	// ListPreparedPatients and ListPreparedStudies return a page of the
	// records f keeps, newest first, and the cursor of the next page, empty
	// after the last.
	ListPreparedPatients(ctx context.Context, f PreparedFilter, page master.Page) ([]PreparedPatient, string, error)
	ListPreparedStudies(ctx context.Context, f PreparedFilter, page master.Page) ([]PreparedStudy, string, error)
	// WaitingPreparedStudies returns the studies waiting, and not past their
	// expiry at now, that the digest of an archived Study Instance UID finds,
	// by either of their digests. Each digest is held once, so there are at
	// most two: one found as received and another as remapped, which only a
	// UID that is another's remapped form gives, and which names neither.
	WaitingPreparedStudies(ctx context.Context, joinKey string, now time.Time) ([]PreparedStudy, error)
	// WaitingPreparedPatient returns the patient of the label (folded)
	// waiting and not past its expiry at now, and false when there is none:
	// files the naming rule puts under a prepared patient's label are
	// archived with its id.
	WaitingPreparedPatient(ctx context.Context, patientLabel string, now time.Time) (PreparedPatient, bool, error)
	// WaitingPreparedStudyOf returns the study of the labels (folded) waiting
	// and not past its expiry at now, and false when there is none. One that
	// waits under a patient merged into that of the label is of it too, though
	// the merge can still be undone: the files of another study archived by
	// its label would end it once the merge is purged.
	WaitingPreparedStudyOf(ctx context.Context, patientLabel, studyLabel string, now time.Time) (PreparedStudy, bool, error)
	// BindPreparedStudy gives the waiting study of the id the UID given in
	// place of its minted one, once, with the audit entry and guard. The same
	// UID again is answered as it stands with no entry; another UID than the
	// one given is a Conflict; a record not waiting, or past its expiry, is a
	// precondition failure; a UID archived, arriving or prepared elsewhere is
	// refused as CreatePreparedStudy refuses it. While files sent with the UID
	// made for it (minted), in either form they could be archived under, can
	// still be archived, the bind is a precondition failure that says what to
	// do about them (MintedFiles): they would lose the labels they were sent
	// for, and be archived under the naming rule's. Such files are in a
	// reception not ended (or one given the study's id), in one that failed and
	// was neither retried nor discarded, held in quarantine with their bytes,
	// or released from it into no reception and not checked again yet, for
	// MaxReleasedWait at most.
	BindPreparedStudy(ctx context.Context, id string, uid PreparedUID, minted MintedUID, now time.Time, audit master.AuditEntry, guard Guard) (PreparedStudy, error)
	// GiveStudyLabels takes the labels an upload gives the study of the UID of
	// s, before its first file is kept, in one transaction: two uploads of one
	// study cannot both name it. remapped says the receiver of the files
	// archives them under UIDs of its own. A study waiting for the UID, or
	// archived under it as this receiver archives, is answered as it stands
	// when its labels are those given (JudgeGivenLabels), so an upload sent
	// again is accepted, and with a Conflict when they are not: an upload
	// relabels nothing. A waiting study near its expiry is kept for the time of
	// a new one, so that it does not end between the answer and the archiving;
	// for a retrieve it is, whenever that time is the later.
	// A study waiting under these labels for a minted UID is given this one, as
	// BindPreparedStudy does, and refused as it refuses it while files of the
	// minted UID can still be archived. Otherwise s is stored as CreatePreparedStudy
	// stores it, and refused as it refuses it. What changes a record writes the
	// audit entry with the record's id as its object, and runs guard.
	GiveStudyLabels(ctx context.Context, s NewPreparedStudy, remapped bool, minted MintedUID, audit master.AuditEntry, guard Guard) error
	// UpdatePreparedPatient and UpdatePreparedStudy change the label and the
	// expiry of a waiting record with the audit entry and guard, and return it
	// as it is then. JudgePreparedChange says which record takes no change: one
	// that changed since it was read, one not waiting or past its expiry, one
	// the catalog has, and one whose id a reception not ended was given. A new
	// label is refused as a create of it would be, the record itself apart. A
	// patient's label is its waiting studies' too, changed with it; its expiry
	// is never before theirs, and a study's later one moves it.
	UpdatePreparedPatient(ctx context.Context, c PreparedChange, audit master.AuditEntry, guard Guard) (PreparedPatient, error)
	UpdatePreparedStudy(ctx context.Context, c PreparedChange, audit master.AuditEntry, guard Guard) (PreparedStudy, error)
	// RemovePreparedPatient and RemovePreparedStudy remove a waiting record
	// with the audit entry and guard, and return it as it was. One not waiting
	// is a precondition failure, as is a patient with a study waiting, and one
	// whose id a reception not ended was given, whose files are being archived
	// with it; one not there is NotFound. Removing a study leaves the patient prepared for it.
	RemovePreparedPatient(ctx context.Context, id string, audit master.AuditEntry, guard Guard) (PreparedPatient, error)
	RemovePreparedStudy(ctx context.Context, id string, audit master.AuditEntry, guard Guard) (PreparedStudy, error)
	// OldestWaitingPreparedStudy returns when the oldest study waiting was
	// made, and false when none waits: where the sweep's read of the
	// receptions starts.
	OldestWaitingPreparedStudy(ctx context.Context) (time.Time, bool, error)
	// EndPreparedStudies ends, as PreparedArchivedElsewhere, each study given
	// that still waits while the catalog holds its archived UID under another
	// id, each with its audit entry, and returns how many it ended.
	EndPreparedStudies(ctx context.Context, archived []ArchivedElsewhere, now time.Time, audit PreparedAudit) (int, error)
	// ReconcilePrepared brings the waiting records in step with the catalog,
	// at most limit of each way out of it (1 to MaxPreparedSweep), and returns
	// how many it changed. One whose id a row of the catalog holds is filled,
	// as when a backup older than its files was restored. A study follows its
	// patient: the archived one with its label, one a merge that can no longer
	// be undone absorbed it into, and the label either has now. Ended as
	// PreparedArchivedElsewhere are a study whose labels are another study's by
	// then, archived or prepared, and a patient whose label the catalog gave
	// another id.
	ReconcilePrepared(ctx context.Context, now time.Time, limit int, audit PreparedAudit) (int, error)
	// RemoveExpiredPrepared removes at most limit records of each kind (1 to
	// MaxPreparedSweep) not filled whose expiry is at or before now, and
	// returns how many: one that waited with its audit entry, one ended before
	// without a second. A patient stays while a study of it waits, and either
	// stays while a reception not ended has its id. A study given its UID stays
	// too while a retrieve job made at or before its expiry has not ended,
	// however long that waits, and is found as one not past its expiry. None is removed while the
	// clock is not trusted (RetentionClock.PreparedNow).
	RemoveExpiredPrepared(ctx context.Context, now time.Time, limit int, audit PreparedAudit) (int, error)
	// RemovePurgedPrepared removes the filled prepared patients whose data a
	// delete purged and which that purge kept for a reception not ended
	// (1 to MaxPreparedSweep records read after the id given, empty to start),
	// and returns how many it removed and the id to go on after, empty once it
	// read the last. Each is removed with its audit entry, as
	// PreparedDataPurged, and no event: the delete's told the feed. One stays
	// while the catalog has the patient or the one it was merged into, while an
	// undo can bring back either or a study of them, while a study waits under
	// it, and while a reception not ended has its id. None is removed while a
	// rebuild has not ended, nor one no delete of whose data was ever purged,
	// as of a patient a rebuild did not find; a purge of one study is enough
	// for the record to go once the catalog has nothing of the patient.
	RemovePurgedPrepared(ctx context.Context, after string, now time.Time, limit int, audit PreparedAudit) (int, string, error)
}
