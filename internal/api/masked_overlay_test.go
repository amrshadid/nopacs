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
)

// withEmbeddedOverlay returns the explicit-VR file with an overlay group
// 6000 whose plane is a bit of every sample (PS3.3 C.9.2, PS3.5 8.1.2):
// Overlay Bits Allocated 16 and Overlay Bit Position 15, no Overlay Data,
// written before Pixel Data.
func withEmbeddedOverlay(t *testing.T, file []byte, rows, columns uint16) []byte {
	t.Helper()
	at := bytes.Index(file, []byte{0xE0, 0x7F, 0x10, 0x00})
	if at < 0 {
		t.Fatal("the file has no Pixel Data")
	}
	us := func(v uint16) []byte { return binary.LittleEndian.AppendUint16(nil, v) }
	var group []byte
	group = append(group, explicitShort(0x6000, 0x0010, "US", us(rows))...)
	group = append(group, explicitShort(0x6000, 0x0011, "US", us(columns))...)
	group = append(group, explicitShort(0x6000, 0x0040, "CS", []byte("G "))...)
	group = append(group, explicitShort(0x6000, 0x0050, "SS", append(us(1), us(1)...))...)
	group = append(group, explicitShort(0x6000, 0x0100, "US", us(16))...)
	group = append(group, explicitShort(0x6000, 0x0102, "US", us(15))...)
	out := append([]byte{}, file[:at]...)
	out = append(out, group...)
	return append(out, file[at:]...)
}

// TestMaskedKeyIsGivenNoStoredOverlay guards the overlays of an instance's
// stored pixels, which a picture leaves out but the stored file keeps: a
// knee MR image archived by a profile that keeps the overlay groups, with an overlay plane (Overlay Data (6000,3000)) or with an
// overlay embedded in the samples' unused bits is refused to a masked key
// on every stored route (a retrieve, frames, bulk data, a download), the
// refusal naming the overlay and how to remove it, while its picture is
// still drawn; the same image without an overlay is given. A masked key's
// metadata of the image with the plane holds no Overlay Data.
// A key that is not masked is given every one.
func TestMaskedKeyIsGivenNoStoredOverlay(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	base := withBodyPart(t, corpusFile(t, "MR_small.dcm"), "KNEE")
	files := map[string][]byte{
		"plain":    base,
		"plane":    reUID(t, withOverlay(t, base, 64, 64), '8'),
		"embedded": reUID(t, withEmbeddedOverlay(t, base, 64, 64), '6'),
	}
	deid := f.deidReceiver(t, "keeps", 11121, keepingOverlays())
	a := receiveArchiveAt(t, f, deid, [][]byte{files["plain"], files["plane"], files["embedded"]})
	a.settle(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web, data := serveWeb(t, f.env), serveData(t, f.env)
	refusals := map[string][]string{
		"plane":    {"Overlay Data (60xx,3000)", "nopacs profile", "nopacs deid rerun"},
		"embedded": {"Overlay Bits Allocated (60xx,0100)", "nopacs profile", "nopacs deid rerun"},
	}
	for name, file := range files {
		u := f.archivedUIDs(t, file)
		path, in := a.heldBySOP(t, u.sop)
		if in.Profile.IsZero() {
			t.Fatalf("the %s image was archived as received; the test needs it de-identified", name)
		}
		says, refused := refusals[name]
		inst := instancePath(u)
		for _, rest := range []string{inst, inst + "/frames/1", inst + "/bulkdata?offset=0&length=16"} {
			got := web.get(t, http.MethodGet, webPath(rest), masked, "Accept", acceptAny(rest))
			switch {
			case !refused && got.status != http.StatusOK:
				t.Errorf("%s %s, masked: %d %q, want 200", name, rest, got.status, clipBody(got.body))
			case refused && got.status != http.StatusForbidden:
				t.Errorf("%s %s, masked: %d %q, want 403", name, rest, got.status, clipBody(got.body))
			case refused:
				for _, s := range says {
					if !strings.Contains(string(got.body), s) {
						t.Errorf("%s %s, masked: the refusal %q does not say %q", name, rest, clipBody(got.body), s)
					}
				}
			}
			if plain := web.get(t, http.MethodGet, webPath(rest), f.lab1Reader, "Accept", acceptAny(rest)); plain.status != http.StatusOK {
				t.Errorf("%s %s, plain reader: %d %q", name, rest, plain.status, clipBody(plain.body))
			}
		}
		if got := data.get(t, http.MethodGet, downloadPath(path, u.sop), masked); got.status != map[bool]int{false: http.StatusOK, true: http.StatusForbidden}[refused] {
			t.Errorf("%s download, masked: %d %q", name, got.status, clipBody(got.body))
		}
		if got := web.get(t, http.MethodGet, webPath(inst+"/rendered?accept=image/png"), masked); got.status != http.StatusOK {
			t.Errorf("%s rendered, masked: %d %q, want 200 (a picture draws no overlay)", name, got.status, clipBody(got.body))
		}
		meta := web.get(t, http.MethodGet, webPath(inst+"/metadata"), masked)
		if meta.status != http.StatusOK {
			t.Errorf("%s metadata, masked: %d %q", name, meta.status, clipBody(meta.body))
		}
		if name == "plane" {
			if strings.Contains(string(meta.body), overlayInline) {
				t.Errorf("the masked key's metadata of the image with an overlay plane holds its Overlay Data inline: %s", clipBody(meta.body))
			}
			plain := web.get(t, http.MethodGet, webPath(inst+"/metadata"), f.lab1Reader)
			if !strings.Contains(string(plain.body), overlayInline) {
				t.Errorf("the plain reader's metadata of the image with an overlay plane holds no Overlay Data inline: %s", clipBody(plain.body))
			}
		}
	}
}

// keepingOverlays is basicDocument with rules that keep the overlay groups
// (60xx) and their Overlay Data (60003000, which a group rule does not
// reach), which the basic profile removes (PS3.15 Table E.1-1, Overlay Data
// and Overlay Comments X): a site whose overlays hold measurements, not
// text.
func keepingOverlays() *v1.ProfileDocument {
	doc := basicDocument()
	doc.Rules = append(doc.Rules, &v1.ProfileRule{Name: "keep-overlays", Reason: "the overlays hold measurements",
		Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Group{Group: "60xx"}},
		Action:   &v1.ProfileAction{Kind: &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}}},
		&v1.ProfileRule{Name: "keep-overlay-data", Reason: "the overlays hold measurements",
			Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Tag{Tag: "60003000"}},
			Action:   &v1.ProfileAction{Kind: &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}}})
	return doc
}

// overlayInline is how DICOM JSON begins Overlay Data (6000,3000) given
// inline (PS3.18 F.2.7), its members in the order the server writes them.
const overlayInline = `"60003000":{"InlineBinary"`

// acceptAny is the Accept header a route of an instance is asked with: the
// stored file for the instance itself, anything for its frames and bulk data.
func acceptAny(rest string) string {
	if strings.Contains(rest, "/frames/") || strings.Contains(rest, "/bulkdata") {
		return "*/*"
	}
	return acceptStored
}

// withIcon returns the explicit-VR file with an Icon Image Sequence
// (0088,0200) of one item, a 2 by 2 picture of 8 bits (PS3.3 C.7.6.1.1.6),
// written just before Pixel Data. The icon's Pixel Data is OB, so the file's
// own (OW) stays the last Pixel Data of VR OW.
func withIcon(t *testing.T, file []byte) []byte {
	t.Helper()
	us := func(v uint16) []byte { return binary.LittleEndian.AppendUint16(nil, v) }
	undefined := []byte{0xFF, 0xFF, 0xFF, 0xFF}
	var item []byte
	item = append(item, explicitShort(0x0028, 0x0002, "US", us(1))...)
	item = append(item, explicitShort(0x0028, 0x0004, "CS", []byte("MONOCHROME2 "))...)
	item = append(item, explicitShort(0x0028, 0x0010, "US", us(2))...)
	item = append(item, explicitShort(0x0028, 0x0011, "US", us(2))...)
	item = append(item, explicitShort(0x0028, 0x0100, "US", us(8))...)
	item = append(item, explicitShort(0x0028, 0x0101, "US", us(8))...)
	item = append(item, explicitShort(0x0028, 0x0102, "US", us(7))...)
	item = append(item, explicitShort(0x0028, 0x0103, "US", us(0))...)
	item = append(item, 0xE0, 0x7F, 0x10, 0x00, 'O', 'B', 0, 0, 4, 0, 0, 0, 1, 2, 3, 4)
	var seq []byte
	seq = append(seq, 0x88, 0x00, 0x00, 0x02, 'S', 'Q', 0, 0)
	seq = append(seq, undefined...)
	seq = append(seq, 0xFE, 0xFF, 0x00, 0xE0)
	seq = append(seq, undefined...)
	seq = append(seq, item...)
	seq = append(seq, 0xFE, 0xFF, 0x0D, 0xE0, 0, 0, 0, 0)
	seq = append(seq, 0xFE, 0xFF, 0xDD, 0xE0, 0, 0, 0, 0)
	return insertBeforePixelData(t, file, seq)
}

// withoutPixelData returns the explicit-VR file cut just before its own
// Pixel Data (the last of VR OW): an instance with no image of its own, as a
// presentation state or a standalone overlay is.
func withoutPixelData(t *testing.T, file []byte) []byte {
	t.Helper()
	i := bytes.LastIndex(file, pixelTagBytes)
	if i < 0 {
		t.Fatal("the file has no Pixel Data element of the VR OW in explicit VR")
	}
	return append([]byte{}, file[:i]...)
}

// TestMaskedKeyIsGivenNoStoredOverlayOrIconOfAnyInstance guards the stored
// file of an instance whose picture is not its Pixel Data: a knee MR header
// with an overlay plane and no Pixel Data, the same with an Icon Image
// Sequence and no Pixel Data, and a knee MR image with pixels and an icon,
// are refused to a masked key
// on the stored routes (a retrieve, bulk data at any offset, a download),
// the refusal naming what the file holds; a key that is not masked is given
// each. A masked key's metadata of the image with an icon holds no icon.
// No profile can keep an Icon Image Sequence, which the pipeline removes, so
// the files are archived as received and then recorded as de-identified, as
// an archive written before that rule may hold them.
func TestMaskedKeyIsGivenNoStoredOverlayOrIconOfAnyInstance(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	base := withBodyPart(t, corpusFile(t, "MR_small.dcm"), "KNEE")
	files := map[string][]byte{
		"plane-alone": reUID(t, withoutPixelData(t, withOverlay(t, base, 64, 64)), '3'),
		"icon-alone":  reUID(t, withoutPixelData(t, withIcon(t, base)), '4'),
		"icon":        reUID(t, withIcon(t, base), '2'),
	}
	says := map[string]string{"plane-alone": "Overlay Data (60xx,3000)", "icon-alone": "Icon Image Sequence (0088,0200)", "icon": "Icon Image Sequence (0088,0200)"}
	a := receiveArchive(t, f, [][]byte{files["plane-alone"], files["icon-alone"], files["icon"]})
	a.settle(t)
	db := openSQLite(t, tenantSQLiteFile(t, f.data, "lab1"))
	for _, q := range []string{
		`INSERT INTO profile_versions (id, name, version, checksum, note, created_by_key, created, source, expanded) VALUES (1, 'plain', 1, '` + strings.Repeat("0", 64) + `', 'n', 'k', 0, x'01', x'01')`,
		`UPDATE instances SET profile_version_id = 1`,
		`UPDATE series SET as_received = 0`,
		`UPDATE studies SET as_received = 0`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web, data := serveWeb(t, f.env), serveData(t, f.env)
	for name, file := range files {
		u := uidsOfFile(t, file)
		path, _ := a.heldBySOP(t, u.sop)
		inst := instancePath(u)
		plain := data.get(t, http.MethodGet, downloadPath(path, u.sop), f.lab1Reader)
		if plain.status != http.StatusOK {
			t.Fatalf("%s download, plain reader: %d %q", name, plain.status, clipBody(plain.body))
		}
		if strings.HasPrefix(name, "plane") != bytes.Contains(plain.body, []byte{0x00, 0x60, 0x00, 0x30}) || strings.HasPrefix(name, "icon") != bytes.Contains(plain.body, []byte{0x88, 0x00, 0x00, 0x02}) {
			t.Fatalf("the %s file as archived does not hold what the test needs", name)
		}
		for _, rest := range []string{inst, inst + "/bulkdata?offset=0&length=16", inst + "/bulkdata?offset=200&length=16"} {
			got := web.get(t, http.MethodGet, webPath(rest), masked, "Accept", acceptAny(rest))
			if got.status != http.StatusForbidden || !strings.Contains(string(got.body), says[name]) {
				t.Errorf("%s %s, masked: %d %q, want 403 naming %q", name, rest, got.status, clipBody(got.body), says[name])
			}
			if p := web.get(t, http.MethodGet, webPath(rest), f.lab1Reader, "Accept", acceptAny(rest)); p.status != http.StatusOK {
				t.Errorf("%s %s, plain reader: %d %q", name, rest, p.status, clipBody(p.body))
			}
		}
		if got := data.get(t, http.MethodGet, downloadPath(path, u.sop), masked); got.status != http.StatusForbidden {
			t.Errorf("%s download, masked: %d %q, want 403", name, got.status, clipBody(got.body))
		}
		if strings.HasPrefix(name, "icon") {
			if meta := web.get(t, http.MethodGet, webPath(inst+"/metadata"), masked); meta.status != http.StatusOK || strings.Contains(string(meta.body), `"00880200"`) {
				t.Errorf("%s metadata, masked: %d, holds the icon: %s", name, meta.status, clipBody(meta.body))
			}
		}
	}
}

// TestMaskedMetadataLeavesOutNestedPictures guards that a masked key's
// DICOM JSON leaves out an Icon Image Sequence and Overlay Data inside a
// sequence's item as well as at the top, keeping everything else, and that
// a data set without either is answered byte for byte as it was.
func TestMaskedMetadataLeavesOutNestedPictures(t *testing.T) {
	t.Parallel()
	nested := `{"00081140":{"Value":[{"00081155":{"Value":["1.2.3"],"vr":"UI"},"00880200":{"Value":[{"7FE00010":{"InlineBinary":"AQID","vr":"OB"}}],"vr":"SQ"}}],"vr":"SQ"},"00100010":{"vr":"PN"},"60003000":{"InlineBinary":"AQID","vr":"OW"}}`
	got, err := api.WithoutPictures([]byte(nested))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"00081140":{"Value":[{"00081155":{"Value":["1.2.3"],"vr":"UI"}}],"vr":"SQ"},"00100010":{"vr":"PN"}}`; string(got) != want {
		t.Errorf("got %s, want %s", got, want)
	}
	plain := `{"00081140":{"Value":[{"00081155":{"Value":["1.2.3"],"vr":"UI"}}],"vr":"SQ"},"60000010":{"Value":[64],"vr":"US"}}`
	if got, err := api.WithoutPictures([]byte(plain)); err != nil || string(got) != plain {
		t.Errorf("a data set without pictures: %s, %v; want it as it was", got, err)
	}
}
