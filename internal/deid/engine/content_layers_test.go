// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// stackEngine is an Engine over the documents given stacked as layers, from
// the tenant's up: tenant, receiver, route, destination.
func stackEngine(t testing.TB, docs ...*v1.ProfileDocument) *Engine {
	t.Helper()
	var layers []profile.Layer
	for i, doc := range docs {
		e, problems := profile.Expand(doc, profile.Shipped())
		if problems != nil {
			t.Fatalf("expanding layer %d: %v", i, problems)
		}
		kind := profile.LayerTenant + profile.LayerKind(i)
		layers = append(layers, profile.Layer{Kind: kind, Name: kind.String() + "@1", Expanded: e})
	}
	eff, problems := profile.Stack(layers...)
	if problems != nil {
		t.Fatalf("stacking the layers: %v", problems)
	}
	en, err := New(eff.Expanded(), testKeys, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return en
}

// layerDoc is a layer's document of bases and rules.
func layerDoc(bases []string, rules ...*v1.ProfileRule) *v1.ProfileDocument {
	return &v1.ProfileDocument{Bases: bases, Rules: rules}
}

// absent fails for each value that is in the file written of ds.
func absent(t testing.TB, ds *dataset.Dataset, values ...string) {
	t.Helper()
	written := writeFile(t, ds)
	for _, v := range values {
		if bytes.Contains(written, []byte(v)) {
			t.Errorf("%q is in the written file", v)
		}
	}
}

// textPath is a path to the Text Value of a content item at any depth.
const textPath = "**/ContentSequence[*]/TextValue"

// TestALayerNeverKeepsAnItemATableBelowRemoves guards that a stack only
// tightens: whatever a layer over a tenant's basic profile does to the
// value of a content item Table E.3.4-1 removes, by whichever selector that
// names it, the organization, the comment and the device's name leave the
// report and the file, and the file still records the tenant's codes.
func TestALayerNeverKeepsAnItemATableBelowRemoves(t *testing.T) {
	basic, option := profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")
	for _, bases := range [][]string{{basic}, {basic, option}} {
		for _, c := range []struct {
			name  string
			rules []*v1.ProfileRule
		}{
			{"clean by keyword", []*v1.ProfileRule{rule("text", kw("TextValue"), aClean)}},
			{"clean by tag", []*v1.ProfileRule{rule("text", &v1.ProfileSelector{Kind: &v1.ProfileSelector_Tag{Tag: "0040A160"}}, aClean)}},
			{"clean by path", []*v1.ProfileRule{rule("text", pathSel(textPath), aClean)}},
			{"redact", []*v1.ProfileRule{rule("text", kw("TextValue"), aRedact(`MRN\d{6}`, ""))}},
			{"replace", []*v1.ProfileRule{rule("text", kw("TextValue"), aReplace("GIVEN"))}},
			{"hash", []*v1.ProfileRule{rule("text", kw("TextValue"), aHash)}},
			{"lookup", []*v1.ProfileRule{rule("text", kw("TextValue"), aLookup("t", false))}},
			{"dummy", []*v1.ProfileRule{rule("text", kw("TextValue"), aDummy)}},
			{"empty", []*v1.ProfileRule{rule("text", kw("TextValue"), aEmpty)}},
			{"keep", []*v1.ProfileRule{rule("text", kw("TextValue"), aKeep)}},
		} {
			t.Run(c.name+" over "+strings.Join(bases, " "), func(t *testing.T) {
				ds := structuredReport(t)
				apply(t, stackEngine(t, layerDoc(bases), layerDoc(nil, c.rules...)), ds)
				got := strings.Join(conceptsOf(t, ds), " ")
				for _, code := range []string{"121009", "121106", "121013"} {
					if strings.Contains(got, code) {
						t.Errorf("the report holds the concepts %q, want %s removed as the tenant's table says", got, code)
					}
				}
				absent(t, ds, srOrganization, srComment, srDevice)
				if codes := readCodes(ds); len(codes) != len(bases) {
					t.Errorf("the file records the codes %v, want one for each of %v", codes, bases)
				}
			})
		}
	}
}

// TestALayerNeverKeepsTheTextATableBelowReplaces guards the values a
// table below replaces rather than removes (Finding, X/D): a layer's clean
// of every text leaves a dummy, not the text; its empty, which lets through
// less, empties it.
func TestALayerNeverKeepsTheTextATableBelowReplaces(t *testing.T) {
	tenant := layerDoc([]string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")})
	for _, c := range []struct {
		name string
		act  *v1.ProfileAction
		want string
	}{{"clean", aClean, "DUMMY"}, {"hash", aHash, "DUMMY"}, {"empty", aEmpty, ""}} {
		t.Run(c.name, func(t *testing.T) {
			ds := structuredReport(t)
			apply(t, stackEngine(t, tenant, layerDoc(nil, rule("text", kw("TextValue"), c.act))), ds)
			if got, _ := text(item(t, ds, 0x0040A730, 1), 0x0040A160); got != c.want {
				t.Errorf("the finding's text is %q, want %q", got, c.want)
			}
			absent(t, ds, srFinding)
		})
	}
}

// TestADestinationNeverKeepsAnItemATableBelowRemoves guards a third layer,
// a copy's destination over a receiver over the tenant: its clean of every
// text keeps no item the tenant's table removes.
func TestADestinationNeverKeepsAnItemATableBelowRemoves(t *testing.T) {
	ds := structuredReport(t)
	apply(t, stackEngine(t, layerDoc([]string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")}),
		layerDoc(nil, rule("desc", kw("StudyDescription"), aRemove)), layerDoc(nil), layerDoc(nil, rule("text", kw("TextValue"), aClean))), ds)
	if got := strings.Join(conceptsOf(t, ds), " "); got != "121008 121071 121206 LOC01" {
		t.Errorf("the report holds the concepts %q, want \"121008 121071 121206 LOC01\"", got)
	}
	absent(t, ds, srOrganization, srComment, srDevice, srFinding)
}

// TestATableOfTheUpperLayerRemovesWhatTheLowerCleans guards the other way
// round, when only the upper layer has the bases of PS3.15 Annex E: a
// tenant's own clean of every text does not keep an item the receiver's
// table removes, since the receiver's profile alone would remove it.
func TestATableOfTheUpperLayerRemovesWhatTheLowerCleans(t *testing.T) {
	ds := structuredReport(t)
	apply(t, stackEngine(t, layerDoc(nil, rule("text", kw("TextValue"), aClean)), layerDoc([]string{profile.AnnexE("basic")})), ds)
	if got := strings.Join(conceptsOf(t, ds), " "); got != "121008 121071 LOC01" {
		t.Errorf("the report holds the concepts %q, want \"121008 121071 LOC01\"", got)
	}
	absent(t, ds, srOrganization, srComment, srDevice, srFinding)
}

// TestAnOwnRuleBelowStandsUnderAnotherLayer guards the tenant's own
// decision on an item: a comment the tenant's rule keeps against its own
// table stays under a receiver with no table, and the receiver's clean,
// which lets through less, is what happens to its text; the items the
// tenant wrote no rule for are still removed.
func TestAnOwnRuleBelowStandsUnderAnotherLayer(t *testing.T) {
	ds := structuredReport(t)
	item(t, ds, 0x0040A730, 2).Remove(tagOf(0x0040A160))
	replaceText(t, item(t, ds, 0x0040A730, 2), "asked by "+srObserver+" today")
	apply(t, stackEngine(t, layerDoc([]string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")},
		rule("comment", itemSel("DCM", "121106", "TEXT"), aKeep)), layerDoc(nil, rule("text", kw("TextValue"), aClean))), ds)
	if got := strings.Join(conceptsOf(t, ds), " "); got != "121008 121106 121071 121206 LOC01" {
		t.Fatalf("the report holds the concepts %q, want the comment kept beside what the table keeps", got)
	}
	if got, _ := text(item(t, ds, 0x0040A730, 1), 0x0040A160); !strings.Contains(got, "asked by") || strings.Contains(got, "Reader") {
		t.Errorf("the comment is %q, want it kept with the observer's name cleaned out", got)
	}
	absent(t, ds, srOrganization, srDevice)
}

// replaceText gives a content item the Text Value given.
func replaceText(t testing.TB, it *dataset.Dataset, value string) {
	t.Helper()
	elem, ok := build(t, el{0x0040A160, "UT", value}).Get(tagOf(0x0040A160))
	if !ok {
		t.Fatal("no text value")
	}
	if err := it.Add(elem); err != nil {
		t.Fatal(err)
	}
}

// TestALayersQuarantineOfAnItemHoldsTheFile guards that the strictest
// decision wins over a removal too: a receiver that refuses a file with a
// comment refuses it though the tenant's table would remove the comment.
func TestALayersQuarantineOfAnItemHoldsTheFile(t *testing.T) {
	en := stackEngine(t, layerDoc([]string{profile.AnnexE("basic")}), layerDoc(nil, rule("comment", itemSel("DCM", "121106", "TEXT"), aQuarantine)))
	_, err := en.Apply(context.Background(), structuredReport(t), Reception{})
	var f *Failure
	if !errors.As(err, &f) || f.Cause != CauseRuleQuarantine {
		t.Errorf("the file is answered %v, want it refused by the receiver's rule", err)
	}
}

// TestALayersCutsAreMadeInATextTheTableCleans guards a text the tenant's
// table cleans (an item of a concept it does not list) under a receiver's
// rule of the same strictness: a redact's cuts and a clean's list terms go
// beside what the table's clean takes out, so neither layer loses its own,
// and a hash replaces the text.
func TestALayersCutsAreMadeInATextTheTableCleans(t *testing.T) {
	const typed = "Johnathan Smith MRN123456 of Northfield called"
	tenant := layerDoc([]string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")})
	listed := layerDoc(nil, rule("text", kw("TextValue"), aCleanLists("sites")))
	listed.TextLists = []*v1.TextList{{Name: "sites", Version: 1, Terms: []string{"Northfield"}}}
	for _, c := range []struct {
		name     string
		receiver *v1.ProfileDocument
		gone     []string
		stays    string
	}{
		{"redact", layerDoc(nil, rule("text", kw("TextValue"), aRedact(`MRN\d{6}`, "[cut]"))), []string{"Johnathan", "MRN123456"}, "[cut] of Northfield called"},
		{"clean with a list", listed, []string{"Johnathan", "Northfield"}, "called"},
		{"hash", layerDoc(nil, rule("text", kw("TextValue"), aHash)), []string{"Johnathan", "MRN123456", "Northfield", "called"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			ds := build(t, el{tSOPClass, "UI", srStorage}, el{tSOPInstance, "UI", "1.2.3.4"}, el{tPatientID, "LO", "PAT001"},
				el{tPatientName, "PN", "Smith^Johnathan"},
				el{0x0040A730, "SQ", []*dataset.Dataset{localItem(t, "LOC13", "TEXT", el{0x0040A160, "UT", typed})}})
			apply(t, stackEngine(t, tenant, c.receiver), ds)
			got, _ := text(item(t, ds, 0x0040A730, 0), 0x0040A160)
			if !strings.Contains(got, c.stays) {
				t.Errorf("the text is %q, want %q in it", got, c.stays)
			}
			absent(t, ds, c.gone...)
		})
	}
}

// TestAReceiversEmptyReportIsEmpty guards a receiver whose own rule gives
// Content Sequence a dummy, which without a table is a sequence of no items,
// over a tenant whose table keeps the report: no item stays.
func TestAReceiversEmptyReportIsEmpty(t *testing.T) {
	ds := structuredReport(t)
	apply(t, stackEngine(t, layerDoc([]string{profile.AnnexE("basic"), profile.AnnexE("clean-structured-content")}),
		layerDoc(nil, rule("report", kw("ContentSequence"), aDummy))), ds)
	if got := conceptsOf(t, ds); len(got) != 0 {
		t.Errorf("the report holds the concepts %v, want none", got)
	}
}
