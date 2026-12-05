// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestArchiveBrowserWalksFourLevels guards the browser of a tenant's archive:
// patients, a patient's studies, a study's series and a series' instances,
// each with the columns a person needs, in order (series by series number,
// instances by instance number), a pane that says what the selected row holds
// and where it came from, enter going down and esc coming back, at both small
// and large terminals.
func TestArchiveBrowserWalksFourLevels(t *testing.T) {
	for _, s := range []struct{ w, h int }{{80, 24}, {120, 40}} {
		r := newRig(t, s.w, s.h, addLab)
		r.key("enter", "enter", "c")
		r.expect("Patients of lab1  [2 rows]", "PATIENT", "STUDIES", "INSTANCES", "SIZE", "FIRST ARCHIVED",
			"pat-u7ltdkd4", "9,000", "3.0 GiB", "pat-b2c9m1xq", "enter studies",
			"─ pat-u7ltdkd4 ", "Holds     2 studies, 9,000 instance(s), 3.0 GiB", "first 2026-11-15 15:00:00")

		r.key("enter")
		r.expect("Studies of pat-u7ltdkd4  [2 rows]", "STUDY DATE", "MODALITIES", "stu-k9w0p4ra", "20260212", "CT,MR", "enter series",
			"storage main, received by scanne")

		r.key("enter")
		r.expect("Series of pat-u7ltdkd4/stu-k9w0p4ra  [3 rows]", "SERIES", "DESCRIPTION", "enter instances")
		var order []string
		for _, l := range r.lines() {
			for _, d := range []string{"localizer", "T2 flair", "T1 axial"} {
				if strings.Contains(l, "  "+d) && strings.HasPrefix(strings.TrimLeft(l, "> "), "ser-") {
					order = append(order, d)
				}
			}
		}
		if strings.Join(order, ",") != "localizer,T2 flair,T1 axial" {
			t.Errorf("the series are not in series order (1, 2, 3): %v", order)
		}
		r.expect("─ ser-f1abc ", "Series    MR series 1, \"localizer\"")

		r.key("enter")
		r.expect("Instances of ser-f1abc  [2 rows]", "NUMBER", "SOP CLASS", "MR Image Storage", "Explicit VR Little Endian", "whole", "enter header",
			"instance ser-f1abc-i001")
		lines := r.lines()
		i1, i2 := -1, -1
		for i, l := range lines {
			// The instance id is cut on 80 columns to make room for the size, so a
			// row is found by its number, which starts its column.
			f := strings.Fields(strings.TrimPrefix(l, ">"))
			if len(f) > 0 && f[0] == "1" && strings.Contains(l, "MR Image Storage") {
				i1 = i
			}
			if len(f) > 0 && f[0] == "2" && strings.Contains(l, "MR Image Storage") {
				i2 = i
			}
		}
		if i1 < 0 || i2 <= i1 {
			t.Errorf("the instances are not in number order: %d, %d", i1, i2)
		}

		r.key("enter")
		r.expect("Header of ser-f1abc-i001", "(0008,0016)", "(0020,0013)")
		r.key("esc")
		r.expect("Instances of ser-f1abc")
		r.key("esc")
		r.expect("Series of pat-u7ltdkd4/stu-k9w0p4ra")
		r.key("i")
		r.expect("Series pat-u7ltdkd4/stu-k9w0p4ra/ser-f1abc", "instances")
		r.expectRow("Number", "1")
		r.key("esc", "esc")
		r.expect("Studies of pat-u7ltdkd4")
		r.key("esc")
		r.expect("Patients of lab1")
		r.key("esc")
		r.expect("Tenant lab1", "─ Holds ", "Patients   2", "Studies    3", "Series     5", "Instances  12,345")
	}
}

// TestBrowserEmptyStatesSayWhatToDo guards the first thing a person sees in an
// archive that holds nothing yet: the patients list says what to do next.
func TestBrowserEmptyStatesSayWhatToDo(t *testing.T) {
	r := newRig(t, 100, 30, func(f *fakeserver.Server) { addTenants(f, 1) })
	r.key("enter", "enter", "c")
	r.expect("Patients of t000  [0 rows]", "no patient yet: nothing has been archived. Send a study to one of this tenant's receivers")
}

// TestTenantScreenSaysWhatItHoldsAndOffers guards the tenant screen: its state,
// what it holds, what waits for a decision, how its storage stands as a bar with
// the numbers beside it, and the keys grouped by what a person comes to do.
func TestTenantScreenSaysWhatItHoldsAndOffers(t *testing.T) {
	r := newRig(t, 100, 40, addLab)
	r.key("enter", "enter")
	r.expect("Tenant lab1", "● ready · sqlite database", "─ Holds ", "─ Waiting ", "1 file(s) in quarantine", "quarantine below",
		"─ Space ", "main   ", "░░░░░░░░░░ 0%", "of 100.0 GiB", "─ Nodes ", "scanner1",
		"Explore", "catalog", "Data in", "receivers", "quarantine", "Care", "status", "Admin", "grants")
	r.refuse("c catalog", "r receivers", "h quarantine", "g grants")
}

// TestQuarantineListSaysWhyAndWhatEachDecisionDoes guards the decision on a held
// file: the list says why the selected file is held, what releasing and
// rejecting each do, and how many loaded files each reason holds; the file's
// screen says the same before the form that asks.
func TestQuarantineListSaysWhyAndWhatEachDecisionDoes(t *testing.T) {
	r := newRig(t, 120, 40, addLab)
	r.key("enter", "enter", "h")
	r.expect("Quarantine of lab1  [1 row]", "enter decide", "─ q-0001 ", "Why      the bytes are not a DICOM file", "Release  choose release in the actions: the file goes through the pipeline again",
		"Reject   d: its bytes are removed for good", "$ nopacs quarantine list lab1")
	r.key("enter")
	r.expect("Quarantined file q-0001", "─ The two decisions ")
	r.expectRow("Means", "the bytes are not a DICOM file")
	r.expectRow("Release", "choose release in the actions: the file goes")
	r.expectRow("d reject", "its bytes are removed for good")
	r.key("r")
	r.expect("Release q-0001", "checked as it was the first time")
}

// TestReceiverListSaysWhoMaySendAndWhatToFix guards the receivers screen: for the
// selected receiver where it listens, who may send, and for one that is down what
// to do about it.
func TestReceiverListSaysWhoMaySendAndWhatToFix(t *testing.T) {
	r := newRig(t, 120, 40, addLab)
	r.key("enter", "enter", "r")
	r.expect("Receivers of lab1", "─ scanner1 ", "Receives  DICOM on port 11199, AE title NOPACS", "Into      storage main",
		"May send  nobody may send: no caller is listed", "$ nopacs receiver list lab1")
}

// TestReceptionsPaneCountsByStep guards the receptions list: the selected
// reception's counts in words, and the loaded receptions by step as bars with
// the numbers beside them.
func TestReceptionsPaneCountsByStep(t *testing.T) {
	r := newRig(t, 120, 30, func(f *fakeserver.Server) {
		addLab(f)
		for i, step := range []v1.ReceptionStep{v1.ReceptionStep_RECEPTION_STEP_DONE, v1.ReceptionStep_RECEPTION_STEP_DONE, v1.ReceptionStep_RECEPTION_STEP_RECEIVING} {
			f.AddReception("lab1", &v1.Reception{Id: "rc-" + string(rune('a'+i)), Receiver: "scanner1", Step: step,
				Counts: &v1.ReceptionCounts{FilesReceived: 1200, FilesArchived: 1190, FilesQuarantined: 10}, StartTime: timestamp(-i)})
		}
	})
	r.key("enter", "enter", "R")
	r.expect("Receptions of lab1", "─ rc-a ", "1,200 received, 1,190 archived", "10 quarantined", "By step   done      ██████████ 2",
		"(3 rows loaded)", "$ nopacs reception list lab1")
}
