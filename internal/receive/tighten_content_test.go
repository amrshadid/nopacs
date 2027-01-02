// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// tightenEngineOver compiles a document over the bases given and rules
// under the tests' keys, naming the version ref in the method record.
func tightenEngineOver(t *testing.T, ref tenant.ProfileRef, bases []string, rules ...*v1.ProfileRule) *engine.Engine {
	t.Helper()
	v, err := profile.New(ref.Name, ref.Version, &v1.ProfileDocument{Bases: bases, Rules: rules}, profile.Shipped())
	if err != nil {
		t.Fatal(err)
	}
	en, err := engine.New(v.Expanded(), testDeidKeys, engine.Options{Method: ref.String()})
	if err != nil {
		t.Fatal(err)
	}
	return en
}

// archivedBy de-identifies file with en, as reception archives it.
func archivedBy(t *testing.T, en *engine.Engine, file []byte) []byte {
	t.Helper()
	o := TrialOptions{Keys: testDeidKeys, HeaderLimit: header.MaxHeader, Check: func(n int64) Checker { return check.New(check.Options{MaxFileBytes: n}) }}
	tr, err := TryFile(t.Context(), en, file, engine.Reception{}, o)
	if err != nil || tr.Hold != nil || tr.Written == nil {
		t.Fatalf("the older version holds the file: %+v %v", tr.Hold, err)
	}
	return tr.Written
}

// element is an element of a data set a test builds.
type element struct {
	tag   uint32
	vr    string
	value any
}

// built makes a data set of elements; a value of []*dataset.Dataset is a
// sequence of those items.
func built(t *testing.T, els ...element) *dataset.Dataset {
	t.Helper()
	ds := dataset.NewDataset()
	for _, e := range els {
		if items, ok := e.value.([]*dataset.Dataset); ok {
			seq := sequence.New()
			for _, it := range items {
				if err := seq.Append(it); err != nil {
					t.Fatal(err)
				}
			}
			if err := ds.AddSequence(tag.Tag(e.tag), seq); err != nil {
				t.Fatal(err)
			}
			continue
		}
		v := e.value
		if s, ok := v.(string); ok {
			v = []byte(s)
		}
		if err := ds.Add(dataelem.NewDataElement(tag.Tag(e.tag), dataelem.VR(e.vr), v)); err != nil {
			t.Fatal(err)
		}
	}
	return ds
}

// u16 is a US value.
func u16(v uint16) []byte { return binary.LittleEndian.AppendUint16(nil, v) }

// TestTightenFileHoldsAChangedPixelData guards the cause of a re-run that
// would change an image's pixels: an older version that kept the overlay
// of group 6000, embedded in bit 12 of every sample (PS3.5 8.1.2), and a
// newer one (the basic profile) that clears it hold the file with the
// cause of its own, rerun_pixel_changed, naming Pixel Data, never as an
// element of the catalog; nothing is written.
func TestTightenFileHoldsAChangedPixelData(t *testing.T) {
	basic := []string{profile.AnnexE("basic")}
	older := tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 1}, basic,
		&v1.ProfileRule{Name: "overlay", Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Path{Path: "60003000"}},
			Action: &v1.ProfileAction{Kind: &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}}})
	newer := tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 2}, basic)
	archived := archivedBy(t, older, overlayImage(t))
	got, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{}, tightenOptions())
	if err != nil || got.Hold == nil || got.Written != nil {
		t.Fatalf("a re-run that clears an embedded overlay: hold %+v written %v err %v", got.Hold, got.Written != nil, err)
	}
	if got.Hold.Details["cause"] != TightenPixelChanged || got.Hold.Details["path"] != "7FE00010" {
		t.Errorf("held with %v, want the cause %s at Pixel Data", got.Hold.Details, TightenPixelChanged)
	}
}

// overlayImage is a native CT image of 8 by 10 samples whose overlay of
// group 6000 is embedded in bit 12 of every third sample (PS3.5 8.1.2),
// with no Overlay Data.
func overlayImage(t *testing.T) []byte {
	t.Helper()
	const rows, cols = 8, 10
	px := make([]byte, 0, rows*cols*2)
	for i := range rows * cols {
		v := uint16(1 + i*50%4000)
		if i%3 == 0 {
			v |= 1 << 12
		}
		px = binary.LittleEndian.AppendUint16(px, v)
	}
	ds := built(t,
		element{0x00080016, "UI", "1.2.840.10008.5.1.4.1.1.2"}, element{0x00080018, "UI", "1.2.3.4.5.6"}, element{0x00080060, "CS", "CT"},
		element{0x00100020, "LO", "PID-4711"}, element{0x0020000D, "UI", "1.2.3.4.5"}, element{0x0020000E, "UI", "1.2.3.4.5.1"},
		element{0x00280002, "US", u16(1)}, element{0x00280004, "CS", "MONOCHROME2"},
		element{0x00280010, "US", u16(rows)}, element{0x00280011, "US", u16(cols)},
		element{0x00280100, "US", u16(16)}, element{0x00280101, "US", u16(12)}, element{0x00280102, "US", u16(11)}, element{0x00280103, "US", u16(0)},
		element{0x00280301, "CS", "NO"},
		element{0x60000010, "US", u16(rows)}, element{0x60000011, "US", u16(cols)}, element{0x60000040, "CS", "G"},
		element{0x60000050, "SS", append(u16(1), u16(1)...)}, element{0x60000100, "US", u16(16)}, element{0x60000102, "US", u16(12)},
		element{0x7FE00010, "OW", px})
	return datasetBytes(t, ds)
}

// srItem is a content item of a concept of the coding scheme given, its
// value the elements given.
func srItem(t *testing.T, code, scheme, valueType string, value ...element) *dataset.Dataset {
	t.Helper()
	concept := built(t, element{0x00080100, "SH", code}, element{0x00080102, "SH", scheme}, element{0x00080104, "LO", code})
	return built(t, append([]element{{0x0040A010, "CS", "CONTAINS"}, {0x0040A040, "CS", valueType},
		{0x0040A043, "SQ", []*dataset.Dataset{concept}}}, value...)...)
}

// contentTexts returns the concept and the Text Value of each item of the
// Content Sequence of a Part 10 file, "-" for an item with none.
func contentTexts(t *testing.T, b []byte) []string {
	t.Helper()
	h, err := header.ReadWithin(bytes.NewReader(b), int64(len(b)), header.MaxHeader)
	if err != nil {
		t.Fatal(err)
	}
	ds, _, _, err := h.Dataset(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for i := 0; ; i++ {
		it, err := ds.GetSequenceDataset(tag.New(0x0040, 0xA730), i)
		if err != nil {
			return out
		}
		// An item by reference has no concept.
		code, err := it.GetSequenceDataset(tag.New(0x0040, 0xA043), 0)
		if err != nil {
			code = it
		}
		text := "-"
		if v := dsUID(it, tag.New(0x0040, 0xA160)); it.Contains(tag.New(0x0040, 0xA160)) {
			text = v
		}
		out = append(out, dsUID(code, tag.New(0x0008, 0x0100))+"="+text)
	}
}

// TestTightenFileRemovesAContentItem guards a re-run whose newer version
// removes a content item the older kept (PS3.15 Table E.3.4-1: a comment,
// which the older version's own rule kept) and empties the text of a later
// item: the item leaves the archived report, the later item loses its text
// and only it, though the newer run's report holds it one place earlier,
// and the item after keeps its own.
func TestTightenFileRemovesAContentItem(t *testing.T) {
	report := built(t, element{0x00080016, "UI", "1.2.840.10008.5.1.4.1.1.88.33"}, element{0x00080018, "UI", "1.2.3.4.9"},
		element{0x00080060, "CS", "SR"}, element{0x00100020, "LO", "PID-4711"}, element{0x0020000D, "UI", "1.2.3.4.5"},
		element{0x0020000E, "UI", "1.2.3.4.5.2"}, element{0x0040A040, "CS", "CONTAINER"},
		element{0x0040A730, "SQ", []*dataset.Dataset{
			srItem(t, "121106", "DCM", "TEXT", element{0x0040A160, "UT", "a comment"}),
			srItem(t, "LOC02", "99LOCAL", "TEXT", element{0x0040A160, "UT", "a local note"}),
			srItem(t, "LOC03", "99LOCAL", "TEXT", element{0x0040A160, "UT", "kept text"}),
		}})
	bases := []string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")}
	item := func(scheme, value string, act *v1.ProfileAction) *v1.ProfileRule {
		return &v1.ProfileRule{Name: "item-" + strings.ToLower(value), Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_ContentItem{
			ContentItem: &v1.ContentItemSelector{Scheme: scheme, Value: value, ValueType: "TEXT"}}}, Action: act}
	}
	older := tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 1}, bases,
		item("DCM", "121106", &v1.ProfileAction{Kind: &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}}))
	newer := tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 2}, bases, item("99LOCAL", "LOC02", removeAction))
	archived := archivedBy(t, older, datasetBytes(t, report))
	if got := contentTexts(t, archived); len(got) != 3 {
		t.Fatalf("the older version archived the items %v, want all three", got)
	}
	got, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{}, tightenOptions())
	if err != nil || got.Hold != nil || got.Written == nil {
		t.Fatalf("tighten: hold %+v err %v", got.Hold, err)
	}
	if items := contentTexts(t, got.Written); len(items) != 2 || items[0] != "LOC02=-" || items[1] != "LOC03=kept text" {
		t.Errorf("the new revision's items are %v, want the comment gone, LOC02's text gone and LOC03's kept", items)
	}
}

// TestTightenFileTakesOutWhatAnEarlierBuildKept guards a file archived by
// an earlier build of a version that kept what the version now removes (a
// comment in a structured report, PS3.15 Table E.3.4-1, X): the older
// version run again removes it, and so does the newer one, so the action
// is the same at that path; the archived file still holds the comment, and
// a re-run takes it out.
func TestTightenFileTakesOutWhatAnEarlierBuildKept(t *testing.T) {
	report := built(t, element{0x00080016, "UI", "1.2.840.10008.5.1.4.1.1.88.33"}, element{0x00080018, "UI", "1.2.3.4.9"},
		element{0x00080060, "CS", "SR"}, element{0x00100020, "LO", "PID-4711"}, element{0x0020000D, "UI", "1.2.3.4.5"},
		element{0x0020000E, "UI", "1.2.3.4.5.2"}, element{0x0040A040, "CS", "CONTAINER"},
		element{0x0040A730, "SQ", []*dataset.Dataset{
			srItem(t, "121106", "DCM", "TEXT", element{0x0040A160, "UT", "a comment by Dr House"}),
			srItem(t, "121206", "DCM", "TEXT", element{0x0040A160, "UT", "a note"}),
		}})
	bases := []string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")}
	keepComment := &v1.ProfileRule{Name: "comment", Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_ContentItem{
		ContentItem: &v1.ContentItemSelector{Scheme: "DCM", Value: "121106", ValueType: "TEXT"}}},
		Action: &v1.ProfileAction{Kind: &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}}}
	// The earlier build is stood for by a version that keeps the comment.
	earlier := tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 1}, bases, keepComment)
	archived := archivedBy(t, earlier, datasetBytes(t, report))
	if got := contentTexts(t, archived); len(got) != 2 || got[0] != "121106=a comment by Dr House" {
		t.Fatalf("the earlier build archived the items %v, want the comment kept", got)
	}
	older := tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 1}, bases)
	newer := tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 2}, bases,
		&v1.ProfileRule{Name: "other", Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "StudyComments"}},
			Action: &v1.ProfileAction{Kind: &v1.ProfileAction_Remove{Remove: &v1.RemoveAction{}}}})
	got, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{}, tightenOptions())
	if err != nil || got.Hold != nil || got.Written == nil {
		t.Fatalf("tighten: hold %+v written %v err %v", got.Hold, got.Written != nil, err)
	}
	if items := contentTexts(t, got.Written); len(items) != 1 || items[0] != "121206=a note" {
		t.Errorf("the new revision's items are %v, want the comment gone and the note kept", items)
	}
}

// TestTightenFileTakesOutItemsAnEarlierBuildDidNotKnow guards the re-run of
// reports an earlier build archived with items it did not take for the
// table's: a history under the retired DCM code of 11329-0 (PS3.16 Table
// D-1) and an admission's procedure number (NCDR 53, PS3.15 Table E.3.4-1).
// Both leave the new revision, and the item beside them stays.
func TestTightenFileTakesOutItemsAnEarlierBuildDidNotKnow(t *testing.T) {
	const history, number = "fell at Elm Street 4", "PROC-88123"
	bases := []string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")}
	keep := func(scheme, value string) *v1.ProfileRule {
		return &v1.ProfileRule{Name: "keep-" + value, Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_ContentItem{
			ContentItem: &v1.ContentItemSelector{Scheme: scheme, Value: value, ValueType: "TEXT"}}},
			Action: &v1.ProfileAction{Kind: &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}}}
	}
	// The earlier build is stood for by a version that keeps the two items.
	earlier := tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 1}, bases, keep("DCM", "121060"), keep("NCDR", "53"))
	archived := archivedBy(t, earlier, report(t, "ACME",
		srItem(t, "121060", "DCM", "TEXT", element{0x0040A160, "UT", history}),
		srItem(t, "53", "NCDR", "TEXT", element{0x0040A160, "UT", number}),
		srItem(t, "121206", "DCM", "TEXT", element{0x0040A160, "UT", "a note"})))
	if got := contentTexts(t, archived); len(got) != 3 {
		t.Fatalf("the earlier build archived the items %v, want all three", got)
	}
	older := tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 1}, bases)
	newer := tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 2}, bases, removeComments)
	tightenedTo(t, newer, older, archived, "121206=a note", history, number)
}

// TestTightenFileTakesOutWhatALayerKept guards the same for a receiver's
// layer: a report archived while its clean of every text kept an
// organization's name the tenant's table removes loses it in a re-run under
// the two layers.
func TestTightenFileTakesOutWhatALayerKept(t *testing.T) {
	const org = "Saint Example Hospital"
	bases := []string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")}
	clean := &v1.ProfileRule{Name: "text", Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "TextValue"}},
		Action: &v1.ProfileAction{Kind: &v1.ProfileAction_Clean{Clean: &v1.CleanAction{}}}}
	// The earlier build is stood for by one version whose own rule stands
	// over its table, as the receiver's once did over the tenant's.
	earlier := tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 1}, bases, clean)
	archived := archivedBy(t, earlier, report(t, "ACME",
		srItem(t, "121009", "DCM", "TEXT", element{0x0040A160, "UT", org}),
		srItem(t, "121206", "DCM", "TEXT", element{0x0040A160, "UT", "a note"})))
	if got := contentTexts(t, archived); len(got) != 2 {
		t.Fatalf("the earlier build archived the items %v, want both", got)
	}
	stacked := func(version int32, own ...*v1.ProfileRule) *engine.Engine {
		var layers []profile.Layer
		for i, doc := range []*v1.ProfileDocument{{Bases: bases, Rules: own}, {Rules: []*v1.ProfileRule{clean}}} {
			e, problems := profile.Expand(doc, profile.Shipped())
			if problems != nil {
				t.Fatal(problems)
			}
			kind := profile.LayerTenant + profile.LayerKind(i)
			layers = append(layers, profile.Layer{Kind: kind, Name: kind.String(), Expanded: e})
		}
		eff, problems := profile.Stack(layers...)
		if problems != nil {
			t.Fatal(problems)
		}
		en, err := engine.New(eff.Expanded(), testDeidKeys, engine.Options{Method: tenant.ProfileRef{Name: "research", Version: version}.String()})
		if err != nil {
			t.Fatal(err)
		}
		return en
	}
	tightenedTo(t, stacked(2, removeComments), stacked(1), archived, "121206=a note", org)
}

// removeComments is a rule that makes a version another one and changes
// nothing of the reports here.
var removeComments = &v1.ProfileRule{Name: "other", Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "StudyComments"}},
	Action: &v1.ProfileAction{Kind: &v1.ProfileAction_Remove{Remove: &v1.RemoveAction{}}}}

// tightenedTo re-runs archived from older to newer and fails unless the new
// revision's one item is want and none of the texts absent is in its bytes.
func tightenedTo(t *testing.T, newer, older *engine.Engine, archived []byte, want string, absent ...string) {
	t.Helper()
	got, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{}, tightenOptions())
	if err != nil || got.Hold != nil || got.Written == nil {
		t.Fatalf("tighten: hold %+v written %v err %v", got.Hold, got.Written != nil, err)
	}
	if items := contentTexts(t, got.Written); len(items) != 1 || items[0] != want {
		t.Errorf("the new revision's items are %v, want %q alone", items, want)
	}
	for _, text := range absent {
		if bytes.Contains(got.Written, []byte(text)) {
			t.Errorf("%q is in the new revision", text)
		}
	}
}

// trialOf de-identifies file with en as reception would, and returns what
// the trial answers.
func trialOf(t *testing.T, en *engine.Engine, file []byte) Trial {
	t.Helper()
	o := TrialOptions{Keys: testDeidKeys, HeaderLimit: header.MaxHeader, Check: func(n int64) Checker { return check.New(check.Options{MaxFileBytes: n}) }}
	tr, err := TryFile(t.Context(), en, file, engine.Reception{}, o)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

// report is a structured report of the items given, its Manufacturer the
// one given.
func report(t *testing.T, manufacturer string, items ...*dataset.Dataset) []byte {
	t.Helper()
	return datasetBytes(t, built(t, element{0x00080016, "UI", "1.2.840.10008.5.1.4.1.1.88.33"}, element{0x00080018, "UI", "1.2.3.4.9"},
		element{0x00080060, "CS", "SR"}, element{0x00080070, "LO", manufacturer}, element{0x00100020, "LO", "PID-4711"},
		element{0x0020000D, "UI", "1.2.3.4.5"}, element{0x0020000E, "UI", "1.2.3.4.5.2"}, element{0x0040A040, "CS", "CONTAINER"},
		element{0x0040A730, "SQ", items}))
}

// TestAnOrganizationTheFileKeepsAsItsManufacturerIsArchived guards the
// needle of an organization's name a report's item held (PS3.15 Table
// E.3.4-1, X): the same name kept whole as the file's Manufacturer, which
// the profile keeps, does not hold the file, and the item still leaves it.
func TestAnOrganizationTheFileKeepsAsItsManufacturerIsArchived(t *testing.T) {
	const org = "CoreLab Partners, Inc."
	en := tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 1}, []string{profile.AnnexE("basic")})
	tr := trialOf(t, en, report(t, org, srItem(t, "121009", "DCM", "TEXT", element{0x0040A160, "UT", org})))
	if tr.Hold != nil || tr.Written == nil {
		t.Fatalf("the report is held: %+v", tr.Hold)
	}
	if got := contentTexts(t, tr.Written); len(got) != 0 {
		t.Errorf("the archived report holds the items %v, want the organization's item gone", got)
	}
	if !bytes.Contains(tr.Written, []byte(org)) {
		t.Error("the Manufacturer the profile keeps is not in the archived file")
	}
}

// TestACommentOfAnOrdinaryWordIsRemovedWithoutAHold guards the comments a
// report's items hold (PS3.15 Table E.3.4-1, X): a comment that reads
// "Normal" beside a coded finding whose meaning is Normal leaves the report
// with no needle of its own, so the file is archived and the code kept.
func TestACommentOfAnOrdinaryWordIsRemovedWithoutAHold(t *testing.T) {
	normal := built(t, element{0x00080100, "SH", "17621005"}, element{0x00080102, "SH", "SCT"}, element{0x00080104, "LO", "Normal"})
	en := tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 1},
		[]string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")})
	tr := trialOf(t, en, report(t, "ACME",
		srItem(t, "121071", "DCM", "CODE", element{0x0040A168, "SQ", []*dataset.Dataset{normal}}),
		srItem(t, "121106", "DCM", "TEXT", element{0x0040A160, "UT", "Normal"})))
	if tr.Hold != nil || tr.Written == nil {
		t.Fatalf("the report is held: %+v", tr.Hold)
	}
	if got := contentTexts(t, tr.Written); len(got) != 1 || got[0] != "121071=-" {
		t.Errorf("the archived report holds the items %v, want the coded finding alone", got)
	}
}
