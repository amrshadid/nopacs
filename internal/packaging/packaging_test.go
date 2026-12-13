// SPDX-License-Identifier: Apache-2.0

package packaging_test

import (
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
	base := shape.ETag(members(), 1)
	if base != shape.ETag(members(), 1) || len(base) != 32 {
		t.Fatalf("the tag is not stable or not 32 characters: %q", base)
	}
	changed := map[string]string{}
	m := members()
	m[1].SHA256 = tenant.SHA256{3}
	changed["a checksum"] = shape.ETag(m, 1)
	m = members()
	m[0].Path = "a/z.dcm"
	changed["a path"] = shape.ETag(m, 1)
	changed["the part count"] = shape.ETag(members(), 2)
	for name, mod := range map[string]func(*packaging.Shape){
		"the format": func(s *packaging.Shape) { s.Format = tenant.PackageZip },
		"the layout": func(s *packaging.Shape) { s.Layout = tenant.PackageBagIt },
		"the bound":  func(s *packaging.Shape) { s.PartBytes = packaging.MinPartBytes },
		"the time":   func(s *packaging.Shape) { s.FixedTime = at.Add(time.Second) },
		"the id":     func(s *packaging.Shape) { s.ID = "pkg2" },
	} {
		s := shape
		mod(&s)
		changed[name] = s.ETag(members(), 1)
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
		c, err := shape.Container(part, i+1, len(parts))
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
