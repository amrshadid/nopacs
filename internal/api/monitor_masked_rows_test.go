// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"crypto/sha256"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// openEveryTenant opens the stream of every tenant for the caller, from the
// tenants' cursors (nil for now), and reads its opening keep-alive.
func openEveryTenant(t *testing.T, ctx context.Context, c clients, cursors map[string]string) nopacsv1connect.MonitorServiceWatchClientStream {
	t.Helper()
	s, err := c.monitor.Watch(ctx, &v1.WatchRequest{Scope: installation(), TenantCursors: cursors, Resume: cursors != nil})
	if err != nil {
		t.Fatal(err)
	}
	if first, err := s.Receive(); err != nil || first.GetKeepAlive() == nil {
		t.Fatalf("the opening message: %v (%v), want a keep-alive", first, err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// untilEach returns the events s carries until each of ends was met.
func untilEach(t *testing.T, what string, s nopacsv1connect.MonitorServiceWatchClientStream, ends ...func(*v1.Event) bool) []*v1.Event {
	t.Helper()
	var out []*v1.Event
	for len(ends) > 0 {
		m, err := s.Receive()
		if err != nil {
			t.Fatalf("%s ended with %d of its ends not met: %v", what, len(ends), err)
		}
		if e := m.GetEvent(); e != nil {
			out = append(out, e)
			ends = slices.DeleteFunc(ends, func(met func(*v1.Event) bool) bool { return met(e) })
		}
	}
	return out
}

// isEndMarker says whether e is the change of topics that adds endMarker.
func isEndMarker(e *v1.Event) bool {
	return slices.Contains(e.GetTopicsChanged().GetAdded(), endMarker)
}

// isFramesPassEnd says whether e is the end of a pass that adds frame tables.
func isFramesPassEnd(e *v1.Event) bool { return e.GetFramesAdded().GetFinished() }

// rowsOn returns, for the events of evs that name a row and are not of its
// topics, "tenant type patient/study/series" of each, in order.
func rowsOn(evs []*v1.Event) []string {
	var out []string
	for _, e := range evs {
		path := ""
		switch {
		case e.GetFramesAdded() != nil && !isFramesPassEnd(e):
			p := e.GetFramesAdded()
			path = p.GetPatientLabel() + "/" + p.GetStudyLabel() + "/" + p.GetSeriesLabel()
		case e.GetScrubFinding() != nil:
			p := e.GetScrubFinding()
			path = p.GetPatientLabel() + "/" + p.GetStudyLabel() + "/" + p.GetSeriesLabel()
		case e.GetCatalogChanged() != nil:
			p := e.GetCatalogChanged()
			path = p.GetPatientLabel() + "/" + p.GetStudyLabel() + "/" + p.GetSeriesLabel()
		default:
			continue
		}
		out = append(out, e.GetTenant()+" "+e.GetType().String()+" "+path)
	}
	return out
}

// framesEvent returns the event of a series whose instances were given frame
// tables; the zero path is the pass's end.
func framesEvent(p label.Path) *tenant.FramesAdded {
	if p.Patient == "" {
		return &tenant.FramesAdded{Finished: true}
	}
	return &tenant.FramesAdded{PatientLabel: p.Patient, StudyLabel: p.Study, SeriesLabel: p.Series, Instances: 1, SeriesDone: 1, InstancesDone: 1}
}

// appendTo writes the server's events to the tenant's feed, in order.
func (f *placeFixture) appendTo(t *testing.T, tenantName string, payloads ...tenant.EventPayload) {
	t.Helper()
	st, err := f.registry.Store(tenantName)
	if err != nil {
		t.Fatal(err)
	}
	evs := make([]tenant.EventAppend, len(payloads))
	for i, p := range payloads {
		rec, err := tenant.NewEvent(p, f.now())
		if err != nil {
			t.Fatal(err)
		}
		evs[i] = tenant.EventAppend{Key: f.newID(), Event: rec}
	}
	if _, err := st.(tenant.Events).AppendEvents(ctx, evs); err != nil {
		t.Fatal(err)
	}
}

// TestMaskedWatchLeavesOutRowsArchivedAsReceived guards the streams of a
// masked key, of one tenant and of every tenant, from now and replayed,
// against naming a row archived as received by an event that is not of its
// topics: a series given frame tables and a correction of the catalog are
// carried of the de-identified rows and left out of the others, a row no
// tenant holds among them, while what names no row is carried of every
// tenant; an unmasked key's streams carry them all. A masked key's frames
// events carry no running totals of the pass (framesTotals).
func TestMaskedWatchLeavesOutRowsArchivedAsReceived(t *testing.T) {
	t.Parallel()
	f, _, raw, clean := mixedSeries(t)
	maskedReader, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	maskedWriter, _ := f.maskedKey(f.onTenant("lab1", master.RoleWriter))
	maskedAll, _ := f.maskedKey(onInstallation(master.RoleOperator))
	plainAll, _ := f.key(onInstallation(master.RoleOperator))
	first, err := f.lab1Feed(t).ReadEvents(ctx, "", nil, 1)
	if err != nil || len(first.Events) != 1 {
		t.Fatalf("lab1's first event: %v (%v)", first, err)
	}
	start := first.Events[0].Cursor
	whole := map[string]string{"lab1": "", "lab2": ""}

	sctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	type stream struct {
		s          nopacsv1connect.MonitorServiceWatchClientStream
		masked     bool
		everywhere bool
	}
	streams := map[string]stream{
		"the masked stream of lab1 from now":         {s: openLab1Watch(t, sctx, f.as(maskedReader), ""), masked: true},
		"the masked stream of every tenant from now": {s: openEveryTenant(t, sctx, f.as(maskedAll), nil), masked: true, everywhere: true},
		"the unmasked stream of every tenant":        {s: openEveryTenant(t, sctx, f.as(plainAll), nil), everywhere: true},
	}

	f.appendTo(t, "lab1", framesEvent(raw), framesEvent(clean))
	f.appendTo(t, "lab2", framesEvent(label.Path{Patient: "nobody", Study: "held", Series: "here"}), framesEvent(label.Path{}))
	for _, p := range []label.Path{raw, clean} {
		target := &v1.CorrectionTarget{PatientLabel: p.Patient, StudyLabel: p.Study, SeriesLabel: p.Series}
		c := mustCall[*v1.RelabelResponse](t, "Relabel "+p.Series, relabelCall(target, p.Series+"-x")(f.as(f.lab1Admin))).GetCorrection()
		f.waitCorrection(t, c.GetId(), func(c *v1.Correction) bool { return c.GetState() == v1.CorrectionState_CORRECTION_STATE_COMMITTED })
	}
	mustCall[*v1.AddTopicsResponse](t, "AddTopics by a masked writer", addTopicsReq(&v1.TopicTarget{PatientLabel: clean.Patient}, endMarker)(f.as(maskedWriter)))

	streams["the masked stream of lab1 replayed"] = stream{s: openLab1Watch(t, sctx, f.as(maskedReader), start), masked: true}
	streams["the masked stream of every tenant replayed"] = stream{s: openEveryTenant(t, sctx, f.as(maskedAll), whole), masked: true, everywhere: true}

	framesType, changed := v1.EventType_EVENT_TYPE_FRAMES_ADDED.String(), v1.EventType_EVENT_TYPE_CATALOG_CHANGED.String()
	of := func(typ string, p label.Path) string {
		return "lab1 " + typ + " " + p.Patient + "/" + p.Study + "/" + p.Series
	}
	wantMasked := []string{of(framesType, clean), of(changed, clean)}
	wantAll := []string{of(framesType, raw), of(framesType, clean), of(changed, raw), of(changed, clean), "lab2 " + framesType + " nobody/held/here"}
	for what, s := range streams {
		ends := []func(*v1.Event) bool{isEndMarker}
		if s.everywhere {
			// lab2's event that names no row is carried, so lab2 is read.
			ends = append(ends, isFramesPassEnd)
		}
		evs := untilEach(t, what, s.s, ends...)
		got := rowsOn(evs)
		want := wantMasked
		if !s.masked {
			want = slices.Sorted(slices.Values(wantAll))
			slices.Sort(got) // two tenants' events come in no set order
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s names the rows %v, want %v", what, got, want)
		}
		framesTotals(t, what, evs, s.masked)
	}
}

// framesTotals checks the frames events of a stream as they are written in
// JSON: to a masked key each carries its series' own count and none of the
// pass's running totals, which count the series archived as received too;
// to any other key, the totals as written.
func framesTotals(t *testing.T, what string, evs []*v1.Event, masked bool) {
	t.Helper()
	for _, e := range evs {
		fa := e.GetFramesAdded()
		if fa == nil {
			continue
		}
		raw, err := protojson.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		doc := string(raw)
		totals := strings.Contains(doc, `"seriesDone"`) || strings.Contains(doc, `"instancesDone"`)
		switch {
		case masked && (totals || fa.GetSeriesDone() != 0 || fa.GetInstancesDone() != 0):
			t.Errorf("%s tells a masked key the pass's totals: %s", what, doc)
		case masked && !fa.GetFinished() && fa.GetInstances() != 1:
			t.Errorf("%s lost the series' own count: %s", what, doc)
		case !masked && !fa.GetFinished() && (fa.GetSeriesDone() != 1 || fa.GetInstancesDone() != 1):
			t.Errorf("%s changed the totals of a key that is not masked: %s", what, doc)
		}
	}
}

// TestMaskedWatchJudgesAReceiverAsItWas guards a masked key's streams, of
// one tenant and of every tenant, replayed after a receiver changed from
// archiving as received to de-identifying and back: each file it
// quarantined is told of only when the receiver de-identified as the file
// was held, whatever the receiver does when the stream is read. A reception
// whose study was named while the receiver archived as received, and which
// failed once it de-identified, is not told of: its labels are made of the
// files' own values.
func TestMaskedWatchJudgesAReceiverAsItWas(t *testing.T) {
	t.Parallel()
	f, _, _, clean := mixedSeries(t)
	maskedReader, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	maskedWriter, _ := f.maskedKey(f.onTenant("lab1", master.RoleWriter))
	maskedAll, _ := f.maskedKey(onInstallation(master.RoleOperator))
	first, err := f.lab1Feed(t).ReadEvents(ctx, "", nil, 1)
	if err != nil || len(first.Events) != 1 {
		t.Fatalf("lab1's first event: %v (%v)", first, err)
	}
	hold := func() string {
		t.Helper()
		id := f.newID()
		if _, err := f.pipelineOf("lab1").HoldFiles(ctx, []tenant.QuarantinedFile{{
			ID: id, Reason: tenant.QuarantineBadLabel, Receiver: asReceivedReceiver, Deidentified: true,
			Details: map[string]string{"label": "patient", "attribute": "PatientID", "fault": "missing"},
			Caller:  tenant.Caller{CallingAETitle: "PRISMA1", CalledAETitle: "NOPACS", Address: "10.20.0.31:50288"},
			Size:    1, SHA256: sha256.Sum256([]byte(id)), Incoming: "q/" + id, ContentKept: true, Quarantined: f.now(),
		}}, nil); err != nil {
			t.Fatal(err)
		}
		return id
	}
	turn := func(r *v1.Receiver) {
		t.Helper()
		r.Name = asReceivedReceiver
		force, reason := r.GetProfile() != nil, ""
		if force {
			reason = "a version this test does not try over receptions"
		}
		mustCall[*v1.UpdateReceiverResponse](t, "UpdateReceiver", call(f.as(local).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{
			Tenant: "lab1", Receiver: r, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"deidentification"}},
			Force: force, ForceReason: reason}))
	}
	hold()
	p := f.pipelineOf("lab1")
	named, _, err := p.OpenReception(ctx, asReceivedReceiver, "1.2.826.0.1.3680043.8.498.77", f.newID(), f.now())
	if err != nil {
		t.Fatal(err)
	}
	step := func(s tenant.ReceptionStep) {
		t.Helper()
		s.ID, s.From, s.At = named.ID, named.State, f.now()
		if named, err = p.StepReception(ctx, s, nil); err != nil {
			t.Fatal(err)
		}
	}
	step(tenant.ReceptionStep{Event: reception.Quiet})
	step(tenant.ReceptionStep{Event: reception.Identify, PatientLabel: "own-name", StudyLabel: "own-study", Storage: "main"})
	turn(&v1.Receiver{Deidentification: &v1.Receiver_Profile{Profile: &v1.ProfileVersionRef{Name: "deid1", Version: 1}}})
	step(tenant.ReceptionStep{Event: reception.Fail, Failure: "storage unreachable"})
	protected := hold()
	turn(&v1.Receiver{Deidentification: &v1.Receiver_AsReceived{AsReceived: &v1.AsReceived{}}})
	hold()
	mustCall[*v1.AddTopicsResponse](t, "AddTopics by a masked writer", addTopicsReq(&v1.TopicTarget{PatientLabel: clean.Patient}, endMarker)(f.as(maskedWriter)))

	sctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for what, s := range map[string]nopacsv1connect.MonitorServiceWatchClientStream{
		"the masked stream of lab1":         openLab1Watch(t, sctx, f.as(maskedReader), first.Events[0].Cursor),
		"the masked stream of every tenant": openEveryTenant(t, sctx, f.as(maskedAll), map[string]string{"lab1": ""}),
	} {
		var files []string
		for _, e := range untilEach(t, what, s, isEndMarker) {
			if q := e.GetFileQuarantined(); q != nil {
				files = append(files, q.GetFile())
			}
			if e.GetReceptionStep().GetStudyLabel() == named.StudyLabel || e.GetStudySettled().GetStudyLabel() == named.StudyLabel {
				t.Errorf("%s names the study %s, of files received as they were: %v", what, named.StudyLabel, e)
			}
		}
		if !slices.Equal(files, []string{protected}) {
			t.Errorf("%s tells of the quarantined files %v, want %s alone, held while the receiver de-identified", what, files, protected)
		}
	}
}

// TestMaskedWatchCountsNoHiddenStudy guards a masked key's stream against
// telling, by a count, of studies it may not see: a correction of a whole
// patient reaches it without how many instances it covered, which an unmasked
// key is told.
func TestMaskedWatchCountsNoHiddenStudy(t *testing.T) {
	t.Parallel()
	f, _, _, clean := mixedSeries(t)
	maskedReader, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	sctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	streams := map[string]nopacsv1connect.MonitorServiceWatchClientStream{
		"masked": openLab1Watch(t, sctx, f.as(maskedReader), ""), "unmasked": openLab1Watch(t, sctx, f.as(f.lab1Reader), ""),
	}
	made := mustCall[*v1.RelabelResponse](t, "Relabel", relabelCall(&v1.CorrectionTarget{PatientLabel: clean.Patient}, clean.Patient+"-x")(f.as(f.lab1Admin))).GetCorrection()
	f.waitCorrection(t, made.GetId(), func(c *v1.Correction) bool { return c.GetState() == v1.CorrectionState_CORRECTION_STATE_COMMITTED })
	f.appendTo(t, "lab1", framesEvent(label.Path{}))
	for what, want := range map[string][]int64{"masked": {0}, "unmasked": {1}} {
		var got []int64
		for _, e := range untilEach(t, what, streams[what], isFramesPassEnd) {
			if c := e.GetCatalogChanged(); c != nil {
				got = append(got, c.GetInstances())
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("the %s stream counts %v instances of a patient's change, want %v", what, got, want)
		}
	}
}
