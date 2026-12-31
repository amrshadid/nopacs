// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The studies the test peer answers, and one it does not have.
const (
	pulledFirst  = "1.2.840.99.1"
	pulledSecond = "1.2.840.99.2"
	pulledOther  = "1.2.840.99.7"
)

// studyLabels returns the labels of one study of a retrieve.
func studyLabels(uid, patient, study string) *v1.StudyLabels {
	return &v1.StudyLabels{StudyInstanceUid: uid, PatientLabel: patient, StudyLabel: study}
}

// retrieveLabeled is a call of Retrieve on lab1's node "pacs" for the studies
// studyUIDs, or for the peer's patient when there are none, with the labels.
func retrieveLabeled(key string, studyUIDs []string, labels ...*v1.StudyLabels) func(clients) outcome {
	return func(c clients) outcome {
		req := &v1.RetrieveRequest{Tenant: "lab1", Node: "pacs", StudyInstanceUids: studyUIDs, Reason: "trial intake", IdempotencyKey: key, Labels: labels}
		if len(studyUIDs) == 0 {
			req.Condition = `PatientName == "` + nodeName + `"`
		}
		return call(c.nodes.Retrieve, req)
	}
}

// newRetrieveLabelFixture is the node fixture with the node "pacs", whose
// receiver takes given labels as accept says.
func newRetrieveLabelFixture(t *testing.T, accept bool) *nodeFixture {
	t.Helper()
	f := newNodeFixture(t)
	f.added(t, f.peerNode("pacs", "scanner"))
	f.acceptLabels(t, "scanner", accept)
	return f
}

// acceptLabels sets whether a receiver of lab1 takes given labels.
func (f *nodeFixture) acceptLabels(t *testing.T, name string, accept bool) {
	t.Helper()
	rcv, err := f.pipelineOf("lab1").Receiver(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	rcv.AcceptGivenLabels = accept
	if _, err := f.pipelineOf("lab1").UpdateReceiver(ctx, rcv, []tenant.ReceiverField{tenant.FieldAcceptGivenLabels}, f.now(), f.setupEntry(), nil); err != nil {
		t.Fatal(err)
	}
}

// preparedStudies returns lab1's prepared studies.
func (f *nodeFixture) preparedStudies(t *testing.T) []*v1.PreparedStudy {
	t.Helper()
	return mustCall[*v1.ListPreparedStudiesResponse](t, "list the prepared studies",
		call(f.as(f.lab1Reader).prepared.ListPreparedStudies, &v1.ListPreparedStudiesRequest{Tenant: "lab1"})).GetStudies()
}

// said returns all a retrieve leaves that someone can read: the tenant's and
// the installation's audit logs, the operational log, and the events.
func (f *nodeFixture) said(t *testing.T) string {
	t.Helper()
	page, err := f.lab1Feed(t).ReadEvents(ctx, "", nil, tenant.MaxEventPage)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%+v\n%+v\n%s\n", f.tenantLog("lab1"), f.masterLog(), f.log.String())
	for _, e := range page.Events {
		fmt.Fprintf(&b, "%+v\n", e.Payload)
	}
	return b.String()
}

// TestRetrieveRefusesLabels guards every refusal of a retrieve's labels: the
// entry is named by its place and neither the study's UID nor a label is
// repeated, in the answer or in the log; and a refused retrieve makes no job
// and no prepared study.
func TestRetrieveRefusesLabels(t *testing.T) {
	t.Parallel()
	f := newRetrieveLabelFixture(t, true)
	maskedOp, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	both := []string{pulledFirst, pulledSecond}
	good := studyLabels(pulledFirst, "Quince-01", "Mango-01")
	many := make([]*v1.StudyLabels, tenant.MaxRetrieveLabels+1)
	for i := range many {
		many[i] = studyLabels(pulledFirst+"."+strconv.Itoa(i+1), "Quince-01", "")
	}
	for _, tt := range []struct {
		what   string
		as     caller
		uids   []string
		labels []*v1.StudyLabels
		code   connect.Code
		msg    string
	}{
		{"a reader", f.lab1Reader, both, []*v1.StudyLabels{good}, connect.CodePermissionDenied, ""},
		{"a masked key", maskedOp, both, []*v1.StudyLabels{good}, connect.CodePermissionDenied, "masked"},
		{"no UID", f.lab1Operator, both, []*v1.StudyLabels{good, studyLabels("", "Quince-01", "")}, connect.CodeInvalidArgument, "labels[1].study_instance_uid"},
		{"not a UID", f.lab1Operator, both, []*v1.StudyLabels{studyLabels(pulledFirst+".x", "Quince-01", "")}, connect.CodeInvalidArgument, "labels[0].study_instance_uid"},
		{"no patient label", f.lab1Operator, both, []*v1.StudyLabels{good, studyLabels(pulledSecond, "", "Mango-02")}, connect.CodeInvalidArgument, "labels[1].patient_label"},
		{"a patient label that is none", f.lab1Operator, both, []*v1.StudyLabels{studyLabels(pulledFirst, "Quince/01", "")}, connect.CodeInvalidArgument, "labels[0].patient_label"},
		{"a study label that is none", f.lab1Operator, both, []*v1.StudyLabels{studyLabels(pulledFirst, "Quince-01", "Mango 01^")}, connect.CodeInvalidArgument, "labels[0].study_label"},
		{"a study twice", f.lab1Operator, both, []*v1.StudyLabels{good, studyLabels(pulledFirst, "Quince-02", "")}, connect.CodeInvalidArgument, "names the study of labels[0] again"},
		{"one label for two studies", f.lab1Operator, both, []*v1.StudyLabels{good, studyLabels(pulledSecond, "Quince-01", "mango-01")}, connect.CodeInvalidArgument,
			"labels[1].study_label: is the label labels[0] gives another study"},
		{"more than one retrieve gives", f.lab1Operator, both, many, connect.CodeInvalidArgument, "a retrieve gives at most 200 studies their labels: split them"},
		{"a study not asked for", f.lab1Operator, both, []*v1.StudyLabels{good, studyLabels(pulledOther, "Quince-01", "")}, connect.CodeInvalidArgument,
			"labels[1].study_instance_uid: is a study the request does not ask for"},
		{"a study the condition does not match", f.lab1Operator, nil, []*v1.StudyLabels{studyLabels(pulledOther, "Quince-01", "")}, connect.CodeInvalidArgument,
			"labels[0].study_instance_uid: is a study the request does not ask for"},
	} {
		o := retrieveLabeled("", tt.uids, tt.labels...)(f.as(tt.as))
		if connect.CodeOf(o.err) != tt.code || !strings.Contains(fmt.Sprint(o.err), tt.msg) {
			t.Errorf("%s: %v, want %v saying %q", tt.what, o.err, tt.code, tt.msg)
		}
		for _, v := range []string{"1.2.840.99", "Quince", "Mango", "mango"} {
			if strings.Contains(fmt.Sprint(o.err), v) {
				t.Errorf("%s: the refusal repeats a value: %v", tt.what, o.err)
			}
		}
	}
	f.acceptLabels(t, "scanner", false)
	o := retrieveLabeled("", both, good)(f.as(f.lab1Operator))
	if connect.CodeOf(o.err) != connect.CodeFailedPrecondition || !strings.Contains(fmt.Sprint(o.err), "receiver scanner does not archive files under given labels (accept_given_labels)") {
		t.Errorf("a receiver that takes no given labels: %v", o.err)
	}
	if o := retrieveLabeled("", both)(f.as(f.lab1Operator)); o.err != nil {
		t.Errorf("the same retrieve without labels: %v", o.err)
	}
	if got := f.preparedStudies(t); len(got) != 0 {
		t.Errorf("the refused retrieves prepared %v", got)
	}
	jobs := mustCall[*v1.ListJobsResponse](t, "list the jobs", call(f.as(f.lab1Reader).jobs.ListJobs, &v1.ListJobsRequest{Tenant: "lab1"})).GetJobs()
	if len(jobs) != 1 {
		t.Errorf("%d jobs, want the one without labels", len(jobs))
	}
	if s := f.said(t); strings.Contains(s, "1.2.840.99.") || strings.Contains(s, "Quince") || strings.Contains(s, "Mango") {
		t.Errorf("a log or an event holds a UID or a refused label: %s", s)
	}
}

// TestRetrievePreparesTheLabelsGiven guards the way of a retrieve's labels: a
// study made by a retrieve waits for each before the job starts, for a list of
// studies and for a condition; the answer and the job's entry count them; the
// same request again answers the same; no original UID is in any answer, log,
// entry or event; and the job's entry holds no label.
func TestRetrievePreparesTheLabelsGiven(t *testing.T) {
	t.Parallel()
	for what, uids := range map[string][]string{"a list": {pulledFirst, pulledSecond}, "a condition": nil} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			f := newRetrieveLabelFixture(t, true)
			ask := retrieveLabeled("pull-1", uids, studyLabels(pulledSecond, "Quince-01", "Mango-02"), studyLabels(pulledFirst, "Quince-01", ""))
			first := mustCall[*v1.RetrieveResponse](t, "retrieve", ask(f.as(f.lab1Operator)))
			if first.GetLabeled() != 2 || first.GetStudies() != 2 {
				t.Errorf("the answer: %v", first)
			}
			again := mustCall[*v1.RetrieveResponse](t, "retrieve again", ask(f.as(f.lab1Operator)))
			if again.GetLabeled() != 2 || again.GetJob().GetId() != first.GetJob().GetId() {
				t.Errorf("the same request again answered %v", again)
			}
			got := f.preparedStudies(t)
			var labels []string
			for _, s := range got {
				if s.GetSource() != v1.PreparedSource_PREPARED_SOURCE_RETRIEVE || s.GetState() != v1.PreparedState_PREPARED_STATE_WAITING {
					t.Errorf("prepared: %v", s)
				}
				labels = append(labels, s.GetPatientLabel()+"/"+s.GetStudyLabel())
			}
			if len(got) != 2 || !strings.Contains(strings.Join(labels, " "), "Quince-01/Mango-02") {
				t.Errorf("prepared %v", labels)
			}
			var counted int
			for _, a := range f.tenantLog("lab1") {
				if a.Details["labeled"] == "2" && a.Object == first.GetJob().GetId() {
					counted++
				}
				if strings.Contains(fmt.Sprintf("%+v", a), "Quince-01") {
					t.Errorf("an entry holds a label: %+v", a)
				}
			}
			if counted != 1 {
				t.Errorf("%d entries of the job count its labels, want 1", counted)
			}
			if s := f.said(t) + fmt.Sprint(first, again, got); strings.Contains(s, "1.2.840.99.") {
				t.Errorf("an original UID is in what is said: %s", s)
			}
		})
	}
}

// TestRetrieveCorrectedAfterARefusal guards a request asked again with its
// idempotency key once its mistake is corrected: a label another study has
// refuses all of it, naming its place, and leaves nothing for the correction
// to meet.
func TestRetrieveCorrectedAfterARefusal(t *testing.T) {
	t.Parallel()
	f := newRetrieveLabelFixture(t, true)
	mustCall[*v1.CreatePreparedStudyResponse](t, "prepare another study", call(f.as(local).prepared.CreatePreparedStudy,
		&v1.CreatePreparedStudyRequest{Tenant: "lab1", PatientLabel: "Quince-09", StudyLabel: "Mango-09", StudyInstanceUid: pulledOther}))
	uids := []string{pulledFirst, pulledSecond}
	o := retrieveLabeled("pull-1", uids, studyLabels(pulledFirst, "Quince-01", "Mango-01"), studyLabels(pulledSecond, "Quince-09", "Mango-09"))(f.as(f.lab1Operator))
	if connect.CodeOf(o.err) != connect.CodeAlreadyExists && connect.CodeOf(o.err) != connect.CodeAborted || !strings.Contains(fmt.Sprint(o.err), "labels[1]: ") {
		t.Fatalf("a label another study has: %v", o.err)
	}
	if got := f.preparedStudies(t); len(got) != 1 {
		t.Fatalf("the refused retrieve left %v", got)
	}
	r := mustCall[*v1.RetrieveResponse](t, "the corrected retrieve", retrieveLabeled("pull-1", uids, studyLabels(pulledFirst, "Quince-02", "Mango-01"),
		studyLabels(pulledSecond, "Quince-02", "Mango-02"))(f.as(f.lab1Operator)))
	if got := f.preparedStudies(t); r.GetLabeled() != 2 || len(got) != 3 {
		t.Errorf("the corrected retrieve labeled %d and left %v", r.GetLabeled(), got)
	}
}
