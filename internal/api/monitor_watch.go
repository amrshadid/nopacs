// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/events"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Feeds streams tenants' events: the events package's Broadcaster, which
// reads each tenant's feed at the pace the client reads and holds no queue.
type Feeds interface {
	// Watch streams one tenant's events (events.Broadcaster.Watch).
	Watch(ctx context.Context, w events.Watch, send events.Send) error
	// WatchAll streams every tenant's events (events.Broadcaster.WatchAll).
	WatchAll(ctx context.Context, w events.WatchAll, send events.Send) error
}

// RecheckInterval is how often an open stream checks its caller's key and
// grant again, the contract's 15 seconds at most.
const RecheckInterval = 15 * time.Second

// The details of a Watch's audit entries.
const (
	detailStream = "stream"
	detailCursor = "cursor"
	detailTypes  = "types"
	detailEvents = "events"
	// detailFeed is "installation" for a stream of the installation's own
	// feed.
	detailFeed = "feed"
)

// watchDetails returns the details of a Watch's entries: its scope, whether
// it gave cursors, and the event types it keeps.
func watchDetails(r *v1.WatchRequest) map[string]string {
	cursors := "none"
	switch {
	case r.GetCursor() != "":
		cursors = "given"
	case len(r.GetTenantCursors()) > 0 || r.GetResume():
		cursors = "tenant_cursors"
	}
	names := make([]string, 0, len(r.GetTypes()))
	for _, t := range r.GetTypes() {
		names = append(names, strings.ToLower(strings.TrimPrefix(t.String(), "EVENT_TYPE_")))
	}
	types := "all"
	if len(names) > 0 {
		types = strings.Join(names, ",")
	}
	out := map[string]string{detailScope: scopeDetail(r.GetScope()), detailCursor: cursors, detailTypes: types}
	if r.GetInstallationFeed() {
		out[detailFeed] = "installation"
	}
	return out
}

// Watch streams the events of one tenant or of every tenant, as the
// contract says: the first message a keep-alive, the caller's key and grant
// checked again every RecheckInterval, one audit entry when the stream
// opens and one when it ends, with how many events it carried.
//
// A cursor of another history of a tenant's feed ends the stream with
// OUT_OF_RANGE and a message beginning EVENT_HISTORY_CHANGED, whether it was
// given or reached while the stream was open. A stream opened from now
// takes the feed's cursor and then reads from it: a rebuild that makes its
// shadow the catalog in use between those two reads ends the stream at
// once the same way, and the client recovers the same way, from a new
// status. The events of the old history stay in the database, never
// answered, until the next pruning removes them.
//
// A masked key's stream, live and from a cursor alike, carries an event
// only when everything it names is something that key may read elsewhere
// (maskedFeed); the cursors it is given are the feed's own, past the
// events left out.
func (s monitorService) Watch(ctx context.Context, req *v1.WatchRequest, stream nopacsv1connect.MonitorServiceWatchServerStream) error {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.MonitorServiceWatchProcedure)
	if err != nil {
		return err
	}
	scope, err := scopeOf("scope", req.GetScope())
	if err != nil {
		return c.fail(d, err)
	}
	types, err := eventTypesOf(req.GetTypes())
	if err != nil {
		return c.fail(d, err)
	}
	own := req.GetInstallationFeed()
	switch {
	case own && !scope.IsInstallation():
		return c.fail(d, invalid("installation_feed", "is set with the installation scope only"))
	case own && (len(req.GetTenantCursors()) > 0 || req.GetResume()):
		return c.fail(d, invalid("tenant_cursors", "and resume are unset with the installation's feed"))
	case scope.IsInstallation() && !own && req.GetCursor() != "":
		return c.fail(d, invalid("cursor", "is empty with every tenant"))
	case !scope.IsInstallation() && (len(req.GetTenantCursors()) > 0 || req.GetResume()):
		return c.fail(d, invalid("tenant_cursors", "and resume are unset with one tenant"))
	}
	if len(req.GetCursor()) > MaxPageTokenLength {
		return c.fail(d, invalid("cursor", "is at most 1 KiB"))
	}
	var st tenant.Store
	var feed events.Reader
	if own {
		f, err := c.installationFeed()
		if err != nil {
			return c.fail(d, err)
		}
		feed = f
	}
	if !scope.IsInstallation() {
		if st, err = c.sinkFor(ctx, d, scope, watchDetails(req)); err != nil {
			return err
		}
		f, ok := st.(tenant.Events)
		if !ok {
			return c.failIn(d, st, fault.New(fault.Unavailable, "the tenant's database keeps no event feed"))
		}
		feed = f
	}
	if c.feeds == nil {
		return c.failIn(d, st, fault.New(fault.Unavailable, "this server streams no events"))
	}

	// The key and grant are checked again while the stream is open; a key
	// that may no longer read ends it with the answer a new call would get,
	// which Confirm records.
	ctx, stop := c.watchKey(ctx, d)
	defer stop()

	var carried atomic.Int64
	send := func(ctx context.Context, m events.Message) error {
		if err := stream.Send(watchMessage(m)); err != nil {
			return err
		}
		if m.Event != nil {
			carried.Add(1)
		}
		return nil
	}
	send = withholdConfig(own || seesConfigChanges(d, scope), send)
	// A masked key's stream carries only what the key may read elsewhere
	// (monitor_masked.go): each page judged as it is read, the events
	// judged hidden left out as they are sent.
	var tenants events.Tenants = feedTenants{c}
	if d.Masked() {
		mf := newMaskedFeed(c, d)
		send = mf.send(send)
		tenants = maskedTenants{feedTenants: feedTenants{c}, f: mf}
		if !scope.IsInstallation() {
			feed = mf.reader(scope.Tenant, st, feed)
		}
	}
	owner := ownerOf(d)
	c.record(d, st, master.OutcomeDone, "", access.Facts{Details: map[string]string{detailStream: "opened"}})
	switch {
	case own:
		err = c.feeds.Watch(ctx, events.Watch{Tenant: events.InstallationFeed, Owner: owner, Reader: feed, Cursor: req.GetCursor(), Types: types}, send)
	case scope.IsInstallation():
		err = c.feeds.WatchAll(ctx, events.WatchAll{Owner: owner, Tenants: tenants, Cursors: req.GetTenantCursors(),
			Resume: req.GetResume(), Types: types}, send)
	default:
		err = c.feeds.Watch(ctx, events.Watch{Tenant: scope.Tenant, Owner: owner, Reader: feed, Cursor: req.GetCursor(), Types: types}, send)
	}
	end := access.Facts{Details: map[string]string{detailStream: "ended", detailEvents: strconv.FormatInt(carried.Load(), 10)}}
	if refusal, ok := refusedWhileOpen(ctx); ok {
		// Confirm recorded the refusal.
		return c.toAPI(d, refusal)
	}
	switch cause := context.Cause(ctx); {
	case errors.Is(err, events.ErrClosed):
		// The server is stopping, which is this stream's normal end. The
		// error is returned as it is: its cause keeps the log from calling
		// it a failure, and the caller reads that it may come back.
		c.record(d, st, master.OutcomeDone, "", end)
		return err
	case err == nil, errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded) && ctx.Err() != nil:
		// The client went away, its own deadline passed, or the server is
		// stopping: the stream ends as the contract says a stream may end at
		// any time, recorded done and logged as a normal end, so an alert on
		// errors never fires for a client that set a deadline and follows
		// again from its cursor. A deadline counts only when it is the
		// call's own: a timeout inside the feed is a failure.
		c.record(d, st, master.OutcomeDone, "", end)
		if ctx.Err() == nil || cause == nil {
			return nil
		}
		return fault.Wrap(fault.Unavailable, fault.ErrStreamEnd, "the stream ended; resume from its last cursors")
	}
	return c.failWith(d, st, end, watchError(err))
}

// watchError returns the API's answer to the error a watch ended with: a
// bound reached is resource exhausted; a cursor of another tenant's feed is
// invalid; a cursor expired names its tenant.
func watchError(err error) error {
	switch {
	case errors.Is(err, events.ErrTooManyWatches), errors.Is(err, events.ErrTooManyTenants):
		return fault.Wrap(fault.Exhausted, err, fault.Message(err))
	case errors.Is(err, tenant.ErrForeignCursor):
		return fault.New(fault.Invalid, "cursor: is not one a Watch or status of this tenant gave")
	}
	return err
}

// ownerOf names who opened a stream, for the bound of streams per caller:
// the key, or the local operator.
func ownerOf(d access.Decision) string {
	if id := d.Principal().KeyID(); id != "" {
		return "key/" + id
	}
	return "local"
}

// eventTypesOf returns the event types a request keeps, or an Invalid
// error for EVENT_TYPE_UNSPECIFIED, a value this server does not know, or
// more than tenant.MaxEventTypes.
func eventTypesOf(list []v1.EventType) ([]tenant.EventType, error) {
	if len(list) > tenant.MaxEventTypes {
		return nil, invalid("types", "names at most "+strconv.Itoa(tenant.MaxEventTypes)+" types")
	}
	out := make([]tenant.EventType, 0, len(list))
	for _, t := range list {
		e := tenant.EventType(strings.ToLower(strings.TrimPrefix(t.String(), "EVENT_TYPE_")))
		if t == v1.EventType_EVENT_TYPE_UNSPECIFIED || !e.Valid() {
			return nil, invalid("types", "names event types, none of them unspecified")
		}
		out = append(out, e)
	}
	return out, nil
}

// feedTenants is the stream of every tenant's view of the installation:
// the tenants' names from the master, each one's feed from the registry.
type feedTenants struct{ c *core }

// TenantNames implements events.Tenants.
func (f feedTenants) TenantNames(ctx context.Context) ([]string, error) {
	var out []string
	page := master.Page{Limit: master.MaxPageLimit}
	for i := 0; i < maxWholeListPages; i++ {
		rows, next, err := f.c.master.ListTenants(ctx, page)
		if err != nil {
			return nil, err
		}
		for _, t := range rows {
			out = append(out, t.Name)
		}
		if next == "" {
			sort.Strings(out)
			return out, nil
		}
		page.Cursor = next
	}
	return nil, fault.New(fault.Internal, "api: the list of tenants did not end")
}

// Reader implements events.Tenants.
func (f feedTenants) Reader(_ context.Context, name string) (events.Reader, error) {
	// A feed is read only, so a moved tenant's is served; a fenced one
	// serves no data, and its feed is left unanswered.
	st, err := f.c.reg.DataReader(name)
	if err != nil {
		return nil, err
	}
	feed, ok := st.(tenant.Events)
	if !ok {
		return nil, fault.New(fault.Unavailable, "the tenant's database keeps no event feed")
	}
	return feed, nil
}

// watchMessage returns one message of a stream as the contract writes it.
func watchMessage(m events.Message) *v1.WatchResponse {
	if k := m.KeepAlive; k != nil {
		return &v1.WatchResponse{Kind: &v1.WatchResponse_KeepAlive{KeepAlive: &v1.WatchKeepAlive{
			Time: timestamp(k.Time), Cursor: k.Cursor, TenantCursors: k.TenantCursors, UnansweredTenants: k.Unanswered, Full: k.Full,
			EventHistory: k.History, TenantEventHistories: k.TenantHistories,
		}}}
	}
	return &v1.WatchResponse{Kind: &v1.WatchResponse_Event{Event: eventMessage(eventTenant(m.Tenant, *m.Event), *m.Event)}}
}

// word returns the contract's enum value whose name is prefix and w in
// capitals, or 0, unspecified, for a word it does not name: the port's
// payloads use the contract's own words, so each enum is matched by name.
func word(prefix string, w string, values map[string]int32) int32 {
	return values[prefix+strings.ToUpper(w)]
}

// eventMessage returns an event of the tenant named name as the contract
// writes it.
func eventMessage(name string, e tenant.Event) *v1.Event {
	m := &v1.Event{Cursor: e.Cursor, Time: timestamp(e.Time), Tenant: name,
		Type: v1.EventType(word("EVENT_TYPE_", string(e.Type), v1.EventType_value))}
	switch p := e.Payload.(type) {
	case *tenant.AssociationFailed:
		a := &v1.AssociationFailed{Receiver: p.Receiver, Count: p.Count, Hosts: p.Hosts, SopClasses: p.SOPClasses,
			Failure: v1.AssociationFailure(word("ASSOCIATION_FAILURE_", string(p.Failure), v1.AssociationFailure_value))}
		a.Port = int32(p.Port) //nolint:gosec // G115: a port, validated 0 to 65535.
		if p.Caller != nil {
			a.Caller = &v1.Caller{CallingAeTitle: p.Caller.CallingAETitle, CalledAeTitle: p.Caller.CalledAETitle, Address: p.Caller.Address}
		}
		m.Payload = &v1.Event_AssociationFailed{AssociationFailed: a}
	case *tenant.ReceptionStepReached:
		m.Payload = &v1.Event_ReceptionStep{ReceptionStep: &v1.ReceptionStepReached{
			Reception: p.Reception, Receiver: p.Receiver, Arrival: int32(p.Arrival), //nolint:gosec // G115: an arrival is a study's count of receptions, far below 2^31.
			Step: stepOf(p.Step), PreviousStep: stepOf(p.PreviousStep), PatientLabel: p.PatientLabel, StudyLabel: p.StudyLabel, RetryOf: p.RetryOf,
			PatientId: p.PatientID, StudyId: p.StudyID, Counts: eventReceptionCounts(p.Counts),
			SeriesDefaced: p.SeriesDefaced,
		}}
	case *tenant.ReceptionProgressed:
		m.Payload = &v1.Event_ReceptionProgress{ReceptionProgress: &v1.ReceptionProgressed{
			Reception: p.Reception, Receiver: p.Receiver, Arrival: int32(p.Arrival), //nolint:gosec // G115: an arrival is a study's count of receptions, far below 2^31.
			Step: stepOf(p.Step), Counts: eventReceptionCounts(p.Counts),
		}}
	case *tenant.FileQuarantined:
		m.Payload = &v1.Event_FileQuarantined{FileQuarantined: &v1.FileQuarantined{File: p.File, Reception: p.Reception,
			Receiver: p.Receiver, Reason: reasons[p.Reason], SizeBytes: p.SizeBytes, HeldFiles: p.HeldFiles, HeldBytes: p.HeldBytes}}
	case *tenant.QuarantineDecided:
		q := &v1.QuarantineDecided{File: p.File, State: quarantineStates[p.State], ReleaseReception: p.ReleaseReception,
			HeldFiles: p.HeldFiles, HeldBytes: p.HeldBytes}
		if p.ReleaseMode == tenant.ReleaseAsIs {
			q.ReleaseMode = v1.ReleaseMode_RELEASE_MODE_AS_IS
		}
		m.Payload = &v1.Event_QuarantineDecided{QuarantineDecided: q}
	case *tenant.ReceiverHealthChanged:
		h := &v1.ReceiverHealth{Detail: p.Detail, Since: timestamp(p.Since),
			State:      v1.ReceiverState(word("RECEIVER_STATE_", string(p.State), v1.ReceiverState_value)),
			DownReason: v1.ReceiverDownReason(word("RECEIVER_DOWN_REASON_", string(p.DownReason), v1.ReceiverDownReason_value))}
		m.Payload = &v1.Event_ReceiverHealth{ReceiverHealth: &v1.ReceiverHealthChanged{Receiver: p.Receiver, Health: h}}
	case *tenant.StorageSpaceChanged:
		m.Payload = &v1.Event_StorageSpace{StorageSpace: &v1.StorageSpaceChanged{Storage: p.Storage, UsedBytes: p.UsedBytes, FreeBytes: p.FreeBytes,
			State:          v1.StorageSpaceState(word("STORAGE_SPACE_STATE_", string(p.State), v1.StorageSpaceState_value)),
			CountsWithheld: p.CountsWithheld}}
	case *tenant.FramesAdded:
		m.Payload = &v1.Event_FramesAdded{FramesAdded: &v1.FramesAdded{PatientLabel: p.PatientLabel, StudyLabel: p.StudyLabel,
			SeriesLabel: p.SeriesLabel, Instances: p.Instances, SeriesDone: p.SeriesDone, InstancesDone: p.InstancesDone, Finished: p.Finished,
			PatientId: p.PatientID, StudyId: p.StudyID, SeriesId: p.SeriesID}}
	case *tenant.JobStepReached:
		m.Payload = &v1.Event_JobStep{JobStep: &v1.JobStepReached{Job: p.Job,
			State:         v1.JobState(word("JOB_STATE_", string(p.State), v1.JobState_value)),
			PreviousState: v1.JobState(word("JOB_STATE_", string(p.PreviousState), v1.JobState_value)),
			Counts:        eventJobCounts(p.Counts), Sender: p.Sender, Receiver: p.Receiver, Reception: p.Reception, RetryOf: p.RetryOf, Reason: p.Reason}}
	case *tenant.JobProgressed:
		m.Payload = &v1.Event_JobProgress{JobProgress: &v1.JobProgressed{Job: p.Job, Counts: eventJobCounts(p.Counts), Sender: p.Sender}}
	case *tenant.SenderHealthChanged:
		m.Payload = &v1.Event_SenderHealth{SenderHealth: &v1.SenderHealthChanged{Sender: p.Sender, Health: &v1.SenderHealth{
			State:      v1.SenderState(word("SENDER_STATE_", string(p.State), v1.SenderState_value)),
			DownReason: v1.SenderDownReason(word("SENDER_DOWN_REASON_", string(p.DownReason), v1.SenderDownReason_value)),
			Fault:      v1.SenderFault(word("SENDER_FAULT_", string(p.Fault), v1.SenderFault_value)),
			Detail:     p.Detail, Since: timestamp(p.Since),
			FailedConnections: int32(min(p.FailedConnections, math.MaxInt32)), //nolint:gosec // G115: bounded just above.
			NextTryTime:       timestamp(p.NextTry), LastSuccessTime: timestamp(p.LastSuccess)}}}
	case *tenant.ScrubFindingChanged:
		m.Payload = &v1.Event_ScrubFinding{ScrubFinding: &v1.ScrubFindingChanged{Finding: p.Finding,
			Kind:    v1.ScrubFindingKind(word("SCRUB_FINDING_KIND_", string(p.Kind), v1.ScrubFindingKind_value)),
			Storage: p.Storage, PatientLabel: p.PatientLabel, StudyLabel: p.StudyLabel, SeriesLabel: p.SeriesLabel,
			Cleared: p.Cleared, Job: p.Job, PatientId: p.PatientID, StudyId: p.StudyID, SeriesId: p.SeriesID}}
	case *tenant.CatalogChanged:
		m.Payload = &v1.Event_CatalogChanged{CatalogChanged: &v1.CatalogChanged{Correction: p.Correction,
			Kind:         v1.CorrectionKind(word("CORRECTION_KIND_", string(p.Kind), v1.CorrectionKind_value)),
			State:        v1.CorrectionState(word("CORRECTION_STATE_", string(p.State), v1.CorrectionState_value)),
			PatientLabel: p.PatientLabel, StudyLabel: p.StudyLabel, SeriesLabel: p.SeriesLabel, ToLabel: p.ToLabel,
			Instances: p.Instances, Revision: p.Revision, PatientId: p.PatientID, StudyId: p.StudyID, SeriesId: p.SeriesID,
			Origin: v1.CorrectionOrigin(word("CORRECTION_ORIGIN_", p.Origin, v1.CorrectionOrigin_value))}}
	case *tenant.CatalogRebuilt:
		m.Payload = &v1.Event_CatalogRebuilt{CatalogRebuilt: &v1.CatalogRebuilt{Job: p.Job, Instances: p.Instances, NewHistory: p.NewHistory, CountsWithheld: p.CountsWithheld}}
	case *tenant.StorageSwitched:
		m.Payload = &v1.Event_StorageSwitched{StorageSwitched: &v1.StorageSwitched{Primary: p.Primary, Replica: p.Replica,
			SeriesDrained: p.SeriesDrained, AssociationsRefused: p.AssociationsRefused, Pause: durationpb.New(time.Duration(p.PauseMicros) * time.Microsecond),
			Refused: p.Refused, Refusal: p.Refusal, SwitchGeneration: p.SwitchGeneration, CountsWithheld: p.CountsWithheld}}
	case *tenant.ReplicaBehind:
		m.Payload = &v1.Event_ReplicaBehind{ReplicaBehind: &v1.ReplicaBehind{Replica: p.Replica, Primary: p.Primary,
			Lag: durationpb.New(time.Duration(p.LagMicros) * time.Microsecond), SeriesBehind: p.SeriesBehind, Recovered: p.Recovered, CountsWithheld: p.CountsWithheld}}
	case *tenant.QuarantineAgingChanged:
		m.Payload = &v1.Event_QuarantineAging{QuarantineAging: &v1.QuarantineAging{
			OldestAge: durationpb.New(time.Duration(p.OldestAgeMicros) * time.Microsecond), HeldFiles: p.HeldFiles, HeldBytes: p.HeldBytes,
			AgePassed: p.AgePassed, BytesPassed: p.BytesPassed, Recovered: p.Recovered}}
	case *tenant.SenderAllowIdentifiedChanged:
		m.Payload = &v1.Event_SenderAllowIdentified{SenderAllowIdentified: &v1.SenderAllowIdentifiedChanged{
			Sender: p.Sender, AllowIdentified: p.AllowIdentified}}
	case *tenant.HoldChanged:
		m.Payload = &v1.Event_HoldChanged{HoldChanged: &v1.HoldChanged{Hold: p.Hold,
			State: enumOf[v1.HoldState](v1.HoldState_value, "HOLD_STATE_", string(p.State)), PatientLabel: p.PatientLabel, StudyLabel: p.StudyLabel,
			SeriesLabel: p.SeriesLabel, WholeTenant: p.WholeTenant, FoundOnStorage: p.FoundOnStorage}}
	case *tenant.RetentionClockChanged:
		rc := &v1.RetentionClock{Paused: p.Paused, LastPassTime: timestamp(p.Trusted)}
		if p.Paused {
			rc.ClockStep = durationpb.New(time.Duration(p.StepMicros) * time.Microsecond)
		}
		m.Payload = &v1.Event_RetentionClock{RetentionClock: rc}
	case *tenant.StudyMoved:
		m.Payload = &v1.Event_StudyMoved{StudyMoved: &v1.StudyMoved{Correction: p.Correction, State: correctionStates[p.State],
			FromPatientLabel: p.FromPatient, ToPatientLabel: p.ToPatient, StudyLabel: p.StudyLabel, Series: p.Series, Instances: p.Instances,
			FromPatientId: p.FromPatientID, ToPatientId: p.ToPatientID, StudyId: p.StudyID}}
	case *tenant.PatientMerged:
		m.Payload = &v1.Event_PatientMerged{PatientMerged: &v1.PatientMerged{Correction: p.Correction, State: correctionStates[p.State],
			FromPatientLabel: p.FromPatient, ToPatientLabel: p.ToPatient, Studies: p.Studies, Series: p.Series, Instances: p.Instances,
			FromPatientId: p.FromPatientID, ToPatientId: p.ToPatientID}}
	case *tenant.StudySettled:
		m.Payload = &v1.Event_StudySettled{StudySettled: &v1.StudySettled{
			Reception: p.Reception, Receiver: p.Receiver, Arrival: int32(p.Arrival), FirstArrival: p.FirstArrival, //nolint:gosec // G115: an arrival is a study's count of receptions, far below 2^31.
			PatientLabel: p.PatientLabel, StudyLabel: p.StudyLabel, End: stepOf(p.State), Counts: receptionCountsMessage(tenant.ReceptionCounts(p.Counts)),
			Summary: ingestSummaryMessage(p.IngestSummary), RetryOf: p.RetryOf, PatientId: p.PatientID, StudyId: p.StudyID}}
	case *tenant.QuotaChanged:
		m.Payload = &v1.Event_Quota{Quota: &v1.QuotaChanged{State: quotaStateMessage(p.State), UsedBytes: p.UsedBytes,
			UsedInstances: p.UsedInstances, BytesBound: p.BytesBound, InstancesBound: p.InstancesBound, CountsWithheld: p.CountsWithheld}}
	case *tenant.WebhookHealthChanged:
		m.Payload = &v1.Event_WebhookHealth{WebhookHealth: &v1.WebhookHealthChanged{Webhook: p.Webhook,
			State:    v1.WebhookState(word("WEBHOOK_STATE_", string(p.State), v1.WebhookState_value)),
			Reason:   v1.WebhookReason(word("WEBHOOK_REASON_", string(p.Reason), v1.WebhookReason_value)),
			LastCode: int32(p.LastCode), ConsecutiveFailures: p.ConsecutiveFailures}} //nolint:gosec // G115: an HTTP status is below 1000.
	case *tenant.QRRefused:
		m.Payload = &v1.Event_QrRefused{QrRefused: &v1.QrRefused{Receiver: p.Receiver, Count: p.Count,
			Caller:    &v1.Caller{CallingAeTitle: p.Caller.CallingAETitle, CalledAeTitle: p.Caller.CalledAETitle, Address: p.Caller.Address},
			Operation: v1.QrOperation(word("QR_OPERATION_", string(p.Operation), v1.QrOperation_value)),
			Refusal:   v1.QrRefusal(word("QR_REFUSAL_", string(p.Refusal), v1.QrRefusal_value))}}
	case *tenant.RetentionDue:
		m.Payload = &v1.Event_RetentionDue{RetentionDue: &v1.RetentionDue{PatientLabel: p.PatientLabel, StudyLabel: p.StudyLabel, Rule: p.Rule,
			PatientId: p.PatientID, StudyId: p.StudyID}}
	case *tenant.FilesDropped:
		m.Payload = &v1.Event_FilesDropped{FilesDropped: &v1.FilesDropped{Receiver: p.Receiver, RuleSet: p.RuleSet, Rule: p.Rule, Reason: p.Reason,
			Files: p.Files, Bytes: p.Bytes, Studies: p.Studies}}
	case *tenant.TopicsChanged:
		m.Payload = topicsChangedMessage(p)
	default:
		commitmentEventMessage(m, e.Payload)
		worklistEventMessage(m, e.Payload)
		installationEventMessage(m, e.Payload)
		rejectionEventMessage(m, e.Payload)
		downloadEventMessage(m, e.Payload)
		studyLinkEventMessage(m, e.Payload)
		preparedEventMessage(m, e.Payload)
	}
	return m
}

// eventReceptionCounts returns a reception's totals as an event carries
// them, the contract's ReceptionCounts, one form for a step's event and a
// progress event.
func eventReceptionCounts(c tenant.EventCounts) *v1.ReceptionCounts {
	return &v1.ReceptionCounts{FilesReceived: c.FilesReceived, BytesReceived: c.BytesReceived, FilesArchived: c.FilesArchived,
		BytesArchived: c.BytesArchived, FilesDuplicate: c.FilesDuplicate, BytesDuplicate: c.BytesDuplicate,
		FilesQuarantined: c.FilesQuarantined, BytesQuarantined: c.BytesQuarantined, FilesReleased: c.FilesReleased}
}

// eventJobCounts returns a job's counts as an event carries them, the
// contract's JobCounts, so an event holds the same figures a job's own
// answer does.
func eventJobCounts(c tenant.EventJobCounts) *v1.JobCounts {
	return &v1.JobCounts{Instances: c.Instances, Bytes: c.Bytes, InstancesSent: c.InstancesSent, BytesSent: c.BytesSent,
		InstancesWarned: c.InstancesWarned, BytesWarned: c.BytesWarned, InstancesRefused: c.InstancesRefused, BytesRefused: c.BytesRefused,
		InstancesRemaining: c.InstancesRemaining, BytesRemaining: c.BytesRemaining, Series: c.Series, SeriesDone: c.SeriesDone, Listed: c.Listed, CountsWithheld: c.CountsWithheld}
}
