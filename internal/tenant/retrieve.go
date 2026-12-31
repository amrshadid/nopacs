// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// JobRetrieve is the kind of a retrieve job: whole studies pulled in from
// one of the tenant's nodes (Nodes), one unit per study, each file landing
// through the node's receiver, so the receiver's routing, de-identification,
// quarantine and checksums apply as to every arrival.
const JobRetrieve JobKind = "retrieve"

// RetrieveStudyState is where one study of a retrieve job is, the order a
// study goes through and never back, but for a study retrieving again after
// a restart cut its retrieve short.
type RetrieveStudyState string

// The states of a study.
const (
	// RetrieveQueued is a study not yet asked of the node.
	RetrieveQueued RetrieveStudyState = "queued"
	// RetrieveRetrieving is a study being asked: the C-MOVE, C-GET or
	// WADO-RS runs. A restart finds it here and asks again.
	RetrieveRetrieving RetrieveStudyState = "retrieving"
	// RetrieveArriving is a study the node answered whose receptions have
	// not all ended.
	RetrieveArriving RetrieveStudyState = "arriving"
	// RetrieveDone is a study whose arrivals are counted.
	RetrieveDone RetrieveStudyState = "done"
	// RetrieveFailed is a study that could not be retrieved.
	RetrieveFailed RetrieveStudyState = "failed"
)

// Ended reports whether a study in s is done or failed.
func (s RetrieveStudyState) Ended() bool { return s == RetrieveDone || s == RetrieveFailed }

// The bounds of retrieves.
const (
	// MaxRetrieveStudies is the most studies one retrieve job pulls in.
	MaxRetrieveStudies = 1000
	// MaxRetrieveLabels is the most studies one retrieve gives their labels.
	// They are stored in the transaction that makes the job, about 30
	// statements each, while other changes of the tenant's prepared records
	// and configuration wait: more could outlast a caller's patience and then
	// be undone, each time it is tried.
	MaxRetrieveLabels = 200
	// MaxRetrieveMissing is the most missing instances a study's report
	// lists; the others are counted.
	MaxRetrieveMissing = 1000
	// MaxRetrieveStudyPage is the most studies one read answers.
	MaxRetrieveStudyPage = 1000
	// MaxSealedSelectionLength bounds a retrieve's sealed selection: at
	// most MaxRetrieveStudies UIDs of 64 bytes and their separators, and
	// what sealing adds.
	MaxSealedSelectionLength = 80 << 10
	// UnknownExpected is a study's expected count when the node did not
	// say how many instances it holds.
	UnknownExpected = -1
)

// ErrRetrieveEnded is in the chain of a retrieve's step refused because its
// job has ended: a cancel stops what the runner records.
var ErrRetrieveEnded = errors.New("the retrieve job has ended")

// RetrieveQueue is a retrieve job to make.
type RetrieveQueue struct {
	// ID is the job's id, given by the caller.
	ID string
	// Node names the node it pulls from; Receiver and Method are the
	// node's when the job is made, which the job keeps.
	Node, Receiver string
	Method         NodeMethod
	// Verify says each study is checked instance by instance once it
	// arrived.
	Verify bool
	// Reason is why, a person's words.
	Reason string
	// KeyID is the key that asked, empty for the local operator.
	KeyID string
	// Selection is the original Study Instance UIDs it asks for, in the
	// order of its units, sealed by the caller with the installation key
	// (place.SealRetrieveSelection); the store keeps it as given and never
	// answers it but to the job's runner.
	Selection []byte
	// Expected is, for each study in the selection's order, the instances
	// the node said it holds, UnknownExpected when it did not say.
	Expected []int64
	// StudyKeys is, for each study in the selection's order, a keyed digest
	// of its original Study Instance UID under the installation key, which
	// tells two retrieves of one study apart without the original: a study
	// a retrieve of the tenant not ended asks for is refused.
	StudyKeys []string
	// AsReceived says the receiver archives as received when the job is
	// made, so its studies' archived UIDs are originals.
	AsReceived bool
	// Labels are the labels it gives its studies, at most one for each and
	// MaxRetrieveLabels in all; they are stored as prepared studies and not
	// with the job.
	Labels []RetrieveLabels
	// Minted returns the UID the server made for the prepared study of an id,
	// needed with Labels: a study waiting for that UID may take one of theirs
	// instead. It is made with the tenant's key and kept nowhere, so the caller
	// that has the key supplies it, and it is called while the job is made.
	Minted MintedUID
	// Now is when.
	Now time.Time
}

// RetrieveLabels are the labels a retrieve gives one of its studies.
type RetrieveLabels struct {
	// Study is the labels as a prepared study, of source PreparedByRetrieve.
	Study NewPreparedStudy
	// Audit is the entry of the record they make or change, with the record's
	// id as its object. It claims no request: the job's entry does.
	Audit master.AuditEntry
}

// RetrieveLabelsRefused returns the refusal err of the labels at place i of a
// retrieve, with the place named and nothing else said of them. Another
// failure is returned as it is.
func RetrieveLabelsRefused(i int, err error) error {
	switch kind := fault.KindOf(err); kind {
	case fault.Invalid, fault.Conflict, fault.Precondition:
		return fault.Wrap(kind, err, "labels["+strconv.Itoa(i)+"]: "+fault.Message(err))
	}
	return err
}

// validateRetrieveLabels returns an Invalid error unless labels can be given
// to a retrieve of n studies.
func validateRetrieveLabels(labels []RetrieveLabels, n int) error {
	if len(labels) > n {
		return invalid("a retrieve gives labels to at most each of its studies")
	}
	if len(labels) > MaxRetrieveLabels {
		return tooManyLabels()
	}
	for i, l := range labels {
		if l.Study.Source != PreparedByRetrieve || !l.Study.UIDGiven {
			return invalid("the labels a retrieve gives are of its source and of a given Study Instance UID")
		}
		if err := l.Study.Validate(); err != nil {
			return RetrieveLabelsRefused(i, err)
		}
	}
	return nil
}

// Validate returns an Invalid error unless q is well formed.
func (q RetrieveQueue) Validate() error {
	if err := master.ValidateID("job id", q.ID); err != nil {
		return err
	}
	if err := ValidateName("node", q.Node); err != nil {
		return err
	}
	if err := ValidateName("receiver", q.Receiver); err != nil {
		return err
	}
	if q.Method != NodeMove && q.Method != NodeGet && q.Method != NodeWADO {
		return invalid("a retrieve's method is move, get or wado")
	}
	if err := validateCorrectionReason("retrieve's reason", q.Reason); err != nil {
		return err
	}
	if q.KeyID != "" {
		if err := master.ValidateID("key id", q.KeyID); err != nil {
			return err
		}
	}
	if len(q.Selection) == 0 || len(q.Selection) > MaxSealedSelectionLength {
		return invalid("a retrieve's sealed selection is 1 to " + strconv.Itoa(MaxSealedSelectionLength) + " bytes")
	}
	if len(q.Expected) < 1 || len(q.Expected) > MaxRetrieveStudies {
		return invalid("a retrieve pulls in 1 to " + strconv.Itoa(MaxRetrieveStudies) + " studies")
	}
	for _, e := range q.Expected {
		if e < UnknownExpected {
			return invalid("a study's expected count is not negative, or -1 for unknown")
		}
	}
	if len(q.StudyKeys) != len(q.Expected) {
		return invalid("a retrieve gives one study key per study")
	}
	for i, k := range q.StudyKeys {
		if len(k) != 64 || strings.Trim(k, "0123456789abcdef") != "" {
			return invalid("a study key is 64 lowercase hexadecimal digits")
		}
		for _, o := range q.StudyKeys[:i] {
			if o == k {
				return invalid("a retrieve names each study once")
			}
		}
	}
	if err := validateRetrieveLabels(q.Labels, len(q.Expected)); err != nil {
		return err
	}
	if len(q.Labels) > 0 && q.Minted == nil {
		return invalid("a retrieve that gives labels says how a prepared study's own UID is made")
	}
	return master.ValidateTime("time", q.Now)
}

// RetrieveJob is a retrieve job's own part.
type RetrieveJob struct {
	// Job is the job. Its Counts read: Instances, the sum of what the node
	// said each study holds where it said; sent, the instances archived or
	// found the same as one held; refused, those quarantined; Series, the
	// studies; SeriesDone, those whose unit ended.
	Job Job
	// Node, Receiver and Method say where it pulls from and how.
	Node, Receiver string
	Method         NodeMethod
	// Verify says each study is checked instance by instance.
	Verify bool
	// Reason is the reason it was made with.
	Reason string
	// Studies counts its studies in each state.
	Studies map[RetrieveStudyState]int64
	// Dropped is how many files of its studies that ended the receiver's
	// discard rules dropped: in none of the job's counts.
	Dropped int64
	// SelectionHeld says the sealed selection is still kept: false once the
	// job ended.
	SelectionHeld bool
	// AsReceived says its receiver archived as received when it was made.
	AsReceived bool
}

// StudyCount returns every study of the job.
func (r RetrieveJob) StudyCount() int64 {
	var n int64
	for _, c := range r.Studies {
		n += c
	}
	return n
}

// RetrieveStudy is one study of a retrieve job and what became of it.
type RetrieveStudy struct {
	// Unit is its place in the job, from 0: its place in the selection.
	Unit int
	// State is where it is.
	State RetrieveStudyState
	// ArchivedStudyUID is its Study Instance UID as the receiver archives
	// it, set once something of it arrived.
	ArchivedStudyUID string
	// Expected is the instances the node said it holds, or UnknownExpected.
	Expected int64
	// Started is when its retrieve last began; Answered when the node
	// answered it. Zero before.
	Started, Answered time.Time
	// The node's final counts, its Failed SOP Instance UID List's length
	// and its final status.
	NodeCompleted, NodeFailed, NodeWarning, NodeFailedUIDs int64
	NodeStatus                                             int32
	// What arrived over every reception its files opened after Started, and
	// Foreign, the files of another study a C-GET or WADO-RS refused.
	Received, Archived, Duplicate, Quarantined, Receptions, Foreign int64
	// Dropped is how many of its files the receiver's discard rules dropped
	// since the node was last asked for it whole: part of what the node sent,
	// and none of it missing. DroppedBefore is the receiver's count of the
	// study then.
	Dropped, DroppedBefore int64
	// QuarantinedByReason counts the quarantined files by reason.
	QuarantinedByReason map[QuarantineReason]int64
	// PatientLabel and StudyLabel are where it was archived.
	PatientLabel, StudyLabel string
	// Missing are the archived SOP Instance UIDs a verification found the
	// catalog lacks, at most MaxRetrieveMissing; MissingNotListed counts
	// the others.
	Missing          []string
	MissingNotListed int64
	// Differs says it differs from what was expected; Detail says why, or
	// why it failed, in fixed words.
	Differs bool
	Detail  string
	// Attempts counts the passes that could not reach the node for it
	// (DeferRetrieveStudy); RetryAfter is when one queued again after such
	// a pass is next asked, zero for at once.
	Attempts   int
	RetryAfter time.Time
}

// RetrieveAnswer is the node's answer to one study's retrieve.
type RetrieveAnswer struct {
	// JobID and Unit name the study.
	JobID string
	Unit  int
	// Failed says the study could not be retrieved at all: the node could
	// not be reached or refused; Detail says why in fixed words. The study
	// then ends failed.
	Failed bool
	Detail string
	// The node's final counts, its failed UIDs' count and status.
	NodeCompleted, NodeFailed, NodeWarning, NodeFailedUIDs int64
	NodeStatus                                             int32
	// Foreign counts the files of another study a C-GET or WADO-RS refused
	// before they were kept.
	Foreign int64
	// Now is when.
	Now time.Time
}

// Validate returns an Invalid error unless a can be recorded.
func (a RetrieveAnswer) Validate() error {
	if err := master.ValidateID("job id", a.JobID); err != nil {
		return err
	}
	if a.Unit < 0 || a.Unit >= MaxRetrieveStudies {
		return invalid("a study's unit is 0 to 999")
	}
	if a.NodeCompleted < 0 || a.NodeFailed < 0 || a.NodeWarning < 0 || a.NodeFailedUIDs < 0 || a.Foreign < 0 {
		return invalid("a node's counts are not negative")
	}
	if err := validateText("detail", a.Detail, 0, MaxFailureLength); err != nil {
		return err
	}
	return master.ValidateTime("time", a.Now)
}

// RetrieveArrival is what arrived of one study, counted once its
// receptions ended.
type RetrieveArrival struct {
	// JobID and Unit name the study.
	JobID string
	Unit  int
	// What arrived, over every reception its files opened.
	Received, Archived, Duplicate, Quarantined, Receptions int64
	// Dropped is how many files the receiver's discard rules dropped of it.
	Dropped int64
	// ArchivedStudyUID is the study's archived UID, recorded only when
	// something arrived (Receptions > 0); empty otherwise.
	ArchivedStudyUID string
	// QuarantinedByReason counts the quarantined files by reason.
	QuarantinedByReason map[QuarantineReason]int64
	// PatientLabel and StudyLabel are where it was archived, empty when
	// nothing was.
	PatientLabel, StudyLabel string
	// Missing are archived SOP Instance UIDs the catalog lacks, at most
	// MaxRetrieveMissing; MissingNotListed counts the others.
	Missing          []string
	MissingNotListed int64
	// Differs says it differs from what was expected; Detail says why.
	Differs bool
	Detail  string
	// Now is when.
	Now time.Time
}

// Validate returns an Invalid error unless a can be recorded.
func (a RetrieveArrival) Validate() error {
	if err := master.ValidateID("job id", a.JobID); err != nil {
		return err
	}
	if a.Unit < 0 || a.Unit >= MaxRetrieveStudies {
		return invalid("a study's unit is 0 to 999")
	}
	if a.Received < 0 || a.Archived < 0 || a.Duplicate < 0 || a.Quarantined < 0 || a.Receptions < 0 || a.Dropped < 0 || a.MissingNotListed < 0 {
		return invalid("a study's counts are not negative")
	}
	if (a.ArchivedStudyUID != "") != (a.Receptions > 0) {
		return invalid("a study's archived UID is recorded exactly when something of it arrived")
	}
	if a.ArchivedStudyUID != "" {
		if err := ValidateStudyUID(a.ArchivedStudyUID); err != nil {
			return err
		}
	}
	for r, n := range a.QuarantinedByReason {
		if !r.Valid() || n < 0 {
			return invalid("a quarantine count names a reason of the contract and is not negative")
		}
	}
	if len(a.Missing) > MaxRetrieveMissing {
		return invalid("a study lists at most " + strconv.Itoa(MaxRetrieveMissing) + " missing instances")
	}
	for _, u := range a.Missing {
		if err := ValidateInstanceUID(u); err != nil {
			return err
		}
	}
	if a.PatientLabel != "" {
		if err := ValidateLabel("patient", a.PatientLabel); err != nil {
			return err
		}
	}
	if a.StudyLabel != "" {
		if err := ValidateLabel("study", a.StudyLabel); err != nil {
			return err
		}
	}
	if err := validateText("detail", a.Detail, 0, MaxFailureLength); err != nil {
		return err
	}
	return master.ValidateTime("time", a.Now)
}

// Retrieves is what a tenant's database keeps of retrieve jobs: the job,
// its sealed selection of originals until it ends, and its studies, which
// name a study by its archived UID only.
type Retrieves interface {
	// QueueRetrieve makes a retrieve job of q.ID (kind JobRetrieve), queued,
	// with one study queued per entry of q.Expected, its audit entry and
	// event, in one transaction, and answers it. A node the tenant does not
	// have is NotFound; a rebuild running, and a study (by its key) that a
	// retrieve of the tenant not ended asks for, are precondition failures:
	// two retrieves of one study at once would each count the other's
	// arrivals, which are told apart by study only. In the same transaction
	// each of q.Labels is taken as Prepared.GiveStudyLabels takes an upload's,
	// with its entry and event; one refused refuses the retrieve, by its place
	// (RetrieveLabelsRefused), and nothing is stored.
	QueueRetrieve(ctx context.Context, q RetrieveQueue, audit master.AuditEntry, guard Guard) (Job, error)
	// RetrieveJob answers the retrieve job of that id with the count of its
	// studies in each state; NotFound for none, or a job of another kind.
	RetrieveJob(ctx context.Context, id string) (RetrieveJob, error)
	// RetrieveJobsNotEnded answers the ids of the retrieve jobs that have not
	// ended, oldest first.
	RetrieveJobsNotEnded(ctx context.Context) ([]string, error)
	// RetrieveSelection answers the job's sealed selection, as stored, for
	// its runner alone; NotFound once the job ended and it was deleted.
	RetrieveSelection(ctx context.Context, id string) ([]byte, error)
	// RetrieveStudies returns at most limit (1 to MaxRetrieveStudyPage)
	// studies of the job after the unit after (-1 for the first), in unit
	// order, each with its quarantine counts and missing instances.
	RetrieveStudies(ctx context.Context, id string, after, limit int) ([]RetrieveStudy, error)
	// ListRetrieveStudies returns a page of the job's studies in unit
	// order, as RetrieveStudies answers them, for a report.
	ListRetrieveStudies(ctx context.Context, id string, page master.Page) ([]RetrieveStudy, string, error)
	// StartRetrieveStudy moves a queued study, or one retrieving that a stop
	// cut short, to retrieving, with Started now the first time (a retrieve
	// asked again keeps its first Started, so files of the first attempt
	// are still counted), and the job queued to running. A study in another state, and a job ended,
	// refuse it (ErrRetrieveEnded for the second). A queued study its node
	// holds now (Node.PullHold, with the node as it is stored) is refused
	// with a *RetrieveHeldError in the chain and nothing changed: no attempt
	// is counted. The check and the start are one step whatever number of
	// jobs pull from the node, and a study begun by C-MOVE or C-GET is
	// recorded for the node's studies an hour with it. One retrieving
	// already is never held, nor counted again.
	// archivedUID is the study's UID as the receiver archives it, empty when
	// not known: with it, each start keeps what the receiver's discard rules
	// had dropped of the study until then (RetrieveStudy.DroppedBefore), since
	// the node, asked again, sends the whole study again: a file dropped once
	// in each try would else count twice, and hide an instance lost.
	StartRetrieveStudy(ctx context.Context, id string, unit int, archivedUID string, now time.Time) error
	// RetrieveHold answers what holds the queued studies of the job at now,
	// read from the node as it is stored, so a changed window shows at once;
	// the zero RetrieveHold for a job ended or with no study queued, and for
	// one whose node is gone.
	RetrieveHold(ctx context.Context, id string, now time.Time) (RetrieveHold, error)
	// RetrieveJobsHeld counts the retrieve jobs still queued, none of their
	// studies begun yet, that their nodes hold at now.
	RetrieveJobsHeld(ctx context.Context, now time.Time) (int64, error)
	// DeferRetrieveStudy queues again a study queued or retrieving whose
	// node could not be reached in a pass, one more attempt counted and
	// asked no earlier than retryAfter, so a node down for longer than one
	// pass's retries is asked again at a later pass rather than failing the
	// study. A study in another state, and a job ended, refuse it
	// (ErrRetrieveEnded for the second).
	DeferRetrieveStudy(ctx context.Context, id string, unit int, retryAfter, now time.Time) error
	// RecordRetrieveAnswer records the node's answer to a study retrieving:
	// it moves to arriving with Answered now, or, with a.Failed, to failed,
	// its unit ended; a queued study may fail too, when the job could not
	// ask for it at all. A study in another state is answered as it is when
	// the answer is the one it records, and refused otherwise.
	RecordRetrieveAnswer(ctx context.Context, a RetrieveAnswer) error
	// FinishRetrieveStudy records what arrived of a study arriving and
	// ends it done, adding to the job's counts: sent its archived and
	// duplicate files, refused its quarantined ones, one more study ended.
	// A study done already is answered as it is.
	FinishRetrieveStudy(ctx context.Context, a RetrieveArrival) error
	// EndRetrieve ends the job as done, partial or failed, with a reason of
	// 0 to MaxFailureLength bytes, with its event, and deletes its sealed
	// selection in the same transaction; one ended already is answered as
	// it is.
	EndRetrieve(ctx context.Context, id string, state JobState, reason string, now time.Time) (Job, error)
}

// The phrases a retrieve's study records as its detail, fixed words that
// name a fact of the node or the receiver, never a value of a file.
const (
	RetrieveDetailUnreachable   = "the node could not be reached"
	RetrieveDetailRefused       = "the node refused the retrieve"
	RetrieveDetailNoReceiver    = "the node's receiver is gone, disabled or of another type"
	RetrieveDetailNothing       = "nothing arrived for the study"
	RetrieveDetailFewer         = "fewer instances arrived than the node said the study holds"
	RetrieveDetailNodeFailed    = "the node reported sub-operations that failed"
	RetrieveDetailQuarantined   = "files of the study were held in quarantine"
	RetrieveDetailMissing       = "instances the node holds are not in the catalog"
	RetrieveDetailVerifyFailed  = "the node could not be asked for the study's instances"
	RetrieveDetailNoSelection   = "the job's selection could not be opened"
	RetrieveDetailWaitedTooLong = "the receptions of the study did not end in time"
	RetrieveDetailForeign       = "the node sent files of another study, which were refused"
	RetrieveDetailTooLarge      = "the study is larger than retrieve.max-study-bytes"
)
