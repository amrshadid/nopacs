// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// srTypedName is the patient whose name srTyped holds.
const srTypedName = "Smith^Johnathan"

// contentBases are the basic profile, and with it the Clean Structured
// Content Option.
func contentBases() (alone, option []string) {
	return []string{profile.AnnexE("basic")}, []string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")}
}

// namedReport is a report of the patient srTypedName whose root holds the
// elements given beside its Content Sequence of items.
func namedReport(t testing.TB, root []el, items ...*dataset.Dataset) *dataset.Dataset {
	t.Helper()
	return build(t, append([]el{{tSOPClass, "UI", srStorage}, {tSOPInstance, "UI", "1.2.3.4"}, {tPatientID, "LO", "PAT001"},
		{tPatientName, "PN", srTypedName}, {0x0040A040, "CS", "CONTAINER"}, {0x0040A730, "SQ", items}}, root...)...)
}

// TestAValueBesideTheDeclaredTypeIsDecidedByItsOwnKind guards a Text Value
// (0040,A160) in a content item whose Value Type (0040,A040) is another, or
// that has none, and in the root of the report, itself a content item (PS3.3
// C.17.3): PS3.15 Table E.1-1 has no row for the element, so no rule of the
// basic profile names it. Under the Clean Structured Content Option the
// patient's name is cut out of it, as out of a text item of a concept Table
// E.3.4-1 does not list; under the basic profile alone it goes whole. The
// value the item declares is decided as before.
func TestAValueBesideTheDeclaredTypeIsDecidedByItsOwnKind(t *testing.T) {
	alone, option := contentBases()
	stray := el{0x0040A160, "UT", srTyped}
	num := measurement(t)
	value, _ := num.Get(tagOf(0x0040A300))
	untyped := func() *dataset.Dataset { return build(t, el{0x0040A010, "CS", "CONTAINS"}, stray) }
	for name, c := range map[string]struct {
		root  []el
		items func() []*dataset.Dataset
	}{
		"a number": {items: func() []*dataset.Dataset {
			it := localItem(t, "LOC1", "NUM", stray)
			if err := it.Add(value); err != nil {
				t.Fatal(err)
			}
			return []*dataset.Dataset{it}
		}},
		"a code":          {items: func() []*dataset.Dataset { return []*dataset.Dataset{localItem(t, "LOC1", "CODE", stray)} }},
		"a name":          {items: func() []*dataset.Dataset { return []*dataset.Dataset{localItem(t, "LOC1", "PNAME", stray)} }},
		"a container":     {items: func() []*dataset.Dataset { return []*dataset.Dataset{localItem(t, "LOC1", "CONTAINER", stray)} }},
		"an unknown type": {items: func() []*dataset.Dataset { return []*dataset.Dataset{localItem(t, "LOC1", "99TYPE", stray)} }},
		"no type":         {items: func() []*dataset.Dataset { return []*dataset.Dataset{untyped()} }},
		"the root":        {root: []el{stray}},
		"a nested no type": {items: func() []*dataset.Dataset {
			return []*dataset.Dataset{localItem(t, "LOC1", "CONTAINER", el{0x0040A730, "SQ", []*dataset.Dataset{untyped()}})}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			report := func() *dataset.Dataset {
				var items []*dataset.Dataset
				if c.items != nil {
					items = c.items()
				}
				return namedReport(t, c.root, items...)
			}
			ds := report()
			apply(t, reportEngine(t, option), ds)
			file := writeFile(t, ds)
			if bytes.Contains(file, []byte("Johnathan")) || !bytes.Contains(file, []byte("called 555-0123")) {
				t.Errorf("under the option the name stays is %v, the rest of the text stays is %v; want the name alone cut",
					bytes.Contains(file, []byte("Johnathan")), bytes.Contains(file, []byte("called 555-0123")))
			}
			if name == "a number" && !bytes.Contains(file, []byte(srDistance)) {
				t.Error("the number the item declares is not in the written file")
			}
			ds = report()
			apply(t, reportEngine(t, alone), ds)
			if bytes.Contains(writeFile(t, ds), []byte("called")) {
				t.Error("the text is in the file the basic profile alone made")
			}
		})
	}
}

// TestAValueBesideTheDeclaredTypeTakesItsConceptsRow guards a Text Value in
// an item of a concept PS3.15 Table E.3.4-1 lists for a text, declared as
// another value type or as none: what the table removes of the concept goes,
// though the item stays, what it replaces becomes a dummy, and a value that
// identifies is still searched for, so it is cut out of a description. A
// UID, a name and a date beside the type are decided as the basic profile
// decides their elements.
func TestAValueBesideTheDeclaredTypeTakesItsConceptsRow(t *testing.T) {
	_, option := contentBases()
	const org = "Saint Example Hospital"
	for _, c := range []struct{ code, valueType, want string }{
		{"121009", "CODE", "-"}, {"121009", "", "-"}, {"121106", "NUM", "-"}, {"121071", "CODE", "DUMMY"},
	} {
		t.Run(c.code+" "+c.valueType, func(t *testing.T) {
			it := codedItem(t, c.code, "DCM", "A concept", c.valueType, el{0x0040A160, "UT", org}, el{0x0040A124, "UI", "1.2.3.77"},
				el{0x0040A123, "PN", srObserver}, el{0x0040A121, "DA", "20240102"})
			if c.valueType == "" {
				it.Remove(tagOf(0x0040A040))
			}
			ds := namedReport(t, []el{{tStudyDesc, "LO", "read at " + org}}, it)
			bases := option
			if c.code == "121009" {
				bases = append(bases, profile.AnnexE("clean-descriptors"))
			}
			rec := apply(t, reportEngine(t, bases), ds)
			got, has := text(item(t, ds, 0x0040A730, 0), 0x0040A160)
			if !has {
				got = "-"
			}
			if got != c.want {
				t.Errorf("the text is %q, want %q", got, c.want)
			}
			if u, _ := text(item(t, ds, 0x0040A730, 0), 0x0040A124); u != RemapUID(testKeys.UID, "1.2.3.77") {
				t.Errorf("the UID is %q, want it remapped", u)
			}
			file := writeFile(t, ds)
			for _, v := range []string{"Reader", "20240102"} {
				if bytes.Contains(file, []byte(v)) {
					t.Errorf("%q is in the written file", v)
				}
			}
			if c.code == "121009" && (!hasNeedle(rec, NeedleText, org) || strings.Contains(mustText(t, ds, tStudyDesc), "Saint")) {
				t.Errorf("the description is %q, want the organization's name searched for and cut", mustText(t, ds, tStudyDesc))
			}
		})
	}
}

// TestOwnRulesOverAValueBesideTheDeclaredType guards which rule of a person's
// own stands over the table for such a value: one that names Text Value
// keeps it, one over its VR does not keep what the table removes, a refusal
// of the file still refuses it, and a version that removes what no rule names
// still removes it where the table would clean it.
func TestOwnRulesOverAValueBesideTheDeclaredType(t *testing.T) {
	_, option := contentBases()
	report := func(code string) *dataset.Dataset {
		return namedReport(t, nil, contentItem(t, code, "A concept", "CODE", el{0x0040A160, "UT", plantedText}))
	}
	for _, c := range []struct {
		name  string
		bases []string
		code  string
		rules []*v1.ProfileRule
		stays bool
	}{
		{"by its tag", option, "121106", []*v1.ProfileRule{rule("r", kw("TextValue"), aKeep)}, true},
		{"by its VR, a comment", option, "121106", []*v1.ProfileRule{rule("r", vrSel("UT"), aKeep)}, false},
		{"by its VR, an unlisted", option, "121206", []*v1.ProfileRule{rule("r", vrSel("UT"), aKeep)}, true},
		{"strict", []string{"nopacs/strict:1"}, "121206", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ds := report(c.code)
			apply(t, reportEngine(t, c.bases, c.rules...), ds)
			if got := bytes.Contains(writeFile(t, ds), []byte(plantedText)); got != c.stays {
				t.Errorf("the text stays is %v, want %v", got, c.stays)
			}
		})
	}
	if _, err := reportEngine(t, option, rule("r", vrSel("UT"), aQuarantine)).Apply(t.Context(), report("121106"), Reception{}); err == nil {
		t.Error("a rule that refuses every UT let the file through")
	}
}

// tableItem is a TABLE content item (PS3.3 C.18.10) of the cells given.
func tableItem(t testing.TB, cells ...*dataset.Dataset) *dataset.Dataset {
	t.Helper()
	table := build(t, el{0x0040A802, "UL", "\x01\x00\x00\x00"}, el{0x0040A803, "UL", "\x01\x00\x00\x00"}, el{0x0040A808, "SQ", cells})
	return localItem(t, "LOCT", "TABLE", el{0x0040A801, "SQ", []*dataset.Dataset{table}})
}

// TestTheCellsOfATableAreDecided guards the typed cells of a TABLE item
// (PS3.3 C.18.10): Selector UC Value (0072,006F), for which PS3.15 Table
// E.1-1 has no row, loses the patient's name under the Clean Structured
// Content Option and is left empty under the basic profile alone; Selector UI
// Value (0072,007F) is remapped, and kept under Retain UIDs; bytes nobody
// reads (Selector OW Value) are emptied, as no cell may hold them; a number
// stays; and Selector DT Value keeps its row. The same elements outside a
// report (a hanging protocol's) are left to the rules.
func TestTheCellsOfATableAreDecided(t *testing.T) {
	alone, option := contentBases()
	typed := "Johnathan Smith called"
	cells := func() []el {
		return []el{{0x0072006F, "UC", typed}, {0x0072007F, "UI", "1.2.3.77"}, {0x00720069, "OW", "JOHN"},
			{0x00720063, "DT", "20240102"}, {0x00720072, "DS", srDistance}}
	}
	inTable := func(ds *dataset.Dataset, at ...uint32) *dataset.Dataset {
		for _, s := range append(at, 0x0040A801, 0x0040A808) {
			ds = item(t, ds, s, 0)
		}
		return ds
	}
	for name, bases := range map[string][]string{"option": option, "retain": append(option, profile.AnnexE("retain-uids"))} {
		t.Run(name, func(t *testing.T) {
			ds := namedReport(t, nil, tableItem(t, build(t, cells()...)))
			apply(t, reportEngine(t, bases), ds)
			cell := inTable(ds, 0x0040A730)
			if got, _ := text(cell, 0x0072006F); strings.Contains(got, "Johnathan") || !strings.Contains(got, "called") {
				t.Errorf("the text cell is %q, want the name cut and the rest kept", got)
			}
			want := RemapUID(testKeys.UID, "1.2.3.77")
			if name == "retain" {
				want = "1.2.3.77"
			}
			if got, _ := text(cell, 0x0072007F); got != want {
				t.Errorf("the UID cell is %q, want %q", got, want)
			}
			if got, has := text(cell, 0x00720069); got != "" || !has {
				t.Errorf("the bytes of a cell are %q, want them emptied", got)
			}
			if got, _ := text(cell, 0x00720063); strings.HasPrefix(got, "20240102") {
				t.Errorf("the date cell is %q, want a dummy", got)
			}
			if got, _ := text(cell, 0x00720072); got != srDistance {
				t.Errorf("the number is %q, want %q", got, srDistance)
			}
		})
	}
	t.Run("the basic profile alone", func(t *testing.T) {
		// A cleaned Content Sequence keeps the table's item without the option.
		ds := namedReport(t, nil, tableItem(t, build(t, cells()...)))
		apply(t, reportEngine(t, alone, rule("r", kw("ContentSequence"), aClean)), ds)
		if got, has := text(inTable(ds, 0x0040A730), 0x0072006F); got != "" || !has {
			t.Errorf("the text cell is %q, want it emptied", got)
		}
		ds = namedReport(t, nil, tableItem(t, build(t, cells()...)))
		apply(t, reportEngine(t, alone), ds)
		if bytes.Contains(writeFile(t, ds), []byte("called")) {
			t.Error("the cell's text is in the written file")
		}
	})
	t.Run("outside a report", func(t *testing.T) {
		ds := build(t, el{tSOPClass, "UI", srStorage}, el{tSOPInstance, "UI", "1.2.3.4"}, el{tPatientID, "LO", "PAT001"},
			el{0x00720022, "SQ", []*dataset.Dataset{build(t, el{0x0072006F, "UC", typed})}})
		apply(t, reportEngine(t, option), ds)
		if got, _ := text(item(t, ds, 0x00720022, 0), 0x0072006F); got != typed {
			t.Errorf("the selector's text is %q, want it left to the rules", got)
		}
	})
}

// TestARuleThatKeepsACellRecordsNoCode guards the codes a file claims (PS3.15
// E.1.1) when a rule of the version's own keeps the text of a table's cell:
// by its tag, its VR or its group. A clean of it leaves no more than the
// Clean Structured Content Option does, and claims its codes, but more than
// the basic profile alone, which empties it.
func TestARuleThatKeepsACellRecordsNoCode(t *testing.T) {
	alone, option := contentBases()
	group := &v1.ProfileSelector{Kind: &v1.ProfileSelector_Group{Group: "0072"}}
	for _, c := range []struct {
		name  string
		bases []string
		rule  *v1.ProfileRule
		codes int
	}{
		{"by its tag", option, rule("r", kw("SelectorUCValue"), aKeep), 0},
		{"by its VR", option, rule("r", vrSel("UC"), aKeep), 0},
		{"by its group", option, rule("r", group, aKeep), 0},
		{"a UID by its tag", option, rule("r", kw("SelectorUIValue"), aKeep), 0},
		{"cleaned", option, rule("r", kw("SelectorUCValue"), aClean), 2},
		{"cleaned, the basic profile alone", alone, rule("r", kw("SelectorUCValue"), aClean), 0},
		{"removed", option, rule("r", vrSel("UC"), aRemove), 2},
		{"a number", option, rule("r", kw("SelectorDSValue"), aKeep), 2},
		{"the root's text", option, rule("r", pathSel("TextValue"), aKeep), 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			ds := namedReport(t, nil, tableItem(t, build(t, el{0x0072006F, "UC", "typed"})))
			apply(t, reportEngine(t, c.bases, c.rule), ds)
			if codes := readCodes(readFile(t, writeFile(t, ds))); len(codes) != c.codes {
				t.Errorf("the file records the codes %v, want %d", codes, c.codes)
			}
		})
	}
}

// pointer is a Referenced Content Item Identifier (0040,DB73) of the
// positions given (PS3.3 Table C.17-6).
func pointer(at ...uint32) el {
	var b []byte
	for _, v := range at {
		b = binary.LittleEndian.AppendUint32(b, v)
	}
	return el{tagReferencedContentItem, "UL", string(b)}
}

// reference is a content item by reference (PS3.3 C.17.3.2.5).
func reference(t testing.TB, p el) *dataset.Dataset {
	t.Helper()
	return build(t, el{0x0040A010, "CS", "INFERRED FROM"}, p)
}

// referredConcept returns the code of the concept the first pointer found in
// ds names in the report top, "" for none.
func referredConcept(t testing.TB, top, ds *dataset.Dataset) string {
	t.Helper()
	at := ds.Ints(tagOf(tagReferencedContentItem))
	if len(at) == 0 || at[0] != 1 {
		return ""
	}
	to := top
	for _, v := range at[1:] {
		next, err := to.GetSequenceDataset(tagOf(0x0040A730), v-1)
		if err != nil {
			return "nothing"
		}
		to = next
	}
	concept, _ := contentItemOf(to)
	if concept == nil {
		return "no concept"
	}
	return concept.Value
}

// TestAReferenceNamesTheSameItemAfterARemoval guards Referenced Content Item
// Identifier (0040,DB73), which names an item by its position in the content
// tree (PS3.3 Table C.17-6): items the profile removes before the target, at
// one level or several, move it, and the identifier is written anew, in an
// item by reference and in a table's cell; one whose target no removal moves
// is not touched.
func TestAReferenceNamesTheSameItemAfterARemoval(t *testing.T) {
	_, option := contentBases()
	comment := func() *dataset.Dataset {
		return contentItem(t, "121106", "Comment", "TEXT", el{0x0040A160, "UT", srComment})
	}
	nested := func(items ...*dataset.Dataset) *dataset.Dataset {
		return localItem(t, "LOCC", "CONTAINER", el{0x0040A730, "SQ", items})
	}
	note := func(code string) *dataset.Dataset { return localItem(t, code, "TEXT", el{0x0040A160, "UT", "a note"}) }
	for _, c := range []struct {
		name string
		at   []uint32
		want string
	}{
		{"a sibling", []uint32{1, 3}, "LOC3"}, {"two levels", []uint32{1, 4, 3}, "LOC43"}, {"three levels", []uint32{1, 4, 4, 2}, "LOC442"},
		{"the first, which stays", []uint32{1, 1}, "LOC1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ds := namedReport(t, nil, note("LOC1"), comment(), note("LOC3"),
				nested(comment(), note("LOC42"), note("LOC43"), nested(comment(), note("LOC442"))),
				codedItem(t, "LOC5", "99LOCAL", "By reference", "CONTAINER", el{0x0040A730, "SQ", []*dataset.Dataset{reference(t, pointer(c.at...))}}),
				tableItem(t, build(t, pointer(c.at...))))
			rec := apply(t, reportEngine(t, option), ds)
			back := readFile(t, writeFile(t, ds))
			if got := strings.Join(conceptsOf(t, back), " "); got != "LOC1 LOC3 LOCC LOC5 LOCT" {
				t.Fatalf("the report holds %q", got)
			}
			byReference := item(t, item(t, back, 0x0040A730, 3), 0x0040A730, 0)
			cell := item(t, item(t, item(t, back, 0x0040A730, 4), 0x0040A801, 0), 0x0040A808, 0)
			for where, it := range map[string]*dataset.Dataset{"the item": byReference, "the cell": cell} {
				if got := referredConcept(t, back, it); got != c.want {
					t.Errorf("%s names %q, want %q", where, got, c.want)
				}
			}
			changed := 0
			for _, e := range rec.Entries {
				if e.Tag == tagReferencedContentItem && e.Changed {
					changed++
				}
			}
			if moved := c.want != "LOC1"; (changed == 2) != moved || (changed == 0) == moved {
				t.Errorf("the record says %d identifiers changed", changed)
			}
		})
	}
}

// TestAReferenceToNothingLeavesTheReport guards an item by reference whose
// target the profile removed, alone or in an item around it, and one whose
// identifier names no item of the report or cannot be read: it is removed
// with what it holds and the record says so, never left to name another item,
// and an item that refers to one so removed goes too. A reference to the root
// stays.
func TestAReferenceToNothingLeavesTheReport(t *testing.T) {
	_, option := contentBases()
	within := func() *dataset.Dataset {
		return codedItem(t, "121106", "DCM", "Comment", "TEXT", el{0x0040A160, "UT", srComment},
			el{0x0040A730, "SQ", []*dataset.Dataset{localItem(t, "LOC11", "NUM")}})
	}
	for _, c := range []struct {
		name string
		p    el
		stay bool
	}{
		{"removed", pointer(1, 1), false}, {"in a removed item", pointer(1, 1, 1), false}, {"past the last item", pointer(1, 9), false},
		{"below an item of none", pointer(1, 2, 1), false}, {"not from the root", pointer(2, 2), false}, {"position zero", pointer(1, 0), false},
		{"empty", el{tagReferencedContentItem, "UL", ""}, false}, {"cut", el{tagReferencedContentItem, "UL", "\x01\x00\x00\x00\x02\x00"}, false},
		{"another VR", el{tagReferencedContentItem, "LO", "SMITHJOHN"}, false},
		{"an item that goes with its own target", pointer(1, 4), false},
		{"the root", pointer(1), true}, {"an item that stays", pointer(1, 2), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			second := localItem(t, "LOC2", "TEXT", el{0x0040A160, "UT", "a note"})
			ds := namedReport(t, nil, within(), second, localItem(t, "LOC3", "CONTAINER", el{0x0040A730, "SQ", []*dataset.Dataset{reference(t, c.p)}}),
				reference(t, pointer(1, 1)))
			rec := apply(t, reportEngine(t, option), ds)
			back := readFile(t, writeFile(t, ds))
			if got := strings.Join(conceptsOf(t, back), " "); got != "LOC2 LOC3" {
				t.Fatalf("the report holds %q, want the comment and the reference to it gone", got)
			}
			holder := item(t, back, 0x0040A730, 1)
			if got := len(conceptsOf(t, holder)) == 1; got != c.stay {
				t.Fatalf("the reference stays is %v, want %v", got, c.stay)
			}
			said := false
			for _, e := range rec.Entries {
				said = said || e.Changed && e.Action == "remove" && e.Path == "0040A730[2]/0040A730[0]"
			}
			if said == c.stay {
				t.Errorf("the record says the reference is removed: %v", said)
			}
			if bytes.Contains(writeFile(t, ds), []byte("SMITHJOHN")) {
				t.Error("what the identifier held is in the written file")
			}
		})
	}
}

// TestARuleOverAnotherVRKeepsNoItemTheTableRemoves guards the codes a file
// claims when it writes Text Value (0040,A160) in a VR that is not the
// element's (PS3.6: UT): a rule over every LT, or a pattern over them, that
// keeps what it selects was not written for that element, so it does not
// save the comment PS3.15 Table E.3.4-1 removes, and the codes of the profile
// (PS3.15 E.1.1) stay true. One that removes the value or refuses the file
// still does.
func TestARuleOverAnotherVRKeepsNoItemTheTableRemoves(t *testing.T) {
	_, option := contentBases()
	pattern := &v1.ProfileSelector{Kind: &v1.ProfileSelector_ValuePattern{ValuePattern: &v1.ValuePatternSelector{Pattern: ".*", Vr: "LT"}}}
	report := func() *dataset.Dataset {
		return namedReport(t, nil, contentItem(t, "121071", "Finding", "TEXT", el{0x0040A160, "LT", plantedText}),
			contentItem(t, "121106", "Comment", "TEXT", el{0x0040A160, "LT", plantedText}))
	}
	for name, r := range map[string]*v1.ProfileRule{
		"kept by its VR": rule("r", vrSel("LT"), aKeep), "cleaned by its VR": rule("r", vrSel("LT"), aClean),
		"kept by a pattern": rule("r", pattern, aKeep), "removed by its VR": rule("r", vrSel("LT"), aRemove),
	} {
		t.Run(name, func(t *testing.T) {
			ds := report()
			apply(t, reportEngine(t, option, r), ds)
			file := writeFile(t, ds)
			if bytes.Contains(file, []byte(plantedText)) {
				t.Error("the text of an item the table takes out is in the written file")
			}
			if codes := readCodes(readFile(t, file)); len(codes) != 2 {
				t.Errorf("the file records the codes %v, want the profile's two", codes)
			}
		})
	}
	if _, err := reportEngine(t, option, rule("r", vrSel("LT"), aQuarantine)).Apply(t.Context(), report(), Reception{}); err == nil {
		t.Error("a rule that refuses every LT let the file through")
	}
}
