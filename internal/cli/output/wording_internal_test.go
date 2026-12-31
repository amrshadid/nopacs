// SPDX-License-Identifier: Apache-2.0

package output

import (
	"testing"
	"time"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestAResidualValueIsWordedWithItsArticle guards the sentence a person reads
// on a held file: it once said "found a identifier".
func TestAResidualValueIsWordedWithItsArticle(t *testing.T) {
	for word, want := range map[string]string{"identifier": "an identifier", "name": "a name", "uid": "a uid", "": "a "} {
		if got := withArticle(word); got != want {
			t.Errorf("withArticle(%q) = %q, want %q", word, got, want)
		}
	}
}

// TestANearlyFullReceiverNamesTheSetting guards that a receiver closed for
// want of space says which setting decides it: a disk with many gigabytes
// left counts as full by the share storage.reserve keeps free.
func TestANearlyFullReceiverNamesTheSetting(t *testing.T) {
	got := ReceiverHealth(&v1.ReceiverHealth{State: v1.ReceiverState_RECEIVER_STATE_DOWN,
		DownReason: v1.ReceiverDownReason_RECEIVER_DOWN_REASON_NEARLY_FULL, Detail: "the incoming area is nearly full"})
	if want := "down (nearly full: the incoming area is nearly full; less is free than the setting storage.reserve keeps)"; got != want {
		t.Errorf("ReceiverHealth = %q, want %q", got, want)
	}
}

// TestEveryEventIsDescribed guards that "tenant watch" and the program word
// every event the contract has: a change of topics was once shown as an event
// this command does not describe.
func TestEveryEventIsDescribed(t *testing.T) {
	fields := (&v1.Event{}).ProtoReflect().Descriptor().Oneofs().ByName("payload").Fields()
	if fields.Len() < 10 {
		t.Fatalf("found %d kinds of event, want at least 10", fields.Len())
	}
	for i := range fields.Len() {
		e := &v1.Event{}
		f := fields.Get(i)
		e.ProtoReflect().Set(f, protoreflect.ValueOfMessage(e.ProtoReflect().NewField(f).Message()))
		if EventSummary(e) == "" {
			t.Errorf("the event %s has no words", f.Name())
		}
	}
	got := EventSummary(&v1.Event{Payload: &v1.Event_TopicsChanged{TopicsChanged: &v1.TopicsChanged{PatientLabel: "pat-1", StudyLabel: "stu-1",
		Added: []string{"trial"}, Removed: []string{"old"}}}})
	if want := "topics of pat-1/stu-1, added: trial, removed: old"; got != want {
		t.Errorf("a change of topics = %q, want %q", got, want)
	}
	for _, c := range []struct {
		event *v1.Event
		want  string
	}{
		{&v1.Event{Payload: &v1.Event_SenderAllowIdentified{SenderAllowIdentified: &v1.SenderAllowIdentifiedChanged{Sender: "pacs", AllowIdentified: true}}},
			"sender allow identified: sender pacs, allow identified yes"},
		// What was cleared must never read as still set.
		{&v1.Event{Payload: &v1.Event_SenderAllowIdentified{SenderAllowIdentified: &v1.SenderAllowIdentifiedChanged{Sender: "pacs"}}},
			"sender allow identified: sender pacs, allow identified no"},
		{&v1.Event{Payload: &v1.Event_StudyLinkRevoked{StudyLinkRevoked: &v1.StudyLinkChanged{LinkId: "l1"}}},
			"study link revoked: link id l1"},
		{&v1.Event{Payload: &v1.Event_ReplicaBehind{ReplicaBehind: &v1.ReplicaBehind{Replica: "r", Primary: "m", Lag: durationpb.New(time.Hour), SeriesBehind: 2}}},
			"replica behind: replica r, primary m, lag " + Span(time.Hour) + ", series behind 2, recovered no"},
		// Counts the server left out are said so, not drawn as none.
		{&v1.Event{Payload: &v1.Event_ReplicaBehind{ReplicaBehind: &v1.ReplicaBehind{Replica: "r", Primary: "m", Lag: durationpb.New(time.Hour), CountsWithheld: true}}},
			"replica behind: replica r, primary m, lag " + Span(time.Hour) + ", recovered no, counts withheld"},
		{&v1.Event{Payload: &v1.Event_StorageSpace{StorageSpace: &v1.StorageSpaceChanged{Storage: "main",
			State: v1.StorageSpaceState_STORAGE_SPACE_STATE_NEARLY_FULL, CountsWithheld: true}}},
			"storage main is nearly full: its use withheld"},
		{&v1.Event{Payload: &v1.Event_JobProgress{JobProgress: &v1.JobProgressed{Job: "j1", Counts: &v1.JobCounts{Listed: true, CountsWithheld: true}}}},
			"job j1: counts withheld"},
		// A caller turned away at a port that receivers share names no receiver.
		{&v1.Event{Payload: &v1.Event_AssociationFailed{AssociationFailed: &v1.AssociationFailed{Port: 11112, Count: 3,
			Failure: v1.AssociationFailure_ASSOCIATION_FAILURE_CALLED_AE_TITLE_NOT_RECOGNIZED}}},
			"port 11112, for none of the receivers that share it, refused 3 association(s): called ae title not recognized"},
	} {
		if got := EventSummary(c.event); got != c.want {
			t.Errorf("the line = %q, want %q", got, c.want)
		}
	}
}
