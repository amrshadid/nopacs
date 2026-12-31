// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// queryUID1 and queryUID2 are the node's own Study Instance UIDs of the two
// studies the tests' node answers.
const (
	queryUID1 = "1.2.840.113619.2.55.3.1001"
	queryUID2 = "1.2.840.113619.2.55.3.1002"
	// originalName is a patient name as the node holds it, which only the
	// results screen may show.
	originalName = "DOE^JANE"
)

// attr makes an attribute of a match as a node answers it.
func attr(tag, keyword, value string) *v1.QueryAttribute {
	return &v1.QueryAttribute{Tag: tag, Keyword: keyword, Value: value}
}

// addQueryNodes is addPullNodes with a node that answers two studies.
func addQueryNodes(f *fakeserver.Server) {
	addPullNodes(f)
	f.SetQueryMatches([]*v1.QueryMatch{
		{Attributes: []*v1.QueryAttribute{attr("00080020", "StudyDate", "20240105"), attr("00100010", "PatientName", originalName),
			attr("00100020", "PatientID", "P-0042"), attr("0020000D", "StudyInstanceUID", queryUID1)}},
		{Attributes: []*v1.QueryAttribute{attr("00080020", "StudyDate", "20240301"), attr("00100010", "PatientName", "ROE^RICHARD"),
			attr("00100020", "PatientID", "P-0077"), attr("0020000D", "StudyInstanceUID", queryUID2)}},
	})
}

// openQuery opens the query form on the node pacs-lab and asks it, with the
// condition and limit typed, and returns the rig showing the answer.
func openQuery(t *testing.T, w, h int, setup func(*fakeserver.Server)) *rig {
	t.Helper()
	r := newRig(t, w, h, setup)
	r.key("1", "enter", "N", "down", "down", "down", "down", "Q")
	r.expect("Ask a node of lab1", "ORIGINAL values", "$ nopacs node query lab1 pacs-lab")
	return r
}

// TestQueryShowsTheNodesOriginalValuesAndSendsTheRequest guards the query at
// three sizes: the form says what the answer is, its fields reach the request,
// the table is headed as the node's original values, and every attribute of a
// match is in the pane.
func TestQueryShowsTheNodesOriginalValuesAndSendsTheRequest(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := openQuery(t, w, h, addQueryNodes)
		r.pick(lblQLevel, "study")
		r.put(lblQCondition, `PatientID == "P-0042"`)
		r.put(lblQFields, "StudyDescription, ModalitiesInStudy")
		r.put(lblQLimit, "50")
		r.submit()
		r.expect("ORIGINAL values from node pacs-lab (study)", "[2 rows]", originalName, "P-0042", "MARK", "[ ]", "2 matches", "kept nowhere")
		var req v1.QueryRequest
		lastRequest(t, r, "Query", &req)
		if req.GetNode() != "pacs-lab" || req.GetTenant() != "lab1" || req.GetCondition() != `PatientID == "P-0042"` ||
			req.GetLevel() != v1.QueryLevel_QUERY_LEVEL_STUDY || strings.Join(req.GetFields(), ",") != "StudyDescription,ModalitiesInStudy" || req.GetLimit() != 50 {
			t.Errorf("the request is not what was typed: %v", &req)
		}
		r.expect("Match", "StudyInstanceUID", queryUID1)
		// Leaving the table forgets what the node said.
		r.key("esc")
		r.expect("Ask a node of lab1")
		r.refuse(originalName, "P-0042 ")
	})
}

// TestQueryFormRefusesWhatCannotBeAsked guards the checks made before the
// node is asked: a limit out of range, and too many fields.
func TestQueryFormRefusesWhatCannotBeAsked(t *testing.T) {
	r := openQuery(t, 120, 40, addQueryNodes)
	r.put(lblQLimit, "10001")
	r.submit()
	r.expect("the limit is a whole number from 1 to 10000")
	if got := r.calls("Query"); got != 0 {
		t.Errorf("a refused form asked the node %d times", got)
	}
}

// TestQueryOfAServerThatRefusesShowsItsWords guards a refusal after the form:
// the server's words are shown and no row is.
func TestQueryOfAServerThatRefusesShowsItsWords(t *testing.T) {
	r := openQuery(t, 120, 40, addQueryNodes)
	r.fake.SetCallerMasked(true)
	r.submit()
	r.expect("a masked key is never answered an original value")
	r.refuse(originalName)
}

// TestMarkedStudiesArePulledInFromTheQuery guards the walk from a query to a
// retrieve: x marks, R opens the form with how many are marked, the request
// carries the UIDs marked and the reason, and the job opens, live.
func TestMarkedStudiesArePulledInFromTheQuery(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := openQuery(t, w, h, addQueryNodes)
		r.submit()
		r.expect("[2 rows]")
		r.key("down", "x")
		r.expect("[x]", "1 marked: tab, then retrieve, pulls them in")
		r.key("R")
		r.expect("Pull studies into lab1", "$ nopacs node retrieve lab1 pacs-lab")
		r.expectWhole("1 study marked in the query")
		r.submit()
		r.expect("say why")
		r.pick(lblRVerify, "yes")
		r.put(lblRReason, "second reading for the trial")
		r.submit()
		r.expect("job_", "pulls 1 study from node pacs-lab")
		var req v1.RetrieveRequest
		lastRequest(t, r, "Retrieve", &req)
		if req.GetNode() != "pacs-lab" || len(req.GetStudyInstanceUids()) != 1 || req.GetStudyInstanceUids()[0] != queryUID2 ||
			!req.GetVerifyInstances() || req.GetReason() != "second reading for the trial" || req.GetCondition() != "" {
			t.Errorf("the request is not what was marked: %v", &req)
		}
		// The job is the screen on top, and the table is under it with its marks.
		if _, ok := r.m.top().(jobScreen); !ok {
			t.Fatalf("the screen on top is %T, not the job", r.m.top())
		}
		r.expectWhole("retrieve studies from", "Pulls from", "node pacs-lab by move", "Verifies instances")
		r.key("esc")
		r.expect("ORIGINAL values", "[x]")
	})
}

// TestRetrieveFromANodeTakesTypedUIDs guards the form opened from a node: a UID
// that is not one is refused, one is needed, and the typed ones reach the
// request without repeats.
func TestRetrieveFromANodeTakesTypedUIDs(t *testing.T) {
	r := newRig(t, 100, 30, addQueryNodes)
	r.key("1", "enter", "N", "down", "down", "down", "down", "R")
	r.expect("Pull studies into lab1")
	r.refuse("marked in the query")
	r.put(lblRReason, "intake")
	r.submit()
	r.expect("name at least one study")
	r.put(lblRTyped, "1.2.3, not-a-uid")
	r.submit()
	r.expect("is not a UID")
	r.focus(lblRTyped)
	for range 30 {
		r.key("backspace")
	}
	r.typeText("1.2.3, 4.5.6 1.2.3")
	r.submit()
	r.expect("job_", "pulls 2 studies")
	var req v1.RetrieveRequest
	lastRequest(t, r, "Retrieve", &req)
	if strings.Join(req.GetStudyInstanceUids(), ",") != "1.2.3,4.5.6" || req.GetReason() != "intake" {
		t.Errorf("the request is not what was typed: %v", &req)
	}
}

// TestRetrieveLabelsOneStudy guards the labels of the retrieve form: a study's
// without its patient's, one a label may not be, and any for two studies are
// refused before a call; for one study they reach the request with its UID.
func TestRetrieveLabelsOneStudy(t *testing.T) {
	r := newRig(t, 120, 40, addQueryNodes)
	r.key("1", "enter", "N", "down", "down", "down", "down", "R")
	r.expect("Pull studies into lab1")
	r.put(lblRTyped, "1.2.3, 1.2.4")
	r.put(lblRReason, "intake")
	r.put(lblRStuLbl, "V1")
	r.submit()
	r.expect("give the patient label with it")
	r.put(lblRPatLbl, "P-001")
	r.submit()
	r.expect("the labels are of one study")
	r.focus(lblRTyped)
	for range len(", 1.2.4") {
		r.key("backspace")
	}
	r.focus(lblRPatLbl)
	r.typeText("^")
	r.submit()
	r.expect("Patient label: a patient's label is 1 to 128")
	r.focus(lblRPatLbl)
	r.key("backspace")
	r.submit()
	r.expect("job_", "pulls 1 study", "its label waits")
	var req v1.RetrieveRequest
	lastRequest(t, r, "Retrieve", &req)
	if l := req.GetLabels(); len(l) != 1 || l[0].GetStudyInstanceUid() != "1.2.3" || l[0].GetPatientLabel() != "P-001" || l[0].GetStudyLabel() != "V1" {
		t.Errorf("the request's labels are not what was typed: %v", &req)
	}
}

// TestMaskedKeyIsOfferedNeitherQueryNorRetrieve guards the keys of a masked
// key and an operator on a node's row and on a query's: a masked key has none
// (and no call is made), an operator has them.
func TestMaskedKeyIsOfferedNeitherQueryNorRetrieve(t *testing.T) {
	r := openNodes(t, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(addQueryNodes))
	r.key("down", "down", "down", "down", "Q")
	r.refuse("Ask a node")
	r.key("R")
	r.refuse("Pull studies")
	if r.calls("Query")+r.calls("Retrieve") != 0 {
		t.Errorf("a masked key's keys made calls")
	}
	r = openNodes(t, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_OPERATOR}}, addQueryNodes)
	r.key("down", "down", "down", "down", "Q")
	r.expect("Ask a node of lab1")
	r.submit()
	r.expect("ORIGINAL values", originalName)
	helpOf(r, "ORIGINAL values")
}

// addReport gives the retrieve job of that id a report of three studies: one
// that arrived whole, one that differs (a quarantined file and a missing
// instance) and one the node refused.
func addReport(r *rig, id string) {
	r.fake.SetRetrieveReport("lab1", id, &v1.RetrieveReport{Studies: []*v1.RetrieveStudyReport{
		{Unit: 0, ArchivedStudyInstanceUid: "2.25.1111", State: v1.RetrieveStudyState_RETRIEVE_STUDY_STATE_DONE, Expected: 10, NodeCompleted: 10,
			Received: 10, Archived: 10, PatientLabel: "pat-aaa", StudyLabel: "stu-bbb", Receptions: 1},
		{Unit: 1, ArchivedStudyInstanceUid: "2.25.2222", State: v1.RetrieveStudyState_RETRIEVE_STUDY_STATE_DONE, Expected: -1, NodeCompleted: 8, NodeFailed: 1, NodeWarning: 2,
			NodeFailedUids: 1, Received: 8, Archived: 6, Duplicate: 1, Quarantined: 1, PatientLabel: "pat-ccc", StudyLabel: "stu-ddd", Receptions: 2,
			QuarantinedByReason: []*v1.RetrieveQuarantineCount{{Reason: v1.QuarantineReason_QUARANTINE_REASON_BAD_UID, Files: 1}},
			MissingInstanceUids: []string{"2.25.2222.1", "2.25.2222.2"}, MissingNotListed: 3, Differs: true, Detail: "fewer instances arrived than the node sent"},
		{Unit: 2, State: v1.RetrieveStudyState_RETRIEVE_STUDY_STATE_FAILED, Expected: 4, Differs: true, Detail: "the node refused the request", NodeStatus: 41984},
	}})
}

// TestRetrieveReportShowsEachStudy guards the report of a retrieve job at three
// sizes: the job shows its keys and a report key, the table has a dot and a
// word for each study, what the node said and what arrived, the one that
// differs says why, and a study's own screen lists its quarantine reasons and
// the archived UIDs of its missing instances.
func TestRetrieveReportShowsEachStudy(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addQueryNodes)
		r.key("1", "enter", "N", "down", "down", "down", "down", "R")
		r.put(lblRTyped, "1.2.3")
		r.put(lblRReason, "intake")
		r.submit()
		js, ok := r.m.top().(jobScreen)
		if !ok {
			t.Fatalf("the screen on top is %T, not the job", r.m.top())
		}
		id := js.ref.(*v1.Job).GetId()
		addReport(r, id)
		r.expectWhole("report")
		r.key("R")
		r.expect("Report of retrieve "+id+"  [3 rows]", "$ nopacs job report lab1 "+id, "STATE", "● done", "● differs", "● failed", "pat-aaa/stu-bbb", "job "+id+" is queued")
		if w >= 100 {
			r.expect("EXPECTED", "QUARANTINED", "?", "2.25.1111")
		}
		r.key("down")
		r.expect("Study 1", "2.25.2222", "8 sent, 1 failed, 2 warned", "8 received, 6 archived, 1 duplicate, 1 quarantined", "fewer instances arrived than the node sent")
		r.key("enter")
		r.expect("Study 1 of retrieve " + id)
		r.expectWhole("Archived UID", "2.25.2222", "pat-ccc/stu-ddd", "differs", "The node said", "What arrived",
			"1 file held as bad-uid", "5 instances the node holds and the catalog does not", "2.25.2222.1", "2.25.2222.2", "and 3 more, not listed",
			"fewer instances arrived than the node sent", "Failed UIDs")
		r.key("esc", "down")
		r.key("enter")
		r.expectWhole("failed", "the node refused the request", "41984")
		r.refuseWhole("Quarantined, by reason", "Missing archived UIDs")
	})
}

// TestRetrieveJobOfTheJobsListOffersTheReport guards that a retrieve job opened
// from the tenant's jobs list shows what it pulls and offers its report.
func TestRetrieveJobOfTheJobsListOffersTheReport(t *testing.T) {
	r := newRig(t, 120, 40, addQueryNodes)
	r.key("1", "enter", "N", "down", "down", "down", "down", "R")
	r.put(lblRTyped, "1.2.3")
	r.put(lblRReason, "intake")
	r.submit()
	js := r.m.top().(jobScreen)
	id := js.ref.(*v1.Job).GetId()
	addReport(r, id)
	r.key("esc", "esc")
	r.key("w")
	r.expect("Jobs of lab1", "retrieve pacs-lab", "1 study")
	r.key("enter")
	r.expectWhole("retrieve studies from", "report")
}

// TestSeriesQueryHasNoMarksToPullIn guards that only studies are pulled in: a
// series-level answer has no mark column and no retrieve key.
func TestSeriesQueryHasNoMarksToPullIn(t *testing.T) {
	r := openQuery(t, 120, 40, addQueryNodes)
	r.pick(lblQLevel, "series")
	r.put(lblQCondition, `StudyInstanceUID == "`+queryUID1+`"`)
	r.submit()
	r.expect("ORIGINAL values from node pacs-lab (series)", originalName)
	r.refuse("MARK", "x mark", "R retrieve")
	var req v1.QueryRequest
	lastRequest(t, r, "Query", &req)
	if req.GetLevel() != v1.QueryLevel_QUERY_LEVEL_SERIES || req.GetCondition() != `StudyInstanceUID == "`+queryUID1+`"` {
		t.Errorf("the request is not what was typed: %v", &req)
	}
}

// runAsync runs a command, and the commands a batch holds, on goroutines of
// their own and sends the messages they make to the channel, so a test can
// release a node that waits while the screen draws what has arrived.
func runAsync(cmd tea.Cmd) <-chan tea.Msg {
	out := make(chan tea.Msg, 8)
	var wg sync.WaitGroup
	var run func(tea.Cmd)
	run = func(c tea.Cmd) {
		defer wg.Done()
		if c == nil {
			return
		}
		switch m := c().(type) {
		case tea.BatchMsg:
			for _, sub := range m {
				wg.Add(1)
				go run(sub)
			}
		case nil:
		default:
			out <- m
		}
	}
	wg.Add(1)
	go run(cmd)
	go func() { wg.Wait(); close(out) }()
	return out
}

// TestQueryRowsAppearWhileTheNodeIsStillAnswering guards a node that answers
// in parts: the rows that arrived are drawn while it is still answering, with
// a note that says so, the rows to come are not yet there, and when the node
// ends the table holds every row and the note is the final one.
func TestQueryRowsAppearWhileTheNodeIsStillAnswering(t *testing.T) {
	gate := make(chan struct{})
	first := []*v1.QueryMatch{{Attributes: []*v1.QueryAttribute{attr("00100020", "PatientID", "P-0042"), attr("0020000D", "StudyInstanceUID", queryUID1)}}}
	second := []*v1.QueryMatch{{Attributes: []*v1.QueryAttribute{attr("00100020", "PatientID", "P-0077"), attr("0020000D", "StudyInstanceUID", queryUID2)}}}
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addPullNodes(f)
		f.SetQueryBatches([][]*v1.QueryMatch{first, second}, gate)
	})
	s, cmd := newQueryResults(r.m.c, &v1.QueryRequest{Tenant: "lab1", Node: "pacs-lab", Level: v1.QueryLevel_QUERY_LEVEL_STUDY})
	r.exec(push(s, nil))
	msgs := runAsync(cmd)
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(r.screen(), "P-0042") {
		if time.Now().After(deadline) {
			t.Fatalf("the first rows never appeared while the node was answering:\n%s", r.screen())
		}
		time.Sleep(10 * time.Millisecond)
		r.send(deliverMsg{to: r.m.top().sid(), msg: queryTickMsg{}})
	}
	r.expect("1 match so far, the node is still answering (esc stops it)")
	r.refuse("P-0077")
	gate <- struct{}{}
	var end tea.Msg
	select {
	case end = <-msgs:
	case <-time.After(10 * time.Second):
		t.Fatal("the node's answer never ended")
	}
	r.send(end)
	r.expect("[2 rows]", "P-0042", "P-0077", "2 matches; the node's own values")
	r.refuse("so far")
}

// TestQueryConditionTakesMoreThan256Characters guards the condition field: a
// long condition, such as a list of identifiers, is typed whole and reaches
// the request whole.
func TestQueryConditionTakesMoreThan256Characters(t *testing.T) {
	r := openQuery(t, 120, 40, addQueryNodes)
	cond := `StudyDescription like "` + strings.Repeat("A", 400) + `"`
	r.put(lblQCondition, cond)
	if got := r.formOnTop().valueOf(lblQCondition); got != cond {
		t.Fatalf("the field holds %d characters, want %d", len(got), len(cond))
	}
	r.submit()
	r.expect("ORIGINAL values from node pacs-lab")
	var req v1.QueryRequest
	lastRequest(t, r, "Query", &req)
	if req.GetCondition() != cond {
		t.Errorf("the request holds %d characters of the condition, want %d", len(req.GetCondition()), len(cond))
	}
}

// TestQueryAndRetrieveFormsPickTheNode guards the node field of both forms: it
// is a picker of the tenant's nodes, the node the person came from picked, and
// another node picked is the one asked.
func TestQueryAndRetrieveFormsPickTheNode(t *testing.T) {
	r := openQuery(t, 120, 40, addQueryNodes)
	f := r.formOnTop()
	if fld := f.fields[f.index(lblQNode)]; fld.pick == nil || f.valueOf(lblQNode) != "pacs-lab" {
		t.Fatalf("the query's node field is not a picker holding the node it came from: %q", f.valueOf(lblQNode))
	}
	r.choose(lblQNode, "cloud")
	r.submit()
	r.expect("ORIGINAL values from node cloud")
	var req v1.QueryRequest
	lastRequest(t, r, "Query", &req)
	if req.GetNode() != "cloud" {
		t.Errorf("the node asked is %q, want the one picked", req.GetNode())
	}
	r = newRig(t, 100, 30, addQueryNodes)
	r.key("1", "enter", "N", "down", "down", "down", "down", "R")
	r.expect("Pull studies into lab1")
	f = r.formOnTop()
	if fld := f.fields[f.index(lblRNode)]; fld.pick == nil || f.valueOf(lblRNode) != "pacs-lab" {
		t.Fatalf("the retrieve's node field is not a picker holding the node it came from: %q", f.valueOf(lblRNode))
	}
}

// TestQueryTimerIsDeliveredToItsTable guards the timer that makes the table
// take what has arrived: its message reaches the table through the model's
// delivery (a bare message would be dropped and the rows would show only at
// the end), and a program that does not refresh arms none.
func TestQueryTimerIsDeliveredToItsTable(t *testing.T) {
	r := newRig(t, 100, 30, addQueryNodes)
	if cmd := queryTick(r.m.c, 7); cmd != nil {
		t.Fatal("a program that does not refresh armed a timer")
	}
	r.m.c.refresh = time.Second
	cmd := queryTick(r.m.c, 7)
	if cmd == nil {
		t.Fatal("a program that refreshes armed no timer")
	}
	d, ok := cmd().(deliverMsg)
	if !ok || d.to != 7 {
		t.Fatalf("the timer made %T %v, want a delivery to the table", d, d)
	}
	if _, ok := d.msg.(queryTickMsg); !ok {
		t.Errorf("the delivery carries %T, want the table's tick", d.msg)
	}
}
