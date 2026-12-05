// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestRecallShowsWhatItWouldAskForAndNeedsTheTargetTyped guards a recall: the form
// takes a target, a storage and days; the preview says how many objects the store
// would be asked for, which costs money; the confirmation needs the target typed
// and carries the token; a storage that is not of the archive tier is refused with
// the server's words on the form.
func TestRecallShowsWhatItWouldAskForAndNeedsTheTargetTyped(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		replicaSetup(f)
		f.CreateStorage("t000", &v1.Storage{Name: "cold", Tier: v1.StorageTier_STORAGE_TIER_ARCHIVE, Type: &v1.Storage_S3{S3: &v1.S3Storage{Bucket: "b", Region: "r"}}})
		addCatalogPath(f, "t000", "pat-1", "stu-1", "")
	})
	openReplicas(r)
	r.key("c")
	r.expect("Recall from an archive tier in t000", "starts no recall")
	recalls := r.calls("Recall")
	// No target picked: refused before anything is sent.
	r.submit()
	r.expect("type patient, patient/study or patient/study/series")
	if r.calls("Recall") != recalls {
		t.Fatalf("a preview was asked for with no target")
	}
	r.chooseCatalog("Target", "pat-1/stu-1")
	// Days out of range are refused before anything is sent.
	r.put("Days", "400")
	r.submit()
	r.expect("days is a whole number from 1 to 365")
	if r.calls("Recall") != recalls {
		t.Fatalf("a preview was asked for with days out of range")
	}
	// Only archive-tier storages are offered: a replica on the online tier is not.
	r.focus("Storage")
	r.key("enter")
	r.expect("cold", anyArchive)
	r.refuse("copy")
	r.typeText("cold")
	r.key("enter")
	r.focus("Days")
	r.key("ctrl+u")
	r.submit()
	if r.calls("Recall") != recalls+1 {
		t.Fatalf("Recall was called %d times for the previews", r.calls("Recall")-recalls)
	}
	if req, _ := r.fake.LastRequest("/nopacs.v1.ReplicaService/Recall").(*v1.RecallRequest); req.GetStorage() != "cold" || req.GetPatientLabel() != "pat-1" || req.GetStudyLabel() != "stu-1" {
		t.Fatalf("the preview asked %v", req)
	}
	r.expect("Recall pat-1/stu-1", "─ Recall ", "─ Objects ", "at the store's charge")
	r.expectRow("Storages", "cold")
	r.expectRow("Objects", "3 (3000)")
	r.expectRow("Online already", "0")
	r.expectRow("Being recalled", "1")
	r.expectRow("To ask for", "2 (")
	r.expectRow("Confirm token", "r1.pat-1/stu-1/")

	r.key("c")
	r.expect("asks the store to recall 2 objects, at its charge")
	r.key("enter")
	r.expect("not done: type pat-1/stu-1 exactly")
	if r.calls("Recall") != recalls+1 {
		t.Fatalf("a recall was sent with the target not typed")
	}
	r.typeText("pat-1/stu-1")
	r.key("enter")
	if r.calls("Recall") != recalls+2 {
		t.Fatalf("the recall was not sent")
	}
	r.expect("Replicas of t000", "asked the store to recall 2 objects", "of pat-1/stu-1")
}

// TestVerifyListsASampleOfAStorageAndRepeatsFromItsSeed guards the sample of a
// storage's objects: the list says how many of how many, shows each key, size and
// SHA-256 as the catalog holds them, warns that the keys hold identifiers as
// received, and draws the same sample again from the same seed.
func TestVerifyListsASampleOfAStorageAndRepeatsFromItsSeed(t *testing.T) {
	r := newRig(t, 160, 40, replicaSetup)
	openReplicas(r)
	r.key("v")
	r.expect("Sample copy", "The server reads no object itself")
	samples := r.calls("VerifySample")
	// A count out of range is refused before anything is sent.
	r.key("ctrl+u")
	r.typeText("0")
	r.key("enter", "enter")
	r.expect("count is a whole number from 1 to 10000")
	if r.calls("VerifySample") != samples {
		t.Fatalf("a sample was asked for with a count out of range")
	}
	r.key("shift+tab", "ctrl+u")
	r.typeText("3")
	r.key("tab")
	r.typeText("7")
	r.key("enter")
	r.expect("Sample of copy: 3 of 1000 objects", "data/pat-01/stu-01/t1w/1.2.3.007.dcm", "1.2.3.009.dcm", "pat-01/stu-01/t1w", "keys hold identifiers as received")
	first := r.screen()
	r.key("esc", "v")
	r.key("ctrl+u")
	r.typeText("3")
	r.key("tab")
	r.typeText("7")
	r.key("enter")
	for _, want := range []string{"1.2.3.007.dcm", "1.2.3.008.dcm", "1.2.3.009.dcm"} {
		if !strings.Contains(first, want) || !strings.Contains(r.screen(), want) {
			t.Errorf("the same seed did not draw %s again", want)
		}
	}
}

// TestRecallAndSampleKeysFollowTheRole guards who is offered them: a reader sees
// the replicas and neither key; an operator is offered both.
func TestRecallAndSampleKeysFollowTheRole(t *testing.T) {
	open := func(role v1.Role) *rig {
		r := openKeyTenant(t, []keyGrant{{tenant: "t000", role: role}}, replicaSetup)
		r.key("b")
		r.expect("Replicas of t000")
		helpOf(r, "Replicas of t000")
		return r
	}
	r := open(v1.Role_ROLE_READER)
	r.refuse("recall", "sample", "backfill")
	r = open(v1.Role_ROLE_OPERATOR)
	r.expect("recall", "sample", "backfill")
}
