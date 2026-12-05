// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// deidSetup is tenant t000 with the report the next refresh makes: three
// elements no rule named, one of a private creator the server withheld, from a
// run that could not read one series.
func deidSetup(f *fakeserver.Server) {
	addTenants(f, 1)
	f.SetCoverageRefresh("t000", &v1.CoverageReport{SeriesRead: 4, SeriesSkipped: 1, Instances: 40, InstancesRecorded: 38, DistinctElements: 3},
		[]*v1.CoverageElement{
			{Tag: "0008,0080", Vr: "LO", Instances: 40, Occurrences: 40},
			{Tag: "0029,xx10", Vr: "LO", PrivateCreator: "ACME CSA", Instances: 12, Occurrences: 24},
			{Tag: "0029,xx11", Vr: "UN", CreatorWithheld: true, Instances: 3, Occurrences: 3},
		})
}

// TestCoverageShowsTheReportAndRefreshAsksFirst guards the coverage screen: with
// no report it says so and how to build one; the refresh asks before it queues
// the job, sends the request the command sends, and the report that follows is
// drawn with its elements, a withheld creator as such, and a partial run said to
// be partial.
func TestCoverageShowsTheReportAndRefreshAsksFirst(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, deidSetup)
		r.key("enter", "enter", "C")
		r.expect("De-identification coverage of t000", "No coverage report yet; tab, then refresh, builds one")

		r.key("r")
		r.expect("Build the coverage report of t000", "reads the metadata file of every series once")
		before := r.calls("RefreshCoverage")
		r.key("enter")
		r.expect("choose yes to build the report")
		if r.calls("RefreshCoverage") != before {
			t.Fatalf("a refresh was sent before yes was chosen")
		}
		r.key("right", "enter")
		if r.calls("RefreshCoverage") != before+1 {
			t.Fatalf("the refresh was not sent")
		}
		r.expect("coverage job job_1 queued; the report follows it")
		r.expect("De-identification coverage of t000", "0008,0080", "0029,xx10", "ACME CSA", "(withheld)", "40", "24",
			"─ report ", "made 2026-11-17 15:00:00 +03:00,", "partial: 1 series could not be",
			"Series     ████████░░ 80%  4 of 5 read", "Instances  40 (38 with a record)", "Elements   3 without a rule")
		r.refuse("No coverage report yet")
	})
}

// TestCoverageRefreshRefusalIsShownOnTheForm guards a refresh the server refuses
// (one runs at a time): its reason is on the form, not only the bottom line.
func TestCoverageRefreshRefusalIsShownOnTheForm(t *testing.T) {
	r := newRig(t, 100, 30, deidSetup)
	r.fake.FailWithReason(nopacsv1connect.DeidServiceRefreshCoverageProcedure, fault.Precondition, "the tenant has a coverage job not ended; one runs at a time", "FAILED_PRECONDITION", 0)
	r.key("enter", "enter", "C", "r", "right", "enter")
	r.expect("Build the coverage report of t000", "one runs at a time")
}
