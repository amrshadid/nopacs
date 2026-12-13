// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// packagesSetup is a tenant with a catalog, a study of two instances to
// package (the catalog's pat-a/stu-1), and two packages already made: one ready and one still preparing.
func packagesSetup(f *fakeserver.Server) {
	catalogSetup(f)
	f.StrictPackages()
	f.AddPackage("t000", &v1.DownloadPackage{Id: "pkg_old", State: v1.PackageState_PACKAGE_STATE_READY, Format: v1.PackageFormat_PACKAGE_FORMAT_TAR, Files: 3, Bytes: 4096,
		Parts: 1, CreateTime: timestamp(-3), ExpireTime: timestamp(24), KeyId: "k1", Description: "for the viewer", PathTemplate: "{patient}/{instance}.dcm"})
	f.AddPackage("t000", &v1.DownloadPackage{Id: "pkg_prep", State: v1.PackageState_PACKAGE_STATE_PREPARING, Format: v1.PackageFormat_PACKAGE_FORMAT_ZIP, Files: 9, Bytes: 8192,
		Parts: 2, CreateTime: timestamp(-1), ExpireTime: timestamp(24), KeyId: "k1"})
}

// packagesRig opens the first tenant at a size as a key that holds the reader
// role, the role that makes packages: the local operator holds no key to make
// one for.
func packagesRig(t *testing.T, w, h int) *rig {
	t.Helper()
	r := newKeyRig(t, w, h, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_READER}}, packagesSetup)
	r.key("enter", "enter")
	r.expect("Tenant t000")
	return r
}

// openPackages goes to the packages of the open tenant through the bar: the
// tenant's own screen is full, so the list is reached by its words.
func openPackages(r *rig) {
	r.t.Helper()
	r.key("/")
	r.typeText("t000 download pack")
	r.key("enter")
	r.expect("Download packages of t000")
}

// TestPackageIsMadeAfterThePlanAndItsLinkIsDrawnOnce guards the steps of a
// package: what it holds is picked from the catalog, the server's plan (files,
// bytes, each archive's length) is shown before anything is made, leaving the
// plan makes nothing, the package asked for names the picked reference and its
// shape, and its link is drawn once on a screen of its own, never in the
// command shown beside it.
func TestPackageIsMadeAfterThePlanAndItsLinkIsDrawnOnce(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := packagesRig(t, w, h)
		openPackages(r)
		r.expect("Download packages of t000", "pkg_old", "ready", "pkg_prep", "preparing", "for the v")
		r.key("a", "enter")
		r.expect("Pick a patient of t000", "pat-a")
		r.key("right")
		r.expect("Pick a study of t000", "stu-1")
		r.key("enter")
		r.pick("Archive", "zip")
		r.pick("Layout", "bagit")
		r.put("Description", "for the viewer")
		r.submit()
		// The plan is the preview of the package: nothing is made yet.
		r.expect("Package: what it would hold", "Files", "Parts", "Size", "zip")
		r.refuse("faketoken")
		r.expectWhole("zip, bagit layout")
		r.expect("$ nopacs dataset package create t000 pat-a/stu-1 --format zip")
		if r.calls("PlanPackage") != 1 || r.calls("CreatePackage") != 0 {
			t.Fatalf("before the plan was confirmed: %d plans, %d creations", r.calls("PlanPackage"), r.calls("CreatePackage"))
		}

		// Leaving the plan makes nothing.
		r.key("x")
		r.expect("Download packages of t000")
		if r.calls("CreatePackage") != 0 {
			t.Fatalf("a package was made by leaving the plan")
		}

		// Back to the values: the form keeps what was typed; then make it.
		r.key("a", "enter", "right", "enter")
		r.submit()
		r.expect("Package: what it would hold")
		r.key("e")
		r.expect("Make a download package in t000")
		r.submit()
		r.key("s")
		r.expect("Link of package pkg_0001", "only time the link is shown", "/packages/t000/faketoken0001/1", "curl -C -")
		if r.calls("CreatePackage") != 1 {
			t.Fatalf("%d creations, want 1", r.calls("CreatePackage"))
		}
		req, _ := r.fake.LastRequest("/nopacs.v1.DownloadService/CreatePackage").(*v1.CreatePackageRequest)
		if len(req.GetReferences()) != 1 || req.GetReferences()[0] != "pat-a/stu-1" || req.GetFormat() != v1.PackageFormat_PACKAGE_FORMAT_TAR && req.GetFormat() != v1.PackageFormat_PACKAGE_FORMAT_ZIP {
			t.Fatalf("the package asked for: %v", req)
		}

		// Leaving the link goes back to the list, which holds the new package.
		r.key("esc")
		r.expect("Download packages of t000", "pkg_0001")
		r.refuse("faketoken")
	})
}

// TestPackageFormNeedsAReferenceOrASearch guards the form: a package with
// nothing to hold is refused before the server is asked, and a size that is
// not one is refused with what is allowed.
func TestPackageFormNeedsAReferenceOrASearch(t *testing.T) {
	r := packagesRig(t, 120, 40)
	openPackages(r)
	r.key("a")
	r.submit()
	r.expect("pick what the package holds")
	if r.calls("PlanPackage") != 0 {
		t.Fatalf("the server was asked with nothing to hold")
	}
	r.put("Search", `Modality == "MR"`)
	r.put("Part size", "lots")
	r.submit()
	r.expect("is not a size")
	r.focus("Part size")
	for range 4 {
		r.key("backspace")
	}
	r.submit()
	r.expect("Package: what it would hold", "--search 'Modality == \"MR\"'")
}

// TestPackageScreenShowsWhereItStandsAndRevokesAfterTheIdIsTyped guards one
// package's screen: a preparing package says its link answers 503, a ready
// one is revoked from its own screen after its id is typed, the screen reads
// again so the revoke shows at once, and a revoked package is not revoked
// twice.
func TestPackageScreenShowsWhereItStandsAndRevokesAfterTheIdIsTyped(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := packagesRig(t, w, h)
		openPackages(r)
		r.key("enter")
		r.expect("Package pkg_prep", "$ nopacs dataset package show t000 pkg_prep")
		r.expectWhole("preparing", "answers 503")
		r.key("esc", "down", "enter")
		r.expect("Package pkg_old", "revoke")
		r.expectRow("Files", "3")
		r.key("r")
		r.expect("Revoke package pkg_old", "$ nopacs dataset package revoke t000 pkg_old --yes")
		r.key("enter")
		r.expect("not done: type pkg_old exactly")
		if r.calls("RevokePackage") != 0 {
			t.Fatalf("a package was revoked with no id typed")
		}
		r.typeText("pkg_old")
		r.key("enter")
		if r.calls("RevokePackage") != 1 {
			t.Fatalf("the revoke was not sent")
		}
		r.expect("Package pkg_old", "revoked")
		r.key("r")
		r.expect("package pkg_old is revoked already")
		if r.calls("RevokePackage") != 1 {
			t.Fatalf("a revoked package was revoked again")
		}
	})
}

// TestPackagesFollowTheRole guards what a caller is offered: a reader reads
// and makes packages (the server lets a reader make them), and the screen
// names the key that is its way in.
func TestPackagesFollowTheRole(t *testing.T) {
	r := openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_READER}}, packagesSetup)
	openPackages(r)
	r.expect("Download packages of t000", "pkg_old", "make a package")
	r.key("tab")
	if !strings.Contains(r.screen(), "revoke") {
		t.Errorf("a reader is not offered the revoke of a package it may see:\n%s", r.screen())
	}
}

// TestLocalOperatorIsOfferedNoPackageKeys guards the list for the one caller
// that holds no key: it reads the packages and is offered neither making nor
// revoking, which the server refuses it.
func TestLocalOperatorIsOfferedNoPackageKeys(t *testing.T) {
	r := newRig(t, 120, 40, packagesSetup)
	r.key("enter", "enter")
	openPackages(r)
	r.expect("pkg_old")
	r.refuse("make a package")
	r.key("a")
	r.refuse("Make a download package in t000")
}

// TestPackageFormOffersTheFileSetAndTheMetadataTable guards the form's two
// newer choices: a file-set layout and a metadata table reach the command
// shown and the plan's request.
func TestPackageFormOffersTheFileSetAndTheMetadataTable(t *testing.T) {
	r := packagesRig(t, 120, 40)
	openPackages(r)
	r.key("a", "enter")
	r.expect("Pick a patient of t000", "pat-a")
	r.key("right")
	r.expect("Pick a study of t000", "stu-1")
	r.key("enter")
	r.pick("Layout", "media")
	r.pick("Metadata table", "csv")
	r.submit()
	r.expect("Package: what it would hold")
	r.expect("--layout media --metadata csv")
	req, _ := r.fake.LastRequest("/nopacs.v1.DownloadService/PlanPackage").(*v1.PlanPackageRequest)
	if req.GetLayout() != v1.PackageLayout_PACKAGE_LAYOUT_MEDIA || req.GetMetadata() != v1.PackageMetadata_PACKAGE_METADATA_CSV {
		t.Fatalf("the plan asked for: %v", req)
	}
}
