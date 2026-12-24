// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tests of the marks of passes over every series (tenant.PassMarks).

// wantPassEnded fails unless PassEnded answers want for the pass named.
func (e *renv) wantPassEnded(pass string, want bool) {
	e.Helper()
	got, err := e.p.PassEnded(e.ctx, pass)
	e.ok("PassEnded", err)
	if got != want {
		e.Fatalf("PassEnded(%s) = %v, want %v", pass, got, want)
	}
}

// testRebuildClearsPasses guards the marks of passes ended: none at first;
// a pass marked is ended, the other not; marked again it stays ended; a name
// not a pass is refused; and a rebuild's catalog made the one in use clears
// every mark, its series' metadata being of any form.
func testRebuildClearsPasses(e *renv) {
	e.rebuildSetup()
	e.wantPassEnded(tenant.PassFrames, false)
	e.wantPassEnded(tenant.PassUpgrade, false)
	_, err := e.p.PassEnded(e.ctx, "scrub")
	e.wantKind("PassEnded of a name not a pass", err, fault.Invalid)
	e.wantKind("MarkPassEnded of a name not a pass", e.p.MarkPassEnded(e.ctx, "scrub", at(5)), fault.Invalid)
	e.ok("MarkPassEnded", e.p.MarkPassEnded(e.ctx, tenant.PassFrames, at(5)))
	e.ok("MarkPassEnded again", e.p.MarkPassEnded(e.ctx, tenant.PassFrames, at(6)))
	e.wantPassEnded(tenant.PassFrames, true)
	e.wantPassEnded(tenant.PassUpgrade, false)
	e.ok("MarkPassEnded", e.p.MarkPassEnded(e.ctx, tenant.PassUpgrade, at(7)))
	e.wantPassEnded(tenant.PassDefacing, false)
	e.ok("MarkPassEnded", e.p.MarkPassEnded(e.ctx, tenant.PassDefacing, at(8)))
	e.wantPassEnded(tenant.PassDefacing, true)
	e.createRebuild("rb-1", tenant.RebuildReplace)
	w := e.claimRebuild(at(10))
	e.build(w, e.liveSeries(), 1000)
	_, err = e.p.ActivateCatalog(e.ctx, w.Fence(), at(30))
	e.ok("ActivateCatalog", err)
	e.wantPassEnded(tenant.PassFrames, false)
	e.wantPassEnded(tenant.PassUpgrade, false)
	e.wantPassEnded(tenant.PassDefacing, false)
}

// testSidecarsUnrecorded guards SidecarsUnrecorded: a series committed with
// its metadata digest is not listed; once its digest is dropped it is, with
// its labels, Series Instance UID and storage; listed after its own UID it
// is not; a page outside 1 to 1000 is refused.
func testSidecarsUnrecorded(e *renv) {
	e.replicaSetup()
	seriesUID := uidOf(2, 910)
	a := e.arrive(seriesUID, 20, 30)
	a.c.SidecarSHA256 = sum(500)
	e.ok("commit with a metadata digest", a.commit(31))
	listed := func(after string) []tenant.CatalogSeries {
		e.Helper()
		page, err := e.p.SidecarsUnrecorded(e.ctx, after, 10)
		e.ok("SidecarsUnrecorded", err)
		var out []tenant.CatalogSeries
		for _, s := range page {
			if s.SeriesUID == seriesUID {
				out = append(out, s)
			}
		}
		return out
	}
	if got := listed(""); len(got) != 0 {
		e.Fatalf("a series with its metadata digest is listed as lost: %+v", got)
	}
	if dropped, err := e.p.ForgetSidecar(e.ctx, seriesUID, "store"); err != nil || !dropped {
		e.Fatalf("ForgetSidecar = %v, %v; want the digest dropped", dropped, err)
	}
	got := listed("")
	want := label.Path{Patient: "pat-01", Study: "stu-1", Series: "ser-" + seriesUID}
	if len(got) != 1 || got[0].PatientLabel != want.Patient || got[0].StudyLabel != want.Study || got[0].Label != want.Series ||
		got[0].Storage != "store" {
		e.Fatalf("the series whose digest is lost is listed as %+v, want its labels %v on store", got, want)
	}
	if got := listed(seriesUID); len(got) != 0 {
		e.Fatalf("listed after its own UID the series is %+v", got)
	}
	_, err := e.p.SidecarsUnrecorded(e.ctx, "", 0)
	e.wantKind("SidecarsUnrecorded of a page of none", err, fault.Invalid)
	_, err = e.p.SidecarsUnrecorded(e.ctx, "", tenant.MaxUnrecordedPage+1)
	e.wantKind("SidecarsUnrecorded of a page past the most", err, fault.Invalid)
}
