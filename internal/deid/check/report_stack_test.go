// SPDX-License-Identifier: Apache-2.0

package check

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/anonymize"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/filereader/attributes"
	"github.com/amrshadid/go-dicom/filewriter"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// The actions of the rules below.
var (
	aRemove  = &v1.ProfileAction{Kind: &v1.ProfileAction_Remove{Remove: &v1.RemoveAction{}}}
	aEmpty   = &v1.ProfileAction{Kind: &v1.ProfileAction_Empty{Empty: &v1.EmptyAction{}}}
	aKeep    = &v1.ProfileAction{Kind: &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}}
	aHash    = &v1.ProfileAction{Kind: &v1.ProfileAction_Hash{Hash: &v1.HashAction{}}}
	annexEB  = profile.AnnexE("basic")
	annexESC = profile.AnnexE("clean-structured-content")
)

// keyword selects the attribute of the keyword k.
func keyword(k string) *v1.ProfileSelector {
	return &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: k}}
}

// doc is a profile document of bases and at most one rule.
func doc(bases []string, sel *v1.ProfileSelector, act *v1.ProfileAction) *v1.ProfileDocument {
	d := &v1.ProfileDocument{Bases: bases}
	if sel != nil {
		d.Rules = []*v1.ProfileRule{{Name: "own", Reason: "a rule of the test", Selector: sel, Action: act}}
	}
	return d
}

// expandLayers expands each document as the layer above the one before it.
func expandLayers(docs ...*v1.ProfileDocument) ([]profile.Layer, profile.Problems) {
	var layers []profile.Layer
	for i, d := range docs {
		e, problems := profile.Expand(d, profile.Shipped())
		if problems != nil {
			return nil, problems
		}
		kind := profile.LayerTenant + profile.LayerKind(i)
		layers = append(layers, profile.Layer{Kind: kind, Name: kind.String(), Expanded: e})
	}
	return layers, nil
}

// stacked returns the profile the documents stack to, one alone as it is.
func stacked(t *testing.T, docs ...*v1.ProfileDocument) *v1.ExpandedProfile {
	t.Helper()
	layers, problems := expandLayers(docs...)
	if problems != nil {
		t.Fatal(problems)
	}
	if len(layers) == 1 {
		return layers[0].Expanded
	}
	eff, problems := profile.Stack(layers...)
	if problems != nil {
		t.Fatal(problems)
	}
	return eff.Expanded()
}

// reportItem is a content item of the concept and value type given.
func reportItem(t *testing.T, code, scheme, valueType string, els ...el) *dataset.Dataset {
	t.Helper()
	concept := build(t, el{0x00080100, "SH", code}, el{0x00080102, "SH", scheme}, el{0x00080104, "LO", "A concept"})
	return build(t, append([]el{{0x0040A040, "CS", valueType}, {0x0040A043, "SQ", []*dataset.Dataset{concept}}}, els...)...)
}

// checkedFile de-identifies a file of the elements given under e and checks
// it: the bytes written, the engine's record and whether the file is held.
func checkedFile(t *testing.T, e *v1.ExpandedProfile, els ...el) (written []byte, rec *engine.Record, held *Residual) {
	t.Helper()
	return checkedBy(t, reportEngine(t, e), els...)
}

// reportEngine is the engine of e the tests of reports run.
func reportEngine(t *testing.T, e *v1.ExpandedProfile) *engine.Engine {
	t.Helper()
	k := func(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }
	en, err := engine.New(e, engine.Keys{UID: k('u'), Date: k('d'), Hash: k('h')}, engine.Options{Method: "report@1"})
	if err != nil {
		t.Fatal(err)
	}
	return en
}

// checkedBy is checkedFile under the engine en.
func checkedBy(t *testing.T, en *engine.Engine, els ...el) (written []byte, rec *engine.Record, held *Residual) {
	t.Helper()
	path, rec := deidentifyName(t, en, "Reader^Robert", els...)
	if _, err := checkWritten(t, path, rec.Needles, rec.Written); err != nil && !errors.As(err, &held) {
		t.Fatal(err)
	}
	return readBytes(t, path), rec, held
}

// TestAUIDATableKeepsHoldsNoFile guards a report whose device observer's UID
// (121012) the tenant's own column of PS3.15 Table E.3.4-1 keeps, under a
// receiver that says nothing of reports: the remap Annex E gives UID
// (0040,A124) everywhere else is not what the layer does to that item, so the
// UID stays in the file and holds nothing, as under the tenant alone.
func TestAUIDATableKeepsHoldsNoFile(t *testing.T) {
	const uid = "1.2.840.99999.7.7"
	receiver := doc(nil, keyword("StudyDescription"), aRemove)
	for name, bases := range map[string][]string{
		"longitudinal":           {"nopacs/longitudinal:1"},
		"retain device identity": {annexEB, profile.AnnexE("retain-device-identity")},
		"retain UIDs":            {annexEB, profile.AnnexE("retain-uids")},
		"retain UIDs, cleaned":   {annexEB, annexESC, profile.AnnexE("retain-uids")},
	} {
		t.Run(name, func(t *testing.T) {
			report := func() el {
				return el{0x0040A730, "SQ", []*dataset.Dataset{reportItem(t, "121012", "DCM", "UIDREF", el{0x0040A124, "UI", uid})}}
			}
			tenant := doc(bases, nil, nil)
			for what, e := range map[string]*v1.ExpandedProfile{"the tenant alone": stacked(t, tenant), "the stack": stacked(t, tenant, receiver)} {
				written, _, held := checkedFile(t, e, report())
				if held != nil {
					t.Errorf("%s holds the file: %v", what, held)
				}
				if !bytes.Contains(written, []byte(uid)) {
					t.Errorf("%s does not keep the UID, so nothing is proven", what)
				}
			}
		})
	}
}

// TestAReportGoneWholeIsSearchedFor guards a receiver that removes or empties
// the report the tenant's profile walks: the organization's name the tenant
// would have searched for after removing its item (121009) is searched for
// still, and a file that holds it elsewhere is held as under the tenant
// alone. A profile whose own rule takes its whole report out is one layer,
// which never walked the items, and holds nothing for them.
func TestAReportGoneWholeIsSearchedFor(t *testing.T) {
	const organization = "NORTHFIELD"
	els := func() []el {
		return []el{{0x00189005, "SH", "SEQ " + organization},
			{0x0040A730, "SQ", []*dataset.Dataset{reportItem(t, "121009", "DCM", "TEXT", el{0x0040A160, "UT", organization})}}}
	}
	tenant := doc([]string{annexEB}, nil, nil)
	if _, _, held := checkedFile(t, stacked(t, tenant), els()...); held == nil {
		t.Fatal("the tenant alone does not hold the file, so nothing is proven")
	}
	for name, act := range map[string]*v1.ProfileAction{"remove": aRemove, "empty": aEmpty} {
		t.Run(name, func(t *testing.T) {
			written, _, held := checkedFile(t, stacked(t, tenant, doc(nil, keyword("ContentSequence"), act)), els()...)
			if held == nil {
				t.Error("the file passes with the organization's name in it")
			}
			if !bytes.Contains(written, []byte("SEQ "+organization)) {
				t.Error("the name's copy is not in the file, so nothing is proven")
			}
			if _, _, held := checkedFile(t, stacked(t, doc([]string{annexEB}, keyword("ContentSequence"), act)), els()...); held != nil {
				t.Errorf("one profile that takes the report out itself holds the file: %v", held)
			}
		})
	}
}

// TestAnItemUnderARemovedOneIsSearchedFor guards an organization's name in an
// item (121009) nested in one PS3.15 Table E.3.4-1 removes: under a comment
// (121106), and under a coded item of a concept the table does not list, which
// the basic profile alone removes. The nested value goes with its parent, and
// a copy of it in the file holds the file, as when the item stands alone. One
// a rule of the profile's own keeps where it stands is not searched for.
func TestAnItemUnderARemovedOneIsSearchedFor(t *testing.T) {
	const organization = "NORTHFIELD"
	nested := func() el {
		inner := reportItem(t, "121009", "DCM", "TEXT", el{0x0040A160, "UT", organization})
		return el{0x0040A730, "SQ", []*dataset.Dataset{reportItem(t, "LOC9", "99LOCAL", "CONTAINER", el{0x0040A730, "SQ", []*dataset.Dataset{inner}})}}
	}
	comment := func() *dataset.Dataset {
		return reportItem(t, "121106", "DCM", "TEXT", el{0x0040A160, "UT", "typed"}, nested())
	}
	coded := func() *dataset.Dataset { return reportItem(t, "LOC1", "99LOCAL", "CODE", nested()) }
	keeps := &v1.ProfileSelector{Kind: &v1.ProfileSelector_ContentItem{ContentItem: &v1.ContentItemSelector{Scheme: "DCM", Value: "121009", ValueType: "TEXT"}}}
	for name, c := range map[string]struct {
		docs   []*v1.ProfileDocument
		parent func() *dataset.Dataset
		held   bool
	}{
		"a comment":             {[]*v1.ProfileDocument{doc([]string{annexEB, annexESC}, nil, nil)}, comment, true},
		"a coded item":          {[]*v1.ProfileDocument{doc([]string{annexEB}, nil, nil)}, coded, true},
		"a comment of a stack":  {[]*v1.ProfileDocument{doc([]string{annexEB, annexESC}, nil, nil), doc(nil, keyword("StudyDescription"), aRemove)}, comment, true},
		"one the profile keeps": {[]*v1.ProfileDocument{doc([]string{annexEB, annexESC}, keeps, aKeep)}, comment, false},
	} {
		t.Run(name, func(t *testing.T) {
			written, _, held := checkedFile(t, stacked(t, c.docs...), el{0x00189005, "SH", "SEQ " + organization},
				el{0x0040A730, "SQ", []*dataset.Dataset{c.parent()}})
			if (held != nil) != c.held {
				t.Errorf("held is %v, want %v", held, c.held)
			}
			if got := strings.Count(string(written), organization); got != 1 {
				t.Errorf("the name is in the file %d times, want once, in (0018,9005)", got)
			}
		})
	}
}

// TestALowerHashIsSearchedForWithoutATable guards a stack no layer of which
// is built on the basic profile, so no table decides its report: the text a
// lower layer hashes is searched for when the layer above removes every text,
// as where the lower one stands alone.
func TestALowerHashIsSearchedForWithoutATable(t *testing.T) {
	const text = "ZEPHYRINE"
	texts := &v1.ProfileSelector{Kind: &v1.ProfileSelector_Vr{Vr: "UT"}}
	lower := doc(nil, keyword("TextValue"), aHash)
	for name, docs := range map[string][]*v1.ProfileDocument{"alone": {lower}, "under a removal": {lower, doc(nil, texts, aRemove)}} {
		t.Run(name, func(t *testing.T) {
			_, _, held := checkedFile(t, stacked(t, docs...), el{0x00189005, "SH", "SEQ " + text},
				el{0x0040A730, "SQ", []*dataset.Dataset{reportItem(t, "121071", "DCM", "TEXT", el{0x0040A160, "UT", text})}})
			if held == nil {
				t.Error("the file passes with the text in it")
			}
		})
	}
}

// stackReport are the elements of a file whose report holds an item of each
// treatment PS3.15 Table E.3.4-1 has, some nested in one that goes, each value
// one of its own but the device's UID and the organization of a last item, both
// repeated in one that goes, and whose Pulse Sequence Name (0018,9005) holds a
// copy of some of them.
func stackReport(t *testing.T) []el {
	t.Helper()
	n := 0
	text := func(code, scheme string, more ...el) *dataset.Dataset {
		n++
		value := fmt.Sprintf("WORD%02d MRN%06d", n, 100000+n)
		return reportItem(t, code, scheme, "TEXT", append([]el{{0x0040A160, "UT", value}}, more...)...)
	}
	uid := func(code, value string) *dataset.Dataset {
		return reportItem(t, code, "DCM", "UIDREF", el{0x0040A124, "UI", value})
	}
	items := func(its ...*dataset.Dataset) el { return el{0x0040A730, "SQ", its} }
	return []el{
		{0x00081030, "LO", "WORD20"},
		{0x00189005, "SH", "WORD01 MRN100001 / WORD02 MRN100002 / WORD04 MRN100004 / MRN100005 / WORD06 MRN100006"},
		items(
			text("121009", "DCM"), text("121106", "DCM"), text("121071", "DCM"), text("121013", "DCM"), text("LOC1", "99LOCAL"),
			reportItem(t, "121008", "DCM", "PNAME", el{0x0040A123, "PN", "Observer^Olga"}),
			reportItem(t, "LOC2", "99LOCAL", "CODE", el{0x0040A168, "SQ", []*dataset.Dataset{
				build(t, el{0x00080100, "SH", "X1"}, el{0x00080102, "SH", "99LOCAL"}, el{0x00080104, "LO", "seen by Observer Olga"})}}),
			uid("121012", "1.2.840.99999.7.7"), uid("113769", "1.2.840.99999.7.8"),
			reportItem(t, "111060", "DCM", "DATE", el{0x0040A121, "DA", "20250417"}),
			reportItem(t, "121031", "DCM", "DATE", el{0x0040A121, "DA", "19610203"}),
			reportItem(t, "LOC3", "99LOCAL", "CONTAINER", items(text("121106", "DCM", items(text("121009", "DCM"), uid("121012", "1.2.840.99999.7.9"))))),
			reportItem(t, "113876", "DCM", "CODE", items(uid("121012", "1.2.840.99999.7.7"), textItem(t, "113872", keptOrganization))),
			textItem(t, "121009", keptOrganization),
		),
	}
}

// reportDocs are the documents the stacks of the test below are drawn from:
// each of some bases with one rule on what a report holds, or none.
func reportDocs(bases ...[]string) []*v1.ProfileDocument {
	sel := func(s *v1.ProfileSelector) []*v1.ProfileSelector { return []*v1.ProfileSelector{s} }
	item := func(code, valueType string) *v1.ProfileSelector {
		return &v1.ProfileSelector{Kind: &v1.ProfileSelector_ContentItem{ContentItem: &v1.ContentItemSelector{Scheme: "DCM", Value: code, ValueType: valueType}}}
	}
	redact := &v1.ProfileAction{Kind: &v1.ProfileAction_Redact{Redact: &v1.RedactAction{Pattern: `MRN\d{6}`}}}
	clean := &v1.ProfileAction{Kind: &v1.ProfileAction_Clean{Clean: &v1.CleanAction{}}}
	dummy := &v1.ProfileAction{Kind: &v1.ProfileAction_Dummy{Dummy: &v1.DummyAction{}}}
	generalize := &v1.ProfileAction{Kind: &v1.ProfileAction_Generalize{Generalize: &v1.GeneralizeAction{}}}
	texts := []*v1.ProfileSelector{keyword("TextValue"), item("121009", "TEXT"), item("121106", "TEXT"),
		{Kind: &v1.ProfileSelector_Vr{Vr: "UT"}}, {Kind: &v1.ProfileSelector_Group{Group: "0040"}}}
	pattern := &v1.ProfileSelector{Kind: &v1.ProfileSelector_ValuePattern{ValuePattern: &v1.ValuePatternSelector{Pattern: `MRN\d{6}`, Search: true}}}
	var out []*v1.ProfileDocument
	for _, b := range bases {
		out = append(out, doc(b, nil, nil), doc(b, keyword("StudyDescription"), aRemove))
		for _, c := range []struct {
			sels []*v1.ProfileSelector
			acts []*v1.ProfileAction
		}{
			{texts, []*v1.ProfileAction{aKeep, clean, redact, aHash, dummy, aEmpty, aRemove}},
			{sel(pattern), []*v1.ProfileAction{aKeep, clean, aHash, dummy, aEmpty, aRemove}},
			{sel(keyword("ContentSequence")), []*v1.ProfileAction{aKeep, clean, dummy, aEmpty, aRemove}},
			{[]*v1.ProfileSelector{keyword("UID"), item("121012", "UIDREF")}, []*v1.ProfileAction{aKeep, aRemove}},
			{sel(keyword("Date")), []*v1.ProfileAction{aKeep, generalize, aRemove}},
		} {
			for _, s := range c.sels {
				for _, a := range c.acts {
					out = append(out, doc(b, s, a))
				}
			}
		}
	}
	return out
}

// heldFor returns the values of rec's needles that each alone hold the file.
func heldFor(t *testing.T, file []byte, rec *engine.Record) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, n := range rec.Needles {
		if out[n.Value] {
			continue
		}
		_, err := New(Options{}).CheckWritten(context.Background(), bytes.NewReader(file), int64(len(file)), engine.Needles{n}, rec.Written, nil)
		if _, held := errors.AsType[*Residual](err); held {
			out[n.Value] = true
		}
	}
	return out
}

// passedOver returns the values of rec's needles that would each hold the file
// were no place of it named as kept, and that found, what holds it, does not
// have. Each place such a value is in must be the value of a content item that
// a column of PS3.15 Table E.3.4-1 keeps, and hold that value and no more.
func passedOver(t *testing.T, file []byte, rec *engine.Record, found map[string]bool) map[string]bool {
	t.Helper()
	strict := *rec
	strict.Written.Kept = nil
	out := map[string]bool{}
	for v := range heldFor(t, file, &strict) {
		if found[v] {
			continue
		}
		out[v] = true
		places := 0
		eachHolding(t, file, v, func(path, got string, item []*attributes.DataElementValue) {
			places++
			if foldText(got) != foldText(v) || !tableKeeps(item) ||
				!slices.ContainsFunc(rec.Written.Kept, func(k engine.KeptPlace) bool { return k.Path == path }) {
				t.Errorf("%q is passed over at %s, in the value %q, which no row of the table keeps whole there", v, path, got)
			}
		})
		if places == 0 {
			t.Errorf("%q would hold the file and no element has it", v)
		}
	}
	return out
}

// eachHolding calls f for each element of the file, at any depth, whose value
// holds v: its path, its value without its padding, and the elements beside it.
func eachHolding(t *testing.T, file []byte, v string, f func(path, value string, item []*attributes.DataElementValue)) {
	t.Helper()
	p, err := New(Options{}).parse(bytes.NewReader(file), int64(len(file)), engine.Written{})
	if err != nil {
		t.Fatal(err)
	}
	var walk func(elements []*attributes.DataElementValue, prefix string)
	walk = func(elements []*attributes.DataElementValue, prefix string) {
		for _, e := range elements {
			path := prefix + fmt.Sprintf("%08X", uint32(e.Tag))
			for i, it := range e.Items {
				walk(it.Elements, fmt.Sprintf("%s[%d]/", path, i))
			}
			if got := strings.Trim(string(e.Value), padding); e.Items == nil && strings.Contains(foldText(got), foldText(v)) {
				f(path, got, elements)
			}
		}
	}
	walk(p.file.MetaElements, "")
	walk(p.file.DataElements, "")
}

// tableKeeps reports whether the elements are a content item whose row of
// PS3.15 Table E.3.4-1, as the DICOM library holds it, has a column that keeps
// it (K).
func tableKeeps(elements []*attributes.DataElementValue) bool {
	value := func(els []*attributes.DataElementValue, t tag.Tag) string {
		for _, e := range els {
			if e.Tag == t {
				return strings.Trim(string(e.Value), padding)
			}
		}
		return ""
	}
	for _, e := range elements {
		if e.Tag != 0x0040A043 || len(e.Items) != 1 {
			continue
		}
		concept := e.Items[0].Elements
		row, ok := anonymize.LookupContentItem(value(concept, tagCodeValue), value(concept, tagCodingScheme), value(elements, 0x0040A040))
		for _, c := range []anonymize.ProfileColumn{anonymize.ColumnRetainDeviceIdentity, anonymize.ColumnRetainInstitutionIdentity} {
			if ok && row.Code(c) == "K" {
				return true
			}
		}
		return false
	}
	return false
}

// TestAStackHoldsAFileOnlyForWhatALayerTakesOut guards the check after of
// stacked profiles against what no layer does to a report, over stacks of two
// and three layers drawn at random, the same at every run: a file is held for
// a value only when one of the layers alone holds it for that value, or takes
// the value out of a place it is in; and a value one of them alone holds its
// file for is not passed by the stack while it is in the file, but where every
// copy left is the whole value of an item the table keeps (passedOver).
func TestAStackHoldsAFileOnlyForWhatALayerTakesOut(t *testing.T) {
	const want = 12                      // stacks compared
	rng := rand.New(rand.NewPCG(20, 27)) //nolint:gosec // the same stacks at every run, not a secret
	b := func(names ...string) []string {
		out := []string{annexEB}
		for _, n := range names {
			out = append(out, profile.AnnexE(n))
		}
		return out
	}
	below := reportDocs(nil, b(), b("clean-structured-content"), b("retain-device-identity"), b("retain-device-identity", "retain-institution-identity"), b("clean-structured-content", "retain-uids"),
		b("clean-structured-content", "clean-descriptors", "retain-longitudinal-full-dates"), []string{"nopacs/longitudinal:1"}, []string{"nopacs/strict:1"})
	above := append(reportDocs(nil), below...)
	received := readBytes(t, writeDS(t, build(t, stackReport(t)...), filewriter.FileMetaInfo{}))
	compared, holds, passed := 0, 0, 0
draw:
	for try := 0; compared < want; try++ {
		if try == 50*want {
			t.Fatalf("%d stacks compared of %d drawn, want %d", compared, try, want)
		}
		docs := []*v1.ProfileDocument{below[rng.IntN(len(below))]}
		for range 1 + rng.IntN(2) {
			from := above
			if rng.IntN(2) == 0 {
				from = above[:len(above)-len(below)]
			}
			docs = append(docs, from[rng.IntN(len(from))])
		}
		layers, problems := expandLayers(docs...)
		if problems != nil {
			continue draw // a rule the language refuses
		}
		eff, problems := profile.Stack(layers...)
		if problems != nil {
			continue draw // it loosens the layer below, so it is never made
		}
		compared++
		file, rec, held := checkedFile(t, eff.Expanded(), stackReport(t)...)
		found := heldFor(t, file, rec)
		if held != nil {
			holds++
		}
		if (held == nil) != (len(found) == 0) {
			t.Errorf("held for no one value: %v, by %v", held, docs)
		}
		over := passedOver(t, file, rec, found)
		passed += len(over)
		because := map[string]bool{}
		for _, l := range layers {
			alone, aloneRec, _ := checkedFile(t, l.Expanded, stackReport(t)...)
			for v := range heldFor(t, alone, aloneRec) {
				if !found[v] && !over[v] && bytes.Contains(file, []byte(v)) {
					t.Errorf("a layer alone holds the file for %q, which the stack's file has and passes: %v", v, docs)
				}
				because[v] = true
			}
			for v := range found {
				if bytes.Count(alone, []byte(v)) < bytes.Count(received, []byte(v)) {
					because[v] = true
				}
			}
		}
		for v := range found {
			if because[v] {
				continue
			}
			t.Errorf("the stack holds the file for %q, which no layer holds it for or takes out: %v", v, docs)
		}
	}
	if holds == 0 {
		t.Error("no stack held its file, so nothing is proven")
	}
	if passed == 0 {
		t.Error("no stack kept a value it took out elsewhere, so nothing is proven of the kept places")
	}
}
