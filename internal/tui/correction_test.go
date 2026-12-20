// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// commandShown is the command of the command line the screen on top shows in
// its hint line, whole: at 80 columns the line itself is cut.
func commandShown(r *rig) string {
	r.t.Helper()
	cm, ok := r.m.top().(commander)
	if !ok {
		r.t.Fatalf("the screen on top, %T, shows no command", r.m.top())
	}
	return cm.command(r.m.c)
}

// wantCommand fails the test unless the screen on top shows exactly the command.
func wantCommand(r *rig, want string) {
	r.t.Helper()
	if got := commandShown(r); got != want {
		r.t.Errorf("the command shown is %q, want %q", got, want)
	}
}

// correctionSetup is a tenant with a storage, a committed delete and a
// relabel still copying, and a finding.
func correctionSetup(f *fakeserver.Server) {
	addTenants(f, 1)
	correctionRows(f)
}

// correctionCatalogSetup is correctionSetup over a tenant with a catalog, so a
// target is picked from patients that exist.
func correctionCatalogSetup(f *fakeserver.Server) {
	catalogSetup(f)
	correctionRows(f)
}

// correctionRows gives the tenant its storage and its corrections.
func correctionRows(f *fakeserver.Server) {
	f.CreateStorage("t000", &v1.Storage{Name: "main"})
	f.AddCorrection("t000", &v1.Correction{Id: "cor_1", Kind: v1.CorrectionKind_CORRECTION_KIND_DELETE, State: v1.CorrectionState_CORRECTION_STATE_COMMITTED,
		Target: &v1.CorrectionTarget{PatientLabel: "pat-1"}, Reason: "consent withdrawn", Counts: &v1.CorrectionCounts{Instances: 4, Bytes: 4096},
		CreateTime: timestamp(-24), PurgeTime: timestamp(24 * 6),
		Dispositions:    []*v1.StorageDisposition{{Storage: "main", ObjectsRemoved: 4}, {Storage: "copy", ReplicaOf: "main", ObjectsUnknown: 4}},
		CopiesAbandoned: []string{"copy"}, OverrideRetention: true, OverrideReason: "consent withdrawn in writing"})
	f.AddCorrection("t000", &v1.Correction{Id: "cor_2", Kind: v1.CorrectionKind_CORRECTION_KIND_RELABEL, State: v1.CorrectionState_CORRECTION_STATE_COMMITTED,
		Target: &v1.CorrectionTarget{PatientLabel: "pat-2"}, ToLabel: "pat-3", Counts: &v1.CorrectionCounts{Instances: 2}, CreateTime: timestamp(-2)})
}

// TestCorrectionsListAndDetail guards the list and the detail of a
// correction: each storage's disposition, with the primary a replica is of,
// the copies a detach abandoned worded as unknown, and an override of
// retention with its reason.
func TestCorrectionsListAndDetail(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, correctionSetup)
		r.key("enter", "enter", "x")
		r.expect("Corrections of t000", "cor_1", "delete", "committed", "pat-1", "cor_2", "relabel")
		r.key("down", "enter")
		r.expect("Correction cor_1", "─ What it changes ")
		r.expectWhole("─ Storages ", "On main", "4 removed:", "On copy (replica of main)", "4 unknown", "Abandoned", "detached before")
		r.expectRow("Rule lifted", "consent withdrawn")
	})
}

// TestDeleteShowsItsPreviewAndNeedsTheTargetTyped guards a delete: the form
// asks what and why and answers with the preview, which says what would go and
// carries the token; then the target must be typed again; only then is the
// data deleted. An override of retention needs its reason.
func TestDeleteShowsItsPreviewAndNeedsTheTargetTyped(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, correctionCatalogSetup)
		r.key("enter", "enter", "x", "d")
		r.expect("Delete data in t000", "Nothing is deleted until you")
		wantCommand(r, "nopacs correction delete t000 PATIENT[/STUDY[/SERIES]] --reason TEXT --preview")
		deletes := r.calls("Delete")
		// A target picked from the catalog and no reason: refused before anything is sent.
		r.key("enter", "right", "enter")
		r.expect("pat-a/stu-1")
		wantCommand(r, "nopacs correction delete t000 pat-a/stu-1 --reason TEXT --preview")
		r.submit()
		r.expect("say why the data is deleted")
		// An override without its reason.
		r.put(lblReason, "wrong patient")
		r.pick(lblOverride, "yes")
		r.submit()
		r.expect("say why the retention rule is lifted")
		wantCommand(r, "nopacs correction delete t000 pat-a/stu-1 --reason TEXT --override-retention --override-reason TEXT --preview")
		if r.calls("Delete") != deletes {
			t.Fatalf("a preview was asked for with a form that was refused")
		}
		r.put(lblOverrideWhy, "consent withdrawn in writing")
		r.submit()
		r.expect("Delete pat-a/stu-1", "─ Delete ")
		r.expectWhole("─ Per storage ", "─ Confirm ", "overridden: consent withdrawn")
		r.expectRow("Removes", "1 patients, 1")
		r.expectRow("On main", "removed (directory)")
		r.expectRow("Retention", "overridden:")
		r.expectRow("Confirm token", "fake.pat-a/stu-1")
		wantCommand(r, "nopacs correction delete t000 pat-a/stu-1 --reason TEXT --override-retention --override-reason TEXT --preview")
		if got := r.calls("Delete"); got != deletes+1 {
			t.Fatalf("Delete was called %d times for the preview", got-deletes)
		}

		r.key("c")
		r.expect("Delete pat-a/stu-1", "This hides 1 instances from every read")
		wantCommand(r, "nopacs correction delete t000 pat-a/stu-1 --reason TEXT --override-retention --override-reason TEXT --yes")
		r.key("enter")
		r.expect("not done: type pat-a/stu-1 exactly")
		r.typeText("pat-a")
		r.key("enter")
		if r.calls("Delete") != deletes+1 {
			t.Fatalf("a delete was sent with the target half typed")
		}
		r.key("ctrl+u")
		r.typeText("pat-a/stu-1")
		r.key("enter")
		if r.calls("Delete") != deletes+2 {
			t.Fatalf("the delete was not sent")
		}
		r.expect("Corrections of t000", "deleted pat-a/stu-1: correction")
		if cs := r.fake.Corrections("t000"); len(cs) != 3 || !cs[2].GetOverrideRetention() || cs[2].GetOverrideReason() != "consent withdrawn in writing" {
			t.Errorf("the correction: %v", cs)
		}
	})
}

// TestDeleteTargetCanBeAnInstance guards that the one target picker walks down
// to an instance, which the command names by its flag.
func TestDeleteTargetCanBeAnInstance(t *testing.T) {
	r := newRig(t, 120, 40, correctionCatalogSetup)
	r.key("enter", "enter", "x", "d", "enter", "right", "right", "right")
	r.expect("Pick an instance of t000")
	r.key("enter")
	f := r.formOnTop()
	if got := strings.Split(f.valueOf(lblCorrTarget), "/"); len(got) != 4 || got[0] != "pat-a" || got[2] != "ser-1" {
		t.Fatalf("the target picked is %q, want patient/study/series/instance", f.valueOf(lblCorrTarget))
	}
	if got := commandShown(r); !strings.Contains(got, " --instance 1.2.3.") {
		t.Fatalf("the command shown, %q, does not name the instance", got)
	}
	r.put(lblReason, "bad frame")
	r.submit()
	req, _ := r.fake.LastRequest("/nopacs.v1.CorrectionService/Delete").(*v1.DeleteRequest)
	if req.GetTarget().GetInstanceId() == "" || req.GetTarget().GetSeriesLabel() != "ser-1" || !req.GetValidateOnly() {
		t.Fatalf("the preview asked for: %v", req)
	}
}

// TestRelabelShowsItsBeforeAndAfterAndReplaceNeedsTheFilePicked guards the other
// changes of data: a relabel shows the label before and after and what is
// under it, counted from the catalog, before anything is sent, then asks for
// the target typed again; a replace picks the held file from the quarantine,
// and asks for its id typed again; undo and purge ask for the correction's id; none
// sends anything with the word wrong, and every form shows its command.
func TestRelabelShowsItsBeforeAndAfterAndReplaceNeedsTheFilePicked(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		correctionCatalogSetup(f)
		f.AddQuarantined("t000", &v1.QuarantinedFile{Id: "q_41Ab", Reason: v1.QuarantineReason_QUARANTINE_REASON_NOT_DICOM,
			State: v1.QuarantineState_QUARANTINE_STATE_HELD, Receiver: "scanner1", SizeBytes: 4096, ContentKept: true, QuarantineTime: timestamp(-1)}, "")
	})
	r.key("enter", "enter", "x")

	// Relabel: picked, previewed, then the target typed again.
	r.key("l")
	r.expect("Relabel data in t000", "undo stops a relabel still copying")
	wantCommand(r, "nopacs correction relabel t000 PATIENT[/STUDY[/SERIES]] --label LABEL --reason TEXT")
	relabels := r.calls("Relabel")
	r.key("enter", "enter")
	r.put(lblNewLabel, "pat-z")
	r.put(lblReason, "wrong label")
	wantCommand(r, "nopacs correction relabel t000 pat-a --label pat-z --reason TEXT")
	r.submit()
	r.expect("Relabel pat-a as pat-z", "BEFORE", "AFTER", "pat-a", "pat-z", "counted by this program from the catalog")
	r.expectRow("Instances", "2")
	if r.calls("Relabel") != relabels {
		t.Fatalf("a relabel was sent by its preview")
	}
	r.key("c")
	r.expect("Relabel pat-a")
	r.typeText("pat-")
	r.key("enter")
	r.expect("not done: type pat-a exactly")
	if r.calls("Relabel") != relabels {
		t.Fatalf("a relabel was sent with the confirmation wrong")
	}
	r.typeText("a")
	r.key("enter")
	if r.calls("Relabel") != relabels+1 {
		t.Fatalf("the relabel was not sent")
	}
	r.expect("Corrections of t000", "relabel 01jd")

	// Replace: the file picked, its id typed again.
	r.key("m")
	r.expect("Replace an instance in t000")
	r.expect("Quarantined file", "q_41Ab")
	replaces := r.calls("Replace")
	wantCommand(r, "nopacs correction replace t000 q_41Ab --reason TEXT")
	r.put(lblReason, "corrected file sent again")
	r.put(lblTypeID, "q_41")
	r.submit()
	r.expect("not done: type q_41Ab again, exactly, to go ahead")
	if r.calls("Replace") != replaces {
		t.Fatalf("a replace was sent with the confirmation wrong")
	}
	r.typeText("Ab")
	r.key("enter")
	if r.calls("Replace") != replaces+1 {
		t.Fatalf("the replace was not sent")
	}

	// Undo and purge of the first correction: the id typed.
	r.key("down", "down")
	r.key("u")
	r.expect("Undo correction")
	wantCommand(r, "nopacs correction undo t000 cor_2 --reason TEXT")
	undos := r.calls("UndoCorrection")
	r.key("enter", "enter")
	r.expect("not done: type")
	r.key("up")
	r.typeText("nope")
	r.key("enter", "enter")
	if r.calls("UndoCorrection") != undos {
		t.Fatalf("an undo was sent with the id wrong")
	}
	r.key("esc", "p")
	r.expect("Purge correction", "Once a purge has started nothing is undone")
	wantCommand(r, "nopacs correction purge t000 cor_2 --yes")
	purges := r.calls("PurgeCorrection")
	r.key("enter")
	r.expect("not done: type")
	if r.calls("PurgeCorrection") != purges {
		t.Fatalf("a purge was sent with no id typed")
	}
}

// TestFindingsAreListedAndScrubAndRebuildAskFirst guards the maintenance
// screen: the findings that hold, a scrub that only reads, and a rebuild that
// replaces the catalog only after the tenant's name is typed.
func TestFindingsAreListedAndScrubAndRebuildAskFirst(t *testing.T) {
	r := newRig(t, 120, 30, func(f *fakeserver.Server) {
		correctionSetup(f)
		f.AddScrubFinding("t000", &v1.ScrubFinding{Id: "fnd_9", Kind: v1.ScrubFindingKind_SCRUB_FINDING_KIND_ORPHAN, Storage: "main", Key: "k", FindTime: timestamp(-1)})
		f.AddScrubFinding("t000", &v1.ScrubFinding{Id: "fnd_8", Kind: v1.ScrubFindingKind_SCRUB_FINDING_KIND_MANIFEST_DAMAGED, Storage: "main", PatientLabel: "pat-1",
			StudyLabel: "stu-1", SeriesLabel: "ser-1", ExpectedSize: proto.Int64(5), FindTime: timestamp(-2)})
	})
	r.key("enter", "enter", "f")
	r.expect("Scrub findings of t000", "fnd_9", "orphan", "fnd_8", "manifest-damaged")
	r.key("enter")
	r.expect("Finding fnd_9")
	r.expectRow("Kind", "orphan")
	r.key("esc")

	r.key("s")
	r.expect("Scrub t000", "A scrub only reads")
	r.expect("every storage", "scrub all of the tenant")
	r.expect("nopacs job scrub t000")
	r.key("enter", "enter", "enter")
	r.expect("Job job_1", "scrub job job_1 queued", "findings it records go to the findings list", "Scrubs", "mismatch")
	r.key("esc")
	if sj := r.fake.Job("t000", "job_1").GetScrub(); sj == nil || sj.GetStorage() != "" {
		t.Errorf("the scrub job: %v", r.fake.Job("t000", "job_1"))
	}

	// A replace of the catalog needs the tenant's name; a compare does not.
	r.key("b")
	r.expect("Rebuild the catalog of t000", "replace swaps the catalog in use")
	rebuilds := r.calls("CreateJob")
	r.key("right")
	r.focus("Type the name")
	r.key("enter")
	r.expect("not done: type t000 exactly")
	r.typeText("t000")
	r.focus("From storage")
	r.typeText("main")
	r.key("enter")
	r.focus("Type the name")
	r.key("enter")
	if r.calls("CreateJob") != rebuilds {
		t.Fatalf("a replace was sent with a stray storage and the name typed")
	}
	r.expect("a replace builds from every storage")
	r.focus("From storage")
	r.key("left")
	r.focus("Type the name")
	r.key("enter")
	if r.calls("CreateJob") != rebuilds+1 {
		t.Fatalf("the replace was not sent")
	}
	r.expect("Job job_2", "rebuild job job_2 queued", "replace swaps the catalog", "tallies count what changed")
}

// TestProfilesRoutesAndTheSealVerify guards the read screens: a tenant's
// profiles, a receiver's routes in order, and the verification of an audit
// log, which says whether it is intact and, when it is not, what was found.
func TestProfilesRoutesAndTheSealVerify(t *testing.T) {
	r := newRig(t, 120, 30, func(f *fakeserver.Server) {
		addTenants(f, 1)
		f.CreateStorage("t000", &v1.Storage{Name: "main"})
		f.CreateReceiver("t000", &v1.Receiver{Name: "scanner1", Storage: "main", Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{AeTitle: "ARCHIVE", Port: 11112}}})
	})
	if _, err := r.m.c.client.Routes.CreateRuleSet(context.Background(), &v1.CreateRuleSetRequest{Tenant: "t000", Receiver: "scanner1", Activate: true,
		RuleSet: &v1.RuleSet{ArchiveRules: []*v1.ArchiveRule{{Name: "lab-a", Storage: "main"}, {Name: "lab-b", Storage: "main"}}}}); err != nil {
		t.Fatalf("making a rule set: %v", err)
	}
	if _, err := r.m.c.client.Profiles.CreateProfileVersion(context.Background(), &v1.CreateProfileVersionRequest{Tenant: "t000", Name: "research",
		Document: &v1.ProfileDocument{Bases: []string{"annex-e/basic:2026d"}}}); err != nil {
		t.Fatalf("making a profile: %v", err)
	}
	r.key("enter", "enter", "p")
	r.expect("Profiles of t000", "research", "1")
	r.key("enter")
	r.expect("Profile research of t000", "VERSION", "IN FORCE", "nowhere")
	r.key("esc", "esc", "r", "enter", "r")
	r.expect("Routes of scanner1", "lab-a", "lab-b", "every study")
	r.key("esc", "esc", "esc", "v")
	r.expect("Audit seal of tenant t000")
	r.expectRow("Status", "● verified")
	r.expectRow("Last checkpoint", "")
	r.key("esc")

	r.fake.SetVerifyAnswer(&v1.VerifyAuditResponse{Intact: false, EntriesChecked: 10, Problems: []*v1.AuditVerifyProblem{{Kind: v1.AuditVerifyProblemKind_AUDIT_VERIFY_PROBLEM_KIND_CHAIN_BROKEN, Seq: 7, Detail: "the entry's chain does not match"}}}, 0)
	r.key("v")
	r.expect("Audit seal of tenant t000", "─ Problems ")
	r.expectRow("Status", "● NOT intact: 1 problem")
	r.expectRow("Problem", "")
	r.expectWhole("at seq 7", "the entry's chain does not match")
}
