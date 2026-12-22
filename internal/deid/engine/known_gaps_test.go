// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/anonymize"
	"github.com/amrshadid/go-dicom/compress"
	"github.com/amrshadid/go-dicom/dataset"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// srStorage is Comprehensive SR Storage (PS3.6 Table A-1).
const srStorage = "1.2.840.10008.5.1.4.1.1.88.33"

// contentItem is a content item of a structured report (PS3.3 C.17.3): its
// concept, its value type and its value.
func contentItem(t testing.TB, code, meaning, valueType string, value el) *dataset.Dataset {
	t.Helper()
	concept := build(t, el{tagCodeValue, "SH", code}, el{tagCodingScheme, "SH", "DCM"}, el{0x00080104, "LO", meaning})
	return build(t, el{0x0040A010, "CS", "CONTAINS"}, el{0x0040A040, "CS", valueType},
		el{tagConceptNameCode, "SQ", []*dataset.Dataset{concept}}, value)
}

// reportText is a structured report whose one content item holds the text
// given, as a person typed it.
func reportText(t testing.TB, typed string) *dataset.Dataset {
	t.Helper()
	return build(t, el{tSOPClass, "UI", srStorage}, el{tSOPInstance, "UI", "1.2.3.4"}, el{tPatientID, "LO", "PAT001"},
		el{0x0040A730, "SQ", []*dataset.Dataset{contentItem(t, "121071", "Finding", "TEXT", el{0x0040A160, "UT", typed})}})
}

// noNote fails when the note is anywhere in the file written.
func noNote(note string) func(*testing.T, *dataset.Dataset) {
	return func(t *testing.T, ds *dataset.Dataset) {
		if bytes.Contains(writeFile(t, ds), []byte(note)) {
			t.Error("the text typed into the report is in the written file")
		}
	}
}

// TestWhatDeidentifiersOftenMiss guards the engine, under the bases of
// PS3.15 Annex E, against the gaps other de-identifiers had: a UID element
// of several values replaced as one; a dummy of no length, where Table
// E.1-1 asks for one that is not empty (E.1.1, D); the free text of an
// overlay left when its data went, since the table names only the data and
// the comments, at the top level, in an item, or in a group past 601E, which
// the table does not name at all; no word on whether dates were moved (E.3.6); names and UIDs
// left in a structured report's items (E.3.4); text in the comments of a
// JPEG 2000 codestream (an HTJ2K one's: TestJ2KWalkTakesWhatEncodersWrite); and a private element a rule keeps swept
// away with the private groups (E.3.10).
func TestWhatDeidentifiersOftenMiss(t *testing.T) {
	const seriesNote = "seen by Roe, ward 7"
	basic := profile.AnnexE("basic")
	with := func(els ...el) *dataset.Dataset {
		return build(t, append([]el{{tSOPClass, "UI", ctImageStorage}, {tSOPInstance, "UI", "1.2.3.4"}, {tPatientID, "LO", "PAT001"}}, els...)...)
	}
	temporal := func(want string) func(*testing.T, *dataset.Dataset) {
		return func(t *testing.T, ds *dataset.Dataset) {
			if got, _ := text(ds, tagTemporalModified); got != want {
				t.Errorf("(0028,0303) = %q, want %q", got, want)
			}
		}
	}
	noComment := func(t *testing.T, ds *dataset.Dataset) {
		if bytes.Contains(writeFile(t, ds), []byte("DOE^JOHN")) {
			t.Error("a name in the codestream's comments is in the written file")
		}
	}
	for _, c := range []struct {
		name  string
		bases []string
		rules []*v1.ProfileRule
		ds    *dataset.Dataset
		check func(t *testing.T, ds *dataset.Dataset)
	}{
		{"each value of a UID element", []string{basic}, nil, with(el{0x00080058, "UI", `1.2.3.5\1.2.3.6`}), func(t *testing.T, ds *dataset.Dataset) {
			want := RemapUID(testKeys.UID, "1.2.3.5") + `\` + RemapUID(testKeys.UID, "1.2.3.6")
			if got, _ := text(ds, 0x00080058); got != want {
				t.Errorf("(0008,0058) = %q, want %q", got, want)
			}
		}},
		{"every element of an overlay", []string{basic}, nil, with(
			el{0x60020010, "US", []byte{8, 0}}, el{0x60020011, "US", []byte{8, 0}}, el{0x60020022, "LO", seriesNote}, el{0x60020040, "CS", "G"},
			el{0x60021500, "LO", seriesNote}, el{0x60023000, "OW", []byte{1, 0}}, el{0x60024000, "LT", seriesNote}), func(t *testing.T, ds *dataset.Dataset) {
			for _, tg := range ds.Tags() {
				if tg.Group()>>8 == 0x60 {
					v, _ := text(ds, uint32(tg))
					t.Errorf("%s of the removed overlay is kept: %q", tg, v)
				}
			}
		}},
		{"an overlay a rule keeps", []string{basic}, []*v1.ProfileRule{rule("overlay", pathSel("60003000"), aKeep)},
			with(el{0x60000010, "US", []byte{8, 0}}, el{0x60003000, "OW", []byte{1, 0}}), func(t *testing.T, ds *dataset.Dataset) {
				if !ds.Contains(tagOf(0x60000010)) || !ds.Contains(tagOf(0x60003000)) {
					t.Error("an overlay whose data a rule keeps lost its data or its rows")
				}
			}},
		{"an overlay in an item, its data kept elsewhere", []string{basic}, []*v1.ProfileRule{
			rule("items", pathSel("00081140"), aKeep), rule("overlay", pathSel("60003000"), aKeep)},
			with(el{0x00081140, "SQ", []*dataset.Dataset{build(t, el{0x60000010, "US", []byte{8, 0}}, el{0x60000022, "LO", seriesNote},
				el{0x60001500, "LO", seriesNote}, el{0x60003000, "OW", []byte{1, 0}})}}), func(t *testing.T, ds *dataset.Dataset) {
				for _, tg := range item(t, ds, 0x00081140, 0).Tags() {
					t.Errorf("%s of the overlay removed from the item is kept", tg)
				}
			}},
		{"an overlay a rule keeps in an item alone", []string{basic}, []*v1.ProfileRule{
			rule("items", pathSel("00081140"), aKeep), rule("overlay", pathSel("00081140[*]/60003000"), aKeep)},
			with(el{0x60000010, "US", []byte{8, 0}}, el{0x60000022, "LO", seriesNote}, el{0x60003000, "OW", []byte{1, 0}},
				el{0x00081140, "SQ", []*dataset.Dataset{build(t, el{0x60000010, "US", []byte{8, 0}}, el{0x60003000, "OW", []byte{1, 0}})}}),
			func(t *testing.T, ds *dataset.Dataset) {
				in := item(t, ds, 0x00081140, 0)
				if !in.Contains(tagOf(0x60000010)) || !in.Contains(tagOf(0x60003000)) {
					t.Error("an item's overlay whose data a rule keeps there lost its data or its rows")
				}
				if ds.Contains(tagOf(0x60000010)) || ds.Contains(tagOf(0x60000022)) || ds.Contains(tagOf(0x60003000)) {
					t.Error("the top level's overlay is kept by a rule for an item's")
				}
			}},
		{"an overlay in a group the standard does not define", []string{basic}, []*v1.ProfileRule{rule("overlay", pathSel("60003000"), aKeep)}, with(
			el{0x60200022, "LO", seriesNote}, el{0x60203000, "OW", []byte{1, 0}}, el{0x60FE1500, "LO", seriesNote}, el{0x60FE4000, "LT", seriesNote}),
			func(t *testing.T, ds *dataset.Dataset) {
				for _, tg := range ds.Tags() {
					if tg.Group()>>8 == 0x60 {
						t.Errorf("%s of an overlay no rule names is kept", tg)
					}
				}
			}},
		{"an overlay in such a group a rule keeps", []string{basic}, []*v1.ProfileRule{rule("overlay", pathSel("60203000"), aKeep)},
			with(el{0x60200010, "US", []byte{8, 0}}, el{0x60203000, "OW", []byte{1, 0}}), func(t *testing.T, ds *dataset.Dataset) {
				if !ds.Contains(tagOf(0x60200010)) || !ds.Contains(tagOf(0x60203000)) {
					t.Error("an overlay whose data a rule keeps lost its data or its rows")
				}
			}},
		{"the comments of such a group, the data of every group kept", []string{basic}, keepOverlayData(),
			with(el{0x60003000, "OW", []byte{1, 0}}, el{0x60203000, "OW", []byte{1, 0}}, el{0x60204000, "LT", seriesNote}), func(t *testing.T, ds *dataset.Dataset) {
				if !ds.Contains(tagOf(0x60003000)) || !ds.Contains(tagOf(0x60203000)) {
					t.Error("an overlay whose data the rules keep lost it")
				}
				if ds.Contains(tagOf(0x60204000)) {
					t.Error("the comments of an overlay are kept where the profile removes those of every other group")
				}
			}},
		{"an overlay in such a group under a profile that removes none", []string{profile.AnnexE("retain-uids")}, nil,
			with(el{0x60200010, "US", []byte{8, 0}}, el{0x60203000, "OW", []byte{1, 0}}), func(t *testing.T, ds *dataset.Dataset) {
				if !ds.Contains(tagOf(0x60200010)) || !ds.Contains(tagOf(0x60203000)) {
					t.Error("a profile that names no overlay removed one")
				}
			}},
		{"dates kept, said", []string{basic, profile.AnnexE("retain-longitudinal-full-dates")}, nil, with(), temporal("UNMODIFIED")},
		{"dates moved, said", []string{basic, profile.AnnexE("retain-longitudinal-modified-dates")}, nil, with(), temporal("MODIFIED")},
		{"a structured report's names and UIDs", []string{basic, profile.AnnexE("clean-structured-content")}, nil, build(t,
			el{tSOPClass, "UI", srStorage}, el{tSOPInstance, "UI", "1.2.3.4"}, el{tPatientID, "LO", "PAT001"},
			el{0x0040A730, "SQ", []*dataset.Dataset{
				contentItem(t, "121008", "Person Observer Name", "PNAME", el{0x0040A123, "PN", "Reader^Robert"}),
				contentItem(t, "121012", "Device Observer UID", "UIDREF", el{0x0040A124, "UI", "1.2.3.77"}),
			}}), func(t *testing.T, ds *dataset.Dataset) {
			if got, _ := text(item(t, ds, 0x0040A730, 0), 0x0040A123); got == "" || strings.Contains(got, "Reader") {
				t.Errorf("the observer's name became %q, want a dummy", got)
			}
			if got, _ := text(item(t, ds, 0x0040A730, 1), 0x0040A124); got != RemapUID(testKeys.UID, "1.2.3.77") {
				t.Errorf("the device's UID became %q, want it remapped", got)
			}
			// Each item is treated by its concept (PS3.15 Table E.3.4-1),
			// so the file says the option was applied.
			if codes := readCodes(ds); len(codes) != 2 || codes[0].Value != "113100" || codes[1].Value != "113104" {
				t.Errorf("the file records the codes %v, want the basic profile's and the option's", codes)
			}
		}},
		{"text typed into a structured report, the strict base", []string{"nopacs/strict:1"}, nil, reportText(t, seriesNote), noNote(seriesNote)},
		{"text typed into a structured report, a rule", []string{basic, profile.AnnexE("clean-structured-content")},
			[]*v1.ProfileRule{rule("report-text", kw("TextValue"), aRemove)}, reportText(t, seriesNote), noNote(seriesNote)},
		{"JPEG 2000 comments", nil, nil, jpegImage(t, compress.JPEG2000Lossless, func(f []byte) []byte { return planted(t, f, j2kName) }), noComment},
		{"a private element a rule keeps", []string{basic}, []*v1.ProfileRule{rule("vendor", privSel("VENDOR", "0019", "10"), aKeep)},
			with(el{0x00190010, "LO", "VENDOR"}, el{0x00191010, "LO", "kept"}, el{0x00191011, "LO", "dropped"}), func(t *testing.T, ds *dataset.Dataset) {
				if got, _ := text(ds, 0x00191010); got != "kept" || !ds.Contains(tagOf(0x00190010)) || ds.Contains(tagOf(0x00191011)) {
					t.Errorf("the kept element is %q, its creator kept %v, the other one kept %v; want it, with its creator, alone", got,
						ds.Contains(tagOf(0x00190010)), ds.Contains(tagOf(0x00191011)))
				}
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			en := pixelEngine(t, nil)
			if c.bases != nil {
				en = newDocEngine(t, testKeys, Options{}, &v1.ProfileDocument{Bases: c.bases, Rules: c.rules})
			}
			apply(t, en, c.ds)
			c.check(t, c.ds)
		})
	}

	t.Run("a dummy of every row that asks for one", func(t *testing.T) {
		en := newDocEngine(t, testKeys, Options{}, &v1.ProfileDocument{Bases: []string{basic}})
		rows := 0
		for _, row := range anonymize.ProfileTable() {
			vr, _, _ := strings.Cut(row.Tag.GetVR(), " or ")
			original, ok := Dummy(vr)
			if row.Basic() != "D" || !ok { // a sequence's dummy has no items
				continue
			}
			rows++
			// A value of the VR that is not its dummy.
			original[len(original)-1]++
			ds := with(el{uint32(row.Tag), vr, original})
			apply(t, en, ds)
			got, present := ds.Get(row.Tag)
			if !present {
				t.Errorf("%s %s is removed, want a dummy", row.Tag, row.Name)
				continue
			}
			if b, _ := got.Bytes(); len(b) == 0 || bytes.Equal(b, original) {
				t.Errorf("%s %s (%s) became %q, want a dummy that is not empty", row.Tag, row.Name, vr, b)
			}
		}
		if rows < 80 {
			t.Errorf("%d rows were tried, want the table's", rows)
		}
	})
}

// keepOverlayData is a rule for the Overlay Data of each group the standard
// defines, 6000 to 601E, that keeps it.
func keepOverlayData() []*v1.ProfileRule {
	var out []*v1.ProfileRule
	for g := firstOverlayGroup; g <= lastOverlayGroup; g += 2 {
		out = append(out, rule(fmt.Sprintf("overlay-%04x", g), pathSel(fmt.Sprintf("%04X3000", g)), aKeep))
	}
	return out
}
