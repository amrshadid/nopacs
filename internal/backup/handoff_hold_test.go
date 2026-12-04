// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/holds"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/settingvalue"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestAnImportedHoldStaysReadableOnTheTarget guards a hold's record across
// a tenant's hand-off: the record the source sealed on the storage under its
// own key is written again under the target's on the import, so the target
// reads it as the tenant's and a rebuild or restore there would adopt the
// hold from it, and refuses no record of it; the import counts it.
func TestAnImportedHoldStaysReadableOnTheTarget(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles...)
	patient := r.patients(r.p)[0]
	st, ok := r.p.(holds.Store)
	if !ok {
		t.Fatal("the tenant's database keeps no holds")
	}
	w, err := holds.New(holds.Config{Tenant: "lab", TenantID: tenantID, Keys: r.keys, Store: st,
		Open: func(context.Context, string) (blob.Store, error) { return keptOpen{r.storage}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	h, made, err := w.Place(r.ctx, holds.Placing{Target: tenant.HoldTarget{Patient: patient}, Reason: "litigation", Audit: r.audit()})
	if err != nil || !made {
		t.Fatalf("Place = %+v, %v, %v", h, made, err)
	}

	path, _, key := r.export()
	tg := newTarget(t, r)
	rep, err := tg.importInto(r, path, key, false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Result.HoldsRewritten != 1 {
		t.Errorf("the import wrote %d hold records again, want 1", rep.Result.HoldsRewritten)
	}
	found, err := holds.ReadRecords(r.ctx, r.storage, "main", tenantID, tg.keys)
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Records) != 1 || found.Records[0].ID != h.ID || len(found.Refused) != 0 {
		t.Fatalf("the target reads the storage's hold records as %d verified %v, refused %v; want the hold %s verified",
			len(found.Records), found.Records, found.Refused, h.ID)
	}
	row, err := tg.m.TenantByName(r.ctx, "lab")
	if err != nil {
		t.Fatal(err)
	}
	ts, err := OpenTenant(r.ctx, tg.keys, tg.dataDir, row)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ts.Close() }()
	storages, err := listStorages(r.ctx, ts.(tenant.Pipeline))
	if err != nil {
		t.Fatal(err)
	}
	opener := place.Opener{Values: settingvalue.Reader{Master: tg.m}, Keys: tg.keys, StaleUploadAge: -1}
	var res TenantResult
	if err := adoptHolds(r.ctx, RestoreConfig{Keys: tg.keys}, openedTenant{row: row, store: ts}, opener, storages, time.Now(), &res); err != nil {
		t.Fatal(err)
	}
	if res.HoldsRefused != 0 || slices.Contains(res.HoldsAdopted, h.ID) {
		t.Errorf("the target's adoption refused %d records %v and adopted %v; want none refused and the hold kept by its row",
			res.HoldsRefused, res.HoldsRefusedRecords, res.HoldsAdopted)
	}
}
