// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// weekdays are Monday to Friday.
var weekdays = []v1.Weekday{v1.Weekday_WEEKDAY_MONDAY, v1.Weekday_WEEKDAY_TUESDAY, v1.Weekday_WEEKDAY_WEDNESDAY, v1.Weekday_WEEKDAY_THURSDAY,
	v1.Weekday_WEEKDAY_FRIDAY}

// updateNode changes the named fields of lab1's node to n's as its admin.
func (f *nodeFixture) updateNode(n *v1.Node, paths ...string) outcome {
	return call(f.as(f.lab1Admin).nodes.UpdateNode, &v1.UpdateNodeRequest{Tenant: "lab1", Node: n, UpdateMask: mask(paths...)})
}

// TestNodePullWindowsAreKeptAndRefusedByName guards when and how fast
// studies are pulled in from a node, on the contract: a node answers the
// windows, the zone and the rate it was given; a change by a client that
// names none of them, one built before they were there, keeps them all; one
// that names them removes them; and each fault is refused with the field
// that has it named, a rate of the other kind of node among them.
func TestNodePullWindowsAreKeptAndRefusedByName(t *testing.T) {
	f := newNodeFixture(t)
	n := f.peerNode("pacs", "scanner")
	n.PullWindows = []*v1.PullWindow{{Days: weekdays, Start: "19:00", End: "06:00"},
		{Days: []v1.Weekday{v1.Weekday_WEEKDAY_SATURDAY, v1.Weekday_WEEKDAY_SUNDAY}, Start: "00:00", End: "24:00"}}
	n.PullTimeZone, n.MaxStudiesPerHour = "Europe/Paris", 40
	same := func(what string, got *v1.Node) {
		t.Helper()
		if !proto.Equal(&v1.Node{PullWindows: got.GetPullWindows(), PullTimeZone: got.GetPullTimeZone(), MaxStudiesPerHour: got.GetMaxStudiesPerHour()},
			&v1.Node{PullWindows: n.PullWindows, PullTimeZone: n.PullTimeZone, MaxStudiesPerHour: n.MaxStudiesPerHour}) {
			t.Errorf("%s: %v", what, got)
		}
	}
	same("as made", f.added(t, n))
	o := f.updateNode(&v1.Node{Name: "pacs", MaxAssociations: 3}, "max_associations")
	if o.err != nil {
		t.Fatal(o.err)
	}
	same("after a change that names none of them", o.res.(*v1.UpdateNodeResponse).GetNode())

	window := func(days []v1.Weekday, start, end string) *v1.Node {
		return &v1.Node{PullWindows: []*v1.PullWindow{{Days: days, Start: start, End: end}}}
	}
	for name, tc := range map[string]struct {
		n     *v1.Node
		path  string
		names string
	}{
		"no day":                  {window(nil, "19:00", "06:00"), "pull_windows", "node.pull_windows"},
		"no day of the week":      {window([]v1.Weekday{9}, "19:00", "06:00"), "pull_windows", "node.pull_windows[0].days"},
		"a day not said":          {window([]v1.Weekday{0}, "19:00", "06:00"), "pull_windows", "node.pull_windows[0].days"},
		"no time":                 {window(weekdays, "7pm", "06:00"), "pull_windows", "node.pull_windows[0].start"},
		"an end past the day":     {window(weekdays, "19:00", "24:30"), "pull_windows", "node.pull_windows[0].end"},
		"a window never open":     {window(weekdays, "19:00", "19:00"), "pull_windows", "node.pull_windows"},
		"no zone":                 {&v1.Node{PullTimeZone: "Mars/Base"}, "pull_time_zone", "node.pull_time_zone"},
		"bytes from a DICOM node": {&v1.Node{MaxBytesPerSecond: 10 << 20}, "max_bytes_per_second", "node.max_bytes_per_second"},
		"studies below none":      {&v1.Node{MaxStudiesPerHour: -1}, "max_studies_per_hour", "node.max_studies_per_hour"},
	} {
		tc.n.Name = "pacs"
		if o := f.updateNode(tc.n, tc.path); connect.CodeOf(o.err) != connect.CodeInvalidArgument || !strings.Contains(o.err.Error(), tc.names+":") {
			t.Errorf("%s: %v, want a refusal naming %s", name, o.err, tc.names)
		}
	}
	web := &v1.Node{Name: "cloud", Receiver: "pulled", MaxStudiesPerHour: 5, Type: &v1.Node_Dicomweb{Dicomweb: &v1.DicomwebNode{
		Url: "https://dicom.lab.example/dicom-web", Authentication: v1.StowAuthentication_STOW_AUTHENTICATION_NONE}}}
	if o := createNode(web)(f.as(f.lab1Admin)); connect.CodeOf(o.err) != connect.CodeInvalidArgument || !strings.Contains(o.err.Error(), "node.max_studies_per_hour:") {
		t.Errorf("studies an hour of a DICOMweb node: %v", o.err)
	}
	web.MaxStudiesPerHour, web.MaxBytesPerSecond = 0, 10<<20
	if got := f.added(t, web); got.GetMaxBytesPerSecond() != 10<<20 {
		t.Errorf("a DICOMweb node's byte rate: %v", got)
	}

	o = f.updateNode(&v1.Node{Name: "pacs"}, "pull_windows", "pull_time_zone", "max_studies_per_hour")
	if o.err != nil {
		t.Fatal(o.err)
	}
	if got := o.res.(*v1.UpdateNodeResponse).GetNode(); len(got.GetPullWindows()) != 0 || got.GetPullTimeZone() != "" || got.GetMaxStudiesPerHour() != 0 {
		t.Errorf("after a change that empties them: %v", got)
	}
}

// TestARetrieveSaysWhatItWaitsFor guards the answers of a retrieve made
// outside its node's window: the retrieve's own answer, the job's, the
// list's and the report's say it waits for its window and until when; a window
// that opens or is removed ends the wait at the next read, with nothing left
// of it; and once the node's studies an hour are begun, the wait for the rate
// is said the same way.
func TestARetrieveSaysWhatItWaitsFor(t *testing.T) {
	f := newNodeFixture(t)
	n := f.peerNode("pacs", "scanner")
	// t0, 09:30 on a Wednesday: the window opens at 19:00.
	n.PullWindows, n.PullTimeZone, n.MaxStudiesPerHour = []*v1.PullWindow{{Days: weekdays, Start: "19:00", End: "06:00"}}, "UTC", 1
	f.added(t, n)
	opens := time.Date(2026, 11, 18, 19, 0, 0, 0, time.UTC)
	o := call(f.as(f.lab1Operator).nodes.Retrieve, &v1.RetrieveRequest{Tenant: "lab1", Node: "pacs",
		StudyInstanceUids: []string{"1.2.840.99.1", "1.2.840.99.2"}, Reason: "trial intake"})
	if o.err != nil {
		t.Fatal(o.err)
	}
	made := o.res.(*v1.RetrieveResponse).GetJob()
	want := func(what string, j *v1.Job, reason string, until time.Time) {
		t.Helper()
		if j.GetReason() != reason || j.GetState() != v1.JobState_JOB_STATE_QUEUED && reason == "" ||
			(j.GetRetrieve().GetWaitsUntil() != nil) != !until.IsZero() || !until.IsZero() && !j.GetRetrieve().GetWaitsUntil().AsTime().Equal(until) {
			t.Errorf("%s: %s %q until %v, want %q until %v", what, j.GetState(), j.GetReason(), j.GetRetrieve().GetWaitsUntil().AsTime(), reason, until)
		}
	}
	read := func(what, reason string, until time.Time) {
		t.Helper()
		as := f.as(f.lab1Reader)
		one := call(as.jobs.GetJob, &v1.GetJobRequest{Tenant: "lab1", Id: made.GetId()})
		all := call(as.jobs.ListJobs, &v1.ListJobsRequest{Tenant: "lab1"})
		rep := call(as.jobs.GetJobReport, &v1.GetJobReportRequest{Tenant: "lab1", Id: made.GetId()})
		if one.err != nil || all.err != nil || rep.err != nil {
			t.Fatalf("%s: %v, %v, %v", what, one.err, all.err, rep.err)
		}
		want(what+", the job", one.res.(*v1.GetJobResponse).GetJob(), reason, until)
		want(what+", the list", all.res.(*v1.ListJobsResponse).GetJobs()[0], reason, until)
		want(what+", the report", rep.res.(*v1.GetJobReportResponse).GetJob(), reason, until)
	}
	want("the retrieve's answer", made, "waiting for its window", opens)
	read("outside the window", "waiting for its window", opens)
	if o := f.updateNode(&v1.Node{Name: "pacs"}, "pull_windows"); o.err != nil {
		t.Fatal(o.err)
	}
	read("the window removed", "", time.Time{})
	n.PullWindows[0].Start = "20:00"
	if o := f.updateNode(n, "pull_windows"); o.err != nil {
		t.Fatal(o.err)
	}
	read("the window later", "waiting for its window", opens.Add(time.Hour))
	f.advance(opens.Add(time.Hour).Sub(f.now()))
	read("the window open", "", time.Time{})
	begun := f.now()
	if err := f.pipelineOf("lab1").StartRetrieveStudy(ctx, made.GetId(), 0, "", begun); err != nil {
		t.Fatal(err)
	}
	read("the hour's one study begun", "waiting for its node's studies an hour", begun.Add(time.Hour))
}
