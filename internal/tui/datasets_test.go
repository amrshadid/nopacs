// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// datasetsSetup is a tenant with a catalog and one snapshot of two instances,
// one of which was deleted since.
func datasetsSetup(f *fakeserver.Server) {
	catalogSetup(f)
	member := func(uid string, s v1.DatasetMemberState) *v1.ResolvedDatasetMember {
		return &v1.ResolvedDatasetMember{State: s, Member: &v1.DatasetMember{SopInstanceUid: uid, SeriesUid: "2.25.8", StudyUid: "2.25.7", PatientId: "p1", Revision: 1, Sha256: "ab", Size: 2048}}
	}
	f.AddDataset("t000", &v1.Dataset{Id: "snap_now", CreateTime: timestamp(-1), KeyId: "k1", Description: "training set"},
		member("2.25.1", v1.DatasetMemberState_DATASET_MEMBER_STATE_CURRENT), member("2.25.2", v1.DatasetMemberState_DATASET_MEMBER_STATE_WITHDRAWN))
}

// openDatasets opens the first tenant at a size as a key with role, and goes
// to its snapshots by their words.
func openDatasets(t *testing.T, w, h int, role v1.Role) *rig {
	t.Helper()
	r := newKeyRig(t, w, h, []keyGrant{{tenant: "t000", role: role}}, datasetsSetup)
	r.key("enter", "enter")
	r.expect("Tenant t000")
	r.key("/")
	r.typeText("t000 dataset snapshots")
	r.key("enter")
	r.expect("Dataset snapshots of t000", "snap_now", "training set")
	return r
}

// TestDatasetIsMadeFromASearch guards the form of a snapshot: without a
// condition nothing is asked of the server, the request holds the level and
// the condition, and the screen it lands on gives the digest and says that no
// file is kept.
func TestDatasetIsMadeFromASearch(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := openDatasets(t, w, h, v1.Role_ROLE_OPERATOR)
		r.key("a")
		r.submit()
		r.expectWhole("give the condition that finds what the snapshot holds")
		if r.calls("CreateDataset") != 0 {
			t.Fatal("the server was asked with no condition")
		}
		r.put("Condition", `Modality == "MR"`)
		r.put("Description", "v3")
		r.submit()
		r.expect("Dataset snapshot snap0001", "$ nopacs dataset snapshot show t000 snap0001")
		r.expectWhole("none is copied or kept")
		req, _ := r.fake.LastRequest("/nopacs.v1.DatasetService/CreateDataset").(*v1.CreateDatasetRequest)
		if r.calls("CreateDataset") != 1 || req.GetSearch() != `Modality == "MR"` || req.GetLevel() != v1.SearchLevel_SEARCH_LEVEL_SERIES || req.GetDescription() != "v3" {
			t.Fatalf("the snapshot asked for: %v", req)
		}
	})
}

// TestDatasetFormSendsOneKeyForOneRequest guards the form that makes a snapshot:
// it sends an idempotency key, the same one when the same request is sent
// again after a lost answer, and another when the fields were edited between,
// so a repeat is answered the first snapshot and an edited form is never taken
// for a repeat.
func TestDatasetFormSendsOneKeyForOneRequest(t *testing.T) {
	r := openDatasets(t, 140, 40, v1.Role_ROLE_OPERATOR)
	keyOf := func() string {
		req, _ := r.fake.LastRequest("/nopacs.v1.DatasetService/CreateDataset").(*v1.CreateDatasetRequest)
		return req.GetIdempotencyKey()
	}
	r.key("a")
	r.put("Condition", `Modality == "MR"`)
	r.submit()
	r.expect("Dataset snapshot snap0001")
	first := keyOf()
	if first == "" {
		t.Fatal("the form sent no idempotency key")
	}
	r.key("esc", "a")
	r.put("Condition", `Modality == "CT"`)
	r.submit()
	r.expect("Dataset snapshot snap0002")
	if second := keyOf(); second == "" || second == first {
		t.Errorf("a form for another request sent the key %q after %q, want a key of its own", second, first)
	}
}

// TestDatasetShowsWhatBecameOfEachAndExports guards a snapshot's screen for a
// reader: its instances are listed with what became of each, the export plans
// a package of the snapshot and makes none before it is chosen, and the keys
// that make or delete a snapshot are not offered.
func TestDatasetShowsWhatBecameOfEachAndExports(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := openDatasets(t, w, h, v1.Role_ROLE_READER)
		r.refuse("make a snapshot")
		r.key("enter")
		r.expect("Dataset snapshot snap_now")
		r.refuse("delete the list")
		r.key("i")
		r.expect("Instances of snapshot snap_now", "2.25.1", "current", "2.25.2", "withdrawn")
		r.key("esc", "e")
		r.expect("Export snapshot snap_now", "--snapshot snap_now --layout bagit")
		r.submit()
		req, _ := r.fake.LastRequest("/nopacs.v1.DownloadService/PlanPackage").(*v1.PlanPackageRequest)
		if req.GetDataset() != "snap_now" || req.GetLayout() != v1.PackageLayout_PACKAGE_LAYOUT_BAGIT || len(req.GetReferences()) != 0 {
			t.Fatalf("the plan asked for: %v", req)
		}
		if r.calls("CreatePackage") != 0 {
			t.Fatal("the package was made before its plan, its preview, was accepted")
		}
		r.key("s")
		if made, _ := r.fake.LastRequest("/nopacs.v1.DownloadService/CreatePackage").(*v1.CreatePackageRequest); made.GetDataset() != "snap_now" {
			t.Fatalf("the package asked for: %v", made)
		}
	})
}

// TestDatasetIsDeletedAfterItsIdIsTyped guards the delete: nothing is sent
// until the id is typed, and the list it goes back to no longer shows it.
func TestDatasetIsDeletedAfterItsIdIsTyped(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := openDatasets(t, w, h, v1.Role_ROLE_OPERATOR)
		r.key("enter", "d")
		r.expect("Delete snapshot snap_now", "$ nopacs dataset snapshot delete t000 snap_now --yes")
		r.key("enter")
		r.expect("not done: type snap_now exactly")
		if r.calls("DeleteDataset") != 0 {
			t.Fatal("a snapshot was deleted with no id typed")
		}
		r.typeText("snap_now")
		r.key("enter")
		if r.calls("DeleteDataset") != 1 {
			t.Fatal("the delete was not sent")
		}
		r.expect("Dataset snapshots of t000", "no dataset snapshot")
	})
}
