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
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// keepItem is a rule that keeps the text items of a DICOM code.
func keepItem(code string) *v1.ProfileRule {
	return &v1.ProfileRule{Name: "keep-" + code, Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_ContentItem{
		ContentItem: &v1.ContentItemSelector{Scheme: "DCM", Value: code, ValueType: "TEXT"}}},
		Action: &v1.ProfileAction{Kind: &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}}}
}

// referring is a CONTAINER item that holds an item by reference to the
// position given (PS3.3 C.17.3.2.5).
func referring(t *testing.T, code string, at ...uint32) *dataset.Dataset {
	t.Helper()
	return srItem(t, code, "99LOCAL", "CONTAINER", element{0x0040A730, "SQ", []*dataset.Dataset{
		built(t, element{0x0040A010, "CS", "INFERRED FROM"}, element{0x0040DB73, "UL", u32s(at...)})}})
}

// u32s is a UL value.
func u32s(vs ...uint32) []byte {
	var b []byte
	for _, v := range vs {
		b = binary.LittleEndian.AppendUint32(b, v)
	}
	return b
}

// referenceIn returns the identifier an item by reference of the item at
// position n of a written report holds, nil when it has none.
func referenceIn(t *testing.T, b []byte, n int) []int {
	t.Helper()
	h, err := header.ReadWithin(bytes.NewReader(b), int64(len(b)), header.MaxHeader)
	if err != nil {
		t.Fatal(err)
	}
	ds, _, _, err := h.Dataset(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	content := tag.New(0x0040, 0xA730)
	it, err := ds.GetSequenceDataset(content, n)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := it.GetSequenceDataset(content, 0)
	if err != nil {
		return nil
	}
	return ref.Ints(tag.New(0x0040, 0xDB73))
}

// contentVersions are an engine standing for an earlier build, whose rules
// kept what this build's tables take out, and the version as this build runs
// it, older and newer.
func contentVersions(t *testing.T, kept ...*v1.ProfileRule) (earlier, older, newer *engine.Engine) {
	t.Helper()
	bases := []string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")}
	return tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 1}, bases, kept...),
		tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 1}, bases),
		tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 2}, bases, removeComments)
}

// TestTightenFileMovesAReferenceWithItsItem guards a re-run over a report
// whose comments an earlier build kept (PS3.15 Table E.3.4-1, X): they leave
// it, a Referenced Content Item Identifier (0040,DB73) names the item it
// named, now at its new position, and the item by reference to a comment goes
// with it, though the run removes that one after items that stand later in
// the report. A second run finds nothing to do.
func TestTightenFileMovesAReferenceWithItsItem(t *testing.T) {
	earlier, older, newer := contentVersions(t, keepItem("121106"))
	comment := func() *dataset.Dataset {
		return srItem(t, "121106", "DCM", "TEXT", element{0x0040A160, "UT", "a comment by Dr House"})
	}
	archived := archivedBy(t, earlier, report(t, "ACME", referring(t, "LOC1", 1, 2), comment(), referring(t, "LOC3", 1, 5), comment(),
		srItem(t, "LOC5", "99LOCAL", "TEXT", element{0x0040A160, "UT", "a note"}),
		built(t, element{0x0040A010, "CS", "INFERRED FROM"}, element{0x0040DB73, "UL", u32s(1, 4)}), comment()))
	if got := contentTexts(t, archived); len(got) != 7 {
		t.Fatalf("the earlier build archived the items %v, want all seven", got)
	}
	got, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{}, tightenOptions())
	if err != nil || got.Hold != nil || got.Written == nil {
		t.Fatalf("tighten: hold %+v written %v err %v", got.Hold, got.Written != nil, err)
	}
	if items := contentTexts(t, got.Written); !slices.Equal(items, []string{"LOC1=-", "LOC3=-", "LOC5=a note"}) {
		t.Fatalf("the new revision's items are %v, want the comments and the reference to one gone", items)
	}
	if at := referenceIn(t, got.Written, 0); at != nil {
		t.Errorf("the reference to a comment names %v, want it gone", at)
	}
	if at := referenceIn(t, got.Written, 1); !slices.Equal(at, []int{1, 3}) {
		t.Errorf("the reference to the note names %v, want 1, 3", at)
	}
	again, err := TightenFile(t.Context(), newer, older, got.Written, engine.Reception{}, tightenOptions())
	if err != nil || again.Hold != nil || len(again.Changes) != 0 {
		t.Errorf("a second run: changes %v hold %+v err %v, want nothing to do", again.Changes, again.Hold, err)
	}
}

// TestTightenFileTakesOutAValueBesideTheDeclaredType guards a re-run over a
// report an earlier build archived with a Text Value in an item that declares
// a code (PS3.3 C.17.3), of a concept whose text PS3.15 Table E.3.4-1 removes:
// the new revision keeps the item and not the text.
func TestTightenFileTakesOutAValueBesideTheDeclaredType(t *testing.T) {
	const text = "a comment by Dr House"
	earlier, older, newer := contentVersions(t, &v1.ProfileRule{Name: "text",
		Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "TextValue"}},
		Action:   &v1.ProfileAction{Kind: &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}}})
	archived := archivedBy(t, earlier, report(t, "ACME", srItem(t, "121106", "DCM", "CODE", element{0x0040A160, "UT", text})))
	if got := contentTexts(t, archived); len(got) != 1 || got[0] != "121106="+text {
		t.Fatalf("the earlier build archived the items %v, want the text kept", got)
	}
	tightenedTo(t, newer, older, archived, "121106=-", text)
}

// TestTightenFileEmptiesACellOfATable guards a re-run over a report an
// earlier build archived with bytes in a cell of a table (PS3.3 C.18.10),
// which no reader looks into: the new revision holds the cell empty.
func TestTightenFileEmptiesACellOfATable(t *testing.T) {
	earlier, older, newer := contentVersions(t, &v1.ProfileRule{Name: "bytes",
		Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "SelectorOWValue"}},
		Action:   &v1.ProfileAction{Kind: &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}}})
	cell := built(t, element{0x00720069, "OW", []byte("DR HOUSE")})
	table := built(t, element{0x0040A808, "SQ", []*dataset.Dataset{cell}})
	archived := archivedBy(t, earlier, report(t, "ACME", srItem(t, "LOC1", "99LOCAL", "TABLE", element{0x0040A801, "SQ", []*dataset.Dataset{table}})))
	if !bytes.Contains(archived, []byte("DR HOUSE")) {
		t.Fatal("the earlier build did not keep the cell")
	}
	tightenedTo(t, newer, older, archived, "LOC1=-", "DR HOUSE")
}

// TestTightenFileHoldsAUIDLeftInACell guards a re-run over a report an
// earlier build archived with a UID received in a cell of a table: this build
// remaps it, which needs the value received and its key, so the file is held
// and not counted as having nothing to do; one already remapped is left.
func TestTightenFileHoldsAUIDLeftInACell(t *testing.T) {
	earlier, older, newer := contentVersions(t, &v1.ProfileRule{Name: "uid",
		Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "SelectorUIValue"}},
		Action:   &v1.ProfileAction{Kind: &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}}})
	cell := func() *dataset.Dataset { return built(t, element{0x0072007F, "UI", "1.2.3.4.55"}) }
	table := func() *dataset.Dataset {
		return srItem(t, "LOC1", "99LOCAL", "TABLE", element{0x0040A801, "SQ", []*dataset.Dataset{
			built(t, element{0x0040A808, "SQ", []*dataset.Dataset{cell()}})}})
	}
	got, err := TightenFile(t.Context(), newer, older, archivedBy(t, earlier, report(t, "ACME", table())), engine.Reception{}, tightenOptions())
	if err != nil || got.Hold == nil || got.Hold.Details["cause"] != TightenNeedsOriginal {
		t.Errorf("a UID as received in a cell: hold %+v err %v, want %s", got.Hold, err, TightenNeedsOriginal)
	}
	got, err = TightenFile(t.Context(), newer, older, archivedBy(t, older, report(t, "ACME", table())), engine.Reception{}, tightenOptions())
	if err != nil || got.Hold != nil || len(got.Changes) != 0 {
		t.Errorf("a remapped UID in a cell: changes %v hold %+v err %v, want nothing to do", got.Changes, got.Hold, err)
	}
}

// TestTightenFileTakesOutATextInNoContentItem guards a re-run over a report an
// earlier build archived under the basic profile with a Text Value in its root,
// whose Value Type declares it, and one in the concept's name of the container
// it keeps: both leave the new revision, and a second run finds nothing to do.
func TestTightenFileTakesOutATextInNoContentItem(t *testing.T) {
	const inRoot, inConcept = "a remark by Dr House", "a note by Dr Wilson"
	bases := []string{profile.AnnexE("basic")}
	keep := &v1.ProfileRule{Name: "text", Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "TextValue"}},
		Action: &v1.ProfileAction{Kind: &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}}}
	concept := built(t, element{0x00080100, "SH", "LOC1"}, element{0x00080102, "SH", "99LOCAL"}, element{0x0040A160, "UT", inConcept})
	container := built(t, element{0x0040A040, "CS", "CONTAINER"}, element{0x0040A043, "SQ", []*dataset.Dataset{concept}})
	file := datasetBytes(t, built(t, element{0x00080016, "UI", "1.2.840.10008.5.1.4.1.1.88.33"}, element{0x00080018, "UI", "1.2.3.4.9"},
		element{0x00080060, "CS", "SR"}, element{0x00100020, "LO", "PID-4711"}, element{0x0020000D, "UI", "1.2.3.4.5"},
		element{0x0020000E, "UI", "1.2.3.4.5.2"}, element{0x0040A040, "CS", "TEXT"}, element{0x0040A160, "UT", inRoot},
		element{0x0040A730, "SQ", []*dataset.Dataset{container}}))
	archived := archivedBy(t, tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 1}, bases, keep), file)
	for _, v := range []string{inRoot, inConcept} {
		if !bytes.Contains(archived, []byte(v)) {
			t.Fatalf("the earlier build did not keep %q", v)
		}
	}
	own := tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 1}, bases)
	got, err := TightenFile(t.Context(), own, own, archived, engine.Reception{}, tightenOptions())
	if err != nil || got.Hold != nil || got.Written == nil {
		t.Fatalf("tighten: hold %+v written %v err %v", got.Hold, got.Written != nil, err)
	}
	for _, v := range []string{inRoot, inConcept} {
		if bytes.Contains(got.Written, []byte(v)) {
			t.Errorf("%q is in the new revision", v)
		}
	}
	again, err := TightenFile(t.Context(), own, own, got.Written, engine.Reception{}, tightenOptions())
	if err != nil || again.Hold != nil || len(again.Changes) != 0 {
		t.Errorf("a second run: changes %v hold %+v err %v, want nothing to do", again.Changes, again.Hold, err)
	}
}
