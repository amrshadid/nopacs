// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// The values the structured report of these tests holds.
const (
	srObserver     = "Reader^Robert"
	srOrganization = "Saint Example Hospital"
	srComment      = "call the reader at 555-0199"
	srFinding      = "mass seen by the reader on ward 7"
	srDevice       = "SCANNER-ROOM-3"
	srDistance     = "12.5"
)

// codedItem is a content item of a concept of the coding scheme given.
func codedItem(t testing.TB, code, scheme, meaning, valueType string, value ...el) *dataset.Dataset {
	t.Helper()
	concept := build(t, el{tagCodeValue, "SH", code}, el{tagCodingScheme, "SH", scheme}, el{0x00080104, "LO", meaning})
	return build(t, append([]el{{0x0040A010, "CS", "CONTAINS"}, {0x0040A040, "CS", valueType},
		{tagConceptNameCode, "SQ", []*dataset.Dataset{concept}}}, value...)...)
}

// measurement is a NUM content item of a concept Table E.3.4-1 does not
// list, a distance of srDistance millimeters (PS3.3 C.18.1).
func measurement(t testing.TB) *dataset.Dataset {
	t.Helper()
	mm := build(t, el{tagCodeValue, "SH", "mm"}, el{tagCodingScheme, "SH", "UCUM"}, el{0x00080104, "LO", "millimeter"})
	value := build(t, el{0x0040A30A, "DS", srDistance}, el{0x004008EA, "SQ", []*dataset.Dataset{mm}})
	return codedItem(t, "121206", "DCM", "Distance", "NUM", el{0x0040A300, "SQ", []*dataset.Dataset{value}})
}

// structuredReport is a report whose content holds an observer's name and
// organization, a comment, a finding, a device's name and a measurement,
// the observer's name once more inside a container of a local concept.
func structuredReport(t testing.TB) *dataset.Dataset {
	t.Helper()
	return describedReport(t, "report read by "+srObserver)
}

// describedReport is structuredReport with the Study Description given.
func describedReport(t testing.TB, description string) *dataset.Dataset {
	t.Helper()
	container := codedItem(t, "LOC01", "99LOCAL", "Reading", "CONTAINER",
		el{0x0040A730, "SQ", []*dataset.Dataset{contentItem(t, "121008", "Person Observer Name", "PNAME", el{0x0040A123, "PN", srObserver})}})
	return build(t, el{tSOPClass, "UI", srStorage}, el{tSOPInstance, "UI", "1.2.3.4"}, el{tPatientID, "LO", "PAT001"},
		el{tStudyDesc, "LO", description},
		el{0x0040A730, "SQ", []*dataset.Dataset{
			contentItem(t, "121008", "Person Observer Name", "PNAME", el{0x0040A123, "PN", srObserver}),
			contentItem(t, "121009", "Person Observer's Organization Name", "TEXT", el{0x0040A160, "UT", srOrganization}),
			contentItem(t, "121106", "Comment", "TEXT", el{0x0040A160, "UT", srComment}),
			contentItem(t, "121071", "Finding", "TEXT", el{0x0040A160, "UT", srFinding}),
			contentItem(t, "121013", "Device Observer Name", "TEXT", el{0x0040A160, "UT", srDevice}),
			measurement(t),
			container,
		}})
}

// conceptsOf returns the code value of the concept of each item of the
// Content Sequence of ds, in order.
func conceptsOf(t testing.TB, ds *dataset.Dataset) []string {
	t.Helper()
	var out []string
	for i := 0; ; i++ {
		it, err := ds.GetSequenceDataset(tagOf(0x0040A730), i)
		if err != nil {
			return out
		}
		concept, _ := contentItemOf(it)
		if concept == nil {
			out = append(out, "")
			continue
		}
		out = append(out, concept.Value)
	}
}

// reportEngine is an Engine over the bases given and the rules.
func reportEngine(t testing.TB, bases []string, rules ...*v1.ProfileRule) *Engine {
	t.Helper()
	return newDocEngine(t, testKeys, Options{}, &v1.ProfileDocument{Bases: bases, Rules: rules})
}

// TestContentItemsAreTreatedByTheirConcept guards the Clean Structured
// Content Option (PS3.15 E.3.4) over the basic profile: each content item
// of a listed concept takes its row of Table E.3.4-1, so the observer's
// name becomes a dummy, the organization and the comment (X) leave the
// report, the finding's text (X/D) becomes a dummy, the device's name (X)
// leaves it but under Retain Device Identity (K), where it stays; a
// coded measurement of a concept the table does not list stays as it was;
// the removed and replaced values are needles, so clean takes the
// observer's name out of a description; and the file records the option's
// code, 113104.
func TestContentItemsAreTreatedByTheirConcept(t *testing.T) {
	basic, option := profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")
	for _, c := range []struct {
		name     string
		bases    []string
		concepts string
	}{
		{"the option", []string{basic, option}, "121008 121071 121206 LOC01"},
		{"the option and device identity", []string{basic, option, profile.AnnexE("retain-device-identity")}, "121008 121071 121013 121206 LOC01"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ds := structuredReport(t)
			rec := apply(t, reportEngine(t, c.bases, rule("desc", kw("StudyDescription"), aClean)), ds)
			if got := strings.Join(conceptsOf(t, ds), " "); got != c.concepts {
				t.Fatalf("the report holds the concepts %q, want %q", got, c.concepts)
			}
			if got, _ := text(item(t, ds, 0x0040A730, 0), 0x0040A123); got != "DUMMY" {
				t.Errorf("the observer's name is %q, want the dummy", got)
			}
			if got, _ := text(item(t, ds, 0x0040A730, 1), 0x0040A160); got != "DUMMY" {
				t.Errorf("the finding's text is %q, want the dummy", got)
			}
			nested := item(t, item(t, ds, 0x0040A730, len(conceptsOf(t, ds))-1), 0x0040A730, 0)
			if got, _ := text(nested, 0x0040A123); got != "DUMMY" {
				t.Errorf("the observer's name inside the container is %q, want the dummy", got)
			}
			num := item(t, item(t, ds, 0x0040A730, len(conceptsOf(t, ds))-2), 0x0040A300, 0)
			if got, _ := text(num, 0x0040A30A); got != srDistance {
				t.Errorf("the measurement is %q, want %q kept", got, srDistance)
			}
			written := writeFile(t, ds)
			for _, v := range []string{srObserver, srOrganization, srComment, srFinding} {
				if bytes.Contains(written, []byte(v)) {
					t.Errorf("%q is in the written file", v)
				}
			}
			if keeps := bytes.Contains(written, []byte(srDevice)); keeps != (len(c.bases) == 3) {
				t.Errorf("the device's name kept %v, want it kept under Retain Device Identity alone", keeps)
			}
			if !hasNeedle(rec, NeedleName, srObserver) {
				t.Error("the observer's name is not a needle")
			}
			if got := mustText(t, ds, tStudyDesc); strings.Contains(got, "Reader") {
				t.Errorf("the description is %q, want the observer's name cleaned out", got)
			}
			codes := readCodes(ds)
			found := false
			for _, code := range codes {
				found = found || code.Value == "113104"
			}
			if !found {
				t.Errorf("the file records the codes %v, want 113104 among them", codes)
			}
		})
	}
}

// TestAReportUnderTheBasicProfileAloneIsADummyOfItself guards the basic
// profile's dummy for a Content Sequence (PS3.15 Table E.1-1, D): the
// report is not left with no items, but each item is a dummy of itself by
// the basic column of Table E.3.4-1, the observer's name a dummy name and
// the finding a dummy text; what the column removes goes, and so does
// every item of a concept the table does not list (the measurement), which
// only the option lets stay; a container of such a concept stays as the
// frame of what it holds, its own items decided the same way. The file
// records the basic profile's code alone.
func TestAReportUnderTheBasicProfileAloneIsADummyOfItself(t *testing.T) {
	ds := structuredReport(t)
	rec := apply(t, reportEngine(t, []string{profile.AnnexE("basic")}), ds)
	if got := strings.Join(conceptsOf(t, ds), " "); got != "121008 121071 LOC01" {
		t.Fatalf("the report holds the concepts %q, want the observer's name, the finding and the container", got)
	}
	if got, _ := text(item(t, ds, 0x0040A730, 0), 0x0040A123); got != "DUMMY" {
		t.Errorf("the observer's name is %q, want the dummy", got)
	}
	if got, _ := text(item(t, ds, 0x0040A730, 1), 0x0040A160); got != "DUMMY" {
		t.Errorf("the finding's text is %q, want the dummy", got)
	}
	if got, _ := text(item(t, item(t, ds, 0x0040A730, 2), 0x0040A730, 0), 0x0040A123); got != "DUMMY" {
		t.Errorf("the observer's name inside the container is %q, want the dummy", got)
	}
	written := writeFile(t, ds)
	for _, v := range []string{srObserver, srOrganization, srComment, srFinding, srDevice} {
		if bytes.Contains(written, []byte(v)) {
			t.Errorf("%q is in the written file", v)
		}
	}
	if !hasNeedle(rec, NeedleName, srObserver) {
		t.Error("the observer's name is not a needle")
	}
	if codes := readCodes(ds); len(codes) != 1 || codes[0].Value != "113100" {
		t.Errorf("the file records the codes %v, want the basic profile's alone", codes)
	}
}

// TestASiteRuleOnAContentItemStands guards the precedence of a rule of the
// version's own over Table E.3.4-1: a rule that keeps the comment's text
// keeps the item the table removes, and one that replaces the observer's
// name writes its constant in place of the table's dummy; a version that
// removes every element no rule names keeps removing the finding's text
// the table would only clean under Clean Descriptors.
func TestASiteRuleOnAContentItemStands(t *testing.T) {
	ds := structuredReport(t)
	apply(t, reportEngine(t, []string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")},
		rule("comment", itemSel("DCM", "121106", "TEXT"), aKeep),
		rule("observer", itemSel("DCM", "121008", "PNAME"), aReplace("READER"))), ds)
	if got := strings.Join(conceptsOf(t, ds), " "); !strings.Contains(got, "121106") {
		t.Fatalf("the report holds the concepts %q, want the comment kept by the rule", got)
	}
	if got, _ := text(item(t, ds, 0x0040A730, 0), 0x0040A123); got != "READER" {
		t.Errorf("the observer's name is %q, want the rule's constant", got)
	}
	strict := structuredReport(t)
	apply(t, reportEngine(t, []string{"nopacs/strict:1"}), strict)
	if bytes.Contains(writeFile(t, strict), []byte(srFinding)) {
		t.Error("the strict base kept the finding's text")
	}
}

// TestABroadRuleLeavesAContentItemToTheTable guards which rules keep an
// item Table E.3.4-1 removes: a rule over a whole VR (a clean of every UT)
// was not written for the item, so the organization, the comment and the
// device's name (X) still leave the report and the file.
func TestABroadRuleLeavesAContentItemToTheTable(t *testing.T) {
	ds := structuredReport(t)
	apply(t, reportEngine(t, []string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")},
		rule("ut", vrSel("UT"), aClean)), ds)
	if got := strings.Join(conceptsOf(t, ds), " "); got != "121008 121071 121206 LOC01" {
		t.Fatalf("the report holds the concepts %q, want \"121008 121071 121206 LOC01\"", got)
	}
	written := writeFile(t, ds)
	for _, v := range []string{srOrganization, srComment, srDevice} {
		if bytes.Contains(written, []byte(v)) {
			t.Errorf("%q is in the written file", v)
		}
	}
}

// TestTheValueOfARemovedItemIsCleanedOutOfADescription guards the needles
// of the items Table E.3.4-1 removes: under Clean Descriptors the
// organization's name the report removes is cut out of the Study
// Description as the observer's name, which it replaces, is.
func TestTheValueOfARemovedItemIsCleanedOutOfADescription(t *testing.T) {
	ds := describedReport(t, "at "+srOrganization+" by "+srObserver)
	rec := apply(t, reportEngine(t, []string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content"),
		profile.AnnexE("clean-descriptors")}), ds)
	if !hasNeedle(rec, NeedleText, srOrganization) {
		t.Error("the organization's name the report removes is not a needle")
	}
	if got := mustText(t, ds, tStudyDesc); strings.Contains(got, "Saint") || strings.Contains(got, "Reader") {
		t.Errorf("the description is %q, want the organization's and the observer's names cleaned out", got)
	}
}

// localItem is a content item of a concept of a local coding scheme, which
// Table E.3.4-1 does not list.
func localItem(t testing.TB, code, valueType string, value ...el) *dataset.Dataset {
	t.Helper()
	return codedItem(t, code, "99LOCAL", "Local "+code, valueType, value...)
}

// The text a person typed into an item of a local concept.
const srTyped = "Johnathan Smith called 555-0123"

// TestAnItemOfAConceptTheTableDoesNotListIsTreatedByItsValueType guards the
// items of concepts Table E.3.4-1 does not list under the Clean Structured
// Content Option (PS3.15 E.3.4): a text is cleaned, so the patient's name
// leaves it, at any depth; a name and a date are given a dummy; a date is
// shifted instead under Retain Longitudinal Temporal Information with
// Modified Dates; a measurement keeps its value.
func TestAnItemOfAConceptTheTableDoesNotListIsTreatedByItsValueType(t *testing.T) {
	basic, option := profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")
	report := func() *dataset.Dataset {
		deep := localItem(t, "LOC11", "CONTAINER", el{0x0040A730, "SQ", []*dataset.Dataset{localItem(t, "LOC12", "TEXT", el{0x0040A160, "UT", srTyped})}})
		return build(t, el{tSOPClass, "UI", srStorage}, el{tSOPInstance, "UI", "1.2.3.4"}, el{tPatientID, "LO", "PAT001"},
			el{tPatientName, "PN", "Smith^Johnathan"},
			el{0x0040A730, "SQ", []*dataset.Dataset{
				localItem(t, "LOC13", "TEXT", el{0x0040A160, "UT", srTyped}),
				localItem(t, "LOC14", "PNAME", el{0x0040A123, "PN", "Smith^Johnathan"}),
				localItem(t, "LOC15", "DATE", el{0x0040A121, "DA", "20240102"}),
				measurement(t),
				localItem(t, "LOC10", "CONTAINER", el{0x0040A730, "SQ", []*dataset.Dataset{deep}}),
			}})
	}
	ds := report()
	apply(t, reportEngine(t, []string{basic, option}), ds)
	if got := strings.Join(conceptsOf(t, ds), " "); got != "LOC13 LOC14 LOC15 121206 LOC10" {
		t.Fatalf("the report holds the concepts %q, want every item kept", got)
	}
	if got, _ := text(item(t, ds, 0x0040A730, 0), 0x0040A160); strings.Contains(got, "Johnathan") || !strings.Contains(got, "called") {
		t.Errorf("the typed text is %q, want the patient's name cleaned out and the rest kept", got)
	}
	deep := item(t, item(t, item(t, ds, 0x0040A730, 4), 0x0040A730, 0), 0x0040A730, 0)
	if got, _ := text(deep, 0x0040A160); strings.Contains(got, "Johnathan") {
		t.Errorf("the typed text at depth 3 is %q, want the patient's name cleaned out", got)
	}
	if got, _ := text(item(t, ds, 0x0040A730, 1), 0x0040A123); got != "DUMMY" {
		t.Errorf("the name is %q, want the dummy", got)
	}
	if got, _ := text(item(t, ds, 0x0040A730, 2), 0x0040A121); got == "20240102" {
		t.Errorf("the date is %q, want a dummy", got)
	}
	if got, _ := text(item(t, item(t, ds, 0x0040A730, 3), 0x0040A300, 0), 0x0040A30A); got != srDistance {
		t.Errorf("the measurement is %q, want %q kept", got, srDistance)
	}
	shifted := report()
	apply(t, reportEngine(t, []string{basic, option, profile.AnnexE("retain-longitudinal-modified-dates")}), shifted)
	if got, _ := text(item(t, shifted, 0x0040A730, 2), 0x0040A121); got == "20240102" || len(got) != 8 || got[0] < '0' || got[0] > '9' {
		t.Errorf("the date under modified dates is %q, want it shifted", got)
	}
}

// TestTheMeaningOfAContainerKeptUnderTheBasicProfileIsADummy guards a
// container of a concept Table E.3.4-1 does not list, kept under the basic
// profile alone as the frame of its items and under the Clean Structured
// Content Option as any item: the meaning of its concept, a text its
// template's author wrote, is a dummy, so a name written there leaves the
// file.
func TestTheMeaningOfAContainerKeptUnderTheBasicProfileIsADummy(t *testing.T) {
	for _, bases := range [][]string{{profile.AnnexE("basic")}, {profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")}} {
		t.Run(strings.Join(bases, " "), func(t *testing.T) {
			container := codedItem(t, "LOC01", "99LOCAL", "Report on Smith^Johnathan", "CONTAINER",
				el{0x0040A730, "SQ", []*dataset.Dataset{contentItem(t, "121008", "Person Observer Name", "PNAME", el{0x0040A123, "PN", srObserver})}})
			ds := build(t, el{tSOPClass, "UI", srStorage}, el{tSOPInstance, "UI", "1.2.3.4"}, el{tPatientID, "LO", "PAT001"},
				el{0x0040A730, "SQ", []*dataset.Dataset{container}})
			apply(t, reportEngine(t, bases), ds)
			if got := strings.Join(conceptsOf(t, ds), " "); got != "LOC01" {
				t.Fatalf("the report holds the concepts %q, want the container", got)
			}
			if got, _ := text(item(t, item(t, ds, 0x0040A730, 0), tagConceptNameCode, 0), 0x00080104); got != "DUMMY" {
				t.Errorf("the container's meaning is %q, want the dummy", got)
			}
			if bytes.Contains(writeFile(t, ds), []byte("Johnathan")) {
				t.Error("the name in the container's meaning is in the written file")
			}
		})
	}
}

// TestTheValueOfAnIdentifyingItemIsCleanedOutOfADescription guards the
// needles of the items Table E.3.4-1 removes that name a place or a person
// beside the observers: under Clean Descriptors the institution a patient
// was transferred from, and the one who performed a service, are cut out
// of the Study Description.
func TestTheValueOfAnIdentifyingItemIsCleanedOutOfADescription(t *testing.T) {
	for _, c := range []struct {
		code, meaning, value, description string
	}{
		{"122128", "Patient Transferred From", "Saint Example Hospital", "from Saint Example Hospital"},
		{"121435", "Service Performer", "Dr Gregory House", "by Dr Gregory House"},
	} {
		t.Run(c.meaning, func(t *testing.T) {
			ds := build(t, el{tSOPClass, "UI", srStorage}, el{tSOPInstance, "UI", "1.2.3.4"}, el{tPatientID, "LO", "PAT001"},
				el{tStudyDesc, "LO", c.description},
				el{0x0040A730, "SQ", []*dataset.Dataset{contentItem(t, c.code, c.meaning, "TEXT", el{0x0040A160, "UT", c.value})}})
			apply(t, reportEngine(t, []string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content"),
				profile.AnnexE("clean-descriptors")}), ds)
			if got := conceptsOf(t, ds); len(got) != 0 {
				t.Fatalf("the report holds the concepts %v, want the item removed", got)
			}
			if got := mustText(t, ds, tStudyDesc); strings.Contains(got, c.value) {
				t.Errorf("the description is %q, want %q cleaned out", got, c.value)
			}
		})
	}
}
