// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/compress"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

var (
	pixelsV1 = tenant.ProfileRef{Name: "research", Version: 1}
	pixelsV2 = tenant.ProfileRef{Name: "research", Version: 2}
)

// pixelVersion compiles the tests' basic profile with pixel rules under the
// tests' keys, naming ref in the method record.
func pixelVersion(t *testing.T, ref tenant.ProfileRef, rules ...*v1.PixelRule) *engine.Engine {
	t.Helper()
	v, err := profile.New(ref.Name, ref.Version, pixelDoc(rules...), profile.Shipped())
	if err != nil {
		t.Fatal(err)
	}
	en, err := engine.New(v.Expanded(), testDeidKeys, engine.Options{Method: ref.String()})
	if err != nil {
		t.Fatal(err)
	}
	return en
}

// askedPixels is a caller of TightenFile that answers whether the archived
// pixels are those received, and records what it was asked.
type askedPixels struct {
	answer    string
	n         int
	seriesUID string
	kept      map[uint32]bool
	// changes are the questions' changes, in order.
	changes []bool
	// last is the last question.
	last ArchivedImage
}

// options returns tightenOptions with a.answer as the caller's answer.
func (a *askedPixels) options() TightenOptions {
	o := tightenOptions()
	o.PixelsAsReceived = func(_ context.Context, q ArchivedImage) (string, error) {
		a.n++
		a.seriesUID, a.kept, a.last = q.SeriesUID, q.Kept, q
		a.changes = append(a.changes, q.Changes)
		return a.answer, nil
	}
	return o
}

// seriesUIDOf is a file's Series Instance UID.
func seriesUIDOf(t *testing.T, b []byte) string {
	t.Helper()
	h, err := header.ReadWithin(bytes.NewReader(b), int64(len(b)), header.MaxHeader)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := h.UID(header.SeriesUID)
	return u
}

// TestTightenFileFillsAsAReceptionUnderTheNewerVersion guards a re-run of a
// newer version whose pixel rule fills rectangles, over files the older
// version, with no pixel rule, archived from a native, an RLE and a JPEG-LS
// public image: the new revision is, byte for byte, the file a reception
// under the newer version archives from the same original, so every sample
// of the rectangles is black and every other one the original's, Burned In
// Annotation NO and the Clean Pixel Data Option recorded (PS3.15 E.3.1),
// the syntax kept; the caller is asked once, with the archived Series
// Instance UID. With NOPACS_CHECK_DEID_PYTHON set, pydicom reads each new
// revision and compares it with the original (scripts/check/deid-pixels.py).
func TestTightenFileFillsAsAReceptionUnderTheNewerVersion(t *testing.T) {
	older, newer := pixelVersion(t, pixelsV1), pixelVersion(t, pixelsV2, fillRule())
	dir := t.TempDir()
	var pairs []pixelPair
	cases := []pixelCase{pixelCases[0], pixelCases[1], pixelCases[3], {"JPEG 2000 lossless", "MR_small_jp2klossless.dcm", "1.2.840.10008.1.2.4.90", ""}}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			original := corpus(t, c.file)
			archived := archivedBy(t, older, original)
			want := archivedBy(t, newer, original)
			asked := &askedPixels{}
			got, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{}, asked.options())
			if err != nil || got.Hold != nil || got.Written == nil {
				t.Fatalf("a fill over pixels as received: hold %+v written %v err %v", got.Hold, got.Written != nil, err)
			}
			if !bytes.Equal(got.Written, want) {
				t.Errorf("the new revision (%d bytes) is not the file a reception under the newer version archives (%d bytes)", len(got.Written), len(want))
			}
			if asked.n != 1 || !asked.changes[0] || asked.seriesUID != seriesUIDOf(t, archived) || len(asked.kept) == 0 {
				t.Errorf("asked %d times (%v), for series %q with %d kept elements", asked.n, asked.changes, asked.seriesUID, len(asked.kept))
			}
			var pixels, burned bool
			for _, ch := range got.Changes {
				pixels = pixels || ch.Tag == 0x7FE00010 && ch.Action == "redact"
				burned = burned || ch.Tag == 0x00280301
			}
			if !pixels || !burned {
				t.Errorf("changes %+v name no fill of Pixel Data or no Burned In Annotation", got.Changes)
			}
			after := decoded(t, got.Written)
			info, _ := after.GetPixelDataInfo()
			comparePixels(t, decoded(t, original), after, regionsIn(info.Columns, info.Rows))
			if v := text(after, 0x00280301); v != "NO" {
				t.Errorf("Burned In Annotation %q", v)
			}
			if !strings.Contains(text(after, 0x00120063), "Clean Pixel Data") || !strings.Contains(text(after, 0x00120063), "research@2") {
				t.Errorf("De-identification Method %q names no Clean Pixel Data or not the newer version", text(after, 0x00120063))
			}
			p := outsidePair(t, dir, c.name, original, got.Written, info)
			if p.Syntax != c.syntax {
				t.Errorf("written in %s, want %s", p.Syntax, c.syntax)
			}
			pairs = append(pairs, p)
		})
	}
	outsideCheck(t, pairs)
}

// outsidePair writes an original and its new revision for the outside
// check, with the rectangles filled.
func outsidePair(t *testing.T, dir, name string, original, revised []byte, info *dataset.PixelDataInfo) pixelPair {
	t.Helper()
	d := filepath.Join(dir, strings.NewReplacer(" ", "-", ",", "").Replace(name))
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	orig, out := filepath.Join(d, "orig.dcm"), filepath.Join(d, "out.dcm")
	if err := os.WriteFile(orig, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, revised, 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := header.ReadWithin(bytes.NewReader(revised), int64(len(revised)), header.MaxHeader)
	if err != nil {
		t.Fatal(err)
	}
	p := pixelPair{Original: orig, Archived: out, Syntax: h.TransferSyntaxUID}
	for _, g := range regionsIn(info.Columns, info.Rows) {
		p.Regions = append(p.Regions, [4]int{g.X, g.Y, g.Width, g.Height})
	}
	return p
}

// TestTightenFileHoldsPixelsNotAsReceived guards the pixels a fill is not
// made over: a file whose method record says its face was removed (the
// Clean Recognizable Visual Features Option, PS3.15 E.3.2) is held as not
// the pixels received without asking the caller; so is one the caller says
// is not (a series the catalog records defaced, an instance a correction
// rewrote); and one whose caller cannot say holds as before, with the cause
// of a newer version's pixel rules. Nothing is written.
func TestTightenFileHoldsPixelsNotAsReceived(t *testing.T) {
	older, newer := pixelVersion(t, pixelsV1), pixelVersion(t, pixelsV2, fillRule())
	archived := archivedBy(t, older, corpus(t, "MR_small.dcm"))
	defaced := rewrite(t, archived, "", func(ds *dataset.Dataset) {
		if err := engine.RecordDefacing(ds, "facemask 1", nil); err != nil {
			t.Fatal(err)
		}
	})
	for _, c := range []struct {
		name, answer, cause string
		file                []byte
		none                bool
		asked               int
	}{
		{"the file says defaced", "", TightenPixelsNotOriginal, defaced, false, 0},
		{"the caller says not as received", TightenPixelsNotOriginal, TightenPixelsNotOriginal, archived, false, 1},
		{"no caller's answer", "", TightenPixelRules, archived, true, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			asked := &askedPixels{answer: c.answer}
			o := asked.options()
			if c.none {
				o = tightenOptions()
			}
			got, err := TightenFile(t.Context(), newer, older, c.file, engine.Reception{}, o)
			if err != nil || got.Hold == nil || got.Written != nil {
				t.Fatalf("hold %+v written %v err %v", got.Hold, got.Written != nil, err)
			}
			if got.Hold.Reason != tenant.QuarantineDeidFailed || got.Hold.Details["cause"] != c.cause || asked.n != c.asked {
				t.Errorf("held %s %v after %d questions, want deid_failed %s after %d", got.Hold.Reason, got.Hold.Details, asked.n, c.cause, c.asked)
			}
		})
	}
}

// TestTightenFileHoldsWhereTheOlderVersionFilled guards an image an older
// version's own pixel rule decided: its fill is in the archived pixels, so
// the newer version's rule over them is not what a reception makes; the
// file is held with the cause of pixel rules, whatever the caller says, and
// nothing is written.
func TestTightenFileHoldsWhereTheOlderVersionFilled(t *testing.T) {
	other := &v1.PixelRule{Name: "corner", Action: &v1.PixelRule_Redact{Redact: &v1.RedactPixels{
		Rectangles: []*v1.PixelRectangle{{X: 0, Y: 0, Width: 4, Height: 4}}}}}
	older, newer := pixelVersion(t, pixelsV1, other), pixelVersion(t, pixelsV2, fillRule())
	archived := archivedBy(t, older, corpus(t, "MR_small.dcm"))
	asked := &askedPixels{}
	got, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{}, asked.options())
	if err != nil || got.Hold == nil || got.Written != nil {
		t.Fatalf("hold %+v written %v err %v", got.Hold, got.Written != nil, err)
	}
	if got.Hold.Details["cause"] != TightenPixelRules || asked.n != 0 {
		t.Errorf("held %v after %d questions, want %s and none", got.Hold.Details, asked.n, TightenPixelRules)
	}
}

// brokenRLE is an archived RLE image whose one frame claims a segment that
// holds far fewer bytes than the frame's samples (PS3.5 G.3): it does not
// decode.
func brokenRLE(t *testing.T, archived []byte) []byte {
	t.Helper()
	return rewrite(t, archived, "", func(ds *dataset.Dataset) {
		frame := make([]byte, 64, 68)
		binary.LittleEndian.PutUint32(frame[0:], 2)
		binary.LittleEndian.PutUint32(frame[4:], 64)
		binary.LittleEndian.PutUint32(frame[8:], 66)
		frame = append(frame, 0x00, 0x01, 0x00, 0x02)
		value, err := compress.EncapsulateFrames([][]byte{frame}, 1, true)
		if err != nil {
			t.Fatal(err)
		}
		if err := ds.SetValue(tag.New(0x7FE0, 0x0010), value); err != nil {
			t.Fatal(err)
		}
	})
}

// TestTightenFileHoldsAFailedPixelStep guards that the newer version's work
// on the pixels fails closed, as at reception: a rectangle wholly outside
// the image (pixel_region_outside), an RLE image whose frame does not decode
// (pixels_undecodable), and a JPEG baseline image, which a fill would write
// decoded in a new transfer syntax rather than code again with a second loss
// (PS3.3 C.7.6.1.1.5), the syntax being an element the catalog is built on
// (rerun_catalog_element at Transfer Syntax UID): each is held, and nothing
// is written.
func TestTightenFileHoldsAFailedPixelStep(t *testing.T) {
	outside := &v1.PixelRule{Name: "outside", Action: &v1.PixelRule_Redact{Redact: &v1.RedactPixels{
		Rectangles: []*v1.PixelRectangle{{X: 5000, Y: 5000, Width: 4, Height: 4}}}}}
	older := pixelVersion(t, pixelsV1)
	rle := archivedBy(t, older, corpus(t, "MR_small_RLE.dcm"))
	// Said free of burned-in text, so a version with no pixel rule archives
	// it (BurnedInRisk).
	lossy := rewrite(t, corpus(t, "jpeg_3frame_nobot.dcm"), "", func(ds *dataset.Dataset) {
		if err := ds.SetTextValue(tag.New(0x0028, 0x0301), "CS", "NO"); err != nil {
			t.Fatal(err)
		}
	})
	for _, c := range []struct {
		name, cause, path string
		newer             *engine.Engine
		file              []byte
	}{
		{"a rectangle outside", "pixel_region_outside", "7FE00010", pixelVersion(t, pixelsV2, outside), archivedBy(t, older, corpus(t, "MR_small.dcm"))},
		{"a frame that does not decode", "pixels_undecodable", "", pixelVersion(t, pixelsV2, fillRule()), brokenRLE(t, rle)},
		{"a lossy image", TightenCatalogElement, "00020010", pixelVersion(t, pixelsV2, fillRule()), archivedBy(t, older, lossy)},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := TightenFile(t.Context(), c.newer, older, c.file, engine.Reception{}, (&askedPixels{}).options())
			if err != nil || got.Hold == nil || got.Written != nil {
				t.Fatalf("hold %+v written %v err %v", got.Hold, got.Written != nil, err)
			}
			if got.Hold.Reason != tenant.QuarantineDeidFailed || got.Hold.Details["cause"] != c.cause || c.path != "" && got.Hold.Details["path"] != c.path {
				t.Errorf("held %s %v, want deid_failed %s at %q", got.Hold.Reason, got.Hold.Details, c.cause, c.path)
			}
		})
	}
}

// TestTightenFileClearsAnEmbeddedOverlayAsAReceptionWould guards an overlay
// embedded in bit 12 of every sample (PS3.5 8.1.2) that the older version
// kept and the newer one (the basic profile) removes: over pixels as
// received the new revision has the bit cleared, byte for byte as a
// reception under the newer version archives the same file.
func TestTightenFileClearsAnEmbeddedOverlayAsAReceptionWould(t *testing.T) {
	original := overlayImage(t)
	basic := []string{profile.AnnexE("basic")}
	older := tightenEngineOver(t, pixelsV1, basic,
		&v1.ProfileRule{Name: "overlay", Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Path{Path: "60003000"}},
			Action: &v1.ProfileAction{Kind: &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}}})
	newer := tightenEngineOver(t, pixelsV2, basic)
	archived := archivedBy(t, older, original)
	asked := &askedPixels{}
	got, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{}, asked.options())
	if err != nil || got.Hold != nil || got.Written == nil {
		t.Fatalf("an overlay cleared over pixels as received: hold %+v written %v err %v", got.Hold, got.Written != nil, err)
	}
	if want := archivedBy(t, newer, original); !bytes.Equal(got.Written, want) {
		t.Errorf("the new revision (%d bytes) is not the file a reception under the newer version archives (%d bytes)", len(got.Written), len(want))
	}
	e, _ := decoded(t, got.Written).Get(tag.New(0x7FE0, 0x0010))
	px, _ := e.Bytes()
	for i := 0; i+1 < len(px); i += 2 {
		if binary.LittleEndian.Uint16(px[i:])&(1<<12) != 0 {
			t.Fatalf("sample %d still holds the overlay's bit", i/2)
		}
	}
	if len(asked.changes) != 2 || asked.changes[0] || !asked.changes[1] {
		t.Errorf("asked %v, want whether the rules decide alike, then whether the pixels are those received", asked.changes)
	}
}

// TestTightenFileHoldsAnImageNoRuleIsKnownToDecide guards an image whose
// pixels the newer version leaves as they are only because its pixel rule
// did not match the archived header: when the caller says the rule's
// conditions read what the older version changed, whether it matched the
// image received cannot be told, so the file is held even though nothing
// of it would change; the same file whose caller says they read what they
// read then passes unchanged.
func TestTightenFileHoldsAnImageNoRuleIsKnownToDecide(t *testing.T) {
	ct := &v1.ProfileCondition{Subject: v1.ConditionSubject_CONDITION_SUBJECT_MODALITY, Test: &v1.ProfileCondition_Equals{Equals: "CT"}}
	onlyCT := fillRule()
	onlyCT.When = []*v1.ProfileCondition{ct}
	older, newer := pixelVersion(t, pixelsV1), pixelVersion(t, pixelsV2, onlyCT)
	archived := archivedBy(t, older, corpus(t, "MR_small.dcm"))
	asked := &askedPixels{answer: TightenPixelConditions}
	got, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{}, asked.options())
	if err != nil || got.Hold == nil || got.Hold.Details["cause"] != TightenPixelConditions || got.Written != nil {
		t.Fatalf("hold %+v written %v err %v, want %s", got.Hold, got.Written != nil, err, TightenPixelConditions)
	}
	if len(asked.changes) != 1 || asked.changes[0] {
		t.Errorf("asked %v, want once whether the rules decide alike", asked.changes)
	}
	same, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{}, (&askedPixels{}).options())
	if err != nil || same.Hold != nil || same.Written != nil {
		t.Errorf("rules known to decide alike: hold %+v written %v err %v, want unchanged", same.Hold, same.Written != nil, err)
	}
}
