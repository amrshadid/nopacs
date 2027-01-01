// SPDX-License-Identifier: Apache-2.0

package check

import (
	"bytes"
	"slices"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// deviceUID is the Device UID (0018,1002) of the value given.
func deviceUID(v string) el { return el{0x00181002, "UI", v} }

// retainDevice is the basic profile with Retain Device Identity.
func retainDevice(more ...string) []string {
	out := []string{annexEB, profile.AnnexE("retain-device-identity")}
	for _, m := range more {
		out = append(out, profile.AnnexE(m))
	}
	return out
}

// TestTheDeviceUIDOfTheHeaderHoldsNoFile guards a report whose device's UID is
// in the file's Device UID (0018,1002) too, which Retain Device Identity keeps
// (PS3.15 Table E.1-1), and goes with an item: the file passes with the UID at
// the places the option keeps, whether or not the report has one of its own.
func TestTheDeviceUIDOfTheHeaderHoldsNoFile(t *testing.T) {
	role := func() el {
		return contentOf(reportItem(t, "113876", "DCM", "CODE", contentOf(uidItem(t, "121012", keptUID))))
	}
	for name, c := range map[string]struct {
		report func() el
		places int
	}{
		"and in the report": {func() el { return repeatedUID(t) }, 2},
		"alone":             {role, 1},
	} {
		for how, e := range aloneAndStacked(t, doc(retainDevice(), nil, nil), smallReceiver()) {
			t.Run(name+" "+how, func(t *testing.T) {
				written, rec, held := checkedFile(t, e, deviceUID(keptUID), c.report())
				if held != nil {
					t.Errorf("the file is held: %v", held)
				}
				if got := bytes.Count(written, []byte(keptUID)); got != c.places || len(rec.Written.Kept) != c.places {
					t.Errorf("the UID is in the file %d times, at the kept places %v, want %d", got, rec.Written.Kept, c.places)
				}
				if !slices.ContainsFunc(rec.Needles, func(n engine.Needle) bool { return n.Value == keptUID }) {
					t.Error("the UID is not searched for, so nothing is proven")
				}
			})
		}
	}
}

// TestTheDeviceUIDIsExcusedOnlyInTheHeader guards what the Device UID
// (0018,1002) of the file excuses: itself, when it is the whole UID of a device
// and nothing else says it may be the patient's. The UID in a Device UID inside
// a sequence, in another UID attribute, in a longer Device UID or one of two
// values, the organization of one who signed typed the same, and a Subject ID
// (121030) of the same text hold the file.
func TestTheDeviceUIDIsExcusedOnlyInTheHeader(t *testing.T) {
	both := institution("retain-device-identity")
	for name, c := range map[string]struct {
		bases []string
		els   func() []el
	}{
		"in a sequence": {retainDevice(), func() []el {
			return []el{{0x00500010, "SQ", []*dataset.Dataset{build(t, deviceUID(keptUID))}}, repeatedUID(t)}
		}},
		"in a sequence, and in the header": {retainDevice(), func() []el {
			return []el{deviceUID(keptUID), {0x00500010, "SQ", []*dataset.Dataset{build(t, deviceUID(keptUID))}}, repeatedUID(t)}
		}},
		"as the class of the device": {retainDevice(), func() []el { return []el{{0x0018100B, "UI", keptUID}, repeatedUID(t)} }},
		"as the study's UID":         {retainDevice("retain-uids"), func() []el { return []el{{0x0020000D, "UI", keptUID}, repeatedUID(t)} }},
		"longer":                     {retainDevice(), func() []el { return []el{deviceUID(keptUID + ".4"), repeatedUID(t)} }},
		"one of two values":          {retainDevice(), func() []el { return []el{deviceUID(keptUID + `\1.2.3.4`), repeatedUID(t)} }},
		"an organization's": {both, func() []el {
			return []el{deviceUID(keptUID), {0x0040A073, "SQ", []*dataset.Dataset{build(t, el{0x0040A027, "LO", keptUID}, el{0x0040A075, "PN", "Reader^Rita"})}}}
		}},
		"a Subject ID too": {retainDevice(), func() []el {
			return []el{deviceUID(keptUID), contentOf(textItem(t, "121030", keptUID),
				reportItem(t, "113876", "DCM", "CODE", contentOf(uidItem(t, "121012", keptUID))))}
		}},
	} {
		for how, e := range aloneAndStacked(t, doc(c.bases, nil, nil), smallReceiver()) {
			t.Run(name+" "+how, func(t *testing.T) {
				written, _, held := checkedFile(t, e, c.els()...)
				if held == nil {
					t.Error("the file passes")
				}
				if !bytes.Contains(written, []byte(keptUID)) {
					t.Error("the UID is not in the file, so nothing is proven")
				}
			})
		}
	}
}

// TestTheDeviceUIDIsExcusedOnlyWhereEveryLayerRetainsIt guards the Device UID
// (0018,1002) against a profile that keeps it for another reason than Retain
// Device Identity: a rule of a person's own that names it, one that takes out
// it or the item that repeats it, or a layer that keeps it as any other UID
// (Retain UIDs). The file is held.
func TestTheDeviceUIDIsExcusedOnlyWhereEveryLayerRetainsIt(t *testing.T) {
	observer := &v1.ProfileSelector{Kind: &v1.ProfileSelector_ContentItem{ContentItem: &v1.ContentItemSelector{Scheme: "DCM", Value: "121012", ValueType: "UIDREF"}}}
	uids := doc([]string{annexEB, profile.AnnexE("retain-uids")}, nil, nil)
	device := func(sel *v1.ProfileSelector, act *v1.ProfileAction) *v1.ProfileDocument {
		return doc(retainDevice(), sel, act)
	}
	own := keyword("DeviceUID")
	for name, docs := range map[string][]*v1.ProfileDocument{
		"kept by the tenant's rule":                 {device(own, aKeep)},
		"kept by the receiver's rule":               {device(nil, nil), doc(nil, own, aKeep)},
		"removed by the tenant's rule":              {device(own, aRemove)},
		"removed by the receiver's rule":            {device(nil, nil), doc(nil, own, aRemove)},
		"its item removed by the tenant's rule":     {device(observer, aRemove)},
		"its item removed by the receiver's rule":   {device(nil, nil), doc(nil, observer, aRemove)},
		"kept with every UID":                       {uids},
		"kept with every UID by the receiver alone": {doc(retainDevice("retain-uids"), nil, nil), uids},
	} {
		t.Run(name, func(t *testing.T) {
			written, rec, held := checkedFile(t, stacked(t, docs...), deviceUID(keptUID), repeatedUID(t))
			if held == nil {
				t.Error("the file passes")
			}
			if slices.ContainsFunc(rec.Written.Kept, func(k engine.KeptPlace) bool { return k.Path == "00181002" }) {
				t.Errorf("the kept places are %v, want none in the header", rec.Written.Kept)
			}
			if !bytes.Contains(written, []byte(keptUID)) {
				t.Error("the UID is not in the file, so nothing is proven")
			}
		})
	}
}
