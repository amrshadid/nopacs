// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testEndOpenLinks guards EndOpenLinks: every study link and every package
// that is open is revoked at the time given, with the event of a revocation,
// and counted; one revoked before keeps its time and is told of once; one
// that expired, and a package that is gone, are left as they are; and run
// again it ends none.
func testEndOpenLinks(e *xenv) {
	a, _ := e.setupTwo()
	se, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-1")
	e.ok("CatalogStudy", err)
	for i, id := range []string{"lnk-a", "lnk-b", "lnk-revoked", "lnk-expired"} {
		l := newStudyLink(id, i, se)
		if id == "lnk-expired" {
			l.Expires = at(150)
		}
		e.makeStudyLink(l, 50+i)
	}
	_, err = e.p.RevokeStudyLink(e.ctx, "lnk-revoked", at(120), e.audit())
	e.ok("RevokeStudyLink", err)
	for i, id := range []string{"pkg-a", "pkg-revoked", "pkg-gone"} {
		e.makePackage(id, i, a.files[0])
	}
	_, err = e.p.RevokePackage(e.ctx, "pkg-revoked", at(130), e.audit())
	e.ok("RevokePackage", err)
	_, err = e.p.SetPackageState(e.ctx, "pkg-gone", tenant.PackageStateChange{State: tenant.PackageGone, Reason: "its data was deleted", At: at(140)})
	e.ok("SetPackageState", err)

	links, packages, err := e.rs.EndOpenLinks(e.ctx, at(200))
	e.ok("EndOpenLinks", err)
	if links != 2 || packages != 1 {
		e.Errorf("EndOpenLinks ended %d study links and %d packages, want 2 and 1", links, packages)
	}
	for id, want := range map[string]int{"lnk-a": 200, "lnk-b": 200, "lnk-revoked": 120, "lnk-expired": 0} {
		l, err := e.p.StudyLink(e.ctx, id)
		e.ok("StudyLink "+id, err)
		if (want == 0) != l.Revoked.IsZero() || (want != 0 && !l.Revoked.Equal(at(want))) {
			e.Errorf("%s is revoked at %v, want second %d (0 is never)", id, l.Revoked, want)
		}
	}
	for id, want := range map[string]int{"pkg-a": 200, "pkg-revoked": 130, "pkg-gone": 0} {
		p, err := e.p.Package(e.ctx, id)
		e.ok("Package "+id, err)
		if (want == 0) != p.Revoked.IsZero() || (want != 0 && !p.Revoked.Equal(at(want))) {
			e.Errorf("%s is revoked at %v, want second %d (0 is never)", id, p.Revoked, want)
		}
	}
	if got := e.linkEvents(tenant.EventStudyLinkRevoked); got != "lnk-revoked,lnk-a,lnk-b" {
		e.Errorf("the revoked events name %q", got)
	}
	e.wantDownloadEvents(tenant.EventDownloadRevoked, "pkg-revoked", "pkg-a")
	if links, packages, err := e.rs.EndOpenLinks(e.ctx, at(300)); err != nil || links != 0 || packages != 0 {
		e.Errorf("run again EndOpenLinks ended %d and %d (%v), want none", links, packages, err)
	}
}
