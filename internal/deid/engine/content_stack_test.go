// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// oneItemReport is a report of the content items given and nothing else that
// identifies.
func oneItemReport(t testing.TB, items ...*dataset.Dataset) *dataset.Dataset {
	t.Helper()
	return build(t, el{tSOPClass, "UI", srStorage}, el{tSOPInstance, "UI", "1.2.3.4"}, el{tPatientID, "LO", "PAT001"},
		el{0x0040A730, "SQ", items})
}

// TestAStoredVersionKeepsNoMoreOfARetiredCode guards the versions stored
// before a retired DCM code, or NCDR's Coding Scheme Version, was known to
// name a row of PS3.15 Table E.3.4-1: they took such an item for one the
// table does not list. In a report that is a dummy of itself it was removed,
// and an option's column that keeps or cleans the row does not bring it back;
// in a report the option keeps, a text was cleaned, and is not kept whole.
func TestAStoredVersionKeepsNoMoreOfARetiredCode(t *testing.T) {
	const typed = "history of Mrs Jones of 4 Elm Street, tel 555-0199"
	basic := profile.AnnexE("basic")
	retain := []string{basic, profile.AnnexE("retain-uids"), profile.AnnexE("retain-longitudinal-full-dates")}
	textItem := func(code string) *dataset.Dataset {
		return conceptItem(t, code, "DCM", "", "TEXT", el{0x0040A160, "UT", typed})
	}
	uid := func() *dataset.Dataset {
		return conceptItem(t, "113853", "DCM", "", "UIDREF", el{0x0040A124, "UI", "1.2.3.77"})
	}
	ncdr := func(version string) *dataset.Dataset {
		return conceptItem(t, "15", "NCDR", version, "DATETIME", el{0x0040A120, "DT", "20250417113000"})
	}
	for name, bases := range map[string][]string{
		"longitudinal":        {"nopacs/longitudinal:1"},
		"retain":              retain,
		"retain with cleaned": {basic, profile.AnnexE("clean-descriptors"), profile.AnnexE("retain-patient-characteristics")},
	} {
		for code, it := range map[string]*dataset.Dataset{
			"121060": textItem("121060"), "111401": textItem("111401"), "121109": textItem("121109"), "113922": textItem("113922"),
			"121037": textItem("121037"), "121043": textItem("121043"), "113853": uid(), "15": ncdr(""), "15 of 2.0b": ncdr("2.0b"),
		} {
			t.Run(name+" "+code, func(t *testing.T) {
				ds := oneItemReport(t, it)
				apply(t, reportEngine(t, bases), ds)
				if got := conceptsOf(t, ds); len(got) != 0 {
					t.Errorf("the report holds the concepts %v, want none", got)
				}
				absent(t, ds, typed, "1.2.3.77", "20250417113000")
			})
		}
	}
	// A row that keeps the text a version once cleaned: the name in it goes.
	ds := oneItemReport(t, conceptItem(t, "121037", "DCM", "", "TEXT", el{0x0040A160, "UT", "child of Olga Outside"}))
	if err := ds.Add(mustElem(t, el{tPatientName, "PN", "Outside^Olga"})); err != nil {
		t.Fatal(err)
	}
	apply(t, reportEngine(t, []string{basic, profile.AnnexE("clean-structured-content"), profile.AnnexE("retain-patient-characteristics"),
		profile.AnnexE("clean-descriptors")}), ds)
	absent(t, ds, "Outside")
}

// mustElem is the element of e.
func mustElem(t testing.TB, e el) *dataelem.DataElement {
	t.Helper()
	elem, ok := build(t, e).Get(tagOf(e.tag))
	if !ok {
		t.Fatal("no element")
	}
	return elem
}

// TestALosingLayersCutsAreSearchedFor guards the texts a layer's rule would
// have cut out of a value another layer's decision takes whole: the MRN a
// redact, or a value pattern's rule, finds in a finding the table gives a
// dummy is a needle, whichever layer is above.
func TestALosingLayersCutsAreSearchedFor(t *testing.T) {
	table := layerDoc([]string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")})
	redact := layerDoc(nil, rule("mrn", kw("TextValue"), aRedact(`MRN\d{6}`, "")))
	pattern := layerDoc(nil, rule("mrn", &v1.ProfileSelector{Kind: &v1.ProfileSelector_ValuePattern{ValuePattern: &v1.ValuePatternSelector{Pattern: `MRN\d{6}`, Search: true}}}, aDummy))
	for name, layers := range map[string][]*v1.ProfileDocument{
		"redact above": {table, redact}, "redact below": {redact, table}, "pattern below": {pattern, table},
	} {
		for code, what := range map[string]string{"121071": "a finding replaced", "121106": "a comment removed"} {
			t.Run(name+" "+what, func(t *testing.T) {
				ds := oneItemReport(t, contentItem(t, code, "An item", "TEXT", el{0x0040A160, "UT", "seen MRN123456 mass"}))
				rec := apply(t, stackEngine(t, layers...), ds)
				absent(t, ds, "MRN123456")
				if !hasNeedle(rec, NeedleText, "MRN123456") {
					t.Errorf("the needles are %v, want the MRN among them", rec.Needles)
				}
			})
		}
	}
}

// TestAnEmptiedReportsNamesAreSearchedFor guards a receiver with no table
// that gives the report a dummy, so no item of it stays: what the tenant's
// table would have searched for of an item it removes, an organization's name
// at any depth, still is, and the finding a rule of the receiver would have
// hashed.
func TestAnEmptiedReportsNamesAreSearchedFor(t *testing.T) {
	table := layerDoc([]string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")})
	organization := contentItem(t, "121009", "An item", "TEXT", el{0x0040A160, "UT", srOrganization})
	container := codedItem(t, "LOC01", "99LOCAL", "Reading", "CONTAINER", el{0x0040A730, "SQ", []*dataset.Dataset{organization}})
	rec := apply(t, stackEngine(t, table, layerDoc(nil, rule("report", kw("ContentSequence"), aDummy))), oneItemReport(t, container))
	if !hasNeedle(rec, NeedleText, srOrganization) {
		t.Errorf("the needles are %v, want the organization among them", rec.Needles)
	}
	ds := oneItemReport(t, contentItem(t, "121071", "Finding", "TEXT", el{0x0040A160, "UT", srFinding}))
	rec = apply(t, stackEngine(t, table, layerDoc(nil, rule("text", kw("TextValue"), aHash))), ds)
	if !hasNeedle(rec, NeedleText, srFinding) {
		t.Errorf("the needles are %v, want the finding among them", rec.Needles)
	}
}

// TestADateOfAVersionedConceptIsSearchedFor guards the date of an item NCDR's
// version lists as removed (Admission DateTime, 15), which a dummy
// replaced while the item was taken for unlisted: under a receiver whose own
// keep says nothing, it is still a needle.
func TestADateOfAVersionedConceptIsSearchedFor(t *testing.T) {
	ds := oneItemReport(t, conceptItem(t, "15", "NCDR", "", "DATETIME", el{0x0040A120, "DT", "20250417113000"}))
	rec := apply(t, stackEngine(t, layerDoc(nil), layerDoc([]string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")},
		rule("admission", itemSel("NCDR", "15", "DATETIME"), aKeep))), ds)
	absent(t, ds, "20250417113000")
	if !hasNeedle(rec, NeedleDate, "20250417113000") {
		t.Errorf("the needles are %v, want the admission's date among them", rec.Needles)
	}
}

// TestAKeepAboveIsNoDecisionOverATable guards the stacks whose upper layer
// keeps the text of an item by a rule of its own while its table, or the one
// of the layers together, removes the item: a keep above says nothing, so the
// observer's organization leaves the report.
func TestAKeepAboveIsNoDecisionOverATable(t *testing.T) {
	basic, option := profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")
	for name, layers := range map[string][]*v1.ProfileDocument{
		"over no rule":       {layerDoc(nil), layerDoc([]string{"nopacs/strict:1"}, rule("text", pathSel(textPath), aKeep))},
		"over the same keep": {layerDoc(nil, rule("text", kw("TextValue"), aKeep)), layerDoc([]string{basic}, rule("text", kw("TextValue"), aKeep))},
		"over the option":    {layerDoc([]string{option}), layerDoc([]string{basic, option, profile.AnnexE("clean-descriptors")}, rule("organization", itemSel("DCM", "121009", "TEXT"), aKeep))},
	} {
		t.Run(name, func(t *testing.T) {
			ds := structuredReport(t)
			apply(t, stackEngine(t, layers...), ds)
			if got := strings.Join(conceptsOf(t, ds), " "); strings.Contains(got, "121009") {
				t.Errorf("the report holds the concepts %q, want 121009 removed", got)
			}
			absent(t, ds, srOrganization)
		})
	}
}

// plantedReport is a report of items under listed, retired, versioned and
// unlisted concepts, two of them in a container, each value holding a word
// of its own; it returns the words.
func plantedReport(t testing.TB) (*dataset.Dataset, []string) {
	t.Helper()
	var words []string
	word := func() string {
		words = append(words, fmt.Sprintf("planted%02d", len(words)))
		return words[len(words)-1]
	}
	textItem := func(code, scheme, version string) *dataset.Dataset {
		mrn := fmt.Sprintf("MRN%06d", 100000+len(words))
		words = append(words, mrn)
		return conceptItem(t, code, scheme, version, "TEXT", el{0x0040A160, "UT", word() + " " + mrn + " " + word()})
	}
	code := build(t, el{tagCodeValue, "SH", "X1"}, el{tagCodingScheme, "SH", "99LOCAL"}, el{0x00080104, "LO", word()})
	var items []*dataset.Dataset
	for _, c := range [][3]string{{"121009", "DCM"}, {"121106", "DCM"}, {"121071", "DCM"}, {"121013", "DCM"}, {"121060", "DCM"}, {"121037", "DCM"},
		{"111401", "DCM"}, {"121043", "DCM"}, {"53", "NCDR", "2.0b"}, {"53", "NCDR"}, {"LOC1", "99LOCAL"}} {
		items = append(items, textItem(c[0], c[1], c[2]))
	}
	container := build(t, el{0x0040A040, "CS", "CONTAINER"}, el{tagConceptNameCode, "SQ", []*dataset.Dataset{
		build(t, el{tagCodeValue, "SH", "LOC2"}, el{tagCodingScheme, "SH", "99LOCAL"}, el{0x00080104, "LO", word()})}},
		el{0x0040A730, "SQ", []*dataset.Dataset{textItem("121106", "DCM", ""), textItem("LOC3", "99LOCAL", "")}})
	uid := "1.2.3.4711.1"
	words = append(words, uid)
	items = append(items, container, contentItem(t, "121071", "Finding", "CODE", el{0x0040A168, "SQ", []*dataset.Dataset{code}}),
		contentItem(t, "121008", "Person Observer Name", "PNAME", el{0x0040A123, "PN", word()}),
		conceptItem(t, "113853", "DCM", "", "UIDREF", el{0x0040A124, "UI", uid}))
	return oneItemReport(t, items...), words
}

// stackLayers are the documents the stacks of the test below are drawn from:
// every one of some bases with one rule of some selectors and actions, or
// none; some the language refuses.
func stackLayers() []*v1.ProfileDocument {
	basic, option := profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")
	var out []*v1.ProfileDocument
	for _, bases := range [][]string{nil, {basic}, {option}, {basic, option}, {basic, option, profile.AnnexE("clean-descriptors")},
		{basic, option, profile.AnnexE("retain-device-identity"), profile.AnnexE("retain-uids")},
		{basic, profile.AnnexE("retain-patient-characteristics")}, {"nopacs/longitudinal:1"}, {"nopacs/strict:1"}} {
		out = append(out, layerDoc(bases))
		for _, sel := range []*v1.ProfileSelector{kw("TextValue"), pathSel(textPath), itemSel("DCM", "121009", "TEXT"), itemSel("DCM", "121106", "TEXT"),
			itemSel("DCM", "121060", "TEXT"), vrSel("UT"), {Kind: &v1.ProfileSelector_Group{Group: "0040"}},
			{Kind: &v1.ProfileSelector_ValuePattern{ValuePattern: &v1.ValuePatternSelector{Pattern: "planted1", Search: true}}}, kw("CodeMeaning"), kw("ContentSequence")} {
			for _, act := range []*v1.ProfileAction{aKeep, aClean, aRedact(`MRN\d{6}`, ""), aHash, aDummy, aEmpty, aRemove, aReplace("GIVEN")} {
				out = append(out, layerDoc(bases, rule("own", sel, act)))
			}
		}
	}
	return out
}

// TestNoStackKeepsWhatALayerRemoves guards that a stack only tightens, over
// stacks of two and three layers drawn at random, the same at every run: no
// text of a report's items that one of the layers alone takes out is in the
// file the stack writes.
func TestNoStackKeepsWhatALayerRemoves(t *testing.T) {
	const want = 15                      // stacks compared
	rng := rand.New(rand.NewPCG(20, 26)) //nolint:gosec // the same stacks at every run, not a secret
	docs := stackLayers()
	written := func(e *v1.ExpandedProfile) ([]byte, []string) {
		en, err := New(e, testKeys, Options{})
		if err != nil {
			t.Fatal(err)
		}
		ds, words := plantedReport(t)
		if _, err := en.Apply(context.Background(), ds, Reception{}); err != nil {
			t.Fatal(err)
		}
		return writeFile(t, ds), words
	}
	compared := 0
draw:
	for try := 0; compared < want; try++ {
		if try == 50*want {
			t.Fatalf("%d stacks compared of %d drawn, want %d", compared, try, want)
		}
		stack := make([]*v1.ProfileDocument, 2+rng.IntN(2))
		layers := make([]profile.Layer, len(stack))
		for i := range stack {
			stack[i] = docs[rng.IntN(len(docs))]
			e, problems := profile.Expand(stack[i], profile.Shipped())
			if problems != nil {
				continue draw // a rule the language refuses
			}
			kind := profile.LayerTenant + profile.LayerKind(i)
			layers[i] = profile.Layer{Kind: kind, Name: kind.String(), Expanded: e}
		}
		eff, problems := profile.Stack(layers...)
		if problems != nil {
			continue // it loosens the layer below, so it is never made
		}
		file, words := written(eff.Expanded())
		compared++
		for i := range stack {
			alone, _ := written(layers[i].Expanded)
			for _, w := range words {
				if bytes.Contains(file, []byte(w)) && !bytes.Contains(alone, []byte(w)) {
					t.Errorf("layer %d alone removes %q and the stack keeps it: %v", i, w, stack)
				}
			}
		}
	}
}

// TestAUIDUnderARemovedCommentIsSearchedFor guards the device observer's UID
// in an item nested under a comment a layer's table removes, while that layer
// keeps every UID by a rule of its own: the keep says nothing above another
// profile, so the UID, which the table remaps where the item stands, is
// searched for in what the file keeps.
func TestAUIDUnderARemovedCommentIsSearchedFor(t *testing.T) {
	const uid = "1.2.3.4711.2"
	device := contentItem(t, "121012", "Device Observer UID", "UIDREF", el{0x0040A124, "UI", uid})
	comment := contentItem(t, "121106", "Comment", "TEXT", el{0x0040A160, "UT", "typed"})
	if err := comment.Add(mustElem(t, el{tagContentSequence, "SQ", []*dataset.Dataset{device}})); err != nil {
		t.Fatal(err)
	}
	ds := oneItemReport(t, comment)
	rec := apply(t, stackEngine(t, layerDoc(nil), layerDoc([]string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")},
		rule("uids", kw("UID"), aKeep))), ds)
	absent(t, ds, uid)
	if !hasNeedle(rec, NeedleUID, uid) {
		t.Errorf("the needles are %v, want the UID among them", rec.Needles)
	}
}
