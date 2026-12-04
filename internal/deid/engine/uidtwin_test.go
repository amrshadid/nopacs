// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"testing"

	"github.com/amrshadid/go-dicom/dataset"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

const (
	tConcatSource   = 0x00200242
	tCreatorVersion = 0x00089123
	tSharedGroups   = 0x52009229
)

// TestUnlistedInstanceAndEquipmentUIDsFollowTheirTwins guards uidTwinTags:
// SOP Instance UID of Concatenation Source and Creator-Version UID, which
// PS3.15 Table E.1-1 does not list, take the decision of SOP Instance UID
// and Device UID. Under the basic profile both are remapped, at the top
// level and inside an item, and a Concatenation Source naming another
// file's SOP Instance UID becomes the UID that file's SOP Instance UID
// becomes; under Retain UIDs Concatenation Source is kept and
// Creator-Version UID still remapped; under Retain Device Identity, and the
// shipped longitudinal profile that takes it, both are remapped, since no
// option lists Creator-Version UID; and a rule naming Concatenation Source
// itself decides it as written.
func TestUnlistedInstanceAndEquipmentUIDsFollowTheirTwins(t *testing.T) {
	const (
		sourceUID  = "1.2.3.4.5.100"
		partUID    = "1.2.3.4.5.101"
		creatorUID = "1.2.3.4.5.200"
	)
	engine := func(rules []*v1.ProfileRule, bases ...string) *Engine {
		t.Helper()
		return newDocEngine(t, testKeys, Options{}, &v1.ProfileDocument{Bases: bases, Rules: rules})
	}
	source := func() *dataset.Dataset {
		return build(t, el{tSOPClass, "UI", ctImageStorage}, el{tSOPInstance, "UI", sourceUID})
	}
	part := func() *dataset.Dataset {
		inner := build(t, el{tCreatorVersion, "UI", creatorUID})
		return build(t, el{tSOPClass, "UI", ctImageStorage}, el{tSOPInstance, "UI", partUID},
			el{tCreatorVersion, "UI", creatorUID}, el{tConcatSource, "UI", sourceUID},
			el{tSharedGroups, "SQ", []*dataset.Dataset{inner}})
	}
	basic := profile.AnnexE("basic")
	type want struct{ sourceKept, creatorKept bool }
	cases := []struct {
		name  string
		en    *Engine
		want  want
		check func(src, got *dataset.Dataset)
	}{
		{"basic", engine(nil, basic), want{false, false}, func(src, got *dataset.Dataset) {
			newSource := mustText(t, src, tSOPInstance)
			if g := mustText(t, got, tConcatSource); g != newSource {
				t.Errorf("basic: Concatenation Source became %q, its source's SOP Instance UID %q", g, newSource)
			}
		}},
		{"retain uids", engine(nil, basic, profile.AnnexE("retain-uids")), want{true, false}, nil},
		{"retain device identity", engine(nil, basic, profile.AnnexE("retain-device-identity")), want{false, false}, nil},
		{"longitudinal", engine(nil, "nopacs/longitudinal:1"), want{false, false}, nil},
		{"a rule names it", engine([]*v1.ProfileRule{rule("keep-source", kw("SOPInstanceUIDOfConcatenationSource"), aKeep)}, basic), want{true, false}, nil},
	}
	for _, c := range cases {
		src, got := source(), part()
		apply(t, c.en, src)
		rec := apply(t, c.en, got)
		if kept := mustText(t, got, tConcatSource) == sourceUID; kept != c.want.sourceKept {
			t.Errorf("%s: Concatenation Source kept %v, want %v", c.name, kept, c.want.sourceKept)
		}
		for _, where := range []*dataset.Dataset{got, item(t, got, tSharedGroups, 0)} {
			g := mustText(t, where, tCreatorVersion)
			if kept := g == creatorUID; kept != c.want.creatorKept {
				t.Errorf("%s: Creator-Version UID became %q, kept %v, want %v", c.name, g, kept, c.want.creatorKept)
			}
		}
		if c.check != nil {
			c.check(src, got)
		}
		for _, e := range rec.Entries {
			if e.Tag == tConcatSource && c.name == "basic" && e.Action != "uid" {
				t.Errorf("basic: the record gives Concatenation Source %q", e.Action)
			}
			if e.Tag == tCreatorVersion && !c.want.creatorKept && e.Action != "uid" {
				t.Errorf("%s: the record gives Creator-Version UID at %s %q, want uid", c.name, e.Path, e.Action)
			}
		}
	}
}
