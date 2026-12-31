// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"encoding/json"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// EventType is the kind of an event, the API contract's EventType in
// lowercase without its prefix. Its text is what a store keeps.
type EventType string

// The event types.
const (
	// EventAssociationFailed is a receiver turning callers away.
	EventAssociationFailed EventType = "association_failed"
	// EventReceptionStep is a reception reaching a step.
	EventReceptionStep EventType = "reception_step"
	// EventReceptionProgress is a reception's counts while it receives or
	// archives, at most once every ReceptionProgressInterval
	// (ReceptionProgressDue).
	EventReceptionProgress EventType = "reception_progress"
	// EventFileQuarantined is a file quarantined.
	EventFileQuarantined EventType = "file_quarantined"
	// EventQuarantineDecided is a quarantined file released or rejected.
	EventQuarantineDecided EventType = "quarantine_decided"
	// EventReceiverHealth is a receiver's state changing.
	EventReceiverHealth EventType = "receiver_health"
	// EventStorageSpace is a storage becoming nearly full or recovering.
	EventStorageSpace EventType = "storage_space"
	// EventFramesAdded is the pass that gives frame tables to series
	// archived before them rewriting a series' metadata, or ending.
	EventFramesAdded EventType = "frames_added"
	// EventJobStep is a job made or reaching a state.
	EventJobStep EventType = "job_step"
	// EventJobProgress is a running job's counts.
	EventJobProgress EventType = "job_progress"
	// EventSenderHealth is a sender's state changing.
	EventSenderHealth EventType = "sender_health"
	// EventScrubFinding is a scrub finding recorded or cleared (scrub.go).
	EventScrubFinding EventType = "scrub_finding"
	// EventCatalogChanged is a correction changing what the catalog shows
	// (correction.go).
	EventCatalogChanged EventType = "catalog_changed"
	// EventCatalogRebuilt is a catalog made again from the storages and put
	// in use (rebuild.go).
	EventCatalogRebuilt EventType = "catalog_rebuilt"
	// EventStorageSwitched is a switch making a replica the primary, or
	// refused (switch.go).
	EventStorageSwitched EventType = "storage_switched"
	// EventReplicaBehind is a replica's lag passing the tenant's
	// replica.lag-alert, or falling back under it (replica_behind.go).
	EventReplicaBehind EventType = "replica_behind"
	// EventQuarantineAging is what a tenant holds in quarantine passing
	// quarantine.warn-age or quarantine.warn-bytes, or recovering
	// (quarantine_aging.go).
	EventQuarantineAging EventType = "quarantine_aging"
	// EventHoldChanged is a hold placed, released, or found on a storage and
	// made active (event_retention.go).
	EventHoldChanged EventType = "hold_changed"
	// EventRetentionClock is retention paused for its clock, or resumed
	// (event_retention.go).
	EventRetentionClock EventType = "retention_clock"
)

// EventTypes returns every event type, in the contract's order.
func EventTypes() []EventType {
	return []EventType{EventAssociationFailed, EventReceptionStep, EventFileQuarantined, EventQuarantineDecided,
		EventReceiverHealth, EventStorageSpace, EventFramesAdded, EventJobStep, EventJobProgress, EventSenderHealth,
		EventScrubFinding, EventCatalogChanged, EventCatalogRebuilt, EventReplicaBehind, EventStorageSwitched,
		EventHoldChanged, EventRetentionClock, EventQuarantineAging, EventSenderAllowIdentified, EventQuota, EventStudyMoved, EventPatientMerged, EventStudySettled,
		EventWebhookHealth, EventQRRefused, EventCommitmentRequested, EventCommitmentAnswered, EventCommitmentRefused,
		EventWorklistStepCreated, EventWorklistStepUpdated, EventWorklistStepCanceled, EventWorklistStepRemoved, EventWorklistRefused,
		EventMPPSInProgress, EventMPPSCompleted, EventMPPSDiscontinued, EventStudyCompleted, EventRetentionDue,
		EventKeyChanged, EventGrantChanged, EventTenantChanged, EventConfigChanged, EventMPPSExpired, EventReceptionProgress, EventTopicsChanged,
		EventRejectionReceived, EventRejectionApplied, EventRejectionIgnored, EventRejectionWithdrawn, EventRejectionExpired,
		EventDownloadReady, EventDownloadExpired, EventDownloadRevoked, EventDownloadGone,
		EventStudyLinkMade, EventStudyLinkRevoked, EventStudyLinkExpired, EventBackupEnded,
		EventStudyPrepared, EventPreparedChanged, EventStudyFilled, EventPreparedExpired, EventPreparedRemoved,
		EventFilesDropped}
}

// Valid reports whether t is one of EventTypes.
func (t EventType) Valid() bool { return slices.Contains(EventTypes(), t) }

// ServerEventType reports whether events of type t are the server's to
// report through AppendEvents: what is not a row of the pipeline. The
// others are written by the store with the change they report.
func ServerEventType(t EventType) bool {
	return t == EventAssociationFailed || t == EventReceiverHealth || t == EventStorageSpace || t == EventFramesAdded ||
		t == EventSenderHealth || t == EventReplicaBehind || t == EventQuarantineAging || t == EventQuota || t == EventQRRefused ||
		t == EventCommitmentRefused || t == EventWorklistRefused
}

// ValidateEventTypes returns an Invalid error unless types is a filter a
// read accepts: at most MaxEventTypes, each one EventTypes lists.
func ValidateEventTypes(types []EventType) error {
	if len(types) > MaxEventTypes {
		return invalid("a filter names at most " + strconv.Itoa(MaxEventTypes) + " event types")
	}
	for _, t := range types {
		if !t.Valid() {
			names := make([]string, len(EventTypes()))
			for i, known := range EventTypes() {
				names[i] = string(known)
			}
			return invalid("an event type is one of " + strings.Join(names, ", "))
		}
	}
	return nil
}

// EventPayload is what an event says happened: one of the payload types of
// this file, each holding exactly what the API contract's message of its
// type holds. A payload carries the archive's labels, ids, names, counts and
// words from closed lists; never a UID, an attribute's value or anything else
// read from a file.
type EventPayload interface {
	// EventType is the type of the events that carry it.
	EventType() EventType
	// validate returns an Invalid error unless every field has its form.
	validate() error
}

// EventRecord is an event as a store writes it: its type, its time, and its
// payload in the one form every driver stores (JSON, with the fields in the
// order of their struct). Only NewEvent and the functions that call it make
// one, so a store writes nothing that was not validated, and every driver
// writes the same bytes for the same event.
type EventRecord struct {
	typ     EventType
	at      time.Time
	payload string
}

// Type returns the event's type.
func (r EventRecord) Type() EventType { return r.typ }

// Time returns the time of the change it reports.
func (r EventRecord) Time() time.Time { return r.at }

// Payload returns its payload as stored.
func (r EventRecord) Payload() string { return r.payload }

// Validate returns an Invalid error unless r was made by NewEvent.
func (r EventRecord) Validate() error {
	if !r.typ.Valid() || r.payload == "" {
		return invalid("an event is made by the tenant package's event functions")
	}
	return master.ValidateTime("event time", r.at)
}

// NewEvent validates p and returns the event that carries it, at the time
// given.
func NewEvent(p EventPayload, at time.Time) (EventRecord, error) {
	if p == nil {
		return EventRecord{}, invalid("an event has a payload")
	}
	if err := master.ValidateTime("event time", at); err != nil {
		return EventRecord{}, err
	}
	// A time is written as JSON in its location and to the nanosecond;
	// held to UTC and microseconds, as every time a store keeps, the same
	// health makes the same bytes whatever clock made it.
	switch h := p.(type) {
	case *ReceiverHealthChanged:
		c := *h
		c.Since = storedTime(c.Since)
		p = &c
	case *SenderHealthChanged:
		c := *h
		c.Since, c.NextTry, c.LastSuccess = storedTime(c.Since), storedTime(c.NextTry), storedTime(c.LastSuccess)
		p = &c
	}
	if err := p.validate(); err != nil {
		return EventRecord{}, err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return EventRecord{}, fault.Wrap(fault.Internal, err, "an event's payload cannot be written")
	}
	return EventRecord{typ: p.EventType(), at: at, payload: string(b)}, nil
}

// DecodeEvent reads a payload a store kept for an event of type t, ignoring
// fields this version does not know, so a later version may add fields to a
// type. It never fails: a type this version does not know answers nil and
// true, and a payload of a known type that cannot be read back as valid (not
// JSON, a value outside this version's lists, a field the type requires
// missing) answers nil and false, which a store counts on the page
// (EventPage.Unreadable). A reader skips both and takes their cursor, so one
// row never stops a feed.
func DecodeEvent(t EventType, payload string) (EventPayload, bool) {
	p := NewEventPayload(t)
	if p == nil {
		return nil, true
	}
	if err := json.Unmarshal([]byte(payload), p); err != nil || p.validate() != nil {
		return nil, false
	}
	return p, true
}

// NewEventPayload returns an empty payload of the type the events of type t
// carry, or nil for a type this version does not know: the one list of which
// payload belongs to which type.
func NewEventPayload(t EventType) EventPayload {
	switch t {
	case EventAssociationFailed:
		return &AssociationFailed{}
	case EventReceptionStep:
		return &ReceptionStepReached{}
	case EventReceptionProgress:
		return &ReceptionProgressed{}
	case EventFileQuarantined:
		return &FileQuarantined{}
	case EventQuarantineDecided:
		return &QuarantineDecided{}
	case EventReceiverHealth:
		return &ReceiverHealthChanged{}
	case EventStorageSpace:
		return &StorageSpaceChanged{}
	case EventFramesAdded:
		return &FramesAdded{}
	case EventJobStep:
		return &JobStepReached{}
	case EventJobProgress:
		return &JobProgressed{}
	case EventSenderHealth:
		return &SenderHealthChanged{}
	case EventScrubFinding:
		return &ScrubFindingChanged{}
	case EventCatalogChanged:
		return &CatalogChanged{}
	case EventCatalogRebuilt:
		return &CatalogRebuilt{}
	case EventStorageSwitched:
		return &StorageSwitched{}
	case EventReplicaBehind:
		return &ReplicaBehind{}
	case EventQuarantineAging:
		return &QuarantineAgingChanged{}
	case EventHoldChanged:
		return &HoldChanged{}
	case EventRetentionClock:
		return &RetentionClockChanged{}
	case EventSenderAllowIdentified:
		return &SenderAllowIdentifiedChanged{}
	case EventStudyMoved:
		return &StudyMoved{}
	case EventPatientMerged:
		return &PatientMerged{}
	case EventQuota:
		return &QuotaChanged{}
	case EventStudySettled:
		return &StudySettled{}
	case EventWebhookHealth:
		return &WebhookHealthChanged{}
	case EventQRRefused:
		return &QRRefused{}
	case EventCommitmentRequested:
		return &CommitmentRequested{}
	case EventCommitmentAnswered:
		return &CommitmentAnswered{}
	case EventCommitmentRefused:
		return &CommitmentRefused{}
	case EventWorklistStepCreated, EventWorklistStepUpdated, EventWorklistStepCanceled:
		return &WorklistStepChanged{typ: t}
	case EventWorklistStepRemoved:
		return &WorklistStepRemoved{}
	case EventWorklistRefused:
		return &WorklistRefused{}
	case EventMPPSInProgress:
		return &MPPSInProgressEvent{}
	case EventMPPSCompleted:
		return &MPPSCompletedEvent{}
	case EventMPPSDiscontinued:
		return &MPPSDiscontinuedEvent{}
	case EventMPPSExpired:
		return &MPPSExpiredEvent{}
	case EventStudyCompleted:
		return &StudyCompleted{}
	case EventRetentionDue:
		return &RetentionDue{}
	case EventKeyChanged:
		return &KeyChanged{}
	case EventGrantChanged:
		return &GrantChanged{}
	case EventTenantChanged:
		return &LifecycleChanged{}
	case EventConfigChanged:
		return &ConfigChanged{}
	case EventBackupEnded:
		return &BackupEnded{}
	case EventTopicsChanged:
		return &TopicsChanged{}
	case EventRejectionReceived, EventRejectionApplied, EventRejectionIgnored, EventRejectionWithdrawn, EventRejectionExpired:
		return &RejectionChanged{typ: t}
	case EventDownloadReady, EventDownloadExpired, EventDownloadRevoked, EventDownloadGone:
		return &DownloadChanged{typ: t}
	case EventStudyLinkMade, EventStudyLinkRevoked, EventStudyLinkExpired:
		return &StudyLinkChanged{typ: t}
	case EventFilesDropped:
		return &FilesDropped{}
	case EventStudyPrepared, EventPreparedChanged, EventStudyFilled, EventPreparedExpired, EventPreparedRemoved:
		return &PreparedRecordChanged{typ: t}
	}
	return nil
}

// AssociationFailure is why a receiver turned a caller away, the contract's
// AssociationFailure in lowercase without its prefix.
type AssociationFailure string

// The failures.
const (
	FailureCallerNotAllowed           AssociationFailure = "caller_not_allowed"
	FailureCalledAETitleNotRecognized AssociationFailure = "called_ae_title_not_recognized"
	FailureNoAcceptableContext        AssociationFailure = "no_acceptable_context"
	FailureNearlyFull                 AssociationFailure = "nearly_full"
	FailureTenantNotReady             AssociationFailure = "tenant_not_ready"
	FailureTLSFailed                  AssociationFailure = "tls_failed"
	FailureProtocolError              AssociationFailure = "protocol_error"
	FailureIncomingLimit              AssociationFailure = "incoming_limit"
	// FailureStorageSwitching is a caller turned away because the storage
	// its files would be archived to is being switched to its replica:
	// every write to it waits until the switch ends, so the caller is told
	// to send again rather than held.
	FailureStorageSwitching AssociationFailure = "storage_switching"
	// FailureReceiverUnavailable is a caller of a receiver that shares its
	// port and does not listen on it now, though it is enabled: it starts
	// again, or cannot start, and the caller is told to try again.
	FailureReceiverUnavailable AssociationFailure = "receiver_unavailable"
)

// associationFailures is the closed list of failures.
var associationFailures = []AssociationFailure{FailureCallerNotAllowed, FailureCalledAETitleNotRecognized,
	FailureNoAcceptableContext, FailureNearlyFull, FailureTenantNotReady, FailureTLSFailed, FailureProtocolError,
	FailureIncomingLimit, FailureStorageSwitching, FailureReceiverUnavailable}

// GroupCaller is who called, in an event that groups connections: the AE
// titles when they were read, and the host's address without its port.
type GroupCaller struct {
	// CallingAETitle is the caller's AE title, empty when not read.
	CallingAETitle string `json:"calling_ae_title"`
	// CalledAETitle is the AE title it called, empty when not read.
	CalledAETitle string `json:"called_ae_title"`
	// Address is the host's address alone, as "192.0.2.7" or
	// "2001:db8::7".
	Address string `json:"address"`
}

// AssociationFailed is a receiver turning callers away, grouped by
// receiver, failure and host as the contract's message of that name says;
// the grouping is the server's, which appends the events.
type AssociationFailed struct {
	// Receiver names the receiver, empty when Port is set.
	Receiver string `json:"receiver"`
	// Port is the port of a caller turned away at a port several receivers
	// share and at none of them (it called a title none has, or its TLS
	// handshake failed), 0 for one turned away at a receiver.
	Port int `json:"port,omitempty"`
	// Caller is who called; nil for the event that folds the failures of
	// many hosts together.
	Caller *GroupCaller `json:"caller,omitempty"`
	// Failure is why the caller was turned away.
	Failure AssociationFailure `json:"failure"`
	// Count is how many failures the event stands for, at least 1.
	Count int64 `json:"count"`
	// Hosts is how many distinct hosts it stands for: 1 with a caller.
	Hosts int64 `json:"hosts"`
	// SOPClasses are the SOP classes the caller proposed, with
	// no_acceptable_context and a caller: the first MaxProposedClasses of
	// them that are well-formed UIDs, as the first failure of the group
	// proposed them. Empty for every other failure, and in an event written
	// before they were kept.
	SOPClasses []string `json:"sop_classes,omitempty"`
}

// MaxProposedClasses is the most SOP classes an AssociationFailed names: a
// caller may propose 128 (PS3.8 9.3.2.2), and the first of them say what it
// is.
const MaxProposedClasses = 16

// EventType implements EventPayload.
func (*AssociationFailed) EventType() EventType { return EventAssociationFailed }

// validate implements EventPayload.
func (p *AssociationFailed) validate() error {
	if p.Port != 0 {
		if p.Receiver != "" || p.Port < 1 || p.Port > 65535 || len(p.SOPClasses) > 0 {
			return invalid("a caller turned away at a port, 1 to 65535, is of no receiver and proposed no SOP class")
		}
	} else if err := ValidateName("receiver", p.Receiver); err != nil {
		return err
	}
	if !slices.Contains(associationFailures, p.Failure) {
		return invalid("an association's failure is one of the contract's AssociationFailure values")
	}
	if p.Count < 1 || p.Hosts < 1 {
		return invalid("a failed association's count and hosts are at least 1")
	}
	if len(p.SOPClasses) > 0 && (p.Failure != FailureNoAcceptableContext || p.Caller == nil || len(p.SOPClasses) > MaxProposedClasses) {
		return invalid("the SOP classes proposed are of one caller with no acceptable context, at most 16")
	}
	for _, c := range p.SOPClasses {
		if !isUID(c) {
			return invalid("a SOP class proposed is a UID")
		}
	}
	if c := p.Caller; c != nil {
		if p.Hosts != 1 {
			return invalid("an event with a caller stands for one host")
		}
		for _, ae := range []string{c.CallingAETitle, c.CalledAETitle} {
			if ae != "" {
				if err := ValidateAETitle(ae); err != nil {
					return err
				}
			}
		}
		a, err := netip.ParseAddr(c.Address)
		if err != nil || a.Zone() != "" || a.String() != c.Address {
			return invalid("a grouped caller's address is an IP address without its port, written as Go writes it")
		}
	}
	return nil
}

// validate implements EventPayload.
func (p *ReceiverHealthChanged) validate() error {
	if err := ValidateName("receiver", p.Receiver); err != nil {
		return err
	}
	switch p.State {
	case ReceiverStarting, ReceiverUp:
		if p.DownReason != "" || p.Detail != "" {
			return invalid("a receiver that is not down has no down reason and no detail")
		}
	case ReceiverDown:
		phrases, ok := healthPhrases[p.DownReason]
		if !ok {
			return invalid("a down receiver's reason is one of the contract's")
		}
		if p.Detail != "" && !slices.Contains(phrases, p.Detail) {
			return invalid("a health's detail is one of the server's phrases for its reason")
		}
	default:
		return invalid("a receiver's state is starting, up or down")
	}
	return master.ValidateTime("health time", p.Since)
}

// StorageSpaceState is whether a storage has room, the contract's
// StorageSpaceState in lowercase without its prefix.
type StorageSpaceState string

// The space states.
const (
	StorageNearlyFull StorageSpaceState = "nearly_full"
	StorageRecovered  StorageSpaceState = "recovered"
)

// StorageSpaceChanged is a storage becoming nearly full or recovering, the
// contract's message of that name.
type StorageSpaceChanged struct {
	// Storage names the storage.
	Storage string `json:"storage"`
	// State is whether it is nearly full or recovered.
	State StorageSpaceState `json:"state"`
	// UsedBytes are its used bytes then.
	UsedBytes int64 `json:"used_bytes"`
	// FreeBytes are its free bytes then; nil when unknown.
	FreeBytes *int64 `json:"free_bytes,omitempty"`
	// CountsWithheld is set on the copy told to a key that may not read the
	// totals, whose UsedBytes and FreeBytes were cleared. It is never
	// stored: the event written holds the totals.
	CountsWithheld bool `json:"-"`
}

// EventType implements EventPayload.
func (*StorageSpaceChanged) EventType() EventType { return EventStorageSpace }

// validate implements EventPayload.
func (p *StorageSpaceChanged) validate() error {
	if err := ValidateName("storage", p.Storage); err != nil {
		return err
	}
	if p.State != StorageNearlyFull && p.State != StorageRecovered {
		return invalid("a storage's space is nearly_full or recovered")
	}
	if p.UsedBytes < 0 || (p.FreeBytes != nil && *p.FreeBytes < 0) {
		return invalid("a storage's bytes are not negative")
	}
	return nil
}

// FramesAdded is the progress of the pass that gives frame tables to the
// metadata of series archived before tables existed, the contract's message
// of that name: one series' metadata rewritten with its tables, or, with
// Finished, a pass that rewrote any having checked every series.
type FramesAdded struct {
	// PatientLabel, StudyLabel and SeriesLabel place the series rewritten;
	// empty when Finished.
	PatientLabel string `json:"patient_label"`
	// StudyLabel is the series' study's label.
	StudyLabel string `json:"study_label"`
	// SeriesLabel is the series' label.
	SeriesLabel string `json:"series_label"`
	// PatientID, StudyID and SeriesID are the ids of the rows the labels
	// name, empty when the catalog holds none when the event is written (the
	// store fills them, FillEventIDs).
	PatientID string `json:"patient_id,omitempty"`
	StudyID   string `json:"study_id,omitempty"`
	SeriesID  string `json:"series_id,omitempty"`
	// Instances is how many of the series' instances were given a table; 0
	// when Finished.
	Instances int64 `json:"instances"`
	// SeriesDone and InstancesDone are the pass's totals so far: series
	// rewritten and instances given a table.
	SeriesDone int64 `json:"series_done"`
	// InstancesDone is the pass's total of instances given a table.
	InstancesDone int64 `json:"instances_done"`
	// Finished says the pass ended, every series of the tenant checked.
	Finished bool `json:"finished"`
}

// EventType implements EventPayload.
func (*FramesAdded) EventType() EventType { return EventFramesAdded }

// validate implements EventPayload.
func (p *FramesAdded) validate() error {
	if err := validateEventIDs(p.PatientID, p.StudyID, p.SeriesID); err != nil {
		return err
	}
	if p.Instances < 0 || p.SeriesDone < 0 || p.InstancesDone < p.Instances {
		return invalid("a frames event's counts are not negative, and its totals hold its series'")
	}
	if p.Finished {
		if p.PatientLabel != "" || p.StudyLabel != "" || p.SeriesLabel != "" || p.Instances != 0 {
			return invalid("a finished frames event names no series")
		}
		return nil
	}
	if p.SeriesDone < 1 {
		return invalid("a frames event of a series counts that series in its totals")
	}
	for _, l := range []struct{ level, value string }{{"patient", p.PatientLabel}, {"study", p.StudyLabel}, {"series", p.SeriesLabel}} {
		if err := ValidateLabel(l.level, l.value); err != nil {
			return err
		}
	}
	return nil
}

// ValidateEventAppends returns an Invalid error unless the batch is within
// MaxEventBatch and each event is one the server reports, made by NewEvent,
// with a well formed key.
func ValidateEventAppends(events []EventAppend) error {
	if len(events) > MaxEventBatch {
		return invalid("at most " + strconv.Itoa(MaxEventBatch) + " events are appended at once")
	}
	for _, e := range events {
		if err := master.ValidateID("event key", e.Key); err != nil {
			return err
		}
		if err := e.Event.Validate(); err != nil {
			return err
		}
		if !ServerEventType(e.Event.Type()) {
			return invalid("an event of type " + string(e.Event.Type()) + " is written with the change it reports, not appended")
		}
	}
	return nil
}

// ValidateEventRead returns an Invalid error unless the filter and limit of
// a read are well formed.
func ValidateEventRead(types []EventType, limit int) error {
	if limit < 1 || limit > MaxEventPage {
		return invalid("a read answers 1 to " + strconv.Itoa(MaxEventPage) + " events")
	}
	return ValidateEventTypes(types)
}

// ValidatePrune returns an Invalid error unless the arguments of
// PruneEvents are well formed.
func ValidatePrune(before time.Time, limit int) error {
	if limit < 1 || limit > MaxPruneBatch {
		return invalid("a pruning removes 1 to " + strconv.Itoa(MaxPruneBatch) + " events")
	}
	return master.ValidateTime("pruning time", before)
}

// ValidateCheckpoint returns an Invalid error unless the time of a
// CheckpointEvents is well formed.
func ValidateCheckpoint(at time.Time) error {
	return master.ValidateTime("checkpoint time", at)
}

// InProgressSteps returns, from a count of receptions per step, the entries
// of the steps that have not ended and have any, in the order of
// reception.States: what a status lists.
func InProgressSteps(counts map[reception.State]int64) []StepCount {
	var out []StepCount
	for _, s := range reception.States() {
		if n := counts[s]; n > 0 && !s.Ended() {
			out = append(out, StepCount{Step: s, Receptions: n})
		}
	}
	return out
}
