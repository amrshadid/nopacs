// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/prepared"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestARestoreKeepsPreparedStudies guards a prepared study across a backup and
// its restore: the record comes back whole, waiting, and is still found by the
// digest of its UID, so files that arrive after the restore are archived with
// its id and labels; one that had ended comes back as it ended.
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
	ended := r.endedStudy(now)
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
	if got, err := r.p.PreparedStudy(r.ctx, ended.ID); err != nil || got != ended {
		t.Errorf("after the restore the ended study is %+v, %v; want %+v", got, err, ended)
	}
	key, _ := uid.JoinKeys()
	if got, err := r.p.WaitingPreparedStudies(r.ctx, key, now); err != nil || len(got) != 1 || got[0].ID != want.ID {
		t.Errorf("after the restore its UID finds %+v, %v; want the study", got, err)
	}
	ps, _, err := r.p.ListPreparedPatients(r.ctx, tenant.PreparedFilter{}, master.Page{Limit: 10})
	if err != nil || len(ps) != 2 || !slices.ContainsFunc(ps, func(p tenant.PreparedPatient) bool { return p.ID == want.PatientID }) {
		t.Errorf("after the restore the prepared patients are %+v, %v; want the two studies'", ps, err)
	}
}

// endedStudy prepares a study for a UID, under other labels than the study the
// rig archived, ends it as that one and returns it.
func (r *rig) endedStudy(now time.Time) tenant.PreparedStudy {
	r.t.Helper()
	series, err := r.p.ListSeries(r.ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: 1})
	if err != nil || len(series.Items) != 1 {
		r.t.Fatalf("the archived series: %+v, %v", series.Items, err)
	}
	archived, err := r.p.CatalogStudy(r.ctx, series.Items[0].PatientLabel, series.Items[0].StudyLabel)
	if err != nil {
		r.t.Fatal(err)
	}
	uid, err := prepared.UID([]byte(strings.Repeat("k", 32)), "1.2.840.99999.31.2718281")
	if err != nil {
		r.t.Fatal(err)
	}
	s, err := r.p.CreatePreparedStudy(r.ctx, tenant.NewPreparedStudy{ID: tenant.NewStudyID(), NewPatientID: tenant.NewPatientID(),
		PatientLabel: "pat-late", Label: "study-late", UID: uid, UIDGiven: true, Source: tenant.PreparedByAPI, Expires: now.Add(24 * time.Hour),
		Now: now}, r.audit(), nil)
	if err != nil {
		r.t.Fatal(err)
	}
	told := []tenant.ArchivedElsewhere{{ID: s.ID, StudyUID: archived.StudyUID}}
	audit := func(tenant.PreparedEnd) master.AuditEntry { return r.audit() }
	if n, err := r.p.EndPreparedStudies(r.ctx, told, now, audit); err != nil || n != 1 {
		r.t.Fatalf("EndPreparedStudies ended %d (%v), want 1", n, err)
	}
	if s, err = r.p.PreparedStudy(r.ctx, s.ID); err != nil || s.State != tenant.PreparedExpired {
		r.t.Fatalf("the ended study is %+v, %v", s, err)
	}
	return s
}

// TestAnImportKeepsPreparedStudies guards a waiting study across a tenant's
// hand-off to another installation: the record arrives whole, and the UID key
// sealed again under that installation's key file still finds it by the digest
// of its UID, so files sent there are archived with its id and labels.
func TestAnImportKeepsPreparedStudies(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles[:1]...)
	const studyUID = "1.2.840.99999.31.4159265"
	now := time.Now().UTC().Truncate(time.Microsecond)
	uid, err := prepared.UID(r.uidKey(r.st, r.keys), studyUID)
	if err != nil {
		t.Fatal(err)
	}
	want, err := r.p.CreatePreparedStudy(r.ctx, tenant.NewPreparedStudy{ID: tenant.NewStudyID(), NewPatientID: tenant.NewPatientID(),
		PatientLabel: "pat-to-come", Label: "study-to-come", UID: uid, UIDGiven: true, Source: tenant.PreparedByAPI, Expires: now.Add(24 * time.Hour),
		Now: now}, r.audit(), nil)
	if err != nil {
		t.Fatal(err)
	}
	path, _, key := r.export()
	tg := newTarget(t, r)
	if _, err := tg.importInto(r, path, key, false); err != nil {
		t.Fatal(err)
	}
	row, err := tg.m.TenantByName(r.ctx, "lab")
	if err != nil {
		t.Fatal(err)
	}
	st, err := OpenTenant(r.ctx, tg.keys, tg.dataDir, row)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	p, ok := st.(tenant.Pipeline)
	if !ok {
		t.Fatal("the imported tenant's database is no pipeline")
	}
	if got, err := p.PreparedStudy(r.ctx, want.ID); err != nil || got != want {
		t.Errorf("after the import the study is %+v, %v; want %+v", got, err, want)
	}
	there, err := prepared.UID(r.uidKey(st, tg.keys), studyUID)
	if err != nil {
		t.Fatal(err)
	}
	digest, _ := there.JoinKeys()
	if got, err := p.WaitingPreparedStudies(r.ctx, digest, now); err != nil || len(got) != 1 || got[0].ID != want.ID {
		t.Errorf("after the import its UID finds %+v, %v; want the study", got, err)
	}
}

// uidKey opens the tenant's UID key as the installation of keys keeps it.
func (r *rig) uidKey(st tenant.Store, keys *secret.Keys) []byte {
	r.t.Helper()
	ks, ok := st.(tenant.Secrets)
	if !ok {
		r.t.Fatal("the tenant's database keeps no secrets")
	}
	sealed, err := ks.TenantSecret(r.ctx, tenant.SecretUID)
	if err != nil {
		r.t.Fatal(err)
	}
	plain, err := keys.Open(registry.SecretContext(tenantID, tenant.SecretUID), sealed)
	if err != nil {
		r.t.Fatal(err)
	}
	return plain
}
