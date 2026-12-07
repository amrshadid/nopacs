// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testSearchExtraMadeBuiltIn guards a tenant holding an extra attribute
// that a later release made built in (written here by hand, as an upgrade
// leaves it): its searches keep being answered, the keyword naming the
// built-in field, and the tenant's other extra attributes answer as before.
// Left in the registry, the keyword would be held twice and every search of
// the tenant would fail.
func testSearchExtraMadeBuiltIn(e *penv, h SearchHooks) {
	_, _, err := e.addExtra("sx-1", "ContrastBolusAgent")
	e.ok("AddSearchExtra", err)
	e.extraTenant(1, extraFixture, tenant.ProfileRef{})
	h.Exec(e.T, e.p, `INSERT INTO `+search.ExtraDefinitions+` (attr_no, field, kind, state, added, added_by)
		SELECT 2, 'Modality', ?, ?, added, added_by FROM `+search.ExtraDefinitions+` WHERE attr_no = 1`, search.KindCode, search.ExtraReady)
	if _, ok := e.extraNamed("Modality"); !ok {
		e.Fatal("the attribute written by hand is not listed: the case proves nothing")
	}
	e.wantExtraFound("an extra attribute built in now", `Modality == "CT"`, "pat-b/stu-1/ct")
	e.wantExtraFound("an extra attribute built in now", `ContrastBolusAgent == "Gadovist"`, "pat-a/stu-1/t2")
}
