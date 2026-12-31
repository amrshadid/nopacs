// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tests of nodes and of retrieve jobs.

// dimseNode returns a DIMSE node that retrieves by C-MOVE to the receiver
// named, marked AllowIdentified: the suite's receivers archive as received.
func dimseNode(name, receiver string) tenant.Node {
	return tenant.Node{Name: name, Type: tenant.NodeDIMSE, Receiver: receiver, AllowIdentified: true,
		DIMSE: tenant.DIMSENode{Host: "pacs.example", Port: 104, CalledAETitle: "PACS", CallingAETitle: "NOPACS"}}
}

// testNodes guards a node's rows: one added is answered with its defaults
// stored; a name taken is a conflict; a receiver missing or of the type
// another method needs is refused; a DICOMweb node's sealed credential is
// never read back, only as held, kept by a change that does not name it,
// replaced by one that does and removed when the authentication becomes
// none; a node is listed in order and removed.
func testNodes(e *tenv) {
	e.createReceiver("scanner", "store", 11112)
	unmarked := dimseNode("pacs", "scanner")
	unmarked.AllowIdentified = false
	_, err := e.p.AddNode(e.ctx, unmarked, at(1), e.audit(), nil)
	e.wantKind("a node not marked through a receiver that archives as received", err, fault.Precondition)
	n, err := e.p.AddNode(e.ctx, dimseNode("pacs", "scanner"), at(1), e.audit(), nil)
	e.ok("AddNode", err)
	if !n.AllowIdentified || n.MaxAssociations != tenant.DefaultNodeAssociations || n.ConnectTimeout != tenant.DefaultConnectTimeout ||
		n.DIMSE.Model != tenant.NodeStudyRoot || n.DIMSE.Method != tenant.NodeMove || !n.Created.Equal(at(1)) {
		e.Fatalf("the node added is %+v", n)
	}
	_, err = e.p.AddNode(e.ctx, dimseNode("pacs", "scanner"), at(2), e.audit(), nil)
	e.wantKind("a node's name taken", err, fault.Conflict)
	_, err = e.p.AddNode(e.ctx, dimseNode("other", "nowhere"), at(2), e.audit(), nil)
	e.wantKind("a node naming a receiver the tenant does not have", err, fault.Precondition)
	get := dimseNode("getter", "scanner")
	get.DIMSE.Method = tenant.NodeGet
	_, err = e.p.AddNode(e.ctx, get, at(2), e.audit(), nil)
	e.wantKind("a C-GET node naming a DIMSE receiver", err, fault.Precondition)

	web := tenant.Node{Name: "cloud", Type: tenant.NodeDICOMweb, Receiver: "scanner", AllowIdentified: true, Web: tenant.WebNode{URL: "https://dicom.example/dicom-web",
		Authentication: tenant.StowAuthBearer, SealedCredential: []byte("sealed-1")}}
	_, err = e.p.AddNode(e.ctx, web, at(3), e.audit(), nil)
	e.wantKind("a DICOMweb node naming a DIMSE receiver", err, fault.Precondition)
	e.addJobReceiver("pulled")
	web.Receiver = "pulled"
	w, err := e.p.AddNode(e.ctx, web, at(3), e.audit(), nil)
	e.ok("AddNode dicomweb", err)
	if !w.Web.CredentialSet || len(w.Web.SealedCredential) != 0 {
		e.Fatalf("a read answered the credential or not that one is held: %+v", w.Web)
	}
	sealed, err := e.p.NodeCredential(e.ctx, "cloud")
	if err != nil || string(sealed) != "sealed-1" {
		e.Fatalf("NodeCredential = %q, %v", sealed, err)
	}
	_, err = e.p.SetNode(e.ctx, tenant.Node{Name: "cloud", MaxAssociations: 4}, []tenant.NodeField{tenant.FieldNodeAssociations}, at(4), e.audit(), nil)
	e.ok("SetNode", err)
	if sealed, _ := e.p.NodeCredential(e.ctx, "cloud"); string(sealed) != "sealed-1" {
		e.Fatal("a change that names no credential changed it")
	}
	_, err = e.p.SetNode(e.ctx, tenant.Node{Name: "cloud", Web: tenant.WebNode{URL: "https://other.example/dicom-web"}},
		[]tenant.NodeField{tenant.FieldNodeURL}, at(5), e.audit(), nil)
	e.wantKind("a change of the URL without the credential", err, fault.Invalid)
	_, err = e.p.SetNode(e.ctx, tenant.Node{Name: "cloud", Web: tenant.WebNode{URL: "https://other.example/dicom-web", SealedCredential: []byte("sealed-2")}},
		[]tenant.NodeField{tenant.FieldNodeURL, tenant.FieldNodeCredential}, at(5), e.audit(), nil)
	e.ok("SetNode with the credential", err)
	if sealed, _ := e.p.NodeCredential(e.ctx, "cloud"); string(sealed) != "sealed-2" {
		e.Fatal("a change that names the credential did not replace it")
	}
	none, err := e.p.SetNode(e.ctx, tenant.Node{Name: "cloud", Web: tenant.WebNode{Authentication: tenant.StowAuthNone}},
		[]tenant.NodeField{tenant.FieldNodeAuthentication}, at(6), e.audit(), nil)
	e.ok("SetNode to no authentication", err)
	if _, err := e.p.NodeCredential(e.ctx, "cloud"); fault.KindOf(err) != fault.NotFound || none.Web.CredentialSet {
		e.Fatalf("authentication none kept the credential: %v %+v", err, none.Web)
	}
	list, next, err := e.p.ListNodes(e.ctx, master.Page{Limit: 1})
	e.ok("ListNodes", err)
	if len(list) != 1 || list[0].Name != "cloud" || next == "" {
		e.Fatalf("the first page is %+v, next %q", list, next)
	}
	list, next, err = e.p.ListNodes(e.ctx, master.Page{Limit: 10, Cursor: next})
	e.ok("ListNodes", err)
	if len(list) != 1 || list[0].Name != "pacs" || next != "" {
		e.Fatalf("the second page is %+v, next %q", list, next)
	}
	removed, err := e.p.RemoveNode(e.ctx, "pacs", e.audit(), nil)
	e.ok("RemoveNode", err)
	if removed.Name != "pacs" {
		e.Fatalf("RemoveNode answered %+v", removed)
	}
	_, err = e.p.Node(e.ctx, "pacs")
	e.wantKind("a node removed", err, fault.NotFound)
}

// addJobReceiver adds a receiver of type job on the storage "store".
func (e *tenv) addJobReceiver(name string) {
	e.Helper()
	r := receiverOf(name, "store", 0)
	r.Type, r.DIMSE = tenant.ReceiverJob, tenant.DIMSEReceiver{}
	_, err := e.p.CreateReceiver(e.ctx, r, T0, e.audit(), nil)
	e.ok("CreateReceiver job", err)
}

// queueRetrieve makes a retrieve job of the node "pacs" of n studies, the
// first one's count unknown, at second s.
func (e *tenv) queueRetrieve(n, s int) (string, tenant.Job) {
	e.Helper()
	id := e.id("j")
	expected := make([]int64, n)
	expected[0] = tenant.UnknownExpected
	for i := 1; i < n; i++ {
		expected[i] = int64(i * 2)
	}
	j, err := e.p.QueueRetrieve(e.ctx, tenant.RetrieveQueue{ID: id, Node: "pacs", Receiver: "scanner", Method: tenant.NodeMove, Verify: true,
		Reason: "second reading", KeyID: "k-op", Selection: []byte("sealed-selection"), Expected: expected, StudyKeys: retrieveKeys(s, n), Now: at(s)},
		e.audit(), nil)
	e.ok("QueueRetrieve", err)
	return id, j
}

// testRetrieveLifecycle guards a retrieve job from its making to its end: it
// is queued with one study queued per unit and the known counts as its
// instances; a node the tenant does not have is refused; a study starts
// (the job running), takes the node's answer, and is finished with what
// arrived, its quarantine counts and missing UIDs kept and the job's counts
// grown; a study the job could not ask for fails from queued; the selection
// is answered until the job ends and deleted in the transaction that ends
// it; a retry is refused; and the node is not removed while the job runs.
func testRetrieveLifecycle(e *tenv) {
	e.createReceiver("scanner", "store", 11112)
	_, err := e.p.AddNode(e.ctx, dimseNode("pacs", "scanner"), at(1), e.audit(), nil)
	e.ok("AddNode", err)
	_, err = e.p.QueueRetrieve(e.ctx, tenant.RetrieveQueue{ID: e.id("j"), Node: "nowhere", Receiver: "scanner", Method: tenant.NodeMove,
		Reason: "r", Selection: []byte("s"), Expected: []int64{1}, StudyKeys: retrieveKeys(2, 1), Now: at(2)}, e.audit(), nil)
	e.wantKind("a retrieve of a node the tenant does not have", err, fault.NotFound)
	id, j := e.queueRetrieve(3, 3)
	_, err = e.p.QueueRetrieve(e.ctx, tenant.RetrieveQueue{ID: e.id("j"), Node: "pacs", Receiver: "scanner", Method: tenant.NodeMove,
		Reason: "r", Selection: []byte("s"), Expected: []int64{1}, StudyKeys: retrieveKeys(3, 3)[2:], Now: at(3)}, e.audit(), nil)
	e.wantKind("a second retrieve of a study a retrieve not ended asks for", err, fault.Precondition)
	_, err = e.p.DeleteReceiver(e.ctx, "scanner", e.audit(), nil)
	e.wantKind("removing a receiver a node names", err, fault.Precondition)
	if j.Kind != tenant.JobRetrieve || j.State != tenant.JobQueued || j.Counts.Instances != 6 || j.Counts.Series != 3 || j.Receiver != "scanner" {
		e.Fatalf("the retrieve job is %+v", j)
	}
	rj, err := e.p.RetrieveJob(e.ctx, id)
	e.ok("RetrieveJob", err)
	if rj.Node != "pacs" || rj.Method != tenant.NodeMove || !rj.Verify || rj.Reason != "second reading" || !rj.SelectionHeld ||
		rj.Studies[tenant.RetrieveQueued] != 3 {
		e.Fatalf("the retrieve job's own part is %+v", rj)
	}
	ids, err := e.p.RetrieveJobsNotEnded(e.ctx)
	if err != nil || len(ids) != 1 || ids[0] != id {
		e.Fatalf("RetrieveJobsNotEnded = %v, %v", ids, err)
	}
	if sealed, err := e.p.RetrieveSelection(e.ctx, id); err != nil || string(sealed) != "sealed-selection" {
		e.Fatalf("RetrieveSelection = %q, %v", sealed, err)
	}
	_, err = e.p.RemoveNode(e.ctx, "pacs", e.audit(), nil)
	e.wantKind("removing a node a retrieve of which has not ended", err, fault.Precondition)

	const archived = "2.25.123456789"
	e.ok("StartRetrieveStudy", e.p.StartRetrieveStudy(e.ctx, id, 1, "", at(4)))
	e.ok("StartRetrieveStudy again", e.p.StartRetrieveStudy(e.ctx, id, 1, "", at(5)))
	if st, _ := e.p.RetrieveStudies(e.ctx, id, 0, 1); len(st) != 1 || !st[0].Started.Equal(at(4)) || st[0].ArchivedStudyUID != "" {
		e.Fatalf("a study started twice keeps its first start, and no archived UID before anything arrived: %+v", st)
	}
	if j, _ := e.p.Job(e.ctx, id); j.State != tenant.JobRunning {
		e.Fatalf("a job whose first study started is %s", j.State)
	}
	err = e.p.FinishRetrieveStudy(e.ctx, tenant.RetrieveArrival{JobID: id, Unit: 1, Now: at(5)})
	e.wantKind("finishing a study the node has not answered", err, fault.Precondition)
	e.ok("RecordRetrieveAnswer", e.p.RecordRetrieveAnswer(e.ctx, tenant.RetrieveAnswer{JobID: id, Unit: 1, NodeCompleted: 2, NodeFailed: 1,
		NodeFailedUIDs: 1, NodeStatus: 0xB000, Foreign: 2, Now: at(5)}))
	err = e.p.FinishRetrieveStudy(e.ctx, tenant.RetrieveArrival{JobID: id, Unit: 1, Receptions: 1, Now: at(6)})
	e.wantKind("an arrival without its archived UID", err, fault.Invalid)
	e.ok("FinishRetrieveStudy", e.p.FinishRetrieveStudy(e.ctx, tenant.RetrieveArrival{JobID: id, Unit: 1, ArchivedStudyUID: archived, Received: 3, Archived: 1, Duplicate: 1,
		Quarantined: 1, Receptions: 1, QuarantinedByReason: map[tenant.QuarantineReason]int64{tenant.QuarantineReason("burned_in_risk"): 1},
		PatientLabel: "pat-01", StudyLabel: "stu-1", Missing: []string{"2.25.9"}, Differs: true, Detail: tenant.RetrieveDetailNodeFailed, Now: at(6)}))
	e.ok("FinishRetrieveStudy again", e.p.FinishRetrieveStudy(e.ctx, tenant.RetrieveArrival{JobID: id, Unit: 1, Now: at(7)}))
	e.ok("RecordRetrieveAnswer failed from queued", e.p.RecordRetrieveAnswer(e.ctx, tenant.RetrieveAnswer{JobID: id, Unit: 2, Failed: true,
		Detail: tenant.RetrieveDetailNoReceiver, Now: at(7)}))
	studyUIDs, err := e.p.RetrieveStudies(e.ctx, id, -1, 10)
	e.ok("RetrieveStudies", err)
	if len(studyUIDs) != 3 {
		e.Fatalf("%d studies", len(studyUIDs))
	}
	s := studyUIDs[1]
	if s.State != tenant.RetrieveDone || s.ArchivedStudyUID != archived || s.Expected != 2 || s.NodeCompleted != 2 || s.NodeFailed != 1 ||
		s.NodeStatus != 0xB000 || s.Received != 3 || s.Archived != 1 || s.Duplicate != 1 || s.Quarantined != 1 || s.PatientLabel != "pat-01" ||
		len(s.Missing) != 1 || s.Missing[0] != "2.25.9" || s.QuarantinedByReason["burned_in_risk"] != 1 || !s.Differs || !s.Started.Equal(at(4)) ||
		!s.Answered.Equal(at(5)) || s.Foreign != 2 {
		e.Fatalf("the finished study is %+v", s)
	}
	if studyUIDs[2].State != tenant.RetrieveFailed || studyUIDs[2].ArchivedStudyUID != "" || studyUIDs[0].State != tenant.RetrieveQueued ||
		studyUIDs[0].Expected != tenant.UnknownExpected {
		e.Fatalf("the other studies are %+v and %+v", studyUIDs[0], studyUIDs[2])
	}
	page, next, err := e.p.ListRetrieveStudies(e.ctx, id, master.Page{Limit: 2})
	e.ok("ListRetrieveStudies", err)
	if len(page) != 2 || next == "" {
		e.Fatalf("the first page holds %d, next %q", len(page), next)
	}
	page, next, err = e.p.ListRetrieveStudies(e.ctx, id, master.Page{Limit: 2, Cursor: next})
	if err != nil || len(page) != 1 || page[0].Unit != 2 || next != "" {
		e.Fatalf("the second page is %+v, %q, %v", page, next, err)
	}
	j, _ = e.p.Job(e.ctx, id)
	if j.Counts.InstancesSent != 2 || j.Counts.InstancesRefused != 1 || j.Counts.SeriesDone != 2 {
		e.Fatalf("the job's counts are %+v", j.Counts)
	}
	ended, err := e.p.EndRetrieve(e.ctx, id, tenant.JobPartial, "some studies differ", at(8))
	e.ok("EndRetrieve", err)
	if ended.State != tenant.JobPartial {
		e.Fatalf("the job ended %s", ended.State)
	}
	if _, err := e.p.RetrieveSelection(e.ctx, id); fault.KindOf(err) != fault.NotFound {
		e.Fatalf("the selection is still answered after the job ended: %v", err)
	}
	if rj, _ := e.p.RetrieveJob(e.ctx, id); rj.SelectionHeld {
		e.Fatal("the job still holds its selection after it ended")
	}
	err = e.p.StartRetrieveStudy(e.ctx, id, 0, "", at(9))
	if !errors.Is(err, tenant.ErrRetrieveEnded) {
		e.Fatalf("a study started after the job ended: %v", err)
	}
	_, _, err = e.p.RetryJob(e.ctx, id, e.id("j"), at(9), e.audit(), nil)
	if fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "retrieve") {
		e.Fatalf("a retry of a retrieve job: %v", err)
	}
	if _, err := e.p.RemoveNode(e.ctx, "pacs", e.audit(), nil); err != nil {
		e.Fatalf("the node was not removed once its retrieve ended: %v", err)
	}
}

// testRetrieveDeferred guards DeferRetrieveStudy: a study retrieving, and
// one queued, are queued again with one more pass counted and the time
// they are next asked, read back by RetrieveStudies; a study that ended is
// refused, and every study once the job ended (ErrRetrieveEnded).
func testRetrieveDeferred(e *tenv) {
	e.createReceiver("scanner", "store", 11112)
	_, err := e.p.AddNode(e.ctx, dimseNode("pacs", "scanner"), at(1), e.audit(), nil)
	e.ok("AddNode", err)
	id, _ := e.queueRetrieve(3, 3)
	e.ok("StartRetrieveStudy", e.p.StartRetrieveStudy(e.ctx, id, 0, "", at(4)))
	e.ok("DeferRetrieveStudy retrieving", e.p.DeferRetrieveStudy(e.ctx, id, 0, at(14), at(5)))
	e.ok("DeferRetrieveStudy again", e.p.DeferRetrieveStudy(e.ctx, id, 0, at(24), at(15)))
	e.ok("DeferRetrieveStudy queued", e.p.DeferRetrieveStudy(e.ctx, id, 1, at(16), at(6)))
	st, err := e.p.RetrieveStudies(e.ctx, id, -1, 10)
	e.ok("RetrieveStudies", err)
	if len(st) != 3 || st[0].State != tenant.RetrieveQueued || st[0].Attempts != 2 || !st[0].RetryAfter.Equal(at(24)) ||
		!st[0].Started.Equal(at(4)) || st[1].Attempts != 1 || !st[1].RetryAfter.Equal(at(16)) || st[2].Attempts != 0 || !st[2].RetryAfter.IsZero() {
		e.Fatalf("the studies after their passes are %+v", st)
	}
	e.ok("RecordRetrieveAnswer", e.p.RecordRetrieveAnswer(e.ctx, tenant.RetrieveAnswer{JobID: id, Unit: 2, Failed: true,
		Detail: tenant.RetrieveDetailUnreachable, Now: at(7)}))
	e.wantKind("queuing again a study that failed", e.p.DeferRetrieveStudy(e.ctx, id, 2, at(17), at(8)), fault.Precondition)
	_, err = e.p.EndRetrieve(e.ctx, id, tenant.JobFailed, "no study could be retrieved", at(9))
	e.ok("EndRetrieve", err)
	if err := e.p.DeferRetrieveStudy(e.ctx, id, 1, at(19), at(10)); !errors.Is(err, tenant.ErrRetrieveEnded) {
		e.Fatalf("a study queued again after its job ended: %v", err)
	}
}

// retrieveKeys returns n study keys made from seed: 64 hexadecimal digits each.
func retrieveKeys(seed, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%032x%032x", seed, i)
	}
	return out
}

// testRetrieveCancel guards a cancel of a retrieve job: the job ends
// canceled and its sealed selection is deleted in the same transaction.
func testRetrieveCancel(e *tenv) {
	e.createReceiver("scanner", "store", 11112)
	_, err := e.p.AddNode(e.ctx, dimseNode("pacs", "scanner"), at(1), e.audit(), nil)
	e.ok("AddNode", err)
	id, _ := e.queueRetrieve(1, 2)
	j, err := e.p.CancelJob(e.ctx, id, at(3).Add(time.Second), e.audit(), nil)
	e.ok("CancelJob", err)
	if j.State != tenant.JobCanceled {
		e.Fatalf("the canceled job is %s", j.State)
	}
	if _, err := e.p.RetrieveSelection(e.ctx, id); fault.KindOf(err) != fault.NotFound {
		e.Fatalf("a canceled retrieve still answers its selection: %v", err)
	}
}
