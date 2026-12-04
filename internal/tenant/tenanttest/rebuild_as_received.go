// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testRebuildAsReceived guards that a rebuilt catalog holds the as-received
// flag of its series and studies as the instances it was built from say,
// whatever the catalog it replaces held: the flags are worked out again
// when the shadow is finished, for every series and study in it. The catalog
// in use holds a study of two series archived as received and a study
// archived de-identified; the shadow is built from storages that hold one
// of the first study's series de-identified and the second study's
// instance as received, and after the activation the flags are those of
// the shadow's instances.
func testRebuildAsReceived(e *renv) {
	e.createReceiver("recv", "store", 11112)
	v1, _, err := e.p.CreateProfileVersion(e.ctx, newVersion("research", "one"), at(0), e.audit(), nil)
	e.ok("CreateProfileVersion", err)
	e.finish(e.archive("recv", 1, 2, 1, 0, at(-7200), "stu-1"))
	e.profile = v1.Ref()
	e.finish(e.archive("recv", 2, 1, 1, 500, at(-3600), "stu-2"))
	flag := func(study, series string) (bool, bool) {
		e.Helper()
		sc, err := e.p.CatalogSeries(e.ctx, label.Path{Patient: "pat-01", Study: study, Series: series})
		e.ok("CatalogSeries", err)
		se, err := e.p.CatalogStudy(e.ctx, "pat-01", study)
		e.ok("CatalogStudy", err)
		return sc.AsReceived, se.AsReceived
	}
	first, second, third := "ser-"+uidOf(2, 100), "ser-"+uidOf(2, 101), "ser-"+uidOf(2, 200)
	for _, c := range []struct {
		study, series string
		seriesWant    bool
		studyWant     bool
	}{{"stu-1", first, true, true}, {"stu-1", second, true, true}, {"stu-2", third, false, false}} {
		if sc, se := flag(c.study, c.series); sc != c.seriesWant || se != c.studyWant {
			e.Fatalf("before the rebuild %s of %s is as received %v and its study %v, want %v and %v", c.series, c.study, sc, se,
				c.seriesWant, c.studyWant)
		}
	}

	e.createRebuild("rb-1", tenant.RebuildReplace)
	w := e.claimRebuild(at(10))
	shadow := e.liveSeries()
	for i := range shadow {
		for j := range shadow[i].instances {
			switch shadow[i].series.SeriesUID {
			case uidOf(2, 100):
				shadow[i].instances[j].Profile = v1.Ref()
			case uidOf(2, 200):
				shadow[i].instances[j].Profile = tenant.ProfileRef{}
			}
		}
	}
	e.build(w, shadow, 1000)
	_, err = e.p.ActivateCatalog(e.ctx, w.Fence(), at(30))
	e.ok("ActivateCatalog", err)
	for _, c := range []struct {
		study, series string
		seriesWant    bool
		studyWant     bool
	}{{"stu-1", first, false, true}, {"stu-1", second, true, true}, {"stu-2", third, true, true}} {
		if sc, se := flag(c.study, c.series); sc != c.seriesWant || se != c.studyWant {
			e.Errorf("after the rebuild %s of %s is as received %v and its study %v, want %v and %v", c.series, c.study, sc, se,
				c.seriesWant, c.studyWant)
		}
	}
}
