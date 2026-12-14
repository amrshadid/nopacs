// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// followRig is a fake API server with tenant lab1 and a client of it.
func followRig(t *testing.T) (*fakeserver.Server, *client.Client) {
	t.Helper()
	fake := fakeserver.New()
	fake.AddTenant(&v1.Tenant{Name: "lab1", DatabaseType: v1.DatabaseType_DATABASE_TYPE_SQLITE, State: v1.TenantState_TENANT_STATE_READY})
	dir := fake.ServeUnix(t)
	cl, err := client.New(client.Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cl.Close)
	return fake, cl
}

// TestFollowMatchesReceptionsByStudyAndNamesHeldFiles guards the follow at
// a receiver that archives as received: only the receptions of the
// upload's studies since it began are taken (another study's, and an
// older one of the same study, are not), the follow ends once each has
// ended, and a held file is named by its path on this machine with the
// command that shows it and the next step.
func TestFollowMatchesReceptionsByStudyAndNamesHeldFiles(t *testing.T) {
	fake, cl := followRig(t)
	since := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *timestamppb.Timestamp { return timestamppb.New(since.Add(d)) }
	done := v1.ReceptionStep_RECEPTION_STEP_DONE
	fake.AddReception("lab1", &v1.Reception{Id: "rc-old", Receiver: "web", StudyInstanceUid: ctSmallStudy, Step: done, StartTime: at(-time.Hour)})
	fake.AddReception("lab1", &v1.Reception{Id: "rc-other", Receiver: "web", StudyInstanceUid: "1.2.3.4", Step: done, StartTime: at(time.Second)})
	fake.AddReception("lab1", &v1.Reception{Id: "rc-ct", Receiver: "web", StudyInstanceUid: ctSmallStudy, Step: done, StartTime: at(2 * time.Second),
		PatientLabel: "pat-a", StudyLabel: "stu-1", Counts: &v1.ReceptionCounts{FilesReceived: 2, FilesArchived: 1, FilesQuarantined: 1}})
	fake.AddQuarantined("lab1", &v1.QuarantinedFile{Id: "q-1", Reception: "rc-ct", Receiver: "web", SopInstanceUid: "1.2.9",
		Reason: v1.QuarantineReason_QUARANTINE_REASON_DIFFERENT_FILE, State: v1.QuarantineState_QUARANTINE_STATE_HELD, ContentKept: true}, "{}")

	var updates int
	f, err := Follow(t.Context(), cl, FollowOptions{Tenant: "lab1", Receiver: Receiver{Name: "web"}, Since: since,
		Studies: []string{ctSmallStudy}, MatchUID: true, Paths: map[string]string{"1.2.9": "/data/b.dcm"},
		OnUpdate: func([]Reception) { updates++ }})
	if err != nil {
		t.Fatal(err)
	}
	if f.TimedOut || len(f.Receptions) != 1 || f.Receptions[0].ID != "rc-ct" || updates != 1 {
		t.Fatalf("followed %+v after %d readings", f, updates)
	}
	r := f.Receptions[0]
	if r.Archived != 1 || r.Quarantined != 1 || r.PatientLabel != "pat-a" || r.StudyLabel != "stu-1" {
		t.Errorf("reception %+v", r)
	}
	if len(r.Held) != 1 {
		t.Fatalf("held %+v", r.Held)
	}
	h := r.Held[0]
	if h.Path != "/data/b.dcm" || h.Show != "nopacs quarantine show lab1 q-1" || h.Words != "different file" || !strings.Contains(h.Next, "nopacs quarantine") {
		t.Errorf("held file %+v", h)
	}
}

// TestFollowGivesUpOnAReceptionStillBeingHandled guards the follow's
// bound: a reception that does not end within the timeout is reported as
// it stands, with TimedOut, so the report says it is still being handled
// rather than waiting for ever.
func TestFollowGivesUpOnAReceptionStillBeingHandled(t *testing.T) {
	fake, cl := followRig(t)
	since := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	fake.AddReception("lab1", &v1.Reception{Id: "rc-1", Receiver: "web", StudyInstanceUid: "2.25.1",
		Step: v1.ReceptionStep_RECEPTION_STEP_RECEIVING, StartTime: timestamppb.New(since.Add(time.Second))})
	w := &waits{}
	o := FollowOptions{Tenant: "lab1", Receiver: Receiver{Name: "web"}, Since: since, Studies: []string{ctSmallStudy},
		Timeout: time.Nanosecond}
	o.test.wait = w.wait
	f, err := Follow(t.Context(), cl, o)
	if err != nil {
		t.Fatal(err)
	}
	if !f.TimedOut || len(f.Receptions) != 1 || f.Receptions[0].Ended || f.Receptions[0].Step != "receiving" {
		t.Fatalf("followed %+v", f)
	}
	// At a receiver that de-identifies the reception's UID is remapped,
	// and it is taken by its time alone.
	if f.Receptions[0].StudyUID != "2.25.1" {
		t.Errorf("the reception taken by its time: %+v", f.Receptions[0])
	}
}

// TestFollowUntilFoundEndsOnceEachStudyHasAReception guards the glance an
// assistant's upload takes: it reads again while no reception is listed yet
// (the server opens one a moment after answering), and ends as soon as each
// study has one, still receiving, without waiting for it to settle or for
// its timeout.
func TestFollowUntilFoundEndsOnceEachStudyHasAReception(t *testing.T) {
	fake, cl := followRig(t)
	since := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	o := FollowOptions{Tenant: "lab1", Receiver: Receiver{Name: "web"}, Since: since, Studies: []string{ctSmallStudy},
		Timeout: time.Hour, UntilFound: true}
	waited := 0
	o.test.wait = func(ctx context.Context, _ time.Duration) error {
		waited++
		fake.AddReception("lab1", &v1.Reception{Id: "rc-1", Receiver: "web", StudyInstanceUid: "2.25.1",
			Step: v1.ReceptionStep_RECEPTION_STEP_RECEIVING, StartTime: timestamppb.New(since.Add(time.Second))})
		return ctx.Err()
	}
	f, err := Follow(t.Context(), cl, o)
	if err != nil {
		t.Fatal(err)
	}
	if waited != 1 || f.TimedOut || len(f.Receptions) != 1 || f.Receptions[0].ID != "rc-1" || f.Receptions[0].Ended {
		t.Fatalf("after %d waits, followed %+v; want the one reception, still receiving, after one wait", waited, f)
	}
}

// TestFollowTakesOnlyItsKeysReceptionsAndThoseStillOpen guards the follow
// at a receiver that de-identifies, where UIDs cannot match: a reception
// another key's upload made at the same time is never taken; a reception
// of the key that started before Since (a study sent again within the
// quiet period, an earlier run cut part way) is found while in progress,
// and read again by its id once it has ended and left both lists.
func TestFollowTakesOnlyItsKeysReceptionsAndThoseStillOpen(t *testing.T) {
	fake, cl := followRig(t)
	since := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *timestamppb.Timestamp { return timestamppb.New(since.Add(d)) }
	done, receiving := v1.ReceptionStep_RECEPTION_STEP_DONE, v1.ReceptionStep_RECEPTION_STEP_RECEIVING
	rejoined := &v1.Reception{Id: "rc-rejoined", Receiver: "web", StudyInstanceUid: "2.25.7", Step: receiving, StartTime: at(-time.Minute), KeyIds: []string{"other", "mine"}}
	fake.AddReception("lab1", rejoined)
	fake.AddReception("lab1", &v1.Reception{Id: "rc-theirs", Receiver: "web", StudyInstanceUid: "2.25.8", Step: done, StartTime: at(time.Second), KeyIds: []string{"other"}})
	fake.AddReception("lab1", &v1.Reception{Id: "rc-mine", Receiver: "web", StudyInstanceUid: "2.25.9", Step: done, StartTime: at(2 * time.Second), KeyIds: []string{"mine"}})
	readings := 0
	o := FollowOptions{Tenant: "lab1", Receiver: Receiver{Name: "web"}, Since: since, KeyID: "mine", Studies: []string{ctSmallStudy, "1.2.3"}, Timeout: 2 * time.Second,
		OnUpdate: func([]Reception) { readings++ }}
	o.test.wait = func(ctx context.Context, _ time.Duration) error {
		ended := &v1.Reception{Id: rejoined.GetId(), Receiver: "web", StudyInstanceUid: "2.25.7", Step: done, StartTime: rejoined.GetStartTime(), KeyIds: rejoined.GetKeyIds()}
		fake.AddReception("lab1", ended)
		return ctx.Err()
	}
	f, err := Follow(t.Context(), cl, o)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range f.Receptions {
		ids = append(ids, r.ID+"="+r.Step)
	}
	if got, want := strings.Join(ids, " "), "rc-rejoined=done rc-mine=done"; f.TimedOut || got != want || readings != 2 {
		t.Fatalf("followed %s (timed out %v) after %d readings, want %s", got, f.TimedOut, readings, want)
	}
}

// TestFollowReadsEveryOwnReceptionPastAThousand guards a large upload at a
// busy receiver: 1100 receptions of the key and 600 newer ones of another
// key are all within the window, and the follow takes every one of its
// own, the server filtering by key and the pages read until none is left,
// rather than stopping at a fixed number of pages and timing out.
func TestFollowReadsEveryOwnReceptionPastAThousand(t *testing.T) {
	fake, cl := followRig(t)
	since := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	done := v1.ReceptionStep_RECEPTION_STEP_DONE
	var studies []string
	for i := range 1100 {
		studies = append(studies, fmt.Sprintf("2.25.%d", 1000+i))
		fake.AddReception("lab1", &v1.Reception{Id: fmt.Sprintf("rc-mine-%04d", i), Receiver: "web", StudyInstanceUid: "2.25.9" + strconv.Itoa(i),
			Step: done, StartTime: timestamppb.New(since.Add(time.Duration(i) * time.Millisecond)), KeyIds: []string{"mine"}})
	}
	for i := range 600 {
		fake.AddReception("lab1", &v1.Reception{Id: fmt.Sprintf("rc-theirs-%04d", i), Receiver: "web", StudyInstanceUid: "2.25.8" + strconv.Itoa(i),
			Step: done, StartTime: timestamppb.New(since.Add(time.Hour + time.Duration(i)*time.Millisecond)), KeyIds: []string{"other"}})
	}
	o := FollowOptions{Tenant: "lab1", Receiver: Receiver{Name: "web"}, Since: since, KeyID: "mine", Studies: studies, Timeout: time.Second}
	o.test.wait = (&waits{}).wait
	f, err := Follow(t.Context(), cl, o)
	if err != nil {
		t.Fatal(err)
	}
	if f.TimedOut || len(f.Receptions) != 1100 {
		t.Fatalf("receptions taken %d of 1100, timed out %v", len(f.Receptions), f.TimedOut)
	}
}
