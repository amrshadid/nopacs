// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestNodeWindowsAreTypedShownAndRemoved guards when and how fast studies
// are pulled in from a node, in the program: the change form sends the
// windows, the zone and the studies an hour typed and names only them; the
// node's screen then says them; the form opened again holds them in the same
// words; emptied, they are removed; and the command drawn for each is the one
// that does the same.
func TestNodeWindowsAreTypedShownAndRemoved(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPullNodes)
		r.key("1", "enter", "N", "down", "down", "down", "down", "e")
		r.expect("Change node pacs-lab")
		r.put(lblNWindows, "mon-fri 19:00-06:00; sat,sun 00:00-24:00")
		r.put(lblNZone, "Europe/Paris")
		r.put(lblNStudies, "40")
		f := r.formOnTop()
		if got := f.cmdOf(f); !strings.Contains(got, `--pull-window "mon-fri 19:00-06:00" --pull-window "sat,sun 00:00-24:00" --pull-time-zone Europe/Paris --max-studies-per-hour 40`) &&
			!strings.Contains(got, `--pull-window 'mon-fri 19:00-06:00' --pull-window 'sat,sun 00:00-24:00' --pull-time-zone Europe/Paris --max-studies-per-hour 40`) {
			t.Errorf("the command is %q", got)
		}
		save := func(want string) *v1.Node {
			t.Helper()
			r.submit()
			r.expect("Every step passed", "> Save the change")
			r.key("enter")
			r.expect("Node pacs-lab")
			var req v1.UpdateNodeRequest
			lastRequest(t, r, "UpdateNode", &req)
			if got := strings.Join(req.GetUpdateMask().GetPaths(), ","); got != want {
				t.Errorf("the change names %q, want %q", got, want)
			}
			return req.GetNode()
		}
		n := save("pull_windows,pull_time_zone,max_studies_per_hour")
		if len(n.GetPullWindows()) != 2 || n.GetPullWindows()[0].GetEnd() != "06:00" || n.GetPullTimeZone() != "Europe/Paris" || n.GetMaxStudiesPerHour() != 40 {
			t.Errorf("the node sent is not what was typed: %v", n)
		}
		r.expectWhole("When and how fast", "mon-fri 19:00-06:00", "Europe/Paris", "at most 40 studies")

		r.key("e")
		f = r.formOnTop()
		if got := f.valueOf(lblNWindows); got != "mon-fri 19:00-06:00; sat,sun 00:00-24:00" {
			t.Errorf("the form opened again holds %q", got)
		}
		r.replace(lblNWindows, "")
		r.replace(lblNZone, "")
		r.replace(lblNStudies, "")
		f = r.formOnTop()
		if got := f.cmdOf(f); !strings.Contains(got, `--no-pull-windows --pull-time-zone "" --max-studies-per-hour 0`) {
			t.Errorf("the command that removes them is %q", got)
		}
		if n := save("pull_windows,pull_time_zone,max_studies_per_hour"); len(n.GetPullWindows()) != 0 || n.GetPullTimeZone() != "" || n.GetMaxStudiesPerHour() != 0 {
			t.Errorf("the change that removes them: %v", n)
		}
		r.expectWhole("at any time", "no bound")
	})
}

// TestARetrieveThatWaitsSaysUntilWhen guards the screen of a retrieve its
// node holds: it says what the studies wait for and when they may begin.
func TestARetrieveThatWaitsSaysUntilWhen(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addPullNodes(f)
		f.AddJob("lab1", &v1.Job{Id: "job_waits", State: v1.JobState_JOB_STATE_QUEUED, Reason: "waiting for its window",
			Kind: &v1.Job_Retrieve{Retrieve: &v1.RetrieveJob{Node: "pacs-lab", Receiver: "scanner1", Studies: 2, WaitsUntil: timestamp(5)}}})
	})
	r.key("1", "enter", "w", "enter")
	r.expect("Job job_waits")
	r.expectWhole("waiting for its window", "Waits until", "as the node is set now")
}

// TestARetrieveBegunAgainWaitsNoMore guards the screen of a job already
// running whose other studies waited: the event of a study pulled once the
// window opened is no step of the job, and the screen still reads it again
// and drops the wait.
func TestARetrieveBegunAgainWaitsNoMore(t *testing.T) {
	job := func(reason string, until *timestamppb.Timestamp) *v1.Job {
		return &v1.Job{Id: "job_waits", State: v1.JobState_JOB_STATE_RUNNING, Reason: reason,
			Kind: &v1.Job_Retrieve{Retrieve: &v1.RetrieveJob{Node: "pacs-lab", Receiver: "scanner1", Studies: 2, WaitsUntil: until}}}
	}
	var f *fakeserver.Server
	r := newRig(t, 120, 40, func(s *fakeserver.Server) {
		f = s
		addPullNodes(s)
		s.AddJob("lab1", job("waiting for its window", timestamp(5)))
	})
	r.key("1", "enter", "w", "enter")
	r.expectWhole("waiting for its window", "Waits until")
	f.AddJob("lab1", job("", nil))
	r.m.c.paused = false
	r.send(deliverMsg{to: r.m.top().sid(), msg: jobEventMsg{cursor: "c1", id: "job_waits", counts: &v1.JobCounts{}}})
	if v := r.screen(); strings.Contains(v, "waiting for its window") || strings.Contains(v, "Waits until") {
		t.Errorf("the job still waits on the screen:\n%s", v)
	}
}
