// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/blob/s3"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// bucket is a bucket the owner records are read from: of the server
// testkit.S3Env names, or of memoryS3.
type bucket struct {
	url, name, key, secret, prefix string
	// memory is the stand-in, nil for a server.
	memory *memoryS3
}

// newBucket returns the bucket of the scratch S3 server testkit.S3Env names,
// under a prefix of the test's own, or one in memory without it.
func newBucket(t *testing.T) bucket {
	t.Helper()
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	prefix := "t-" + hex.EncodeToString(b) + "/"
	if os.Getenv(testkit.S3Env) == "" && os.Getenv(testkit.RequireS3Env) == "" {
		return newMemoryBucket(t)
	}
	address, _ := testkit.S3Address(t)
	u, err := url.Parse(address)
	if err != nil || u.User == nil || len(u.Path) < 2 {
		t.Fatalf("%s is not an http URL with a key, a secret and a bucket", testkit.S3Env)
	}
	secret, _ := u.User.Password()
	return bucket{url: u.Scheme + "://" + u.Host, name: u.Path[1:], key: u.User.Username(), secret: secret, prefix: prefix}
}

// newMemoryBucket returns a bucket of memoryS3.
func newMemoryBucket(t *testing.T) bucket {
	t.Helper()
	m := &memoryS3{objects: map[string][]byte{}}
	srv := httptest.NewServer(m)
	t.Cleanup(srv.Close)
	t.Cleanup(m.answer)
	return bucket{url: srv.URL, name: "archive", key: "AKIATEST", secret: "the-secret", prefix: "t/", memory: m}
}

// storage is the storage of name at the bucket's prefix path.
func (b bucket) storage(name, path, secret string) *v1.Storage {
	s := s3Storage(name, b.url, secret)
	x := s.GetS3()
	x.Bucket, x.Prefix, x.AccessKeyId = b.name, b.prefix+path+"/", b.key
	return s
}

// put writes an object at the path, as another installation does.
func (b bucket) put(t *testing.T, path, key string, body []byte) {
	t.Helper()
	st, err := s3.Open(ctx, s3.Config{Endpoint: b.url, Region: "us-east-1", Bucket: b.name, Prefix: b.prefix + path + "/", PathStyle: true,
		AccessKeyID: s3.NewSecret(b.key), SecretAccessKey: s3.NewSecret(b.secret), AllowHTTP: true, AllowAddress: func(netip.Addr) bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if _, err := st.Put(ctx, key, bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.drop(path, key) })
}

// drop removes an object of the stand-in; a server's scratch bucket is
// removed whole.
func (b bucket) drop(path, key string) {
	if b.memory != nil {
		b.memory.mu.Lock()
		delete(b.memory.objects, b.prefix+path+"/"+key)
		b.memory.mu.Unlock()
	}
}

// memoryS3 is the least of an S3 server an owner record needs: objects in
// memory, conditional puts, and listings. While silent, it takes requests and
// answers none.
type memoryS3 struct {
	mu      sync.Mutex
	objects map[string][]byte
	// silent holds every request until it is closed; asked is closed at the
	// first one held.
	silent, asked chan struct{}
}

// quiet makes the server answer nothing until answer, and returns the channel
// closed at the first request it then holds.
func (m *memoryS3) quiet() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.silent, m.asked = make(chan struct{}), make(chan struct{})
	return m.asked
}

// answer ends quiet.
func (m *memoryS3) answer() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.silent != nil {
		close(m.silent)
		m.silent = nil
	}
}

// wait holds a request while the server is silent.
func (m *memoryS3) wait() {
	m.mu.Lock()
	held, asked := m.silent, m.asked
	if held != nil && asked != nil {
		close(asked)
		m.asked = nil
	}
	m.mu.Unlock()
	if held != nil {
		<-held
	}
}

func (m *memoryS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	m.wait()
	m.mu.Lock()
	defer m.mu.Unlock()
	refuse := func(status int, code string) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(status)
		if r.Method != http.MethodHead {
			_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>no</Message></Error>`, code)
		}
	}
	etag := func(b []byte) string { h := sha256.Sum256(b); return `"` + hex.EncodeToString(h[:16]) + `"` }
	_, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	q, held := r.URL.Query(), m.objects[key]
	switch {
	case key == "" && q.Has("uploads"):
		_, _ = w.Write([]byte(`<ListMultipartUploadsResult><IsTruncated>false</IsTruncated></ListMultipartUploadsResult>`))
	case key == "" && r.Method == http.MethodGet:
		m.list(w, q)
	case r.Method == http.MethodPut:
		if none, match := r.Header.Get("If-None-Match"), r.Header.Get("If-Match"); none != "" && held != nil || match != "" && match != etag(held) {
			refuse(http.StatusPreconditionFailed, "PreconditionFailed")
			return
		}
		sum := sha256.Sum256(body)
		m.objects[key] = body
		w.Header().Set("ETag", etag(body))
		w.Header().Set("x-amz-checksum-sha256", base64.StdEncoding.EncodeToString(sum[:]))
	case r.Method == http.MethodDelete:
		delete(m.objects, key)
		w.WriteHeader(http.StatusNoContent)
	case (r.Method == http.MethodGet || r.Method == http.MethodHead) && held == nil:
		refuse(http.StatusNotFound, "NoSuchKey")
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		w.Header().Set("ETag", etag(held))
		w.Header().Set("Content-Length", strconv.Itoa(len(held)))
		if r.Method == http.MethodGet {
			_, _ = w.Write(held) // #nosec G705 -- a test server answering the bytes it was given.
		}
	default:
		refuse(http.StatusNotImplemented, "NotImplemented")
	}
}

// list answers a listing, its keys in order and cut at max-keys.
func (m *memoryS3) list(w http.ResponseWriter, q url.Values) {
	var keys []string
	for k := range m.objects {
		if strings.HasPrefix(k, q.Get("prefix")) && k > q.Get("start-after") {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	limit, _ := strconv.Atoi(q.Get("max-keys"))
	cut := limit > 0 && len(keys) > limit
	if cut {
		keys = keys[:limit]
	}
	_, _ = fmt.Fprintf(w, `<ListBucketResult><Prefix>%s</Prefix><KeyCount>%d</KeyCount><IsTruncated>%t</IsTruncated>`, html.EscapeString(q.Get("prefix")), len(keys), cut) // #nosec G705 -- a test server.
	if cut {
		_, _ = io.WriteString(w, `<NextContinuationToken>more</NextContinuationToken>`)
	}
	for _, k := range keys {
		_, _ = fmt.Fprintf(w, `<Contents><Key>%s</Key><Size>%d</Size><LastModified>2026-01-01T00:00:00.000Z</LastModified></Contents>`, html.EscapeString(k), len(m.objects[k]))
	}
	_, _ = io.WriteString(w, `</ListBucketResult>`)
}

// newOwnedBucket returns a tenant whose storages are places of b, on an
// endpoint the installation allows.
func newOwnedBucket(t *testing.T, b bucket) *ownedPlaces {
	t.Helper()
	o := newOwnedPlaces(t)
	o.setSetting(installation(), settings.StorageS3Endpoints, b.url+" plain-http private-address")
	return o
}

// moveTo is a call that moves the S3 storage of name to the path, with the
// credentials it has.
func (o *ownedPlaces) moveTo(b bucket, name, path string) outcome {
	return call(o.as(local).storages.UpdateStorage, &v1.UpdateStorageRequest{Tenant: o.tenant, Storage: b.storage(name, path, ""), UpdateMask: mask("s3.prefix")})
}

// TestAnS3PlaceIsReadBeforeItIsSaved guards the owner records of S3 places
// through the API, on the server testkit.S3Env names or a stand-in. The place
// is read with the secret given in the request, which no store holds yet. A
// name whose record was written is made again elsewhere and moved back without
// fencing the tenant. A place that holds another installation's record is
// refused, with nothing saved, to a name that had a record and to one that
// had none; one that holds files and no record, to the first only.
func TestAnS3PlaceIsReadBeforeItIsSaved(t *testing.T) {
	t.Parallel()
	b := newBucket(t)
	o := newOwnedBucket(t, b)
	add := func(name, path string) outcome {
		return createStorage(o.tenant, b.storage(name, path, b.secret))(o.as(local))
	}
	refused := func(what string, got outcome) {
		t.Helper()
		if got.code() != connect.CodeFailedPrecondition || !strings.Contains(got.message(), "cannot be at this place") {
			t.Errorf("%s: %v %q, want it refused for its place", what, got.code(), got.message())
		}
	}
	mustCall[*v1.CreateStorageResponse](t, "add", add("main", "a"))
	o.advance()
	o.served("with its first record")
	o.remove("main")
	mustCall[*v1.CreateStorageResponse](t, "add elsewhere", add("main", "b"))
	o.served("added again elsewhere")
	mustCall[*v1.UpdateStorageResponse](t, "move back", o.moveTo(b, "main", "a"))
	o.served("moved back to its first record")

	theirs, err := record.EncodeOwner(record.Owner{Format: record.Format, Installation: "other", Tenant: "theirs", Generation: 1, Written: time.Now()}, o.keys)
	if err != nil {
		t.Fatal(err)
	}
	b.put(t, "theirs", layout.OwnerKey, theirs)
	b.put(t, "files", "data/pat/stu/ser/file", []byte("held"))
	refused("main moved to another's", o.moveTo(b, "main", "theirs"))
	refused("main moved to files", o.moveTo(b, "main", "files"))
	refused("a new name at another's", add("other", "theirs"))
	if got := call(o.as(local).storages.GetStorage, &v1.GetStorageRequest{Tenant: o.tenant, Name: "other"}); got.code() != connect.CodeNotFound {
		t.Errorf("the storage refused: %v, want none saved", got.code())
	}
	mustCall[*v1.CreateStorageResponse](t, "a new name at files", add("other", "files"))
	refused("a name without a record moved to another's", o.moveTo(b, "other", "theirs"))
	o.served("after every refusal")
	o.advance()
	o.served("with both records")
}

// TestASilentS3PlaceHoldsNobody guards the locks that order changes of an
// installation's places while an S3 place is read: with its endpoint taking a
// request and answering nothing, a storage added and one moved wait, and a
// change of another tenant's setting does not. A judgment is used only for
// what it was made of: with the storage moved elsewhere, the endpoint no longer
// allowed, or the owner record taken further meanwhile, the change is refused
// and saves nothing.
func TestASilentS3PlaceHoldsNobody(t *testing.T) {
	t.Parallel()
	b := newMemoryBucket(t)
	o := newOwnedBucket(t, b)
	mustCall[*v1.CreateStorageResponse](t, "add", createStorage(o.tenant, b.storage("main", "a", b.secret))(o.as(local)))
	o.advance()
	prefix := func() string {
		t.Helper()
		got := mustCall[*v1.GetStorageResponse](t, "get", call(o.as(local).storages.GetStorage, &v1.GetStorageRequest{Tenant: o.tenant, Name: "main"}))
		return strings.TrimPrefix(got.GetStorage().GetS3().GetPrefix(), b.prefix)
	}
	// during makes the change while the endpoint is silent, and meanwhile
	// once it waits there, and returns the change's answer.
	during := func(what string, change func() outcome, meanwhile func()) outcome {
		t.Helper()
		asked, done := b.memory.quiet(), make(chan outcome, 1)
		go func() { done <- change() }()
		select {
		case <-asked:
		case <-time.After(20 * time.Second):
			t.Fatalf("%s: the place is not read", what)
		}
		meanwhile()
		b.memory.answer()
		return <-done
	}
	elsewhere := func() {
		t.Helper()
		set := make(chan outcome, 1)
		go func() {
			set <- call(o.as(local).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: settings.ReceiverPorts, Scope: tenantScope("lab1"), Value: "11112"}})
		}()
		select {
		case got := <-set:
			if got.err != nil {
				t.Errorf("another tenant's setting: %v", got.err)
			}
		case <-time.After(5 * time.Second):
			t.Error("another tenant's setting waits for the silent endpoint")
			b.memory.answer()
			<-set
		}
	}
	add := func() outcome {
		return createStorage(o.tenant, b.storage("other", "other", b.secret))(o.as(local))
	}
	move := func() outcome { return o.moveTo(b, "main", "b") }
	if got := during("an add", add, elsewhere); got.err != nil {
		t.Errorf("the add, once the endpoint answered: %v", got.err)
	}
	if got := during("a move", move, elsewhere); got.err != nil || prefix() != "b/" {
		t.Errorf("the move, once the endpoint answered: %v, at %s", got.err, prefix())
	}

	again := func(what string, got outcome, at string) {
		t.Helper()
		if got.code() != connect.CodeFailedPrecondition || !strings.Contains(got.message(), "ask again") || prefix() != at {
			t.Errorf("%s: %v %q, at %s; want it refused to be asked again, at %s", what, got.code(), got.message(), prefix(), at)
		}
	}
	again("the owner record taken further meanwhile", during("a move beside an advance", func() outcome { return o.moveTo(b, "main", "c") }, func() {
		// The endpoint answers the advance, which must end before the move
		// saves: the row alone is taken further.
		rows, err := o.st.(tenant.Restoring).StorageOwners(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.Storage == "main" {
				if err := o.st.(tenant.Restoring).SetStorageOwnerPending(ctx, "main", r.Generation, r.Written.Add(time.Second), r.Previous); err != nil {
					t.Fatal(err)
				}
			}
		}
	}), "b/")
	p := o.pipelineOf(o.tenant)
	again("moved meanwhile", during("a move beside another", func() outcome { return o.moveTo(b, "main", "c") }, func() {
		// The change names the prefix alone, so it would now be saved in
		// another bucket than the one read.
		to := tenant.Storage{Name: "main", S3: tenant.S3Storage{Bucket: "moved"}}
		if _, err := p.UpdateStorage(ctx, to, []tenant.StorageField{tenant.FieldS3Bucket}, time.Now(), o.setupEntry(), nil); err != nil {
			t.Fatal(err)
		}
	}), "b/")

	local2 := strings.Replace(b.url, "127.0.0.1", "localhost", 1)
	allowed := b.url + " plain-http private-address"
	o.setSetting(installation(), settings.StorageS3Endpoints, allowed+"\n"+local2+" plain-http private-address")
	third := b.storage("third", "third", b.secret)
	third.GetS3().Endpoint = local2
	got := during("an add whose endpoint is taken off the list", func() outcome { return createStorage(o.tenant, third)(o.as(local)) }, func() {
		o.setSetting(installation(), settings.StorageS3Endpoints, allowed)
	})
	if got.err == nil {
		t.Error("a storage was added at an endpoint no longer allowed")
	}
}
