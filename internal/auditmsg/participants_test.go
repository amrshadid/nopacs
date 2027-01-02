// SPDX-License-Identifier: Apache-2.0

package auditmsg

import (
	"encoding/xml"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// objects is the part of a message the participant tests read.
type objects struct {
	Participants []struct {
		UserID      string `xml:"UserID,attr"`
		Requestor   string `xml:"UserIsRequestor,attr"`
		AccessPoint string `xml:"NetworkAccessPointID,attr"`
		Roles       []struct {
			Code string `xml:"csd-code,attr"`
		} `xml:"RoleIDCode"`
	} `xml:"ActiveParticipant"`
	Objects []struct {
		ID       string `xml:"ParticipantObjectID,attr"`
		TypeCode string `xml:"ParticipantObjectTypeCode,attr"`
		Role     string `xml:"ParticipantObjectTypeCodeRole,attr"`
		IDType   struct {
			Code string `xml:"csd-code,attr"`
		} `xml:"ParticipantObjectIDTypeCode"`
	} `xml:"ParticipantObjectIdentification"`
}

// read converts an entry and reads its participants.
func read(t *testing.T, e *v1.AuditEntry) objects {
	t.Helper()
	var o objects
	if err := xml.Unmarshal(convert(t, New(Options{InstallationID: "inst-1", Resolver: testResolver}), e), &o); err != nil {
		t.Fatal(err)
	}
	return o
}

// TestAMoveNamesTheTitleItCalledUnder guards the source of a C-MOVE's
// message: the title its destination was called under when that was the one
// the requestor called (PS3.15 A.5.2), and none when the sender's own was
// used, which the entry does not name.
func TestAMoveNamesTheTitleItCalledUnder(t *testing.T) {
	for as, want := range map[string]string{"ARCHIVE2": ` AlternativeUserID="AETITLES=ARCHIVE2"`, "": ""} {
		kv := []string{"destination", "peer1", "job", "j1"}
		if as != "" {
			kv = append(kv, "calling_as", as)
		}
		out := string(convert(t, New(Options{InstallationID: "inst-1", Resolver: testResolver}), entry("dimse.CMove", object("recv"), dicomCaller("VIEWER"), detail(kv...))))
		if !strings.Contains(out, `<ActiveParticipant UserID="inst-1"`+want+` UserName=`) {
			t.Errorf("calling as %q: the source is not written with %q: %s", as, want, out)
		}
	}
}

// TestADimseRetrieveNamesEachStudy guards PS3.15 A.5.3.7 for a C-MOVE and a
// C-GET: the message names every study the retrieve planned as a Study
// participant (its archived UID when it resolves, its label otherwise) and
// each patient once, besides the job.
func TestADimseRetrieveNamesEachStudy(t *testing.T) {
	for _, op := range []string{"dimse.CMove", "dimse.CGet"} {
		o := read(t, entry(op, object("recv"), dicomCaller("VIEWER"), detail("job", "j1", "instances", "5", "sent", "5",
			"studies", "pat-1/st-1,pat-1/st-2,pat-2/st-3", "studies_total", "3")))
		var studies, patients []string
		for _, ob := range o.Objects {
			switch {
			case ob.TypeCode == "2" && ob.Role == "3" && (ob.IDType.Code == "110180" || ob.IDType.Code == "study-label"):
				studies = append(studies, ob.ID)
			case ob.TypeCode == "1" && ob.Role == "1":
				patients = append(patients, ob.ID)
			}
		}
		if got := strings.Join(studies, "|"); got != "1.2.826.0.1.3680043.8.498.1|pat-1/st-2|pat-2/st-3" {
			t.Errorf("%s: studies %q", op, got)
		}
		if got := strings.Join(patients, "|"); got != "pat-1|pat-2" {
			t.Errorf("%s: patients %q", op, got)
		}
	}
}

// TestAStowRequestNamesItsAddress guards the source of a STOW-RS request's
// message (PS3.15 A.5.3.7, ITI TF-2 3.20): the key that sent it, as the
// requestor, with the network address the request came from.
func TestAStowRequestNamesItsAddress(t *testing.T) {
	o := read(t, entry(routeStore, detail("resource", "studies", "receiver", "web", "stored", "2", "refused", "0")))
	found := false
	for _, p := range o.Participants {
		if p.UserID == "K1234567890a" && p.Requestor == "true" && p.AccessPoint == "192.0.2.10" && len(p.Roles) == 1 && p.Roles[0].Code == "110153" {
			found = true
		}
	}
	if !found {
		t.Errorf("no source participant with the key and its address: %+v", o.Participants)
	}
}

// TestEveryJobKindHasItsMessage guards the message chosen by a job's kind:
// every kind a CreateJob request can name is listed here with the message it
// maps to or with none, so a kind added to the contract fails this test
// until its message is chosen.
func TestEveryJobKindHasItsMessage(t *testing.T) {
	// The kind each oneof member records in the entry's detail "kind", and
	// the event it becomes ("" for none).
	want := map[string]struct{ kind, event string }{
		"send":       {"send", "110102"},
		"send_batch": {"send_batch", "110102"},
		"import_job": {"import", "110107"},
		"deid":       {"deid", ""},
		"scrub":      {"scrub", ""},
		"rebuild":    {"rebuild", ""},
	}
	oneof := (&v1.CreateJobRequest{}).ProtoReflect().Descriptor().Oneofs().ByName("kind")
	if oneof == nil {
		t.Fatal("CreateJobRequest has no oneof kind")
	}
	for i := range oneof.Fields().Len() {
		name := string(oneof.Fields().Get(i).Name())
		w, ok := want[name]
		if !ok {
			t.Errorf("the job kind %s has no message chosen here", name)
			continue
		}
		e := entry("/nopacs.v1.JobService/CreateJob", detail("kind", w.kind, "target", "pat-1/st-1", "sender", "peer1"))
		out, mapped, err := New(Options{InstallationID: "inst-1", Resolver: testResolver}).Convert(e, 1, "")
		if err != nil {
			t.Fatal(err)
		}
		if w.event == "" {
			if mapped {
				t.Errorf("%s: mapped, want no message: %s", name, out)
			}
			continue
		}
		var p parsed
		if !mapped || xml.Unmarshal(out, &p) != nil || p.Event.ID.Code != w.event {
			t.Errorf("%s: event %q (mapped %v), want %s", name, p.Event.ID.Code, mapped, w.event)
		}
	}
	if oneof.Fields().Len() != len(want) {
		t.Errorf("the contract has %d job kinds, the table %d", oneof.Fields().Len(), len(want))
	}
}
