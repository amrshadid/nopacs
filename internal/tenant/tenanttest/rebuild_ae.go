// SPDX-License-Identifier: Apache-2.0

package tenanttest

import "github.com/amrshadid/nopacs/internal/tenant"

// testRebuildKeepsAETitles guards that a rebuilt study keeps the
// calling and called AE titles the metadata of its series carry, so a dry run
// after a rebuild still reads them.
func testRebuildKeepsAETitles(e *renv) {
	e.rebuildSetup()
	var shadow []liveSeries
	for _, s := range e.liveSeries() {
		s.series.Route.CallingAE, s.series.Route.CalledAE = "RB_CALLING", "RB_CALLED"
		shadow = append(shadow, s)
	}
	e.createRebuild("rb-1", tenant.RebuildReplace)
	w := e.claimRebuild(at(10))
	e.build(w, shadow, 1000)
	_, err := e.p.ActivateCatalog(e.ctx, w.Fence(), at(30))
	e.ok("ActivateCatalog", err)
	se, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-1")
	e.ok("CatalogStudy", err)
	labels, err := e.p.CatalogLabels(e.ctx, se.StudyUID, nil)
	e.ok("CatalogLabels", err)
	if r := labels.Study.Route; r.CallingAE != "RB_CALLING" || r.CalledAE != "RB_CALLED" {
		e.Errorf("the rebuilt study's AE titles are %q and %q, want those of its series", r.CallingAE, r.CalledAE)
	}
	got, err := e.p.RecentStudies(e.ctx, "recv", 10)
	if err == nil {
		for _, s := range got {
			if s.StudyLabel == "stu-1" && (s.Route.CallingAE != "RB_CALLING" || s.Route.CalledAE != "RB_CALLED") {
				e.Errorf("RecentStudies after the rebuild: %q and %q", s.Route.CallingAE, s.Route.CalledAE)
			}
		}
	}
}
