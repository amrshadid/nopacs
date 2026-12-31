// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/snapshot"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// bucketSecret is the secret access key of the tests' bucket, which nothing
// the server writes may hold.
const bucketSecret = "the-bucket-secret" //nolint:gosec // G101: a made-up secret of a test.

// backupS3 is the least of an S3 server a backup needs: objects in memory,
// listings, and unfinished uploads to list and abort. refuse, when set,
// answers a request 403 when it returns true, and hook answers it itself when
// it returns true; unconditional ignores If-None-Match; rot changes a byte of every
// object as it is kept, after its checksum was answered.
type backupS3 struct {
	mu      sync.Mutex
	objects map[string][]byte
	uploads []string
	aborted []string
	refuse  func(r *http.Request, key string) bool
	hook    func(w http.ResponseWriter, r *http.Request, key string, body []byte) bool
	rot     bool
	// unconditional is a server that does not know a conditional put.
	unconditional bool
}

func (f *backupS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	answer := func(status int, code string) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(status)
		if r.Method != http.MethodHead {
			_, _ = fmt.Fprintf(w, `<Error><Code>%s</Code><Message>no</Message></Error>`, code)
		}
	}
	_, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	q := r.URL.Query()
	if f.hook != nil && f.hook(w, r, key, body) {
		return
	}
	held, there := f.objects[key]
	switch {
	case f.refuse != nil && f.refuse(r, key):
		answer(http.StatusForbidden, "AccessDenied")
	case key == "" && q.Has("uploads"):
		_, _ = io.WriteString(w, `<ListMultipartUploadsResult><IsTruncated>false</IsTruncated>`)
		for _, u := range f.uploads {
			_, _ = fmt.Fprintf(w, `<Upload><Key>%s</Key><UploadId>id-%s</UploadId><Initiated>%s</Initiated></Upload>`, u, u, time.Now().UTC().Format(time.RFC3339))
		}
		_, _ = io.WriteString(w, `</ListMultipartUploadsResult>`)
	case key == "":
		_, _ = io.WriteString(w, `<ListBucketResult><KeyCount>0</KeyCount><IsTruncated>false</IsTruncated></ListBucketResult>`)
	case r.Method == http.MethodDelete && q.Has("uploadId"):
		f.aborted = append(f.aborted, key)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPut && there && r.Header.Get("If-None-Match") == "*" && !f.unconditional:
		answer(http.StatusPreconditionFailed, "PreconditionFailed")
	case r.Method == http.MethodPut:
		sum := sha256.Sum256(body)
		if f.rot {
			body[len(body)/2] ^= 1
		}
		f.objects[key] = body
		w.Header().Set("ETag", `"x"`)
		w.Header().Set("x-amz-checksum-sha256", base64.StdEncoding.EncodeToString(sum[:]))
	case r.Method == http.MethodDelete:
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	case !there:
		answer(http.StatusNotFound, "NoSuchKey")
	default:
		w.Header().Set("ETag", `"x"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(held)))
		if r.Method == http.MethodGet {
			_, _ = w.Write(held) // #nosec G705 -- a test server answering the bytes it was given.
		}
	}
}

// set changes the server under its lock.
func (f *backupS3) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

// keys returns the keys held, sorted.
func (f *backupS3) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	for k := range f.objects {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// bucketBench is a backupBench whose backups go to a bucket.
type bucketBench struct {
	*backupBench
	bucket master.BackupBucket
	// s3 is the stand-in, nil for a server.
	s3      *backupS3
	staging string
	log     *bytes.Buffer
}

// newBucketBench makes a bench whose backups go to a bucket of backupS3.
func newBucketBench(t *testing.T) *bucketBench {
	t.Helper()
	f := &backupS3{objects: map[string][]byte{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	b := bucketBenchOn(t, master.BackupBucket{Endpoint: srv.URL, Region: "us-east-1", Bucket: "copies", Prefix: "nopacs/", PathStyle: true, AccessKeyID: "AKIATEST"}, bucketSecret)
	b.s3 = f
	return b
}

// bucketBenchOn makes a bench whose backups go to bucket.
func bucketBenchOn(t *testing.T, bucket master.BackupBucket, secret string) *bucketBench {
	t.Helper()
	b := &bucketBench{backupBench: newBackupBench(t), bucket: bucket, staging: filepath.Join(t.TempDir(), backupStagingDir), log: &bytes.Buffer{}}
	b.set("backup.directory", "")
	flags := " private-address"
	if strings.HasPrefix(bucket.Endpoint, "http://") {
		flags = " plain-http private-address"
	}
	b.set("storage.s3-endpoints", bucket.Endpoint+flags)
	sealed, err := place.SealBackupSecret(b.keys, secret)
	if err != nil {
		t.Fatal(err)
	}
	b.bucket.SealedSecret, b.bucket.Updated = sealed, b.now
	e := master.AuditEntry{ID: b.id(), Time: b.now, Method: "test", LocalUser: "501", Outcome: master.OutcomeDone}
	if err := b.store.SetBackupBucket(context.Background(), b.bucket, e, master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	return b
}

// start is backupBench.start with the staging directory and a log the test
// reads.
func (b *bucketBench) start() *backupSchedule {
	s := b.backupBench.start()
	s.readBackWait = time.Millisecond
	s.staging, s.log = b.staging, slog.New(slog.NewTextHandler(b.log, nil))
	return s
}

// wantObjects fails unless the bucket holds exactly the files named under
// its prefix.
func (b *bucketBench) wantObjects(what string, files ...string) {
	b.Helper()
	want := []string{}
	for _, f := range files {
		want = append(want, b.bucket.Prefix+f)
	}
	slices.Sort(want)
	if got := b.s3.keys(); !slices.Equal(got, want) {
		b.Errorf("%s: the bucket holds %q, want %q", what, got, want)
	}
}

// wantNoSecret fails when the bucket's secret is in the log, a run or an
// audit entry.
func (b *bucketBench) wantNoSecret() {
	b.Helper()
	entries, _, err := b.store.ListAudit(context.Background(), master.AuditFilter{}, master.Page{Limit: 1000})
	if err != nil {
		b.Fatal(err)
	}
	if strings.Contains(fmt.Sprintf("%s %+v %+v", b.log, b.runs(), entries), bucketSecret) {
		b.Error("the bucket's secret is in the log, a run or an audit entry")
	}
}

// bucketToTest returns the bucket and the secret of the S3 server
// testkit.S3Env names, under a prefix of the test's own, false without it.
func bucketToTest(t *testing.T) (master.BackupBucket, string, bool) {
	t.Helper()
	address, ok := testkit.S3Address(t)
	if !ok {
		return master.BackupBucket{}, "", false
	}
	u, err := url.Parse(address)
	if err != nil || u.User == nil || len(u.Path) < 2 {
		t.Fatalf("%s is not an http URL with a key, a secret and a bucket", testkit.S3Env)
	}
	secret, _ := u.User.Password()
	region := u.Query().Get("region")
	if region == "" {
		region = "us-east-1"
	}
	return master.BackupBucket{Endpoint: u.Scheme + "://" + u.Host, Region: region, Bucket: u.Path[1:], Prefix: fmt.Sprintf("backups-%d/", time.Now().UnixNano()),
		PathStyle: u.Query().Get("pathstyle") != "0", AccessKeyID: u.User.Username()}, secret, true
}

// TestBackupIntoABucket guards a scheduled backup into a bucket, on the
// server testkit.S3Env names or a stand-in: each is on record whole with the
// bucket's place, and the object read back opens with the key file and has
// the size and SHA-256 recorded; the one past backup.keep is removed and
// recorded so; a restart makes nothing twice; and nothing is left in the
// server's data directory.
func TestBackupIntoABucket(t *testing.T) {
	var b *bucketBench
	if bucket, secret, ok := bucketToTest(t); ok {
		b = bucketBenchOn(t, bucket, secret)
	} else {
		b = newBucketBench(t)
	}
	b.set("backup.keep", "1")
	s := b.start()
	b.look(s)
	b.day(s, 1)
	b.look(b.start())
	b.wantStates("two days", "whole whole")
	runs := b.runs()
	if len(runs) != 2 {
		t.Fatalf("%d runs; the log:\n%s", len(runs), b.log)
	}
	if r := runs[0]; r.Removed.IsZero() || r.Missing {
		t.Errorf("the older run is %+v, want it removed by the server", r)
	}
	if want := b.bucket.Where(); runs[1].Directory != want {
		t.Errorf("the run says it is in %q, want %q", runs[1].Directory, want)
	}
	st, err := s.openRecorded(context.Background(), runs[1])
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	if _, err := st.size(context.Background(), runs[0].File); fault.KindOf(err) != fault.NotFound {
		t.Errorf("the older object: %v, want it gone", err)
	}
	r, err := st.read(context.Background(), runs[1].File)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	h := sha256.New()
	if _, err := backup.Verify(io.TeeReader(r, h), b.keys); err != nil {
		t.Errorf("the object does not verify: %v", err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != hex.EncodeToString(runs[1].SHA256) {
		t.Errorf("the object's SHA-256 is %s, the record's %x", got, runs[1].SHA256)
	}
	if left, err := os.ReadDir(b.staging); err != nil || len(left) != 0 {
		t.Errorf("the data directory's staging holds %v, %v", left, err)
	}
	if info, err := os.Stat(b.staging); err != nil || info.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Errorf("the staging directory is %v, %v, want it its owner's alone", info, err)
	}
	b.wantNoSecret()
	if err := st.remove(context.Background(), runs[1].File); err != nil {
		t.Error(err)
	}
}

// TestDamagedUploadIsNotKept guards the read back from the bucket: an object
// the store kept with a byte changed is not recorded whole and is removed,
// the backups of before stay; and one the bucket then refuses to delete is
// named, for a person to remove.
func TestDamagedUploadIsNotKept(t *testing.T) {
	b := newBucketBench(t)
	b.set("backup.keep", "1")
	s := b.start()
	b.look(s)
	b.s3.set(func() { b.s3.rot = true })
	b.day(s, 1)
	b.wantStates("an object damaged", "whole failed")
	b.wantObjects("an object damaged", b.runs()[0].File)
	b.s3.set(func() { b.s3.refuse = func(r *http.Request, _ string) bool { return r.Method == http.MethodDelete } })
	b.day(s, 1)
	last := b.runs()[2]
	if last.State != master.BackupFailed || !strings.Contains(last.Reason, last.File) || !strings.Contains(last.Reason, "remove it by hand") {
		t.Errorf("an object that stays: %+v", last)
	}
	b.wantNoSecret()
}

// TestBucketThatDoesNotAnswer guards what is said of a backup whose bucket
// does not answer for it: a backup due is failed and not tried into nowhere,
// an old one is neither recorded missing nor removed, and a run left by a
// stop waits, whole once the bucket answers and failed, its object kept, when
// that is damaged.
func TestBucketThatDoesNotAnswer(t *testing.T) {
	b := newBucketBench(t)
	b.set("backup.keep", "1")
	s := b.start()
	b.look(s)
	first := b.runs()[0]
	// The older one's own request is refused, after the new one is whole.
	b.s3.set(func() {
		b.s3.refuse = func(_ *http.Request, key string) bool { return key == b.bucket.Prefix+first.File }
	})
	b.day(s, 1)
	b.wantStates("the older one not answered for", "whole whole")
	if r := b.runs()[0]; !r.Removed.IsZero() {
		t.Errorf("a backup the bucket does not answer for is recorded gone: %+v", r)
	}
	b.wantObjects("the older one not answered for", first.File, b.runs()[1].File)

	b.s3.set(func() { b.s3.refuse = nil })
	b.now = b.now.AddDate(0, 0, 1)
	s.master = &failingEnd{Store: b.store}
	b.look(s)
	b.s3.set(func() { b.s3.refuse = func(*http.Request, string) bool { return true } })
	s = b.start()
	b.look(s)
	b.wantStates("a run left, the bucket away", "whole whole running")
	b.s3.set(func() { b.s3.refuse = nil })
	b.look(s)
	b.wantStates("a run left, the bucket back", "whole whole whole")

	b.now = b.now.AddDate(0, 0, 1)
	s.master = &failingEnd{Store: b.store}
	b.look(s)
	last := b.runs()[3]
	b.s3.set(func() { b.s3.objects[b.bucket.Prefix+last.File][200] ^= 1 })
	b.look(b.start())
	b.wantStates("a run left, its object damaged", "whole whole whole failed")
	if !slices.Contains(b.s3.keys(), b.bucket.Prefix+last.File) {
		t.Error("the damaged object was removed")
	}
	b.wantNoSecret()
}

// TestBucketRemovesOnlyItsOwn guards retention in a bucket: an object of the
// same name and size and other bytes, another installation's backup and
// anything else under the prefix stay; a delete the bucket refuses fails no
// backup, is told, and is tried again.
func TestBucketRemovesOnlyItsOwn(t *testing.T) {
	b := newBucketBench(t)
	b.set("backup.keep", "1")
	s := b.start()
	b.look(s)
	first := b.runs()[0]
	other := "nopacs-inst-b-20260101T000000Z.backup"
	b.s3.set(func() {
		b.s3.objects[b.bucket.Prefix+first.File] = bytes.Repeat([]byte{7}, int(first.Size))
		b.s3.objects[b.bucket.Prefix+other] = []byte("another's")
	})
	b.day(s, 1)
	b.wantObjects("an object of a person's", first.File, other, b.runs()[1].File)
	if r := b.runs()[0]; !r.Removed.IsZero() {
		t.Errorf("the object left is recorded removed: %+v", r)
	}
	b.s3.set(func() { b.s3.refuse = func(r *http.Request, _ string) bool { return r.Method == http.MethodDelete } })
	b.day(s, 1)
	b.wantStates("a delete refused", "whole whole whole")
	runs := b.runs()
	if !runs[1].Removed.IsZero() || !strings.Contains(b.log.String(), "an old backup could not be removed") {
		t.Errorf("a delete refused: the run is %+v, the log:\n%s", runs[1], b.log)
	}
	b.wantObjects("a delete refused", first.File, other, runs[1].File, runs[2].File)
	b.s3.set(func() { b.s3.refuse = nil })
	b.day(s, 1)
	b.wantObjects("a delete allowed again", first.File, other, b.runs()[3].File)
}

// TestUnfinishedUploadsAreAborted guards the cleanup before a backup: an
// upload of this installation's backups that never finished is aborted, and
// another's under the same prefix or beside it is left; what a crash left in
// the server's data directory is removed; and credentials that may not list
// uploads stop no backup.
func TestUnfinishedUploadsAreAborted(t *testing.T) {
	b := newBucketBench(t)
	s := b.start()
	mine := s.names().file(b.now.AddDate(0, 0, -1))
	p := b.bucket.Prefix
	b.s3.set(func() { b.s3.uploads = []string{p + mine, p + "nopacs-inst-b-20260101T000000Z.backup", p + "x"} })
	if err := os.Mkdir(b.staging, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.staging, s.names().partial(mine)), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	b.look(s)
	b.wantStates("uploads left", "whole")
	if !slices.Equal(b.s3.aborted, []string{p + mine}) {
		t.Errorf("aborted %q, want this installation's alone", b.s3.aborted)
	}
	if left, err := os.ReadDir(b.staging); err != nil || len(left) != 0 {
		t.Errorf("the staging directory holds %v, %v", left, err)
	}
	b.s3.set(func() { b.s3.refuse = func(r *http.Request, _ string) bool { return r.URL.Query().Has("uploads") } })
	b.day(s, 1)
	b.wantStates("uploads that may not be listed", "whole whole")
}

// storagesOf is a tenant's database that lists storages.
type storagesOf struct {
	snapshot.Database
	list []tenant.Storage
}

func (d storagesOf) ListStorages(context.Context, master.Page) ([]tenant.Storage, string, error) {
	return d.list, "", nil
}

// TestBucketIsCheckedAgain guards the rules of the bucket at each backup, as
// they can change after it was set: a tenant's storage that shares its keys,
// an endpoint taken off the installation's list, and a data directory with
// no room are each a reason not to begin, told without a credential.
func TestBucketIsCheckedAgain(t *testing.T) {
	b := newBucketBench(t)
	s := b.start()
	at, err := s.backupPlace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	inside := place.BackupStorage(b.bucket)
	inside.Name, inside.S3.Prefix = "main", "nopacs/lab/"
	tenants := s.maker.Tenants
	s.maker.Tenants = func(context.Context) ([]backup.Database, error) {
		return []backup.Database{{Tenant: "lab", DB: storagesOf{list: []tenant.Storage{inside}}}}, nil
	}
	if _, err := s.open(context.Background(), at); fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "the storage main of the tenant lab") {
		t.Errorf("a storage inside the bucket's prefix: %v", err)
	}
	s.maker.Tenants = tenants
	target, err := s.open(context.Background(), at)
	if err != nil {
		t.Fatal(err)
	}
	defer target.close()
	s.usage = func(context.Context, string) (blob.Usage, error) {
		return blob.Usage{Known: true, Total: 100, Free: 0}, nil
	}
	b.set("storage.reserve", "1GiB")
	if err := s.checkRoom(context.Background(), target.disk()); fault.KindOf(err) != fault.Exhausted || !strings.Contains(fault.Message(err), "data directory") {
		t.Errorf("no room to make a backup in: %v", err)
	}
	b.set("storage.s3-endpoints", "https://elsewhere.example")
	if _, err := s.open(context.Background(), at); fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "does not list this endpoint") {
		t.Errorf("an endpoint no longer listed: %v", err)
	}
}

// TestPartSizeOf guards the parts of a large backup: the client's own until
// its count would near the 10,000 an upload takes, and then never more.
func TestPartSizeOf(t *testing.T) {
	for _, size := range []int64{1, 1 << 30, uploadParts * 8 << 20, uploadParts*8<<20 + 1, 1 << 40, 5 << 40} {
		part := partSizeOf(size)
		if part == 0 {
			if size > uploadParts*8<<20 {
				t.Errorf("%d bytes keep the client's parts", size)
			}
			continue
		}
		if n := (size + part - 1) / part; n > 10000 || part > 1<<30 || part%(1<<20) != 0 {
			t.Errorf("%d bytes in parts of %d are %d parts", size, part, n)
		}
	}
}
