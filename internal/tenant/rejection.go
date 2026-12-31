// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
)

// JobRejection is the kind of a job that applies one rejection note: its
// targets made into ordinary delete corrections (Rejections).
const JobRejection JobKind = "rejection"

// RejectionTitle is a rejection title of PS3.16 CID 7010, by its code value
// in scheme DCM.
type RejectionTitle string

// The rejection titles (PS3.16 CID 7010; 131360 added by CP-2507).
const (
	// TitleQuality is 113001, Rejected for Quality Reasons.
	TitleQuality RejectionTitle = "113001"
	// TitlePatientSafety is 113037, Rejected for Patient Safety Reasons.
	TitlePatientSafety RejectionTitle = "113037"
	// TitleWorklist is 113038, Incorrect Modality Worklist Entry.
	TitleWorklist RejectionTitle = "113038"
	// TitleRetention is 113039, Data Retention Policy Expired.
	TitleRetention RejectionTitle = "113039"
	// TitleWithdrawn is 131360, Rejection Withdrawn: it undoes the
	// rejections whose instances it names.
	TitleWithdrawn RejectionTitle = "131360"
)

// RejectionTitles returns every title, in the contract's order.
func RejectionTitles() []RejectionTitle {
	return []RejectionTitle{TitleQuality, TitlePatientSafety, TitleWorklist, TitleRetention, TitleWithdrawn}
}

// Valid reports whether t is one of RejectionTitles.
func (t RejectionTitle) Valid() bool { return slices.Contains(RejectionTitles(), t) }

// Meaning returns the title's code meaning as CID 7010 gives it.
func (t RejectionTitle) Meaning() string {
	switch t {
	case TitleQuality:
		return "Rejected for Quality Reasons"
	case TitlePatientSafety:
		return "Rejected for Patient Safety Reasons"
	case TitleWorklist:
		return "Incorrect Modality Worklist Entry"
	case TitleRetention:
		return "Data Retention Policy Expired"
	case TitleWithdrawn:
		return "Rejection Withdrawn"
	}
	return ""
}

// ManualPurge reports whether the deletes a note of this title makes wait
// for a person's purge (their PurgeAfter left empty): quality, patient
// safety and worklist rejections hide (IHE RAD TF-2 4.66.4.1.3 to
// 4.66.4.3.3), and a purge cannot be undone, so only a person ends them. A
// retention-expired rejection deletes after the tenant's delete grace.
func (t RejectionTitle) ManualPurge() bool {
	return t == TitleQuality || t == TitlePatientSafety || t == TitleWorklist
}

// DeleteReason is the reason the deletes a rejection of title t makes carry:
// the title's code and meaning (PS3.16 CID 7010). It is fixed, so a
// correction record, which keeps only its reason's digest, says which title
// made it even when it was written before the record named its rejection.
func (t RejectionTitle) DeleteReason() string {
	return RejectionReasonPrefix + string(t) + " " + t.Meaning()
}

// ManualPurgeAfter is the PurgeAfter a delete with ManualPurge is published
// with: a time no clock reaches, so no automatic purge selects it, while the
// rows and the correction's records keep a published correction's shape (a
// commit time and a purge time after it).
var ManualPurgeAfter = time.Date(9999, time.January, 1, 0, 0, 0, 0, time.UTC)

// RejectionScope is which archived instances a note may reach.
type RejectionScope string

// The scopes.
const (
	// ScopeReceiver reaches only instances that arrived through the
	// receiver the note arrived through.
	ScopeReceiver RejectionScope = "receiver"
	// ScopeTenant reaches any instance of the tenant in the note's study.
	ScopeTenant RejectionScope = "tenant"
)

// RejectionState is where a rejection stands.
type RejectionState string

// The states of a rejection.
const (
	// RejectionApplying is a rejection whose targets are being matched and
	// their corrections made.
	RejectionApplying RejectionState = "applying"
	// RejectionApplied is one whose every target is decided, but those
	// still pending.
	RejectionApplied RejectionState = "applied"
	// RejectionUndone is one undone by a person or a withdrawn note.
	RejectionUndone RejectionState = "undone"
	// RejectionIgnored is a note archived as a document, not applied.
	RejectionIgnored RejectionState = "ignored"
)

// RejectionOutcome is what became of one target of a rejection.
type RejectionOutcome string

// The outcomes of a target. RejectionUndecided is a target not yet matched.
const (
	RejectionUndecided RejectionOutcome = ""
	// RejectionPending is a target not archived yet, waiting until the
	// rejection's PendingUntil.
	RejectionPending RejectionOutcome = "pending"
	// RejectionTargetApplied is a target its correction hid.
	RejectionTargetApplied RejectionOutcome = "applied"
	// RejectionNotFound is a target not archived when the wait ended.
	RejectionNotFound RejectionOutcome = "not_found"
	// RejectionOtherStudy is a target in another study than the note's.
	RejectionOtherStudy RejectionOutcome = "other_study"
	// RejectionOtherReceiver is a target archived through another receiver
	// under ScopeReceiver.
	RejectionOtherReceiver RejectionOutcome = "other_receiver"
	// RejectionHeld is a target a hold covers.
	RejectionHeld RejectionOutcome = "held"
	// RejectionRetentionMinimum is a target a retention rule keeps.
	RejectionRetentionMinimum RejectionOutcome = "retention_minimum"
	// RejectionTargetUndone is a target whose correction was undone.
	RejectionTargetUndone RejectionOutcome = "undone"
	// RejectionBlocked is a target another correction still covered when
	// the rejection's PendingUntil came: nothing hidden, the blocking
	// correction kept as the target's Correction.
	RejectionBlocked RejectionOutcome = "blocked"
)

// RejectionOutcomes returns every decided outcome, in the contract's order.
func RejectionOutcomes() []RejectionOutcome {
	return []RejectionOutcome{RejectionPending, RejectionTargetApplied, RejectionNotFound, RejectionOtherStudy, RejectionOtherReceiver,
		RejectionHeld, RejectionRetentionMinimum, RejectionTargetUndone, RejectionBlocked}
}

// Refused reports whether o is a refusal of its target.
func (o RejectionOutcome) Refused() bool {
	return o == RejectionOtherStudy || o == RejectionOtherReceiver || o == RejectionHeld || o == RejectionRetentionMinimum ||
		o == RejectionBlocked
}

// The reasons a note is ignored, fixed phrases (Rejection.IgnoredReason).
const (
	// IgnoredNoPolicy is a note at a receiver with no rejection policy.
	IgnoredNoPolicy = "the receiver applies no rejection notes"
	// IgnoredCaller is a note from a caller the policy does not list.
	IgnoredCaller = "the caller is not listed by the receiver's rejection policy"
	// IgnoredTitle is a note whose title the policy does not enable.
	IgnoredTitle = "the receiver's rejection policy does not enable this title"
	// IgnoredTooMany is a note naming more instances than
	// rejection.max-targets.
	IgnoredTooMany = "the note names more instances than rejection.max-targets"
	// IgnoredRevoked is a rejection whose policy stopped allowing it
	// before it was applied: the receiver gone, the policy off, the caller
	// removed or the title disabled.
	IgnoredRevoked = "the receiver's rejection policy no longer allows it"
	// IgnoredNoReferences is a note that names no instance.
	IgnoredNoReferences = "the note names no instance"
	// IgnoredUnreadable is a note whose title is a rejection's or a
	// withdrawal's and whose content cannot be read as a Key Object
	// Selection (PS3.3 A.35.4), so what it names is not known.
	IgnoredUnreadable = "the note's content cannot be read"
	// IgnoredUntitled is a Key Object Selection whose title cannot be read:
	// it may be a rejection note. It has no Rejection, which names a title,
	// only its audit entry (RejectionNote).
	IgnoredUntitled = "the document's title cannot be read, so it may be a rejection note"
)

// The bounds of rejections.
const (
	// MaxRejectionTargets is the most instances a note may name, the
	// highest rejection.max-targets.
	MaxRejectionTargets = 100000
	// DefaultRejectionTargets is rejection.max-targets when the tenant
	// sets none.
	DefaultRejectionTargets = 10000
	// MaxRejectionCallers is the most callers a policy lists.
	MaxRejectionCallers = 64
	// MaxBeforeStorage is the longest a policy waits for an instance not
	// archived yet.
	MaxBeforeStorage = 24 * time.Hour
	// DefaultBeforeStorage is before_storage when a policy names none.
	DefaultBeforeStorage = time.Hour
	// MaxRejectionTargetPage is the most targets one RejectionTargets call
	// answers.
	MaxRejectionTargetPage = 1000
	// MaxRejectionModifiers is the most title modifiers a rejection keeps.
	MaxRejectionModifiers = 16
)

// RejectionRef is one instance a note names, by the archive's UIDs: mapped
// as the receiver's profile maps UIDs at a receiver that de-identifies.
type RejectionRef struct {
	StudyUID, SeriesUID, InstanceUID string
}

// RejectionNote is a rejection note the archive step found in a file it
// archives, committed with the file (SeriesCommit.Notes): only the archive's
// UIDs, never a value of the note's original references.
type RejectionNote struct {
	// ID is the rejection's id (NewCorrectionID's form).
	ID string
	// SOPInstanceUID is the note's archived SOP Instance UID; the commit
	// records the note only when it confirms that instance.
	SOPInstanceUID string
	// Title is its title, empty only for a document IgnoredUntitled, of
	// which the commit writes the audit entry and nothing else; Modifiers
	// its title modifiers, each "scheme:value".
	Title     RejectionTitle
	Modifiers []string
	// Caller is who sent it.
	Caller Caller
	// Scope and BeforeStorage are its receiver's policy's when it came.
	Scope         RejectionScope
	BeforeStorage time.Duration
	// Ignored is why it is not applied, one of the Ignored phrases; empty
	// for a note applied.
	Ignored string
	// Audit is the refused entry of an ignored note, written in the
	// transaction that records the note, so a note refused is never without
	// it; nil for a note applied, whose entry comes with its end
	// (FinishRejection).
	Audit *master.AuditEntry
	// Targets are the instances it names, each once, in its order.
	Targets []RejectionRef
}

// Validate returns an Invalid error unless n can be recorded.
func (n RejectionNote) Validate() error {
	if err := ValidateCorrectionID(n.ID); err != nil {
		return invalid("a rejection's id is a ULID in lowercase")
	}
	if err := validateUID("the note's SOP Instance UID", n.SOPInstanceUID); err != nil {
		return err
	}
	if !n.Title.Valid() && (n.Title != "" || n.Ignored != IgnoredUntitled) {
		return invalid("a rejection's title is one of CID 7010's rejection titles")
	}
	if len(n.Modifiers) > MaxRejectionModifiers {
		return invalid("a rejection keeps at most " + strconv.Itoa(MaxRejectionModifiers) + " title modifiers")
	}
	if err := n.Caller.Validate(); err != nil {
		return err
	}
	if n.Scope != ScopeReceiver && n.Scope != ScopeTenant {
		return invalid("a rejection's scope is receiver or tenant")
	}
	if n.BeforeStorage < 0 || n.BeforeStorage > MaxBeforeStorage {
		return invalid("a rejection waits 0 to 24 hours for an instance not archived yet")
	}
	if (n.Ignored != "") != (n.Audit != nil) {
		return invalid("a rejection note has an audit entry when it is ignored, and only then")
	}
	if n.Audit != nil {
		if err := n.Audit.Validate(); err != nil {
			return err
		}
	}
	if len(n.Targets) > MaxRejectionTargets {
		return invalid("a rejection names at most " + strconv.Itoa(MaxRejectionTargets) + " instances")
	}
	seen := make(map[string]bool, len(n.Targets))
	for _, t := range n.Targets {
		for _, u := range []string{t.StudyUID, t.SeriesUID, t.InstanceUID} {
			if err := validateUID("a rejection target's UID", u); err != nil {
				return err
			}
		}
		if seen[t.InstanceUID] {
			return invalid("a rejection names each instance once")
		}
		seen[t.InstanceUID] = true
	}
	return nil
}

// Rejection is one rejection note a tenant received under a policy.
type Rejection struct {
	// ID is its id.
	ID string
	// Title is its title, Modifiers its title modifiers.
	Title     RejectionTitle
	Modifiers []string
	// NoteInstanceUID, NoteSeriesUID and NoteStudyUID are the note's archived
	// UIDs.
	NoteInstanceUID, NoteSeriesUID, NoteStudyUID string
	// Receiver and ReceptionID are where it arrived.
	Receiver, ReceptionID string
	// Caller is who sent it.
	Caller Caller
	// Scope is the scope it was received under.
	Scope RejectionScope
	// PendingUntil is when its pending targets stop waiting.
	PendingUntil time.Time
	// State is where it stands; IgnoredReason why it was ignored.
	State         RejectionState
	IgnoredReason string
	// JobID is the job that applies it, empty before it starts.
	JobID string
	// NoteCorrection is, for a retention-expired rejection, the delete of
	// the note itself, made with its targets'.
	NoteCorrection string
	// Received and Changed are its times.
	Received, Changed time.Time
	// Counts are its targets by outcome (undecided ones under "").
	Counts map[RejectionOutcome]int64
	// Corrections are the ids of the corrections it made, in order.
	Corrections []string
	// StudyLabel is the label of the note's study, when the catalog holds it.
	StudyLabel string
	// NotePath is the labels of the note's series while the catalog shows
	// the note; empty once it is hidden or gone.
	NotePath label.Path
}

// Total returns how many targets r names.
func (r Rejection) Total() int64 {
	var n int64
	for _, c := range r.Counts {
		n += c
	}
	return n
}

// RejectionTarget is one instance a rejection names.
type RejectionTarget struct {
	// Ord is its place in the note, from 1.
	Ord int
	// Ref is the instance, by the archive's UIDs.
	Ref RejectionRef
	// Path is the labels of the series it matched, when it did.
	Path label.Path
	// Outcome is what became of it; Correction the delete made for it.
	Outcome    RejectionOutcome
	Correction string
}

// RejectionMatch is what the catalog holds of one target not yet decided
// (Rejections.MatchRejectionTargets).
type RejectionMatch struct {
	// Target is the target.
	Target RejectionTarget
	// Found says the instance is in the catalog, visible; StudyUID and
	// SeriesUID are then its study and series as archived, Path their
	// labels, Receiver the receiver it arrived through, and SeriesInstances
	// how many instances its series holds.
	Found               bool
	StudyUID, SeriesUID string
	Path                label.Path
	Receiver            string
	SeriesInstances     int64
}

// RejectionDecision is one target's outcome to record.
type RejectionDecision struct {
	// Ord names the target; Outcome is what became of it.
	Ord     int
	Outcome RejectionOutcome
	// Path is the labels of the series it matched, when it did.
	Path label.Path
	// Blocker is, for RejectionBlocked, the correction that blocked it.
	Blocker string
}

// RejectionDelete is the delete one target of a rejection was hidden by, as
// a withdrawal note looks it up (Rejections.RejectionDeletesOf).
type RejectionDelete struct {
	// Rejection is the rejection's id; Receiver the receiver its note
	// arrived through; StudyUID its note's study, as archived.
	Rejection, Receiver, StudyUID string
	// InstanceUID is the target's instance, by the archive's UID.
	InstanceUID string
	// Correction is the delete; Covers how many targets of rejections it
	// hid, this one among them.
	Correction string
	Covers     int64
}

// RejectionOrigin is what a delete a rejection makes carries
// (CorrectionPrepare.Rejection): the rejection and the places of the
// targets it covers. The prepare records the delete on those targets in its
// own transaction, so a restart finds the delete a target was given.
type RejectionOrigin struct {
	// ID is the rejection's id; Ords the targets its delete covers (none for
	// the note's own delete).
	ID   string
	Ords []int
	// ManualPurge publishes the delete with ManualPurgeAfter: only a
	// person's purge ends it.
	ManualPurge bool
	// Note says the delete is of the note itself (a retention-expired
	// rejection's).
	Note bool
}

// Rejections is what the tenant's database keeps of rejection notes: each
// note received under a receiver's policy (recorded with the note's commit,
// SeriesCommit.Notes), its targets by the archive's UIDs, and what became of
// each. A target is hidden through the ordinary delete (Corrections), never
// a second path: the runner prepares a delete with CorrectionPrepare.Rejection
// set, which records the delete on its targets in its own transaction.
// Holds, retention, undo and purge then hold as for any delete.
type Rejections interface {
	// ListRejections returns a page of the tenant's rejections, newest
	// first, with their counts and corrections.
	ListRejections(ctx context.Context, page master.Page) ([]Rejection, string, error)
	// Rejection returns the rejection of that id, or NotFound.
	Rejection(ctx context.Context, id string) (Rejection, error)
	// RejectionTargets returns, in order, at most limit (1 to
	// MaxRejectionTargetPage) targets of the rejection after the place given
	// (0 for the first).
	RejectionTargets(ctx context.Context, id string, after, limit int) ([]RejectionTarget, error)
	// RejectionsToApply returns, oldest first, at most limit rejections
	// applying. Those applied whose targets still wait are not among them
	// (RejectionsWaiting), so however many wait, none of them takes the
	// place of a note not yet applied.
	RejectionsToApply(ctx context.Context, limit int) ([]Rejection, error)
	// RejectionsWaiting returns, oldest first, at most limit rejections
	// applied with a target pending or undecided, of an id after the one
	// given ("" for the first): a caller goes on from the last id it was
	// given, so each is reached in its turn.
	RejectionsWaiting(ctx context.Context, after string, limit int) ([]Rejection, error)
	// PendingRejectionTargets counts the targets of every rejection that
	// wait for their instance.
	PendingRejectionTargets(ctx context.Context) (int64, error)
	// StartRejection makes the job of an applying rejection (kind
	// JobRejection, running, its counts the rejection's targets) when it
	// has none, with its event, and answers the rejection. One that is not
	// applying is answered as it is. It is a precondition failure while
	// another rejection's job of the tenant has not ended: one at a time.
	StartRejection(ctx context.Context, id string, now time.Time) (Rejection, error)
	// MatchRejectionTargets answers, in order, the targets of the rejection
	// whose outcome is undecided or pending and that no delete covers yet,
	// each with what the catalog holds of its instance now.
	MatchRejectionTargets(ctx context.Context, id string) ([]RejectionMatch, error)
	// DecideRejectionTargets records the outcome of each target given (a
	// target decided already but pending keeps its first outcome), and
	// moves the job's counts with them. A target decided RejectionBlocked
	// keeps its Blocker as its Correction.
	DecideRejectionTargets(ctx context.Context, id string, decisions []RejectionDecision, now time.Time) error
	// SettleRejectionTargets records, for each target a delete covers whose
	// outcome is not decided, the outcome its delete's state gives: applied
	// for one published, the target left for the next match for one
	// abandoned (its delete cleared). It answers how many it settled.
	SettleRejectionTargets(ctx context.Context, id string, now time.Time) (int, error)
	// ExpireRejectionTargets records not_found for each pending target of a
	// rejection whose PendingUntil is not after now, and answers each
	// rejection whose targets it expired, with its event.
	ExpireRejectionTargets(ctx context.Context, now time.Time) ([]Rejection, error)
	// FinishRejection ends an applying rejection as applied, or as ignored
	// with reason, ending its job, with its event and audit entry (nil for
	// none), and answers it; one not applying is answered as it is.
	FinishRejection(ctx context.Context, id string, ignored string, now time.Time, audit *master.AuditEntry) (Rejection, error)
	// UndoneRejection records a rejection undone, each target whose delete
	// was undone undone, with its event, and answers it. Each of its
	// deletes is undone first, by the corrections' own undo; a rejection
	// with a delete not undone and not purged is a precondition failure.
	// audit is the entry of an undo no delete's undo carried one for (nil
	// when one did): it is written, and guard run, in the same transaction,
	// also for a rejection found undone already.
	UndoneRejection(ctx context.Context, id string, now time.Time, audit *master.AuditEntry, guard Guard) (Rejection, error)
	// UndoneRejectionTargets records undone each applied target of the
	// rejection whose delete was undone, and answers the rejection. When no
	// delete of it stands any more (each undone or abandoned) it is then
	// recorded undone as UndoneRejection records it; otherwise it stays as
	// it is, its other targets hidden.
	UndoneRejectionTargets(ctx context.Context, id string, now time.Time) (Rejection, error)
	// RejectionDeletesOf answers the deletes that hid the applied targets,
	// naming one of the instances given (at most MaxDeletedProbe) by the
	// archive's UID, of the rejections not undone and not ignored of a title
	// other than TitleWithdrawn: newest delete first, then by instance.
	RejectionDeletesOf(ctx context.Context, instances []string) ([]RejectionDelete, error)
	// NarrowSeriesDelete takes w in one transaction: the series' delete
	// w.Series is made a delete of its own instance alone (the series and
	// the rows above it shown again, its instance still hidden, the
	// catalog's counts made again), then each delete of w.Undo is undone as
	// UndoDelete undoes it, with its audit entry and guard. It is a
	// precondition failure, nothing changed, unless w.Series is a
	// rejection's committed delete of the last instance its series showed
	// and hides that instance alone (or was narrowed already), and each of
	// w.Undo is a rejection's delete of one instance that w.Series hides
	// the series of (or is undone already); or when the catalog has taken a
	// row's id, label or UID since. A step taken again answers what it left.
	NarrowSeriesDelete(ctx context.Context, w SeriesWithdrawal) (SeriesWithdrawn, error)
}

// RejectionChanged is an event of a rejection, the contract's message of
// that name: its id, title, receiver, study label, state, ignored reason and
// counts. Never a UID.
type RejectionChanged struct {
	// Rejection is its id.
	Rejection string `json:"rejection"`
	// Title is its title's code.
	Title RejectionTitle `json:"title"`
	// Receiver is the receiver it arrived through.
	Receiver string `json:"receiver"`
	// StudyLabel is its study's label, when known.
	StudyLabel string `json:"study_label"`
	// State is where it stands.
	State RejectionState `json:"state"`
	// Ignored is why it was ignored.
	Ignored string `json:"ignored"`
	// Counts are its targets by outcome.
	Counts map[RejectionOutcome]int64 `json:"counts"`
	// typ is the event type it is written as.
	typ EventType
}

// The events of rejections (RejectionChanged).
const (
	// EventRejectionReceived is a note from a listed caller archived.
	EventRejectionReceived EventType = "rejection_received"
	// EventRejectionApplied is a rejection's targets decided.
	EventRejectionApplied EventType = "rejection_applied"
	// EventRejectionIgnored is a note archived as a document.
	EventRejectionIgnored EventType = "rejection_ignored"
	// EventRejectionWithdrawn is a rejection undone.
	EventRejectionWithdrawn EventType = "rejection_withdrawn"
	// EventRejectionExpired is a rejection's pending targets not found.
	EventRejectionExpired EventType = "rejection_expired"
)

// RejectionEventTypes returns the event types of rejections.
func RejectionEventTypes() []EventType {
	return []EventType{EventRejectionReceived, EventRejectionApplied, EventRejectionIgnored, EventRejectionWithdrawn, EventRejectionExpired}
}

// NewRejectionEvent returns the event of type t of r at now.
func NewRejectionEvent(t EventType, r Rejection, now time.Time) (EventRecord, error) {
	counts := map[RejectionOutcome]int64{}
	for o, n := range r.Counts {
		if o != RejectionUndecided && n > 0 {
			counts[o] = n
		}
	}
	return NewEvent(&RejectionChanged{Rejection: r.ID, Title: r.Title, Receiver: r.Receiver, StudyLabel: r.StudyLabel, State: r.State,
		Ignored: r.IgnoredReason, Counts: counts, typ: t}, now)
}

// EventType implements EventPayload.
func (p *RejectionChanged) EventType() EventType {
	if p.typ == "" {
		return EventRejectionApplied
	}
	return p.typ
}

// validate implements EventPayload.
func (p *RejectionChanged) validate() error {
	if err := ValidateCorrectionID(p.Rejection); err != nil {
		return invalid("a rejection's event names its id")
	}
	if !p.Title.Valid() {
		return invalid("a rejection's event names its title")
	}
	if p.Receiver != "" {
		if err := ValidateName("receiver", p.Receiver); err != nil {
			return err
		}
	}
	switch p.State {
	case RejectionApplying, RejectionApplied, RejectionUndone, RejectionIgnored:
	default:
		return invalid("a rejection's event names its state")
	}
	for o, n := range p.Counts {
		if !slices.Contains(RejectionOutcomes(), o) || n < 0 || n > MaxRejectionTargets {
			return invalid("a rejection's event counts its targets by outcome")
		}
	}
	return nil
}

// RejectionAuditMethod returns the method of the durable audit entry of a
// rejection received through a receiver of type t: dimse.Rejection or
// stow.Rejection.
func RejectionAuditMethod(t ReceiverType) string {
	if t == ReceiverSTOW {
		return "stow.Rejection"
	}
	return "dimse.Rejection"
}
