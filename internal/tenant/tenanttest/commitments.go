// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"reflect"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// commitBlock returns a storage commitment block that lists destinations.
func commitBlock(destinations ...string) *tenant.Commitment {
	return &tenant.Commitment{Callers: []tenant.CallerRule{{CallingAETitle: "MODALITY", AddressRange: "10.30.0.0/24"}},
		Destinations: destinations, Wait: 5 * time.Second}
}

// testCommitmentConfig guards a DIMSE receiver's storage commitment block
// in the store: kept whole and read back; refused, as a precondition, when
// a destination is missing, is a stow sender, or shares its called AE title
// with another (a report goes to the sender of the requestor's title); a
// sender a block lists may neither be removed nor be given the called AE
// title of another listed sender; removing the block frees it.
func testCommitmentConfig(e *penv) {
	e.createStorage("store")
	for _, s := range []tenant.Sender{qrSender("modality", "MODALITY"), qrSender("twin", "MODALITY"), qrSender("other", "OTHER"), stowSender("web")} {
		_, err := e.p.CreateSender(e.ctx, s, T0, e.audit(), nil)
		e.ok("CreateSender "+s.Name, err)
	}
	r := receiverOf("commit", "store", 11121)
	r.DIMSE.Commitment = commitBlock("modality", "other")
	r.DIMSE.Commitment.Protected = true
	got, err := e.p.CreateReceiver(e.ctx, r, at(1), e.audit(), nil)
	e.ok("CreateReceiver with a commitment block", err)
	read, err := e.p.Receiver(e.ctx, "commit")
	e.ok("Receiver", err)
	if !reflect.DeepEqual(got.DIMSE.Commitment, r.DIMSE.Commitment) || !reflect.DeepEqual(read.DIMSE.Commitment, r.DIMSE.Commitment) {
		e.Errorf("the block kept as %+v and read back as %+v, want %+v", got.DIMSE.Commitment, read.DIMSE.Commitment, r.DIMSE.Commitment)
	}
	set := func(what string, c *tenant.Commitment, want fault.Kind) {
		e.Helper()
		_, err := e.p.UpdateReceiver(e.ctx, tenant.Receiver{Name: "commit", DIMSE: tenant.DIMSEReceiver{Commitment: c}},
			[]tenant.ReceiverField{tenant.FieldDIMSECommitment}, at(2), e.audit(), nil)
		if want == 0 {
			e.ok(what, err)
			return
		}
		e.wantKind(what, err, want)
	}
	set("a block naming a sender the tenant lacks", commitBlock("missing"), fault.Precondition)
	set("a block naming a stow sender", commitBlock("web"), fault.Precondition)
	set("a block naming two senders of one called AE title", commitBlock("modality", "twin"), fault.Precondition)

	_, _, err = e.p.DeleteSender(e.ctx, "modality", true, at(3), e.audit(), nil)
	e.wantKind("DeleteSender of a sender a block lists", err, fault.Precondition)
	_, err = e.p.UpdateSender(e.ctx, tenant.Sender{Name: "other", DIMSE: tenant.DIMSESender{CalledAETitle: "MODALITY"}},
		[]tenant.SenderField{tenant.FieldDIMSECalledAETitle}, at(3), e.audit(), nil)
	e.wantKind("UpdateSender giving a listed sender the called AE title of another listed one", err, fault.Precondition)

	set("removing the block", nil, 0)
	read, err = e.p.Receiver(e.ctx, "commit")
	e.ok("Receiver", err)
	if read.DIMSE.Commitment != nil {
		e.Errorf("the block read back as %+v after its removal", read.DIMSE.Commitment)
	}
	_, _, err = e.p.DeleteSender(e.ctx, "modality", true, at(4), e.audit(), nil)
	e.ok("DeleteSender once no block lists it", err)
}

// commitStart returns a request of the receiver "commit" naming uids, its
// deadline a minute after it was taken.
func (e *penv) commitStart(id, key, sender string, uids ...string) tenant.CommitmentStart {
	return tenant.CommitmentStart{ID: id, Receiver: "commit", TransactionKey: strings.Repeat(key, 64), CallingAE: "MODALITY",
		Address: "10.30.0.7:4100", Sender: sender, Instances: uids, Request: []byte("sealed by the server"), Now: at(10), Deadline: at(70)}
}

// testCommitments guards the storage commitment requests in the store:
// one kept pending with its event and audit entry; a second of the same
// transaction refused while the first has not ended; an instance the
// catalog holds is committed, one it does not hold stays undecided until
// the deadline, when it fails "no such object" and the request is owed its
// report; a forced decision fails what is undecided at once; a failed
// report counts its attempt and moves its next; the end removes the sealed
// request and the decisions, writes commitment_answered and its entry once,
// and a second end changes nothing; an ended commitment is removed
// CommitmentKeep later.
func testCommitments(e *penv) {
	e.createReceiver("commit", "store", 11122)
	e.archiveStudy(studySpec{receiver: "commit", patient: "S1", study: "S1_MR1", studyUID: 7, at: 5, date: "20240101",
		seriesList: []seriesSpec{{label: "1", modality: "MR", instances: 2}}})
	held, missing := instanceOf(7, 0, 0), uidOf(3, 999999)
	audit := e.audit()
	start, err := e.p.StartCommitment(e.ctx, e.commitStart("c1", "a", "modality", held, missing), audit)
	e.ok("StartCommitment", err)
	if start.State != tenant.CommitmentPending || start.Instances != 2 || start.Sender != "modality" || start.Request != nil {
		e.Errorf("started as %+v, want pending, two instances, its sender, and no request answered", start)
	}
	if ids := e.auditIDs(); !ids[audit.ID] {
		e.Errorf("the request's audit entry was not written")
	}
	_, err = e.p.StartCommitment(e.ctx, e.commitStart("c2", "a", "modality", held), e.audit())
	e.wantKind("StartCommitment of a transaction not ended", err, fault.Conflict)
	_, err = e.p.StartCommitment(e.ctx, e.commitStart("c1", "b", "modality", held), e.audit())
	e.wantKind("StartCommitment of an id taken", err, fault.Conflict)

	got, err := e.p.DecideCommitments(e.ctx, "commit", "", false, false, at(20))
	e.ok("DecideCommitments before the deadline", err)
	if len(got) != 0 {
		e.Fatalf("DecideCommitments answered %d before the deadline with an instance missing, want 0", len(got))
	}
	rec, err := e.p.Commitment(e.ctx, "c1")
	e.ok("Commitment", err)
	if rec.State != tenant.CommitmentPending || rec.Committed != 1 {
		e.Errorf("after a pass the commitment is %s with %d committed, want pending with 1", rec.State, rec.Committed)
	}
	got, err = e.p.DecideCommitments(e.ctx, "commit", "", false, true, at(70))
	e.ok("DecideCommitments at the deadline", err)
	if len(got) != 1 || got[0].State != tenant.CommitmentReporting || string(got[0].Request) != "sealed by the server" {
		e.Fatalf("DecideCommitments at the deadline answered %+v, want c1 reporting with its request", got)
	}
	want := []tenant.CommitmentDecision{{Committed: true}, {Reason: tenant.CommitmentNoSuchObject}}
	if !reflect.DeepEqual(got[0].Decisions, want) || got[0].Committed != 1 || got[0].Failed != 1 {
		e.Errorf("decided %+v (%d committed, %d failed), want %+v", got[0].Decisions, got[0].Committed, got[0].Failed, want)
	}
	due, err := e.p.DueCommitmentReports(e.ctx, "commit", at(70), 10)
	e.ok("DueCommitmentReports", err)
	if len(due) != 1 || due[0].ID != "c1" || len(due[0].Decisions) != 2 {
		e.Fatalf("due reports %+v, want c1 with its decisions", due)
	}
	e.ok("CommitmentReportFailed", e.p.CommitmentReportFailed(e.ctx, "c1", at(80), "the requestor refused the association"))
	if due, err = e.p.DueCommitmentReports(e.ctx, "commit", at(75), 10); err != nil || len(due) != 0 {
		e.Errorf("due reports before the next attempt: %d (%v), want none", len(due), err)
	}
	rec, err = e.p.Commitment(e.ctx, "c1")
	e.ok("Commitment", err)
	if rec.Attempts != 1 || !rec.NextAttempt.Equal(at(80)) || rec.LastError == "" {
		e.Errorf("after a failed report: %d attempts, next %v, error %q", rec.Attempts, rec.NextAttempt, rec.LastError)
	}

	// A forced decision fails what is undecided at once.
	_, err = e.p.StartCommitment(e.ctx, e.commitStart("c3", "c", "", missing), e.audit())
	e.ok("StartCommitment answered on its association", err)
	got, err = e.p.DecideCommitments(e.ctx, "commit", "c3", true, false, at(11))
	e.ok("DecideCommitments forced", err)
	if len(got) != 1 || got[0].ID != "c3" || !reflect.DeepEqual(got[0].Decisions, []tenant.CommitmentDecision{{Reason: tenant.CommitmentNoSuchObject}}) {
		e.Fatalf("a forced decision answered %+v, want c3 with its instance failed", got)
	}

	endAudit := e.audit()
	ended, err := e.p.EndCommitment(e.ctx, tenant.CommitmentEnd{ID: "c1", State: tenant.CommitmentReported, Now: at(90)}, endAudit)
	e.ok("EndCommitment", err)
	if ended.State != tenant.CommitmentReported || !ended.EndedAt.Equal(at(90)) {
		e.Errorf("ended as %+v", ended)
	}
	if ids := e.auditIDs(); !ids[endAudit.ID] {
		e.Errorf("the end's audit entry was not written")
	}
	again, err := e.p.EndCommitment(e.ctx, tenant.CommitmentEnd{ID: "c1", State: tenant.CommitmentUndelivered, Now: at(95)}, e.audit())
	e.ok("EndCommitment again", err)
	if again.State != tenant.CommitmentReported {
		e.Errorf("a second end changed the commitment to %s", again.State)
	}
	if due, err = e.p.DueCommitmentReports(e.ctx, "commit", at(200), 10); err != nil || len(due) != 1 || due[0].ID != "c3" {
		e.Errorf("due reports after c1's end: %+v (%v), want c3 alone", due, err)
	}
	_, err = e.p.StartCommitment(e.ctx, e.commitStart("c4", "a", "modality", held), e.audit())
	e.ok("StartCommitment of the transaction of an ended commitment", err)
	if events, ok := e.p.(tenant.Events); ok {
		page, err := events.ReadEvents(e.ctx, "", []tenant.EventType{tenant.EventCommitmentRequested, tenant.EventCommitmentAnswered}, 100)
		e.ok("ReadEvents", err)
		var requested, answered int
		for _, ev := range page.Events {
			switch p := ev.Payload.(type) {
			case *tenant.CommitmentRequested:
				requested++
			case *tenant.CommitmentAnswered:
				answered++
				if p.Commitment != "c1" || p.Outcome != tenant.CommitmentOutcomeReported || p.Committed != 1 || p.Failed != 1 || p.Sender != "modality" {
					e.Errorf("commitment_answered %+v", p)
				}
			}
		}
		if requested != 3 || answered != 1 {
			e.Errorf("events: %d requested, %d answered; want 3 and 1", requested, answered)
		}
	}
	_, err = e.p.SweepCommitments(e.ctx, at(90).Add(tenant.CommitmentKeep+time.Second))
	e.ok("SweepCommitments past the keep", err)
	_, err = e.p.Commitment(e.ctx, "c1")
	e.wantKind("Commitment ended past the keep", err, fault.NotFound)
	_, err = e.p.EndCommitment(e.ctx, tenant.CommitmentEnd{ID: "c4", State: tenant.CommitmentReported, Now: at(100)}, master.AuditEntry{})
	e.wantKind("EndCommitment without its audit entry", err, fault.Invalid)
}
