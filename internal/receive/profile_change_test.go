// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"sync/atomic"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestProfileChangedDuringAReceptionLeavesEachFileWhole guards a receiver
// whose profile version is changed while a study is being archived (after
// its first file is de-identified, so the series after it are read under
// the new version): every file
// is archived, de-identified, by one version or the other as its own
// record says, never by neither and never by a mix of the two, and the
// version an instance records is the one whose rule shows in its bytes.
// The second version also removes the slice thickness, which the first
// keeps, so the bytes tell which version made them.
func TestProfileChangedDuringAReceptionLeavesEachFileWhole(t *testing.T) {
	// The profile is changed from inside the pipeline, right after the first
	// file has been de-identified under the first version: the files after it
	// are then read under the second, and the first is not.
	var e *env
	var changed atomic.Bool
	var changeErr atomic.Value
	second := tenant.ProfileRef{Name: "research", Version: 2}
	doc := basicProfile()
	doc.Rules = append(doc.Rules, &v1.ProfileRule{Name: "drop-thickness",
		Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "SliceThickness"}},
		Action:   &v1.ProfileAction{Kind: &v1.ProfileAction_Remove{Remove: &v1.RemoveAction{}}}})
	e = newEnv(t, envOptions{deid: &deidOptions{}, workers: 1, hook: func(point string) {
		if point != "archive.after-deid" || !changed.CompareAndSwap(false, true) {
			return
		}
		if _, err := e.store.UpdateReceiver(e.ctx, tenant.Receiver{Name: "dimse", Profile: second},
			[]tenant.ReceiverField{tenant.FieldDeidentification}, e.p.now(), e.audit(), nil); err != nil {
			changeErr.Store(err)
		}
		// A receiver's configuration is read again after receiverTTL.
		e.clock.Advance(2 * receiverTTL)
	}})
	e.storeProfile(second, doc)

	e.send(studyFiles...)
	rs := e.settle(1)
	if err, _ := changeErr.Load().(error); err != nil {
		t.Fatalf("the receiver's profile could not be changed: %v", err)
	}
	if !changed.Load() {
		t.Fatal("the profile was never changed: no file reached the end of its de-identification")
	}
	if len(rs) != 1 || !done(rs[0]) || rs[0].Counts.FilesArchived != int64(len(studyFiles)) {
		t.Fatalf("receptions %+v, want one done with every file archived", rs)
	}
	if n := len(e.held()); n != 0 {
		t.Fatalf("%d files held for a profile changed under them", n)
	}
	objs := archivedObjects(t, e, rs[0])
	var byFirst, bySecond int
	for _, n := range studyFiles {
		b := corpus(t, n)
		_, _, in := fileUIDs(t, b)
		obj, ok := objs[remapped(in)]
		if !ok {
			t.Fatalf("%s is not archived", n)
		}
		if bytes.Contains(obj, []byte("Doe^Peter")) || bytes.Contains(obj, []byte("98890234")) {
			t.Errorf("%s holds an original value", n)
		}
		h, err := header.Read(bytes.NewReader(obj), int64(len(obj)))
		if err != nil {
			t.Fatal(err)
		}
		_, has := h.Lookup(0x00180050) // Slice Thickness
		ref, err := e.store.(tenant.Profiles).InstanceProfile(e.ctx, remapped(in))
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case ref == testProfile && has:
			byFirst++
		case ref == second && !has:
			bySecond++
		default:
			t.Errorf("%s records profile %v, and its slice thickness is present: %v", n, ref, has)
		}
	}
	t.Logf("%d files de-identified by the first version, %d by the second", byFirst, bySecond)
	if byFirst+bySecond != len(studyFiles) || byFirst == 0 || bySecond == 0 {
		t.Errorf("%d by the first version and %d by the second, want every file by one of them and both versions used", byFirst, bySecond)
	}
}
