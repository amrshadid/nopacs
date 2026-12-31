// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testGetTransferProvenance guards GetTransferProvenance: reader on the
// target tenant (a grant on the source alone is refused); no UID, a UID that
// is not one and more than 1000 are invalid; each UID with provenance is
// answered with exactly the fields the target recorded, in the order asked,
// and a UID with none (held or not) is left out; a masked key, with the
// tenant's mask off or on, is answered only the instance whose source archived
// it de-identified, so an as-received one is not told apart from an unknown
// UID; the read is recorded in the target's log.
func testGetTransferProvenance(t *testing.T) {
	c := newCorrectionArchive(t)
	st, err := c.registry.Store("lab1")
	if err != nil {
		t.Fatal(err)
	}
	// Of instances held, since the provenance of one that is not is not
	// answered; the third is held with none.
	var held []string
	for _, p := range c.a.seriesList(t) {
		for _, in := range c.a.held(t, p) {
			held = append(held, in.SOPInstanceUID)
		}
	}
	if len(held) != 3 {
		t.Fatalf("the archive holds %d instances, want 3", len(held))
	}
	uidLabeled, uidReceived, uidNone := held[0], held[1], held[2]
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	labeled := tenant.TransferProvenance{SOPInstanceUID: uidLabeled, SourceTenantID: "src-tenant", Path: label.Path{Patient: "P1", Study: "S1", Series: "SE1"},
		Revision: 3, JobID: "job-one", Recorded: at}
	received := tenant.TransferProvenance{SOPInstanceUID: uidReceived, SourceTenantID: "src-tenant", Revision: 1, JobID: "job-two", Recorded: at}
	if err := st.(tenant.TransferTargets).RecordTransferProvenance(context.Background(), []tenant.TransferProvenance{labeled, received}); err != nil {
		t.Fatal(err)
	}
	reader, _ := c.key(c.onTenant("lab1", master.RoleReader))
	sourceAdmin, _ := c.key(c.onTenant("lab2", master.RoleAdmin))
	masked, _ := c.maskedKey(c.onTenant("lab1", master.RoleReader))
	read := func(uids ...string) func(clients) outcome {
		return func(cl clients) outcome {
			return call(cl.transfers.GetTransferProvenance, &v1.GetTransferProvenanceRequest{Tenant: "lab1", SopInstanceUids: uids})
		}
	}
	many := make([]string, 1001)
	for i := range many {
		many[i] = "1.2.826.0.1.3680043.2.1125.8." + strconv.Itoa(i)
	}
	want := func(t *testing.T, o outcome, w ...*v1.InstanceProvenance) {
		t.Helper()
		got := o.res.(*v1.GetTransferProvenanceResponse).GetProvenance()
		if len(got) != len(w) {
			t.Fatalf("the answer is %v, want %v", got, w)
		}
		for i := range w {
			if got[i].String() != w[i].String() {
				t.Fatalf("entry %d is %v, want %v", i, got[i], w[i])
			}
		}
	}
	wantLabeled := &v1.InstanceProvenance{SopInstanceUid: uidLabeled, SourceTenantId: "src-tenant", PatientLabel: "P1", StudyLabel: "S1", SeriesLabel: "SE1", Revision: 3, JobId: "job-one"}
	wantReceived := &v1.InstanceProvenance{SopInstanceUid: uidReceived, SourceTenantId: "src-tenant", Revision: 1, JobId: "job-two"}
	c.run(t, []tcase{
		{name: "no grant", as: c.noGrant, call: read(uidLabeled), code: connect.CodePermissionDenied},
		{name: "a grant on the source only", as: sourceAdmin, call: read(uidLabeled), code: connect.CodePermissionDenied},
		{name: "no UID", as: reader, call: read(), code: connect.CodeInvalidArgument, msg: "sop_instance_uids"},
		{name: "a UID that is not one", as: reader, call: read("not a uid"), code: connect.CodeInvalidArgument},
		{name: "more than 1000 UIDs", as: reader, call: read(many...), code: connect.CodeInvalidArgument, msg: "sop_instance_uids"},
		{name: "a reader, in the order asked, a UID with none left out", as: reader, call: read(uidReceived, uidNone, uidLabeled),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone},
			check: func(t *testing.T, o outcome) { want(t, o, wantReceived, wantLabeled) }},
		{name: "a UID asked twice is answered once", as: reader, call: read(uidLabeled, uidLabeled),
			check: func(t *testing.T, o outcome) { want(t, o, wantLabeled) }},
		{name: "a masked key, the mask off, is answered the de-identified instance only", as: masked, call: read(uidReceived, uidNone, uidLabeled),
			check: func(t *testing.T, o outcome) { want(t, o, wantLabeled) }},
	})
	c.setSetting(tenantScope("lab1"), settings.Mask, "on")
	c.run(t, []tcase{
		{name: "a masked key, the mask on, is answered the de-identified instance only", as: masked, call: read(uidReceived, uidNone, uidLabeled),
			check: func(t *testing.T, o outcome) { want(t, o, wantLabeled) }},
	})
}
