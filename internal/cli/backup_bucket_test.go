// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// setBucketArgs set the backup bucket for the first time, its secret from the
// variable BACKUPSECRET.
var setBucketArgs = []string{"backup", "bucket", "set", "--endpoint", "https://s3.example.org", "--region", "eu-central-1", "--bucket", "copies",
	"--prefix", "site-a/", "--access-key-id", "AKIAEXAMPLE", "--credential-env", "BACKUPSECRET"}

// TestBackupBucketCommands guards the life of the backup bucket on the
// command line: the secret goes to the server alone and is never printed; a
// flag left out keeps the value held; --test-only saves nothing; a removal
// needs --yes without a terminal and a second one exits 4.
func TestBackupBucketCommands(t *testing.T) {
	r := newRig(t)
	r.env["BACKUPSECRET"] = s3Secret
	if res := r.run("backup", "bucket", "show"); res.code != 0 || !strings.Contains(res.stdout, "no backup bucket is set") {
		t.Fatalf("show with none set: %+v", res)
	}
	if res := r.run("backup", "bucket", "test"); res.code != 4 {
		t.Errorf("test with none set: %+v, want exit 4", res)
	}
	res := r.run(append(setBucketArgs, "--test-only")...)
	if res.code != 0 || !strings.Contains(res.stdout, "nothing was saved") || !strings.Contains(res.stdout, "write    passed") || r.fake.BackupBucketSecret() != "" {
		t.Fatalf("--test-only: %+v", res)
	}
	res = r.run(setBucketArgs...)
	if res.code != 0 || strings.Contains(res.stdout+res.stderr, s3Secret) || r.fake.BackupBucketSecret() != s3Secret {
		t.Fatalf("set: %+v, the server holds the secret %v", res, r.fake.BackupBucketSecret() == s3Secret)
	}
	for _, args := range [][]string{{"backup", "bucket", "show"}, {"backup", "bucket", "show", "--json"}} {
		res := r.run(args...)
		if res.code != 0 || !strings.Contains(res.stdout, "copies") || !strings.Contains(res.stdout, "site-a/") || strings.Contains(res.stdout, s3Secret) {
			t.Errorf("%v: %+v", args, res)
		}
	}
	if res := r.run("backup", "bucket", "set", "--prefix", "site-b/"); res.code != 0 {
		t.Fatalf("change of the prefix: %+v", res)
	}
	sent, _ := r.fake.LastRequest(nopacsv1connect.BackupServiceSetBackupBucketProcedure).(*v1.SetBackupBucketRequest)
	if b := sent.GetBucket(); b.GetPrefix() != "site-b/" || b.GetBucket() != "copies" || b.GetRegion() != "eu-central-1" || b.GetSecretAccessKey() != "" {
		t.Errorf("the change sent %v, want the values held with the new prefix and no secret", sent)
	}
	if res := r.run("backup", "bucket", "test"); res.code != 0 || !strings.Contains(res.stdout, "remove   passed") {
		t.Errorf("test: %+v", res)
	}
	r.must("backup", "bucket", "set", "--bucket", fakeserver.UnwritableBackupBucket)
	if res := r.run("backup", "bucket", "test"); res.code != 1 || !strings.Contains(res.stderr, "the backup bucket failed its test") || strings.Contains(res.stderr, "saved") {
		t.Errorf("a failing test: %+v, want exit 1", res)
	}
	before := r.fake.Requests()
	for _, args := range [][]string{{"backup", "bucket", "set"}, {"backup", "bucket", "set", "--access-key-id", "AKIANEW"}, {"backup", "bucket", "delete"}} {
		if res := r.run(args...); res.code != 2 || r.fake.Requests() != before {
			t.Errorf("%v: %+v, want exit 2 with nothing sent", args, res)
		}
	}
	if res := r.run("backup", "bucket", "delete", "--yes"); res.code != 0 || !strings.Contains(res.stdout, "nothing in it was deleted") {
		t.Errorf("delete: %+v", res)
	}
	if res := r.run("backup", "bucket", "delete", "--yes"); res.code != 4 {
		t.Errorf("a second delete: %+v, want exit 4", res)
	}
}

// TestBackupRunSaysItsBucket guards where a run's file is said to be: a
// bucket is named as one, not as a directory of the server.
func TestBackupRunSaysItsBucket(t *testing.T) {
	r := newRig(t)
	r.fake.SetBackupOutcome(&v1.BackupRun{State: v1.BackupRunState_BACKUP_RUN_STATE_WHOLE, EndTime: timestamppb.New(fixedNow), SizeBytes: 4096})
	r.env["BACKUPSECRET"] = s3Secret
	r.must(setBucketArgs...)
	res := r.run("backup", "run", "--wait")
	if res.code != 0 || !strings.Contains(res.stdout, "https://s3.example.org/copies/site-a/") || strings.Contains(res.stdout, "on the server") {
		t.Errorf("backup run into a bucket: %+v", res)
	}
}
