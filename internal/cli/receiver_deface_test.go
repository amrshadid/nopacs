// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestDefacingTexts guards how defacing reads: a series removed with its
// voxels, not removed with the reason, and a dash for no record; the table's
// cell says yes, no with the reason, or a dash; each --deface word is a
// mode and any other is refused. Without them a person could not tell
// whether a series kept its face.
func TestDefacingTexts(t *testing.T) {
	removed := &v1.Defacing{Defaced: true, VoxelsChanged: 1200, HeadOverlap: 0.987}
	tilted := &v1.Defacing{Reason: "tilt"}
	if got := defacingText(removed); !strings.Contains(got, "face removed") || !strings.Contains(got, "1200 voxels") || !strings.Contains(got, "0.99") {
		t.Errorf("a defaced series reads %q", got)
	}
	if got := defacingText(tilted); got != "not removed: tilt; archived as it came" {
		t.Errorf("a series not defaced reads %q", got)
	}
	if got := defacingText(&v1.Defacing{Reason: "partly_defaced", VoxelsChanged: 9}); strings.Contains(got, "not removed") || !strings.Contains(got, "some of its images only") {
		t.Errorf("a series defaced but for its scout reads %q", got)
	}
	if defacingText(nil) != "-" || defacedCell(nil) != "-" || defacedCell(removed) != "yes" || defacedCell(tilted) != "no (tilt)" {
		t.Errorf("the cells read %q %q %q", defacedCell(nil), defacedCell(removed), defacedCell(tilted))
	}
	for word, want := range defaceModes {
		if got, err := parseDeface(word); err != nil || got != want || (word != "follow" && defaceText(got) != word) {
			t.Errorf("--deface %s: %v, %v", word, got, err)
		}
	}
	if _, err := parseDeface("always"); err == nil {
		t.Error("--deface always was taken")
	}
}

// TestViewSummarySaysWhatDefacingDid guards the series summary the view
// tools answer: a series with a record says whether its face was removed,
// and one without carries no defacing member, so a model is never told of a
// defacing that did not run.
func TestViewSummarySaysWhatDefacingDid(t *testing.T) {
	s := &viewSeries{defacing: &v1.Defacing{Defaced: true, VoxelsChanged: 7}}
	if got, _ := s.summary(seriesRef{})["defacing"].(string); !strings.HasPrefix(got, "face removed") {
		t.Errorf("the summary says %q", got)
	}
	if _, ok := (&viewSeries{}).summary(seriesRef{})["defacing"]; ok {
		t.Error("a series with no record carries a defacing member")
	}
}
