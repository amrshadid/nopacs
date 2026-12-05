// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

var (
	keepAction  = &v1.ProfileAction{Kind: &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}}
	uidAction   = &v1.ProfileAction{Kind: &v1.ProfileAction_Uid{Uid: &v1.UidAction{}}}
	shiftAction = &v1.ProfileAction{Kind: &v1.ProfileAction_Shift{Shift: &v1.ShiftAction{}}}
	emptyAction = &v1.ProfileAction{Kind: &v1.ProfileAction_Empty{Empty: &v1.EmptyAction{}}}
)

// textAt reads a top-level element's text, its padding removed, and whether
// the file holds it.
func textAt(t *testing.T, b []byte, at tag.Tag) (string, bool) {
	t.Helper()
	h, err := header.ReadWithin(bytes.NewReader(b), int64(len(b)), header.MaxHeader)
	if err != nil {
		t.Fatal(err)
	}
	ds, _, _, err := h.Dataset(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	elem, ok := ds.Get(at)
	if !ok {
		return "", false
	}
	v, _ := elem.Bytes()
	return strings.TrimRight(string(v), "\x00 "), true
}

// receivedUnder de-identifies the corpus file by en, as a reception under
// that version writes it.
func receivedUnder(t *testing.T, en *engine.Engine) []byte {
	t.Helper()
	o := TrialOptions{Keys: testDeidKeys, HeaderLimit: header.MaxHeader, Check: func(n int64) Checker { return check.New(check.Options{MaxFileBytes: n}) }}
	tr, err := TryFile(t.Context(), en, corpus(t, "ct5n-2062.dcm"), engine.Reception{}, o)
	if err != nil || tr.Hold != nil || tr.Written == nil {
		t.Fatalf("the version holds the corpus file: %+v %v", tr.Hold, err)
	}
	return tr.Written
}

// keyedOptions are tightenOptions with the newer engine under the tenant's
// keys and the series' patient label.
func keyedOptions(patient string) TightenOptions {
	o := tightenOptions()
	o.Keyed, o.PatientLabel = true, patient
	return o
}

// TestTightenFileHashesAndRemapsWhatTheOlderKept guards keyed tightening: an
// element the older version kept as received (Filter Type, Frame of
// Reference UID), which the newer version hashes or remaps, is made from the
// archived value under the tenant's keys and comes out exactly as a
// reception under the newer version writes it, with the value received gone
// from the file; without the tenant's keys the same file is held as needing
// the original.
func TestTightenFileHashesAndRemapsWhatTheOlderKept(t *testing.T) {
	v1ref, v2ref := tenant.ProfileRef{Name: "research", Version: 1}, tenant.ProfileRef{Name: "research", Version: 2}
	older := tightenEngine(t, v1ref, tightenRule("filter", "FilterType", keepAction), tightenRule("frame", "FrameOfReferenceUID", keepAction))
	newer := tightenEngine(t, v2ref, tightenRule("filter", "FilterType", hashAction), tightenRule("frame", "FrameOfReferenceUID", uidAction))
	archived := archivedByV1(t, older)
	filterTag, frameTag := tag.New(0x0018, 0x1160), tag.New(0x0020, 0x0052)
	receivedFilter, ok := textAt(t, archived, filterTag)
	receivedFrame, ok2 := textAt(t, archived, frameTag)
	if !ok || !ok2 || receivedFilter == "" || receivedFrame == "" {
		t.Fatal("the older version kept no Filter Type or Frame of Reference UID, so there is nothing to tighten")
	}
	got, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{}, keyedOptions(""))
	if err != nil || got.Hold != nil || got.Written == nil {
		t.Fatalf("a keyed tightening of kept values: hold %+v err %v", got.Hold, err)
	}
	direct := receivedUnder(t, newer)
	for _, at := range []tag.Tag{filterTag, frameTag} {
		want, _ := textAt(t, direct, at)
		have, _ := textAt(t, got.Written, at)
		if have == "" || have != want {
			t.Errorf("%v is %q after the re-run, want %q as a reception under the newer version writes it", at, have, want)
		}
	}
	for _, v := range []string{receivedFilter, receivedFrame} {
		if bytes.Contains(got.Written, []byte(v)) {
			t.Errorf("the new revision still holds a value received")
		}
	}
	unkeyed, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{}, tightenOptions())
	if err != nil || unkeyed.Hold == nil || unkeyed.Hold.Details["cause"] != TightenNeedsOriginal || unkeyed.Written != nil {
		t.Fatalf("without the tenant's keys: hold %+v written %v err %v", unkeyed.Hold, unkeyed.Written != nil, err)
	}
}

// TestTightenFileHoldsAKeyedActionTheArchiveCannotGive guards the bounds of
// keyed tightening, with the tenant's keys: a hash of an element the older
// version replaced (its archived value is not the value received), a shifted
// date (keyed by the patient's identity, which the archive no longer
// holds), and a hash of the top-level Patient ID (taken over that identity)
// each hold the file as needing the original, and nothing is written.
func TestTightenFileHoldsAKeyedActionTheArchiveCannotGive(t *testing.T) {
	v1ref, v2ref := tenant.ProfileRef{Name: "research", Version: 1}, tenant.ProfileRef{Name: "research", Version: 2}
	replaceX := &v1.ProfileAction{Kind: &v1.ProfileAction_Replace{Replace: &v1.ReplaceAction{Value: &v1.ReplaceAction_Constant{Constant: "X"}}}}
	cases := []struct {
		name         string
		older, newer []*v1.ProfileRule
	}{
		{"a hash of a replaced value", []*v1.ProfileRule{tightenRule("filter", "FilterType", replaceX)},
			[]*v1.ProfileRule{tightenRule("filter", "FilterType", hashAction)}},
		{"a shift of a kept date", []*v1.ProfileRule{tightenRule("acq", "AcquisitionDate", keepAction)},
			[]*v1.ProfileRule{tightenRule("acq", "AcquisitionDate", shiftAction)}},
		{"a hash of a kept Patient ID", []*v1.ProfileRule{tightenRule("id", "PatientID", keepAction)},
			[]*v1.ProfileRule{tightenRule("id", "PatientID", hashAction)}},
	}
	for _, c := range cases {
		older := tightenEngine(t, v1ref, c.older...)
		newer := tightenEngine(t, v2ref, c.newer...)
		archived := archivedByV1(t, tightenEngine(t, v1ref))
		// The archived file holds a date of its own the older version kept,
		// and the Patient ID it kept, as such a version archives them.
		archived = rewrite(t, archived, "", func(ds *dataset.Dataset) {
			_ = ds.SetTextValue(tag.New(0x0008, 0x0022), "DA", "20200214")
			_ = ds.SetTextValue(tag.New(0x0010, 0x0020), "LO", "98890234")
		})
		got, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{Patient: "pat-7"}, keyedOptions("pat-7"))
		if err != nil || got.Hold == nil || got.Hold.Details["cause"] != TightenNeedsOriginal || got.Written != nil {
			t.Errorf("%s: hold %+v written %v err %v, want held as %s", c.name, got.Hold, got.Written != nil, err, TightenNeedsOriginal)
		}
	}
}

// TestTightenFileWritesThePatientLabelInAnEmptiedPatientID guards the Patient
// ID of a re-run's new revision: one the older version hashed and the newer
// empties holds the series' patient label, the hash gone; one archived empty
// takes the label when the file is rewritten for another element; one that
// already holds the label and that the newer version empties again is no
// change (and no residual value); a label a naming rule made from the hash,
// which holds it, is written without a residual hold; a label longer than LO
// holds is written in its short form.
func TestTightenFileWritesThePatientLabelInAnEmptiedPatientID(t *testing.T) {
	v1ref, v2ref := tenant.ProfileRef{Name: "research", Version: 1}, tenant.ProfileRef{Name: "research", Version: 2}
	idTag := tag.New(0x0010, 0x0020)

	hashed := tightenEngine(t, v1ref, tightenRule("id", "PatientID", hashAction))
	archived := archivedByV1(t, hashed)
	hash, _ := textAt(t, archived, idTag)
	if hash == "" {
		t.Fatal("the older version left no hashed Patient ID")
	}
	emptyID := tightenEngine(t, v2ref, tightenRule("id", "PatientID", emptyAction))
	got, err := TightenFile(t.Context(), emptyID, hashed, archived, engine.Reception{}, keyedOptions("pat-7"))
	if err != nil || got.Hold != nil || got.Written == nil {
		t.Fatalf("a hashed Patient ID emptied: hold %+v err %v", got.Hold, err)
	}
	if id, _ := textAt(t, got.Written, idTag); id != "pat-7" || bytes.Contains(got.Written, []byte(hash)) {
		t.Errorf("the new revision's Patient ID is %q (hash kept %v), want the label", id, bytes.Contains(got.Written, []byte(hash)))
	}

	// A label a naming rule made from the hash holds it: the hash is the
	// archive's own value, not one received, and is written as the label.
	fromHash := "pat-" + strings.ToLower(hash)
	got, err = TightenFile(t.Context(), emptyID, hashed, archived, engine.Reception{}, keyedOptions(fromHash))
	if err != nil || got.Hold != nil || got.Written == nil {
		t.Fatalf("a hashed Patient ID emptied under a label made from the hash: hold %+v err %v", got.Hold, err)
	}
	if id, _ := textAt(t, got.Written, idTag); id != fromHash {
		t.Errorf("the new revision's Patient ID is %q, want the label %q", id, fromHash)
	}

	plain := tightenEngine(t, v1ref)
	empty := archivedByV1(t, plain)
	if id, _ := textAt(t, empty, idTag); id != "" {
		t.Fatalf("the archived file's Patient ID is %q, want it empty", id)
	}
	kvp := tightenEngine(t, v2ref, tightenRule("kvp", "KVP", removeAction))
	got, err = TightenFile(t.Context(), kvp, plain, empty, engine.Reception{}, keyedOptions("pat-7"))
	if err != nil || got.Written == nil {
		t.Fatalf("a KVP removed: hold %+v err %v", got.Hold, err)
	}
	if id, _ := textAt(t, got.Written, idTag); id != "pat-7" {
		t.Errorf("the rewritten file's Patient ID is %q, want the label", id)
	}

	labeled := rewrite(t, empty, "", func(ds *dataset.Dataset) { _ = ds.SetTextValue(idTag, "LO", "pat-7") })
	again := tightenEngine(t, v2ref, tightenRule("id", "PatientID", removeAction))
	got, err = TightenFile(t.Context(), again, plain, labeled, engine.Reception{}, keyedOptions("pat-7"))
	if err != nil || got.Hold != nil || got.Written != nil || len(got.Changes) != 0 {
		t.Errorf("the label emptied again: changes %+v hold %+v written %v err %v, want no change", got.Changes, got.Hold, got.Written != nil, err)
	}
	both := tightenEngine(t, v2ref, tightenRule("id", "PatientID", removeAction), tightenRule("kvp", "KVP", removeAction))
	got, err = TightenFile(t.Context(), both, plain, labeled, engine.Reception{}, keyedOptions("pat-7"))
	if err != nil || got.Hold != nil || got.Written == nil || len(got.Changes) != 1 || got.Changes[0].Tag != 0x00180060 {
		t.Fatalf("the label emptied again beside KVP: changes %+v hold %+v written %v err %v, want KVP alone changed", got.Changes, got.Hold,
			got.Written != nil, err)
	}
	if id, _ := textAt(t, got.Written, idTag); id != "pat-7" {
		t.Errorf("the Patient ID is %q, want the label kept", id)
	}

	long := strings.Repeat("p", 90)
	got, err = TightenFile(t.Context(), kvp, plain, empty, engine.Reception{}, keyedOptions(long))
	if err != nil || got.Written == nil {
		t.Fatalf("a long label: hold %+v err %v", got.Hold, err)
	}
	if id, _ := textAt(t, got.Written, idTag); id != PatientIDOfLabel(long) || len(id) != maxLO {
		t.Errorf("a long label is written as %q, want its short form %q", id, PatientIDOfLabel(long))
	}
}
