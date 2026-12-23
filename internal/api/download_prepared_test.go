// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/packaging"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// keepOpen is a store the preparer may close without closing the tenant's.
type keepOpen struct{ blob.Store }

// Close leaves the shared store open.
func (keepOpen) Close() error { return nil }

// archiveSource reads the archived objects straight from the fixture's
// storage, as checkedread.Stores does from a tenant's.
type archiveSource struct{ store blob.Store }

// Open implements packaging.Source.
func (s archiveSource) Open(ctx context.Context, obj checkedread.Object, offset, length int64) (checkedread.Opened, error) {
	body, err := s.store.Read(ctx, obj.Key, offset, length)
	return checkedread.Opened{Body: body}, err
}

// preparer returns the preparation of the fixture's lab1, over its database
// and its storage, bounded as a server is (the default decode bounds).
func (f *packageFixture) preparer(t *testing.T, maxBytes int64) *packaging.Preparer {
	t.Helper()
	p, err := packaging.NewPreparer(packaging.PrepareConfig{
		DB: f.a.p, Source: archiveSource{f.a.store}, Catalog: f.a.p, Decode: &checkedread.Slots{},
		Open:     func(context.Context, string) (blob.Store, error) { return keepOpen{f.a.store}, nil },
		MaxBytes: func(context.Context) (int64, error) { return maxBytes, nil },
		// The tenant's bound on converted copies as built in, and no
		// reserve, so the test's disk never decides the outcome.
		MaxPrepared: func(context.Context) (int64, error) { return 100 << 30, nil },
		Reserve:     func(context.Context) (settings.Reserve, error) { return settings.Reserve{}, nil },
		Now:         f.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestPreparedPackageIsRefusedUntilItsBytesAreWritten guards a package asked
// in another transfer syntax: it is made PREPARING at once with no archive
// size, its link answers 503 with Retry-After until the preparation ends, a
// lossy or unknown syntax is refused when it is asked for, and part_bytes
// cannot be set because the sizes are not known.
func TestPreparedPackageIsRefusedUntilItsBytesAreWritten(t *testing.T) {
	t.Parallel()
	f := newPackageFixture(t)
	made := f.made(t, func(r *v1.CreatePackageRequest) { r.TransferSyntax = "1.2.840.10008.1.2.1" })
	if made.GetPackage().GetState() != v1.PackageState_PACKAGE_STATE_PREPARING {
		t.Errorf("the package is %s when made, not PREPARING", made.GetPackage().GetState())
	}
	if n := made.GetParts()[0].GetArchiveBytes(); n != 0 {
		t.Errorf("the plan states %d archive bytes of a package not yet written", n)
	}
	got := f.fetch(t, http.MethodGet, made.GetParts()[0].GetUrl())
	if got.status != http.StatusServiceUnavailable || got.header.Get("Retry-After") == "" {
		t.Errorf("the link of a package being prepared: %d, Retry-After %q", got.status, got.header.Get("Retry-After"))
	}
	for name, mod := range map[string]func(*v1.CreatePackageRequest){
		"a lossy syntax":   func(r *v1.CreatePackageRequest) { r.TransferSyntax = "1.2.840.10008.1.2.4.50" },
		"an unknown one":   func(r *v1.CreatePackageRequest) { r.TransferSyntax = "1.2.3.4" },
		"with part_bytes":  func(r *v1.CreatePackageRequest) { r.TransferSyntax = "1.2.840.10008.1.2.1"; r.PartBytes = 64 << 20 },
		"a malformed UID":  func(r *v1.CreatePackageRequest) { r.TransferSyntax = "not a uid" },
		"a retired syntax": func(r *v1.CreatePackageRequest) { r.TransferSyntax = "1.2.840.10008.1.2.2" },
	} {
		if o := f.create(f.lab1Reader, mod); o.code() != connect.CodeInvalidArgument {
			t.Errorf("%s: code %v (%v), want invalid argument", name, o.code(), o.err)
		}
	}
}

// TestPreparedPackageIsServedFromItsOwnBytes guards the preparation end to
// end over the fixture's mixed corpus (Explicit VR, RLE, JPEG 2000 and a
// file with trailing padding): every member of the archive is in the asked
// transfer syntax, its pixels are the archived instance's, the manifest's
// digests are those of the bytes served, a range of the archive is byte-exact,
// the package's size is that of the converted bytes, download_ready is told
// once with the counts only, and the bytes are removed from the storage with
// the archived instances untouched when the package is revoked.
func TestPreparedPackageIsServedFromItsOwnBytes(t *testing.T) {
	t.Parallel()
	f := newPackageFixture(t)
	const target = "1.2.840.10008.1.2.1"
	// Every series the fixture archived, so the package holds the whole
	// corpus: instances stored in three transfer syntaxes.
	var refs []string
	var held []tenant.SeriesInstance
	for _, p := range f.a.seriesList(t) {
		refs = append(refs, p.Patient+"/"+p.Study+"/"+p.Series)
		held = append(held, f.a.held(t, p)...)
	}
	made := f.made(t, func(r *v1.CreatePackageRequest) { r.References, r.TransferSyntax = refs, target })
	id := made.GetPackage().GetId()
	ctx := context.Background()
	if err := f.preparer(t, 1<<30).Prepare(ctx, id); err != nil {
		t.Fatal(err)
	}
	pk, err := f.a.p.Package(ctx, id)
	if err != nil || pk.State != tenant.PackageReady || pk.ETag == "" {
		t.Fatalf("after the preparation the package is %+v (%v)", pk, err)
	}
	whole := f.fetch(t, http.MethodGet, made.GetParts()[0].GetUrl())
	if whole.status != http.StatusOK || whole.readErr != nil {
		t.Fatalf("the link: %d %v %q", whole.status, whole.readErr, clipBody(whole.body))
	}
	if whole.header.Get("Content-Length") != strconv.Itoa(len(whole.body)) {
		t.Errorf("Content-Length %s, the archive is %d bytes", whole.header.Get("Content-Length"), len(whole.body))
	}
	names, got := tarEntries(t, whole.body)
	manifest := sumLines(t, got[names[0]])
	var total int64
	for _, in := range held {
		var name string
		for n := range got {
			if strings.HasSuffix(n, "/"+in.SOPInstanceUID+".dcm") {
				name = n
			}
		}
		body, ok := got[name]
		if !ok {
			t.Errorf("the archive has no member for %s (left out: %v)", in.SOPInstanceUID, pk.Files)
			continue
		}
		total += int64(len(body))
		ts, err := header.ReadTransferSyntax(bytes.NewReader(body), int64(len(body)))
		if err != nil || ts != target {
			t.Errorf("%s is in %q (%v), not %s", name, ts, err, target)
		}
		sum := sha256.Sum256(body)
		if manifest[strings.TrimPrefix(name, id+"/")] != hex.EncodeToString(sum[:]) {
			t.Errorf("%s: the manifest says %s, the bytes are %x", name, manifest[name], sum)
		}
	}
	if len(held) < 4 {
		t.Fatalf("the fixture archived %d instances; the check needs several syntaxes", len(held))
	}
	if pk.Bytes != total {
		t.Errorf("the package's size is %d, its members' bytes are %d", pk.Bytes, total)
	}
	// A range of the archive is the bytes of the whole at those offsets.
	mid := len(whole.body) / 2
	part := f.fetch(t, http.MethodGet, made.GetParts()[0].GetUrl(), "Range", "bytes="+strconv.Itoa(mid-100)+"-"+strconv.Itoa(mid+900))
	if part.status != http.StatusPartialContent || !bytes.Equal(part.body, whole.body[mid-100:mid+901]) {
		t.Errorf("a range of the archive: %d, %d bytes", part.status, len(part.body))
	}
	if got := f.fetch(t, http.MethodGet, made.GetParts()[0].GetUrl()); got.header.Get("ETag") != whole.header.Get("ETag") {
		t.Errorf("the ETag changed between two reads: %s then %s", whole.header.Get("ETag"), got.header.Get("ETag"))
	}

	events := f.downloadEvents(t)
	if len(events) != 1 || events[0].Type != tenant.EventDownloadReady {
		t.Fatalf("the events after the preparation: %+v", events)
	}
	payload, _ := json.Marshal(events[0].Payload)
	var fields map[string]any
	_ = json.Unmarshal(payload, &fields)
	if len(fields) != 4 || fields["package"] != id || fields["files"] != float64(len(held)) {
		t.Errorf("the event carries more than the id and the counts, or the wrong ones: %s", payload)
	}

	// Revoked, the converted bytes are removed by the server's sweep and the
	// archived instances stay.
	if o := call(f.as(f.lab1Reader).downloads.RevokePackage, &v1.RevokePackageRequest{Tenant: "lab1", Id: id}); o.err != nil {
		t.Fatal(o.err)
	}
	copies, err := f.a.p.PackagesWithPreparedBytes(ctx, f.now(), tenant.MaxPackageWork)
	if err != nil || len(copies) != 1 || copies[0].ID != id || copies[0].Why != tenant.PreparedEndRevoked {
		t.Fatalf("the packages with prepared bytes after the revoke: %+v (%v)", copies, err)
	}
	n, err := packaging.RemovePrepared(ctx, f.a.store, id)
	if err != nil || n != len(held) {
		t.Errorf("RemovePrepared removed %d (%v), the package had %d members", n, err, len(held))
	}
	for _, in := range held {
		if st, err := f.a.store.Stat(ctx, in.Key); err != nil || st.Size == 0 {
			t.Errorf("the archived instance %s was touched by the removal: %v", in.Key, err)
		}
	}
	if left, _ := f.a.store.List(ctx, blob.ListOptions{Prefix: tenant.PreparedPrefix(id), Limit: 10}); len(left.Keys) != 0 {
		t.Errorf("converted bytes are left: %v", left.Keys)
	}
}

// downloadEvents returns lab1's download events in order.
func (f *packageFixture) downloadEvents(t *testing.T) []tenant.Event {
	t.Helper()
	page, err := f.a.p.(tenant.Events).ReadEvents(context.Background(), "", tenant.DownloadEventTypes(), tenant.MaxEventPage)
	if err != nil {
		t.Fatal(err)
	}
	return page.Events
}

// TestPreparedPackageIsRefusedPastTheTenantsQuota guards quota.bytes for the
// converted copies of a package: they are written to the tenant's storage, so
// a request whose set alone, as stored, would take the tenant past the quota
// is refused at once with the reason; a quota with room lets it be made, and
// a package of the instances as stored is not judged by it, since it writes
// nothing.
func TestPreparedPackageIsRefusedPastTheTenantsQuota(t *testing.T) {
	t.Parallel()
	f := newPackageFixture(t)
	prepared := func(r *v1.CreatePackageRequest) { r.TransferSyntax = "1.2.840.10008.1.2.1" }
	setQuota := func(v string) {
		t.Helper()
		call(f.as(f.instAdmin).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: settings.QuotaBytes, Scope: tenantScope("lab1"), Value: v}})
	}
	setQuota("1KiB")
	o := f.create(f.lab1Reader, prepared)
	if o.code() != connect.CodeFailedPrecondition || !strings.Contains(o.err.Error(), "quota.bytes") {
		t.Errorf("a prepared package past the quota: %v (%v), want a failed precondition naming quota.bytes", o.code(), o.err)
	}
	if o := f.create(f.lab1Reader, nil); o.err != nil {
		t.Errorf("a package of the instances as stored, whatever the quota: %v", o.err)
	}
	setQuota("1GiB")
	if o := f.create(f.lab1Reader, prepared); o.err != nil {
		t.Errorf("a prepared package within the quota: %v", o.err)
	}
}

// TestACompressingTargetIsNotRefusedForTheSizeOfItsSources guards the check
// ahead of a preparation: JPEG 2000 lossless copies can be smaller than the
// instances as stored, so a quota the sources alone would pass is not a reason
// to refuse the package; only a tenant already past its quota is.
func TestACompressingTargetIsNotRefusedForTheSizeOfItsSources(t *testing.T) {
	t.Parallel()
	f := newPackageFixture(t)
	j2k := func(r *v1.CreatePackageRequest) { r.TransferSyntax = "1.2.840.10008.1.2.4.90" }
	// The fixture's files take 151,518 bytes; the room left is smaller than
	// the sources, which an uncompressed copy would need.
	call(f.as(f.instAdmin).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: settings.QuotaBytes, Scope: tenantScope("lab1"), Value: "152000"}})
	plain := func(r *v1.CreatePackageRequest) { r.TransferSyntax = "1.2.840.10008.1.2.1" }
	if o := f.create(f.lab1Reader, plain); o.code() != connect.CodeFailedPrecondition {
		t.Fatalf("an uncompressed package with no room: %v, want a failed precondition", o.err)
	}
	if o := f.create(f.lab1Reader, j2k); o.err != nil {
		t.Errorf("a JPEG 2000 package, whose copies may be smaller than the room: %v", o.err)
	}
	for _, quota := range []string{"100000", "151518"} {
		call(f.as(f.instAdmin).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: settings.QuotaBytes, Scope: tenantScope("lab1"), Value: quota}})
		if o := f.create(f.lab1Reader, j2k); o.code() != connect.CodeFailedPrecondition || !strings.Contains(o.err.Error(), "is at its quota.bytes") {
			t.Errorf("a JPEG 2000 package for a tenant at quota %s: %v, want a failed precondition saying it is at its quota", quota, o.err)
		}
	}
}
