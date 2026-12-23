// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestRestoreKeepsTheOrderOfTraces guards the order a tenant gives the
// writes of the traces of a place in the incoming area through a backup and
// a restore into a new installation: the record and the release restored
// carry the orders they were backed up with, and a record written after the
// restore, dated an hour before the release as a clock set back would date
// it, comes after the release, so the place is let go by its rejection
// rather than kept for the release's check.
func TestRestoreKeepsTheOrderOfTraces(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		r.archive(studyFiles[:1]...)
		r.arrive([]byte("this is not a DICOM file at all, only some text"))
		held, _, err := r.p.ListQuarantined(r.ctx, tenant.QuarantineFilter{}, pageAll)
		if err != nil || len(held) != 1 {
			t.Fatalf("the quarantine is %+v (%v), want one record", held, err)
		}
		q := held[0]
		releasedAt := r.clock.Now()
		if _, err := r.p.ReleaseQuarantined(r.ctx, q.ID, tenant.ReleaseAsIs, "", "ordered-1", releasedAt, r.audit(), nil); err != nil {
			t.Fatal(err)
		}
		before, err := r.p.IncomingTraces(r.ctx, []string{q.Incoming})
		if err != nil || len(before) != 1 || before[0].Order == 0 || before[0].DecidedOrder <= before[0].Order {
			t.Fatalf("the traces before the backup are %+v (%v), want the release, ordered", before, err)
		}
		path, _ := r.backup()
		if _, err := r.restoreFresh(path); err != nil {
			t.Fatalf("the restore failed: %v", err)
		}
		after, err := r.p.IncomingTraces(r.ctx, []string{q.Incoming})
		if err != nil || len(after) != 1 || after[0].Order != before[0].Order || after[0].DecidedOrder != before[0].DecidedOrder {
			t.Fatalf("the traces after the restore are %+v (%v), want the orders %d and %d backed up", after, err,
				before[0].Order, before[0].DecidedOrder)
		}

		late := q
		late.ID, late.ReleasedFrom, late.Quarantined = "after-restore-1", "", releasedAt.Add(-time.Hour)
		if _, err := r.p.HoldFiles(r.ctx, []tenant.QuarantinedFile{late}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := r.p.RejectQuarantined(r.ctx, late.ID, "a stray file", releasedAt.Add(-time.Hour), r.audit(), nil); err != nil {
			t.Fatal(err)
		}
		traces, err := r.p.IncomingTraces(r.ctx, []string{q.Incoming})
		if err != nil {
			t.Fatal(err)
		}
		if v := tenant.JudgeIncoming(traces)[q.Incoming]; v.Release != nil || !v.LetGo {
			t.Errorf("the place is judged %+v from the traces %+v, want let go by the record written after the restore", v, traces)
		}
	})
}
