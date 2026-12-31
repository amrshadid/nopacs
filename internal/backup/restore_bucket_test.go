// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/snapshot"
)

// bucketHeld is a master whose backup bucket cannot be removed once.
type bucketHeld struct {
	master.Store
	refused bool
}

func (m *bucketHeld) DeleteBackupBucket(ctx context.Context, audit master.AuditEntry, by master.Actor) error {
	if !m.refused {
		m.refused = true
		return errors.New("the database went away")
	}
	return m.Store.DeleteBackupBucket(ctx, audit, by)
}

// TestCopyLosesTheBackupBucket guards the installation a copy was made from
// when its backups go to a bucket: a run that stops before the bucket is
// removed is finished by the next, the schedule is off and the bucket gone
// from the copy, scheduled into or not, each with an audit entry; what is
// said names the bucket and the command that sets it again and nothing of its
// credentials; and a further run says that none is set. With no backup ever
// set up nothing is said.
func TestCopyLosesTheBackupBucket(t *testing.T) {
	r := newRig(t, false)
	m := &bucketHeld{Store: r.m}
	stop := func() (BackupsStopped, error) { return stopBackups(r.ctx, m, restoreMethod, restoreUser, time.Now()) }
	if was, err := stop(); err != nil || was != (BackupsStopped{}) || was.report()+was.Commands() != "" {
		t.Errorf("with no backup set up: %+v, %v", was, err)
	}
	set := func() {
		t.Helper()
		b := master.BackupBucket{Endpoint: "https://s3.example.org", Region: "r", Bucket: "copies", Prefix: "site-a/", PathStyle: true,
			AccessKeyID: "AKIAEXAMPLE", SealedSecret: []byte("sealed"), Updated: time.Now()}
		if err := r.m.SetBackupBucket(r.ctx, b, r.masterAudit(), master.LocalOperator()); err != nil {
			t.Fatal(err)
		}
	}
	set()
	if err := r.m.SetSetting(r.ctx, settings.BackupInterval, "7d", r.masterAudit(), master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	if was, err := stop(); err == nil || was.Interval != "7d" || was.Bucket != "" {
		t.Errorf("a run that stops half way: %+v, %v; want the schedule alone told", was, err)
	}
	was, err := stop()
	if err != nil {
		t.Fatal(err)
	}
	said := was.report() + was.Commands()
	for _, want := range []string{
		"the bucket copies at https://s3.example.org (region r), prefix site-a/",
		"nopacs backup bucket set --endpoint https://s3.example.org --region r --bucket copies --prefix site-a/ --path-style --access-key-id ID --credential-file FILE",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("the run after says\n%s\nwant %q in it", said, want)
		}
	}
	if strings.Contains(said, "AKIAEXAMPLE") {
		t.Errorf("the access key id is told:\n%s", said)
	}
	if b, err := r.m.BackupBucket(r.ctx); fault.KindOf(err) != fault.NotFound {
		t.Errorf("the copy still has the bucket %+v, %v", b, err)
	}
	log, _, err := r.m.ListAudit(r.ctx, master.AuditFilter{}, master.Page{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string]int{}
	for _, e := range log {
		if e.Method == restoreMethod {
			entries[e.Object]++
		}
	}
	if entries[master.BackupBucketName] != 1 || entries[settings.BackupInterval] != 1 {
		t.Errorf("the audit entries are %v, want one of the bucket and one of the schedule", entries)
	}
	if was, err := stop(); err != nil || !strings.Contains(was.report(), "Backup target: NONE is set") || !strings.Contains(was.Commands(), "backup.directory DIR") {
		t.Errorf("a further run: %v\n%s%s", err, was.report(), was.Commands())
	}

	// A bucket backups were only asked for into, with no schedule ever set.
	if _, err := r.m.UnsetSetting(r.ctx, settings.BackupInterval, r.masterAudit(), master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	set()
	if was, err := stop(); err != nil || was.Bucket != "copies" {
		t.Errorf("a bucket with no schedule: %+v, %v", was, err)
	}
	if was, err := stop(); err != nil || !strings.Contains(was.report(), "Backup target: NONE is set") {
		t.Errorf("a further run after it: %v\n%s", err, was.report())
	}
}

// TestDryRunReadsTheBackupBucket guards what a dry run says of the backup
// bucket: the place in the backup's own row, and no credential.
func TestDryRunReadsTheBackupBucket(t *testing.T) {
	var rows placesRows
	rows.begin("")
	rows.row("backup_bucket", []snapshot.Column{{Name: "endpoint"}, {Name: "region"}, {Name: "bucket"}, {Name: "prefix"}, {Name: "path_style"}, {Name: "access_key_id"}},
		[]any{"https://s3.example.org", "r", "copies", "site-a/", true, "AKIAEXAMPLE"})
	var out strings.Builder
	if err := (Plan{Backups: rows.p.backups}).Print(&out); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, "would remove it from the configuration; it is the bucket copies at https://s3.example.org (region r), prefix site-a/") ||
		strings.Contains(got, "AKIAEXAMPLE") {
		t.Errorf("the dry run says:\n%s", got)
	}
}
