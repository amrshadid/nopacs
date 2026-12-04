// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestPreviewWarnsOfWhatTheCheckWouldRefuse guards the warning of an edit's
// preview: an attribute the tenant's profile takes out, and a value that
// would put an identifier back, are named in the preview's warnings before
// anything is written, and nothing is recorded; an attribute the profile
// keeps carries none. A warning names the attribute and the profile, never
// the value the edit sets.
func TestPreviewWarnsOfWhatTheCheckWouldRefuse(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles[:7]...)
	e := r.editEngine()
	s := r.seriesWith(2)
	objs := r.objects()
	warned := func(changes ...EditChange) []string {
		t.Helper()
		p, err := e.PreviewEdit(r.ctx, EditPreviewRequest{Target: seriesTarget(s), Changes: changes})
		if err != nil {
			t.Fatal(err)
		}
		return p.Warnings
	}
	got := warned(EditChange{Tag: 0x00080080, Value: "General Hospital"})
	if len(got) != 1 || !strings.Contains(got[0], "InstitutionName (0008,0080) out (") || strings.Contains(got[0], "General Hospital") ||
		!strings.Contains(got[0], `rule "e1-00080080", from the base annex-e/basic:2026d`) {
		t.Errorf("the preview of a value the profile removes warned %q", got)
	}
	got = warned(setDescription("Scout 98890234"))
	if len(got) != 1 || !strings.Contains(got[0], "the de-identification check holds the edited file (residual_value") || strings.Contains(got[0], "98890234") {
		t.Errorf("the preview of a value that puts the Patient ID back warned %q", got)
	}
	// Body Part Examined is an attribute the basic profile of PS3.15 Annex E keeps.
	if got := warned(EditChange{Tag: 0x00180015, Value: "HEAD"}); len(got) != 0 {
		t.Errorf("the preview of Body Part Examined warned %q", got)
	}
	if got := warned(setDescription("T1 axial")); len(got) != 0 {
		t.Errorf("the preview of an attribute the profile keeps warned %q", got)
	}
	r.wantUnchanged(objs, r.objects(), "meta/.corrections/")
}

// failingJudge is an edit judge whose trial fails the way a read or a bound
// does: with an error of its own, which names a value.
type failingJudge struct{}

// JudgeEdit fails with a message that holds a value of the file.
func (failingJudge) JudgeEdit(context.Context, EditedFile) error {
	return errors.New("the trial stopped at Patient Name Doe^Peter")
}

// TestAnEditWithoutAJudgeWarnsOfNothing guards a preview made where no
// de-identification check is wired: it answers no warning and does not
// reach for the check.
func TestAnEditWithoutAJudgeWarnsOfNothing(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles[:7]...)
	e := r.engineWith(nil)
	p, err := e.PreviewEdit(r.ctx, EditPreviewRequest{Target: seriesTarget(r.seriesWith(2)), Changes: []EditChange{{Tag: 0x00080080, Value: "General Hospital"}}})
	if err != nil || len(p.Warnings) != 0 {
		t.Errorf("a preview without a judge: %v, warnings %q", err, p.Warnings)
	}
}

// TestAnEditStoppedByATrialErrorKeepsOnlyTheGenericReason guards the state
// reason of an edit the check could not judge for a reason of its own (an
// error of the trial, not a refusal): the abandoned edit says only that the
// check refused, never the error's text, which can name a value; and the
// preview of the same edit warns of nothing.
func TestAnEditStoppedByATrialErrorKeepsOnlyTheGenericReason(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles[:7]...)
	e := r.engineWith(func(c *Config) { c.Judge = failingJudge{} })
	s := r.seriesWith(2)
	p, err := e.PreviewEdit(r.ctx, EditPreviewRequest{Target: seriesTarget(s), Changes: []EditChange{setDescription("T1 axial")}})
	if err != nil || len(p.Warnings) != 0 {
		t.Fatalf("the preview of an edit the trial cannot judge: %v, warnings %q", err, p.Warnings)
	}
	c, err := r.editNow(e, seriesTarget(s), setDescription("T1 axial"))
	if err == nil || c.State != record.StateAbandoned || c.StateReason != reasonRefused {
		t.Fatalf("the edit is %s (%q, %v), want abandoned with exactly %q", c.State, c.StateReason, err, reasonRefused)
	}
}

// receiverJudge is an edit judge whose profile depends on the instance's
// receiver, as ProfileJudge's does for instances of no version of their
// own: it refuses what comes through the receiver "strict" and passes the
// rest, and counts the instances it judged.
type receiverJudge struct {
	judged *[]string
	err    error
}

// EditProfile gives each receiver a version of its own.
func (receiverJudge) EditProfile(_ context.Context, t tenant.EditTarget) (tenant.ProfileRef, error) {
	return tenant.ProfileRef{Name: "for-" + t.Receiver, Version: 1}, nil
}

// JudgeEdit refuses an instance of the receiver "strict" with err, or with a
// refusal naming the profile when err is nil.
func (j receiverJudge) JudgeEdit(_ context.Context, f EditedFile) error {
	*j.judged = append(*j.judged, f.Target.Receiver)
	if f.Target.Receiver != "strict" {
		return nil
	}
	if j.err != nil {
		return j.err
	}
	return refusal("the tenant's profile for-strict takes an attribute out")
}

// previewTargets returns the targets of a series of two instances, none of
// them with a profile version of its own, the first through the receiver
// "lenient" and the second through "strict".
func previewTargets(t *testing.T, r *rig) []tenant.EditTarget {
	t.Helper()
	targets, err := r.p.(tenant.Edits).EditTargets(r.ctx, seriesTarget(r.seriesWith(2)), 10)
	if err != nil || len(targets) < 2 {
		t.Fatalf("targets: %d, %v", len(targets), err)
	}
	targets = targets[:2]
	for i, name := range []string{"lenient", "strict"} {
		targets[i].Profile, targets[i].Receiver = tenant.ProfileRef{}, name
	}
	return targets
}

// TestPreviewJudgesEachResolvedProfile guards the preview's choice of
// instances to judge: instances of no profile version of their own that come
// through receivers with different profiles are each judged by the profile
// they resolve to, not all taken for one because their own version is the
// same zero ref; the second instance's refusal is warned of.
func TestPreviewJudgesEachResolvedProfile(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles[:7]...)
	var judged []string
	e := r.engineWith(func(c *Config) { c.Judge = receiverJudge{judged: &judged} })
	got := e.editWarnings(r.ctx, previewTargets(t, r), []EditChange{setDescription("T1 axial")})
	if len(judged) != 2 || len(got) != 1 || !strings.Contains(got[0], "for-strict") {
		t.Errorf("judged %q, warned %q; want both receivers judged and the strict profile's warning", judged, got)
	}
}

// TestPreviewWarnsWhenTheProfileCannotJudge guards the preview of an edit the
// judge refuses for no attribute (a profile version that cannot be run): the
// edit is refused, so the preview warns, in a fixed sentence that carries
// neither a value nor the error's own text.
func TestPreviewWarnsWhenTheProfileCannotJudge(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles[:7]...)
	var judged []string
	e := r.engineWith(func(c *Config) {
		c.Judge = receiverJudge{judged: &judged, err: fault.New(fault.Precondition, "the profile version for-strict@1 that judges the instance cannot be run, Doe^Peter")}
	})
	got := e.editWarnings(r.ctx, previewTargets(t, r), []EditChange{setDescription("T1 axial")})
	if len(got) != 1 || got[0] != warnCannotJudge {
		t.Errorf("the preview of an edit the profile cannot judge warned %q, want only %q", got, warnCannotJudge)
	}
}
