// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"
)

// samplePlan is a plan with every part: counts, bytes, notes, a sample, a
// token, and the mark that the program counted it itself.
func samplePlan() planView {
	return planView{
		heading:  "Download 3 patients to ./out",
		counts:   []planCount{{"Patients", 3, ""}, {"Studies", 12, ""}, {"Files", 12345, "files"}, {"Already whole", 0, "files"}},
		bytes:    5 << 30,
		hasBytes: true,
		notes: []string{
			"excluded: pat-a/stu-3 (40 files)",
			"pat-z/stu-9 took nothing out: it is not among the patients chosen, so nothing of it was going to be downloaded anyway",
		},
		sample:       [][]string{{"PATIENT", "STUDY", "FILES"}, {"pat-a", "stu-1", "1,200"}, {"pat-b", "stu-7", "8"}},
		token:        "pv-7",
		computedHere: true,
	}
}

// TestPlanPanelDrawsEveryPart guards the plan renderer at 80 and 200
// columns with color off, as NO_COLOR draws it: each count's number starts
// in one column after the labels (numbers sit at the left like every
// column), counts have thousands separators, the bytes are in a binary unit
// with the exact count beside them, notes wrap under their dash, the sample
// is a table whose cells start at the left, and the source of the numbers is
// said.
func TestPlanPanelDrawsEveryPart(t *testing.T) {
	for _, w := range []int{80, 200} {
		lines := planLines(styler{}, samplePlan(), w)
		text := strings.Join(lines, "\n")
		for _, want := range []string{
			"Download 3 patients to ./out", "Patients       3", "Files          12,345 files", "Size           5.0 GiB (5,368,709,120 bytes)",
			"- excluded: pat-a/stu-3 (40 files)", "PATIENT  STUDY  FILES", "pat-a    stu-1  1,200",
			"preview pv-7", "counted by this program from the catalog",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("at %d columns the plan does not show %q:\n%s", w, want, text)
			}
		}
		col := -1
		for _, l := range lines {
			for _, label := range []string{"Patients ", "Studies ", "Files ", "Already whole ", "Size "} {
				if !strings.HasPrefix(l, label) {
					continue
				}
				at := len(l) - len(strings.TrimLeft(l[len(label):], " "))
				if col >= 0 && at != col {
					t.Errorf("at %d columns the numbers start in different columns: %q", w, l)
				}
				col = at
			}
		}
		for _, l := range lines {
			if width(l) > w {
				t.Errorf("a line is %d cells wide at %d columns: %q", width(l), w, l)
			}
			if strings.Contains(l, "\x1b[") {
				t.Errorf("a line has color with color off: %q", l)
			}
		}
		if w == 80 {
			// The long note wraps under its dash.
			i := strings.Index(text, "- pat-z/stu-9")
			if i < 0 || !strings.Contains(text[i:], "\n  ") {
				t.Errorf("the long note does not wrap under its dash:\n%s", text)
			}
		}
	}
}

// TestPlanPanelLeavesOutWhatIsAbsent guards a plan with counts only: no
// size, no notes, no sample, no token and no mark are drawn, and a size
// under 1 KiB is not repeated in bytes.
func TestPlanPanelLeavesOutWhatIsAbsent(t *testing.T) {
	text := strings.Join(planLines(styler{}, planView{counts: []planCount{{"Studies due now", 4, "studies"}}}, 80), "\n")
	if text != "Studies due now  4 studies" {
		t.Errorf("the plan is:\n%s", text)
	}
	text = strings.Join(planLines(styler{}, planView{hasBytes: true, bytes: 900}, 80), "\n")
	if text != "Size  900 B" {
		t.Errorf("a small size is drawn as %q", text)
	}
}

// TestPlanPanelSampleShrinksToFit guards a sample wider than the screen: its
// widest column is cut first so every line fits.
func TestPlanPanelSampleShrinksToFit(t *testing.T) {
	long := strings.Repeat("x", 120)
	for _, l := range sampleTable(styler{}, [][]string{{"A", "B"}, {long, "short"}}, 40) {
		if width(l) > 40 {
			t.Errorf("a sample line is %d wide: %q", width(l), l)
		}
		if !strings.Contains(l, "B") && !strings.Contains(l, "short") {
			t.Errorf("the narrow column was cut away: %q", l)
		}
	}
}
