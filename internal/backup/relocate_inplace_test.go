// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestARelocationMovesAReplicaAndItsPrimary guards the check of a restore's
// relocation: a replica and its primary, both S3 storages, are pointed at
// copies by an endpoint and a bucket, which the check lets through.
func TestARelocationMovesAReplicaAndItsPrimary(t *testing.T) {
	s3 := func(name, bucket, replicaOf string) tenant.Storage {
		return tenant.Storage{Name: name, Type: tenant.StorageS3, ReplicaOf: replicaOf, S3: tenant.S3Storage{Endpoint: "https://s3.example.org",
			Bucket: bucket}}
	}
	p := places{endpoints: "https://s3.example.org", storages: map[string][]tenant.Storage{"lab": {s3("cloud", "a", ""), s3("near", "b", "cloud")}}}
	r := Relocation{Endpoints: []EndpointMove{{From: "https://s3.example.org", To: "https://copy.example.org"}},
		Buckets: []BucketMove{{Tenant: "lab", Storage: "near", Bucket: "b-copy"}}}
	if _, _, err := r.check(p); err != nil {
		t.Fatalf("a relocation of a replica and its primary: %v", err)
	}
}

// s3Pair makes the rig's tenant two S3 storages on one endpoint, a primary
// cloud in the bucket original and its replica cloud-near in the bucket
// near, with the endpoint listed in storage.s3-endpoints.
func (r *rig) s3Pair() {
	r.t.Helper()
	if err := r.m.SetSetting(r.ctx, settings.StorageS3Endpoints, "https://s3.example.org", r.masterAudit(), master.Server()); err != nil {
		r.t.Fatal(err)
	}
	for _, s := range []tenant.Storage{
		{Name: "cloud", Type: tenant.StorageS3, S3: tenant.S3Storage{Endpoint: "https://s3.example.org", Region: "us-east-1", Bucket: "original",
			AccessKeyID: "a", SealedSecret: []byte("sealed")}},
		{Name: "cloud-near", Type: tenant.StorageS3, S3: tenant.S3Storage{Endpoint: "https://s3.example.org", Region: "us-east-1",
			Bucket: "near", AccessKeyID: "a", SealedSecret: []byte("sealed")}},
	} {
		if _, err := r.p.CreateStorage(r.ctx, s, time.Now(), r.audit(), nil); err != nil {
			r.t.Fatal(err)
		}
	}
	if _, _, _, err := r.p.AttachReplica(r.ctx, "cloud-near", "cloud", time.Now(), r.audit(), nil); err != nil {
		r.t.Fatal(err)
	}
}

// wantS3 checks the rig's S3 storages are where want says, the replica
// still a replica of its primary.
func (r *rig) wantS3(want map[string]tenant.S3Storage) {
	r.t.Helper()
	for name, w := range want {
		s, err := r.p.Storage(r.ctx, name)
		if err != nil || s.S3.Endpoint != w.Endpoint || s.S3.Bucket != w.Bucket {
			r.t.Errorf("the storage %s is %+v (%v), want it at %s, %s", name, s.S3, err, w.Endpoint, w.Bucket)
		}
		if name == "cloud-near" && s.ReplicaOf != "cloud" {
			r.t.Errorf("the replica is a replica of %q, want cloud", s.ReplicaOf)
		}
	}
}

// TestAReconcileRefusedAtItsCopiesWritesNothing guards a reconcile of
// databases a site restored in place, told to read its S3 storages at
// copies it cannot reach, on each database type: it reads them at the
// copies (the endpoint and the bucket given) before it writes anything, and
// its refusal leaves no marker, the endpoint setting and the storages' rows
// as they were.
func TestAReconcileRefusedAtItsCopiesWritesNothing(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		ctx := r.ctx
		r.archive(studyFiles[:1]...)
		r.s3Pair()
		copyRoot := filepath.Join(filepath.Dir(r.dataDir), "copy")
		copyTree(t, r.root, copyRoot)
		_ = r.st.Close()
		_ = r.m.Close()

		cfg := r.reconcileConfig()
		cfg.Relocation = Relocation{Roots: []settings.DirectoryRoot{{Name: "archive", Path: copyRoot}},
			Endpoints: []EndpointMove{{From: "https://s3.example.org", To: "https://copy.example.org"}},
			Buckets:   []BucketMove{{Tenant: "lab", Storage: "cloud-near", Bucket: "near-copy"}}}
		_, err := ReconcileOnly(ctx, cfg)
		if err == nil || !strings.Contains(err.Error(), "cloud") {
			t.Fatalf("the reconcile answered %v, want it stopped at an S3 copy it cannot reach", err)
		}
		if ReconcileInterrupted(r.dataDir) {
			t.Error("the refused reconcile left its marker: it wrote the data directory")
		}
		r.openMaster()
		r.openTenant()
		r.wantS3(map[string]tenant.S3Storage{
			"cloud":      {Endpoint: "https://s3.example.org", Bucket: "original"},
			"cloud-near": {Endpoint: "https://s3.example.org", Bucket: "near"},
		})
		if v, err := r.m.Setting(ctx, settings.StorageS3Endpoints); err != nil || v != "https://s3.example.org" {
			t.Errorf("storage.s3-endpoints is %q (%v), want it as it was", v, err)
		}
		if v, err := r.m.Setting(ctx, settings.StorageDirectoryRoots); err != nil || v != "archive="+r.root {
			t.Errorf("storage.directory-roots is %q (%v), want it as it was", v, err)
		}
	})
}

// TestAReconcileLeavesACopyARunningServerWrites guards a reconcile told to
// read its storages at copies, one of which a running server of this
// installation renews the liveness record of while the reconcile watches:
// the record is read at the copy, not at the original, and the reconcile
// refuses with nothing written, no marker and the roots setting as it was.
func TestAReconcileLeavesACopyARunningServerWrites(t *testing.T) {
	r := newRig(t, false)
	ctx := r.ctx
	r.archive(studyFiles[:1]...)
	live := r.ownerCheck()
	live.Alive = NewAlive(nil, nil)
	if reason, err := live.Fence(ctx, tenantID, "lab", r.st); err != nil || reason != "" {
		t.Fatalf("the live server's check: %q, %v", reason, err)
	}
	copyRoot := filepath.Join(filepath.Dir(r.dataDir), "copy")
	copyTree(t, r.root, copyRoot)
	_ = r.st.Close()
	_ = r.m.Close()

	cfg := r.reconcileConfig()
	cfg.Relocation = Relocation{Roots: []settings.DirectoryRoot{{Name: "archive", Path: copyRoot}}}
	cfg.seams.aliveWait = func(context.Context, time.Duration) error {
		// The server writing the copy renews its record there.
		b := r.aliveRecord(time.Now().UTC().Add(time.Minute), r.keys)
		return os.WriteFile(filepath.Join(copyRoot, "lab", filepath.FromSlash(layout.OwnerAliveKey)), b, 0o600)
	}
	_, err := ReconcileOnly(ctx, cfg)
	if fault.KindOf(err) != fault.Conflict || !strings.Contains(fault.Message(err), "is written by a running server") ||
		!strings.Contains(fault.Message(err), "Nothing was written") {
		t.Fatalf("the reconcile answered %v, want a conflict naming the running server", err)
	}
	if ReconcileInterrupted(r.dataDir) {
		t.Error("the refused reconcile left its marker: it wrote the data directory")
	}
	r.openMaster()
	if v, err := r.m.Setting(ctx, settings.StorageDirectoryRoots); err != nil || v != "archive="+r.root {
		t.Errorf("storage.directory-roots is %q (%v), want it as it was", v, err)
	}
}

// TestRelocateInPlaceMovesEveryStorageAtOnce guards the write of a
// reconcile's moves into a tenant's database, on each database type: a
// primary and its replica swap buckets, which a move judged one by one
// against rows not yet moved would refuse as an overlap half way; the
// replica stays a replica of its primary.
func TestRelocateInPlaceMovesEveryStorageAtOnce(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		ctx := r.ctx
		r.s3Pair()
		// The replica moves into the primary's bucket and the primary into
		// the replica's, at one endpoint and prefix.
		tenants := []openedTenant{{row: master.Tenant{ID: tenantID, Name: "lab"}, store: r.st}}
		p, err := livePlaces(ctx, r.m, tenants)
		if err != nil {
			t.Fatal(err)
		}
		copyRoot := filepath.Join(filepath.Dir(r.dataDir), "copy")
		copyTree(t, r.root, copyRoot)
		rel := Relocation{Roots: []settings.DirectoryRoot{{Name: "archive", Path: copyRoot}},
			Buckets: []BucketMove{{Tenant: "lab", Storage: "cloud", Bucket: "near"}, {Tenant: "lab", Storage: "cloud-near", Bucket: "original"}}}
		if _, _, err := rel.check(p); err != nil {
			t.Fatalf("the relocation's check: %v", err)
		}
		if err := relocateInPlace(ctx, rel, p, tenants, time.Now().UTC()); err != nil {
			t.Fatalf("the moves: %v", err)
		}
		r.wantS3(map[string]tenant.S3Storage{
			"cloud":      {Endpoint: "https://s3.example.org", Bucket: "near"},
			"cloud-near": {Endpoint: "https://s3.example.org", Bucket: "original"},
		})
	})
}
