// SPDX-License-Identifier: Apache-2.0

package check

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// The values of the reports below.
const (
	keptUID          = "1.2.840.99999.7.7"
	keptOrganization = "Orgqx Trust"
)

// contentOf is a Content Sequence of the items given.
func contentOf(items ...*dataset.Dataset) el { return el{0x0040A730, "SQ", items} }

// uidItem is a UID item of the DCM concept code.
func uidItem(t *testing.T, code, uid string) *dataset.Dataset {
	t.Helper()
	return reportItem(t, code, "DCM", "UIDREF", el{0x0040A124, "UI", uid})
}

// textItem is a text item of the DCM concept code, more its other elements.
func textItem(t *testing.T, code, text string, more ...el) *dataset.Dataset {
	t.Helper()
	return reportItem(t, code, "DCM", "TEXT", append([]el{{0x0040A160, "UT", text}}, more...)...)
}

// repeatedUID is a report whose device observer's UID stands at its top and
// again under Device Role in Procedure (113876), after an item that goes, so
// the one kept is not where it was received.
func repeatedUID(t *testing.T, more ...*dataset.Dataset) el {
	t.Helper()
	role := reportItem(t, "113876", "DCM", "CODE", contentOf(uidItem(t, "121012", keptUID)))
	return contentOf(append([]*dataset.Dataset{textItem(t, "121106", "typed"), uidItem(t, "121012", keptUID), role}, more...)...)
}

// repeatedOrganization is a report whose observer's organization stands again
// as the issuer of an ID, in a comment that goes.
func repeatedOrganization(t *testing.T, more ...*dataset.Dataset) el {
	t.Helper()
	comment := textItem(t, "121106", "typed", contentOf(textItem(t, "113872", keptOrganization)))
	return contentOf(append([]*dataset.Dataset{comment, textItem(t, "121009", keptOrganization)}, more...)...)
}

// verifying is a Verifying Observer Sequence of that organization, whose
// Verifying Organization (0040,A027) no option keeps.
func verifying(t *testing.T) el {
	t.Helper()
	return el{0x0040A073, "SQ", []*dataset.Dataset{build(t, el{0x0040A027, "LO", keptOrganization}, el{0x0040A075, "PN", "Reader^Rita"})}}
}

// smallReceiver is a receiver's profile that says nothing of reports.
func smallReceiver() *v1.ProfileDocument {
	return doc(nil, keyword("InstitutionalDepartmentName"), aRemove)
}

// aloneAndStacked is, alone and under the receiver's, the tenant's profile.
func aloneAndStacked(t *testing.T, tenant, receiver *v1.ProfileDocument) map[string]*v1.ExpandedProfile {
	t.Helper()
	return map[string]*v1.ExpandedProfile{"alone": stacked(t, tenant), "stacked": stacked(t, tenant, receiver)}
}

// institution is the basic profile with Retain Institution Identity.
func institution(more ...string) []string {
	out := []string{annexEB, profile.AnnexE("retain-institution-identity")}
	for _, m := range more {
		out = append(out, profile.AnnexE(m))
	}
	return out
}

// TestAValueTheTableKeepsHoldsNoFile guards a report that repeats a value
// PS3.15 Table E.3.4-1 keeps in one item and takes out of another: the device
// observer's UID in a dose report, the observer's organization as an issuer or
// as the Verifying Organization (0040,A027). The file passes, the kept value
// in it once.
func TestAValueTheTableKeepsHoldsNoFile(t *testing.T) {
	for name, c := range map[string]struct {
		bases []string
		els   func() []el
		value string
	}{
		"a device's UID":              {[]string{"nopacs/longitudinal:1"}, func() []el { return []el{repeatedUID(t)} }, keptUID},
		"an organization":             {institution(), func() []el { return []el{repeatedOrganization(t)} }, keptOrganization},
		"an organization, cleaned":    {institution("clean-structured-content"), func() []el { return []el{repeatedOrganization(t)} }, keptOrganization},
		"an organization that signed": {institution(), func() []el { return []el{verifying(t), repeatedOrganization(t)} }, keptOrganization},
	} {
		for how, e := range aloneAndStacked(t, doc(c.bases, nil, nil), smallReceiver()) {
			t.Run(name+" "+how, func(t *testing.T) {
				written, rec, held := checkedFile(t, e, c.els()...)
				if held != nil {
					t.Errorf("the file is held: %v", held)
				}
				if got := bytes.Count(written, []byte(c.value)); got != 1 {
					t.Errorf("the value is in the file %d times, want once, where the table keeps it", got)
				}
				if !slices.ContainsFunc(rec.Needles, func(n engine.Needle) bool { return n.Value == c.value }) {
					t.Error("the value is not searched for, so nothing is proven")
				}
			})
		}
	}
}

// TestAKeptValueElsewhereHoldsTheFile guards the check against taking a value
// the table keeps in one item for one kept anywhere: a copy in a Pulse
// Sequence Name, a description or a private element, in a longer text of a kept
// item, in an item only a rule of the profile's own keeps, whether it names the
// item or every value of VR UT, or in the meaning of a code holds the file still.
func TestAKeptValueElsewhereHoldsTheFile(t *testing.T) {
	everyUT := &v1.ProfileSelector{Kind: &v1.ProfileSelector_Vr{Vr: "UT"}}
	named := &v1.ProfileSelector{Kind: &v1.ProfileSelector_ContentItem{ContentItem: &v1.ContentItemSelector{Scheme: "DCM", Value: "121106", ValueType: "TEXT"}}}
	private := &v1.ProfileSelector{Kind: &v1.ProfileSelector_PrivateElement{PrivateElement: &v1.PrivateElement{Creator: "ACME 1", Group: "0009", Element: "01"}}}
	meaning := func() *dataset.Dataset {
		return reportItem(t, "121071", "DCM", "CODE", el{0x0040A168, "SQ", []*dataset.Dataset{
			build(t, el{0x00080100, "SH", "X1"}, el{0x00080102, "SH", "99LOCAL"}, el{0x00080104, "LO", keptOrganization})}})
	}
	for name, c := range map[string]struct {
		tenant *v1.ProfileDocument
		value  string
		els    func() []el
	}{
		"in another element": {doc(institution(), nil, nil), keptOrganization, func() []el {
			return []el{{0x00189005, "SH", "SEQ " + keptOrganization}, repeatedOrganization(t)}
		}},
		"in a description": {doc(institution(), keyword("StudyDescription"), aKeep), keptOrganization, func() []el {
			return []el{{0x00081030, "LO", "CT " + keptOrganization}, repeatedOrganization(t)}
		}},
		"in a private element": {doc(institution(), private, aKeep), keptOrganization, func() []el {
			return []el{{0x00090010, "LO", "ACME 1"}, {0x00091001, "LO", "AT " + keptOrganization}, repeatedOrganization(t)}
		}},
		"in a longer kept value": {doc(institution(), nil, nil), keptOrganization, func() []el {
			return []el{repeatedOrganization(t, textItem(t, "121009", keptOrganization+" North"))}
		}},
		"in a comment the profile's rule names": {doc(institution(), named, aKeep), keptOrganization, func() []el {
			return []el{contentOf(reportItem(t, "113876", "DCM", "CODE", contentOf(textItem(t, "113872", keptOrganization))),
				textItem(t, "121009", keptOrganization), textItem(t, "121106", keptOrganization))}
		}},
		"in a text a rule of every UT keeps": {doc(institution("clean-structured-content"), everyUT, aKeep), keptOrganization, func() []el {
			return []el{verifying(t), repeatedOrganization(t, reportItem(t, "LOC1", "99LOCAL", "TEXT", el{0x0040A160, "UT", keptOrganization}))}
		}},
		"in the meaning of a code": {doc(institution("clean-structured-content"), nil, nil), keptOrganization, func() []el {
			return []el{repeatedOrganization(t, meaning())}
		}},
		"a UID in a description": {doc([]string{"nopacs/longitudinal:1"}, keyword("StudyDescription"), aKeep), keptUID, func() []el {
			return []el{{0x00081030, "LO", keptUID}, repeatedUID(t)}
		}},
		"a UID in another element": {doc([]string{"nopacs/longitudinal:1"}, nil, nil), keptUID, func() []el {
			return []el{{0x00189005, "SH", keptUID}, repeatedUID(t)}
		}},
		"a UID in a private element": {doc([]string{"nopacs/longitudinal:1"}, private, aKeep), keptUID, func() []el {
			return []el{{0x00090010, "LO", "ACME 1"}, {0x00091001, "UI", keptUID}, repeatedUID(t)}
		}},
	} {
		receiver := smallReceiver()
		if strings.Contains(name, "private") {
			// A profile keeps no private element it does not name.
			receiver = doc(nil, private, aKeep)
		}
		for how, e := range aloneAndStacked(t, c.tenant, receiver) {
			t.Run(name+" "+how, func(t *testing.T) {
				written, _, held := checkedFile(t, e, c.els()...)
				if held == nil {
					t.Error("the file passes")
				}
				if got := bytes.Count(written, []byte(c.value)); got < 2 {
					t.Errorf("the value is in the file %d times, want it kept and copied, so nothing is proven", got)
				}
			})
		}
	}
}

// TestWhatIdentifiesThePatientIsNeverPassedOver guards a value that identifies
// the patient in an item the table keeps, where the same value in an item that
// goes names an organization or a device: a name, a Patient ID, an accession
// number, a Person ID (113871) or a Subject ID (121030) typed as an
// organization's name, a study's or a subject's UID as a device's.
func TestWhatIdentifiesThePatientIsNeverPassedOver(t *testing.T) {
	organization := func(name string, more ...*dataset.Dataset) el {
		return contentOf(append([]*dataset.Dataset{textItem(t, "121009", name), textItem(t, "121106", "typed", contentOf(textItem(t, "113872", name)))}, more...)...)
	}
	device := []string{"nopacs/longitudinal:1"}
	for name, c := range map[string]struct {
		bases []string
		els   func() []el
	}{
		"a name":              {institution(), func() []el { return []el{organization("Reader Robert")} }},
		"a Patient ID":        {institution(), func() []el { return []el{organization("PID-58213")} }},
		"an accession number": {institution(), func() []el { return []el{{0x00080050, "SH", "ACC-90817"}, organization("ACC-90817")} }},
		"a Person ID":         {institution(), func() []el { return []el{organization("EMP-55012", textItem(t, "113871", "EMP-55012"))} }},
		"a Subject ID":        {institution(), func() []el { return []el{organization("SUB-4471", textItem(t, "121030", "SUB-4471"))} }},
		"a study's UID":       {device, func() []el { return []el{{0x0020000D, "UI", keptUID}, repeatedUID(t)} }},
		"a subject's UID":     {device, func() []el { return []el{repeatedUID(t, uidItem(t, "121028", keptUID))} }},
	} {
		for how, e := range aloneAndStacked(t, doc(c.bases, nil, nil), smallReceiver()) {
			t.Run(name+" "+how, func(t *testing.T) {
				if _, _, held := checkedFile(t, e, c.els()...); held == nil {
					t.Error("the file passes")
				}
			})
		}
	}
}

// TestAValueAPersonsRuleTakesOutIsNeverPassedOver guards a value a rule of a
// profile's own removes or replaces, which that person wants gone everywhere:
// the rule names the item it is in (113872), the value of an item around that one, or a
// sequence that holds it, in the tenant's profile or a receiver's, though PS3.15
// removes it too. Its copy in an item the table keeps holds the file.
func TestAValueAPersonsRuleTakesOutIsNeverPassedOver(t *testing.T) {
	item := func(code string) *v1.ProfileSelector {
		return &v1.ProfileSelector{Kind: &v1.ProfileSelector_ContentItem{ContentItem: &v1.ContentItemSelector{Scheme: "DCM", Value: code, ValueType: "TEXT"}}}
	}
	signed := func() []el { return []el{verifying(t), contentOf(textItem(t, "121009", keptOrganization))} }
	repeated := func() []el { return []el{repeatedOrganization(t)} }
	dummy := &v1.ProfileAction{Kind: &v1.ProfileAction_Dummy{Dummy: &v1.DummyAction{}}}
	for name, c := range map[string]struct {
		rule *v1.ProfileSelector
		act  *v1.ProfileAction
		els  func() []el
	}{
		"its item":                    {item("113872"), aRemove, repeated},
		"an item around it":           {item("121106"), aRemove, repeated},
		"a sequence that holds it":    {keyword("VerifyingObserverSequence"), aRemove, signed},
		"an element of that sequence": {keyword("VerifyingOrganization"), aRemove, signed},
		"that element as PS3.15 does": {keyword("VerifyingOrganization"), dummy, signed},
		"the same attribute outside the report": {keyword("InstitutionName"), aRemove, func() []el {
			return []el{{0x00080080, "LO", keptOrganization}, contentOf(textItem(t, "121009", keptOrganization))}
		}},
	} {
		for how, docs := range map[string][]*v1.ProfileDocument{
			"by the tenant":   {doc(institution(), c.rule, c.act)},
			"by the receiver": {doc(institution(), nil, nil), doc(nil, c.rule, c.act)},
		} {
			t.Run(name+" "+how, func(t *testing.T) {
				written, rec, held := checkedFile(t, stacked(t, docs...), c.els()...)
				if held == nil {
					t.Error("the file passes")
				}
				if len(rec.Written.Kept) != 0 {
					t.Errorf("the kept places are %v, want none", rec.Written.Kept)
				}
				if got := bytes.Count(written, []byte(keptOrganization)); got != 1 {
					t.Errorf("the value is in the file %d times, want once, in the kept item", got)
				}
			})
		}
	}
}

// TestAnIdentityStandsOnlyWhereItsOwnIsKept guards a value of one identity at a
// place kept for the other: an organization's name as a device's under Retain
// Device Identity, and a device's UID as an organization's name under Retain
// Institution Identity. The file is held.
func TestAnIdentityStandsOnlyWhereItsOwnIsKept(t *testing.T) {
	device := []string{annexEB, profile.AnnexE("retain-device-identity")}
	both := institution("retain-device-identity")
	for name, c := range map[string]struct {
		bases []string
		els   func() el
	}{
		"an organization as a device": {device, func() el {
			return contentOf(textItem(t, "121013", keptOrganization), textItem(t, "113872", keptOrganization))
		}},
		"an organization as a device, both kept": {both, func() el {
			return contentOf(textItem(t, "121013", keptOrganization), textItem(t, "113872", keptOrganization))
		}},
		"a serial number as an organization": {institution(), func() el { return contentOf(textItem(t, "121009", "SN-774120"), textItem(t, "121016", "SN-774120")) }},
		"a device's UID as an organization":  {institution(), func() el { return contentOf(textItem(t, "121009", keptUID), uidItem(t, "121012", keptUID)) }},
		"a device's UID as an organization, both kept": {both, func() el {
			return contentOf(textItem(t, "121009", keptUID), textItem(t, "121106", "typed", contentOf(uidItem(t, "121012", keptUID))))
		}},
	} {
		for how, e := range aloneAndStacked(t, doc(c.bases, nil, nil), smallReceiver()) {
			t.Run(name+" "+how, func(t *testing.T) {
				_, rec, held := checkedFile(t, e, c.els())
				if held == nil {
					t.Error("the file passes")
				}
				if len(rec.Written.Kept) != 0 {
					t.Errorf("the kept places are %v, want none", rec.Written.Kept)
				}
			})
		}
	}
}

// TestAnItemARuleAltersIsNotKept guards an item PS3.15 Table E.3.4-1 keeps and
// a rule of any layer changes: no place is named for one whose concept name is
// taken out, which holds the file for the value left in it, nor for one whose
// text a layer cleans.
func TestAnItemARuleAltersIsNotKept(t *testing.T) {
	name := keyword("ConceptNameCodeSequence")
	clean := &v1.ProfileAction{Kind: &v1.ProfileAction_Clean{Clean: &v1.CleanAction{}}}
	for what, c := range map[string]struct {
		docs []*v1.ProfileDocument
		held bool
	}{
		"its concept name removed":                 {[]*v1.ProfileDocument{doc(institution(), name, aRemove)}, true},
		"its concept name removed by the receiver": {[]*v1.ProfileDocument{doc(institution(), nil, nil), doc(nil, name, aRemove)}, true},
		"its text cleaned by the receiver":         {[]*v1.ProfileDocument{doc(institution(), nil, nil), doc(nil, keyword("TextValue"), clean)}, false},
	} {
		t.Run(what, func(t *testing.T) {
			written, rec, held := checkedFile(t, stacked(t, c.docs...), repeatedOrganization(t))
			if (held != nil) != c.held {
				t.Errorf("held is %v, want %v", held, c.held)
			}
			if got := bytes.Contains(written, []byte(keptOrganization)); got != c.held {
				t.Errorf("the value is in the file: %v, want %v", got, c.held)
			}
			if len(rec.Written.Kept) != 0 {
				t.Errorf("the kept places are %v, want none", rec.Written.Kept)
			}
		})
	}
}

// TestAKeptPlaceExcusesOnlyItsWholeValue guards the check itself, over a file
// and needles made by hand: a needle that may stand at the kept place is
// passed over there; another at the same place, the same one where no place is
// named or the place is kept for another identity, one that is a part of the
// value there, and one that another needle also has, are findings.
func TestAKeptPlaceExcusesOnlyItsWholeValue(t *testing.T) {
	const place = "0040A730[0]/0040A160"
	file := readBytes(t, writeFile(t, contentOf(textItem(t, "121009", keptOrganization))))
	at := func(path string, identity engine.RetainedIdentity) []engine.KeptPlace {
		return []engine.KeptPlace{{Path: path, Identity: identity}}
	}
	named := func(v string, identity engine.RetainedIdentity) engine.Needle {
		n := needle(engine.NeedleText, v)
		n.Identity = identity
		return n
	}
	may := func(v string) engine.Needle { return named(v, engine.IdentityInstitution) }
	for name, c := range map[string]struct {
		kept    []engine.KeptPlace
		needles engine.Needles
		held    bool
	}{
		"the whole value":             {at(place, engine.IdentityInstitution), engine.Needles{may(keptOrganization)}, false},
		"another case":                {at(place, engine.IdentityInstitution), engine.Needles{may("ORGQX TRUST")}, false},
		"one that may not":            {at(place, engine.IdentityInstitution), engine.Needles{needle(engine.NeedleText, keptOrganization)}, true},
		"no place":                    {nil, engine.Needles{may(keptOrganization)}, true},
		"another place":               {at("0040A730[1]/0040A160", engine.IdentityInstitution), engine.Needles{may(keptOrganization)}, true},
		"a part of the value":         {at(place, engine.IdentityInstitution), engine.Needles{may("Orgqx")}, true},
		"a place of another identity": {at(place, engine.IdentityDevice), engine.Needles{may(keptOrganization)}, true},
		"two needles of two identities": {at(place, engine.IdentityInstitution), engine.Needles{may(keptOrganization),
			named(keptOrganization, engine.IdentityDevice)}, true},
		"two needles, the second may not": {at(place, engine.IdentityInstitution), engine.Needles{may(keptOrganization),
			needle(engine.NeedleText, keptOrganization)}, true},
		"two needles, the first may not": {at(place, engine.IdentityInstitution), engine.Needles{needle(engine.NeedleText, keptOrganization),
			may(keptOrganization)}, true},
	} {
		t.Run(name, func(t *testing.T) {
			rep, err := New(Options{}).CheckWritten(context.Background(), bytes.NewReader(file), int64(len(file)), c.needles, engine.Written{Kept: c.kept}, nil)
			var held *Residual
			if err != nil && !errors.As(err, &held) {
				t.Fatal(err)
			}
			if (held != nil) != c.held {
				t.Fatalf("held is %v, want %v", held, c.held)
			}
			if c.held && rep.Findings[0].Path != place {
				t.Errorf("found at %s, want %s", rep.Findings[0].Path, place)
			}
		})
	}
}
