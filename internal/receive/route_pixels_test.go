// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestRouteProfilePixelRulesDecideItsImages guards that an archive rule's
// profile runs in place of the receiver's, pixel rules included: under a
// receiver whose profile fills a rectangle of every image, a route whose
// profile has no pixel rule holds an ultrasound image as burned_in_risk
// (nothing archived, never archived unfilled), while a route whose profile
// has its own pixel rule archives it. The tenant may therefore name a profile
// with weaker pixel rules than the receiver's: the check at reception, not a
// comparison of profiles, keeps an at-risk image from being archived.
func TestRouteProfilePixelRulesDecideItsImages(t *testing.T) {
	weak := tenant.ProfileRef{Name: "weak", Version: 1}
	t.Run("a route profile without pixel rules holds the image", func(t *testing.T) {
		e := newEnv(t, envOptions{deid: &deidOptions{doc: pixelDoc(fillRule())}, routing: &tenant.RuleSet{
			Archive: []tenant.ArchiveRule{{Name: "weak", Storage: "main", Profile: weak, When: `calling_ae == "LAB-A"`}},
		}})
		e.storeProfile(weak, basicProfile())
		e.sendAs("LAB-A", "jpeg_3frame_nobot.dcm")
		e.waitFor("the hold", 2*time.Second, func() bool { return len(e.held()) == 1 })
		q := e.held()[0]
		if q.Reason != tenant.QuarantineBurnedInRisk || q.Details["cause"] != "modality" || !q.ContentKept {
			t.Fatalf("held %s %v, kept %v", q.Reason, q.Details, q.ContentKept)
		}
		for _, r := range e.receptions() {
			if r.Counts.FilesArchived != 0 {
				t.Errorf("a reception archived %d files under a profile with no pixel rule", r.Counts.FilesArchived)
			}
		}
	})
	t.Run("a route profile with a pixel rule archives the image", func(t *testing.T) {
		e := newEnv(t, envOptions{deid: &deidOptions{doc: pixelDoc()}, routing: &tenant.RuleSet{
			Archive: []tenant.ArchiveRule{{Name: "fills", Storage: "main", Profile: weak, When: `calling_ae == "LAB-A"`}},
		}})
		e.storeProfile(weak, pixelDoc(&v1.PixelRule{Name: "fill", Action: fillRule().Action}))
		e.sendAs("LAB-A", "jpeg_3frame_nobot.dcm")
		r := e.settle(1)[0]
		if !done(r) || r.Counts.FilesArchived != 1 || len(e.held()) != 0 {
			t.Fatalf("the reception: %s, %+v, held %d", r.State, r.Counts, len(e.held()))
		}
	})
}
