// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob/dir"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ownRecord returns an owner record of the rig's installation and tenant,
// signed with its keys.
func (r *rig) ownRecord(generation int64, written time.Time) []byte {
	r.t.Helper()
	b, err := record.EncodeOwner(record.Owner{Format: record.Format, Installation: r.id, Tenant: tenantID, Generation: generation,
		Written: written}, r.keys)
	if err != nil {
		r.t.Fatal(err)
	}
	return b
}

// putOwn writes ownRecord as the storage's owner record and returns it.
func (r *rig) putOwn(generation int64, written time.Time) record.Owner {
	r.t.Helper()
	if _, err := r.storage.Put(r.ctx, layout.OwnerKey, bytes.NewReader(r.ownRecord(generation, written))); err != nil {
		r.t.Fatal(err)
	}
	return r.ownerRecord()
}

// TestAReconcileLeavesAnOriginalStorageAlone guards a reconcile in place of
// a restored installation that reaches the original storage, on each
// database type: the original's record names this installation and verifies
// under its keys, but is behind the generation held, at it and written at
// another time, or one behind a write left pending that was to replace
// another record. Without --take-over each is refused as a conflict saying
// how to go on, with the record and every key as they were; with it, the
// storage is taken.
func TestAReconcileLeavesAnOriginalStorageAlone(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		r.archive(studyFiles[:1]...)
		own := time.Now().UTC().Truncate(time.Microsecond)
		for _, c := range []struct {
			name       string
			row        func(rs tenant.Restoring) error
			generation int64
			written    time.Time
		}{
			{"behind", func(rs tenant.Restoring) error { return rs.SetStorageOwner(r.ctx, "main", 2, own) }, 1, own.Add(-time.Hour)},
			{"the same generation", func(rs tenant.Restoring) error { return rs.SetStorageOwner(r.ctx, "main", 2, own) }, 2, own.Add(time.Hour)},
			{"one behind a pending write", func(rs tenant.Restoring) error {
				return rs.SetStorageOwnerPending(r.ctx, "main", 3, own.Add(time.Minute), own)
			}, 2, own.Add(time.Hour)},
		} {
			if err := c.row(r.st.(tenant.Restoring)); err != nil {
				t.Fatal(err)
			}
			original := r.putOwn(c.generation, c.written)
			_ = r.st.Close()
			_ = r.m.Close()
			_, err := ReconcileOnly(r.ctx, r.reconcileConfig())
			if fault.KindOf(err) != fault.Conflict || !strings.Contains(fault.Message(err), "another copy of the storage") ||
				!strings.Contains(fault.Message(err), "--take-over") {
				t.Errorf("%s: the reconcile answered %v, want a conflict naming another copy and --take-over", c.name, err)
			}
			if got := r.ownerRecord(); got != original {
				t.Errorf("%s: the original's owner record was %+v and is %+v", c.name, original, got)
			}
			r.openMaster()
			r.openTenant()
			keys, _, err := r.m.ListKeys(r.ctx, master.Page{Limit: 100})
			if err != nil {
				t.Fatal(err)
			}
			for _, k := range keys {
				if !k.Suspended.IsZero() {
					t.Errorf("%s: the refused reconcile suspended the key %s", c.name, k.ID)
				}
			}
		}
		_ = r.st.Close()
		_ = r.m.Close()
		cfg := r.reconcileConfig()
		cfg.TakeOver = true
		rep, err := ReconcileOnly(r.ctx, cfg)
		if err != nil {
			t.Fatalf("the reconcile told to take over: %v", err)
		}
		if g := rep.Tenants[0].Owners; len(g) != 1 || g[0].Generation != 4 {
			t.Fatalf("the reconcile told to take over took %+v, want generation 4", g)
		}
		r.openMaster()
		r.openTenant()
	})
}

// TestARestoreAndItsDryRunRefuseAnotherCopy guards a restore onto a storage
// whose record is at the generation the backup holds but was written at
// another time: the dry run says the restore would refuse it, the restore
// does, and the record is left as it was. The dry run reads the time from
// the backup's own rows, so the two cannot disagree.
func TestARestoreAndItsDryRunRefuseAnotherCopy(t *testing.T) {
	r, path, copyRoot := dryRunRig(t)
	st, err := dir.Open(resolvedDir(t, copyRoot, "lab"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Put(r.ctx, layout.OwnerKey, bytes.NewReader(r.ownRecord(1, time.Now().Add(time.Hour)))); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	before, _ := ownerAt(t, copyRoot)
	cfg := r.restoreConfig(path, "restored")
	cfg.Relocation = Relocation{Roots: []settings.DirectoryRoot{{Name: "archive", Path: copyRoot}}}
	plan, err := DryRun(r.ctx, cfg)
	if err != nil && fault.KindOf(err) != fault.Conflict {
		t.Fatalf("the dry run: %v", err)
	}
	if s := plan.Tenants[0].Storages[0]; s.Action != ActionRefuse || !strings.Contains(s.Why, "another copy of the storage") {
		t.Errorf("the dry run plans %+v, want a refusal naming another copy", s)
	}
	if _, err := Restore(r.ctx, cfg); fault.KindOf(err) != fault.Conflict || !strings.Contains(fault.Message(err), "another copy of the storage") {
		t.Errorf("the restore answered %v, want a conflict naming another copy", err)
	}
	if after, _ := ownerAt(t, copyRoot); after != before {
		t.Errorf("the record was %+v and is %+v", before, after)
	}
}

// TestAnOwnerWriteThatLandsLateFencesNobody guards an advance whose write
// was answered as failed and landed afterwards, as a request to an S3
// storage whose answer was lost can: it lands just before the advance made
// again writes, whose own conditional write is then refused. The record is
// this installation's, so the tenant is not fenced and the next advance
// goes on, over a storage that held no record and over one that did.
func TestAnOwnerWriteThatLandsLateFencesNobody(t *testing.T) {
	r := newRig(t, false)
	c := r.ownerCheck()
	rs := r.st.(tenant.Restoring)
	previous := time.Time{}
	for _, generation := range []int64{1, 2} {
		first := time.Now().UTC().Truncate(time.Microsecond)
		if generation == 2 {
			// The record before it is the one the first round left.
			previous = r.putOwn(1, first.Add(-time.Minute)).Written
			if err := rs.SetStorageOwner(r.ctx, "main", 2, first); err != nil {
				t.Fatal(err)
			}
		}
		if err := rs.SetStorageOwnerPending(r.ctx, "main", generation, first, previous); err != nil {
			t.Fatal(err)
		}
		late := &rivalBeforeOwner{ownersDB: r.st.(ownersDB), rival: func() { r.putOwn(generation, first) }}
		if _, err := c.Advance(r.ctx, tenantID, "lab", late); fault.KindOf(err) != fault.Precondition {
			t.Fatalf("generation %d: the advance beside the late write: %v, want it refused", generation, err)
		}
		if reason, err := c.Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason != "" {
			t.Fatalf("generation %d: after the late write: fence %q, %v", generation, reason, err)
		}
		if generation == 1 {
			r.resetOwner()
		}
	}
	if owners, err := c.Advance(r.ctx, tenantID, "lab", r.st); err != nil || len(owners) != 1 || owners[0].Generation != 3 {
		t.Fatalf("the next advance: %+v, %v, want generation 3", owners, err)
	}
}

// resetOwner removes the storage's owner record.
func (r *rig) resetOwner() {
	r.t.Helper()
	if err := r.storage.Delete(r.ctx, layout.OwnerKey); err != nil {
		r.t.Fatal(err)
	}
}

// TestAWriteLeftPendingByAnEarlierVersionIsNotTrusted guards a tenant whose
// row an earlier version left pending without the time of the record the
// write was to replace: the storage cannot be told from an original, so the
// tenant is fenced whether a record one generation behind or none is there,
// and the reason says the time is not known, not that the place is wrong.
func TestAWriteLeftPendingByAnEarlierVersionIsNotTrusted(t *testing.T) {
	r := newRig(t, false)
	c := r.ownerCheck()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := r.st.(tenant.Restoring).SetStorageOwnerPending(r.ctx, "main", 2, now, tenant.OwnerPreviousUnknown); err != nil {
		t.Fatal(err)
	}
	if reason, err := c.Fence(r.ctx, tenantID, "lab", r.st); err != nil || !strings.Contains(reason, "holds no owner record") ||
		!strings.Contains(reason, "an earlier version left") {
		t.Errorf("no record: fence %q, %v", reason, err)
	}
	r.putOwn(1, now.Add(-time.Hour))
	if reason, err := c.Fence(r.ctx, tenantID, "lab", r.st); err != nil || !strings.Contains(reason, "an earlier version left unfinished") ||
		strings.Contains(reason, "this is not the place") {
		t.Errorf("a record one behind: fence %q, %v", reason, err)
	}
	if _, err := c.Reclaim(r.ctx, tenantID, "lab", r.st); fault.KindOf(err) != fault.Precondition {
		t.Errorf("a reclaim: %v, want it refused", err)
	}
	// A removed tenant, which a survey is read for, has no fence and is
	// reached by no reconcile, so it is not told to run them.
	if sv, err := c.Survey(r.ctx, tenantID, "lab", r.st); err != nil || len(sv) != 1 || sv[0].Problem == "" ||
		strings.Contains(sv[0].Problem, "--take-over") {
		t.Errorf("a survey: %+v, %v, want the problem without --take-over", sv, err)
	}
}

// TestAReconcileLeavesAnOriginalWithNoRecordAlone guards the same against an
// original storage whose installation never wrote an owner record, as one that
// was never exported, reclaimed, switched or restored: the restored
// installation's database says it wrote one, so none there is another copy's
// storage. It is refused as a conflict without --take-over, and no record is
// written; with it, the storage is taken.
func TestAReconcileLeavesAnOriginalWithNoRecordAlone(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		r.archive(studyFiles[:1]...)
		if err := r.st.(tenant.Restoring).SetStorageOwner(r.ctx, "main", 1, time.Now().UTC().Truncate(time.Microsecond)); err != nil {
			t.Fatal(err)
		}
		_ = r.st.Close()
		_ = r.m.Close()
		_, err := ReconcileOnly(r.ctx, r.reconcileConfig())
		if fault.KindOf(err) != fault.Conflict || !strings.Contains(fault.Message(err), "holds no owner record") ||
			!strings.Contains(fault.Message(err), "--take-over") {
			t.Errorf("the reconcile answered %v, want a conflict saying there is no record, and --take-over", err)
		}
		if rc, err := r.storage.Read(r.ctx, layout.OwnerKey, 0, -1); err == nil {
			_ = rc.Close()
			t.Error("the refused reconcile wrote an owner record on the original")
		}
		cfg := r.reconcileConfig()
		cfg.TakeOver = true
		rep, err := ReconcileOnly(r.ctx, cfg)
		if err != nil || len(rep.Tenants[0].Owners) != 1 || rep.Tenants[0].Owners[0].Generation != 2 {
			t.Fatalf("the reconcile told to take over: %+v, %v, want generation 2", rep.Tenants, err)
		}
		r.openMaster()
		r.openTenant()
	})
}

// TestARefusedImportTakesNoStorage guards an import of a tenant with two
// storages, the second of which a third installation took over: it is refused
// before the first is taken, so the exporting installation may still take its
// tenant back.
func TestARefusedImportTakesNoStorage(t *testing.T) {
	r := newRig(t, false)
	side := r.addSideStorage(t)
	path, _, key := r.export()
	tg := newTarget(t, r)
	if err := tg.m.SetSetting(r.ctx, settings.StorageDirectoryRoots, "archive="+r.root+"\nside="+side, r.masterAudit(), master.Server()); err != nil {
		t.Fatal(err)
	}
	third, err := record.EncodeOwner(record.Owner{Format: record.Format, Installation: "someone-else", Tenant: tenantID, Generation: 9,
		Written: time.Now()}, tg.keys)
	if err != nil {
		t.Fatal(err)
	}
	// The import judges the storages by name, and side comes after main.
	st, err := dir.Open(resolvedDir(t, side, "lab"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if _, err := st.Put(r.ctx, layout.OwnerKey, bytes.NewReader(third)); err != nil {
		t.Fatal(err)
	}
	before := r.ownerRecord()
	if _, err := tg.importInto(r, path, key, false); fault.KindOf(err) != fault.Conflict || !strings.Contains(fault.Message(err), "storage side") {
		t.Fatalf("the import: %v, want a conflict naming the storage side", err)
	}
	if after := r.ownerRecord(); after != before {
		t.Errorf("the refused import took main: its owner record was %+v and is %+v", before, after)
	}
}
