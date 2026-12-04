// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
)

// pgTenant creates a tenant of the test's Postgres driver, whose store
// hands back an S3 storage's sealed secret.
func pgTenant(t *testing.T, f *placeFixture, name string) {
	t.Helper()
	if o := call(f.as(local).tenants.CreateTenant, &v1.CreateTenantRequest{Name: name, DatabaseType: v1.DatabaseType_DATABASE_TYPE_POSTGRES, DatabaseAddress: pgAddress}); o.err != nil {
		t.Fatal(o.err)
	}
}

// countingS3 is a server that counts the requests it gets and answers each
// as refused.
func countingS3(t *testing.T) (string, *atomic.Int64) {
	t.Helper()
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &n
}

// TestSealedSecretBoundToRow guards what a sealed secret is bound to: one
// copied to another storage's row of the same tenant, or to a row of the
// same name in another tenant, does not open there, and the test of that
// storage fails as the server's error, never reaching the store with it.
func TestSealedSecretBoundToRow(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	url, requests := countingS3(t)
	pgTenant(t, f, "pg1")
	pgTenant(t, f, "pg2")
	f.setSetting(installation(), settings.StorageS3Endpoints, url+" plain-http private-address")
	mustCall[*v1.CreateStorageResponse](t, "add", createStorage("pg1", s3Storage("cold", url, "secret-one"))(f.as(local)))
	warm := s3Storage("warm", url, "secret-two")
	warm.GetS3().Prefix = "other/"
	mustCall[*v1.CreateStorageResponse](t, "add", createStorage("pg1", warm)(f.as(local)))
	mustCall[*v1.CreateStorageResponse](t, "add", createStorage("pg2", s3Storage("cold", url, "secret-three"))(f.as(local)))
	sealed, _ := f.pg.secrets.Load("pg1/cold")
	f.pg.secrets.Store("pg2/cold", sealed)
	f.pg.secrets.Store("pg1/warm", sealed)
	for _, c := range [][2]string{{"pg2", "cold"}, {"pg1", "warm"}} {
		o := call(f.as(local).storages.TestStorage, &v1.TestStorageRequest{Tenant: c[0], Name: c[1]})
		if o.code() != connect.CodeInternal || o.message() != "internal error" {
			t.Errorf("%s/%s with another row's sealed secret: %v %q", c[0], c[1], o.code(), o.message())
		}
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("the store got %d requests with a secret that is not the storage's", n)
	}
}

// TestEndpointChangeNeedsCredentials guards UpdateStorage moving an S3
// storage to another endpoint: a mask that names the endpoint without the
// credentials is refused as invalid, so the credentials given for one host
// never sign a request to another; with the credentials it is accepted,
// and its entry tells the endpoint before and after and the secret only as
// replaced.
func TestEndpointChangeNeedsCredentials(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	old := fakeS3(t)
	next, requests := countingS3(t)
	pgTenant(t, f, "pg1")
	f.setSetting(installation(), settings.StorageS3Endpoints, old+" plain-http private-address\n"+next+" plain-http private-address")
	mustCall[*v1.CreateStorageResponse](t, "add", createStorage("pg1", s3Storage("cold", old, "secret-for-old-host"))(f.as(local)))
	o := call(f.as(local).storages.UpdateStorage, &v1.UpdateStorageRequest{Tenant: "pg1", Storage: s3Storage("cold", next, ""), UpdateMask: mask("s3.endpoint")})
	if o.code() != connect.CodeInvalidArgument || !strings.Contains(o.message(), "update_mask") {
		t.Errorf("the endpoint alone: %v %q", o.code(), o.message())
	}
	call(f.as(local).storages.TestStorage, &v1.TestStorageRequest{Tenant: "pg1", Name: "cold"})
	if n := requests.Load(); n != 0 {
		t.Errorf("the new host got %d requests with the old host's credentials", n)
	}
	got := mustCall[*v1.GetStorageResponse](t, "get", call(f.as(local).storages.GetStorage, &v1.GetStorageRequest{Tenant: "pg1", Name: "cold"}))
	if got.GetStorage().GetS3().GetEndpoint() == strings.ToLower(next) {
		t.Error("the refused change was stored")
	}
	res := mustCall[*v1.UpdateStorageResponse](t, "with credentials", call(f.as(local).storages.UpdateStorage, &v1.UpdateStorageRequest{Tenant: "pg1",
		Storage: s3Storage("cold", next, "secret-for-new-host"), UpdateMask: mask("s3.endpoint", "s3.access_key_id", "s3.secret_access_key")}))
	if res.GetStorage().GetS3().GetEndpoint() != next {
		t.Errorf("moved to %q", res.GetStorage().GetS3().GetEndpoint())
	}
	// The entry tells the endpoint before and after and the secret only as
	// replaced; no entry holds a secret.
	var moved *master.AuditEntry
	for _, e := range f.tenantLog("pg1") {
		if strings.HasSuffix(e.Method, "/UpdateStorage") && e.Outcome == master.OutcomeDone {
			moved = &e
		}
		if strings.Contains(strings.Join(mapValues(e.Details), " "), "secret-for-") {
			t.Errorf("an entry holds a secret: %v", e.Details)
		}
	}
	if moved == nil || moved.Details["s3.endpoint_before"] != old || moved.Details["s3.endpoint_after"] != next || moved.Details["s3.secret_access_key"] != "replaced" {
		t.Errorf("the entry of the move: %+v", moved)
	}
}

// TestUpdateStorageS3Refusals guards the kinds of UpdateStorage's refusals of an
// S3 storage: an endpoint the installation does not list is a
// precondition, as it is for CreateStorage; a new secret that is empty, holds
// a space or passes 128 bytes is invalid, and the stored storage is
// unchanged.
func TestUpdateStorageS3Refusals(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	f.setSetting(installation(), settings.StorageS3Endpoints, "https://s3.example.com")
	mustCall[*v1.CreateStorageResponse](t, "add", createStorage("lab1", s3Storage("cold", "https://s3.example.com", "the-secret"))(f.as(f.lab1Admin)))
	set := func(endpoint, secret string, paths ...string) outcome {
		return call(f.as(f.lab1Admin).storages.UpdateStorage, &v1.UpdateStorageRequest{Tenant: "lab1", Storage: s3Storage("cold", endpoint, secret), UpdateMask: mask(paths...)})
	}
	creds := []string{"s3.access_key_id", "s3.secret_access_key"}
	if o := set("https://other.example.com", "new-secret", append([]string{"s3.endpoint"}, creds...)...); o.code() != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "does not list") {
		t.Errorf("an endpoint not listed: %v %q", o.code(), o.message())
	}
	for _, bad := range []string{"", "has space", strings.Repeat("s", 129)} {
		if o := set("https://s3.example.com", bad, creds...); o.code() != connect.CodeInvalidArgument || !strings.Contains(o.message(), "secret_access_key") {
			t.Errorf("a new secret of %d bytes: %v %q", len(bad), o.code(), o.message())
		}
	}
	got := mustCall[*v1.GetStorageResponse](t, "get", call(f.as(local).storages.GetStorage, &v1.GetStorageRequest{Tenant: "lab1", Name: "cold"}))
	if got.GetStorage().GetS3().GetEndpoint() != "https://s3.example.com" || !got.GetStorage().GetS3().GetSecretAccessKeySet() {
		t.Errorf("a refused change was stored: %v", got.GetStorage())
	}
}

// TestPurgeVersionsRoundTrip guards S3Storage.purge_versions through the
// API: absent in CreateStorage is answered true, the contract's default;
// false is kept and answered false by CreateStorage, GetStorage and
// ListStorages; UpdateStorage changes it both ways when its mask names it,
// and keeps it when the mask names another field; absent in a UpdateStorage
// whose mask names it is true again; and a directory storage refuses it.
func TestPurgeVersionsRoundTrip(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	f.setSetting(installation(), settings.StorageS3Endpoints, "https://s3.example.com")
	pv := func(s *v1.Storage) string {
		if s.GetS3().PurgeVersions == nil {
			return "absent"
		}
		return strconv.FormatBool(s.GetS3().GetPurgeVersions())
	}
	get := func(name string) *v1.Storage {
		return mustCall[*v1.GetStorageResponse](t, "get", call(f.as(f.lab1Admin).storages.GetStorage, &v1.GetStorageRequest{Tenant: "lab1", Name: name})).GetStorage()
	}
	add := mustCall[*v1.CreateStorageResponse](t, "add by default", createStorage("lab1", s3Storage("purging", "https://s3.example.com", "the-secret"))(f.as(f.lab1Admin)))
	if pv(add.GetStorage()) != "true" || pv(get("purging")) != "true" {
		t.Errorf("a storage added without purge_versions answers %s, reads %s; want true", pv(add.GetStorage()), pv(get("purging")))
	}
	keeping := s3Storage("keeping", "https://s3.example.com", "the-secret")
	keeping.GetS3().Prefix, keeping.GetS3().PurgeVersions = "keep/", proto.Bool(false)
	add = mustCall[*v1.CreateStorageResponse](t, "add keeping", createStorage("lab1", keeping)(f.as(f.lab1Admin)))
	if pv(add.GetStorage()) != "false" || pv(get("keeping")) != "false" {
		t.Errorf("a storage added with purge_versions false answers %s, reads %s", pv(add.GetStorage()), pv(get("keeping")))
	}
	list := mustCall[*v1.ListStoragesResponse](t, "list", call(f.as(f.lab1Admin).storages.ListStorages, &v1.ListStoragesRequest{Tenant: "lab1"}))
	for _, s := range list.GetStorages() {
		if want := map[string]string{"purging": "true", "keeping": "false"}[s.GetName()]; want != "" && pv(s) != want {
			t.Errorf("ListStorages answers %s's purge_versions %s, want %s", s.GetName(), pv(s), want)
		}
	}
	set := func(name string, value *bool, paths ...string) *v1.Storage {
		s := &v1.Storage{Name: name, CapacityBytes: 1 << 30, Type: &v1.Storage_S3{S3: &v1.S3Storage{PurgeVersions: value}}}
		return mustCall[*v1.UpdateStorageResponse](t, "set "+strings.Join(paths, ","), call(f.as(f.lab1Admin).storages.UpdateStorage,
			&v1.UpdateStorageRequest{Tenant: "lab1", Storage: s, UpdateMask: mask(paths...)})).GetStorage()
	}
	if got := set("keeping", proto.Bool(true), "capacity_bytes"); pv(got) != "false" || got.GetCapacityBytes() != 1<<30 {
		t.Errorf("a mask that does not name purge_versions changed it: %s", pv(got))
	}
	if got := set("keeping", proto.Bool(true), "s3.purge_versions"); pv(got) != "true" || pv(get("keeping")) != "true" || !got.GetS3().GetSecretAccessKeySet() {
		t.Errorf("UpdateStorage purge_versions true answers %s, reads %s", pv(got), pv(get("keeping")))
	}
	if got := set("keeping", proto.Bool(false), "s3.purge_versions"); pv(got) != "false" || pv(get("keeping")) != "false" {
		t.Errorf("UpdateStorage purge_versions false answers %s, reads %s", pv(got), pv(get("keeping")))
	}
	if got := set("keeping", nil, "s3.purge_versions"); pv(got) != "true" {
		t.Errorf("UpdateStorage naming purge_versions without a value answers %s, want true (absent means true)", pv(got))
	}
	mustCall[*v1.CreateStorageResponse](t, "add main", createStorage("lab1", dirStorage("main", "fast", "mri"))(f.as(local)))
	o := call(f.as(f.lab1Admin).storages.UpdateStorage, &v1.UpdateStorageRequest{Tenant: "lab1",
		Storage: &v1.Storage{Name: "main", Type: &v1.Storage_S3{S3: &v1.S3Storage{PurgeVersions: proto.Bool(false)}}}, UpdateMask: mask("s3.purge_versions")})
	if o.code() != connect.CodeInvalidArgument {
		t.Errorf("purge_versions of a directory storage: %v %q, want invalid", o.code(), o.message())
	}
}

// TestSecretAccessKeyBound guards the bound of a secret access key: 128
// bytes are accepted, 129 are invalid, and the refusal does not hold the
// secret.
func TestSecretAccessKeyBound(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	f.setSetting(installation(), settings.StorageS3Endpoints, "https://s3.example.com")
	mustCall[*v1.CreateStorageResponse](t, "add", createStorage("lab1", s3Storage("a", "https://s3.example.com", strings.Repeat("k", 128)))(f.as(f.lab1Admin)))
	long := s3Storage("b", "https://s3.example.com", strings.Repeat("k", 129))
	long.GetS3().Prefix = "other/"
	o := createStorage("lab1", long)(f.as(f.lab1Admin))
	if o.code() != connect.CodeInvalidArgument || !strings.Contains(o.message(), "128 bytes") || strings.Contains(o.message(), "kkkk") {
		t.Errorf("a secret of 129 bytes: %v %q", o.code(), o.message())
	}
}

// TestPrivateEndpointPathStyle guards the addressing of a bucket at an
// endpoint whose entry allows private addresses: with the bucket in the host
// name, a bucket's name would choose the host inside the server's network
// that is reached, so such a storage must use path style. CreateStorage and
// UpdateStorage refuse it as a precondition, and so does a change of the
// endpoints that would make a storage's endpoint private while it uses the
// host name; at an endpoint without the flag the host name is allowed, as
// AWS S3 needs.
func TestPrivateEndpointPathStyle(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	f.setSetting(installation(), settings.StorageS3Endpoints, "https://s3.example.com\nhttps://minio.lab.example private-address")
	vhost := func(name, endpoint, prefix string) *v1.Storage {
		s := s3Storage(name, endpoint, "the-secret")
		s.GetS3().PathStyle, s.GetS3().Prefix = false, prefix
		return s
	}
	if o := createStorage("lab1", vhost("p", "https://minio.lab.example", "p/"))(f.as(f.lab1Admin)); o.code() != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "path_style") {
		t.Errorf("the host name at a private endpoint: %v %q", o.code(), o.message())
	}
	mustCall[*v1.CreateStorageResponse](t, "path style at a private endpoint", createStorage("lab1", s3Storage("q", "https://minio.lab.example", "the-secret"))(f.as(f.lab1Admin)))
	mustCall[*v1.CreateStorageResponse](t, "host name at a public endpoint", createStorage("lab1", vhost("r", "https://s3.example.com", "r/"))(f.as(f.lab1Admin)))
	o := call(f.as(f.lab1Admin).storages.UpdateStorage, &v1.UpdateStorageRequest{Tenant: "lab1", Storage: vhost("q", "", ""), UpdateMask: mask("s3.path_style")})
	if o.code() != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "path_style") {
		t.Errorf("UpdateStorage to the host name at a private endpoint: %v %q", o.code(), o.message())
	}
	o = call(f.as(local).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: settings.StorageS3Endpoints, Scope: installation(),
		Value: "https://s3.example.com private-address\nhttps://minio.lab.example private-address"}})
	if o.code() != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "storage r") {
		t.Errorf("making a public endpoint private under a storage using the host name: %v %q", o.code(), o.message())
	}
}
