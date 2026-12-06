// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// setInstallation sets an installation setting through the server, as an
// administrator of the installation does.
func setInstallation(t *testing.T, r *rig, name, value string) {
	t.Helper()
	if _, err := r.m.c.client.Settings.SetSetting(t.Context(), &v1.SetSettingRequest{Setting: &v1.Setting{Name: name, Scope: installationScope(), Value: value}}); err != nil {
		t.Fatalf("setting %s: %v", name, err)
	}
}

// storageRig is a rig on the tenant lab1 with two directory roots, standing at
// the tenant's storages.
func storageRig(t *testing.T, w, h int) *rig {
	t.Helper()
	r := newRig(t, w, h, addPeers)
	setInstallation(t, r, "storage.directory-roots", "fast="+t.TempDir()+"\nslow="+t.TempDir())
	r.key("1", "enter", "o")
	r.expect("Storages of lab1")
	return r
}

// TestStorageAddIsTestedThenSavedAndLandsOnItsScreen guards the add of a
// directory storage at three sizes: the root is picked from the installation's
// roots, the command shows --test-only while testing and loses it at the save,
// the test is a validate-only request that saves nothing, and Add makes the one
// real request and lands on the storage's own screen.
func TestStorageAddIsTestedThenSavedAndLandsOnItsScreen(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := storageRig(t, w, h)
		r.key("a")
		r.expect("Add a storage to lab1", "directory", "$ nopacs storage create lab1 NAME --type dir")
		r.put(lblName, "cold")
		r.pick(lblRoot, "fast")
		r.put(lblPath, "cold")
		r.expectJoined("$ nopacs storage create lab1 cold --type dir --root fast --path cold", "--test-only")
		r.submit()
		r.expect("Every step passed; nothing is saved yet.", "write", "read", "compare", "remove", "> Add", "$ nopacs storage create lab1 cold --type dir --root fast --path cold")
		r.refuse("--test-only", "Add anyway")
		var req v1.CreateStorageRequest
		lastRequest(t, r, "CreateStorage", &req)
		if !req.GetValidateOnly() || r.calls("CreateStorage") != 1 {
			t.Fatalf("the test made %d CreateStorage, last validate_only %v", r.calls("CreateStorage"), req.GetValidateOnly())
		}
		r.key("enter")
		lastRequest(t, r, "CreateStorage", &req)
		if r.calls("CreateStorage") != 2 || req.GetValidateOnly() || req.GetStorage().GetDirectory().GetRoot() != "fast" || req.GetStorage().GetDirectory().GetPath() != "cold" {
			t.Fatalf("the save sent %d CreateStorage, last %v", r.calls("CreateStorage"), &req)
		}
		r.expect("Storage cold", "$ nopacs storage show lab1 cold")
		r.expect("storage cold added")
	})
}

// TestStorageAddEscBeforeAddSavesNothing guards that leaving the flow before
// Add, from the form, from the steps and by Cancel, saves nothing.
func TestStorageAddEscBeforeAddSavesNothing(t *testing.T) {
	r := storageRig(t, 100, 30)
	r.key("a")
	r.put(lblName, "cold")
	r.pick(lblRoot, "fast")
	r.submit()
	r.expect("> Add")
	r.key("esc")
	r.expect("Add a storage to lab1")
	r.key("esc")
	r.expect("what you typed is lost if you leave")
	r.key("esc")
	r.expect("Storages of lab1")
	res, err := r.m.c.client.Storages.ListStorages(t.Context(), &v1.ListStoragesRequest{Tenant: "lab1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range res.GetStorages() {
		if st.GetName() == "cold" {
			t.Fatalf("esc saved the storage: %v", st)
		}
	}
	if n := r.calls("CreateStorage"); n != 1 {
		t.Errorf("%d CreateStorage, want only the test", n)
	}
}

// TestStorageAddFailedStepIsNamedAndAddAnywayIsConfirmed guards a root that
// cannot be written: the steps name the write step and the server's words,
// Add anyway is its own choice behind a confirmation naming the failed step,
// and no leaves the storage unsaved.
func TestStorageAddFailedStepIsNamedAndAddAnywayIsConfirmed(t *testing.T) {
	r := storageRig(t, 100, 30)
	r.key("a")
	r.put(lblName, "stuck")
	r.pick(lblRoot, "fast")
	r.put(lblPath, "unwritable")
	r.submit()
	r.expect("The step write failed; nothing is saved.", "failed", "skipped", "Add anyway")
	r.refuse("> Add ")
	r.key("down", "enter")
	r.expect("The test failed at the step write", "Add the storage anyway?", "[no]")
	r.submit()
	if n := r.calls("CreateStorage"); n != 1 {
		t.Fatalf("a no saved: %d CreateStorage", n)
	}
	r.key("enter")
	r.pick("Save anyway", "yes")
	r.submit()
	r.expect("Storage stuck")
	if n := r.calls("CreateStorage"); n != 2 {
		t.Errorf("%d CreateStorage after yes, want 2", n)
	}
}

// TestStorageS3SecretIsNeverShown guards an S3 storage: the endpoint is a
// picker when the installation lists endpoints, the secret key is drawn as
// stars and never reaches a frame or the command, which names a file for it.
func TestStorageS3SecretIsNeverShown(t *testing.T) {
	r := storageRig(t, 120, 40)
	setInstallation(t, r, "storage.s3-endpoints", "https://s3.example.org")
	r.key("a")
	r.pick("Type", storageS3)
	r.put(lblName, "bucket1")
	r.expect("Endpoint", "Secret key")
	r.pick(lblEndpoint, "https://s3.example.org")
	r.put(lblBucket, "archive")
	r.put(lblAccessKey, "AKIAFAKE")
	r.put(lblSecretKey, "very-secret-words")
	r.expect("*****************")
	r.refuse("very-secret-words")
	f := r.formOnTop()
	if cmd := f.cmdOf(f); !strings.Contains(cmd, "--credential-file FILE") || !strings.Contains(cmd, "--access-key-id AKIAFAKE") || strings.Contains(cmd, "very-secret") {
		t.Errorf("the command is %q: it must name a file for the secret and never hold it", cmd)
	}
	r.submit()
	r.expect("> Add")
	r.key("enter")
	var req v1.CreateStorageRequest
	lastRequest(t, r, "CreateStorage", &req)
	s3 := req.GetStorage().GetS3()
	if s3.GetBucket() != "archive" || s3.GetEndpoint() != "https://s3.example.org" || s3.GetSecretAccessKey() != "very-secret-words" {
		t.Errorf("the storage sent is not what was typed: %v", s3.GetBucket())
	}
	for i, f := range r.frames {
		if strings.Contains(f, "very-secret") {
			t.Errorf("frame %d, of %s, shows the secret key", i, r.tops[i])
		}
	}
}

// TestStorageChangeSendsTheEtagAndOnlyWhatChanged guards the change of a
// storage: the form starts at what it holds (the secret masked), the test and
// the save name only the changed path, the save carries the etag it was read
// with and a stale etag says the storage changed since it was opened.
func TestStorageChangeSendsTheEtagAndOnlyWhatChanged(t *testing.T) {
	r := storageRig(t, 100, 30)
	r.key("a")
	r.put(lblName, "cold")
	r.pick(lblRoot, "fast")
	r.submit()
	r.key("enter")
	r.expect("Storage cold")
	r.key("e")
	r.expect("Change storage cold", "$ nopacs storage update lab1 cold --test-only")
	r.submit()
	r.expect("nothing changed")
	r.put(lblCapacity, "2TiB")
	r.submit()
	r.expect("$ nopacs storage update lab1 cold --capacity 2TiB --if-match")
	var req v1.UpdateStorageRequest
	lastRequest(t, r, "UpdateStorage", &req)
	if !req.GetValidateOnly() || !slices.Equal(req.GetUpdateMask().GetPaths(), []string{"capacity_bytes"}) {
		t.Fatalf("the test was %v", &req)
	}
	// Another admin changes the storage while this one looks at the steps.
	r.fake.Now = func() time.Time { return fixedNow.Add(time.Hour) }
	if _, err := r.m.c.client.Storages.UpdateStorage(t.Context(), &v1.UpdateStorageRequest{Tenant: "lab1",
		Storage: &v1.Storage{Name: "cold", CapacityBytes: 1 << 40}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"capacity_bytes"}}}); err != nil {
		t.Fatal(err)
	}
	r.key("enter")
	r.expect("changed since you opened it", "Read it again")
	r.key("enter")
	r.expect("Change storage cold")
}

// TestStorageUseWords guards how the server's count of what names a storage
// reads: receivers, routes, replicas and the archived bytes each have a
// phrase, and a storage nothing names has none.
func TestStorageUseWords(t *testing.T) {
	if got := storageUseWords(&v1.StorageUses{}); len(got) != 0 {
		t.Errorf("an unused storage reads %q", got)
	}
	got := strings.Join(storageUseWords(&v1.StorageUses{Receivers: []string{"scanner1"}, RoutingReceivers: []string{"deid"}, Replicas: []string{"mirror"}, ArchivedBytes: 3 << 20, ArchivedSeries: 4}), "; ")
	for _, want := range []string{"receiver scanner1", "a route of receiver deid", "replica mirror", "3.0 MiB of archived files in 4 series"} {
		if !strings.Contains(got, want) {
			t.Errorf("the uses read %q, want %q in it", got, want)
		}
	}
}

// TestStorageRemoveSaysWhatUsesIt guards the remove of a storage: the screen
// lists the receivers and the replicas that name it, as the server counted
// them in GetStorage, before the name is typed; a storage nothing names says so.
func TestStorageRemoveSaysWhatUsesIt(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addPeers(f)
			f.CreateStorage("lab1", &v1.Storage{Name: "mirror", ReplicaOf: "main"})
			f.CreateStorage("lab1", &v1.Storage{Name: "spare"})
		})
		r.key("1", "enter", "o", "d")
		r.expect("Delete storage main", "In use by", "receiver scanner1", "replica mirror", "$ nopacs storage delete lab1 main --yes")
		r.refuse("Counted here")
		r.key("esc", "down", "down", "d")
		r.expect("Delete storage spare", "No receiver, route or replica names it")
		r.refuse("Counted here")
		r.typeText("spare")
		r.key("enter")
		r.expect("storage spare removed")
	})
}

// TestStorageActionsFollowTheRole guards that a reader sees the storages and
// is offered no add, change or remove, and that a masked admin, whom the server
// refuses a new place for bytes, is offered neither add nor change.
func TestStorageActionsFollowTheRole(t *testing.T) {
	r := newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_READER}}, addPeers)
	r.key("enter", "enter", "o")
	r.expect("Storages of lab1")
	helpOf(r, "Storages of lab1")
	r.refuse("e  change", "d  remove", "a  add")
	r = newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(addPeers))
	r.key("enter", "enter", "o")
	helpOf(r, "Storages of lab1")
	r.expect("remove")
	r.refuse("e  change", "a  add")
}

// TestStorageScreenOffersTestChangeReplicaAndRemove guards the storage's own
// screen: its actions, and that a replica of it is attached with this storage
// already chosen as the primary.
func TestStorageScreenOffersTestChangeReplicaAndRemove(t *testing.T) {
	r := newRig(t, 120, 40, addPeers)
	r.key("1", "enter", "o", "enter")
	r.expect("Storage main", "t test", "e change", "a add a replica of it", "d remove")
	r.key("a")
	r.expect("Attach a replica to lab1")
	f := r.formOnTop()
	if got := f.valueOf("Primary"); got != "main" {
		t.Errorf("the primary is %q, want main chosen already", got)
	}
}
