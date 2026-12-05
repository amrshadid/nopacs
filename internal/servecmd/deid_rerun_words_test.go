// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/deidjob"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestReviseWordsNameThePixelRerun guards the audit method and reason of a
// re-run's revision: a pixel re-run's says pixels were blanked again under
// the version the instance had, never that a profile was re-run, and a
// profile re-run's keeps its own.
func TestReviseWordsNameThePixelRerun(t *testing.T) {
	ref := tenant.ProfileRef{Name: "research", Version: 2}
	method, reason := reviseWords(deidjob.Revision{JobID: "job_7", Profile: ref, Pixels: true})
	if method != "correction.pixel_rerun" || reason != "pixel re-run under research@2 (job job_7)" {
		t.Errorf("a pixel revision: %q, %q", method, reason)
	}
	method, reason = reviseWords(deidjob.Revision{JobID: "job_7", Profile: ref})
	if method != "correction.profile_rerun" || reason != "profile re-run research@2 (job job_7)" {
		t.Errorf("a profile revision: %q, %q", method, reason)
	}
}
