// SPDX-License-Identifier: Apache-2.0

package packaging_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/blob/dir"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/packaging"
	"github.com/amrshadid/nopacs/internal/tenant"
)

const (
	explicitLE = "1.2.840.10008.1.2.1"
	jpeg2000LL = "1.2.840.10008.1.2.4.90"
)

// corpus reads a public test file of the repository.
func corpus(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "receive", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fakeDB is the preparation's view of a tenant's database, in memory: the
// members of one package and the instances they were made from.
type fakeDB struct {
	pk        tenant.Package
	members   []tenant.PackageMember
	left      []tenant.PackageLeftOut
	instances map[string]tenant.SeriesInstance
	recorded  []int
	// refuse, when set, is what recording a prepared member answers.
	refuse  error
	changes []tenant.PackageStateChange
	// otherPrepared is what the tenant's other packages' prepared copies
	// hold.
	otherPrepared int64
}

func (d *fakeDB) PreparedBytes(context.Context) (int64, error) {
	n := d.otherPrepared
	for _, m := range d.members {
		if m.Prepared {
			n += m.Size
		}
	}
	return n, nil
}

func (d *fakeDB) Package(context.Context, string) (tenant.Package, error) {
	d.pk.Files, d.pk.Parts = int64(len(d.members)), 1
	return d.pk, nil
}

func (d *fakeDB) PackageMembers(context.Context, string, int, master.Page) ([]tenant.PackageMember, string, error) {
	return append([]tenant.PackageMember(nil), d.members...), "", nil
}

func (d *fakeDB) PackageMembersToPrepare(_ context.Context, _ string, limit int) ([]tenant.PackageMember, error) {
	var out []tenant.PackageMember
	for _, m := range d.members {
		if !m.Prepared && len(out) < limit {
			out = append(out, m)
		}
	}
	return out, nil
}

func (d *fakeDB) RecordPreparedMember(_ context.Context, _ string, ord int, m tenant.PreparedMember) error {
	if d.refuse != nil {
		return d.refuse
	}
	d.recorded = append(d.recorded, ord)
	d.members[ord].Size, d.members[ord].SHA256, d.members[ord].Prepared = m.Size, m.SHA256, true
	return nil
}

func (d *fakeDB) LeavePreparedMemberOut(_ context.Context, _ string, ord int, left tenant.PackageLeftOut) (tenant.Package, error) {
	if len(d.members) == 1 {
		return tenant.Package{}, tenant.Precondition("the package's last member cannot be left out")
	}
	d.members = append(d.members[:ord], d.members[ord+1:]...)
	for i := range d.members {
		d.members[i].Ord = i
	}
	d.left = append(d.left, left)
	return d.pk, nil
}

func (d *fakeDB) SetPackageState(_ context.Context, _ string, c tenant.PackageStateChange) (tenant.Package, error) {
	d.changes = append(d.changes, c)
	d.pk.State, d.pk.ETag, d.pk.GoneReason = c.State, c.ETag, c.Reason
	return d.pk, nil
}

func (d *fakeDB) InstanceSeriesPaths(_ context.Context, uids []string) (map[string]label.Path, error) {
	out := map[string]label.Path{}
	for _, u := range uids {
		if _, ok := d.instances[u]; ok {
			out[u] = label.Path{Patient: "p", Study: "s", Series: "r"}
		}
	}
	return out, nil
}

func (d *fakeDB) PackageLeftOut(context.Context, string) ([]tenant.PackageLeftOut, error) {
	return append([]tenant.PackageLeftOut(nil), d.left...), nil
}

func (d *fakeDB) CatalogSeries(context.Context, label.Path) (tenant.CatalogSeries, error) {
	return tenant.CatalogSeries{}, nil
}

func (d *fakeDB) Search(context.Context, tenant.SearchQuery) (tenant.SearchResult, error) {
	return tenant.SearchResult{}, nil
}

func (d *fakeDB) HeldInstance(_ context.Context, _ label.Path, uid string) (tenant.SeriesInstance, error) {
	return d.instances[uid], nil
}

// fakeSource serves each instance's bytes by its key and fails the
// failAt-th open, counting every open.
type fakeSource struct {
	files  map[string][]byte
	opens  int
	failAt int
}

func (s *fakeSource) Open(_ context.Context, obj checkedread.Object, _, _ int64) (checkedread.Opened, error) {
	s.opens++
	if s.opens == s.failAt {
		return checkedread.Opened{}, fault.New(fault.Unavailable, "the storage does not answer")
	}
	return checkedread.Opened{Body: io.NopCloser(bytes.NewReader(s.files[obj.Key]))}, nil
}

// fakeDecode bounds the transcodes at max bytes.
type fakeDecode struct{ max int64 }

func (d fakeDecode) TakeDecode(context.Context) (func(), error) { return func() {}, nil }
func (d fakeDecode) DecodeBounds() (int64, int)                 { return d.max, 1 }

// prepFixture is a package of the named corpus files, preparing for target.
type prepFixture struct {
	db    *fakeDB
	src   *fakeSource
	store *dir.Store
	files map[string][]byte
	// maxPrepared is download.prepared-bytes; reserve is storage.reserve,
	// and usage, when known, the storage's space as it reports it.
	maxPrepared int64
	// quota is quota.bytes, 0 for none, and heldElse what the quota counts
	// besides the prepared copies.
	quota, heldElse int64
	reserve         settings.Reserve
	usage           blob.Usage
}

func newPrepFixture(t *testing.T, target string, names ...string) *prepFixture {
	t.Helper()
	store, err := dir.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	f := &prepFixture{db: &fakeDB{instances: map[string]tenant.SeriesInstance{}}, src: &fakeSource{files: map[string][]byte{}}, store: store, files: map[string][]byte{},
		maxPrepared: 1 << 40}
	f.db.pk = tenant.Package{ID: "pk", State: tenant.PackagePreparing, TransferSyntax: target, PreparedStorage: "main", Format: tenant.PackageTar,
		Layout: tenant.PackagePlain, FixedTime: time.Unix(1_700_000_000, 0).UTC()}
	for i, n := range names {
		b := corpus(t, n)
		uid := "uid" + string(rune('a'+i))
		key := "data/" + uid
		f.src.files[key], f.files[uid] = b, b
		sum := sha256.Sum256(b)
		f.db.instances[uid] = tenant.SeriesInstance{SOPInstanceUID: uid, Key: key, Storage: "main", Length: int64(len(b)), ArchivedSHA256: sum}
		f.db.members = append(f.db.members, tenant.PackageMember{Ord: i, SOPInstanceUID: uid, Path: uid + ".dcm", Size: int64(len(b)), SHA256: sum})
	}
	return f
}

func (f *prepFixture) preparer(t *testing.T, maxDecode, maxPackage int64) *packaging.Preparer {
	t.Helper()
	p, err := packaging.NewPreparer(packaging.PrepareConfig{
		DB: f.db, Source: f.src, Catalog: f.db, Decode: fakeDecode{maxDecode},
		Open:        func(context.Context, string) (blob.Store, error) { return keepOpenStore{f.store, f.usage}, nil },
		MaxBytes:    func(context.Context) (int64, error) { return maxPackage, nil },
		MaxPrepared: func(context.Context) (int64, error) { return f.maxPrepared, nil },
		Quota:       func(context.Context) (tenant.QuotaBounds, error) { return tenant.QuotaBounds{Bytes: f.quota}, nil },
		Use: func(ctx context.Context) (tenant.QuotaUse, error) {
			n, _ := f.db.PreparedBytes(ctx)
			return tenant.QuotaUse{HeldBytes: f.heldElse, PreparedBytes: n}, nil
		},
		Reserve: func(context.Context) (settings.Reserve, error) { return f.reserve, nil },
		Now:     func() time.Time { return time.Unix(1_700_000_100, 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// keepOpenStore is a store the preparer may close without closing the
// test's, reporting the space given when it is known.
type keepOpenStore struct {
	blob.Store
	usage blob.Usage
}

func (keepOpenStore) Close() error { return nil }

func (s keepOpenStore) Usage(ctx context.Context) (blob.Usage, error) {
	if s.usage.Known {
		return s.usage, nil
	}
	return s.Store.Usage(ctx)
}

func (f *prepFixture) keys(t *testing.T) []string {
	t.Helper()
	page, err := f.store.List(context.Background(), blob.ListOptions{Prefix: "packages/", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return page.Keys
}

// TestPreparerWritesEachMemberOnceAndResumesWhereItStopped guards the
// preparation's durability: a pass that fails on the second member keeps what
// the first recorded, the next pass converts only the rest (the first is not
// opened again), a member stored in the asked syntax is copied byte for byte,
// and the package becomes ready with the tag and the total of the bytes
// written.
func TestPreparerWritesEachMemberOnceAndResumesWhereItStopped(t *testing.T) {
	t.Parallel()
	f := newPrepFixture(t, explicitLE, "SC_rgb_rle_2frame.dcm", "ct2n-6293.dcm")
	p := f.preparer(t, 1<<30, 1<<30)
	f.src.failAt = 2
	err := p.Prepare(context.Background(), "pk")
	if err == nil || fault.KindOf(err) != fault.Unavailable {
		t.Fatalf("the first pass: %v, want the storage's failure", err)
	}
	if len(f.db.recorded) != 1 || f.db.pk.State != tenant.PackagePreparing {
		t.Fatalf("after the failed pass: recorded %v, state %s", f.db.recorded, f.db.pk.State)
	}
	if err := p.Prepare(context.Background(), "pk"); err != nil {
		t.Fatal(err)
	}
	if f.src.opens != 3 {
		t.Errorf("the archived instances were opened %d times, want 3 (the first member once)", f.src.opens)
	}
	if got := f.db.recorded; len(got) != 2 || got[0] != 0 || got[1] != 1 {
		t.Errorf("recorded %v, want each member once, in order", got)
	}
	if f.db.pk.State != tenant.PackageReady || f.db.pk.ETag == "" {
		t.Fatalf("the package is %s with tag %q", f.db.pk.State, f.db.pk.ETag)
	}
	last := f.db.changes[len(f.db.changes)-1]
	if last.Bytes != f.db.members[0].Size+f.db.members[1].Size {
		t.Errorf("the total is %d, the members' sizes add to %d", last.Bytes, f.db.members[0].Size+f.db.members[1].Size)
	}
	// The tag names the path-safety version the package was stored with.
	old := newPrepFixture(t, explicitLE, "ct2n-6293.dcm")
	old.db.pk.SafePathVersion = 1
	if err := old.preparer(t, 1<<30, 1<<30).Prepare(context.Background(), "pk"); err != nil {
		t.Fatal(err)
	}
	want := packaging.Shape{ID: "pk", Format: tenant.PackageTar, Layout: tenant.PackagePlain, FixedTime: old.db.pk.FixedTime, SafePathVersion: 1}.ETag(old.db.members, 1, nil)
	current := packaging.Shape{ID: "pk", Format: tenant.PackageTar, Layout: tenant.PackagePlain, FixedTime: old.db.pk.FixedTime}.ETag(old.db.members, 1, nil)
	if old.db.pk.ETag != want || want == current {
		t.Errorf("a package stored with path-safety version 1 has tag %s, want %s (the current version's is %s)", old.db.pk.ETag, want, current)
	}
	// The member already in the asked syntax is the archived bytes.
	rc, err := f.store.Read(context.Background(), tenant.PreparedKey("pk", 1), 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	copied, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(copied, f.files["uidb"]) {
		t.Error("a member stored in the asked syntax was re-encoded instead of copied")
	}
	if got := f.keys(t); len(got) != 2 {
		t.Errorf("the storage holds %v, want the two members", got)
	}
}

// TestPreparerLeavesOutWhatItCannotConvertAndEndsAnEmptyPackage guards the
// members that cannot be written without loss or are past the transcode
// bound: each is named as left out with its reason and the later members are
// numbered again; a package of nothing else ends gone instead of being served
// empty.
func TestPreparerLeavesOutWhatItCannotConvertAndEndsAnEmptyPackage(t *testing.T) {
	t.Parallel()
	// A baseline JPEG is lossy: it cannot be made a JPEG 2000 Lossless copy,
	// which would say the image lost nothing; the RLE image can.
	f := newPrepFixture(t, jpeg2000LL, "jpeg_3frame_nobot.dcm", "MR_small_RLE.dcm")
	if err := f.preparer(t, 1<<30, 1<<30).Prepare(context.Background(), "pk"); err != nil {
		t.Fatal(err)
	}
	// The member left out is named by the archive's labels down to the
	// instance, as every reference a package left out is.
	if len(f.db.left) != 1 || f.db.left[0].Ref != "p/s/r/uida" || f.db.left[0].Reason != packaging.LeftNotConvertible {
		t.Errorf("left out: %+v", f.db.left)
	}
	if f.db.pk.State != tenant.PackageReady || len(f.db.members) != 1 || f.db.members[0].SOPInstanceUID != "uidb" || f.db.members[0].Ord != 0 {
		t.Errorf("the package: %s, members %+v", f.db.pk.State, f.db.members)
	}

	// Past the bound, every member is left out, the last one ends the package.
	g := newPrepFixture(t, explicitLE, "MR_small_RLE.dcm", "ct2n-6293.dcm")
	if err := g.preparer(t, 10, 1<<30).Prepare(context.Background(), "pk"); err != nil {
		t.Fatal(err)
	}
	if g.db.pk.State != tenant.PackageGone || !strings.Contains(g.db.pk.GoneReason, "no instance") {
		t.Errorf("a package with nothing to serve is %s (%q)", g.db.pk.State, g.db.pk.GoneReason)
	}
	if len(g.db.left) != 1 || g.db.left[0].Reason != packaging.LeftTooLarge || len(g.keys(t)) != 0 {
		t.Errorf("left out %+v, written %v", g.db.left, g.keys(t))
	}
}

// TestPreparerEndsAPackageWhoseBytesPassTheTenantBound guards the tenant's
// download.package-bytes: converted bytes that add up to more than it allows
// end the package with the reason instead of serving it.
func TestPreparerEndsAPackageWhoseBytesPassTheTenantBound(t *testing.T) {
	t.Parallel()
	f := newPrepFixture(t, explicitLE, "MR_small_RLE.dcm")
	if err := f.preparer(t, 1<<30, 100).Prepare(context.Background(), "pk"); err != nil {
		t.Fatal(err)
	}
	if f.db.pk.State != tenant.PackageGone || !strings.Contains(f.db.pk.GoneReason, "download.package-bytes") {
		t.Errorf("the package is %s (%q)", f.db.pk.State, f.db.pk.GoneReason)
	}
}

// TestPreparerEndsAPackagePastTheTenantsPreparedBytes guards the tenant's
// download.prepared-bytes: converted copies that, with those of the tenant's
// other packages still on its storages, would pass it end the package with
// the reason, and the member that would pass it is never written.
func TestPreparerEndsAPackagePastTheTenantsPreparedBytes(t *testing.T) {
	t.Parallel()
	f := newPrepFixture(t, explicitLE, "MR_small_RLE.dcm", "ct2n-6293.dcm")
	f.maxPrepared = 1 << 20
	f.db.otherPrepared = f.maxPrepared - 100
	if err := f.preparer(t, 1<<30, 1<<30).Prepare(context.Background(), "pk"); err != nil {
		t.Fatal(err)
	}
	if f.db.pk.State != tenant.PackageGone || !strings.Contains(f.db.pk.GoneReason, "download.prepared-bytes") {
		t.Errorf("the package is %s (%q)", f.db.pk.State, f.db.pk.GoneReason)
	}
	if got := f.keys(t); len(got) != 0 || len(f.db.recorded) != 0 {
		t.Errorf("written %v, recorded %v: want nothing past the bound", got, f.db.recorded)
	}
	// Zero allows no prepared copy at all.
	g := newPrepFixture(t, explicitLE, "MR_small_RLE.dcm")
	g.maxPrepared = 0
	if err := g.preparer(t, 1<<30, 1<<30).Prepare(context.Background(), "pk"); err != nil || g.db.pk.State != tenant.PackageGone {
		t.Errorf("with none allowed: %v, the package is %s", err, g.db.pk.State)
	}
}

// TestPreparerEndsAPackageThatWouldPassTheTenantsQuota guards quota.bytes for
// converted copies: with what the tenant's files hold, the copies of its
// other packages and the member's own copy, a write that would pass the quota
// is never made and the package ends with the reason; a quota with room for
// every copy lets the package be made, and none set checks nothing.
func TestPreparerEndsAPackageThatWouldPassTheTenantsQuota(t *testing.T) {
	t.Parallel()
	f := newPrepFixture(t, explicitLE, "MR_small_RLE.dcm", "ct2n-6293.dcm")
	f.heldElse, f.db.otherPrepared = 1000, 50
	f.quota = f.heldElse + f.db.otherPrepared + 100
	if err := f.preparer(t, 1<<30, 1<<30).Prepare(context.Background(), "pk"); err != nil {
		t.Fatal(err)
	}
	if f.db.pk.State != tenant.PackageGone || f.db.pk.GoneReason != tenant.PackageGoneOverQuota {
		t.Errorf("the package is %s (%q), want gone as over the quota", f.db.pk.State, f.db.pk.GoneReason)
	}
	if got := f.keys(t); len(got) != 0 || len(f.db.recorded) != 0 {
		t.Errorf("written %v, recorded %v: want nothing past the quota", got, f.db.recorded)
	}
	for _, quota := range []int64{1 << 40, 0} {
		g := newPrepFixture(t, explicitLE, "MR_small_RLE.dcm")
		g.heldElse, g.quota = 1000, quota
		if err := g.preparer(t, 1<<30, 1<<30).Prepare(context.Background(), "pk"); err != nil || g.db.pk.State == tenant.PackageGone {
			t.Errorf("quota %d: %v, the package is %s (%q)", quota, err, g.db.pk.State, g.db.pk.GoneReason)
		}
	}
}

// TestPreparerRemovesACopyWhoseRecordIsRefused guards a copy written for a
// member whose record is refused (the package ended meanwhile, or a storage
// switch moved what its storage's name stands for): the object is removed at
// once, since the row that would name it for a later clean-up does not.
func TestPreparerRemovesACopyWhoseRecordIsRefused(t *testing.T) {
	t.Parallel()
	f := newPrepFixture(t, explicitLE, "MR_small_RLE.dcm")
	f.db.refuse = tenant.Precondition("the package is gone, not preparing")
	err := f.preparer(t, 1<<30, 1<<30).Prepare(context.Background(), "pk")
	if fault.KindOf(err) != fault.Precondition {
		t.Fatalf("the pass answered %v, want the refusal", err)
	}
	if got := f.keys(t); len(got) != 0 {
		t.Errorf("%v are left on the storage with no record", got)
	}
}

// TestPreparerWaitsWhileTheStorageIsBelowItsReserve guards storage.reserve
// for converted copies, as reception keeps it: a write that would leave the
// storage below the reserve is not made, the pass ends with an Exhausted
// error and the package stays preparing for a later pass.
func TestPreparerWaitsWhileTheStorageIsBelowItsReserve(t *testing.T) {
	t.Parallel()
	f := newPrepFixture(t, explicitLE, "MR_small_RLE.dcm")
	f.reserve = settings.Reserve{Percent: 10, HasPercent: true}
	f.usage = blob.Usage{Known: true, Total: 1 << 30, Used: 1<<30 - 50<<20, Free: 50 << 20}
	err := f.preparer(t, 1<<30, 1<<30).Prepare(context.Background(), "pk")
	if fault.KindOf(err) != fault.Exhausted || !strings.Contains(fault.Message(err), "storage.reserve") {
		t.Fatalf("below the reserve: %v", err)
	}
	if f.db.pk.State != tenant.PackagePreparing || len(f.keys(t)) != 0 {
		t.Errorf("the package is %s with %v written", f.db.pk.State, f.keys(t))
	}
	// Once there is room the next pass prepares it.
	f.usage.Free, f.usage.Used = 900<<20, 124<<20
	if err := f.preparer(t, 1<<30, 1<<30).Prepare(context.Background(), "pk"); err != nil || f.db.pk.State != tenant.PackageReady {
		t.Errorf("with room: %v, the package is %s", err, f.db.pk.State)
	}
}

// TestPreparerRefusesAnInstanceThatIsNotWhatWasArchived guards the checksum
// held at creation: bytes that differ from the archived SHA-256, or an
// instance whose catalog line changed, are never converted into a package.
func TestPreparerRefusesAnInstanceThatIsNotWhatWasArchived(t *testing.T) {
	t.Parallel()
	f := newPrepFixture(t, explicitLE, "MR_small_RLE.dcm")
	f.src.files["data/uida"] = append([]byte(nil), f.src.files["data/uida"]...)
	f.src.files["data/uida"][len(f.src.files["data/uida"])-1] ^= 0xFF
	err := f.preparer(t, 1<<30, 1<<30).Prepare(context.Background(), "pk")
	if fault.KindOf(err) != fault.DataLoss || len(f.db.recorded) != 0 || len(f.keys(t)) != 0 {
		t.Errorf("a changed instance: %v, recorded %v, written %v", err, f.db.recorded, f.keys(t))
	}
	g := newPrepFixture(t, explicitLE, "MR_small_RLE.dcm")
	in := g.db.instances["uida"]
	in.ArchivedSHA256[0] ^= 1
	g.db.instances["uida"] = in
	if err := g.preparer(t, 1<<30, 1<<30).Prepare(context.Background(), "pk"); fault.KindOf(err) != fault.DataLoss {
		t.Errorf("a catalog line that no longer matches: %v", err)
	}
}

// recordingStore records which removal call a store was given.
type recordingStore struct {
	blob.Store
	purged, deleted []string
}

func (r *recordingStore) Purge(ctx context.Context, key string) ([]blob.Removal, error) {
	r.purged = append(r.purged, key)
	return r.Store.Purge(ctx, key)
}

func (r *recordingStore) Delete(ctx context.Context, key string) error {
	r.deleted = append(r.deleted, key)
	return r.Store.Delete(ctx, key)
}

// TestRemovePreparedPurges guards that a package's converted copies of patient
// files are removed with Purge, which reaches the noncurrent versions of a
// versioned bucket, and never with Delete, which leaves them.
func TestRemovePreparedPurges(t *testing.T) {
	t.Parallel()
	inner, err := dir.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer inner.Close()
	ctx := context.Background()
	store := &recordingStore{Store: inner}
	for _, k := range []string{tenant.PreparedKey("pk", 0), tenant.PreparedKey("pk", 1)} {
		if _, err := inner.Put(ctx, k, strings.NewReader("bytes")); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := packaging.RemovePrepared(ctx, store, "pk"); err != nil || n != 2 {
		t.Fatalf("removed %d (%v), want 2", n, err)
	}
	if len(store.purged) != 2 || len(store.deleted) != 0 {
		t.Errorf("purged %v, deleted %v: want two purges and no delete", store.purged, store.deleted)
	}
}

// TestRemovePreparedTouchesOnlyThePackagesOwnKeys guards the removal of a
// package's converted bytes: every key under its prefix goes, and no other
// object, an archived instance's included, nor another package's.
func TestRemovePreparedTouchesOnlyThePackagesOwnKeys(t *testing.T) {
	t.Parallel()
	store, err := dir.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	for _, k := range []string{tenant.PreparedKey("pk", 0), tenant.PreparedKey("pk", 1), tenant.PreparedKey("pk2", 0), "data/pat/stu/ser/x.dcm", "meta/x"} {
		if _, err := store.Put(ctx, k, strings.NewReader("bytes")); err != nil {
			t.Fatal(err)
		}
	}
	n, err := packaging.RemovePrepared(ctx, store, "pk")
	if err != nil || n != 2 {
		t.Fatalf("removed %d (%v), want 2", n, err)
	}
	for _, k := range []string{tenant.PreparedKey("pk2", 0), "data/pat/stu/ser/x.dcm", "meta/x"} {
		if _, err := store.Stat(ctx, k); err != nil {
			t.Errorf("%s was removed with the package's: %v", k, err)
		}
	}
	if n, err := packaging.RemovePrepared(ctx, store, "pk"); err != nil || n != 0 {
		t.Errorf("a second removal: %d, %v", n, err)
	}
}
