// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// endMarker is the topic a masked writer adds last, on a row it may see:
// every stream reads until its change, so each has read past what came
// before it.
const endMarker = "end-marker"

// openLab1Watch opens lab1's stream for the caller from cursor ("" for now)
// and reads its opening keep-alive.
func openLab1Watch(t *testing.T, ctx context.Context, c clients, cursor string) nopacsv1connect.MonitorServiceWatchClientStream {
	t.Helper()
	s, err := c.monitor.Watch(ctx, &v1.WatchRequest{Scope: tenantScope("lab1"), Cursor: cursor})
	if err != nil {
		t.Fatal(err)
	}
	if first, err := s.Receive(); err != nil || first.GetKeepAlive() == nil {
		t.Fatalf("the opening message: %v (%v), want a keep-alive", first, err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// eventsUntilMarker returns the events s carries up to the change of topics
// that adds endMarker, that one included.
func eventsUntilMarker(t *testing.T, what string, s nopacsv1connect.MonitorServiceWatchClientStream) []*v1.Event {
	t.Helper()
	var out []*v1.Event
	for {
		m, err := s.Receive()
		if err != nil {
			t.Fatalf("%s ended before the marker: %v", what, err)
		}
		e := m.GetEvent()
		if e == nil {
			continue
		}
		out = append(out, e)
		if slices.Contains(e.GetTopicsChanged().GetAdded(), endMarker) {
			return out
		}
	}
}

// topicsOn returns, for the changes of topics among evs, "level patient/
// study/series +names" of each, in order.
func topicsOn(evs []*v1.Event) []string {
	var out []string
	for _, e := range evs {
		if p := e.GetTopicsChanged(); p != nil {
			out = append(out, p.GetLevel().String()+" "+p.GetPatientLabel()+"/"+p.GetStudyLabel()+"/"+p.GetSeriesLabel()+" +"+strings.Join(p.GetAdded(), ","))
		}
	}
	return out
}

// asReceivedReceiver is the receiver of these tests that archives as
// received: the receptions through it are the ones a masked key's stream
// leaves out, while those of a receiver that de-identifies are carried.
const asReceivedReceiver = "scanner1"

// streamFacts sums up what a stream carried for the test: the patients its
// changes of topics name, how many events of the batch job, and of studies
// settled and of reception steps of receptions through the receiver that
// archives as received, it carried.
type streamFacts struct {
	topicPatients map[string]bool
	batchJob      int
	settled       int
	receptions    int
}

// factsOf returns the facts of evs, the batch job's id being job.
func factsOf(evs []*v1.Event, job string) streamFacts {
	f := streamFacts{topicPatients: map[string]bool{}}
	for _, e := range evs {
		switch {
		case e.GetTopicsChanged() != nil:
			f.topicPatients[e.GetTopicsChanged().GetPatientLabel()] = true
		case e.GetJobStep().GetJob() == job, e.GetJobProgress().GetJob() == job:
			f.batchJob++
		case e.GetStudySettled() != nil:
			if e.GetStudySettled().GetReceiver() == asReceivedReceiver {
				f.settled++
			}
		case e.GetReceptionStep() != nil:
			if e.GetReceptionStep().GetReceiver() == asReceivedReceiver {
				f.receptions++
			}
		case e.GetReceptionProgress() != nil:
			if e.GetReceptionProgress().GetReceiver() == asReceivedReceiver {
				f.receptions++
			}
		}
	}
	return f
}

// TestMaskedWatchCarriesOnlyWhatTheKeyMayRead guards Watch for a key that
// may see only de-identified data, on a tenant holding a series archived as
// received and one de-identified, of two patients, whose receptions came
// through a receiver that archives as received. After changes of topics on
// the series, the study and the patient archived as received and on the
// de-identified series, and a change of topics by search an unmasked key
// made: a masked key's stream, from a cursor before the receptions and
// from now alike, carries the changes of the de-identified row alone,
// none of the job's steps or progress, and no study settled or reception
// step; an unmasked reader's stream from the same cursor carries every one
// of them, as it did before.
func TestMaskedWatchCarriesOnlyWhatTheKeyMayRead(t *testing.T) {
	t.Parallel()
	f, a, raw, clean := mixedSeries(t)
	if raw.Patient == clean.Patient {
		t.Fatalf("both series are of the patient %s: the test needs two", raw.Patient)
	}
	writer, _ := f.key(f.onTenant("lab1", master.RoleWriter))
	maskedReader, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	maskedWriter, _ := f.maskedKey(f.onTenant("lab1", master.RoleWriter))
	first, err := f.lab1Feed(t).ReadEvents(ctx, "", nil, 1)
	if err != nil || len(first.Events) != 1 {
		t.Fatalf("lab1's first event: %v (%v)", first, err)
	}
	start := first.Events[0].Cursor

	sctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	maskedFrom := openLab1Watch(t, sctx, f.as(maskedReader), start)
	maskedNow := openLab1Watch(t, sctx, f.as(maskedReader), "")
	plainFrom := openLab1Watch(t, sctx, f.as(f.lab1Reader), start)

	rawSeries := &v1.TopicTarget{PatientLabel: raw.Patient, StudyLabel: raw.Study, SeriesLabel: raw.Series}
	cleanSeries := &v1.TopicTarget{PatientLabel: clean.Patient, StudyLabel: clean.Study, SeriesLabel: clean.Series}
	for _, target := range []*v1.TopicTarget{rawSeries, {PatientLabel: raw.Patient, StudyLabel: raw.Study}, {PatientLabel: raw.Patient}} {
		mustCall[*v1.AddTopicsResponse](t, "AddTopics on a row archived as received", addTopicsReq(target, "raw-topic")(f.as(writer)))
	}
	mustCall[*v1.AddTopicsResponse](t, "AddTopics on the de-identified series", addTopicsReq(cleanSeries, "clean-topic")(f.as(writer)))
	job := mustCall[*v1.ChangeTopicsBySearchResponse](t, "ChangeTopicsBySearch by an unmasked writer",
		call(f.as(writer).topics.ChangeTopicsBySearch, &v1.ChangeTopicsBySearchRequest{Tenant: "lab1", Level: v1.TopicLevel_TOPIC_LEVEL_SERIES,
			Add: []string{"batch-topic"}})).GetJob().GetId()
	runBatch(t, a.p, job, f.now())
	mustCall[*v1.AddTopicsResponse](t, "AddTopics by a masked writer", addTopicsReq(cleanSeries, endMarker)(f.as(maskedWriter)))

	series := v1.TopicLevel_TOPIC_LEVEL_SERIES.String()
	cleanName := series + " " + clean.Patient + "/" + clean.Study + "/" + clean.Series
	wantMasked := []string{cleanName + " +clean-topic", cleanName + " +batch-topic", cleanName + " +" + endMarker}
	for what, s := range map[string]nopacsv1connect.MonitorServiceWatchClientStream{
		"the masked stream from a cursor": maskedFrom, "the masked stream from now": maskedNow,
	} {
		evs := eventsUntilMarker(t, what, s)
		if got := topicsOn(evs); !slices.Equal(got, wantMasked) {
			t.Errorf("%s carries the changes of topics %v, want %v alone", what, got, wantMasked)
		}
		if facts := factsOf(evs, job); facts.batchJob != 0 || facts.settled != 0 || facts.receptions != 0 || facts.topicPatients[raw.Patient] {
			t.Errorf("%s carries %+v: events of the unmasked key's job, of receptions archived as received, or of the patient %s",
				what, facts, raw.Patient)
		}
	}

	evs := eventsUntilMarker(t, "the unmasked stream", plainFrom)
	got := topicsOn(evs)
	rawName := series + " " + raw.Patient + "/" + raw.Study + "/" + raw.Series
	for _, want := range []string{
		rawName + " +raw-topic", v1.TopicLevel_TOPIC_LEVEL_STUDY.String() + " " + raw.Patient + "/" + raw.Study + "/ +raw-topic",
		v1.TopicLevel_TOPIC_LEVEL_PATIENT.String() + " " + raw.Patient + "// +raw-topic", rawName + " +batch-topic",
		cleanName + " +clean-topic", cleanName + " +batch-topic", cleanName + " +" + endMarker,
	} {
		if !slices.Contains(got, want) {
			t.Errorf("the unmasked stream carries the changes of topics %v, want %q among them", got, want)
		}
	}
	if facts := factsOf(evs, job); facts.batchJob == 0 || facts.settled == 0 || facts.receptions == 0 {
		t.Errorf("the unmasked stream carries %+v, want the job's events, studies settled and reception steps", facts)
	}
}

// runBatch takes lab1's change of topics by search id to its end, as the
// server's runner does.
func runBatch(t *testing.T, p tenant.Pipeline, id string, now time.Time) {
	t.Helper()
	for range 100 {
		j, err := p.RunTopicsBatch(context.Background(), id, now)
		if err != nil {
			t.Fatalf("a step of the job %s: %v", id, err)
		}
		if j.Job.State.Ended() {
			return
		}
	}
	t.Fatalf("the job %s did not end in 100 steps", id)
}

// queuedJobs returns how many jobs lab1's status counts as queued, for the
// caller.
func queuedJobs(t *testing.T, c clients) int64 {
	t.Helper()
	res := mustCall[*v1.GetStatusResponse](t, "GetStatus", call(c.monitor.GetStatus, &v1.GetStatusRequest{Scope: tenantScope("lab1")}))
	for _, jc := range res.GetTenants()[0].GetCounts().GetJobsInProgress() {
		if jc.GetState() == v1.JobState_JOB_STATE_QUEUED {
			return jc.GetJobs()
		}
	}
	return 0
}

// TestMaskedStatusCountsOnlyJobsItMayRead guards GetStatus for a key that
// may see only de-identified data: a change of topics by search an
// unmasked key made, queued, is counted among the jobs in progress for an
// unmasked reader and not for the masked key, to which the job does not
// exist; a queued job the masked key made itself is counted for both.
func TestMaskedStatusCountsOnlyJobsItMayRead(t *testing.T) {
	t.Parallel()
	f, a, _, _ := mixedSeries(t)
	writer, _ := f.key(f.onTenant("lab1", master.RoleWriter))
	maskedWriter, _ := f.maskedKey(f.onTenant("lab1", master.RoleWriter))
	before := queuedJobs(t, f.as(f.lab1Reader))
	if masked := queuedJobs(t, f.as(maskedWriter)); masked != before {
		t.Fatalf("before any change by search, the masked key counts %d queued, the reader %d", masked, before)
	}
	change := func(as caller, name string) string {
		return mustCall[*v1.ChangeTopicsBySearchResponse](t, "ChangeTopicsBySearch",
			call(f.as(as).topics.ChangeTopicsBySearch, &v1.ChangeTopicsBySearchRequest{Tenant: "lab1", Level: v1.TopicLevel_TOPIC_LEVEL_SERIES,
				Add: []string{name}})).GetJob().GetId()
	}
	hidden := change(writer, "by-writer")
	if plain, masked := queuedJobs(t, f.as(f.lab1Reader)), queuedJobs(t, f.as(maskedWriter)); plain != before+1 || masked != before {
		t.Errorf("with the unmasked key's change queued, the reader counts %d queued and the masked key %d, want %d and %d",
			plain, masked, before+1, before)
	}
	runBatch(t, a.p, hidden, f.now())
	change(maskedWriter, "by-masked")
	if plain, masked := queuedJobs(t, f.as(f.lab1Reader)), queuedJobs(t, f.as(maskedWriter)); plain != before+1 || masked != before+1 {
		t.Errorf("with the masked key's own change queued, the reader counts %d queued and the masked key %d, want %d for both",
			plain, masked, before+1)
	}
}

// TestMaskedStatusWithholdsTheTotals guards the totals of what a tenant
// holds against a key that may see only de-identified data, on a tenant
// holding a series archived as received and one de-identified: while the
// tenant's mask is off, GetStatus answers that key the counts of the
// catalog, each storage's use and the quota's use as 0, each marked
// counts_withheld; GetTenant answers its quota so; and its stream carries
// a storage's space and the quota changed with their totals cleared and
// marked, as an unmasked reader's carries them whole. With the mask on, the
// masked key is answered them all.
func TestMaskedStatusWithholdsTheTotals(t *testing.T) {
	t.Parallel()
	f, _, _, clean := mixedSeries(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	maskedWriter, _ := f.maskedKey(f.onTenant("lab1", master.RoleWriter))
	status := func(as caller) *v1.TenantStatus {
		t.Helper()
		return mustCall[*v1.GetStatusResponse](t, "GetStatus", call(f.as(as).monitor.GetStatus, &v1.GetStatusRequest{Scope: tenantScope("lab1")})).GetTenants()[0]
	}
	quota := func(as caller) *v1.TenantQuota {
		t.Helper()
		return mustCall[*v1.GetTenantResponse](t, "GetTenant", call(f.as(as).tenants.GetTenant, &v1.GetTenantRequest{Name: "lab1"})).GetTenant().GetQuota()
	}
	// totals appends a storage's space and the quota changed, then a
	// change of topics the streams read until, and returns the two events
	// each stream carried.
	sctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cleanSeries := &v1.TopicTarget{PatientLabel: clean.Patient, StudyLabel: clean.Study, SeriesLabel: clean.Series}
	round := 0
	totals := func(as ...caller) [][2]*v1.Event {
		t.Helper()
		streams := make([]nopacsv1connect.MonitorServiceWatchClientStream, len(as))
		for i, c := range as {
			streams[i] = openLab1Watch(t, sctx, f.as(c), "")
		}
		free := int64(4096)
		f.appendTo(t, "lab1",
			&tenant.StorageSpaceChanged{Storage: "main", State: tenant.StorageNearlyFull, UsedBytes: 15016, FreeBytes: &free},
			&tenant.QuotaChanged{State: tenant.QuotaWarned, UsedBytes: 15016, UsedInstances: 3, BytesBound: 20000})
		round++
		mustCall[*v1.AddTopicsResponse](t, "AddTopics", addTopicsReq(cleanSeries, endMarker+strings.Repeat("x", round))(f.as(maskedWriter)))
		out := make([][2]*v1.Event, len(as))
		for i, s := range streams {
			for {
				m, err := s.Receive()
				if err != nil {
					t.Fatalf("stream %d ended before the marker: %v", i, err)
				}
				e := m.GetEvent()
				switch {
				case e.GetStorageSpace() != nil:
					out[i][0] = e
				case e.GetQuota() != nil:
					out[i][1] = e
				}
				if e.GetTopicsChanged() != nil && len(e.GetTopicsChanged().GetAdded()) > 0 && strings.HasPrefix(e.GetTopicsChanged().GetAdded()[0], endMarker) {
					break
				}
			}
			_ = s.Close()
		}
		return out
	}
	given := func(who string, ts *v1.TenantStatus, q *v1.TenantQuota, evs [2]*v1.Event) {
		t.Helper()
		n := ts.GetCounts()
		if ts.GetCountsWithheld() || n.GetCountsWithheld() || n.GetPatients() == 0 || n.GetStudies() == 0 || n.GetSeries() == 0 || n.GetInstances() == 0 {
			t.Errorf("%s is answered the counts %v", who, n)
		}
		if len(ts.GetStorages()) == 0 {
			t.Fatalf("%s is answered no storage", who)
		}
		for _, s := range ts.GetStorages() {
			if s.GetCountsWithheld() || s.GetUsedBytes() == 0 {
				t.Errorf("%s is answered the storage %v", who, s)
			}
		}
		if q := ts.GetQuota(); q.GetCountsWithheld() || q.GetUsedBytes() == 0 || q.GetUsedInstances() == 0 {
			t.Errorf("%s is answered the quota %v", who, q)
		}
		if q.GetCountsWithheld() || q.GetUsedBytes() == 0 || q.GetUsedInstances() == 0 {
			t.Errorf("%s is answered by GetTenant the quota %v", who, q)
		}
		if sp := evs[0].GetStorageSpace(); sp.GetCountsWithheld() || sp.GetUsedBytes() != 15016 || sp.GetFreeBytes() != 4096 {
			t.Errorf("%s is carried the storage's space %v", who, sp)
		}
		if qc := evs[1].GetQuota(); qc.GetCountsWithheld() || qc.GetUsedBytes() != 15016 || qc.GetUsedInstances() != 3 {
			t.Errorf("%s is carried the quota changed %v", who, qc)
		}
	}
	evs := totals(f.lab1Reader, masked)
	given("a plain reader", status(f.lab1Reader), quota(f.lab1Reader), evs[0])
	ts := status(masked)
	if !ts.GetCountsWithheld() {
		t.Errorf("with the mask off, a masked key's status is not marked counts_withheld")
	}
	if n := ts.GetCounts(); !n.GetCountsWithheld() || n.GetPatients() != 0 || n.GetStudies() != 0 || n.GetSeries() != 0 || n.GetInstances() != 0 {
		t.Errorf("with the mask off, a masked key is answered the counts %v", n)
	}
	for _, s := range ts.GetStorages() {
		if !s.GetCountsWithheld() || s.GetUsedBytes() != 0 || s.FreeBytes != nil || s.GetCoverage() != nil {
			t.Errorf("with the mask off, a masked key is answered the storage %v", s)
		}
	}
	if q := ts.GetQuota(); !q.GetCountsWithheld() || q.GetUsedBytes() != 0 || q.GetUsedInstances() != 0 || q.GetPurgeBytes() != 0 {
		t.Errorf("with the mask off, a masked key is answered the quota %v", q)
	}
	if q := quota(masked); !q.GetCountsWithheld() || q.GetUsedBytes() != 0 || q.GetUsedInstances() != 0 || q.GetBytesBound() != ts.GetQuota().GetBytesBound() {
		t.Errorf("with the mask off, a masked key is answered by GetTenant the quota %v", q)
	}
	if sp := evs[1][0].GetStorageSpace(); !sp.GetCountsWithheld() || sp.GetUsedBytes() != 0 || sp.FreeBytes != nil ||
		sp.GetState() != v1.StorageSpaceState_STORAGE_SPACE_STATE_NEARLY_FULL {
		t.Errorf("with the mask off, a masked key is carried the storage's space %v, want its state alone", sp)
	}
	if qc := evs[1][1].GetQuota(); !qc.GetCountsWithheld() || qc.GetUsedBytes() != 0 || qc.GetUsedInstances() != 0 || qc.GetBytesBound() != 20000 {
		t.Errorf("with the mask off, a masked key is carried the quota changed %v, want its state and bounds alone", qc)
	}
	f.setSetting(tenantScope("lab1"), settings.Mask, settings.MaskOn)
	given("with the mask on, a masked key", status(masked), quota(masked), totals(masked)[0])
}
