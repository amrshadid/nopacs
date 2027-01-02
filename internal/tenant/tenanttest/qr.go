// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"reflect"
	"slices"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// qrSender returns a DIMSE sender of the called AE title ae.
func qrSender(name, ae string) tenant.Sender {
	s := dimseSender(name)
	s.DIMSE.CalledAETitle = ae
	return s
}

// qrBlock returns a Query/Retrieve block that lists destinations.
func qrBlock(destinations ...string) *tenant.QueryRetrieve {
	return &tenant.QueryRetrieve{Find: true, Move: true, StudyRoot: true,
		Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER", AddressRange: "10.20.0.0/24"}}), Destinations: destinations}
}

// testQueryRetrieveConfig guards a DIMSE receiver's Query/Retrieve block in
// the store: kept whole and read back; refused, as a precondition, when a
// destination is missing, is a stow sender, or shares its called AE title
// with another (a C-MOVE names its destination by that title alone); taken
// without allow_identified when the tenant may hold data archived as
// received, which every answer then leaves out; a block with
// allow_identified lists only senders marked to take such data; a sender a
// block lists may neither be removed nor be given the
// called AE title of another listed sender; removing the block frees it.
func testQueryRetrieveConfig(e *penv) {
	e.createStorage("store")
	for _, s := range []tenant.Sender{qrSender("viewer", "VIEWER"), qrSender("twin", "VIEWER"), qrSender("other", "OTHER"), stowSender("web")} {
		_, err := e.p.CreateSender(e.ctx, s, T0, e.audit(), nil)
		e.ok("CreateSender "+s.Name, err)
	}
	r := receiverOf("qr", "store", 11120)
	r.Profile = tenant.ProfileRef{Name: "research", Version: 3}
	r.DIMSE.QueryRetrieve = qrBlock("viewer", "other")
	// A caller named by certificate, TLS required, on a receiver whose TLS
	// verifies callers against a client CA file: each kept and read back.
	r.DIMSE.TLS = &tenant.ReceiverTLS{CertificateFile: "server.pem", PrivateKeyFile: "server.key", ClientCAFile: "clients.pem"}
	r.DIMSE.QueryRetrieve.RequireTLS = true
	r.DIMSE.QueryRetrieve.Callers = append(r.DIMSE.QueryRetrieve.Callers,
		tenant.QRCaller{CallerRule: tenant.CallerRule{CallingAETitle: "WS1", CertificateSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}},
		// Settings of a rule's own: a part of the list, and a list that is
		// empty, which is not none.
		tenant.QRCaller{CallerRule: tenant.CallerRule{CallingAETitle: "WS2", AddressRange: "10.21.0.0/24"},
			Destinations: &tenant.QRCallerDestinations{Senders: []string{"other"}}, MaxAssociations: 2},
		tenant.QRCaller{CallerRule: tenant.CallerRule{AddressRange: "10.22.0.0/24"}, Destinations: &tenant.QRCallerDestinations{Senders: []string{}}})
	r.DIMSE.QueryRetrieve.MoveAsCalled = true
	got, err := e.p.CreateReceiver(e.ctx, r, at(1), e.audit(), nil)
	e.ok("CreateReceiver with a Query/Retrieve block", err)
	read, err := e.p.Receiver(e.ctx, "qr")
	e.ok("Receiver", err)
	if !reflect.DeepEqual(got.DIMSE.QueryRetrieve, r.DIMSE.QueryRetrieve) || !reflect.DeepEqual(read.DIMSE.QueryRetrieve, r.DIMSE.QueryRetrieve) {
		e.Errorf("the block kept as %+v and read back as %+v, want %+v", got.DIMSE.QueryRetrieve, read.DIMSE.QueryRetrieve, r.DIMSE.QueryRetrieve)
	}
	if read.DIMSE.TLS == nil || *read.DIMSE.TLS != *r.DIMSE.TLS {
		e.Errorf("the TLS read back as %+v, want %+v", read.DIMSE.TLS, r.DIMSE.TLS)
	}

	set := func(what string, q *tenant.QueryRetrieve, want fault.Kind) {
		e.Helper()
		_, err := e.p.UpdateReceiver(e.ctx, tenant.Receiver{Name: "qr", DIMSE: tenant.DIMSEReceiver{QueryRetrieve: q}},
			[]tenant.ReceiverField{tenant.FieldDIMSEQueryRetrieve}, at(2), e.audit(), nil)
		if want == 0 {
			e.ok(what, err)
			return
		}
		e.wantKind(what, err, want)
	}
	set("a block naming a sender the tenant lacks", qrBlock("missing"), fault.Precondition)
	set("a block naming a stow sender", qrBlock("web"), fault.Precondition)
	set("a block naming two senders of one called AE title", qrBlock("viewer", "twin"), fault.Precondition)

	_, _, err = e.p.DeleteSender(e.ctx, "viewer", true, at(3), e.audit(), nil)
	e.wantKind("DeleteSender of a sender a block lists", err, fault.Precondition)
	_, err = e.p.UpdateSender(e.ctx, tenant.Sender{Name: "other", DIMSE: tenant.DIMSESender{CalledAETitle: "VIEWER"}},
		[]tenant.SenderField{tenant.FieldDIMSECalledAETitle}, at(3), e.audit(), nil)
	e.wantKind("UpdateSender giving a listed sender the called AE title of another listed one", err, fault.Precondition)
	_, err = e.p.UpdateSender(e.ctx, tenant.Sender{Name: "twin", DIMSE: tenant.DIMSESender{CalledAETitle: "TWIN"}},
		[]tenant.SenderField{tenant.FieldDIMSECalledAETitle}, at(3), e.audit(), nil)
	e.ok("UpdateSender of a sender no block lists", err)

	// A receiver that archives as received: the tenant may hold original
	// values, which a block without allow_identified leaves out of every
	// answer, so the block is taken.
	e.createReceiver("plain", "store", 11121)
	set("a block that does not allow what is archived as received, beside a receiver that archives as received", qrBlock("viewer"), 0)
	read, err = e.p.Receiver(e.ctx, "qr")
	e.ok("Receiver", err)
	if q := read.DIMSE.QueryRetrieve; q == nil || q.AllowIdentified {
		e.Errorf("the block without allow_identified reads back as %+v", q)
	}
	allowed := qrBlock("viewer")
	allowed.AllowIdentified = true
	// Data archived as received goes only to a sender marked to take it.
	set("a block that allows what is archived as received, to an unmarked sender", allowed, fault.Precondition)
	_, err = e.p.UpdateSender(e.ctx, tenant.Sender{Name: "viewer", AllowIdentified: true},
		[]tenant.SenderField{tenant.FieldSenderAllowIdentified}, at(3), e.audit(), nil)
	e.ok("UpdateSender marking the sender", err)
	set("a block that allows what is archived as received", allowed, 0)

	set("removing the block", nil, 0)
	read, err = e.p.Receiver(e.ctx, "qr")
	e.ok("Receiver", err)
	if read.DIMSE.QueryRetrieve != nil {
		e.Errorf("a removed block reads back as %+v", read.DIMSE.QueryRetrieve)
	}
	_, _, err = e.p.DeleteSender(e.ctx, "viewer", true, at(4), e.audit(), nil)
	e.ok("DeleteSender once no block lists it", err)
}

// testQRJobs guards the jobs of the retrieves a receiver answers: made
// running with their own row, counted as they go with their failures
// listed, ended with the retrieve's audit entry in the same transaction,
// never canceled or retried through the jobs, and failed in bulk when their
// receiver starts again.
func testQRJobs(e *penv) {
	start := tenant.QRJobStart{ID: "qrm1", Kind: tenant.JobQRMove, Receiver: "qr", CallingAE: "VIEWER", Address: "192.0.2.7",
		Destination: "viewer", Level: "STUDY", Instances: 3, Bytes: 300, Now: T0}
	j, err := e.p.StartQRJob(e.ctx, start)
	e.ok("StartQRJob", err)
	if j.Kind != tenant.JobQRMove || j.State != tenant.JobRunning || j.Counts.Instances != 3 || j.Counts.Bytes != 300 || j.Receiver != "qr" || j.Sender != "" {
		e.Errorf("StartQRJob answered %+v", j)
	}
	_, err = e.p.StartQRJob(e.ctx, start)
	e.wantKind("StartQRJob of an id taken", err, fault.Conflict)
	bad := start
	bad.ID, bad.Destination = "qrm2", ""
	_, err = e.p.StartQRJob(e.ctx, bad)
	e.wantKind("StartQRJob of a move with no destination", err, fault.Invalid)

	qj, err := e.p.QRJob(e.ctx, "qrm1")
	e.ok("QRJob", err)
	if qj.CallingAE != "VIEWER" || qj.Address != "192.0.2.7" || qj.Destination != "viewer" || qj.Level != "STUDY" || qj.Job.ID != "qrm1" {
		e.Errorf("QRJob answered %+v", qj)
	}

	failure := tenant.JobFailure{SOPInstanceUID: "1.2.3.4", Path: label.Path{Patient: "pat-1", Study: "stu-1", Series: "ser-1"},
		Code: tenant.FailureDamagedInStorage, SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", TransferSyntaxUID: "1.2.840.10008.1.2.1", Time: at(1)}
	j, err = e.p.RecordQRJob(e.ctx, tenant.QRJobProgress{ID: "qrm1", Sent: 1, SentBytes: 100, Refused: 1, RefusedBytes: 100,
		Failures: []tenant.JobFailure{failure}, Kept: 100, Now: at(1)})
	e.ok("RecordQRJob", err)
	if j.Counts.InstancesSent != 1 || j.Counts.InstancesRefused != 1 || j.Counts.InstancesRemaining() != 1 {
		e.Errorf("RecordQRJob counted %+v", j.Counts)
	}
	failures, _, err := e.p.ListJobFailures(e.ctx, "qrm1", true, firstPage(10))
	e.ok("ListJobFailures", err)
	if len(failures) != 1 || failures[0].SOPInstanceUID != "1.2.3.4" || failures[0].Code != tenant.FailureDamagedInStorage || failures[0].Path != failure.Path {
		e.Errorf("ListJobFailures answered %+v", failures)
	}
	// An instance the peer accepted with a warning is counted warned, not
	// sent or refused, and listed as a warning.
	warning := failure
	warning.SOPInstanceUID, warning.Code, warning.PeerStatus = "1.2.3.5", tenant.FailurePeerWarning, 0xB000
	j, err = e.p.RecordQRJob(e.ctx, tenant.QRJobProgress{ID: "qrm1", Warned: 1, WarnedBytes: 100, Failures: []tenant.JobFailure{warning}, Kept: 100, Now: at(1)})
	e.ok("RecordQRJob of a warning", err)
	if j.Counts.InstancesSent != 1 || j.Counts.InstancesWarned != 1 || j.Counts.BytesWarned != 100 || j.Counts.InstancesRefused != 1 || j.Counts.InstancesRemaining() != 0 {
		e.Errorf("RecordQRJob of a warning counted %+v", j.Counts)
	}
	failures, _, err = e.p.ListJobFailures(e.ctx, "qrm1", true, firstPage(10))
	e.ok("ListJobFailures with a warning", err)
	if len(failures) != 2 {
		e.Errorf("ListJobFailures with a warning answered %+v", failures)
	}

	_, err = e.p.CancelJob(e.ctx, "qrm1", at(2), e.audit(), nil)
	e.wantKind("CancelJob of a retrieve", err, fault.Precondition)

	audit := e.audit()
	audit.Method, audit.KeyID = "dimse.CMove", ""
	j, err = e.p.EndQRJob(e.ctx, tenant.QRJobEnd{ID: "qrm1", State: tenant.JobPartial, Reason: tenant.JobReasonQRNotSent, Now: at(2)}, audit)
	e.ok("EndQRJob", err)
	if j.State != tenant.JobPartial || j.Reason != tenant.JobReasonQRNotSent || j.Ended.IsZero() {
		e.Errorf("EndQRJob answered %+v", j)
	}
	if !e.auditIDs()[audit.ID] {
		e.Errorf("the retrieve's audit entry is not in the log")
	}
	// A retrieve whose job was ended under it (failed by FailQRJobs while
	// it ran) keeps that end, and its own entry is still written.
	again := e.audit()
	again.Method, again.KeyID = "dimse.CMove", ""
	j, err = e.p.EndQRJob(e.ctx, tenant.QRJobEnd{ID: "qrm1", State: tenant.JobDone, Now: at(3)}, again)
	e.ok("EndQRJob of a job ended", err)
	if j.State != tenant.JobPartial {
		e.Errorf("an ended retrieve was ended again: %+v", j)
	}
	if !e.auditIDs()[again.ID] {
		e.Errorf("the entry of a retrieve whose job had ended is not in the log")
	}
	_, err = e.p.RecordQRJob(e.ctx, tenant.QRJobProgress{ID: "qrm1", Sent: 1, Now: at(3)})
	e.wantKind("RecordQRJob of an ended job", err, fault.Precondition)
	_, _, err = e.p.RetryJob(e.ctx, "qrm1", "qrm1r", at(3), e.audit(), nil)
	e.wantKind("RetryJob of a retrieve", err, fault.Precondition)

	get := tenant.QRJobStart{ID: "qrg1", Kind: tenant.JobQRGet, Receiver: "qr", Level: "SERIES", Instances: 1, Now: at(4)}
	_, err = e.p.StartQRJob(e.ctx, get)
	e.ok("StartQRJob of a get", err)
	elsewhere := get
	elsewhere.ID, elsewhere.Receiver = "qrg2", "other"
	_, err = e.p.StartQRJob(e.ctx, elsewhere)
	e.ok("StartQRJob of another receiver's get", err)
	receivers, err := e.p.QRJobReceivers(e.ctx)
	e.ok("QRJobReceivers", err)
	if !slices.Equal(receivers, []string{"other", "qr"}) {
		e.Errorf("QRJobReceivers answered %v, want other and qr", receivers)
	}
	var entries []master.AuditEntry
	entry := func(qj tenant.QRJob) master.AuditEntry {
		a := e.audit()
		a.Method, a.KeyID, a.Object, a.Outcome = "dimse.CGet", "", qj.Job.Receiver, master.OutcomeFailed
		a.Details = map[string]string{"job": qj.Job.ID, "state": string(qj.Job.State)}
		entries = append(entries, a)
		return a
	}
	_, err = e.p.FailQRJobs(e.ctx, "qr", tenant.JobReasonQRStopped, at(5), nil)
	e.wantKind("FailQRJobs without entries", err, fault.Internal)
	n, err := e.p.FailQRJobs(e.ctx, "qr", tenant.JobReasonQRStopped, at(5), entry)
	e.ok("FailQRJobs", err)
	if n != 1 {
		e.Errorf("FailQRJobs failed %d, want the one running", n)
	}
	if len(entries) != 1 || entries[0].Details["job"] != "qrg1" || entries[0].Details["state"] != string(tenant.JobFailed) || !e.auditIDs()[entries[0].ID] {
		e.Errorf("FailQRJobs wrote entries %+v, want the failed job's in the log", entries)
	}
	if receivers, err = e.p.QRJobReceivers(e.ctx); err != nil || !slices.Equal(receivers, []string{"other"}) {
		e.Errorf("QRJobReceivers after failing qr's answered %v, %v", receivers, err)
	}
	failed, err := e.p.Job(e.ctx, "qrg1")
	e.ok("Job", err)
	if failed.State != tenant.JobFailed || failed.Reason != tenant.JobReasonQRStopped {
		e.Errorf("a retrieve failed by FailQRJobs reads %s %q", failed.State, failed.Reason)
	}
	if other, err := e.p.Job(e.ctx, "qrg2"); err != nil || other.State != tenant.JobRunning {
		e.Errorf("another receiver's retrieve: %+v %v", other, err)
	}
	if n, err = e.p.FailQRJobs(e.ctx, "qr", tenant.JobReasonQRStopped, at(6), entry); err != nil || n != 0 || len(entries) != 1 {
		e.Errorf("FailQRJobs again failed %d, %v; want none", n, err)
	}
	_, err = e.p.QRJob(e.ctx, "missing")
	e.wantKind("QRJob of no job", err, fault.NotFound)
	jobs, _, err := e.p.ListJobs(e.ctx, tenant.JobFilter{}, master.Page{Limit: 10})
	e.ok("ListJobs", err)
	kinds := map[tenant.JobKind]int{}
	for _, j := range jobs {
		kinds[j.Kind]++
	}
	if kinds[tenant.JobQRMove] != 1 || kinds[tenant.JobQRGet] != 2 {
		e.Errorf("ListJobs lists the retrieves as %v", kinds)
	}
}
