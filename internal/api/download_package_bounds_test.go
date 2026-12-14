// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// revoke revokes the package of id as the tenant's reader, who made it.
func (f *packageFixture) revoke(t *testing.T, id string) {
	t.Helper()
	mustCall[*v1.RevokePackageResponse](t, "revoke", call(f.as(f.lab1Reader).downloads.RevokePackage, &v1.RevokePackageRequest{Tenant: "lab1", Id: id}))
}

// TestPackageLinkServesAtMostOneRange guards the link against a request that
// names many ranges: each would reopen a member in the storage, so the Range
// header of a request with more than one range is ignored and the whole part
// answered (RFC 9110 14.2), while one range, If-Range and HEAD are served as
// before.
func TestPackageLinkServesAtMostOneRange(t *testing.T) {
	t.Parallel()
	f := newPackageFixture(t)
	made := f.made(t, nil)
	url := made.GetParts()[0].GetUrl()
	whole := f.fetch(t, http.MethodGet, url)
	if whole.status != http.StatusOK {
		t.Fatalf("the part: %d", whole.status)
	}
	many := f.fetch(t, http.MethodGet, url, "Range", "bytes=0-9,20-29,40-49")
	if many.status != http.StatusOK || !bytes.Equal(many.body, whole.body) || many.header.Get("Content-Range") != "" ||
		strings.HasPrefix(many.header.Get("Content-Type"), "multipart/") {
		t.Errorf("three ranges: %d, %d bytes, Content-Range %q, type %q; want the whole part with 200", many.status, len(many.body),
			many.header.Get("Content-Range"), many.header.Get("Content-Type"))
	}
	one := f.fetch(t, http.MethodGet, url, "Range", "bytes=20-29")
	if one.status != http.StatusPartialContent || !bytes.Equal(one.body, whole.body[20:30]) {
		t.Errorf("one range: %d, %d bytes", one.status, len(one.body))
	}
	if head := f.fetch(t, http.MethodHead, url, "Range", "bytes=0-9,20-29"); head.status != http.StatusOK || len(head.body) != 0 {
		t.Errorf("HEAD with two ranges: %d, %d bytes", head.status, len(head.body))
	}
}

// TestPackageLayoutIsBuiltOnceAndNeverJudgesTheState guards the layout kept
// for the parts being served: requests for one part, a download manager's
// ranges, lay it out once; and the package's state is judged at every request
// before the layout is used, so a revoked package is refused although its
// layout is held.
func TestPackageLayoutIsBuiltOnceAndNeverJudgesTheState(t *testing.T) {
	t.Parallel()
	f := newPackageFixture(t)
	var built atomic.Int64
	api.SetLayoutBuilt(f.links.h, func() { built.Add(1) })
	made := f.made(t, nil)
	url := made.GetParts()[0].GetUrl()
	whole := f.fetch(t, http.MethodGet, url)
	for _, r := range []string{"bytes=0-99", "bytes=100-199", "bytes=200-"} {
		if a := f.fetch(t, http.MethodGet, url, "Range", r); a.status != http.StatusPartialContent {
			t.Fatalf("range %s: %d", r, a.status)
		}
	}
	if n := built.Load(); n != 1 {
		t.Errorf("the part was laid out %d times for four requests, want once", n)
	}
	if len(whole.body) == 0 {
		t.Fatal("no body")
	}
	f.revoke(t, made.GetPackage().GetId())
	if a := f.fetch(t, http.MethodGet, url, "Range", "bytes=0-99"); a.status != http.StatusGone || !strings.Contains(string(a.body), "revoked") {
		t.Errorf("a revoked package with its layout held: %d %q", a.status, clipBody(a.body))
	}
	if n := built.Load(); n != 1 {
		t.Errorf("%d layouts built, want the one", n)
	}
}

// TestRevokeEndsATransferInProgress guards a link's transfer that is running
// when its package is revoked: the connection is cut within the check
// interval and the client sees a body that stops short, never the whole.
func TestRevokeEndsATransferInProgress(t *testing.T) {
	t.Parallel()
	f := newPackageFixture(t)
	api.SetRecheck(f.links.h, 50*time.Millisecond)
	made := f.made(t, nil)
	url := made.GetParts()[0].GetUrl()
	whole := f.fetch(t, http.MethodGet, url)
	if whole.status != http.StatusOK {
		t.Fatalf("the part: %d", whole.status)
	}

	// The second read of a member waits until the transfer is cut, as a slow
	// storage would be waited on.
	var reads atomic.Int64
	held, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	var once sync.Once
	api.SetPackageRead(f.links.h, func(ctx context.Context) {
		if reads.Add(1) > 1 {
			once.Do(func() { close(held) })
			select {
			case <-ctx.Done():
			case <-release:
			}
		}
	})
	type result struct {
		status int
		body   []byte
		err    error
	}
	done := make(chan result, 1)
	go func() {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, f.links.url+url, nil)
		if err != nil {
			done <- result{err: err}
			return
		}
		res, err := f.links.client.Do(req) //nolint:gosec // G704: the test's own server.
		if err != nil {
			done <- result{err: err}
			return
		}
		defer func() { _ = res.Body.Close() }()
		body, err := io.ReadAll(res.Body)
		done <- result{status: res.StatusCode, body: body, err: err}
	}()
	select {
	case <-held:
	case <-time.After(20 * time.Second):
		t.Fatal("the transfer never reached its second read")
	}
	f.revoke(t, made.GetPackage().GetId())
	select {
	case r := <-done:
		if r.err == nil && len(r.body) >= len(whole.body) {
			t.Errorf("a revoked package's transfer ended whole: %d, %d bytes", r.status, len(r.body))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the transfer was not cut after the package was revoked")
	}
	// The cut transfer's entry says why it ended: the revoke, not the
	// canceled read it caused.
	var cut []master.AuditEntry
	for _, en := range f.tenantLog("lab1") {
		if en.Method == api.PackagePattern && en.Outcome == master.OutcomeFailed {
			cut = append(cut, en)
		}
	}
	if len(cut) != 1 || cut[0].Reason != "this link was revoked" {
		t.Errorf("the cut transfer's entries: %+v, want one failed with the reason %q", cut, "this link was revoked")
	}
}

// TestAFailedPackageLookupDoesNotCutATransfer guards a transfer whose
// package's checks meet a passing database fault: the fault says nothing
// about the link, so the transfer runs to its last byte.
func TestAFailedPackageLookupDoesNotCutATransfer(t *testing.T) {
	t.Parallel()
	f := newPackageFixture(t)
	api.SetRecheck(f.links.h, 20*time.Millisecond)
	// The seams are set before any transfer and armed after the first, so
	// no check of a finished transfer reads them while they change.
	var armed atomic.Bool
	var checks atomic.Int64
	api.SetPackageLookupFails(f.links.h, func() error {
		if !armed.Load() {
			return nil
		}
		checks.Add(1)
		return fault.New(fault.Unavailable, "the database is briefly unreachable")
	})
	// Every read of a member waits until several checks have met the fault.
	api.SetPackageRead(f.links.h, func(ctx context.Context) {
		deadline := time.Now().Add(10 * time.Second)
		for armed.Load() && checks.Load() < 5 && time.Now().Before(deadline) && ctx.Err() == nil {
			time.Sleep(5 * time.Millisecond)
		}
	})
	made := f.made(t, nil)
	url := made.GetParts()[0].GetUrl()
	whole := f.fetch(t, http.MethodGet, url)
	if whole.status != http.StatusOK {
		t.Fatalf("the part: %d", whole.status)
	}
	armed.Store(true)
	a := f.fetch(t, http.MethodGet, url)
	if checks.Load() < 5 {
		t.Fatalf("%d checks ran during the transfer, want several", checks.Load())
	}
	if a.status != http.StatusOK || a.readErr != nil || !bytes.Equal(a.body, whole.body) {
		t.Errorf("a transfer whose checks met a passing fault: %d, %v, %d of %d bytes", a.status, a.readErr, len(a.body), len(whole.body))
	}
}

// bigPackageFixture is a package fixture whose archive also holds an instance
// of more than the window the reader reads ahead.
func newBigPackageFixture(t *testing.T) (*packageFixture, tenant.SeriesInstance, label.Path) {
	t.Helper()
	f := newPlaceFixture(t)
	files, _ := metaFiles(t)
	big := largeFile(t, 3<<20, '5')
	a := receiveArchive(t, f, append(slices.Clone(files), big))
	var path label.Path
	var in tenant.SeriesInstance
	for _, p := range a.seriesList(t) {
		for _, h := range a.held(t, p) {
			if h.Size == int64(len(big)) {
				path, in = p, h
			}
		}
	}
	if in.SOPInstanceUID == "" {
		t.Fatal("the large instance is not held")
	}
	return &packageFixture{placeFixture: f, a: a, path: path, held: a.held(t, path), links: servePackages(t, f.env)}, in, path
}

// TestPackageLinkChecksALargeMemberAgainstItsChecksum guards the check of a
// member larger than the read-ahead window: its stored bytes changed after
// they were archived, a full GET is cut short, and the damage is recorded as
// a read of the single instance records it.
func TestPackageLinkChecksALargeMemberAgainstItsChecksum(t *testing.T) {
	t.Parallel()
	f, in, path := newBigPackageFixture(t)
	good := f.a.bytesOf(t, in)
	made := f.made(t, func(r *v1.CreatePackageRequest) {
		r.References = []string{path.Patient + "/" + path.Study + "/" + path.Series}
	})
	url := made.GetParts()[0].GetUrl()
	whole := f.fetch(t, http.MethodGet, url)
	if whole.status != http.StatusOK || whole.readErr != nil || !bytes.Contains(whole.body, good[len(good)-64:]) {
		t.Fatalf("before the change: %d %v", whole.status, whole.readErr)
	}

	changed := slices.Clone(good)
	changed[len(changed)-1] ^= 0xFF
	if _, err := f.a.store.Put(context.Background(), in.Key, bytes.NewReader(changed)); err != nil {
		t.Fatal(err)
	}
	got := f.fetch(t, http.MethodGet, url)
	if got.status != http.StatusOK || got.readErr == nil || len(got.body) >= len(whole.body) {
		t.Fatalf("a member whose stored bytes changed: %d, %d bytes, %v; want a body cut short", got.status, len(got.body), got.readErr)
	}
	if bytes.Contains(got.body, changed[len(changed)-64:]) {
		t.Error("the changed bytes reached the client as a whole member")
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		marks, err := f.a.p.DamagedInstances(context.Background(), []string{in.SOPInstanceUID})
		if err != nil {
			t.Fatal(err)
		}
		if len(marks) == 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the instance is not marked damaged after the transfer met its changed bytes")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestPackageAtItsBoundReadsNothingForCRC guards the order of a ZIP's
// creation: a key that holds the most packages it may is refused before any
// instance is read to fill a CRC-32.
func TestPackageAtItsBoundReadsNothingForCRC(t *testing.T) {
	t.Parallel()
	f := newPackageFixture(t)
	f.setSetting(tenantScope("lab1"), "download.packages-per-key", "1")
	f.made(t, nil)
	// An instance archived before the catalog kept CRC-32s reads unknown.
	if _, err := openSQLite(t, tenantSQLiteFile(t, f.data, "lab1")).Exec(`UPDATE instances SET crc32 = NULL`); err != nil {
		t.Fatal(err)
	}
	var filled atomic.Int64
	api.SetCRCFilled(f.handlers, func() { filled.Add(1) })
	zip := func(r *v1.CreatePackageRequest) { r.Format = v1.PackageFormat_PACKAGE_FORMAT_ZIP }
	if o := f.create(f.lab1Reader, zip); o.code() != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "download.packages-per-key") {
		t.Fatalf("a ZIP past the bound: %v", o.err)
	}
	if n := filled.Load(); n != 0 {
		t.Errorf("%d instances were read for their CRC-32 before the bound refused the package", n)
	}
	// Within the bound the same ZIP does read them.
	f.setSetting(tenantScope("lab1"), "download.packages-per-key", "5")
	f.made(t, zip)
	if filled.Load() == 0 {
		t.Error("no instance was read for its CRC-32 by a ZIP made within the bound: the check above proves nothing")
	}
}

// TestPlansPerCallerAreBounded guards the cost one caller can put on the
// server by planning packages: while two of its plans run, a third is
// refused as exhausted before it reads anything, and once they end the
// caller plans again.
func TestPlansPerCallerAreBounded(t *testing.T) {
	t.Parallel()
	f := newPackageFixture(t)
	// An instance archived before the catalog kept CRC-32s reads unknown, so
	// a ZIP's plan reads it, where the seam holds the plan open.
	if _, err := openSQLite(t, tenantSQLiteFile(t, f.data, "lab1")).Exec(`UPDATE instances SET crc32 = NULL`); err != nil {
		t.Fatal(err)
	}
	var entered atomic.Int64
	held, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var closeRelease sync.Once
	t.Cleanup(func() { closeRelease.Do(func() { close(release) }) })
	api.SetCRCFilled(f.handlers, func() {
		if entered.Add(1) == 2 {
			once.Do(func() { close(held) })
		}
		<-release
	})
	zip := func(r *v1.CreatePackageRequest) { r.Format = v1.PackageFormat_PACKAGE_FORMAT_ZIP }
	done := make(chan outcome, 2)
	for range 2 {
		go func() { done <- f.create(f.lab1Reader, zip) }()
	}
	// Each plan reads its instances one after another, so two entries of
	// the seam come from the two plans only once both are inside it.
	select {
	case <-held:
	case <-time.After(20 * time.Second):
		t.Fatal("the two plans never reached their reads")
	}
	if o := f.create(f.lab1Reader, nil); o.code() != connect.CodeResourceExhausted || !strings.Contains(o.message(), "try again") {
		t.Errorf("a third plan by the same caller: %v, want it refused as exhausted", o.err)
	}
	closeRelease.Do(func() { close(release) })
	for range 2 {
		if o := <-done; o.err != nil {
			t.Errorf("a held plan: %v", o.err)
		}
	}
	f.made(t, nil)
}
