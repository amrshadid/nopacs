// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ownerCheckAt returns the rig's owner check with the root archive at root:
// the restored installation started where that path reaches root.
func (r *rig) ownerCheckAt(root string) OwnerCheck {
	return OwnerCheck{Installation: r.id, Keys: r.keys, Opener: place.Opener{
		Values: staticValues{roots: settings.DirectoryRoots{{Name: "archive", Path: root}}}, Keys: r.keys, StaleUploadAge: -1}}
}

// TestARestoredInstallationMeetingAnAdvancedOriginalIsFenced guards a
// restored installation that reaches the original storage later, when the
// live installation advanced the original once after the backup (an export
// or a reclaim): the backup and the copy hold generation 1, the original
// 2, and the restore took the copy to 2 as well. The original's record is
// then at the generation the restored database holds, but written at
// another time than it recorded: the owner check fences the tenant with a
// reason naming the storage, neither an advance nor a reclaim writes to the
// original, which stays as the live installation left it, and the check at
// the copy finds nothing to fence.
func TestARestoredInstallationMeetingAnAdvancedOriginalIsFenced(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles[:1]...)
	if _, err := r.ownerCheck().Advance(r.ctx, tenantID, "lab", r.st); err != nil {
		t.Fatal(err)
	}
	path, _ := r.backup()
	copyRoot := filepath.Join(filepath.Dir(r.dataDir), "copy")
	copyTree(t, r.root, copyRoot)
	if _, err := r.ownerCheck().Advance(r.ctx, tenantID, "lab", r.st); err != nil {
		t.Fatal(err)
	}
	_ = r.st.Close()
	_ = r.m.Close()

	cfg := r.restoreConfig(path, "restored")
	cfg.Relocation = Relocation{Roots: []settings.DirectoryRoot{{Name: "archive", Path: copyRoot}}}
	if _, err := Restore(r.ctx, cfg); err != nil {
		t.Fatalf("the restore onto the copy: %v", err)
	}
	if o, ok := ownerAt(t, copyRoot); !ok || o.Generation != 2 {
		t.Fatalf("the copy's owner record is %+v (%v), want generation 2", o, ok)
	}
	if o, ok := ownerAt(t, r.root); !ok || o.Generation != 2 {
		t.Fatalf("the original's owner record is %+v (%v), want generation 2", o, ok)
	}
	before := treeDigest(t, r.root)
	r.dataDir, r.masterAddr = cfg.DataDir, cfg.MasterAddress
	r.openMaster()
	r.openTenant()

	original := r.ownerCheckAt(r.root)
	reason, err := original.Fence(r.ctx, tenantID, "lab", r.st)
	if err != nil || !strings.Contains(reason, "the storage main's owner record is at generation 2, the generation this tenant's database holds") ||
		!strings.Contains(reason, "written at") {
		t.Fatalf("the restored installation at the advanced original: fence %q, %v; want fenced naming main", reason, err)
	}
	if _, err := original.Advance(r.ctx, tenantID, "lab", r.st); fault.KindOf(err) != fault.Precondition {
		t.Errorf("an advance at the original: %v, want a precondition failure", err)
	}
	if _, err := original.Reclaim(r.ctx, tenantID, "lab", r.st); fault.KindOf(err) != fault.Precondition {
		t.Errorf("a reclaim at the original: %v, want a precondition failure", err)
	}
	if got := treeDigest(t, r.root); got != before {
		t.Fatal("the restored installation wrote to the original storage")
	}
	if reason, err := r.ownerCheckAt(copyRoot).Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason != "" {
		t.Fatalf("the restored installation at its copy: fence %q, %v; want nothing", reason, err)
	}
}

// TestARestoredInstallationMeetingTheOriginalIsFenced guards a restored
// installation that reaches the original storage later: the original holds
// this same installation's owner record at generation 1 (written before
// the backup, by an export or a reclaim), the restore took its copy to
// generation 2, and the restored database holds 2 not marked pending. Its
// owner check fences the tenant with a reason naming the storage and both
// generations; neither an advance (an export) nor a reclaim writes to the
// original, which stays byte for byte as it was with its record at 1; and
// the same check at the copy the restore took finds nothing to fence.
func TestARestoredInstallationMeetingTheOriginalIsFenced(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles[:1]...)
	if _, err := r.ownerCheck().Advance(r.ctx, tenantID, "lab", r.st); err != nil {
		t.Fatal(err)
	}
	path, _ := r.backup()
	copyRoot := filepath.Join(filepath.Dir(r.dataDir), "copy")
	copyTree(t, r.root, copyRoot)
	_ = r.st.Close()
	_ = r.m.Close()

	cfg := r.restoreConfig(path, "restored")
	cfg.Relocation = Relocation{Roots: []settings.DirectoryRoot{{Name: "archive", Path: copyRoot}}}
	if _, err := Restore(r.ctx, cfg); err != nil {
		t.Fatalf("the restore onto the copy: %v", err)
	}
	if o, ok := ownerAt(t, copyRoot); !ok || o.Generation != 2 {
		t.Fatalf("the copy's owner record is %+v (%v), want generation 2", o, ok)
	}
	before := treeDigest(t, r.root)
	r.dataDir, r.masterAddr = cfg.DataDir, cfg.MasterAddress
	r.openMaster()
	r.openTenant()
	held, err := r.st.(tenant.Restoring).StorageOwners(r.ctx)
	if err != nil || len(held) != 1 || held[0].Generation != 2 || held[0].Pending {
		t.Fatalf("the restored database holds %+v (%v), want generation 2 not marked pending", held, err)
	}

	original := r.ownerCheckAt(r.root)
	reason, err := original.Fence(r.ctx, tenantID, "lab", r.st)
	if err != nil || !strings.Contains(reason, "the storage main's owner record is at generation 1, behind the 2") ||
		!strings.Contains(reason, "no write of generation 2 is pending") {
		t.Fatalf("the restored installation at the original: fence %q, %v; want fenced naming main and both generations", reason, err)
	}
	if _, err := original.Advance(r.ctx, tenantID, "lab", r.st); fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), "behind the 2") {
		t.Errorf("an advance at the original: %v, want a precondition failure", err)
	}
	if _, err := original.Reclaim(r.ctx, tenantID, "lab", r.st); fault.KindOf(err) != fault.Precondition || !strings.Contains(err.Error(), "behind the 2") {
		t.Errorf("a reclaim at the original: %v, want a precondition failure", err)
	}
	if got := treeDigest(t, r.root); got != before {
		t.Fatal("the restored installation wrote to the original storage")
	}
	if o, ok := ownerAt(t, r.root); !ok || o.Generation != 1 {
		t.Fatalf("the original's owner record is %+v (%v), want generation 1 as it was", o, ok)
	}
	if reason, err := r.ownerCheckAt(copyRoot).Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason != "" {
		t.Fatalf("the restored installation at its copy: fence %q, %v; want nothing", reason, err)
	}
}
