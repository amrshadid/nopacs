// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestStoppedScheduleOfABucketIsSaid guards the installation a copy was made
// from when its backups go to a bucket and no directory is named: the
// schedule is turned off, a second run says that it is off, and the bucket
// comes back as it was; with no place for backups nothing is said.
func TestStoppedScheduleOfABucketIsSaid(t *testing.T) {
	r := newRig(t, false)
	stop := func() string {
		t.Helper()
		was, err := stopSchedule(r.ctx, r.m, restoreMethod, restoreUser, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return was
	}
	if was := stop(); was != "" {
		t.Errorf("with no place for backups: %q", was)
	}
	b := master.BackupBucket{Endpoint: "https://s3.example.org", Region: "r", Bucket: "copies", AccessKeyID: "AKIAEXAMPLE", SealedSecret: []byte("sealed"), Updated: time.Now()}
	if err := r.m.SetBackupBucket(r.ctx, b, r.masterAudit(), master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	if err := r.m.SetSetting(r.ctx, settings.BackupInterval, "1d", r.masterAudit(), master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	if was := stop(); was != "1d" {
		t.Errorf("the schedule turned off was %q, want 1d", was)
	}
	if was := stop(); was != scheduleWasOff {
		t.Errorf("a second run says %q, want %q", was, scheduleWasOff)
	}
	if got, err := r.m.BackupBucket(r.ctx); err != nil || got.Bucket != "copies" {
		t.Errorf("the bucket after: %+v, %v", got, err)
	}
}
