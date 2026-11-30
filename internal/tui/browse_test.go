package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestArchiveBrowserWalksFourLevels guards the browser of a tenant's archive:
// subjects, a subject's sessions, a session's scans and a scan's instances,
// each with the columns a person needs, in order (scans by series number,
// instances by instance number), a pane that says what the selected row holds
// and where it came from, enter going down and esc coming back, at both small
// and large terminals.
func TestArchiveBrowserWalksFourLevels(t *testing.T) {
	for _, s := range []struct{ w, h int }{{80, 24}, {120, 40}} {
		r := newRig(t, s.w, s.h, addLab)
		r.key("enter", "enter", "c")
		r.expect("Subjects of lab1  [2 rows]", "SUBJECT", "SESSIONS", "INSTANCES", "SIZE", "FIRST ARCHIVED",
			"sub-u7ltdkd4", "9,000", "3.0 GiB", "sub-b2c9m1xq", "enter sessions",
			"─ sub-u7ltdkd4 ", "Holds     2 session(s), 9,000 instance(s), 3.0 GiB", "first 2026-11-15 15:00:00")

		r.key("enter")
		r.expect("Sessions of sub-u7ltdkd4  [2 rows]", "STUDY DATE", "MODALITIES", "ses-k9w0p4ra", "20260212", "CT,MR", "enter scans",
			"storage main, received by scanne")

		r.key("enter")
		r.expect("Scans of sub-u7ltdkd4/ses-k9w0p4ra  [3 rows]", "SERIES", "DESCRIPTION", "enter instances")
		var order []string
		for _, l := range r.lines() {
			for _, d := range []string{"localizer", "T2 flair", "T1 axial"} {
				if strings.Contains(l, "  "+d) && strings.HasPrefix(strings.TrimLeft(l, "> "), "scan-") {
					order = append(order, d)
				}
			}
		}
		if strings.Join(order, ",") != "localizer,T2 flair,T1 axial" {
			t.Errorf("the scans are not in series order (1, 2, 3): %v", order)
		}
		r.expect("─ scan-f1abc ", "Series    MR series 1, \"localizer\"")

		r.key("enter")
		r.expect("Instances of scan-f1abc  [2 rows]", "NUMBER", "SOP CLASS", "MR Image Storage", "Explicit VR Little Endian", "whole", "enter header",
			"instance scan-f1abc-i001")
		lines := r.lines()
		i1, i2 := -1, -1
		for i, l := range lines {
			// The instance id is cut on 80 columns to make room for the size, so a
			// row is found by its number.
			if strings.Contains(l, " 1  MR Image Storage") {
				i1 = i
			}
			if strings.Contains(l, " 2  MR Image Storage") {
				i2 = i
			}
		}
		if i1 < 0 || i2 <= i1 {
			t.Errorf("the instances are not in number order: %d, %d", i1, i2)
		}

		r.key("enter")
		r.expect("Header of scan-f1abc-i001", "(0008,0016)", "(0020,0013)")
		r.key("esc")
		r.expect("Instances of scan-f1abc")
		r.key("esc")
		r.expect("Scans of sub-u7ltdkd4/ses-k9w0p4ra")
		r.key("i")
		r.expect("Scan sub-u7ltdkd4/ses-k9w0p4ra/scan-f1abc", "m instances")
		r.expectRow("Number", "1")
		r.key("esc", "esc")
		r.expect("Sessions of sub-u7ltdkd4")
		r.key("esc")
		r.expect("Subjects of lab1")
		r.key("esc")
		r.expect("Tenant lab1", "─ Holds ", "Subjects        2", "Sessions        3", "Scans           5", "Instances  12,345")
	}
}

// TestBrowserEmptyStatesSayWhatToDo guards the first thing a person sees in an
// archive that holds nothing yet: the subjects list says what to do next.
func TestBrowserEmptyStatesSayWhatToDo(t *testing.T) {
	r := newRig(t, 100, 30, func(f *fakeserver.Server) { addTenants(f, 1) })
	r.key("enter", "enter", "c")
	r.expect("Subjects of t000  [0 rows]", "no subject yet: nothing has been archived. Send a study to one of this tenant's receivers")
}

// TestTenantScreenSaysWhatItHoldsAndOffers guards the tenant screen: its state,
// what it holds, what waits for a decision, how its storage stands as a bar with
// the numbers beside it, and the keys grouped by what a person comes to do.
func TestTenantScreenSaysWhatItHoldsAndOffers(t *testing.T) {
	r := newRig(t, 100, 40, addLab)
	r.key("enter", "enter")
	r.expect("Tenant lab1", "● ready · sqlite database", "─ Holds ", "─ Waiting ", "1 file(s) in quarantine", "press h",
		"─ Space ", "main   ", "░░░░░░░░░░ 0%", "of 100.0 GiB", "─ Nodes ", "scanner1",
		"Explore", "c catalog", "Data in", "r receivers", "h quarantine", "Care", "t status", "Admin", "g grants")
}

// TestQuarantineListSaysWhyAndWhatEachDecisionDoes guards the decision on a held
// file: the list says why the selected file is held, what releasing and
// rejecting each do, and how many loaded files each reason holds; the file's
// screen says the same before the form that asks.
func TestQuarantineListSaysWhyAndWhatEachDecisionDoes(t *testing.T) {
	r := newRig(t, 120, 40, addLab)
	r.key("enter", "enter", "h")
	r.expect("Quarantine of lab1  [1 row]", "enter decide", "─ q-0001 ", "Why      the bytes are not a DICOM file", "Release  r: the file goes through the pipeline again",
		"Reject   d: its bytes are removed for good", "$ nopacs quarantine list lab1")
	r.key("enter")
	r.expect("Quarantined file q-0001", "─ The two decisions ")
	r.expectRow("Means", "the bytes are not a DICOM file")
	r.expectRow("r release", "the file goes through the pipeline again")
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
	r.key("enter", "enter", "e")
	r.expect("Receptions of lab1", "─ rc-a ", "1,200 received, 1,190 archived", "10 quarantined", "By step   done      ██████████ 2",
		"(3 rows loaded)", "$ nopacs reception list lab1")
}
