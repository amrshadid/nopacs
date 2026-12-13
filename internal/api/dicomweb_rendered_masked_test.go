// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"encoding/binary"
	"net/http"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestDICOMwebPicturesShowAMaskedKeyOnlyCleanPixels guards the pictures a
// masked key may see, each rendered and thumbnail resource of an instance
// and of its series: an MR image of a knee archived de-identified (Image Type
// DERIVED\SECONDARY, of its scanner's SOP class) is drawn; an ultrasound
// image whose archived header leaves it at risk of burned-in text (its
// modality, Burned In Annotation not NO) and a CT image a pixel rule
// accepted at risk are refused 403, the body naming why and what an
// administrator can do, and audited as refused with that reason; the plain
// reader is drawn each.
func TestDICOMwebPicturesShowAMaskedKeyOnlyCleanPixels(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	// The CT says it holds burned-in text, so a pixel rule that accepts it
	// archives it as an image at risk; the ultrasound is at risk by its
	// modality and has the text a detector finds filled.
	mr, us, ct := withBodyPart(t, corpusFile(t, "MR_small.dcm"), "KNEE"), corpusFile(t, testkit.PixelTemplateImage), withBurnedIn(t, corpusFile(t, "CT_small.dcm"), "YES")
	deid := f.deidReceiver(t, "deid1", 11121, atRiskPixelsDocument())
	a := receiveArchiveAt(t, f, deid, [][]byte{mr, us, ct})
	a.settle(t)
	u := map[string]uids{"mr": f.archivedUIDs(t, mr), "us": f.archivedUIDs(t, us), "ct": f.archivedUIDs(t, ct)}
	_, ctHeld := a.heldBySOP(t, u["ct"].sop)
	if !ctHeld.PixelRiskAccepted {
		t.Fatal("the CT was not archived as an image whose risk a pixel rule accepted")
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web := serveWeb(t, f.env)
	want := map[string]struct {
		status int
		says   []string
	}{
		"mr": {http.StatusOK, nil},
		"us": {http.StatusForbidden, []string{"modality of images commonly drawn on", "Burned In Annotation", "deid rerun --pixels"}},
		"ct": {http.StatusForbidden, []string{"accepted it as received", "redact pixel rule"}},
	}
	for name, w := range want {
		inst := instancePath(u[name])
		series := "studies/" + u[name].studyUID + "/series/" + u[name].seriesUID
		for _, rest := range []string{inst + "/rendered", inst + "/frames/1/rendered", inst + "/thumbnail", series + "/rendered", series + "/thumbnail"} {
			got := web.get(t, http.MethodGet, webPath(rest), masked)
			if got.status != w.status {
				t.Errorf("%s %s, masked: %d %q, want %d", name, rest, got.status, clipBody(got.body), w.status)
			}
			for _, s := range w.says {
				if !strings.Contains(string(got.body), s) {
					t.Errorf("%s %s, masked: the refusal %q does not say %q", name, rest, clipBody(got.body), s)
				}
			}
			if w.status == http.StatusForbidden {
				id := got.header.Get(api.RequestIDHeader)
				if en := entriesOf(f.tenantLog("lab1"), id); len(en) != 1 || en[0].Outcome != master.OutcomeRefused || !strings.Contains(en[0].Reason, "burned-in text") {
					t.Errorf("%s %s, masked: the refusal is audited as %+v, want one refused entry with its reason", name, rest, en)
				}
			}
			if plain := web.get(t, http.MethodGet, webPath(rest), f.lab1Reader); plain.status != http.StatusOK {
				t.Errorf("%s %s, plain reader: %d %q", name, rest, plain.status, clipBody(plain.body))
			}
		}
	}
}

// withImageType returns the explicit-VR file with its Image Type (0008,0008)
// written as value, its length changed to fit.
func withImageType(t *testing.T, file []byte, value string) []byte {
	t.Helper()
	at := bytes.Index(file, []byte{0x08, 0x00, 0x08, 0x00, 'C', 'S'})
	if at < 0 {
		t.Fatal("the file has no Image Type in explicit VR")
	}
	old := int(binary.LittleEndian.Uint16(file[at+6:]))
	if len(value)%2 == 1 {
		value += " "
	}
	out := append([]byte{}, file[:at]...)
	out = append(out, explicitShort(0x0008, 0x0008, "CS", []byte(value))...)
	return append(out, file[at+8+old:]...)
}

// withBodyPart returns MR_small or CT_small with Body Part Examined
// (0018,0015) written as part, after Contrast/Bolus Agent (0018,0010), the
// element before its place in both.
func withBodyPart(t *testing.T, file []byte, part string) []byte {
	t.Helper()
	at := bytes.Index(file, []byte{0x18, 0x00, 0x10, 0x00, 'L', 'O'})
	if at < 0 {
		t.Fatal("the file has no Contrast/Bolus Agent in explicit VR")
	}
	end := at + 8 + int(binary.LittleEndian.Uint16(file[at+6:]))
	if len(part)%2 == 1 {
		part += " "
	}
	out := append([]byte{}, file[:end]...)
	out = append(out, explicitShort(0x0018, 0x0015, "CS", []byte(part))...)
	return append(out, file[end:]...)
}

// withBurnedInNo returns CT_small with Burned In Annotation (0028,0301) NO
// written in its place, before Rescale Intercept (0028,1052).
func withBurnedInNo(t *testing.T, file []byte) []byte { return withBurnedIn(t, file, "NO") }

// withBurnedIn returns CT_small with Burned In Annotation (0028,0301) written
// as value (YES or NO) in its place, before Rescale Intercept (0028,1052).
func withBurnedIn(t *testing.T, file []byte, value string) []byte {
	t.Helper()
	at := bytes.Index(file, []byte{0x28, 0x00, 0x52, 0x10, 'D', 'S'})
	if at < 0 {
		t.Fatal("the file has no Rescale Intercept in explicit VR")
	}
	out := append([]byte{}, file[:at]...)
	out = append(out, explicitShort(0x0028, 0x0301, "CS", []byte(value))...)
	return append(out, file[at:]...)
}

// atRiskPixelsDocument is basicDocument with two pixel rules: a CT image is
// archived as it is (accepted, which records an image that was at risk of
// burned-in text), and an ultrasound image has the text a detector finds
// filled, which leaves its archived header as received since a detector can
// miss. An image of another modality is not at risk by kind and needs no rule.
func atRiskPixelsDocument() *v1.ProfileDocument {
	modality := func(m string) []*v1.ProfileCondition {
		return []*v1.ProfileCondition{{Subject: v1.ConditionSubject_CONDITION_SUBJECT_MODALITY, Test: &v1.ProfileCondition_Equals{Equals: m}}}
	}
	doc := basicDocument()
	doc.PixelRules = []*v1.PixelRule{
		{Name: "ct-as-it-is", Reason: "the scanner's images are read by a person before release", When: modality("CT"), Action: &v1.PixelRule_Accept{Accept: &v1.AcceptPixels{}}},
		{Name: "us-find-text", When: modality("US"), Action: &v1.PixelRule_Detect{Detect: &v1.DetectText{}}},
	}
	return doc
}

// TestDICOMwebPicturesRefuseAMaskedKeyAScreenSave guards the stricter rule
// of a masked key's pictures: a CT image whose Image Type says
// DERIVED\SECONDARY\SCREEN SAVE, stored under CT Image Storage, which a
// reception does not judge at risk, is refused 403 while its header holds
// no Burned In Annotation, the body naming the value, that the attribute is
// absent and how to keep it; the same image with Burned In Annotation NO is
// drawn.
func TestDICOMwebPicturesRefuseAMaskedKeyAScreenSave(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	screen := withImageType(t, withBodyPart(t, corpusFile(t, "CT_small.dcm"), "CHEST"), `DERIVED\SECONDARY\SCREEN SAVE`)
	cleared := reUID(t, withBurnedInNo(t, screen), '7')
	// The profile keeps Burned In Annotation, which the basic profile does not
	// keep: a device that records NO says so in what the archive holds.
	deid := f.deidReceiver(t, "deid1", 11121, keepingDocument("BurnedInAnnotation"))
	a := receiveArchiveAt(t, f, deid, [][]byte{screen, cleared})
	a.settle(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web := serveWeb(t, f.env)
	refused := web.get(t, http.MethodGet, webPath(instancePath(f.archivedUIDs(t, screen))+"/rendered"), masked)
	if refused.status != http.StatusForbidden {
		t.Fatalf("the screen save, masked: %d %q, want 403", refused.status, clipBody(refused.body))
	}
	for _, s := range []string{"Image Type (0008,0008) says SCREEN SAVE", "holds no Burned In Annotation", "keep Burned In Annotation (0028,0301)", "pixel template"} {
		if !strings.Contains(string(refused.body), s) {
			t.Errorf("the refusal %q does not say %q", clipBody(refused.body), s)
		}
	}
	if got := web.get(t, http.MethodGet, webPath(instancePath(f.archivedUIDs(t, cleared))+"/rendered"), masked); got.status != http.StatusOK {
		t.Errorf("the screen save with Burned In Annotation NO, masked: %d %q, want 200", got.status, clipBody(got.body))
	}
}
