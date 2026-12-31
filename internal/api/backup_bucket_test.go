// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
)

func getBackupBucket(c clients) outcome {
	return call(c.backups.GetBackupBucket, &v1.GetBackupBucketRequest{})
}

func deleteBackupBucket(c clients) outcome {
	return call(c.backups.DeleteBackupBucket, &v1.DeleteBackupBucketRequest{})
}

// backupBucket is b under path as the backup bucket.
func (b bucket) backupBucket(path, secret string) *v1.BackupBucket {
	return &v1.BackupBucket{Endpoint: b.url, Region: "us-east-1", Bucket: b.name, Prefix: b.prefix + path + "/", PathStyle: true, AccessKeyId: b.key, SecretAccessKey: secret}
}

func setBackupBucket(b *v1.BackupBucket, validateOnly bool) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.backups.SetBackupBucket, &v1.SetBackupBucketRequest{Bucket: b, ValidateOnly: validateOnly})
	}
}

// refusedBelowAdmin says that do is refused to everyone but an admin of the
// installation.
func refusedBelowAdmin(t *testing.T, f *fixture, do func(clients) outcome) {
	t.Helper()
	for name, who := range map[string]struct {
		as   caller
		code connect.Code
	}{
		"no key":                   {nobody, connect.CodeUnauthenticated},
		"just below the role":      {f.instOperator, connect.CodePermissionDenied},
		"admin of the tenant only": {f.lab1Admin, connect.CodePermissionDenied},
	} {
		if res := do(f.as(who.as)); res.code() != who.code {
			t.Errorf("%s: %v, want %v", name, res.err, who.code)
		}
	}
}

// refusedPrecondition says that o was refused for the state of things, with
// want in its message.
func refusedPrecondition(t *testing.T, what string, o outcome, want string) {
	t.Helper()
	if o.code() != connect.CodeFailedPrecondition || !strings.Contains(o.message(), want) {
		t.Errorf("%s: %v %q, want a precondition that says %q", what, o.code(), o.message(), want)
	}
}

// testGetBackupBucket guards who reads the backup bucket, that none set is
// an answer and not an error, and that no answer holds the secret, only that
// one is held.
func testGetBackupBucket(t *testing.T) {
	f := newFixture(t)
	refusedBelowAdmin(t, f, getBackupBucket)
	admin := f.as(f.instAdmin)
	if got := mustCall[*v1.GetBackupBucketResponse](t, "with none set", getBackupBucket(admin)); got.GetBucket() != nil {
		t.Errorf("with none set: %v", got)
	}
	b := newMemoryBucket(t)
	f.setSetting(installation(), settings.StorageS3Endpoints, b.url+" plain-http private-address")
	mustCall[*v1.SetBackupBucketResponse](t, "set", setBackupBucket(b.backupBucket("copies", b.secret), false)(admin))
	got := mustCall[*v1.GetBackupBucketResponse](t, "get", getBackupBucket(admin)).GetBucket()
	if got.GetEndpoint() != b.url || got.GetPrefix() != "t/copies/" || !got.GetSecretAccessKeySet() || got.GetSecretAccessKey() != "" || got.GetCreateTime() == nil {
		t.Errorf("the bucket answered: %v", got)
	}
}

// testSetBackupBucket guards the backup bucket's rules: an admin of the
// installation alone sets it; the secret is in no answer and no audit entry;
// validate_only tests it and saves nothing; its endpoint is one the
// installation lists; it is the one place backups go to; and it and every
// tenant's storage lie apart, whichever came first, without a tenant being
// told of the bucket.
func testSetBackupBucket(t *testing.T) {
	b := newMemoryBucket(t)
	o := newOwnedPlaces(t)
	set := setBackupBucket(b.backupBucket("copies", b.secret), false)
	refusedBelowAdmin(t, o.fixture, set)
	admin := o.as(o.instAdmin)
	refusedPrecondition(t, "an endpoint not listed", set(admin), "does not list this endpoint")
	o.setSetting(installation(), settings.StorageS3Endpoints, b.url+" plain-http private-address")

	tested := mustCall[*v1.SetBackupBucketResponse](t, "validate_only", setBackupBucket(b.backupBucket("copies", b.secret), true)(admin))
	if !tested.GetTest().GetPassed() || len(tested.GetTest().GetResults()) != 4 || tested.GetBucket().GetSecretAccessKey() != "" || tested.GetBucket().GetCreateTime() != nil {
		t.Errorf("the test answered %v", tested)
	}
	if got := mustCall[*v1.GetBackupBucketResponse](t, "after the test", getBackupBucket(admin)); got.GetBucket() != nil {
		t.Fatalf("validate_only saved %v", got)
	}
	if res := setBackupBucket(b.backupBucket("copies", b.secret[:3]+"\n"), false)(admin); res.code() != connect.CodeInvalidArgument || strings.Contains(res.message(), b.secret[:3]) {
		t.Errorf("a secret with a line break: %v", res.err)
	}
	refusedPrecondition(t, "with no secret given or held", setBackupBucket(b.backupBucket("copies", ""), false)(admin), "secret")

	// A storage that was there first.
	mustCall[*v1.CreateStorageResponse](t, "a storage", createStorage(o.tenant, b.storage("main", "files", b.secret))(o.as(local)))
	for _, path := range []string{"files", "files/copies"} {
		refusedPrecondition(t, "the bucket at "+path, setBackupBucket(b.backupBucket(path, b.secret), false)(admin), "storage main")
	}
	whole := b.backupBucket("copies", b.secret)
	whole.Prefix = ""
	refusedPrecondition(t, "the whole bucket", setBackupBucket(whole, false)(admin), "storage main")

	res := set(admin)
	answer := mustCall[*v1.SetBackupBucketResponse](t, "set", res)
	entries := entriesOf(o.masterLog(), res.requestID)
	if len(entries) != 1 || entries[0].Outcome != master.OutcomeDone || entries[0].Details["bucket"] != b.name || entries[0].Details["secret_access_key"] != "replaced" {
		t.Fatalf("the change's entries: %+v", entries)
	}
	for k, v := range entries[0].Details {
		if strings.Contains(v, b.secret) {
			t.Errorf("the entry's %s holds the secret", k)
		}
	}
	if body, err := protojson.Marshal(answer); err != nil || strings.Contains(string(body), b.secret) {
		t.Errorf("the answer holds the secret: %s %v", body, err)
	}
	if got := mustCall[*v1.SetBackupBucketResponse](t, "test of the bucket held", setBackupBucket(b.backupBucket("copies", ""), true)(admin)); !got.GetTest().GetPassed() {
		t.Errorf("the bucket held, tested with the secret held: %v", got)
	}
	// A secret held for one key id is not used with another.
	other := b.backupBucket("copies", "")
	other.AccessKeyId = "AKIAOTHER"
	refusedPrecondition(t, "another key id with no secret", setBackupBucket(other, true)(admin), "secret")

	// A storage that comes after, and one that moves.
	const inUse = "for its own use"
	for _, c := range []struct {
		what string
		got  outcome
	}{
		{"a storage in the backup bucket", createStorage(o.tenant, b.storage("second", "copies", b.secret))(o.as(local))},
		{"a storage inside it", createStorage(o.tenant, b.storage("second", "copies/x", b.secret))(o.as(local))},
		{"a storage moved into it", o.moveTo(b, "main", "copies")},
	} {
		refusedPrecondition(t, c.what, c.got, inUse)
		if strings.Contains(c.got.message(), "backup") {
			t.Errorf("%s: the refusal tells the tenant of the backups: %q", c.what, c.got.message())
		}
	}

	setting := func(name, value string) outcome {
		return call(admin.settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: name, Scope: installation(), Value: value}})
	}
	refusedPrecondition(t, "a directory beside the bucket", setting(settings.BackupDirectory, t.TempDir()), "one place")
	refusedPrecondition(t, "the bucket's endpoint taken off the list", setting(settings.StorageS3Endpoints, "https://other.example.org"), "backup bucket")
	if got := setting(settings.BackupInterval, "1d"); got.err != nil {
		t.Errorf("a schedule into the bucket: %v", got.err)
	}
}

// testDeleteBackupBucket guards the bucket's removal: an admin's of the
// installation alone, refused while backups are scheduled into it, and not
// found once it is gone; with none left, no schedule is set and a directory
// may be.
func testDeleteBackupBucket(t *testing.T) {
	f := newFixture(t)
	refusedBelowAdmin(t, f, deleteBackupBucket)
	admin := f.as(f.instAdmin)
	if res := deleteBackupBucket(admin); res.code() != connect.CodeNotFound {
		t.Errorf("with none set: %v", res.err)
	}
	b := newMemoryBucket(t)
	f.setSetting(installation(), settings.StorageS3Endpoints, b.url+" plain-http private-address")
	mustCall[*v1.SetBackupBucketResponse](t, "set", setBackupBucket(b.backupBucket("copies", b.secret), false)(admin))
	f.setSetting(installation(), settings.BackupInterval, "1d")
	refusedPrecondition(t, "while backups are scheduled", deleteBackupBucket(admin), settings.BackupInterval)
	f.setSetting(installation(), settings.BackupInterval, "0")
	mustCall[*v1.DeleteBackupBucketResponse](t, "delete", deleteBackupBucket(admin))
	if got := mustCall[*v1.GetBackupBucketResponse](t, "after", getBackupBucket(admin)); got.GetBucket() != nil {
		t.Errorf("after the removal: %v", got)
	}
	interval := call(admin.settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: settings.BackupInterval, Scope: installation(), Value: "1d"}})
	refusedPrecondition(t, "a schedule with nowhere to go", interval, "bucket")
	f.setSetting(installation(), settings.BackupDirectory, t.TempDir())
	refusedPrecondition(t, "a bucket beside the directory", setBackupBucket(b.backupBucket("copies", b.secret), false)(admin), settings.BackupDirectory)
}
