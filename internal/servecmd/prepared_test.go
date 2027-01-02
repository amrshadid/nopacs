// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"bytes"
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/prepared"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestAnExpiredPreparedStudyIsRemovedAndAudited guards the sweep on a tenant's
// real database: a study past its expiry and its patient are removed, each
// with an entry of the server's own that names the record by its id, says why
// it ended and holds no label.
func TestAnExpiredPreparedStudyIsRemovedAndAudited(t *testing.T) {
	r := newWorkRig(t)
	key := bytes.Repeat([]byte{7}, 32)
	now := time.Now().UTC().Truncate(time.Microsecond)
	id := tenant.NewStudyID()
	uid, err := prepared.UID(key, prepared.Mint(key, id))
	if err != nil {
		t.Fatal(err)
	}
	s, err := r.db.CreatePreparedStudy(r.ctx, tenant.NewPreparedStudy{ID: id, NewPatientID: tenant.NewPatientID(), PatientLabel: "pat-07",
		Label: "stu-07", UID: uid, Source: tenant.PreparedByAPI, Expires: now.Add(time.Hour), Now: now}, serverAudit("lab", "Test", id, now), nil)
	if err != nil {
		t.Fatal(err)
	}
	end := now.Add(2 * time.Hour)
	// The clock as retention's own check, which the server makes as a tenant's
	// work starts and then hourly, trusts it: without one no record ends.
	if _, err := r.db.CheckRetentionClock(r.ctx, tenant.RetentionClockCheck{Now: now, MaxStep: tenant.DefaultMaxClockStep, Notice: 24 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	if _, err := prepared.Sweep(r.ctx, r.db, key, end, tenant.SettledCursor{}, endPreparedAudit("lab", end)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.db.PreparedStudy(r.ctx, id); fault.KindOf(err) != fault.NotFound {
		t.Errorf("the expired study is still there: %v", err)
	}
	if _, err := r.db.PreparedPatient(r.ctx, s.PatientID); fault.KindOf(err) != fault.NotFound {
		t.Errorf("the expired study's patient is still there: %v", err)
	}
	entries, _, err := r.db.ListAudit(r.ctx, master.AuditFilter{}, master.Page{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	ended := map[string]bool{}
	for _, a := range entries {
		if a.Method != endPreparedMethod {
			continue
		}
		ended[a.Object] = true
		want := map[string]string{"cause": "nothing_arrived", "source": "api", "uid_given": "false"}
		if a.LocalUser != "server" || !maps.Equal(a.Details, want) {
			t.Errorf("the entry of the end is by %q with %v, want the server's with %v", a.LocalUser, a.Details, want)
		}
	}
	if len(ended) != 2 || !ended[id] || !ended[s.PatientID] {
		t.Errorf("the entries name %v, want the study and its patient", ended)
	}
}

// purgedStore is a tenant's database whose look for the prepared patients a
// purge left is recorded and answers the next of goes.
type purgedStore struct {
	tenantDB
	goes  []string
	after []string
}

func (s *purgedStore) RemovePurgedPrepared(_ context.Context, after string, _ time.Time, _ int, _ tenant.PreparedAudit) (int, string, error) {
	s.after = append(s.after, after)
	next := s.goes[0]
	s.goes = s.goes[1:]
	return 0, next, nil
}

// TestTheSweepLooksForWhatPurgesLeft guards that each sweep looks at a pass of
// the prepared patients a purge left, going on where the last one stopped and
// starting again after the last record.
func TestTheSweepLooksForWhatPurgesLeft(t *testing.T) {
	r := newWorkRig(t)
	st := &purgedStore{tenantDB: r.db, goes: []string{"pat_a", "", "pat_b"}}
	p := &tenantPrepared{w: r.w, name: "lab", st: st}
	for range 3 {
		if err := p.sweepBy(r.ctx, bytes.Repeat([]byte{7}, 32)); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"", "pat_a", ""}; !slices.Equal(st.after, want) {
		t.Errorf("the sweeps looked after %q, want %q", st.after, want)
	}
}
