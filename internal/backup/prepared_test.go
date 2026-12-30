// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/prepared"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestARestoreKeepsPreparedStudies guards a prepared study across a backup and
// its restore: the record comes back whole, waiting, and is still found by the
// digest of its UID, so files that arrive after the restore are archived with
// its id and labels.
func TestARestoreKeepsPreparedStudies(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles[:1]...)
	now := time.Now().UTC().Truncate(time.Microsecond)
	uid, err := prepared.UID([]byte(strings.Repeat("k", 32)), "1.2.840.99999.31.4159265")
	if err != nil {
		t.Fatal(err)
	}
	want, err := r.p.CreatePreparedStudy(r.ctx, tenant.NewPreparedStudy{ID: tenant.NewStudyID(), NewPatientID: tenant.NewPatientID(),
		PatientLabel: "pat-to-come", Label: "study-to-come", UID: uid, UIDGiven: true, Source: tenant.PreparedByAPI, Expires: now.Add(24 * time.Hour),
		Now: now}, r.audit(), nil)
	if err != nil {
		t.Fatal(err)
	}
	path, _ := r.backup()
	// What the backup does not know: the study is removed after it.
	if _, err := r.p.RemovePreparedStudy(r.ctx, want.ID, r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	_, _ = r.st.Close(), r.m.Close()
	cfg := r.restoreConfig(path, "restored")
	if _, err := Restore(r.ctx, cfg); err != nil {
		t.Fatal(err)
	}
	r.dataDir, r.masterAddr = cfg.DataDir, cfg.MasterAddress
	r.openMaster()
	r.openTenant()
	if got, err := r.p.PreparedStudy(r.ctx, want.ID); err != nil || got != want {
		t.Errorf("after the restore the study is %+v, %v; want %+v", got, err, want)
	}
	key, _ := uid.JoinKeys()
	if got, err := r.p.WaitingPreparedStudies(r.ctx, key, now); err != nil || len(got) != 1 || got[0].ID != want.ID {
		t.Errorf("after the restore its UID finds %+v, %v; want the study", got, err)
	}
	if ps, _, err := r.p.ListPreparedPatients(r.ctx, tenant.PreparedFilter{}, master.Page{Limit: 10}); err != nil || len(ps) != 1 || ps[0].ID != want.PatientID {
		t.Errorf("after the restore the prepared patients are %+v, %v; want the study's", ps, err)
	}
}
