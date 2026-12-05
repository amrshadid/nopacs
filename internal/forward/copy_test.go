// SPDX-License-Identifier: Apache-2.0

package forward

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// versions is a tenant's profile versions held in memory, by name.
type versions struct {
	tenant.Profiles
	stored map[string]tenant.ProfileVersion
}

// ProfileVersion answers a stored version, or NotFound.
func (v versions) ProfileVersion(_ context.Context, name string, version int32) (tenant.ProfileVersion, error) {
	pv, ok := v.stored[name]
	if !ok || pv.Version != version {
		return tenant.ProfileVersion{}, fault.New(fault.NotFound, "no such version")
	}
	return pv, nil
}

// stored returns doc as version 1 of name, as a tenant keeps it.
func stored(t *testing.T, name string, doc *v1.ProfileDocument) tenant.ProfileVersion {
	t.Helper()
	v, err := profile.New(name, 1, doc, profile.Shipped())
	if err != nil {
		t.Fatal(err)
	}
	return tenant.ProfileVersion{Name: name, Version: 1, Source: v.Source(), Expanded: v.ExpandedText(), Checksum: v.Checksum()}
}

// keys are fixed keys of de-identification, as a tenant's are.
func keys(context.Context) (engine.Keys, error) {
	return engine.Keys{UID: bytes.Repeat([]byte{7}, engine.MinKeyLength), Date: bytes.Repeat([]byte{8}, engine.MinKeyLength),
		Hash: bytes.Repeat([]byte{9}, engine.MinKeyLength)}, nil
}

// copies returns Copies over the versions given.
func copies(vs ...tenant.ProfileVersion) *Copies {
	m := map[string]tenant.ProfileVersion{}
	for _, v := range vs {
		m[v.Name] = v
	}
	return &Copies{Profiles: versions{stored: m}, Keys: keys, Options: func(context.Context) (receive.TrialOptions, error) {
		return receive.TrialOptions{HeaderLimit: 64 << 20, Check: func(n int64) receive.Checker { return check.New(check.Options{MaxFileBytes: n}) }}, nil
	}}
}

// TestCopyIsDeidentifiedByTheDestinationProfile guards a copy: it is the
// file de-identified by the destination profile (an attribute the profile
// removes is gone, the UIDs remapped by the tenant's keys, the same for a
// second copy, so a peer sees one study), and the check after ran on it.
func TestCopyIsDeidentifiedByTheDestinationProfile(t *testing.T) {
	file, err := os.ReadFile(filepath.Join("..", "receive", "testdata", "ct5n-2062.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	doc := &v1.ProfileDocument{Bases: []string{profile.AnnexE("basic")}, Rules: []*v1.ProfileRule{{Name: "kvp",
		Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "KVP"}},
		Action:   &v1.ProfileAction{Kind: &v1.ProfileAction_Remove{Remove: &v1.RemoveAction{}}}}}}
	c := copies(stored(t, "dest", doc))
	ref := tenant.ProfileRef{Name: "dest", Version: 1}
	out, cause, err := c.Copy(context.Background(), ref, file, label.Path{})
	if err != nil || cause != "" {
		t.Fatalf("the copy: cause %q, %v", cause, err)
	}
	before, err := header.Read(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	after, err := header.Read(bytes.NewReader(out), int64(len(out)))
	if err != nil {
		t.Fatalf("the copy does not read: %v", err)
	}
	if _, ok := after.Lookup(naming.NewTag(0x0018, 0x0060)); ok {
		t.Error("the copy keeps KVP, which its profile removes")
	}
	was, _ := before.UID(header.SOPInstanceUID)
	now, _ := after.UID(header.SOPInstanceUID)
	if now == "" || now == was {
		t.Errorf("the copy's SOP Instance UID %q, want one remapped from %q", now, was)
	}
	again, _, err := c.Copy(context.Background(), ref, file, label.Path{})
	if err != nil || !bytes.Equal(again, out) {
		t.Errorf("a second copy differs from the first (%v): a peer would see two studies", err)
	}
}

// TestCopyRefused guards a copy that cannot be made: a version the tenant
// does not have, and a file that is not DICOM, are refused with a fixed
// cause, never answered with bytes.
func TestCopyRefused(t *testing.T) {
	c := copies()
	if out, cause, err := c.Copy(context.Background(), tenant.ProfileRef{Name: "none", Version: 1}, []byte("x"), label.Path{}); err != nil || cause != CauseNoProfile || out != nil {
		t.Errorf("a version the tenant does not have: %q %v %d bytes", cause, err, len(out))
	}
	c = copies(stored(t, "dest", &v1.ProfileDocument{Bases: []string{profile.AnnexE("basic")}}))
	out, cause, err := c.Copy(context.Background(), tenant.ProfileRef{Name: "dest", Version: 1}, []byte("not a DICOM file"), label.Path{})
	if err != nil || cause != string(tenant.QuarantineNotDICOM)+"/unreadable" || out != nil {
		t.Errorf("a file that is not DICOM: %q %v %d bytes", cause, err, len(out))
	}
}

// TestCopyOfAFilledImageUnderProfileWithoutPixelRules guards that a
// destination profile with no pixel rules does not unfill an image: the copy
// is made from the archived file, whose pixels a pixel rule already filled
// and whose Burned In Annotation says NO, so the copy is neither held as at
// risk nor given the original's pixels back.
func TestCopyOfAFilledImageUnderProfileWithoutPixelRules(t *testing.T) {
	original, err := os.ReadFile(filepath.Join("..", "receive", "testdata", testkit.PixelTemplateImage))
	if err != nil {
		t.Fatal(err)
	}
	fill := &v1.ProfileDocument{Bases: []string{profile.AnnexE("basic")}, PixelRules: []*v1.PixelRule{{Name: "fill",
		Action: &v1.PixelRule_Redact{Redact: &v1.RedactPixels{Rectangles: testkit.PixelTemplateRects()}}}}}
	// The removals the public image needs to pass the check after.
	fill.Rules = testkit.PixelTemplateProfile().Rules
	plain := &v1.ProfileDocument{Bases: fill.Bases, Rules: fill.Rules}
	c := copies(stored(t, "archive", fill), stored(t, "dest", plain))
	ctx := context.Background()
	archived, cause, err := c.Copy(ctx, tenant.ProfileRef{Name: "archive", Version: 1}, original, label.Path{})
	if err != nil || cause != "" || !testkit.FilledByTemplate(t, original, archived) {
		t.Fatalf("the archived file: cause %q, %v, filled %v", cause, err, archived != nil && testkit.FilledByTemplate(t, original, archived))
	}
	if _, cause, _ := c.Copy(ctx, tenant.ProfileRef{Name: "dest", Version: 1}, original, label.Path{}); cause == "" {
		t.Fatal("the original image was copied under a profile with no pixel rule, though it is at risk of burned-in text")
	}
	out, cause, err := c.Copy(ctx, tenant.ProfileRef{Name: "dest", Version: 1}, archived, label.Path{})
	if err != nil || cause != "" {
		t.Fatalf("the copy of the archived file: cause %q, %v", cause, err)
	}
	if !testkit.FilledByTemplate(t, original, out) {
		t.Error("the copy holds the original's pixels, not the archived file's filled ones")
	}
}

// TestCopyWritesTheSeriesLabels guards a destination profile that writes
// the archive's labels: the copy holds the labels of the archived series
// the sender names, as the catalog gives them (Copies.Labels), never made
// again; with no way to read them the copy is refused, never sent with a
// label that is not the archive's.
func TestCopyWritesTheSeriesLabels(t *testing.T) {
	file, err := os.ReadFile(filepath.Join("..", "receive", "testdata", "ct5n-2062.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	doc := &v1.ProfileDocument{Bases: []string{profile.AnnexE("basic")}, Rules: []*v1.ProfileRule{{Name: "subject",
		Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "ClinicalTrialSubjectID"}},
		Action:   &v1.ProfileAction{Kind: &v1.ProfileAction_Set{Set: &v1.SetAction{Value: &v1.SetAction_Template{Template: "{label:patient}-v{@visit}"}}}}}}}
	ref := tenant.ProfileRef{Name: "dest", Version: 1}
	series := label.Path{Patient: "pat-0042", Study: "stu-1", Series: "ct"}
	c := copies(stored(t, "dest", doc))
	if out, cause, err := c.Copy(context.Background(), ref, file, series); err != nil || out != nil || cause != string(tenant.QuarantineDeidFailed)+"/bad_value" {
		t.Errorf("a copy with no labels: %d bytes, cause %q, %v; want refused as a bad value", len(out), cause, err)
	}
	var asked label.Path
	c.Labels = func(_ context.Context, p label.Path) (*engine.Labels, error) {
		asked = p
		return &engine.Labels{Patient: p.Patient, Study: p.Study, Series: p.Series, Visit: 3}, nil
	}
	out, cause, err := c.Copy(context.Background(), ref, file, series)
	if err != nil || cause != "" {
		t.Fatalf("the copy: cause %q, %v", cause, err)
	}
	h, err := header.Read(bytes.NewReader(out), int64(len(out)))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := h.Lookup(naming.NewTag(0x0012, 0x0040)); got != "pat-0042-v3" || asked != series {
		t.Errorf("the copy's Clinical Trial Subject ID %q for the series %+v, want pat-0042-v3 of %+v", got, asked, series)
	}
}
