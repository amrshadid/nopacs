// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// replicaSetup is a tenant t000 with a primary "main", its replica "copy" and
// two scrub findings on main.
func replicaSetup(f *fakeserver.Server) {
	addTenants(f, 1)
	f.CreateStorage("t000", &v1.Storage{Name: "main"})
	f.CreateStorage("t000", &v1.Storage{Name: "copy", ReplicaOf: "main"})
	f.CreateStorage("t000", &v1.Storage{Name: "spare"})
	f.SetReplicaLag("t000", &v1.ReplicaStatus{Replica: "copy", SeriesInStep: 12, SeriesPending: 3, SeriesDamaged: 1, Lag: durationpb.New(2 * time.Hour)})
	f.AddScrubFinding("t000", &v1.ScrubFinding{Id: "fnd_1", Kind: v1.ScrubFindingKind_SCRUB_FINDING_KIND_DAMAGED, Storage: "main", PatientLabel: "pat-1",
		StudyLabel: "stu-1", SeriesLabel: "ser-1", InstanceId: "i-1", ExpectedSize: proto.Int64(10), FindTime: timestamp(-3)})
	f.AddScrubFinding("t000", &v1.ScrubFinding{Id: "fnd_2", Kind: v1.ScrubFindingKind_SCRUB_FINDING_KIND_MISSING, Storage: "main", PatientLabel: "pat-2",
		StudyLabel: "stu-1", SeriesLabel: "ser-1", InstanceId: "i-2", ExpectedSize: proto.Int64(10), FindTime: timestamp(-2)})
}

// openReplicas opens the replicas of the first tenant.
func openReplicas(r *rig) {
	r.key("enter", "enter", "b")
	r.expect("Replicas of t000")
}

// TestReplicaListAttachDetach guards the replica screens: the list shows how
// far each replica is, attach asks for the storage and its primary, and detach
// asks for the replica's name to be typed, and for a reason when it abandons
// the purges that count the replica (which cannot be undone).
func TestReplicaListAttachDetach(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, replicaSetup)
		openReplicas(r)
		r.expect("copy", "main", "online", "12", "2h")

		// Attach: both names are needed before anything is sent.
		r.key("a")
		r.expect("Attach a replica to t000", "no archived file")
		attaches := r.calls("AttachReplica")
		r.submit()
		r.expect("name the storage and its primary")
		r.focus("Storage")
		r.typeText("spare")
		r.key("enter")
		r.focus("Primary")
		r.typeText("main")
		r.key("enter")
		r.submit()
		r.expect("Attach spare as a replica of main", "What will be copied")
		if r.calls("AttachReplica") != attaches {
			t.Fatalf("the attach was sent before the summary was confirmed")
		}
		r.key("s")
		if r.calls("AttachReplica") != attaches+1 {
			t.Fatalf("the attach was not sent")
		}
		r.expect("Replicas of t000", "spare", "storage spare is a replica of main; copy job job_1 queued")

		// Detach spare: nothing without the name; abandoning needs a reason.
		r.key("down", "d")
		r.expect("Detach replica spare", "No file is deleted")
		detaches := r.calls("DetachReplica")
		r.key("enter", "enter", "enter")
		r.expect("not done: type spare exactly")
		r.key("up", "up")
		r.typeText("spar")
		r.key("enter", "enter", "enter")
		if r.calls("DetachReplica") != detaches {
			t.Fatalf("a detach was sent with the name half typed")
		}
		r.key("up", "up")
		r.typeText("e")
		r.key("tab", "right", "tab", "enter")
		r.expect("say why the purges are abandoned")
		if r.calls("DetachReplica") != detaches {
			t.Fatalf("an abandon with no reason was sent")
		}
		r.typeText("the site burned")
		r.key("enter")
		if r.calls("DetachReplica") != detaches+1 {
			t.Fatalf("the detach was not sent")
		}
		r.expect("storage spare is an ordinary storage again; no file was deleted")
	})
}

// TestReplicaBackfillNotServed guards what a server that does not serve the
// backfill (an older one) shows: one plain line, not an internal error, and
// nothing sent before the person said yes.
func TestReplicaBackfillNotServed(t *testing.T) {
	r := newRig(t, 100, 24, replicaSetup)
	r.fake.RefuseBackfill()
	openReplicas(r)
	r.key("b")
	r.expect("Backfill replica copy")
	before := r.calls("BackfillReplica")
	r.key("enter")
	r.expect("choose yes to start the copy")
	if r.calls("BackfillReplica") != before {
		t.Fatalf("a backfill was sent before yes was chosen")
	}
	r.key("right", "enter")
	r.expect("backfill: not served: this server does not serve it yet; nothing was changed")
	r.refuse("internal error")
	r.fake.ServeBackfill()
	r.key("enter")
	r.expect("Job job_1", "copy job job_1 queued")
}

// TestRepairNeedsTheStorageNameTyped guards the repair screens: the findings
// that hold on the primary are listed, one is repaired or all, and each asks
// for the primary's name to be typed first because the repair writes to it.
func TestRepairNeedsTheStorageNameTyped(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, replicaSetup)
		openReplicas(r)
		r.key("r")
		r.expect("Findings on main", "fnd_1", "damaged", "fnd_2", "missing")
		repairs := r.calls("Repair")
		r.key("r")
		r.expect("Repair main", "checked against the catalog")
		r.submit()
		r.expect("not done: type main exactly")
		r.typeText("mai")
		r.submit()
		if r.calls("Repair") != repairs {
			t.Fatalf("a repair was sent with the name half typed")
		}
		r.typeText("n")
		r.focus("From replica")
		r.typeText("copy")
		r.key("enter")
		r.submit()
		if r.calls("Repair") != repairs+1 {
			t.Fatalf("the repair was not sent")
		}
		r.expect("Job job_1", "repair job job_1 queued", "each finding mended is cleared")
		if rj := r.fake.Job("t000", "job_1").GetRepair(); rj.GetStorage() != "main" || rj.GetFrom() != "copy" || len(rj.GetFindings()) != 1 || rj.GetFindings()[0] != "fnd_1" {
			t.Errorf("the repair job: %v", rj)
		}

		// All of them, from the findings list.
		r.key("esc")
		r.expect("Findings on main")
		r.key("w")
		r.expect("Repair main", "every finding that holds", "nopacs replica repair t000 main --all")
		r.focus("Type the name")
		r.typeText("main")
		r.submit()
		if rj := r.fake.Job("t000", "job_2").GetRepair(); !rj.GetAll() {
			t.Errorf("the repair of all: %v", rj)
		}
	})
}

// TestSwitchFlow guards a switch: the preview shows what stands in its way
// and the token; confirmation is typed (the first characters of the token or
// the primary's name) and refused otherwise; a blocked switch needs its checks
// passed over with a reason; once made the screen shows the pause and the
// associations refused; a refusal from the server shows its reason and the
// delay to wait.
func TestSwitchFlow(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			replicaSetup(f)
			f.SetSwitchBlockers("t000", "main", "replica not in step: 12 series")
		})
		openReplicas(r)
		r.key("s")
		r.expect("Switch main to copy", "─ Ready ")
		r.expectWhole("─ What it does ", "replica not in step: 12", "scanner1")
		r.expectRow("Ready", "no: something stands in")
		r.expectRow("Blocked by", "replica not in step")
		r.expectWhole("Confirm token", "sw.main.copy.0", "Writes pause for")

		r.key("c")
		r.expect("Type to confirm", "sw.main.", "or: main")
		switches := r.calls("SwitchStorage")
		// Nothing, a wrong word and a short prefix are all refused.
		for _, typed := range []string{"", "yes", "sw.m"} {
			r.key("ctrl+u")
			r.typeText(typed)
			r.key("enter", "enter", "enter")
			r.expect("not done: type the first 8 characters of the token, or main, exactly")
			r.key("up", "up")
		}
		// Right word, but the blocker is still there and no reason is given.
		r.key("ctrl+u")
		r.typeText("main")
		r.key("enter", "enter", "enter")
		r.expect("the preview shows blockers")
		if r.calls("SwitchStorage") != switches {
			t.Fatalf("a switch was sent with blockers and no reason")
		}
		// Pass the checks over: a reason is needed.
		r.key("up", "right", "enter", "enter")
		r.expect("say why the checks are passed over")
		r.typeText("compared on another host")
		r.key("enter")
		if r.calls("SwitchStorage") != switches+1 {
			t.Fatalf("the switch was not sent")
		}
		r.expect("Switching main to copy", "copy becomes the primary main", "Result:", "made", "Writes paused for:", "1.5s",
			"Associations refused:", "4", "Generation:", "1")
		r.key("esc")
		r.refuse("Switching main")
	})
}

// TestSwitchConfirmsByTheTokensFirstCharacters guards the other way to
// confirm: eight characters of the token, typed, switch a tenant that nothing
// blocks, with no reason.
func TestSwitchConfirmsByTheTokensFirstCharacters(t *testing.T) {
	r := newRig(t, 120, 30, replicaSetup)
	openReplicas(r)
	r.key("s")
	r.expectRow("Ready", "yes")
	r.key("c")
	switches := r.calls("SwitchStorage")
	r.typeText("sw.main.")
	r.key("enter", "enter", "enter")
	if r.calls("SwitchStorage") != switches+1 {
		t.Fatalf("the switch was not sent")
	}
	r.expect("Result:", "made")
}

// TestSwitchRefusalShowsItsReason guards a refusal: the line at the bottom
// names the server's reason and how long to wait, and the screen says the
// switch was refused and every write resumes on the old place.
func TestSwitchRefusalShowsItsReason(t *testing.T) {
	r := newRig(t, 140, 30, replicaSetup)
	openReplicas(r)
	r.key("s")
	r.key("c")
	// The server answers a running switch as unavailable; the reason and the
	// delay travel in the details only for a reason of the answer's own kind.
	r.fake.FailWithReason(nopacsv1connect.ReplicaServiceSwitchStorageProcedure, fault.Unavailable, "a switch of this storage is already running", "STORAGE_SWITCHING", 20*time.Second)
	r.typeText("main")
	r.key("enter", "enter", "enter")
	r.expect("switch: STORAGE_SWITCHING: a switch of this storage is already running (try again in 20s)", "refused: every write resumes on the old place")
}

// TestSwitchRefusalWithoutDetailsShowsItsMessage guards an answer that carries
// no error details: the screen shows the server's message, with no reason and no
// delay, and nothing fails on the missing details.
func TestSwitchRefusalWithoutDetailsShowsItsMessage(t *testing.T) {
	r := newRig(t, 140, 30, replicaSetup)
	openReplicas(r)
	r.key("s")
	r.key("c")
	r.fake.FailWithoutDetails(nopacsv1connect.ReplicaServiceSwitchStorageProcedure, connect.CodeFailedPrecondition, "a switch of this storage is already running")
	r.typeText("main")
	r.key("enter", "enter", "enter")
	r.expect("switch: a switch of this storage is already running", "refused: every write resumes on the old place")
	r.refuse("try again in")
	r.refuse("STORAGE_SWITCHING")
}

// TestSwitchUnavailableAnswerIsARefusal guards the state of the switch screen:
// the server uses "unavailable" for refusals (the drain ran out, another switch
// runs), and an answer it sent is a refusal with its reason, never "goes on in
// the server"; only a call the client's own deadline ended is that.
func TestSwitchUnavailableAnswerIsARefusal(t *testing.T) {
	r := newRig(t, 140, 30, replicaSetup)
	openReplicas(r)
	r.key("s")
	r.key("c")
	r.fake.FailWithReason(nopacsv1connect.ReplicaServiceSwitchStorageProcedure, fault.Unavailable, "the writes in flight did not end within the drain timeout", "STORAGE_SWITCHING", 20*time.Second)
	r.typeText("main")
	r.key("enter", "enter", "enter")
	r.expect("refused: every write resumes on the old place", "the writes in flight did not end within the drain timeout")
	r.refuse("goes on in the server")
}

// TestStatusShowsTierReplicaSwitchEncryptionAndCoverage guards the status of a
// tenant: each storage says its tier, its primary, whether a switch is running,
// encryption at rest no more strongly than the storage or its admin said, and
// how much scrubs have read; each replica says how many series wait; and the
// retention state says when it is paused.
func TestStatusShowsTierReplicaSwitchEncryptionAndCoverage(t *testing.T) {
	r := newRig(t, 200, 40, func(f *fakeserver.Server) {
		replicaSetup(f)
		f.SetStorageStatus("t000", "main", func(s *v1.StorageStatus) {
			s.Switching = true
			s.EncryptionAtRest = v1.EncryptionAtRest_ENCRYPTION_AT_REST_DECLARED
			s.Coverage = &v1.ScrubCoverage{Objects: 100, Verified: 90, Share: 0.9}
		})
		f.SetStorageStatus("t000", "copy", func(s *v1.StorageStatus) {
			s.EncryptionAtRest = v1.EncryptionAtRest_ENCRYPTION_AT_REST_ENCRYPTED
			s.EncryptionAlgorithm = "aws:kms"
		})
		f.SetRetentionStatus("t000", &v1.RetentionStatus{Rules: 1, Paused: true, PauseReason: "clock jumped"})
	})
	r.key("enter", "enter", "S")
	r.expect("─ Space ", "main ", "online tier", "switching: its receivers refuse new data", "declared by the admin (not checked by the server)", "90.0% of 100 objects",
		"copy ", "replica of main", "yes, aws:kms (the storage says so)", "─ Replicas and retention ", "12 of 15 series in step, copy of main",
		"Retention", "paused: clock jumped", "retention paused: clock jumped")
}

// TestServerTextIsCleanedOnTheNewScreens guards the rule that text from the
// network is cleaned before it is drawn: a hold's reason and a finding's
// labels that hold an escape sequence reach the frame with no control
// character in it.
func TestServerTextIsCleanedOnTheNewScreens(t *testing.T) {
	r := newRig(t, 120, 30, func(f *fakeserver.Server) {
		replicaSetup(f)
		f.AddHold("t000", &v1.Hold{Id: "hold_x", Target: &v1.HoldTarget{PatientLabel: "sub\x1b[2J-1"}, Reason: "case\x1b[31m 114\a", State: v1.HoldState_HOLD_STATE_ACTIVE})
		f.AddScrubFinding("t000", &v1.ScrubFinding{Id: "fnd_\x1b[1m", Kind: v1.ScrubFindingKind_SCRUB_FINDING_KIND_MISSING, Storage: "main", PatientLabel: "s\x1b]0;x\a"})
	})
	r.key("enter", "enter", "l")
	r.expect("Holds of t000", "hold_x")
	r.key("enter")
	r.expect("Hold hold_x")
	for _, frame := range r.frames {
		for _, bad := range []string{"\x1b[2J", "\x1b[31m", "\a", "\x1b]0"} {
			if contains(frame, bad) {
				t.Fatalf("a control sequence reached the screen: %q", bad)
			}
		}
	}
	r.key("esc", "esc", "f")
	r.expect("Scrub findings of t000")
	for _, frame := range r.frames {
		if contains(frame, "\x1b]0") || contains(frame, "\x1b[1m") {
			t.Fatalf("a control sequence reached the screen")
		}
	}
}

// contains is strings.Contains, named for the frames it is asked of.
func contains(frame, text string) bool { return strings.Contains(frame, text) }

// TestReplicaAttachSetsTheTierAndRecallSettingsAfterTheAttach guards the tier
// fields of the attach form as "replica attach --tier --recall-days
// --recall-tier" send them: the attach is made, then one UpdateStorage names only
// the settings that were changed; a bound outside 1 to 365 days is refused
// before anything is sent; a tier the server refuses leaves the attach standing
// and the form says so with the copy job; a form that changes no setting makes
// no second call.
func TestReplicaAttachSetsTheTierAndRecallSettingsAfterTheAttach(t *testing.T) {
	setup := func(f *fakeserver.Server) {
		replicaSetup(f)
		f.CreateStorage("t000", &v1.Storage{Name: "cold", Type: &v1.Storage_S3{S3: &v1.S3Storage{Bucket: "b", Region: "r"}}})
		f.CreateStorage("t000", &v1.Storage{Name: "plain"})
	}
	r := newRig(t, 120, 40, setup)
	openReplicas(r)
	r.key("a")
	r.expect("Attach a replica to t000", "Tier", "[unchanged]", "Recall days", "Recall tier")

	// A recall bound out of range is refused on the form, nothing is sent.
	attaches := r.calls("AttachReplica")
	r.focus("Storage")
	r.typeText("cold")
	r.key("enter")
	r.focus("Primary")
	r.typeText("main")
	r.key("enter")
	r.focus("Tier")
	r.key("right", "right")
	r.focus("Recall days")
	r.typeText("400")
	r.submit()
	r.expect("recall days is a whole number from 1 to 365", "[archive]")
	if r.calls("AttachReplica") != attaches {
		t.Fatalf("an attach was sent with recall days out of range")
	}

	// Archive tier, 14 days, bulk: attached, then one UpdateStorage with the three paths.
	r.focus("Recall days")
	r.key("ctrl+u")
	r.typeText("14")
	r.focus("Recall tier")
	r.key("right", "right")
	r.submit()
	r.expect("Attach cold as a replica of main", "tier archive, recalled objects stay readable 14 days, recall tier bulk")
	r.key("s")
	if r.calls("AttachReplica") != attaches+1 || r.calls("UpdateStorage") != 1 {
		t.Fatalf("the attach and the tier call were not both sent: %d attaches, %d storage sets", r.calls("AttachReplica"), r.calls("UpdateStorage"))
	}
	r.expect("Replicas of t000", "storage cold is a replica of main (tier archive); copy job")
	got, err := r.m.c.client.Storages.GetStorage(t.Context(), &v1.GetStorageRequest{Tenant: "t000", Name: "cold"})
	if err != nil {
		t.Fatal(err)
	}
	if st := got.GetStorage(); st.GetTier() != v1.StorageTier_STORAGE_TIER_ARCHIVE || st.GetS3().GetRecallDays() != 14 || st.GetS3().GetRecallTier() != v1.S3RecallTier_S3_RECALL_TIER_BULK {
		t.Fatalf("the storage after: %v", st)
	}

	// A tier the server refuses (a directory storage cannot recall): the attach stands.
	r.key("a")
	r.focus("Storage")
	r.typeText("plain")
	r.key("enter")
	r.focus("Primary")
	r.typeText("main")
	r.key("enter")
	r.focus("Recall days")
	r.typeText("7")
	r.submit()
	r.expect("Attach plain as a replica of main")
	r.key("s")
	r.expect("storage plain is now a replica of main", "but its tier settings were refused", "Attach plain as a replica of main")

	// Nothing changed: no second call.
	sets := r.calls("UpdateStorage")
	attached := r.calls("AttachReplica")
	r.key("esc", "esc", "a")
	r.focus("Storage")
	r.typeText("spare")
	r.key("enter")
	r.focus("Primary")
	r.typeText("main")
	r.key("enter")
	r.submit()
	r.key("s")
	if r.calls("AttachReplica") != attached+1 {
		t.Fatalf("the attach of spare was not sent")
	}
	if r.calls("UpdateStorage") != sets {
		t.Fatalf("a tier call was made though no setting was changed")
	}
}

// TestReplicaAttachAndBackfillAreNotOfferedToAMaskedKey guards the keys of the
// replica list: a masked key is refused attach and backfill (they choose where
// copies of the archive go), so they are not offered to it; detach, repair and
// switch are still an admin's, and an unmasked admin has all of them.
func TestReplicaAttachAndBackfillAreNotOfferedToAMaskedKey(t *testing.T) {
	open := func(masked bool) *rig {
		setup := replicaSetup
		if masked {
			setup = maskedKeySetup(replicaSetup)
		}
		grant := keyGrant{tenant: "t000", role: v1.Role_ROLE_ADMIN}
		if masked {
			grant = keyGrant{role: v1.Role_ROLE_ADMIN}
		}
		r := openKeyTenant(t, []keyGrant{grant}, setup)
		r.key("b")
		r.expect("Replicas of t000")
		helpOf(r, "Replicas of t000")
		return r
	}
	r := open(false)
	r.expect("attach", "backfill", "detach", "repair", "switch")
	r = open(true)
	r.expect("detach", "repair", "switch")
	r.refuse("attach")
	r.refuse("backfill")
}
