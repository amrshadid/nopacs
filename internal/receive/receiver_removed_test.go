// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestReceiverRemovedHoldReleasesThroughANamedReceiver guards what a
// person can do with a file held unrouted, cause receiver_removed: a
// release that names no receiver is refused with a reason that says to
// name one; a release through an existing receiver archives the file under
// that receiver's namespace, as if it had arrived there; and the removed
// receiver's name stays taken while its records name it, so no new
// receiver is read as the one those records came through.
func TestReceiverRemovedHoldReleasesThroughANamedReceiver(t *testing.T) {
	e := newEnv(t, envOptions{deid: &deidOptions{}})
	if _, err := e.store.CreateReceiver(e.ctx, tenant.Receiver{
		Name: "site-b", Type: tenant.ReceiverDIMSE, Enabled: true, Storage: "main", Namespace: "site-b", Profile: testProfile,
		QuietPeriod: 5 * time.Second, MaxOpenTime: time.Minute, MaxFileBytes: 1 << 34,
		DIMSE: tenant.DIMSEReceiver{Port: 11114, AETitle: "SITEB", AnyCaller: true},
	}, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	e.sendTo("site-b", "SCANNER", issued(t, "202", ""))
	if _, err := e.store.DeleteReceiver(e.ctx, "site-b", e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	e.settle(1)
	held := e.held()
	if len(held) != 1 || held[0].Details["cause"] != tenant.UnroutedReceiverRemoved {
		t.Fatalf("held %+v, want one unrouted, receiver_removed", held)
	}
	e.clock.Advance(time.Second)
	_, err := e.p.Release(e.ctx, tenant.Release{ID: held[0].ID, Mode: tenant.ReleaseAsIs}, e.audit(), nil)
	if fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), "name the receiver") {
		t.Errorf("a release naming no receiver: %v, want a precondition failure saying to name one", err)
	}
	out, err := e.p.Release(e.ctx, tenant.Release{ID: held[0].ID, Mode: tenant.ReleaseAsIs, Receiver: "dimse"}, e.audit(), nil)
	if err != nil || out.ReleaseReception == "" || out.ReleaseReceiver != "dimse" {
		t.Fatalf("the release through dimse joined %q through %q: %v", out.ReleaseReception, out.ReleaseReceiver, err)
	}
	var r tenant.Reception
	for _, x := range e.settle(2) {
		if x.ID == out.ReleaseReception {
			r = x
		}
	}
	want := "pat-" + e.cfg.Hasher.Hash([]byte(issuerPatientID))
	if !done(r) || r.PatientLabel != want || r.Counts.FilesArchived != 1 {
		t.Errorf("the released file's reception is %s under %q with %d archived; want done under dimse's %s",
			r.State, r.PatientLabel, r.Counts.FilesArchived, want)
	}
	siteB := "pat-" + e.cfg.Hasher.Hash((naming.PatientIdentity{PatientID: issuerPatientID, Namespace: "site-b"}).Key())
	if r.PatientLabel == siteB {
		t.Errorf("the file was named under the removed receiver's namespace")
	}
	_, err = e.store.CreateReceiver(e.ctx, tenant.Receiver{
		Name: "site-b", Type: tenant.ReceiverDIMSE, Enabled: true, Storage: "main", Profile: testProfile,
		QuietPeriod: 5 * time.Second, MaxOpenTime: time.Minute, MaxFileBytes: 1 << 34,
		DIMSE: tenant.DIMSEReceiver{Port: 11114, AETitle: "SITEB", AnyCaller: true},
	}, t0, e.audit(), nil)
	if fault.KindOf(err) != fault.Conflict || !strings.Contains(err.Error(), "still named") {
		t.Errorf("a new receiver under the removed one's name: %v, want a conflict while its records name it", err)
	}
}
