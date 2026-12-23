// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// addSideStorage gives the rig's installation a second root, side, and its
// tenant a directory storage, side, under it, and returns the root's path.
func (r *rig) addSideStorage(t *testing.T) string {
	t.Helper()
	side := filepath.Join(filepath.Dir(r.dataDir), "side-root")
	if err := os.MkdirAll(filepath.Join(side, "lab"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := r.m.SetSetting(r.ctx, settings.StorageDirectoryRoots, "archive="+r.root+"\nside="+side, r.masterAudit(), master.Server()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.CreateStorage(r.ctx, tenant.Storage{Name: "side", Type: tenant.StorageDirectory, Directory: tenant.DirectoryStorage{Root: "side"}},
		time.Now(), r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	return side
}

// TestARestoreOntoCopiesCoversEveryStorage guards a restore told to read
// some storages at copies: one that leaves a storage neither pointed at a
// copy nor named to stay is refused as Invalid, naming it, before the data
// directory is made, so the live installation's storage is never read and
// taken over by oversight; the same restore naming that storage with
// --leave-storage restores, the copy taken at generation 1 and the
// original of the copied storage left as it was.
func TestARestoreOntoCopiesCoversEveryStorage(t *testing.T) {
	r := newRig(t, false)
	side := r.addSideStorage(t)
	r.archive(studyFiles[:2]...)
	path, _ := r.backup()
	copyRoot := filepath.Join(filepath.Dir(r.dataDir), "copy")
	copyTree(t, r.root, copyRoot)
	before := treeDigest(t, r.root)
	_ = r.st.Close()
	_ = r.m.Close()

	cfg := r.restoreConfig(path, "refused")
	cfg.Relocation = Relocation{Roots: []settings.DirectoryRoot{{Name: "archive", Path: copyRoot}}}
	_, err := Restore(r.ctx, cfg)
	if fault.KindOf(err) != fault.Invalid || !strings.Contains(err.Error(), "where the backup names them: lab/side.") ||
		!strings.Contains(err.Error(), "--leave-storage") || !strings.Contains(err.Error(), "nothing was written") {
		t.Fatalf("a restore that copies one storage and not the other answered %v, want Invalid naming lab/side", err)
	}
	if _, err := os.Stat(cfg.DataDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a refused relocation left the data directory (%v)", err)
	}
	if _, ok := ownerAt(t, side); ok {
		t.Fatal("a refused restore wrote an owner record on the storage it did not copy")
	}

	cfg = r.restoreConfig(path, "restored")
	cfg.Relocation = Relocation{Roots: []settings.DirectoryRoot{{Name: "archive", Path: copyRoot}}, Leave: []StorageRef{{Tenant: "lab", Storage: "side"}}}
	if _, err := Restore(r.ctx, cfg); err != nil {
		t.Fatalf("the restore naming the storage it reads in place failed: %v", err)
	}
	if o, ok := ownerAt(t, copyRoot); !ok || o.Generation != 1 {
		t.Fatalf("the copy's owner record is %+v (%v), want generation 1", o, ok)
	}
	if got := treeDigest(t, r.root); got != before {
		t.Fatal("the restore changed the original of the storage it read at a copy")
	}
}

// TestARelocationNeverEchoesAnEndpoint guards the refusal of an S3
// endpoint written with user information: the error names the rule and
// never the value, which carries a credential.
func TestARelocationNeverEchoesAnEndpoint(t *testing.T) {
	r := newRig(t, false)
	path, _ := r.backup()
	_ = r.st.Close()
	_ = r.m.Close()
	for _, mv := range []EndpointMove{
		{From: "https://key:secret-pass@s3.example.org", To: "https://copy.example.org"}, //nolint:gosec // G101: a made-up credential the refusal must not echo.
		{From: "https://s3.example.org", To: "https://key:secret-pass@copy.example.org"}, //nolint:gosec // G101: a made-up credential the refusal must not echo.
	} {
		cfg := r.restoreConfig(path, "never")
		cfg.Relocation = Relocation{Endpoints: []EndpointMove{mv}}
		_, err := Restore(r.ctx, cfg)
		if fault.KindOf(err) != fault.Invalid || strings.Contains(err.Error(), "secret-pass") || !strings.Contains(err.Error(), "no user information") {
			t.Errorf("a relocation with an endpoint holding a credential answered %v, want Invalid naming the rule, never the value", err)
		}
	}
}

// TestARestoreMovesAnS3StorageAReceptionNames guards a restore onto copies
// of an S3 storage a reception the backup holds unfinished names: the
// storage's row is moved to the bucket and the endpoint given (stored
// normalized, as the report names it) while the tenant's database loads,
// rather than refused because the reception names it. The test has no S3
// server: the restore stops after, at the copy's first read, and the
// restored databases are read to see the rows.
func TestARestoreMovesAnS3StorageAReceptionNames(t *testing.T) {
	r := newRig(t, false)
	ctx := r.ctx
	if err := r.m.SetSetting(ctx, settings.StorageS3Endpoints, "https://s3.example.org", r.masterAudit(), master.Server()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.CreateStorage(ctx, tenant.Storage{Name: "cloud", Type: tenant.StorageS3, S3: tenant.S3Storage{Endpoint: "https://s3.example.org",
		Region: "us-east-1", Bucket: "original", AccessKeyID: "a", SealedSecret: []byte("sealed")}}, time.Now(), r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	rc, _, err := r.p.OpenReception(ctx, "dimse", "1.2.826.0.1.3680043.2.1125.1", "rc-unfinished", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if rc, err = r.p.StepReception(ctx, tenant.ReceptionStep{ID: rc.ID, From: rc.State, Event: reception.Quiet, At: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = r.p.StepReception(ctx, tenant.ReceptionStep{ID: rc.ID, From: rc.State, Event: reception.Identify, At: time.Now(),
		PatientLabel: "pat-01", StudyLabel: "stu-01", Storage: "cloud"}, nil); err != nil {
		t.Fatal(err)
	}
	path, _ := r.backup()
	copyRoot := filepath.Join(filepath.Dir(r.dataDir), "copy")
	copyTree(t, r.root, copyRoot)
	_ = r.st.Close()
	_ = r.m.Close()

	cfg := r.restoreConfig(path, "restored")
	cfg.Relocation = Relocation{Roots: []settings.DirectoryRoot{{Name: "archive", Path: copyRoot}},
		Endpoints: []EndpointMove{{From: "https://S3.example.org:443", To: "HTTPS://Copy.Example.org:443/"}},
		Buckets:   []BucketMove{{Tenant: "lab", Storage: "cloud", Bucket: "copy-bucket"}}}
	rep, err := Restore(ctx, cfg)
	if err == nil || strings.Contains(err.Error(), "cannot be pointed at") || strings.Contains(err.Error(), "reception in progress") ||
		!strings.Contains(err.Error(), "cloud") {
		t.Fatalf("the restore answered %v, want it past the relocation, stopped at the S3 copy it cannot reach", err)
	}
	want := map[Relocated]bool{
		{What: "endpoint", Name: "lab/cloud", From: "https://s3.example.org", To: "https://copy.example.org"}: true,
		{What: "bucket", Name: "lab/cloud", From: "original", To: "copy-bucket"}:                              true,
	}
	for _, x := range rep.Relocated {
		delete(want, x)
	}
	if len(want) != 0 {
		t.Fatalf("the report's relocations are %+v, missing %+v", rep.Relocated, want)
	}

	r.dataDir, r.masterAddr = cfg.DataDir, cfg.MasterAddress
	r.openMaster()
	r.openTenant()
	s, err := r.p.Storage(ctx, "cloud")
	if err != nil || s.S3.Endpoint != "https://copy.example.org" || s.S3.Bucket != "copy-bucket" {
		t.Fatalf("the restored storage is %+v (%v), want it at the copy's endpoint, normalized, and bucket", s.S3, err)
	}
	if v, err := r.m.Setting(ctx, settings.StorageS3Endpoints); err != nil || v != "https://copy.example.org" {
		t.Fatalf("the restored storage.s3-endpoints is %q (%v)", v, err)
	}
}

// TestAReconcileRefusedByItsCopysOwnerRecordWritesNothing guards a
// reconcile of a site's own copy told to read a copy of its storage, whose
// owner record there is past the database's generation: the record is read
// at the copy before anything is written, and the run ends in that refusal
// with no marker and the roots setting as it was, so nothing is left half
// reconciled and a server may start on the installation as it stood.
func TestAReconcileRefusedByItsCopysOwnerRecordWritesNothing(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles[:1]...)
	copyRoot := filepath.Join(filepath.Dir(r.dataDir), "copy")
	copyTree(t, r.root, copyRoot)
	o := record.Owner{Format: record.Format, Installation: r.id, Tenant: tenantID, Generation: 5, Written: time.Now().UTC()}
	b, err := record.EncodeOwner(o, r.keys)
	if err != nil {
		t.Fatal(err)
	}
	at := filepath.Join(copyRoot, "lab", filepath.FromSlash(layout.OwnerKey))
	if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(at, b, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = r.st.Close()
	_ = r.m.Close()

	cfg := r.reconcileConfig()
	cfg.Relocation = Relocation{Roots: []settings.DirectoryRoot{{Name: "archive", Path: copyRoot}}}
	if _, err := ReconcileOnly(r.ctx, cfg); fault.KindOf(err) != fault.Conflict || !strings.Contains(err.Error(), "generation 5") {
		t.Fatalf("the reconcile over a copy whose record is ahead answered %v, want its Conflict", err)
	}
	if ReconcileInterrupted(r.dataDir) {
		t.Fatal("the refused reconcile left its marker: it wrote the data directory")
	}
	if err := CheckNotInterrupted(r.dataDir); err != nil {
		t.Fatalf("a server would not start on the installation the refused reconcile left as it was: %v", err)
	}
	r.openMaster()
	if v, err := r.m.Setting(r.ctx, settings.StorageDirectoryRoots); err != nil || v != "archive="+r.root {
		t.Fatalf("storage.directory-roots is %q (%v), want it as it was", v, err)
	}
}

// TestAReconcileThatFailsAfterItsRelocationLeavesItsMarker guards a reconcile
// told to read a copy of its storage whose step after the relocation fails:
// the relocation is written, the marker left, and a server refuses to start
// on the half reconciled installation with the advice to run the reconcile
// again.
func TestAReconcileThatFailsAfterItsRelocationLeavesItsMarker(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles[:1]...)
	copyRoot := filepath.Join(filepath.Dir(r.dataDir), "copy")
	copyTree(t, r.root, copyRoot)
	_ = r.st.Close()
	_ = r.m.Close()

	cfg := r.reconcileConfig()
	cfg.Relocation = Relocation{Roots: []settings.DirectoryRoot{{Name: "archive", Path: copyRoot}}}
	cfg.seams.afterRelocate = func() error { return fault.New(fault.Unavailable, "the step after the relocation failed") }
	if _, err := ReconcileOnly(r.ctx, cfg); fault.KindOf(err) != fault.Unavailable {
		t.Fatalf("the reconcile answered %v, want the failure of its step after the relocation", err)
	}
	if !ReconcileInterrupted(r.dataDir) {
		t.Fatal("the reconcile stopped after it pointed the installation at the copy and left no marker")
	}
	if err := CheckNotInterrupted(r.dataDir); err == nil || !strings.Contains(err.Error(), ReconcileInterruptedAdvice) {
		t.Fatalf("a server would start on the half reconciled installation: %v, want the advice to run --reconcile-only again", err)
	}
	r.openMaster()
	if v, err := r.m.Setting(r.ctx, settings.StorageDirectoryRoots); err != nil || v != "archive="+copyRoot {
		t.Fatalf("storage.directory-roots is %q (%v), want the copy's path the marker stands for", v, err)
	}
}
