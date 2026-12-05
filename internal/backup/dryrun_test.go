// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
)

// dryRunRig is a rig whose storage's owner record was taken to generation
// 1 before its backup, its storage copied beside it and its databases
// closed: what a restore, or its dry run, reads. It returns the backup's
// path and the copy's root.
func dryRunRig(t *testing.T) (*rig, string, string) {
	t.Helper()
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
	return r, path, copyRoot
}

// resolvedDir returns the directory name under root with every link in its
// path followed, as the server resolves a storage's directory.
func resolvedDir(t *testing.T, root, name string) string {
	t.Helper()
	p, err := filepath.EvalSymlinks(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// absent fails the test unless nothing is at path.
func absent(t *testing.T, path, what string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the dry run left %s at %s (%v)", what, path, err)
	}
}

// TestADryRunWritesNothingAndSaysWhatTheRestoreWouldDo guards a dry run of a
// restore onto a copy: it makes no data directory and changes neither the
// copy nor the original, byte for byte; it names the storage, the copy's
// place it would be read at and the original's place as "was", that it
// answers, the owner record there (this installation, this tenant,
// generation 1), the generation the backup holds and that the restore
// would take it over at generation 2; and the restore then run with the
// same flags does what it said.
func TestADryRunWritesNothingAndSaysWhatTheRestoreWouldDo(t *testing.T) {
	r, path, copyRoot := dryRunRig(t)
	beforeOriginal, beforeCopy := treeDigest(t, r.root), treeDigest(t, copyRoot)
	cfg := r.restoreConfig(path, "restored")
	cfg.Relocation = Relocation{Roots: []settings.DirectoryRoot{{Name: "archive", Path: copyRoot}}}
	plan, err := DryRun(r.ctx, cfg)
	if err != nil {
		t.Fatalf("the dry run: %v", err)
	}
	absent(t, cfg.DataDir, "the data directory")
	if treeDigest(t, r.root) != beforeOriginal || treeDigest(t, copyRoot) != beforeCopy {
		t.Fatal("the dry run changed a storage")
	}
	if plan.Installation != r.id || plan.Refusal != "" || len(plan.Tenants) != 1 || len(plan.Tenants[0].Storages) != 1 {
		t.Fatalf("the plan is %+v", plan)
	}
	s := plan.Tenants[0].Storages[0]
	// The places are resolved as the server resolves them, through the
	// links of the temporary directory's path.
	copyAt, originalAt := resolvedDir(t, copyRoot, "lab"), resolvedDir(t, r.root, "lab")
	want := StoragePlan{Storage: "main", Type: "directory", Place: copyAt, Was: originalAt,
		Answers: true, Found: true, Owner: OwnerSeen{Installation: r.id, Tenant: tenantID, Generation: 1}, Held: 1, Action: ActionTake, TakeAt: 2}
	if s != want {
		t.Fatalf("the storage's plan is %+v, want %+v", s, want)
	}
	var out bytes.Buffer
	if err := plan.Print(&out); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"Nothing was written", "root archive: " + copyRoot + " (was " + r.root + ")", "storage main (directory)",
		"read at:      " + copyAt, "was:          " + originalAt, "answers:      yes",
		"owner record: installation " + r.id + ", tenant " + tenantID + ", generation 1", "the backup holds owner generation 1",
		"the restore would: take it over at owner generation 2", "The restore would proceed"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("the plan printed does not say %q:\n%s", line, out.String())
		}
	}

	rep, err := Restore(r.ctx, cfg)
	if err != nil {
		t.Fatalf("the restore the dry run planned: %v", err)
	}
	if len(rep.Tenants) != 1 || len(rep.Tenants[0].Owners) != 1 || rep.Tenants[0].Owners[0] != (Owner{Storage: "main", Generation: 2}) {
		t.Fatalf("the restore took %+v, the dry run said main at generation 2", rep.Tenants)
	}
	if o, ok := ownerAt(t, copyRoot); !ok || o.Generation != 2 {
		t.Fatalf("the copy's owner record after the restore is %+v (%v)", o, ok)
	}
	if treeDigest(t, r.root) != beforeOriginal {
		t.Fatal("the restore changed the original")
	}
}

// TestADryRunRefusesAsTheRestoreDoes guards the refusals of a dry run, each
// the restore's, with no data directory made: a copy named for one storage
// and none for another is refused as Invalid naming the storage; an owner
// record naming another tenant is a Conflict, its storage planned as
// refused with the reason, as the restore then answers it; a record naming
// another installation leaves the tenant fenced and the dry run proceeds;
// a storage that does not answer is refused naming it; and a data directory
// that is not empty is refused as the restore refuses it.
func TestADryRunRefusesAsTheRestoreDoes(t *testing.T) {
	r := newRig(t, false)
	side := r.addSideStorage(t)
	path, _ := r.backup()
	copyRoot := filepath.Join(filepath.Dir(r.dataDir), "copy")
	copyTree(t, r.root, copyRoot)
	_ = r.st.Close()
	_ = r.m.Close()

	cfg := r.restoreConfig(path, "dry")
	cfg.Relocation = Relocation{Roots: []settings.DirectoryRoot{{Name: "archive", Path: copyRoot}}}
	plan, err := DryRun(r.ctx, cfg)
	if fault.KindOf(err) != fault.Invalid || !strings.Contains(err.Error(), "where the backup names them: lab/side.") || plan.Installation != "" {
		t.Fatalf("a dry run copying one storage and not the other: %v, %+v; want Invalid naming lab/side", err, plan)
	}
	absent(t, cfg.DataDir, "the data directory")

	cfg.Relocation = Relocation{}
	put := func(o record.Owner) {
		t.Helper()
		o.Format, o.Written = record.Format, time.Now()
		b, err := record.EncodeOwner(o, r.keys)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(side, "lab", filepath.Dir(filepath.FromSlash(layout.OwnerKey))), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(side, "lab", filepath.FromSlash(layout.OwnerKey)), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(record.Owner{Installation: r.id, Tenant: "T9", Generation: 1})
	plan, err = DryRun(r.ctx, cfg)
	if fault.KindOf(err) != fault.Conflict || !strings.Contains(err.Error(), "the tenant lab cannot be reconciled with its storages") ||
		!strings.Contains(err.Error(), "tenant T9") {
		t.Fatalf("a dry run meeting a record of another tenant: %v", err)
	}
	absent(t, cfg.DataDir, "the data directory")
	got := plan.Tenants[0].Storages
	if len(got) != 2 || got[0].Storage != "main" || got[0].Action != ActionTake || got[1].Storage != "side" || got[1].Action != ActionRefuse ||
		!strings.Contains(got[1].Why, "tenant T9") || plan.Refusal == "" {
		t.Fatalf("the plan of a refused restore is %+v", plan)
	}
	var out bytes.Buffer
	if err := plan.Print(&out); err != nil || !strings.Contains(out.String(), "the restore would: REFUSE: ") ||
		!strings.Contains(out.String(), "The restore would REFUSE before writing anything") {
		t.Fatalf("the refused plan printed (%v):\n%s", err, out.String())
	}
	_, rerr := Restore(r.ctx, r.restoreConfig(path, "restored"))
	if fault.KindOf(rerr) != fault.KindOf(err) || fault.Message(rerr) != fault.Message(err) {
		t.Fatalf("the restore answered %v; the dry run said %v", rerr, err)
	}

	put(record.Owner{Installation: "inst-B", Tenant: tenantID, Generation: 4})
	plan, err = DryRun(r.ctx, cfg)
	if err != nil || plan.Tenants[0].Fenced == "" || plan.Tenants[0].Storages[0].Action != ActionLeave ||
		plan.Tenants[0].Storages[1].Action != ActionFence || plan.Tenants[0].Storages[1].Owner.Installation != "inst-B" {
		t.Fatalf("a dry run meeting another installation's record: %+v, %v; want the tenant left fenced", plan, err)
	}

	if err := os.RemoveAll(filepath.Join(side, "lab")); err != nil {
		t.Fatal(err)
	}
	plan, err = DryRun(r.ctx, cfg)
	if fault.KindOf(err) == fault.Invalid || err == nil || !strings.Contains(err.Error(), "the storage side cannot be opened") ||
		plan.Tenants[0].Storages[1].Answers {
		t.Fatalf("a dry run with a storage that does not answer: %+v, %v", plan, err)
	}
	absent(t, cfg.DataDir, "the data directory")

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.DataDir, "left"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := DryRun(r.ctx, cfg); fault.KindOf(err) != fault.Conflict || !strings.Contains(err.Error(), "is not empty") {
		t.Fatalf("a dry run into a data directory that is not empty: %v", err)
	}
}
