// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// wantMovedIdentity fails the test unless every series the move moved holds
// the destination's Patient ID, by its metadata and, when pydicom is named,
// by the files themselves (the current revision of each instance).
func (r *rig) wantMovedIdentity(t *testing.T, e *Engine, id string) {
	t.Helper()
	seriesList, err := r.p.CorrectionSeries(r.ctx, id)
	if err != nil || len(seriesList) == 0 {
		t.Fatalf("the move's series = %d, %v", len(seriesList), err)
	}
	var files []string
	for _, s := range seriesList {
		got, err := e.identityOf(r.ctx, s.Storage, s.NewPath)
		if err != nil || got.id != ctPatientID {
			t.Fatalf("study %s series %s holds the identity %+v (%v), want Patient ID %s", s.NewPath.Study, s.NewPath.Series, got, err, ctPatientID)
		}
		for _, in := range r.held(s.NewPath) {
			files = append(files, pathUnder(r.root, in.Key))
		}
	}
	for _, v := range pydicomValues(t, "PatientID", files...) {
		if v != ctPatientID {
			t.Fatalf("pydicom reads a moved file's Patient ID as %q, want %s", v, ctPatientID)
		}
	}
}

// mergeRig archives two studies of one patient and another patient, and
// merges the first under the second without making the identity rewrite.
func (r *rig) mergeRig(e *Engine) (tenant.Correction, moveRig) {
	r.t.Helper()
	m := r.archiveForMove()
	c, err := r.moveNow(e, tenant.CorrectionTarget{Patient: m.from}, m.to, true)
	if err != nil || c.State != record.StateCommitted || !c.RewriteIdentity {
		r.t.Fatalf("the merge = %+v, %v", c, err)
	}
	return c, m
}

// TestMoveRewriteAfterPartialRewrite guards a merge of two studies whose
// identity rewrite stopped after the first study's edit: the next pass
// decides per study, so the second is rewritten too, and the rewrite is
// recorded made only then. Deciding from the first study alone left the
// second with the source's Patient ID.
func TestMoveRewriteAfterPartialRewrite(t *testing.T) {
	r := newRig(t, false)
	e := r.editEngine()
	c, _ := r.mergeRig(e)
	seriesList, err := r.p.CorrectionSeries(r.ctx, c.ID)
	if err != nil || len(seriesList) < 2 {
		t.Fatalf("the merge moved %d series, %v", len(seriesList), err)
	}
	dest, err := e.destinationIdentity(r.ctx, c.ToLabel, seriesList)
	if err != nil {
		t.Fatal(err)
	}
	changes := []EditChange{{Tag: tagPatientID, Value: dest.id}, {Tag: tagIssuer, Remove: true}}
	// A stop after the first study's edit committed.
	if _, err := e.editIdentity(r.ctx, c, tenant.CorrectionTarget{Patient: c.ToLabel, Study: seriesList[0].NewPath.Study}, changes); err != nil {
		t.Fatal(err)
	}
	if !r.state(c.ID).RewriteIdentity {
		t.Fatal("the rewrite is recorded made after one of two studies")
	}
	edits, err := e.RewriteIdentity(r.ctx, c.ID)
	if err != nil || len(edits) != 1 {
		t.Fatalf("the rewrite after the stop made %d edits, %v; want the one study left", len(edits), err)
	}
	if r.state(c.ID).RewriteIdentity {
		t.Fatal("every study holds the identity and the rewrite is still owed")
	}
	r.wantMovedIdentity(t, e, c.ID)
}

// TestMoveRewriteOwedAfterUnavailable guards that an edit of a study that
// stops unavailable after it was prepared leaves the rewrite owed, and that
// the next pass (the start's Recover that abandons the prepared edit, then
// the pass's RewriteOwed) finishes it.
func TestMoveRewriteOwedAfterUnavailable(t *testing.T) {
	r := newRig(t, false)
	e := r.editEngine()
	c, _ := r.mergeRig(e)
	stopped := r.editEngine()
	stopped.SetCrashAt(func(step string) error {
		if step == "object" {
			return fault.New(fault.Unavailable, "storage does not answer")
		}
		return nil
	})
	if _, err := stopped.RewriteIdentity(r.ctx, c.ID); fault.KindOf(err) != fault.Unavailable {
		t.Fatalf("the rewrite with a storage that stops = %v, want unavailable", err)
	}
	if !r.state(c.ID).RewriteIdentity {
		t.Fatal("the rewrite is recorded made though its edit stopped unavailable")
	}
	next := r.editEngine()
	if err := next.Recover(r.ctx); err != nil {
		t.Fatal(err)
	}
	if err := next.RewriteOwed(r.ctx); err != nil {
		t.Fatal(err)
	}
	if r.state(c.ID).RewriteIdentity {
		t.Fatal("the next pass left the rewrite owed")
	}
	r.wantMovedIdentity(t, next, c.ID)
}

// TestMoveRewriteOwedUnderAHold guards that a hold placed on the
// destination after the move was published leaves the identity rewrite
// owed, with no edit recorded, and that the pass finishes it once the hold
// is released.
func TestMoveRewriteOwedUnderAHold(t *testing.T) {
	r := newRig(t, false)
	e := r.editEngine()
	c, m := r.mergeRig(e)
	id, err := tenant.NewCorrectionID(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.p.PlaceHold(r.ctx, tenant.HoldPlace{ID: id, Target: tenant.HoldTarget{Patient: m.to}, Reason: "audit",
		Written: []string{"main"}, Now: time.Now()}, r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.RewriteIdentity(r.ctx, c.ID); !errors.Is(err, tenant.ErrHeld) {
		t.Fatalf("the rewrite under a hold = %v, want HELD", err)
	}
	if err := e.RewriteOwed(r.ctx); !errors.Is(err, tenant.ErrHeld) {
		t.Fatalf("the pass under a hold = %v, want HELD", err)
	}
	if !r.state(c.ID).RewriteIdentity {
		t.Fatal("the rewrite is recorded made under a hold")
	}
	if list, _, err := r.p.ListCorrections(r.ctx, tenant.CorrectionFilter{Kinds: []record.Kind{record.KindEdit}}, pageAll); err != nil || len(list) != 0 {
		t.Fatalf("the edits under a hold are %+v, %v; want none", list, err)
	}
	if _, err := r.p.ReleaseHold(r.ctx, tenant.HoldRelease{ID: id, Reason: "settled", Now: time.Now()}, r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	if err := e.RewriteOwed(r.ctx); err != nil {
		t.Fatal(err)
	}
	if r.state(c.ID).RewriteIdentity {
		t.Fatal("the pass left the rewrite owed after the hold was released")
	}
	r.wantMovedIdentity(t, e, c.ID)
}

// refusingJudge refuses every edit, as the profile's hold or the check
// after does a rewritten file it would not keep.
type refusingJudge struct{}

// JudgeEdit implements EditJudge.
func (refusingJudge) JudgeEdit(context.Context, EditedFile) error {
	return fault.New(fault.Precondition, "the check after refuses the new revision")
}

// TestMoveRewriteRefusedForGoodIsRecorded guards that a rewrite whose edits
// the check after refuses is not silently marked made: the move records the
// refusal with its fixed reason (which show and GetCorrection answer), the
// rewrite is owed no more, the pass tries nothing again, and the moved
// instances keep the identity they had.
func TestMoveRewriteRefusedForGoodIsRecorded(t *testing.T) {
	r := newRig(t, false)
	c, _ := r.mergeRig(r.editEngine())
	e := r.engineWith(func(cfg *Config) { cfg.Judge = refusingJudge{} })
	if _, err := e.RewriteIdentity(r.ctx, c.ID); err != nil {
		t.Fatalf("the refused rewrite answered %v; a refusal for good is recorded, not an error", err)
	}
	got := r.state(c.ID)
	if got.RewriteIdentity || got.IdentityRefused != tenant.IdentityRefusedProfile {
		t.Fatalf("the move after a refusal is owed %v, refused for %q; want not owed, refused for %q", got.RewriteIdentity,
			got.IdentityRefused, tenant.IdentityRefusedProfile)
	}
	edits := func() int {
		list, _, err := r.p.ListCorrections(r.ctx, tenant.CorrectionFilter{Kinds: []record.Kind{record.KindEdit}}, pageAll)
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	before := edits()
	if before == 0 {
		t.Fatal("no edit was tried")
	}
	if err := e.RewriteOwed(r.ctx); err != nil || edits() != before {
		t.Fatalf("the pass after a refusal made %d more edits, %v; want none", edits()-before, err)
	}
	seriesList, err := r.p.CorrectionSeries(r.ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := e.identityOf(r.ctx, seriesList[0].Storage, seriesList[0].NewPath); err != nil || id.id == ctPatientID {
		t.Fatalf("a refused rewrite changed the identity to %+v, %v", id, err)
	}
}

// studyRefusingJudge refuses, as the check after does, the edits of the
// instances of one study and judges no others.
type studyRefusingJudge struct{ study string }

// JudgeEdit implements EditJudge.
func (j studyRefusingJudge) JudgeEdit(_ context.Context, f EditedFile) error {
	if f.Target.Path.Study == j.study {
		return fault.New(fault.Precondition, "the check after refuses the new revision")
	}
	return nil
}

// TestMoveRewriteDoesNotRetryASettledStudy guards the passes that run
// while a merge's identity rewrite stays owed (a hold on one study): the
// study whose edit was refused for good is settled by that edit, so it is
// edited once, not again at every pass. Once the hold is released the other
// study is rewritten and the refusal is recorded.
func TestMoveRewriteDoesNotRetryASettledStudy(t *testing.T) {
	r := newRig(t, false)
	c, m := r.mergeRig(r.editEngine())
	seriesList, err := r.p.CorrectionSeries(r.ctx, c.ID)
	if err != nil || len(seriesList) < 2 {
		t.Fatalf("the merge moved %d series, %v", len(seriesList), err)
	}
	refused, held := seriesList[0].NewPath.Study, seriesList[len(seriesList)-1].NewPath.Study
	if refused == held {
		t.Fatalf("the merge moved one study, %s", refused)
	}
	e := r.engineWith(func(cfg *Config) { cfg.Judge = studyRefusingJudge{study: refused} })
	id, err := tenant.NewCorrectionID(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.p.PlaceHold(r.ctx, tenant.HoldPlace{ID: id, Target: tenant.HoldTarget{Patient: m.to, Study: held}, Reason: "audit",
		Written: []string{"main"}, Now: time.Now()}, r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if err := e.RewriteOwed(r.ctx); !errors.Is(err, tenant.ErrHeld) {
			t.Fatalf("pass %d under a hold = %v, want HELD", i+1, err)
		}
	}
	list, _, err := r.p.ListCorrections(r.ctx, tenant.CorrectionFilter{Kinds: []record.Kind{record.KindEdit}}, pageAll)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, ed := range list {
		if ed.Target.Study == refused {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d passes made %d edits of the refused study, want exactly one", 4, n)
	}
	if got := r.state(c.ID); !got.RewriteIdentity || got.IdentityRefused != "" {
		t.Fatalf("under a hold the move is owed %v, refused for %q; want owed, nothing recorded", got.RewriteIdentity, got.IdentityRefused)
	}
	if _, err := r.p.ReleaseHold(r.ctx, tenant.HoldRelease{ID: id, Reason: "settled", Now: time.Now()}, r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	if err := e.RewriteOwed(r.ctx); err != nil {
		t.Fatal(err)
	}
	got := r.state(c.ID)
	if got.RewriteIdentity || got.IdentityRefused != tenant.IdentityRefusedProfile {
		t.Fatalf("after the release the move is owed %v, refused for %q; want not owed, refused for %q", got.RewriteIdentity,
			got.IdentityRefused, tenant.IdentityRefusedProfile)
	}
	for _, s := range seriesList {
		id, err := e.identityOf(r.ctx, s.Storage, s.NewPath)
		if err != nil {
			t.Fatal(err)
		}
		if (id.id == ctPatientID) != (s.NewPath.Study == held) {
			t.Fatalf("study %s holds the Patient ID %q after the rewrite; the other study's is %s", s.NewPath.Study, id.id, ctPatientID)
		}
	}
}

// TestStudyTooLargeCountsASeriesOnce guards the size a move's identity
// rewrite checks before it edits a study: more instances than one edit
// changes is refused for good, a series held on two storages counts once, and
// another study's series do not count.
func TestStudyTooLargeCountsASeriesOnce(t *testing.T) {
	half := int64(tenant.MaxEditInstances/2 + 1)
	seriesList := []tenant.CorrectionSeries{
		{NewPath: label.Path{Patient: "s", Study: "a", Series: "1"}, SeriesUID: "1", Instances: half},
		{NewPath: label.Path{Patient: "s", Study: "a", Series: "1"}, SeriesUID: "1", Instances: half, Storage: "replica"},
		{NewPath: label.Path{Patient: "s", Study: "b", Series: "2"}, SeriesUID: "2", Instances: half},
	}
	if unitTooLarge(seriesList, "a", "", tenant.MaxEditInstances) {
		t.Fatal("a series held twice was counted twice")
	}
	seriesList = append(seriesList, tenant.CorrectionSeries{NewPath: label.Path{Patient: "s", Study: "a", Series: "3"}, SeriesUID: "3", Instances: half})
	if !unitTooLarge(seriesList, "a", "", tenant.MaxEditInstances) {
		t.Fatal("a study of more instances than one edit changes was not refused")
	}
	if unitTooLarge(seriesList, "a", "3", tenant.MaxEditInstances) {
		t.Fatal("one series of a large study was counted with its siblings")
	}
	if unitTooLarge(seriesList, "b", "", tenant.MaxEditInstances) {
		t.Fatal("another study's series were counted")
	}
}
