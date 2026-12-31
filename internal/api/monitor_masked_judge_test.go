// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"fmt"
	"maps"
	"testing"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// seenStore is a tenant's store that answers which rows a masked key sees
// and which jobs there are, each read failing while its error is set.
type seenStore struct {
	tenant.Pipeline
	seen                     map[string]bool
	masked                   map[string]bool // the changes of topics by search, by who made them
	seenErr, jobErr, partErr error
	most                     int // the most ids one read named
}

func (s *seenStore) SeenByMasked(_ context.Context, ids []string) (map[string]bool, error) {
	s.most = max(s.most, len(ids))
	if s.seenErr != nil {
		return nil, s.seenErr
	}
	out := map[string]bool{}
	for _, id := range ids {
		if s.seen[id] {
			out[id] = true
		}
	}
	return out, tenant.ValidateSeenIDs(ids)
}

func (s *seenStore) Job(_ context.Context, id string) (tenant.Job, error) {
	return tenant.Job{ID: id, Kind: tenant.JobTopicsBatch}, s.jobErr
}

func (s *seenStore) TopicsBatchJob(_ context.Context, id string) (tenant.TopicsBatchJob, error) {
	return tenant.TopicsBatchJob{Masked: s.masked[id]}, s.partErr
}

// maskedJudge returns the judge of a stream a masked reader of lab1 opens.
func maskedJudge(t *testing.T) func(st tenant.Store, payloads ...tenant.EventPayload) []bool {
	t.Helper()
	f := newFixture(t)
	key, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	d, err := f.access.Check(ctx, access.APIKey(key.key), access.OnTenant("lab1", master.RoleReader), access.Request{Method: "/test/Watch", RemoteAddress: "192.0.2.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	judge := api.JudgeMasked(f.handlers, d)
	return func(st tenant.Store, payloads ...tenant.EventPayload) []bool {
		evs := make([]tenant.Event, len(payloads))
		for i, p := range payloads {
			evs[i] = tenant.Event{Cursor: fmt.Sprint("c", i), Type: p.EventType(), Payload: p}
		}
		kept := judge(ctx, "lab1", st, evs)
		out := make([]bool, len(evs))
		for i, e := range evs {
			out[i] = kept[e.Cursor]
		}
		return out
	}
}

// preparedEvent returns the payload of an event of type e of a prepared study,
// as a store reads it back.
func preparedEvent(t *testing.T, e tenant.EventType, pat, stu string, cause tenant.PreparedCause) tenant.EventPayload {
	t.Helper()
	rec, err := tenant.NewPreparedStudyEvent(e, tenant.PreparedStudy{ID: stu, PatientID: pat, PatientLabel: "p", Label: "s",
		Source: tenant.PreparedByAPI, Expires: t0}, cause, t0)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := tenant.DecodeEvent(rec.Type(), rec.Payload())
	if !ok || p == nil || p.EventType() != e {
		t.Fatalf("the event %s reads back as %+v (%v)", e, p, ok)
	}
	return p
}

// TestMaskedStreamJudgesEveryRowAnEventNames guards the judge of a masked
// key's stream for every kind of event that names rows: carried while the
// key sees all of them, hidden once it does not see one (archived as
// received, or no longer held), each of a move's study and two patients
// among them; a reception's labels that the catalog holds no row of are hidden,
// the study's under a patient the key sees included; and a page whose events
// name more rows than one read takes is judged in several.
func TestMaskedStreamJudgesEveryRowAnEventNames(t *testing.T) {
	t.Parallel()
	judge := maskedJudge(t)
	pat, to, stu, ser := tenant.NewPatientID(), tenant.NewPatientID(), tenant.NewStudyID(), tenant.NewSeriesID()
	mpps := tenant.MPPSEvent{PatientLabel: "p", StudyLabel: "s", PatientID: pat, StudyID: stu}
	for _, tt := range []struct {
		name string
		p    tenant.EventPayload
		rows []string
	}{
		{"topics_changed", &tenant.TopicsChanged{Level: tenant.TopicSeries, PatientLabel: "p", StudyLabel: "s", SeriesLabel: "t", PatientID: pat, StudyID: stu, SeriesID: ser}, []string{ser}},
		{"frames_added", &tenant.FramesAdded{PatientLabel: "p", StudyLabel: "s", SeriesLabel: "t", PatientID: pat, StudyID: stu, SeriesID: ser}, []string{ser}},
		{"scrub_finding", &tenant.ScrubFindingChanged{PatientLabel: "p", StudyLabel: "s", SeriesLabel: "t", PatientID: pat, StudyID: stu, SeriesID: ser}, []string{ser}},
		{"catalog_changed of a study", &tenant.CatalogChanged{Kind: record.KindRelabel, PatientLabel: "p", StudyLabel: "s", PatientID: pat, StudyID: stu}, []string{stu}},
		{"catalog_changed of a patient", &tenant.CatalogChanged{Kind: record.KindDelete, PatientLabel: "p", PatientID: pat}, []string{pat}},
		{"study_moved", &tenant.StudyMoved{FromPatient: "p", ToPatient: "q", StudyLabel: "s", FromPatientID: pat, ToPatientID: to, StudyID: stu}, []string{pat, to, stu}},
		{"patient_merged", &tenant.PatientMerged{FromPatient: "p", ToPatient: "q", FromPatientID: pat, ToPatientID: to}, []string{pat, to}},
		{"retention_due", &tenant.RetentionDue{PatientLabel: "p", StudyLabel: "s", PatientID: pat, StudyID: stu}, []string{stu}},
		{"study_completed", &tenant.StudyCompleted{PatientLabel: "p", StudyLabel: "s", PatientID: pat, StudyID: stu}, []string{stu}},
		{"study_filled", preparedEvent(t, tenant.EventStudyFilled, pat, stu, ""), []string{stu}},
		{"mpps_completed", &tenant.MPPSCompletedEvent{MPPSEvent: mpps}, []string{stu}},
		{"reception_step", &tenant.ReceptionStepReached{Receiver: "a", Deidentified: true, PatientLabel: "p", StudyLabel: "s", PatientID: pat, StudyID: stu}, []string{stu}},
		{"reception_step before its study is named", &tenant.ReceptionStepReached{Receiver: "a", Deidentified: true}, nil},
		{"study_settled", &tenant.StudySettled{Receiver: "a", Deidentified: true, PatientLabel: "p", StudyLabel: "s", PatientID: pat, StudyID: stu}, []string{stu}},
	} {
		all := map[string]bool{pat: true, to: true, stu: true, ser: true}
		if got := judge(&seenStore{seen: all}, tt.p); !got[0] {
			t.Errorf("%s of rows the key sees is hidden", tt.name)
		}
		for _, row := range tt.rows {
			less := maps.Clone(all)
			delete(less, row)
			if got := judge(&seenStore{seen: less}, tt.p); got[0] {
				t.Errorf("%s is carried although the key does not see its row %s", tt.name, row)
			}
		}
	}
	for name, p := range map[string]tenant.EventPayload{
		"reception_step of labels the catalog does not hold": &tenant.ReceptionStepReached{Receiver: "a", Deidentified: true, PatientLabel: "p", StudyLabel: "s"},
		"reception_step of a study a patient does not hold":  &tenant.ReceptionStepReached{Receiver: "a", Deidentified: true, PatientLabel: "p", StudyLabel: "s", PatientID: pat},
		"study_settled of labels the catalog does not hold":  &tenant.StudySettled{Receiver: "a", Deidentified: true, PatientLabel: "p", StudyLabel: "s"},
	} {
		if got := judge(&seenStore{seen: map[string]bool{pat: true}}, p); got[0] {
			t.Errorf("%s is carried, and nothing says how it was archived", name)
		}
	}
	many, seen := make([]tenant.EventPayload, tenant.MaxEventPage), map[string]bool{}
	for i := range many {
		m := &tenant.StudyMoved{FromPatientID: tenant.NewPatientID(), ToPatientID: tenant.NewPatientID(), StudyID: tenant.NewStudyID()}
		seen[m.FromPatientID], seen[m.ToPatientID], seen[m.StudyID] = true, true, true
		many[i] = m
	}
	st := &seenStore{seen: seen}
	for i, k := range judge(st, many...) {
		if !k {
			t.Fatalf("the move %d of a page of %d is hidden", i, len(many))
		}
	}
	if st.most > tenant.MaxSeenIDs {
		t.Errorf("one read named %d rows, above the %d it takes", st.most, tenant.MaxSeenIDs)
	}
}

// TestMaskedStreamReadsAgainAfterAFailedRead guards a masked key's stream
// against a database error that passes: an event whose rows, whose job or
// whose job's own part could not be read is left out, and the next event of
// the same row or job, once the database answers, is carried; a job found
// hidden stays so without another read.
func TestMaskedStreamReadsAgainAfterAFailedRead(t *testing.T) {
	t.Parallel()
	judge := maskedJudge(t)
	failed := noAnswer("the tenant's database")
	stu := tenant.NewStudyID()
	st := &seenStore{seen: map[string]bool{stu: true}, masked: map[string]bool{"own": true, "part": true}}
	due := &tenant.RetentionDue{PatientLabel: "p", StudyLabel: "s", StudyID: stu}
	for _, tt := range []struct {
		name string
		p    tenant.EventPayload
		err  *error
	}{
		{"the rows", due, &st.seenErr},
		{"the job", &tenant.JobStepReached{Job: "own"}, &st.jobErr},
		{"the job's own part", &tenant.JobProgressed{Job: "part"}, &st.partErr},
	} {
		*tt.err = failed
		if judge(st, tt.p)[0] {
			t.Errorf("an event is carried although %s could not be read", tt.name)
		}
		*tt.err = nil
		if !judge(st, tt.p)[0] {
			t.Errorf("the next event is hidden although %s can be read again", tt.name)
		}
	}
	if judge(st, &tenant.JobStepReached{Job: "theirs"})[0] {
		t.Error("a step of an unmasked key's change by search is carried")
	}
	st.jobErr = failed
	if got := judge(st, &tenant.JobStepReached{Job: "theirs"}, &tenant.JobStepReached{Job: "own"}); got[0] || !got[1] {
		t.Errorf("with the database gone the jobs already judged are carried %v, want false and true", got)
	}
}
