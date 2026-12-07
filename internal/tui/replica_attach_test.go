// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// attachSetup is a tenant with a primary main that holds 3 GB, its replica
// copy, an empty storage spare, a storage full that holds archived bytes, and
// a storage named that is empty but named by a receiver.
func attachSetup(f *fakeserver.Server) {
	replicaSetup(f)
	f.CreateStorage("t000", &v1.Storage{Name: "full"})
	f.CreateStorage("t000", &v1.Storage{Name: "named"})
	f.CreateReceiver("t000", &v1.Receiver{Name: "raw", Storage: "named"})
	f.SetStatusCounts("t000", &v1.TenantCounts{Series: 42, Instances: 4200})
	f.SetStorageStatus("t000", "main", func(s *v1.StorageStatus) { s.UsedBytes = 3 << 30 })
	f.SetStorageStatus("t000", "full", func(s *v1.StorageStatus) { s.UsedBytes = 5 << 20 })
}

// TestAttachOffersOnlyEmptyStoragesNamedByNoReceiverAndSaysWhy guards the
// Storage picker of the attach form: the server's attach has no dry run, so
// the program offers only a storage that is no replica, is named by no
// receiver and holds no archived byte, and the form lists each storage it
// leaves out with its reason; the primary picker offers only storages that can
// be copied.
func TestAttachOffersOnlyEmptyStoragesNamedByNoReceiverAndSaysWhy(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, attachSetup)
		openReplicas(r)
		r.key("a")
		r.expect("Attach a replica to t000", "Left out of the Storage list")
		f := r.formOnTop()
		if got := f.fields[0].choices; !slices.Equal(got, []string{"spare"}) {
			t.Fatalf("the storages offered to become a replica are %v, want only spare", got)
		}
		if got := f.fields[1].choices; slices.Contains(got, "copy") || !slices.Contains(got, "main") || !slices.Contains(got, "spare") {
			t.Fatalf("the primaries offered are %v: a replica cannot be copied, the others can", got)
		}
		r.expectJoined("full: it holds 5.0 MiB of archived files", "named: receiver raw names it", "copy: it is a replica of main already")
		wantCommand(r, "nopacs replica attach t000 spare --primary PRIMARY")
	})
}

// TestAttachShowsASummaryCountedHereAndRefusesAStorageThatFilledMeanwhile
// guards the attach's preview: after the form a summary counts what the copy
// reads (the primary's bytes and the tenant's series and instances, from the
// tenant's status) and says it was counted here, nothing is attached until the
// summary is confirmed, leaving it attaches nothing, and a storage that
// received bytes after the form was opened is refused at once with its reason.
func TestAttachShowsASummaryCountedHereAndRefusesAStorageThatFilledMeanwhile(t *testing.T) {
	r := newRig(t, 120, 40, attachSetup)
	openReplicas(r)
	r.key("a")
	r.focus("Primary")
	r.typeText("main")
	r.key("enter")
	r.submit()
	r.expect("Attach spare as a replica of main", "What will be copied", "Series in the tenant", "42", "Instances in the tenant", "4,200", "3.0 GiB",
		"counted by this program", "nopacs replica attach t000 spare --primary main")
	// The summary is the preview: the attach has no dry run, so none is sent.
	if r.calls("AttachReplica") != 0 {
		t.Fatalf("an attach was sent before the summary was confirmed")
	}
	r.key("x")
	r.expect("Replicas of t000")
	if r.calls("AttachReplica") != 0 {
		t.Fatalf("an attach was sent by leaving the summary")
	}

	// The storage receives bytes while the form is open: the summary refuses.
	r.key("a")
	r.focus("Primary")
	r.typeText("main")
	r.key("enter")
	r.fake.SetStorageStatus("t000", "spare", func(s *v1.StorageStatus) { s.UsedBytes = 1 << 20 })
	r.submit()
	r.expect("cannot become a replica now: it holds 1.0 MiB of archived files", "Attach a replica to t000")
	if r.calls("AttachReplica") != 0 {
		t.Fatalf("an attach was sent for a storage that holds bytes")
	}
}

// TestAttachFromAStorageScreenPresetsItAsThePrimary guards the other end of
// the attach: opened from a storage's own screen, the form has that storage
// as the primary; a storage that cannot be copied (a replica) is not preset
// and the form says why.
func TestAttachFromAStorageScreenPresetsItAsThePrimary(t *testing.T) {
	r := newRig(t, 120, 40, attachSetup)
	r.key("1", "enter", "o", "down", "down", "enter")
	r.expect("Storage main")
	r.key("a")
	r.expect("Attach a replica to t000")
	f := r.formOnTop()
	if got := f.valueOf("Primary"); got != "main" {
		t.Fatalf("the primary is %q, want main chosen already", got)
	}
	wantCommand(r, "nopacs replica attach t000 spare --primary main")

	set := choiceSet{storageList: []*v1.Storage{{Name: "main"}, {Name: "copy", ReplicaOf: "main"}, {Name: "spare"}}}
	g := newAttachReplica(r.m.c, "t000", "copy", set).(formScreen)
	if got := g.valueOf("Primary"); got != "" {
		t.Fatalf("a replica was preset as the primary: %q", got)
	}
	if !slices.ContainsFunc(g.intro, func(l string) bool { return strings.Contains(l, "copy cannot be copied") }) {
		t.Fatalf("the form does not say why copy is not preset: %v", g.intro)
	}
}
