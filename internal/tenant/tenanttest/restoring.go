// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"context"
	"slices"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// runRestoring runs the tests of what a restore asks of a tenant's
// database around its rebuild (tenant.Restoring): the quarantined files it
// marks lost, the labels a patient's delete holds, the rebuilds it ends.
func runRestoring(t *testing.T, open OpenEvents, scratch Scratch) {
	tests := []struct {
		name string
		fn   func(*xenv)
	}{
		{"QuarantineLostButKept", testQuarantineLostButKept},
		{"EarlierPatientLabels", testEarlierPatientLabels},
		{"EndRebuilds", testEndRebuilds},
		{"EndOpenLinks", testEndOpenLinks},
		{"AdoptedKeepsCatalogIDs", testAdoptedKeepsCatalogIDs},
		{"ChangeMarkRises", testChangeMarkRises},
		{"RestoredRejectionDeletes", testRestoredRejectionDeletes},
		{"RestoreKeepsTopics", testRestoreKeepsTopics},
		{"RestoreOwesSearchValues", testRestoreOwesSearchValues},
		{"AdoptedCorrectionsAreCorrected", testAdoptedCorrectionsAreCorrected},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := open(t, SuiteTenant)
			rs, ok := s.(tenant.Restoring)
			if !ok {
				t.Fatal("the store does not implement tenant.Restoring")
			}
			e := &xenv{cenv: &cenv{senv: &senv{eenv: &eenv{penv: &penv{env: &env{T: t, s: s, ctx: context.Background()}, p: s}, ev: s}}}, rs: rs}
			if scratch != nil {
				e.scratch = scratch(t)
			}
			tt.fn(e)
		})
	}
}

// xenv is a test of what a restore asks: the corrections' environment, the
// store as tenant.Restoring, and the scratch schema its rebuilds name.
type xenv struct {
	*cenv
	rs      tenant.Restoring
	scratch string
}

// testQuarantineLostButKept guards MarkQuarantineLost: of three files held
// with their bytes kept, those keep does not name become incoming lost (no
// bytes kept, no place in incoming) and the one it names stays as it was;
// marked again with nothing kept, it is the only one marked.
func testQuarantineLostButKept(e *xenv) {
	e.setupTwo()
	var files []tenant.QuarantinedFile
	for i := range 3 {
		files = append(files, tenant.QuarantinedFile{ID: e.id("q"), Reason: tenant.QuarantineWasDeleted, Receiver: "recv", Size: int64(10 + i),
			SHA256: sum(40 + i), SOPClassUID: "1.2.3", SOPInstanceUID: uidOf(3, 900+i), StudyUID: uidOf(1, 900), SeriesUID: uidOf(2, 900),
			TransferSyntaxUID: "1.2.840.10008.1.2.1", Incoming: "quarantine/q" + string(rune('a'+i)), ContentKept: true, Quarantined: at(300),
			Details: map[string]string{"correction": e.newID(1)}})
	}
	_, err := e.p.HoldFiles(e.ctx, files, nil)
	e.ok("HoldFiles", err)
	n, err := e.rs.MarkQuarantineLost(e.ctx, []string{files[1].ID})
	e.ok("MarkQuarantineLost", err)
	if n != 2 {
		e.Fatalf("MarkQuarantineLost with one kept marked %d, want 2", n)
	}
	for i, f := range files {
		q, err := e.p.QuarantinedFile(e.ctx, f.ID)
		e.ok("QuarantinedFile", err)
		lost := q.Reason == tenant.QuarantineIncomingLost && !q.ContentKept && q.Incoming == ""
		if i == 1 && (lost || !q.ContentKept || q.Incoming != f.Incoming || q.Reason != f.Reason) {
			e.Fatalf("the file kept became %+v", q)
		}
		if i != 1 && !lost {
			e.Fatalf("a file not kept is %+v, want incoming lost", q)
		}
	}
	if n, err = e.rs.MarkQuarantineLost(e.ctx, nil); err != nil || n != 1 {
		e.Fatalf("MarkQuarantineLost with none kept marked %d (%v), want the one left", n, err)
	}
}

// adoptRecord adopts rec, made committed at second s, on the storage
// "store", failing the test on an error.
func (e *xenv) adoptRecord(rec record.Correction, s int) {
	e.Helper()
	rec.Format, rec.State, rec.ReasonSHA256 = record.Format, record.StateCommitted, record.ReasonDigest("a reason")
	rec.Created, rec.CommittedAt, rec.PurgeAfter = at(s), at(s+1), at(s+1).Add(grace)
	_, err := e.rs.AdoptCorrection(e.ctx, rec, "store", at(s+2))
	e.ok("AdoptCorrection", err)
}

// testAdoptedKeepsCatalogIDs guards AdoptCorrection on a record with no
// row: the row it writes names the target's and destination's stable ids
// the record carries under its MAC, so the correction's later events name
// them; a record that carries none leaves them empty.
func testAdoptedKeepsCatalogIDs(e *xenv) {
	series := []record.Series{{Patient: "pat-a", Study: "stu-1", Series: "ser-1", StudyUID: uidOf(1, 700), SeriesUID: uidOf(2, 700)}}
	ids := record.CatalogIDs{Patient: "pat_aaaaaaaaaaaaaaaa", Study: "stu_bbbbbbbbbbbbbbbb", Series: "ser_cccccccccccccccc"}
	moved := e.newID(10)
	e.adoptRecord(record.Correction{ID: moved, Kind: record.KindMove, Series: series, TargetIDs: &ids, ToID: "pat_dddddddddddddddd",
		Move: &record.Move{Level: record.LevelStudy, From: "pat-a", To: "pat-b"}}, 10)
	c, err := e.p.Correction(e.ctx, moved)
	e.ok("Correction", err)
	if c.TargetIDs.Patient != ids.Patient || c.TargetIDs.Study != ids.Study || c.TargetIDs.Series != ids.Series || c.ToID != "pat_dddddddddddddddd" {
		e.Fatalf("an adopted move names ids %+v to %q, want the record's %+v to pat_dddddddddddddddd", c.TargetIDs, c.ToID, ids)
	}
	bare := e.newID(20)
	e.adoptRecord(record.Correction{ID: bare, Kind: record.KindDelete, Level: record.LevelSeries, Series: series}, 20)
	c, err = e.p.Correction(e.ctx, bare)
	e.ok("Correction", err)
	if !c.TargetIDs.IsZero() || c.ToID != "" {
		e.Fatalf("an adopted record with no ids names %+v to %q, want none", c.TargetIDs, c.ToID)
	}
}

// testEarlierPatientLabels guards HoldEarlierPatientLabels: a patient's
// delete made from its record names only its record's label; after it, it
// also holds the label its patient had before a relabel made before the
// delete, but not the label of a patient relabeled to it after the delete
// (which gave that patient the deleted one's label once it was purged).
// Run again, it adds nothing.
func testEarlierPatientLabels(e *xenv) {
	series := func(patient string, n int) []record.Series {
		return []record.Series{{Patient: patient, Study: "stu-1", Series: "ser-1", StudyUID: uidOf(1, 600+n), SeriesUID: uidOf(2, 600+n)}}
	}
	e.adoptRecord(record.Correction{ID: e.newID(10), Kind: record.KindRelabel, Series: series("pat-old", 1),
		Relabel: &record.Relabel{Level: record.LevelPatient, From: "pat-old", To: "pat-new"}}, 10)
	d := e.newID(20)
	e.adoptRecord(record.Correction{ID: d, Kind: record.KindDelete, Level: record.LevelPatient, Series: series("pat-new", 1)}, 20)
	e.adoptRecord(record.Correction{ID: e.newID(30), Kind: record.KindRelabel, Series: series("pat-late", 2),
		Relabel: &record.Relabel{Level: record.LevelPatient, From: "pat-late", To: "pat-new"}}, 30)
	if m := e.matches(tenant.DeletedProbe{Patient: "pat-old"}); m.Patient != "" {
		e.Fatalf("before, the earlier label is held by %q", m.Patient)
	}
	n, err := e.rs.HoldEarlierPatientLabels(e.ctx)
	e.ok("HoldEarlierPatientLabels", err)
	if n != 1 {
		e.Fatalf("HoldEarlierPatientLabels added %d labels, want 1", n)
	}
	if m := e.matches(tenant.DeletedProbe{Patient: "pat-new"}); m.Patient != d {
		e.Fatalf("the delete's own label is held by %q, want %s", m.Patient, d)
	}
	if m := e.matches(tenant.DeletedProbe{Patient: "pat-old"}); m.Patient != d {
		e.Fatalf("the label before a relabel made before the delete is held by %q, want %s", m.Patient, d)
	}
	if m := e.matches(tenant.DeletedProbe{Patient: "pat-late"}); m.Patient != "" {
		e.Fatalf("the label of a patient relabeled after the delete is held by %q", m.Patient)
	}
	if n, err := e.rs.HoldEarlierPatientLabels(e.ctx); err != nil || n != 0 {
		e.Fatalf("run again HoldEarlierPatientLabels added %d (%v), want none", n, err)
	}
}

// testEndRebuilds guards EndRebuilds: a rebuild queued is ended canceled
// with JobReasonEndedByRestore and answered; run again it answers none;
// once its shadow is dropped, a new rebuild is made in the same scratch
// schema, which a rebuild not ended refuses.
func testEndRebuilds(e *xenv) {
	mk := func(id string) error {
		_, err := e.p.CreateJob(e.ctx, tenant.NewJob{ID: id, Kind: tenant.JobRebuild, Rebuild: &tenant.RebuildJob{Mode: tenant.RebuildCompare,
			Scratch: e.scratch}, Created: at(0)}, e.audit(), nil)
		return err
	}
	e.ok("CreateJob of a rebuild", mk("leftrebuild1"))
	e.wantKind("a second rebuild beside one not ended", mk("leftrebuild2"), fault.Precondition)
	ids, err := e.rs.EndRebuilds(e.ctx, at(100))
	e.ok("EndRebuilds", err)
	if !slices.Equal(ids, []string{"leftrebuild1"}) {
		e.Fatalf("EndRebuilds answered %v", ids)
	}
	j, err := e.p.Job(e.ctx, "leftrebuild1")
	e.ok("Job", err)
	if j.State != tenant.JobCanceled || j.Reason != tenant.JobReasonEndedByRestore {
		e.Fatalf("the rebuild ended is %s, %q", j.State, j.Reason)
	}
	if ids, err := e.rs.EndRebuilds(e.ctx, at(200)); err != nil || len(ids) != 0 {
		e.Fatalf("run again EndRebuilds answered %v (%v)", ids, err)
	}
	e.ok("DropShadow", e.p.DropShadow(e.ctx, "leftrebuild1"))
	e.ok("CreateJob of a rebuild after", mk("leftrebuild3"))
}

// testChangeMarkRises guards tenant.ChangeMarks, which a restore relies on
// to refuse a copy older than the one a removal left: every committed write
// raises the mark, an unaudited one (a held file, as a reception writes)
// too, and a read leaves it where it was.
func testChangeMarkRises(e *xenv) {
	cm, ok := e.s.(tenant.ChangeMarks)
	if !ok {
		e.Fatal("the store does not implement tenant.ChangeMarks")
	}
	mark := func() int64 {
		m, err := cm.ChangeMark(e.ctx)
		e.ok("ChangeMark", err)
		return m
	}
	before := mark()
	if before < 0 {
		e.Fatalf("a new database's change mark is %d, below 0", before)
	}
	e.setupTwo()
	configured := mark()
	if configured <= before {
		e.Fatalf("configuring the tenant left the change mark at %d, from %d", configured, before)
	}
	f := tenant.QuarantinedFile{ID: e.id("q"), Reason: tenant.QuarantineWasDeleted, Receiver: "recv", Size: 10,
		SHA256: sum(70), SOPClassUID: "1.2.3", SOPInstanceUID: uidOf(3, 970), StudyUID: uidOf(1, 970), SeriesUID: uidOf(2, 970),
		TransferSyntaxUID: "1.2.840.10008.1.2.1", Incoming: "quarantine/m", ContentKept: true, Quarantined: at(300)}
	_, err := e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{f}, nil)
	e.ok("HoldFiles", err)
	held := mark()
	if held <= configured {
		e.Fatalf("holding a file, which writes no audit entry, left the change mark at %d, from %d", held, configured)
	}
	_, err = e.p.QuarantinedFile(e.ctx, f.ID)
	e.ok("QuarantinedFile", err)
	if m := mark(); m != held {
		e.Fatalf("a read moved the change mark from %d to %d", held, m)
	}
}
