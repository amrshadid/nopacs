package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// wantRelabeled fails unless RelabeledTo answers p moved to want by the
// relabel id, or, with id empty, not moved.
func (e *cenv) wantRelabeled(what string, p label.Path, id string, want label.Path) {
	e.Helper()
	got, ok, err := e.p.RelabeledTo(e.ctx, p)
	e.ok("RelabeledTo "+what, err)
	switch {
	case id == "" && ok:
		e.Fatalf("%s: RelabeledTo answers %+v, want nothing moved", what, got)
	case id != "" && (!ok || got.Correction != id || got.To != want):
		e.Fatalf("%s: RelabeledTo answers %+v (%v), want %+v by %s", what, got, ok, want, id)
	}
}

// purgeNow purges a committed correction at second s, so the next one on
// its target may be prepared.
func (e *cenv) purgeNow(id string, s int) {
	e.Helper()
	_, err := e.p.StartPurge(e.ctx, id, at(s), &master.AuditEntry{ID: e.id("a"), Time: at(s), Method: "PurgeCorrection",
		Outcome: master.OutcomeDone}, nil)
	e.ok("StartPurge", err)
	_, err = e.p.FinishPurge(e.ctx, tenant.PurgeFinish{ID: id, Now: at(s + 1)})
	e.ok("FinishPurge", err)
}

// testRelabeledToChains guards the chains an older relabel starts: a
// study relabeled, then its patient, is found by its first labels under
// both new ones (the patient's relabel, the newest that moved them, leads
// nowhere alone); and a patient label given up twice (relabeled, new data
// arrived under it, relabeled again) points a study of the first data to
// the first relabel's patient and one of the second data, like the patient
// label itself, to the second's.
func testRelabeledToChains(e *cenv) {
	e.setupTwo()
	s, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, "stu-9", 500)
	e.ok("PrepareCorrection of a study's relabel", err)
	e.commit(s.ID, 501, nil)
	e.purgeNow(s.ID, 502)
	c, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-02", 600)
	e.ok("PrepareCorrection of the patient's relabel", err)
	e.commit(c.ID, 601, nil)
	e.wantRelabeled("a study relabeled before its patient", label.Path{Patient: "pat-01", Study: "stu-1"}, c.ID,
		label.Path{Patient: "pat-02", Study: "stu-9"})
	e.wantRelabeled("the patient's other study", label.Path{Patient: "pat-01", Study: "stu-2"}, c.ID,
		label.Path{Patient: "pat-02", Study: "stu-2"})
	e.purgeNow(c.ID, 602)

	// New data under the label given up, relabeled in turn.
	e.finish(e.archive("recv", 3, 1, 1, 20000, at(700), "stu-3"))
	again, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-03", 800)
	e.ok("PrepareCorrection of the label's second relabel", err)
	e.commit(again.ID, 801, nil)
	e.wantRelabeled("the patient label given up twice", label.Path{Patient: "pat-01"}, again.ID, label.Path{Patient: "pat-03"})
	e.wantRelabeled("a study of the second data", label.Path{Patient: "pat-01", Study: "stu-3"}, again.ID,
		label.Path{Patient: "pat-03", Study: "stu-3"})
	e.wantRelabeled("a study of the first data", label.Path{Patient: "pat-01", Study: "stu-2"}, c.ID,
		label.Path{Patient: "pat-02", Study: "stu-2"})
	got, ok, err := e.p.RelabeledTo(e.ctx, label.Path{Patient: "pat-01", Study: "stu-404"})
	e.ok("RelabeledTo of a study no chain holds", err)
	if ok || got != (tenant.Relabeled{}) {
		e.Fatalf("a study no chain holds answers %+v (%v), want the zero answer", got, ok)
	}
}

// testRelabeledTo guards where old labels point: nothing while a relabel
// is only prepared; once committed, a patient, a study and a series under
// the old patient label point to the new labels, at the depth asked, while
// the old label in another case, a label never relabeled and a malformed
// one do not; a study relabeled after its patient is followed through
// both relabels, named by the last; and once a delete hides the data, the
// old label points nowhere.
func testRelabeledTo(e *cenv) {
	e.setupTwo()
	old := label.Path{Patient: "pat-01"}
	e.wantRelabeled("before any relabel", old, "", label.Path{})
	c, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-02", 500)
	e.ok("PrepareCorrection of a relabel", err)
	e.wantRelabeled("while the relabel is prepared", old, "", label.Path{})
	seriesList, err := e.p.CorrectionSeries(e.ctx, c.ID)
	e.ok("CorrectionSeries", err)
	e.commit(c.ID, 600, nil)
	e.wantRelabeled("a patient", old, c.ID, label.Path{Patient: "pat-02"})
	e.wantRelabeled("a study", label.Path{Patient: "pat-01", Study: "stu-1"}, c.ID, label.Path{Patient: "pat-02", Study: "stu-1"})
	e.wantRelabeled("a series", seriesList[0].Path, c.ID, seriesList[0].NewPath)
	e.wantRelabeled("the old label in another case", label.Path{Patient: "PAT-01"}, "", label.Path{})
	e.wantRelabeled("a label never relabeled", label.Path{Patient: "pat-77"}, "", label.Path{})
	e.wantRelabeled("a study the patient never had", label.Path{Patient: "pat-01", Study: "stu-404"}, "", label.Path{})
	_, _, err = e.p.RelabeledTo(e.ctx, label.Path{Patient: "pat-01", Series: "x"})
	e.wantKind("RelabeledTo of a series with no study", err, fault.Invalid)
	_, _, err = e.p.RelabeledTo(e.ctx, label.Path{Patient: "../x"})
	e.wantKind("RelabeledTo of a malformed label", err, fault.Invalid)

	e.purgeNow(c.ID, 700)
	s, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-02", Study: "stu-1"}, "stu-9", 800)
	e.ok("PrepareCorrection of a study's relabel", err)
	e.commit(s.ID, 801, nil)
	e.wantRelabeled("a study through two relabels", label.Path{Patient: "pat-01", Study: "stu-1"}, s.ID,
		label.Path{Patient: "pat-02", Study: "stu-9"})
	e.wantRelabeled("the study's own old labels", label.Path{Patient: "pat-02", Study: "stu-1"}, s.ID,
		label.Path{Patient: "pat-02", Study: "stu-9"})
	e.wantRelabeled("the patient after its study's relabel", old, c.ID, label.Path{Patient: "pat-02"})

	e.purgeNow(s.ID, 900)
	d := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-02"}, 1000)
	e.commit(d.ID, 1002, nil)
	e.wantRelabeled("a patient deleted since", old, "", label.Path{})
}
