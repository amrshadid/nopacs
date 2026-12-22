// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testSwitchEndsPreparedPackages guards the prepared packages of a tenant
// whose storage is switched to its replica. The converted copies are written
// to the primary's place only, so the swap ends every package that has some
// there, live or preparing, as gone with the reason that the storage was
// switched, in the swap's own transaction (a read then answers that reason,
// not a loss of bytes); a package made of the archived instances alone is not
// touched, since a replica holds them; and the copies of an ended package are
// found by the name the place now has, so their removal reads the place that
// holds them.
func testSwitchEndsPreparedPackages(e *renv) {
	e.createReceiver("recv", "store", 11112)
	a := e.archive("recv", 1, 2, 2, 0, at(0), "stu-1")
	e.finish(a)
	e.createStorage("copy")
	e.attach("copy", "store", 10)
	e.copyAll(20)
	c := &cenv{senv: e.senv}
	c.makePreparing("converted", 1, a.files[0])
	c.makePackage("plain", 2, a.files[1])
	e.ok("RecordPreparedMember", e.p.RecordPreparedMember(e.ctx, "converted", 0, tenant.PreparedMember{Size: 77, SHA256: sum(77), CRC32: 7}))
	c.wantPackage("converted", tenant.PackagePreparing, "")

	_, _, err := e.p.BeginSwitch(e.ctx, tenant.SwitchStart{ID: "sw-1", Primary: "store", Replica: "copy", Token: "tok-1", Now: at(30)}, e.audit(), nil)
	e.ok("BeginSwitch", err)
	c.wantPackage("converted", tenant.PackagePreparing, "")
	_, err = e.p.SwapStorages(e.ctx, tenant.SwitchSwap{ID: "sw-1", Now: at(40)}, e.serverAudit())
	e.ok("SwapStorages", err)

	c.wantPackage("converted", tenant.PackageGone, tenant.PackageGoneStorageSwitched)
	c.wantPackage("plain", tenant.PackageReady, "")
	c.wantDownloadEvents(tenant.EventDownloadGone, "converted")
	copies, err := e.p.PackagesWithPreparedBytes(e.ctx, at(50), 10)
	e.ok("PackagesWithPreparedBytes", err)
	if len(copies) != 1 || copies[0].ID != "converted" || copies[0].Storage != "copy" || copies[0].Why != tenant.PreparedEndGone {
		e.Errorf("the copies to remove after the swap are %+v, want the ended package's on the name the old place now has", copies)
	}
}
