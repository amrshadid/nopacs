// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// keepS3Env, when set to 1, leaves the records the S3 liveness test wrote
// in its bucket, so they can be read with another S3 client after.
const keepS3Env = "NOPACS_KEEP_S3"

// s3Cloud gives the rig's tenant an S3 storage "cloud" on the server
// testkit.S3Env names, under a prefix of the run's own, with the endpoint
// listed in storage.s3-endpoints; it returns the storage's row, or skips.
func (r *rig) s3Cloud(t *testing.T) tenant.Storage {
	t.Helper()
	address, ok := testkit.S3Address(t)
	if !ok {
		t.Skip("no S3 server to hold a storage's liveness record")
	}
	u, err := url.Parse(address)
	if err != nil || u.User == nil || len(u.Path) < 2 {
		t.Fatalf("%s is not an http URL with a key, a secret and a bucket", testkit.S3Env)
	}
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	endpoint := u.Scheme + "://" + u.Host
	if err := r.m.SetSetting(r.ctx, settings.StorageS3Endpoints, endpoint+" plain-http private-address", r.masterAudit(), master.Server()); err != nil {
		t.Fatal(err)
	}
	key, _ := u.User.Password()
	sealed, err := place.SealSecret(r.keys, tenantID, "cloud", key)
	if err != nil {
		t.Fatal(err)
	}
	s := tenant.Storage{Name: "cloud", Type: tenant.StorageS3, Tier: tenant.TierOnline, S3: tenant.S3Storage{Endpoint: endpoint, Region: "us-east-1",
		Bucket: u.Path[1:], Prefix: "alive-" + hex.EncodeToString(b) + "/", PathStyle: true, AccessKeyID: u.User.Username(), SealedSecret: sealed}}
	if _, err := r.p.CreateStorage(r.ctx, s, time.Now(), r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	row, err := r.p.Storage(r.ctx, "cloud")
	if err != nil {
		t.Fatal(err)
	}
	return row
}

// s3Object reads the object key of the storage s through the storage
// driver, nil for none.
func (r *rig) s3Object(t *testing.T, c OwnerCheck, s tenant.Storage, key string) []byte {
	t.Helper()
	bs, err := c.Opener.OpenForReading(r.ctx, place.TenantOf(tenantID, "lab", r.st), s)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bs.Close() }()
	rc, err := bs.Read(r.ctx, key, 0, -1)
	if fault.KindOf(err) == fault.NotFound {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	out, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestALiveServerOnS3IsSeenByARestore guards the liveness record on a real
// S3 storage: a running server's timer rewrites meta/.owner-alive.json, its
// counter moving, and never the owner record, whose bytes stay as they
// were; a restore that reaches the storage while the server renews it is
// refused with every owner record as it was; after the server's clean stop
// the record reads stopped, and a restore takes the storage with no wait.
// The bucket and the two records' keys are logged; with NOPACS_KEEP_S3=1
// the records are left there to be read with another client.
func TestALiveServerOnS3IsSeenByARestore(t *testing.T) {
	r := newRig(t, false)
	cloud := r.s3Cloud(t)
	r.archive(studyFiles[:1]...)
	live := r.ownerCheck()
	live.Alive = NewAlive(nil, nil)
	if _, err := live.Advance(r.ctx, tenantID, "lab", r.st); err != nil {
		t.Fatal(err)
	}
	path, _ := r.backup()
	t.Logf("bucket %s, records %s and %s", cloud.S3.Bucket, cloud.S3.Prefix+layout.OwnerKey, cloud.S3.Prefix+layout.OwnerAliveKey)
	if os.Getenv(keepS3Env) != "1" {
		t.Cleanup(func() {
			bs, err := live.Opener.Open(context.Background(), place.TenantOf(tenantID, "lab", r.st), cloud)
			if err != nil {
				return
			}
			defer func() { _ = bs.Close() }()
			_ = bs.Delete(context.Background(), layout.OwnerAliveKey)
			_ = bs.Delete(context.Background(), layout.OwnerKey)
		})
	}
	owner := r.s3Object(t, live, cloud, layout.OwnerKey)
	if owner == nil {
		t.Fatal("the advance wrote no owner record on the S3 storage")
	}
	counter := func() record.OwnerAlive {
		t.Helper()
		b := r.s3Object(t, live, cloud, layout.OwnerAliveKey)
		a, err := record.DecodeOwnerAlive(bytes.NewReader(b))
		if err != nil || record.VerifyOwnerAlive(a, r.keys) != nil {
			t.Fatalf("the S3 storage's liveness record %q: %v", b, err)
		}
		return a
	}
	if reason, err := live.Fence(r.ctx, tenantID, "lab", r.st); err != nil || reason != "" {
		t.Fatalf("the live server's check: %q, %v", reason, err)
	}
	first := counter()
	rn := live.Alive.Renewer(func(string) (bool, string, bool) { return true, tenantID, true })
	rn.seams.every = 100 * time.Millisecond
	if err := rn.Start(r.ctx); err != nil {
		t.Fatal(err)
	}
	stopped := false
	defer func() {
		if !stopped {
			_ = rn.Stop(r.ctx)
		}
	}()
	deadline := time.Now().Add(10 * time.Second)
	for counter().Counter < first.Counter+2 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if got := counter(); got.Counter < first.Counter+2 || got.Run != first.Run || got.Stopped {
		t.Fatalf("the S3 storage's liveness record is %+v after %+v, want it renewed twice by the same run", got, first)
	}
	if got := r.s3Object(t, live, cloud, layout.OwnerKey); !bytes.Equal(got, owner) {
		t.Fatalf("the renewals changed the owner record: %q, then %q", owner, got)
	}

	cfg := r.restoreConfig(path, "refused")
	cfg.seams.aliveWait = func(ctx context.Context, _ time.Duration) error { return sleepCtx(ctx, time.Second) }
	_, err := Restore(r.ctx, cfg)
	if fault.KindOf(err) != fault.Conflict || !strings.Contains(fault.Message(err), "is written by a running server") ||
		!strings.Contains(fault.Message(err), "Nothing was written") {
		t.Fatalf("the restore while the server renews answered %v, want a conflict naming the running server", err)
	}
	if got := r.s3Object(t, live, cloud, layout.OwnerKey); !bytes.Equal(got, owner) {
		t.Fatalf("the refused restore changed the S3 storage's owner record: %q, then %q", owner, got)
	}

	if err := rn.Stop(r.ctx); err != nil {
		t.Fatal(err)
	}
	stopped = true
	if err := live.Alive.Stop(r.ctx, true); err != nil {
		t.Fatal(err)
	}
	if got := counter(); !got.Stopped || got.Run != first.Run {
		t.Fatalf("after the clean stop the S3 storage's liveness record is %+v, want it marked stopped by the same run", got)
	}
	cfg = r.restoreConfig(path, "taken")
	waits := 0
	cfg.seams.aliveWait = func(context.Context, time.Duration) error { waits++; return nil }
	rep, err := Restore(r.ctx, cfg)
	if err != nil || len(rep.Tenants) != 1 {
		t.Fatalf("the restore after the clean stop: %+v, %v", rep.Tenants, err)
	}
	if waits != 0 {
		t.Errorf("the restore after the clean stop waited %d times, want none", waits)
	}
	taken, err := record.DecodeOwner(bytes.NewReader(r.s3Object(t, live, cloud, layout.OwnerKey)))
	was, err2 := record.DecodeOwner(bytes.NewReader(owner))
	if err != nil || err2 != nil || taken.Generation != was.Generation+1 {
		t.Errorf("after the restore the S3 storage's owner record is %+v (%v, %v), want it one generation past %d", taken, err, err2, was.Generation)
	}
}
