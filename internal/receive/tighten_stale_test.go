// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"encoding/binary"
	"slices"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// reran runs newer over an archived file of older, whose patient the catalog
// knows as pat-7, and fails when it is held.
func reran(t *testing.T, newer, older *engine.Engine, archived []byte, o TightenOptions) Tightened {
	t.Helper()
	got, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{Patient: "pat-7"}, o)
	if err != nil || got.Hold != nil {
		t.Fatalf("hold %+v err %v", got.Hold, err)
	}
	return got
}

// wantUnchanged fails when a run of the file's own version changes it.
func wantUnchanged(t *testing.T, en *engine.Engine, file []byte, o TightenOptions) Tightened {
	t.Helper()
	got := reran(t, en, en, file, o)
	if got.Written != nil || len(got.Changes) != 0 {
		t.Errorf("the file's own version changed %+v, want nothing", got.Changes)
	}
	return got
}

// TestTightenFileComparesAReportWithItsOwnVersion guards a structured
// report archived with items that the same version removes today (PS3.15
// Table E.3.4-1): a history under a code since retired and an
// organization's name. A re-run to that very version takes both out,
// leaves the note between them as it was, and run again changes nothing.
func TestTightenFileComparesAReportWithItsOwnVersion(t *testing.T) {
	const history, org = "fell at Elm Street 4", "Saint Example Hospital"
	bases := []string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")}
	keep := func(value string) *v1.ProfileRule {
		return &v1.ProfileRule{Name: "keep-" + value, Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_ContentItem{
			ContentItem: &v1.ContentItemSelector{Scheme: "DCM", Value: value, ValueType: "TEXT"}}}, Action: keepAction}
	}
	ref := tenant.ProfileRef{Name: "research", Version: 1}
	// The earlier build is stood for by rules that keep the two items.
	archived := archivedBy(t, tightenEngineOver(t, ref, bases, keep("121060"), keep("121009")), report(t, "ACME",
		srItem(t, "121060", "DCM", "TEXT", element{0x0040A160, "UT", history}),
		srItem(t, "121206", "DCM", "TEXT", element{0x0040A160, "UT", "a note"}),
		srItem(t, "121009", "DCM", "TEXT", element{0x0040A160, "UT", org})))
	if got := contentTexts(t, archived); len(got) != 3 {
		t.Fatalf("the earlier build archived the items %v, want all three", got)
	}
	en := tightenEngineOver(t, ref, bases)
	tightenedTo(t, en, en, archived, "121206=a note", history, org)
	wantUnchanged(t, en, reran(t, en, en, archived, tightenOptions()).Written, tightenOptions())
}

// TestTightenFileWritesADoseReportThatKeepsItsDevice guards a re-run over a
// dose report whose device's UID the profile keeps in one item (121012) and
// takes out in another an earlier build left (under Device Role in Procedure,
// 113876): the item goes, the kept UID moves up its sequence and does not hold
// the file, and a second run changes nothing. The same UID in a description
// still holds it.
func TestTightenFileWritesADoseReportThatKeepsItsDevice(t *testing.T) {
	const device = "1.2.840.99999.40.7"
	bases := []string{profile.AnnexE("basic"), profile.AnnexE("retain-device-identity")}
	keep := func(value, valueType string) *v1.ProfileRule {
		return &v1.ProfileRule{Name: "keep-" + value, Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_ContentItem{
			ContentItem: &v1.ContentItemSelector{Scheme: "DCM", Value: value, ValueType: valueType}}}, Action: keepAction}
	}
	ref := tenant.ProfileRef{Name: "research", Version: 1}
	uid := func() *dataset.Dataset {
		return srItem(t, "121012", "DCM", "UIDREF", element{0x0040A124, "UI", device})
	}
	role := built(t, element{0x00080100, "SH", "113859"}, element{0x00080102, "SH", "DCM"}, element{0x00080104, "LO", "Irradiating Device"})
	received := report(t, "ACME",
		srItem(t, "113876", "DCM", "CODE", element{0x0040A168, "SQ", []*dataset.Dataset{role}}, element{0x0040A730, "SQ", []*dataset.Dataset{uid()}}),
		uid())
	archived := archivedBy(t, tightenEngineOver(t, ref, bases, keep("113876", "CODE"), keep("121012", "UIDREF")), received)
	if n := bytes.Count(archived, []byte(device)); n != 2 {
		t.Fatalf("the earlier build archived the UID %d times, want both", n)
	}
	en := tightenEngineOver(t, ref, bases)
	got := reran(t, en, en, archived, tightenOptions())
	if got.Hold != nil || got.Written == nil {
		t.Fatalf("hold %+v, written %v: want the item taken out", got.Hold, got.Written != nil)
	}
	if n := bytes.Count(got.Written, []byte(device)); n != 1 || bytes.Contains(got.Written, []byte("113876")) {
		t.Errorf("the UID is in the file %d times, want the kept one alone, without the device's role (113876)", n)
	}
	wantUnchanged(t, en, got.Written, tightenOptions())

	described := rewrite(t, archived, "", func(ds *dataset.Dataset) {
		_ = ds.SetTextValue(tag.New(0x0008, 0x1040), "LO", "room of "+device)
	})
	keepText := tightenRule("department", "InstitutionalDepartmentName", keepAction)
	en = tightenEngineOver(t, ref, bases, keepText)
	held, err := TightenFile(t.Context(), en, en, described, engine.Reception{}, tightenOptions())
	if err != nil || held.Hold == nil {
		t.Errorf("hold %+v err %v, want the copy in a kept text to hold the file", held.Hold, err)
	}
}

// TestTightenFileMakesNoKeyedValueTwice guards the values the archive made:
// over a file with a hash, remapped UIDs and a shifted date, a newer
// version that only removes KVP leaves each to the byte, and its own run
// over the new revision changes nothing. That a date the archive shifted is
// not told from one left as received is said, not passed over.
func TestTightenFileMakesNoKeyedValueTwice(t *testing.T) {
	bases := []string{"nopacs/longitudinal:1"}
	rules := append(basicProfile().Rules, tightenRule("station", "StationName", hashAction))
	older := tightenEngineOver(t, tenant.ProfileRef{Name: "long", Version: 1}, bases, rules...)
	newer := tightenEngineOver(t, tenant.ProfileRef{Name: "long", Version: 2}, bases, append(slices.Clone(rules), tightenRule("kvp", "KVP", removeAction))...)
	received := rewrite(t, corpus(t, "ct5n-2062.dcm"), "", func(ds *dataset.Dataset) {
		_ = ds.SetTextValue(tag.New(0x0008, 0x1010), "SH", "CT-ROOM-4")
	})
	archived := archivedBy(t, older, received)
	got := reran(t, newer, older, archived, keyedOptions("pat-7"))
	if got.Written == nil {
		t.Fatal("KVP was not taken out")
	}
	for _, at := range []tag.Tag{tag.New(0x0008, 0x1010), tag.New(0x0008, 0x0018), tag.New(0x0020, 0x000D), tag.New(0x0020, 0x000E),
		tag.New(0x0020, 0x0052), tag.New(0x0008, 0x0020), tag.New(0x0008, 0x0022)} {
		was, _ := textAt(t, archived, at)
		now, _ := textAt(t, got.Written, at)
		if in, _ := textAt(t, received, at); was == "" || was == in {
			t.Fatalf("%s is archived as %q, want a value the archive made of %q", at, was, in)
		}
		if now != was {
			t.Errorf("%s was %q and became %q", at, was, now)
		}
	}
	again := wantUnchanged(t, newer, got.Written, keyedOptions("pat-7"))
	if !slices.Contains(again.Unjudged, "shift") {
		t.Errorf("unjudged %v, want the shifted dates said", again.Unjudged)
	}
}

// TestTightenFileHoldsADateNeverShifted guards a file archived with its
// dates as received though its version shifts them today: every shift
// records Longitudinal Temporal Information Modified MODIFIED (PS3.15
// E.3.6), and the file does not, so the date is the one received. No shift
// can be made without the patient's identity, so the file is held, never
// called unchanged.
func TestTightenFileHoldsADateNeverShifted(t *testing.T) {
	ref := tenant.ProfileRef{Name: "research", Version: 1}
	date := func(a *v1.ProfileAction) *engine.Engine {
		return tightenEngine(t, ref, tightenRule("acquired", "AcquisitionDate", a))
	}
	archived := archivedBy(t, date(keepAction), rewrite(t, corpus(t, "ct5n-2062.dcm"), "", func(ds *dataset.Dataset) {
		_ = ds.SetTextValue(tag.New(0x0008, 0x0022), "DA", "20200314")
	}))
	en := date(shiftAction)
	got, err := TightenFile(t.Context(), en, en, archived, engine.Reception{Patient: "pat-7"}, keyedOptions("pat-7"))
	if err != nil || got.Hold == nil || got.Hold.Details["cause"] != TightenNeedsOriginal || got.Hold.Details["action"] != "shift" {
		t.Errorf("hold %+v err %v, want the shift to need the original", got.Hold, err)
	}
}

// TestTightenFileClearsAnOverlayLeft guards an image in which an earlier
// build left an overlay embedded in the samples (PS3.5 8.1.2) that its
// version takes out: a re-run to that very version clears the bit, where the
// pixels are known to be those received, and finds nothing to clear in the
// new revision; where they are not known it holds the image. Under a version
// whose rules keep the overlay's description, which then says the same of a
// bit cleared already, nothing is cleared again and that is said.
func TestTightenFileClearsAnOverlayLeft(t *testing.T) {
	ref, basic := tenant.ProfileRef{Name: "research", Version: 1}, []string{profile.AnnexE("basic")}
	en := tightenEngineOver(t, ref, basic)
	// The earlier build is stood for by a rule that keeps the overlay.
	archived := archivedBy(t, tightenEngineOver(t, ref, basic,
		&v1.ProfileRule{Name: "overlay", Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Path{Path: "60003000"}}, Action: keepAction}), overlayImage(t))
	got := reran(t, en, en, archived, (&askedPixels{}).options())
	if got.Written == nil {
		t.Fatal("the overlay was left in the image")
	}
	e, _ := decoded(t, got.Written).Get(tag.New(0x7FE0, 0x0010))
	px, _ := e.Bytes()
	for i := 0; i+1 < len(px); i += 2 {
		if binary.LittleEndian.Uint16(px[i:])&(1<<12) != 0 {
			t.Fatalf("sample %d still holds the overlay's bit", i/2)
		}
	}
	wantUnchanged(t, en, got.Written, (&askedPixels{}).options())
	held, err := TightenFile(t.Context(), en, en, archived, engine.Reception{}, tightenOptions())
	if err != nil || held.Hold == nil || held.Hold.Details["cause"] != TightenPixelChanged {
		t.Errorf("hold %+v err %v, want %s", held.Hold, err, TightenPixelChanged)
	}
	var keep []*v1.ProfileRule
	for _, path := range []string{"60000100", "60000102"} {
		keep = append(keep, &v1.ProfileRule{Name: "bit-" + path, Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Path{Path: path}}, Action: keepAction})
	}
	described := tightenEngineOver(t, ref, basic, keep...)
	again := wantUnchanged(t, described, archivedBy(t, described, overlayImage(t)), (&askedPixels{}).options())
	if !slices.Contains(again.Unjudged, "clean") {
		t.Errorf("unjudged %v, want the overlay's bit said", again.Unjudged)
	}
}

// TestTightenFileTellsADummyFromWhatWasLeft guards the values an action
// with an outcome by the IOD leaves (PS3.15 E.1.1): a dummy the archive
// wrote is nothing left, and a text that says the same word keeps it, while
// a sequence an earlier build left under the same action goes.
func TestTightenFileTellsADummyFromWhatWasLeft(t *testing.T) {
	dummy := &v1.ProfileAction{Kind: &v1.ProfileAction_Dummy{Dummy: &v1.DummyAction{}}}
	unlessRequired := &v1.ProfileAction{Kind: &v1.ProfileAction_RemoveUnlessRequired{RemoveUnlessRequired: &v1.RemoveUnlessRequiredAction{
		Fallback: v1.RequiredFallback_REQUIRED_FALLBACK_DUMMY}}}
	clean := &v1.ProfileAction{Kind: &v1.ProfileAction_Clean{Clean: &v1.CleanAction{}}}
	en := tightenEngine(t, tenant.ProfileRef{Name: "research", Version: 1}, tightenRule("station", "StationName", dummy),
		tightenRule("text", "StudyDescription", clean), tightenRule("institution", "InstitutionCodeSequence", unlessRequired))
	archived := rewrite(t, archivedBy(t, en, rewrite(t, corpus(t, "ct5n-2062.dcm"), "", func(ds *dataset.Dataset) {
		_ = ds.SetTextValue(tag.New(0x0008, 0x1010), "SH", "CT-ROOM-4")
	})), "", func(ds *dataset.Dataset) { _ = ds.SetTextValue(tag.New(0x0008, 0x1030), "LO", "CHEST WITH DUMMY") })
	if got, _ := textAt(t, archived, tag.New(0x0008, 0x1010)); got != "DUMMY" {
		t.Fatalf("the station is archived as %q", got)
	}
	wantUnchanged(t, en, archived, tightenOptions())

	left := rewrite(t, archived, "", func(ds *dataset.Dataset) {
		code := built(t, element{0x00080100, "SH", "H-7741"}, element{0x00080102, "SH", "99LOCAL"}, element{0x00080104, "LO", "Saint Example"})
		seq, _ := built(t, element{0x00080082, "SQ", []*dataset.Dataset{code}}).Get(tag.New(0x0008, 0x0082))
		if err := ds.Add(seq); err != nil {
			t.Fatal(err)
		}
	})
	got := reran(t, en, en, left, tightenOptions())
	if got.Written == nil || bytes.Contains(got.Written, []byte("Saint Example")) {
		t.Errorf("changes %+v, want the institution's code taken out", got.Changes)
	}
}

// TestTightenFileWritesTheLabelOfNowAlone guards a Patient ID that holds
// another value than the patient's label where the version has a reception
// write the label: it is not known to be the archive's own, so it may be an
// identifier left (PS3.15 E.1), and the file's own version run again writes
// the label there, once; a file that holds the label is left alone.
func TestTightenFileWritesTheLabelOfNowAlone(t *testing.T) {
	en := tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 1}, []string{profile.AnnexE("basic")}, basicProfile().Rules...)
	archived := rewrite(t, archivedBy(t, en, corpus(t, "ct5n-2062.dcm")), "", func(ds *dataset.Dataset) {
		_ = ds.SetTextValue(tag.New(0x0010, 0x0020), "LO", "earlier-3")
	})
	got := reran(t, en, en, archived, keyedOptions("pat-7"))
	if got.Written == nil {
		t.Fatal("a Patient ID that is not the label was left")
	}
	if id, _ := textAt(t, got.Written, tag.New(0x0010, 0x0020)); id != "pat-7" {
		t.Errorf("the Patient ID is %q, want the label", id)
	}
	wantUnchanged(t, en, got.Written, keyedOptions("pat-7"))
}
