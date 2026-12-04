// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestReleasesStopGrowingAUnitsAllowanceAtTheCap guards the bound on a
// unit's allowed attempts: each release gives back the attempt its claim
// spent, by raising the allowance, until the allowance reaches
// tenant.MaxReleasedAttempts; a release past it leaves the allowance as it
// is, so a unit given back for ever is held as failed in the end.
func TestReleasesStopGrowingAUnitsAllowanceAtTheCap(t *testing.T) {
	ctx := context.Background()
	s := openTenantTest(t, "T0000000000001").(*Tenant)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	audit := master.AuditEntry{ID: "a1", Time: now, LocalUser: "tester", Method: "Test", TenantName: "lab", Outcome: master.OutcomeDone}
	if _, err := s.CreateJob(ctx, tenant.NewJob{ID: "j1", Kind: tenant.JobScrub, Created: now}, audit, nil); err != nil {
		t.Fatal(err)
	}
	allowance := func(id string) int {
		w, err := s.Work(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return w.MaxAttempts
	}
	w, err := s.ClaimWork(ctx, tenant.ScrubWorkKind, "w", now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartJobUnit(ctx, w.Fence(), now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.p.write.ExecContext(ctx, `UPDATE work SET max_attempts = ? WHERE id = ?`, tenant.MaxReleasedAttempts-1, w.ID); err != nil {
		t.Fatal(err)
	}
	for i, want := range []int{tenant.MaxReleasedAttempts, tenant.MaxReleasedAttempts, tenant.MaxReleasedAttempts} {
		if err := s.ReleaseJobUnit(ctx, w.Fence(), now, "the read slots are refused", now); err != nil {
			t.Fatalf("release %d: %v", i, err)
		}
		if got := allowance(w.ID); got != want {
			t.Fatalf("after release %d the allowance is %d, want %d", i, got, want)
		}
		if w, err = s.ClaimWork(ctx, tenant.ScrubWorkKind, "w", now, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
}
