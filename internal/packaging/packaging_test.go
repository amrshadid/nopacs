// SPDX-License-Identifier: Apache-2.0

package packaging_test

import (
	"context"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/pack"
	"github.com/amrshadid/nopacs/internal/packaging"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestTemplateVocabularyIsClosed guards the path template: only the eight
// names of the archive's own values are accepted, anything else in braces
// is refused with the vocabulary named, and no original identifier can ever
// be asked for.
func TestTemplateVocabularyIsClosed(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"", packaging.DefaultTemplate, "{patient}_{study}/{series}/{instance_number}-{instance}.dcm", "plain/{modality}/{series_number}/{series_description}/{instance}"} {
		if _, err := packaging.ParseTemplate(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"{patient_name}", "{PatientName}", "{patient", "patient}", "{}", "{patient}//{instance}", "/{patient}", strings.Repeat("a", packaging.MaxTemplate+1)} {
		_, err := packaging.ParseTemplate(bad)
		if err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if _, err := packaging.ParseTemplate("{study_uid}"); err == nil || !strings.Contains(err.Error(), "{patient}") {
		t.Errorf("a refusal names the vocabulary: %v", err)
	}
}

// TestTemplatePathIsSafe guards the path a template makes: every value is
// made safe as a component, so a label or a description with a slash, dots
// or a device name never leaves its folder, and a template that uses the
// instance number says so.
func TestTemplatePathIsSafe(t *testing.T) {
	t.Parallel()
	tmpl, err := packaging.ParseTemplate("{patient}/{series_description}/{instance}.dcm")
	if err != nil {
		t.Fatal(err)
	}
	p, err := tmpl.Path(packaging.Values{Patient: "pat-1", SeriesDescription: "../../etc/passwd", Instance: "1.2.3"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(p, "/") || strings.Count(p, "/") != 2 {
		t.Errorf("the path %q has a slash that came from a value", p)
	}
	for _, c := range strings.Split(p, "/") {
		if c == "" || c == "." || c == ".." {
			t.Errorf("the path %q has the component %q, which can leave its folder", p, c)
		}
	}
	if tmpl.UsesInstanceNumber() {
		t.Error("a template without {instance_number} says it uses it")
	}
	if n, _ := packaging.ParseTemplate("{instance_number}/{instance}"); !n.UsesInstanceNumber() {
		t.Error("a template with {instance_number} does not say so")
	}
}

// TestShapeETagFollowsTheBytes guards the package's entity tag: the same
// shape and members give the same tag on every build, and any change that
// could change the bytes (a member's checksum, a path, the part bound, the
// format, the layout, the fixed time) gives another; a part's HTTP tag is
// strong and names the part.
func TestShapeETagFollowsTheBytes(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	shape := packaging.Shape{ID: "pkg1", Format: tenant.PackageTar, Layout: tenant.PackagePlain, FixedTime: at}
	members := func() []tenant.PackageMember {
		return []tenant.PackageMember{{Ord: 0, Path: "a/b.dcm", Size: 10, SHA256: tenant.SHA256{1}}, {Ord: 1, Path: "a/c.dcm", Size: 20, SHA256: tenant.SHA256{2}}}
	}
	base := shape.ETag(members(), 1, nil)
	if base != shape.ETag(members(), 1, nil) || len(base) != 32 {
		t.Fatalf("the tag is not stable or not 32 characters: %q", base)
	}
	changed := map[string]string{}
	m := members()
	m[1].SHA256 = tenant.SHA256{3}
	changed["a checksum"] = shape.ETag(m, 1, nil)
	m = members()
	m[0].Path = "a/z.dcm"
	changed["a path"] = shape.ETag(m, 1, nil)
	changed["the part count"] = shape.ETag(members(), 2, nil)
	for name, mod := range map[string]func(*packaging.Shape){
		"the format": func(s *packaging.Shape) { s.Format = tenant.PackageZip },
		"the layout": func(s *packaging.Shape) { s.Layout = tenant.PackageBagIt },
		"the bound":  func(s *packaging.Shape) { s.PartBytes = packaging.MinPartBytes },
		"the time":   func(s *packaging.Shape) { s.FixedTime = at.Add(time.Second) },
		"the id":     func(s *packaging.Shape) { s.ID = "pkg2" },
	} {
		s := shape
		mod(&s)
		changed[name] = s.ETag(members(), 1, nil)
	}
	seen := map[string]string{base: "the original"}
	for name, tag := range changed {
		if prev, dup := seen[tag]; dup {
			t.Errorf("changing %s gives the tag of %s", name, prev)
		}
		seen[tag] = name
	}
	if got := packaging.PartTag(base, 3); got != `"`+base+`-3"` {
		t.Errorf("the part's tag is %q", got)
	}
}

// TestPartsHoldAtMostMaxPartMembers guards the memory of one request: with no
// byte bound, and with one, a package of more than MaxPartMembers small
// members is cut into parts of at most that many, in order, with none lost.
func TestPartsHoldAtMostMaxPartMembers(t *testing.T) {
	t.Parallel()
	total := 2*packaging.MaxPartMembers + 7
	payload := make([]pack.Member, total)
	for i := range payload {
		payload[i] = pack.Member{Path: "m/" + strconv.Itoa(i) + ".dcm", Size: 10, SHA256: [32]byte{1}}
	}
	for _, bound := range []int64{0, 1 << 40} {
		shape := packaging.Shape{ID: "pkg1", Format: tenant.PackageTar, Layout: tenant.PackagePlain, PartBytes: bound, FixedTime: time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)}
		parts, err := shape.Cut(payload)
		if err != nil {
			t.Fatal(err)
		}
		if len(parts) != 3 {
			t.Fatalf("bound %d: %d parts, want 3", bound, len(parts))
		}
		next := 0
		for i, part := range parts {
			if len(part) > packaging.MaxPartMembers {
				t.Errorf("bound %d: part %d holds %d members", bound, i+1, len(part))
			}
			for _, m := range part {
				if m.Path != payload[next].Path {
					t.Fatalf("bound %d: member %d is %q, want %q", bound, next, m.Path, payload[next].Path)
				}
				next++
			}
		}
		if next != total {
			t.Errorf("bound %d: the parts hold %d members, want %d", bound, next, total)
		}
		// Each part is named after its place, as a package cut by bytes is.
		c, err := shape.Container(parts[2], 3, 3, nil)
		if err != nil {
			t.Fatal(err)
		}
		if c.Size() == 0 {
			t.Error("an empty container")
		}
	}
}

// TestReservedManifestNameIsNotAPayloadPath guards the plain archive's
// manifest: a payload path equal to its name is renamed as a collision is, so
// the manifest is never shadowed and it lists the renamed member.
func TestReservedManifestNameIsNotAPayloadPath(t *testing.T) {
	t.Parallel()
	tmpl, err := packaging.ParseTemplate("manifest-sha256.txt")
	if err != nil {
		t.Fatal(err)
	}
	items := []packaging.Item{
		{Instance: tenant.SeriesInstance{SOPInstanceUID: "1.2.3", Length: 3, ArchivedSHA256: tenant.SHA256{1}}},
	}
	shape := packaging.Shape{ID: "pkg1", Format: tenant.PackageTar, Layout: tenant.PackagePlain, FixedTime: time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)}
	rows, parts, err := shape.Rows(items, tmpl, nil, packaging.PartReserve{})
	if err != nil {
		t.Fatal(err)
	}
	if rows[0].Path == pack.PlainManifest {
		t.Fatalf("the payload member took the manifest's name %q", rows[0].Path)
	}
	laid, err := shape.Wrap()(parts[0], 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(laid) != 2 || laid[0].Path != "pkg1/"+pack.PlainManifest || laid[1].Path != "pkg1/"+rows[0].Path {
		t.Fatalf("the archive holds %+v", laid)
	}
	// The manifest is generated, so reading its bytes needs no storage.
	rc, err := laid[0].Open(context.Background(), 0, laid[0].Size)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	if want := fmt.Sprintf("%x  %s\n", [32]byte{1}, rows[0].Path); string(b) != want {
		t.Errorf("the manifest is %q, want %q", b, want)
	}
	// A bag keeps its payload under data/, so nothing is reserved there.
	bag := shape
	bag.Layout = tenant.PackageBagIt
	brows, _, err := bag.Rows(items, tmpl, nil, packaging.PartReserve{})
	if err != nil || brows[0].Path != pack.PlainManifest {
		t.Errorf("a bag renamed its payload %q (%v)", brows[0].Path, err)
	}
}

// TestRowsFollowTheShapesPathRules guards that a package's paths are made by
// the version of the path rules it is stored with: a series description in
// Cyrillic, with a case pair, keeps its letters and takes the collision
// suffix under the current version, and becomes "_" for each letter under
// version 3, as a package stored under it always had.
func TestRowsFollowTheShapesPathRules(t *testing.T) {
	t.Parallel()
	tmpl, err := packaging.ParseTemplate("{series_description}/{instance}.dcm")
	if err != nil {
		t.Fatal(err)
	}
	items := []packaging.Item{
		{SeriesDescription: "Тело Kopf", Instance: tenant.SeriesInstance{SOPInstanceUID: "1.2.3", Length: 3, ArchivedSHA256: tenant.SHA256{1}}},
		{SeriesDescription: "ТЕЛО KOPF", Instance: tenant.SeriesInstance{SOPInstanceUID: "1.2.3", Length: 3, ArchivedSHA256: tenant.SHA256{2}}},
	}
	shape := packaging.Shape{ID: "pkg1", Format: tenant.PackageTar, Layout: tenant.PackagePlain, FixedTime: time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)}
	for _, tc := range []struct {
		version int
		want    []string
	}{
		{0, []string{"Тело_Kopf/1.2.3.dcm", "Тело_Kopf/1.2.3-2.dcm"}},
		{pack.SafePathVersion, []string{"Тело_Kopf/1.2.3.dcm", "Тело_Kopf/1.2.3-2.dcm"}},
		{3, []string{"_____Kopf/1.2.3.dcm", "_____Kopf/1.2.3-2.dcm"}},
	} {
		s := shape
		s.SafePathVersion = tc.version
		rows, _, err := s.Rows(items, tmpl, nil, packaging.PartReserve{})
		if err != nil {
			t.Fatal(err)
		}
		if got := []string{rows[0].Path, rows[1].Path}; !reflect.DeepEqual(got, tc.want) {
			t.Errorf("version %d: paths %q, want %q", tc.version, got, tc.want)
		}
	}
}

// TestShapeCutsPartsAtMemberBounds guards the rows a package stores: they are
// numbered in order from 0, each part's archive is within the bound, a member
// larger than the bound is a part of its own, and each part lays out as the
// container the link will serve, with the size the plan gave.
func TestShapeCutsPartsAtMemberBounds(t *testing.T) {
	t.Parallel()
	shape := packaging.Shape{ID: "pkg1", Format: tenant.PackageTar, Layout: tenant.PackagePlain, PartBytes: packaging.MinPartBytes, FixedTime: time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)}
	var payload []pack.Member
	for i, size := range []int64{40 << 20, 20 << 20, 30 << 20, 200 << 20, 1 << 20} {
		payload = append(payload, pack.Member{Path: "m/" + string(rune('a'+i)) + ".dcm", Size: size, SHA256: [32]byte{byte(i)}})
	}
	parts, err := shape.Cut(payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) != 4 || len(parts[0]) != 1 && len(parts[0]) != 2 {
		t.Fatalf("%d parts, the first of %d members", len(parts), len(parts[0]))
	}
	var count int
	for i, part := range parts {
		c, err := shape.Container(part, i+1, len(parts), nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(part) > 1 && c.Size() > shape.PartBytes {
			t.Errorf("part %d holds %d members in %d bytes, over the bound %d", i+1, len(part), c.Size(), shape.PartBytes)
		}
		count += len(part)
	}
	if count != len(payload) {
		t.Errorf("the parts hold %d members, want %d", count, len(payload))
	}
}
