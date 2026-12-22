// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testReleasedUndefaced guards a release that archives a file undefaced
// (tenant.Release.Undefaced): of a file defacing holds, the reception it
// joins keeps its key (tenant.UndefacedKey) as released undefaced, and a
// second such release into the same reception adds its own; repeated on
// the file it released it is answered as it stands (a client asking again
// after a lost answer), as a plain repeat is; asked of a file released
// plainly it is a precondition failure; of a file held for another reason
// it is a precondition failure, the record still held.
func testReleasedUndefaced(e *penv) {
	e.createStorage("store")
	e.createReceiver("plain", "store", 11112)
	face := func(n int) tenant.QuarantinedFile {
		q := e.differentFile("plain", "", n)
		q.Reason, q.Details = tenant.QuarantineDefaceFailed, map[string]string{"cause": tenant.DefaceCauseAwaiting}
		q.KeptSHA256 = tenant.SHA256{}
		return q
	}
	a, b, other, plain := face(41), face(42), e.differentFile("plain", "", 43), face(44)
	_, err := e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{a, b, other, plain}, nil)
	e.ok("HoldFiles", err)
	pp := e.parts()
	rc := e.id("rc")
	got, err := pp.ReleaseFile(e.ctx, tenant.Release{ID: a.ID, Mode: tenant.ReleaseAsIs, ReceptionID: rc, Undefaced: true,
		Reason: "kept for the study", Now: at(10)}, e.audit(), nil)
	e.ok("ReleaseFile undefaced", err)
	_, err = pp.ReleaseFile(e.ctx, tenant.Release{ID: b.ID, Mode: tenant.ReleaseAsIs, ReceptionID: e.id("rc"), Undefaced: true,
		Reason: "kept for the study", Now: at(11)}, e.audit(), nil)
	e.ok("ReleaseFile undefaced, a second file", err)
	joined, _, err := e.p.Reception(e.ctx, got.ReleaseReception)
	e.ok("Reception", err)
	for _, q := range []tenant.QuarantinedFile{a, b} {
		if key := tenant.UndefacedKey(q.SOPInstanceUID, q.SHA256); !slices.Contains(joined.Route.ReleasedUndefaced, key) {
			e.Errorf("the reception joined keeps %v released undefaced, want %s among them", joined.Route.ReleasedUndefaced, key)
		}
	}
	again, err := pp.ReleaseFile(e.ctx, tenant.Release{ID: a.ID, Mode: tenant.ReleaseAsIs, ReceptionID: e.id("rc"), Undefaced: true,
		Reason: "kept for the study", Now: at(13)}, e.audit(), nil)
	e.ok("ReleaseFile undefaced repeated on the file it released", err)
	if again.State != tenant.QuarantineReleased || again.ReleaseReception != got.ReleaseReception {
		e.Errorf("a repeated release undefaced answers %s into %q, want the release as it stands into %q", again.State, again.ReleaseReception,
			got.ReleaseReception)
	}
	_, err = pp.ReleaseFile(e.ctx, tenant.Release{ID: plain.ID, Mode: tenant.ReleaseAsIs, ReceptionID: e.id("rc"), Now: at(13)}, e.audit(), nil)
	e.ok("ReleaseFile plainly", err)
	_, err = pp.ReleaseFile(e.ctx, tenant.Release{ID: plain.ID, Mode: tenant.ReleaseAsIs, ReceptionID: e.id("rc"), Undefaced: true,
		Reason: "kept for the study", Now: at(13)}, e.audit(), nil)
	e.wantKind("ReleaseFile undefaced of a file released plainly", err, fault.Precondition)
	if _, err := pp.ReleaseFile(e.ctx, tenant.Release{ID: a.ID, Mode: tenant.ReleaseAsIs, ReceptionID: e.id("rc"), Now: at(14)}, e.audit(), nil); err != nil {
		e.Errorf("a plain repeat of a release is answered as it stands: %v", err)
	}
	_, err = pp.ReleaseFile(e.ctx, tenant.Release{ID: other.ID, Mode: tenant.ReleaseAsIs, ReceptionID: e.id("rc"), Undefaced: true,
		Now: at(12)}, e.audit(), nil)
	e.wantKind("ReleaseFile undefaced of a file defacing does not hold", err, fault.Precondition)
	if still, _ := e.p.QuarantinedFile(e.ctx, other.ID); still.State != tenant.QuarantineHeld {
		e.Errorf("after a refused release the record is %s", still.State)
	}
}
