// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// wokeOnce fails the test unless exactly one notice of a changed job was
// given since before: the loops of a quiet tenant's jobs look only every
// minute and a half when nothing wakes them, so a job made without the
// notice would wait that long to start.
func wokeOnce(t *testing.T, what string, sending *fakeSending, before int) {
	t.Helper()
	if n := sending.changes() - before; n != 1 {
		t.Errorf("%d notices of a changed job after %s, want 1", n, what)
	}
}

// TestTransferWakesTheJobLoops guards the notice a transfer made gives the
// tenant's job loops, so it starts at once on a quiet tenant.
func TestTransferWakesTheJobLoops(t *testing.T) {
	t.Parallel()
	c := newCorrectionArchive(t)
	sending := c.sending()
	c.addJobReceiver(t, "xfer")
	both, _ := c.key(c.onTenant("lab1", master.RoleAdmin), c.onTenant("lab2", master.RoleWriter))
	before := sending.changes()
	mustCall[*v1.CreateTransferResponse](t, "CreateTransfer", moveWithID(c.patient, "wake-1")(c.as(both)))
	wokeOnce(t, "CreateTransfer", sending, before)

	before = sending.changes()
	mustCall[*v1.CreateTransferResponse](t, "CreateTransfer preview", transferCall(c.other, "", "lab2", "", "x", false, true)(c.as(both)))
	if n := sending.changes() - before; n != 0 {
		t.Errorf("%d notices after a preview that made no job, want 0", n)
	}
}

// TestBatchDeleteWakesTheJobLoops guards the notice the confirmed batch
// delete gives: the preview makes no job and gives none.
func TestBatchDeleteWakesTheJobLoops(t *testing.T) {
	t.Parallel()
	c := newCorrectionArchive(t)
	sending := c.sending()
	targets := []*v1.CorrectionTarget{patientTarget(c.patient)}
	before := sending.changes()
	pv := mustCall[*v1.DeleteBatchResponse](t, "preview", batchCall(targets, "consent withdrawn", "", true)(c.as(c.lab1Admin)))
	if n := sending.changes() - before; n != 0 {
		t.Errorf("%d notices after a preview, want 0", n)
	}
	mustCall[*v1.DeleteBatchResponse](t, "confirm", batchCall(targets, "consent withdrawn", pv.GetPreview().GetConfirm(), false)(c.as(c.lab1Admin)))
	wokeOnce(t, "the confirmed batch delete", sending, before)
}

// TestCoverageAndBackfillWakeTheJobLoops guards the notice a coverage
// refresh and a search backfill give the job loops.
func TestCoverageAndBackfillWakeTheJobLoops(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	sending := d.f.sending()
	before := sending.changes()
	mustCall[*v1.RefreshCoverageResponse](t, "RefreshCoverage", refreshCoverage()(d.f.as(d.f.lab1Operator)))
	wokeOnce(t, "RefreshCoverage", sending, before)

	db, err := sql.Open("sqlite", filepath.Join(d.f.data, "tenants", "lab1.db")+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(ctx, `UPDATE search_attributes SET state = 'building' WHERE field IN ('EchoTime', 'FlipAngle')`); err != nil {
		t.Fatal(err)
	}
	before = sending.changes()
	mustCall[*v1.BackfillAttributeResponse](t, "BackfillAttribute", call(d.f.as(d.f.lab1Admin).search.BackfillAttribute,
		&v1.BackfillAttributeRequest{Tenant: "lab1", Attribute: "EchoTime"}))
	wokeOnce(t, "BackfillAttribute", sending, before)
}

// TestRetrieveWakesTheJobLoops guards the notice a retrieve made gives the
// job loops.
func TestRetrieveWakesTheJobLoops(t *testing.T) {
	t.Parallel()
	f := newNodeFixture(t)
	f.added(t, f.peerNode("pacs", "scanner"))
	sending := f.sending()
	before := sending.changes()
	mustCall[*v1.RetrieveResponse](t, "Retrieve", call(f.as(f.lab1Operator).nodes.Retrieve,
		&v1.RetrieveRequest{Tenant: "lab1", Node: "pacs", Condition: `PatientName == "` + nodeName + `"`, Reason: "trial intake", IdempotencyKey: "wake-1"}))
	wokeOnce(t, "Retrieve", sending, before)
}
