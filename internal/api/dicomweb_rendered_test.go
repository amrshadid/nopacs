// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/frames"
	"github.com/amrshadid/nopacs/internal/receive/header"
)

// instancePath is the path, under lab1's DICOMweb root, of the instance
// whose UIDs are u.
func instancePath(u uids) string {
	return "studies/" + u.studyUID + "/series/" + u.seriesUID + "/instances/" + u.sop
}

// decodedImage decodes a picture an answer holds, of the media type
// given, failing the test when it is not one.
func decodedImage(t *testing.T, a httpAnswer, media string) image.Image {
	t.Helper()
	if a.status != http.StatusOK || a.header.Get("Content-Type") != media {
		t.Fatalf("status %d, Content-Type %q, want 200 %s: %q", a.status, a.header.Get("Content-Type"), media, clipBody(a.body))
	}
	decode := jpeg.Decode
	if media == "image/png" {
		decode = png.Decode
	}
	img, err := decode(bytes.NewReader(a.body))
	if err != nil {
		t.Fatalf("the answer is not a %s: %v", media, err)
	}
	return img
}

// renderCheck is the outside check of a rendered CT frame: pydicom's own
// Modality LUT and linear window (pydicom.pixels.apply_modality_lut and
// apply_windowing, PS3.3 C.11.2.1.2.1) over the file as received, scaled
// from the window's output range to 8 bits, compared pixel by pixel with
// the JPEG the server answered, decoded by Pillow.
const renderCheck = `
import json, sys
import numpy as np
import pydicom
from PIL import Image
from pydicom.pixels import apply_modality_lut, apply_windowing

dcm, picture, center, width = sys.argv[1], sys.argv[2], float(sys.argv[3]), float(sys.argv[4])
ds = pydicom.dcmread(dcm)
ds.WindowCenter, ds.WindowWidth, ds.VOILUTFunction = center, width, "LINEAR"
values = apply_windowing(apply_modality_lut(ds.pixel_array, ds), ds)
bits = ds.BitsStored
low, high = (0, 2**bits - 1) if ds.PixelRepresentation == 0 else (-(2**(bits - 1)), 2**(bits - 1) - 1)
slope, intercept = float(ds.get("RescaleSlope", 1)), float(ds.get("RescaleIntercept", 0))
low, high = low * slope + intercept, high * slope + intercept
want = np.round((values - low) / (high - low) * 255)
got = np.asarray(Image.open(picture).convert("L"), dtype=np.float64)
if got.shape != want.shape:
    print(json.dumps({"shape": list(got.shape), "want": list(want.shape)}))
    sys.exit(0)
diff = np.abs(got - want)
print(json.dumps({"shape": list(got.shape), "max": float(diff.max()), "mean": float(diff.mean()),
                  "p999": float(np.percentile(diff, 99.9)), "spread": float(want.std())}))
`

// pythonWithPillow returns the Python that runs the outside check of a
// picture: NOPACS_PYTHON, which must have pydicom, NumPy and Pillow, or
// python3 on the PATH when it has them; the test is skipped otherwise.
func pythonWithPillow(t *testing.T) string {
	t.Helper()
	py, named := os.LookupEnv("NOPACS_PYTHON")
	if !named {
		var err error
		if py, err = exec.LookPath("python3"); err != nil {
			t.Skip("no Python: set NOPACS_PYTHON to a Python with pydicom, NumPy and Pillow for the outside check of a rendered frame")
		}
	}
	if out, err := exec.Command(py, "-I", "-c", "import pydicom, numpy, PIL").CombinedOutput(); err != nil { // #nosec G204 -- the operator's interpreter.
		if named {
			t.Fatalf("NOPACS_PYTHON lacks pydicom, NumPy or Pillow: %v %s", err, out)
		}
		t.Skip("python3 lacks pydicom, NumPy or Pillow; set NOPACS_PYTHON for the outside check of a rendered frame")
	}
	return py
}

// TestDICOMwebRenderedCTFrameMatchesPydicom guards WADO-RS rendered
// frames (PS3.18 10.4.1.1.3) of a CT image as received: frame 1 drawn with
// the window the request names (window=40,400,linear, PS3.18 8.3.5.1.4) is
// an image/jpeg whose every pixel, decoded by Pillow, lies within the
// error of JPEG coding of pydicom's own Modality LUT and window of the
// file; another window draws another picture, so the comparison is not
// met by any gray picture.
func TestDICOMwebRenderedCTFrameMatchesPydicom(t *testing.T) {
	t.Parallel()
	py := pythonWithPillow(t)
	f := newPlaceFixture(t)
	file := corpusFile(t, "CT_small.dcm")
	receiveArchive(t, f, [][]byte{file})
	web := serveWeb(t, f.env)
	u := uidsOfFile(t, file)
	get := func(query string) httpAnswer {
		return web.get(t, http.MethodGet, webPath(instancePath(u)+"/frames/1/rendered"+query), f.lab1Reader, "Accept", "image/jpeg")
	}
	soft := get("?window=40,400,linear&quality=100")
	img := decodedImage(t, soft, "image/jpeg")
	if b := img.Bounds(); b.Dx() != 128 || b.Dy() != 128 {
		t.Fatalf("the picture is %dx%d, want the frame's 128x128", b.Dx(), b.Dy())
	}
	bone := get("?window=300,2000,linear&quality=100")
	decodedImage(t, bone, "image/jpeg")
	if bytes.Equal(soft.body, bone.body) {
		t.Fatal("two windows drew the same picture")
	}
	work := t.TempDir()
	dcm := filepath.Join(work, "ct.dcm")
	if err := os.WriteFile(dcm, file, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		answer        httpAnswer
		center, width string
	}{{soft, "40", "400"}, {bone, "300", "2000"}} {
		pic := filepath.Join(work, "frame-"+c.center+".jpg")
		if err := os.WriteFile(pic, c.answer.body, 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(py, "-I", "-c", renderCheck, dcm, pic, c.center, c.width).CombinedOutput() // #nosec G204 -- the test's own script and files.
		if err != nil {
			t.Fatalf("the outside check: %v %s", err, out)
		}
		var got struct {
			Shape                   []int
			Max, Mean, P999, Spread float64
		}
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("the outside check's output %q: %v", out, err)
		}
		t.Logf("window %s,%s against pydicom: %s", c.center, c.width, strings.TrimSpace(string(out)))
		if len(got.Shape) != 2 || got.Shape[0] != 128 || got.Shape[1] != 128 {
			t.Fatalf("window %s,%s: the picture is %v, pydicom's frame 128x128", c.center, c.width, got.Shape)
		}
		// JPEG at quality 100 moves a gray level by a few at an edge; a
		// wrong window, rescale or sign moves most pixels by tens.
		if got.Mean > 1 || got.P999 > 6 || got.Max > 12 || got.Spread < 20 {
			t.Errorf("window %s,%s: the picture differs from pydicom's by %.2f on average, %.0f at the 99.9th percentile, %.0f at most (spread %.1f)",
				c.center, c.width, got.Mean, got.P999, got.Max, got.Spread)
		}
	}
}

// TestDICOMwebThumbnailStandsForEachLevel guards the thumbnail resources
// (PS3.18 10.4.1.1.6, 9.6) of a study, a series and an instance: one
// image/jpeg fitted to 128 pixels without distortion, of a 320x240
// three-frame image; one fitted to the viewport asked for; a study with no
// instance that has pixel data is 501, as is its one instance's; and
// rendered of the whole instance in a multipart body, one part a frame.
func TestDICOMwebThumbnailStandsForEachLevel(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	multi := corpusFile(t, "jpeg_3frame_nobot.dcm")
	plan := corpusFile(t, "rtplan.dcm")
	receiveArchive(t, f, [][]byte{multi, plan})
	web := serveWeb(t, f.env)
	u, p := uidsOfFile(t, multi), uidsOfFile(t, plan)
	get := func(rest string, headers ...string) httpAnswer {
		return web.get(t, http.MethodGet, webPath(rest), f.lab1Reader, headers...)
	}
	for _, rest := range []string{
		"studies/" + u.studyUID + "/thumbnail",
		"studies/" + u.studyUID + "/series/" + u.seriesUID + "/thumbnail",
		instancePath(u) + "/thumbnail",
		instancePath(u) + "/frames/2/thumbnail",
	} {
		img := decodedImage(t, get(rest), "image/jpeg")
		if b := img.Bounds(); b.Dx() != 128 || b.Dy() != 96 {
			t.Errorf("%s: %dx%d, want 320x240 fitted to 128x96", rest, b.Dx(), b.Dy())
		}
	}
	img := decodedImage(t, get(instancePath(u)+"/thumbnail?viewport=40,40"), "image/jpeg")
	if b := img.Bounds(); b.Dx() != 40 || b.Dy() != 30 {
		t.Errorf("viewport 40,40: %dx%d, want 40x30", b.Dx(), b.Dy())
	}
	for _, rest := range []string{"studies/" + p.studyUID + "/thumbnail", instancePath(p) + "/rendered"} {
		if a := get(rest); a.status != http.StatusNotImplemented {
			t.Errorf("%s of a plan without pixels: %d %q, want 501", rest, a.status, clipBody(a.body))
		}
	}
	parts := partsOf(t, get(instancePath(u)+"/rendered"), "image/jpeg")
	if len(parts) != 3 {
		t.Fatalf("the instance rendered: %d parts, want its 3 frames", len(parts))
	}
	for i, pt := range parts {
		if pt.contentType != "image/jpeg" {
			t.Errorf("part %d: %q", i, pt.contentType)
		}
		if _, err := jpeg.Decode(bytes.NewReader(pt.body)); err != nil {
			t.Errorf("part %d is not a JPEG: %v", i, err)
		}
	}
	if s := partsOf(t, get("studies/"+u.studyUID+"/series/"+u.seriesUID+"/rendered"), "image/jpeg"); len(s) != 3 {
		t.Errorf("the series rendered: %d parts, want 3", len(s))
	}
}

// TestDICOMwebPicturesRefuseAMaskedKeyAsFramesDo guards that a picture is
// no way around a rule of the stored instance: for a masked key, every
// rendered and thumbnail resource of a series that holds an instance
// archived as received, the instance archived de-identified among them, is
// refused with the status and empty body its frames and its retrieve are
// refused with, and the plain reader is answered each.
func TestDICOMwebPicturesRefuseAMaskedKeyAsFramesDo(t *testing.T) {
	t.Parallel()
	f, a, path, _ := mixedSeries(t)
	sess, err := a.p.CatalogStudy(ctx, path.Patient, path.Study)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := a.p.CatalogSeries(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	held := a.held(t, path)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web := serveWeb(t, f.env)
	series := "studies/" + sess.StudyUID + "/series/" + sc.SeriesUID
	for _, in := range held {
		inst := series + "/instances/" + in.SOPInstanceUID
		frame := web.get(t, http.MethodGet, webPath(inst+"/frames/1"), masked)
		for _, rest := range []string{inst + "/rendered", inst + "/thumbnail", inst + "/frames/1/rendered", inst + "/frames/1/thumbnail"} {
			got := web.get(t, http.MethodGet, webPath(rest), masked)
			if got.status != frame.status || (frame.status != http.StatusOK && !bytes.Equal(got.body, frame.body)) {
				t.Errorf("%s, masked: %d %q; its frame is %d, %d bytes", rest, got.status, clipBody(got.body), frame.status, len(frame.body))
			}
			if plain := web.get(t, http.MethodGet, webPath(rest), f.lab1Reader); plain.status != http.StatusOK {
				t.Errorf("%s, plain reader: %d %q", rest, plain.status, clipBody(plain.body))
			}
		}
		if !in.Profile.IsZero() && frame.status == http.StatusForbidden {
			t.Errorf("the instance archived de-identified: its frame is refused to the masked key")
		}
	}
	for _, level := range []string{series, "studies/" + sess.StudyUID} {
		retrieve := web.get(t, http.MethodGet, webPath(level), masked, "Accept", acceptStored)
		if retrieve.status != http.StatusNotFound {
			t.Fatalf("%s retrieved by the masked key: %d, the test needs it answered as one the tenant does not hold", level, retrieve.status)
		}
		for _, kind := range []string{"/rendered", "/thumbnail"} {
			got := web.get(t, http.MethodGet, webPath(level+kind), masked)
			if got.status != retrieve.status || len(got.body) != 0 {
				t.Errorf("%s, masked: %d %q, want %d with no byte, as its retrieve", level+kind, got.status, clipBody(got.body), retrieve.status)
			}
		}
	}
}

// TestDICOMwebPicturesAreBounded guards the bounds of the work a request
// for pictures makes: a frame list of more frames than one request turns
// into pixels is 413 before the instance is read; a viewport past 8192
// pixels and a quality outside 1 to 100 are 400 (PS3.18 8.3.5.1); a frame
// past the last is 404.
func TestDICOMwebPicturesAreBounded(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	file := corpusFile(t, "CT_small.dcm")
	receiveArchive(t, f, [][]byte{file})
	web := serveWeb(t, f.env)
	inst := instancePath(uidsOfFile(t, file))
	list := make([]string, 257)
	for i := range list {
		list[i] = strconv.Itoa(i + 1)
	}
	for rest, status := range map[string]int{
		inst + "/frames/" + strings.Join(list, ",") + "/rendered": http.StatusRequestEntityTooLarge,
		inst + "/rendered?viewport=8193,10":                       http.StatusBadRequest,
		inst + "/thumbnail?viewport=10,10,0,0,5,5":                http.StatusBadRequest,
		inst + "/rendered?quality=0":                              http.StatusBadRequest,
		inst + "/rendered?window=40,0,linear":                     http.StatusBadRequest,
		inst + "/frames/2/rendered":                               http.StatusNotFound,
	} {
		if a := web.get(t, http.MethodGet, webPath(rest), f.lab1Reader); a.status != status {
			t.Errorf("%s: %d %q, want %d", clipBody([]byte(rest)), a.status, clipBody(a.body), status)
		}
	}
	img := decodedImage(t, web.get(t, http.MethodGet, webPath(inst+"/rendered?viewport=512,512"), f.lab1Reader), "image/jpeg")
	if b := img.Bounds(); b.Dx() != 512 || b.Dy() != 512 {
		t.Errorf("viewport 512,512: %dx%d, want the frame enlarged to 512x512", b.Dx(), b.Dy())
	}
}

// TestDICOMwebPicturesAndDecodedFramesNegotiate guards Accept for the
// resources that make pixels: a rendered frame is image/jpeg by default
// and image/png when asked, by the header or the accept parameter;
// image/gif and a type that is not a picture are 406; several frames are
// a multipart body only, so bare image/jpeg for three is 406; annotation,
// understood and not drawn, is answered with a Warning; HEAD is answered
// with the headers of GET and no body. A JPEG 2000
// lossless frame asked as application/octet-stream in Explicit VR Little
// Endian is answered decoded, its samples those of the native file it was
// made from, also when the request lists another compressed type
// (image/jxl, image/jpx) before it; asked as image/jls, which would mean
// encoding it again, it is 406.
func TestDICOMwebPicturesAndDecodedFramesNegotiate(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	multi := corpusFile(t, "jpeg_3frame_nobot.dcm")
	j2k := corpusFile(t, "MR_small_jp2klossless.dcm")
	receiveArchive(t, f, [][]byte{multi, j2k})
	web := serveWeb(t, f.env)
	get := func(rest string, headers ...string) httpAnswer {
		return web.get(t, http.MethodGet, webPath(rest), f.lab1Reader, headers...)
	}
	m := instancePath(uidsOfFile(t, multi))
	decodedImage(t, get(m+"/frames/1/rendered"), "image/jpeg")
	decodedImage(t, get(m+"/frames/1/rendered", "Accept", "image/png"), "image/png")
	decodedImage(t, get(m+"/frames/1/rendered?accept=image/png"), "image/png")
	for _, accept := range []string{"image/gif", "application/dicom", "text/html"} {
		if a := get(m+"/frames/1/rendered", "Accept", accept); a.status != http.StatusNotAcceptable {
			t.Errorf("rendered as %s: %d %q, want 406", accept, a.status, clipBody(a.body))
		}
	}
	if a := get(m+"/rendered", "Accept", "image/jpeg"); a.status != http.StatusNotAcceptable {
		t.Errorf("three frames as bare image/jpeg: %d %q, want 406", a.status, clipBody(a.body))
	}
	pngs := partsOf(t, get(m+"/frames/3,1/rendered", "Accept", `multipart/related; type="image/png"`), "image/png")
	if len(pngs) != 2 {
		t.Fatalf("frames 3,1 as PNG: %d parts", len(pngs))
	}
	for i, pt := range pngs {
		if _, err := png.Decode(bytes.NewReader(pt.body)); err != nil || pt.contentType != "image/png" {
			t.Errorf("part %d: %q, %v", i, pt.contentType, err)
		}
	}
	annotated := get(m + "/frames/1/rendered?annotation=patient")
	decodedImage(t, annotated, "image/jpeg")
	if plain := get(m + "/frames/1/rendered"); bytes.Equal(annotated.body, plain.body) {
		t.Error("annotation=patient drew the same picture as none: the text is not burned in")
	}
	head := web.get(t, http.MethodHead, webPath(m+"/frames/1/rendered"), f.lab1Reader)
	if head.status != http.StatusOK || head.header.Get("Content-Type") != "image/jpeg" || len(head.body) != 0 {
		t.Errorf("HEAD: %d %q, %d bytes", head.status, head.header.Get("Content-Type"), len(head.body))
	}

	native := corpusFile(t, "MR_small.dcm")
	h, err := header.Read(bytes.NewReader(native), int64(len(native)))
	if err != nil {
		t.Fatal(err)
	}
	table, err := frames.Table(h, bytes.NewReader(native))
	if err != nil || len(table) != 1 {
		t.Fatalf("the native file's frames: %d, %v", len(table), err)
	}
	var samples []byte
	for _, r := range table[0] {
		samples = append(samples, native[r.Offset:r.Offset+r.Length]...)
	}
	j := instancePath(uidsOfFile(t, j2k))
	decoded := partsOf(t, get(j+"/frames/1", "Accept", `multipart/related; type="application/octet-stream"; transfer-syntax=1.2.840.10008.1.2.1`), "application/octet-stream")
	if len(decoded) != 1 {
		t.Fatalf("the decoded frame: %d parts", len(decoded))
	}
	media, params, err := mime.ParseMediaType(decoded[0].contentType)
	if err != nil || media != "application/octet-stream" || params["transfer-syntax"] != "1.2.840.10008.1.2.1" {
		t.Errorf("the decoded frame's Content-Type %q", decoded[0].contentType)
	}
	if !bytes.Equal(decoded[0].body, samples) {
		t.Errorf("the decoded frame is %d bytes and not the native file's %d bytes of samples", len(decoded[0].body), len(samples))
	}
	stored := partsOf(t, get(j+"/frames/1"), "image/jp2")
	if len(stored) != 1 || bytes.Equal(stored[0].body, samples) {
		t.Error("a frame asked with no type is not its stored JPEG 2000 bytes")
	}
	// A lossless frame asked in another compressed type is encoded in that
	// type's lossless syntax: the answer is a JPEG-LS stream (its SOI and
	// SOF55 markers) named by its type and syntax.
	jls := partsOf(t, get(j+"/frames/1", "Accept", `multipart/related; type="image/jls"`), "image/jls")
	if len(jls) != 1 || jls[0].contentType != "image/jls; transfer-syntax=1.2.840.10008.1.2.4.80" || !bytes.HasPrefix(jls[0].body, []byte{0xFF, 0xD8, 0xFF, 0xF7}) {
		t.Errorf("a JPEG 2000 frame asked as JPEG-LS: %d parts, %q", len(jls), clipBody(jls[0].body))
	}
	// A frame asked in a type no coder writes (a video), listed before octet-stream,
	// is answered in the form the client also accepts.
	accept := `multipart/related; type="video/mp4", multipart/related; type="application/octet-stream"; transfer-syntax=1.2.840.10008.1.2.1`
	later := partsOf(t, get(j+"/frames/1", "Accept", accept), "application/octet-stream")
	if len(later) != 1 || !bytes.Equal(later[0].body, samples) {
		t.Error("video/mp4 listed before octet-stream: the frame is not answered decoded")
	}
}

// TestAJPEGExtendedFrameWithAPartialScanHeaderRenders guards a public
// instance whose sequential scan header names a partial spectrum (pydicom's
// JPEG-lossy.dcm, 12-bit JPEG Extended, its scan's Se 0 where ITU-T T.81
// B.2.3 fixes 63 for a sequential frame, which dcmtk's dcmdjpeg decodes
// with a warning): its rendered, thumbnail and frame resources are answered
// 200 as JPEG images, its frame asked for decoded is its 1024 x 256 samples
// of 16 bits, and its frame as stored is still answered. It needs the
// public corpus that NOPACS_PYDICOM_CORPUS names.
func TestAJPEGExtendedFrameWithAPartialScanHeaderRenders(t *testing.T) {
	t.Parallel()
	dirName := os.Getenv(corpusEnv)
	if dirName == "" {
		t.Skip(corpusEnv + " is not set; it names pydicom's corpus, which holds JPEG-lossy.dcm")
	}
	file, err := os.ReadFile(filepath.Join(dirName, "JPEG-lossy.dcm")) // #nosec G304 G703 -- a file of the public corpus the operator names.
	if err != nil {
		t.Fatal(err)
	}
	f := newPlaceFixture(t)
	receiveArchive(t, f, [][]byte{file})
	web := serveWeb(t, f.env)
	u := uidsOfFile(t, file)
	inst := instancePath(u)
	get := func(rest string, headers ...string) httpAnswer {
		return web.get(t, http.MethodGet, webPath(rest), f.lab1Reader, headers...)
	}
	for _, rest := range []string{inst + "/rendered", inst + "/thumbnail", inst + "/frames/1/rendered", "studies/" + u.studyUID + "/thumbnail"} {
		a := get(rest)
		if a.status != http.StatusOK || !bytes.HasPrefix(a.body, []byte{0xff, 0xd8, 0xff}) {
			t.Errorf("%s: %d %q, want 200 and a JPEG image", rest, a.status, clipBody(a.body))
		}
	}
	decoded := partsOf(t, get(inst+"/frames/1", "Accept", `multipart/related; type="application/octet-stream"; transfer-syntax=1.2.840.10008.1.2.1`), "application/octet-stream")
	if len(decoded) != 1 || len(decoded[0].body) != 1024*256*2 {
		t.Errorf("the frame decoded: %d parts, want one of %d bytes", len(decoded), 1024*256*2)
	}
	if stored := partsOf(t, get(inst+"/frames/1"), "image/jpeg"); len(stored) != 1 || len(stored[0].body) == 0 {
		t.Errorf("the frame as stored: %d parts, want 1", len(stored))
	}
}

// spanCheck is the outside check of a frame drawn over its own values:
// pydicom's Modality LUT of the file, put from its lowest value to its
// highest onto 0 to 255 (dcmtk's dcmj2pnm --min-max-window), against the
// picture decoded by Pillow.
const spanCheck = `
import json, sys
import numpy as np
import pydicom
from PIL import Image
from pydicom.pixels import apply_modality_lut

dcm, picture = sys.argv[1], sys.argv[2]
ds = pydicom.dcmread(dcm)
values = apply_modality_lut(ds.pixel_array, ds).astype(np.float64)
low, high = values.min(), values.max()
want = np.round((values - low) / (high - low) * 255)
got = np.asarray(Image.open(picture).convert("L"), dtype=np.float64)
diff = np.abs(got - want)
print(json.dumps({"max": float(diff.max()), "low": float(got.min()), "high": float(got.max()),
                  "levels": int(len(np.unique(got)))}))
`

// TestDICOMwebRenderedFrameWithNoWindowSpansItsValues guards a grayscale
// frame with no window and no VOI LUT, asked for with none (a CT stored in
// 16 bits): it is drawn from its lowest value to its highest, as pydicom's
// Modality LUT and dcmtk's --min-max-window put it, and not over the range
// its stored bits can hold, which leaves it a flat gray square; a window
// the request names is still the one drawn.
func TestDICOMwebRenderedFrameWithNoWindowSpansItsValues(t *testing.T) {
	t.Parallel()
	py := pythonWithPillow(t)
	f := newPlaceFixture(t)
	file := corpusFile(t, "CT_small.dcm")
	receiveArchive(t, f, [][]byte{file})
	web := serveWeb(t, f.env)
	u := uidsOfFile(t, file)
	get := func(query string) httpAnswer {
		return web.get(t, http.MethodGet, webPath(instancePath(u)+"/frames/1/rendered"+query), f.lab1Reader, "Accept", "image/png")
	}
	plain := get("")
	decodedImage(t, plain, "image/png")
	work := t.TempDir()
	dcm, pic := filepath.Join(work, "ct.dcm"), filepath.Join(work, "frame.png")
	if err := os.WriteFile(dcm, file, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pic, plain.body, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(py, "-I", "-c", spanCheck, dcm, pic).CombinedOutput() // #nosec G204 -- the test's own script and files.
	if err != nil {
		t.Fatalf("the outside check: %v %s", err, out)
	}
	var got struct {
		Max, Low, High float64
		Levels         int
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("the outside check's output %q: %v", out, err)
	}
	t.Logf("against pydicom's range of the values: %s", strings.TrimSpace(string(out)))
	// PNG is lossless: only the rounding of a level differs.
	if got.Max > 1 || got.Low != 0 || got.High != 255 || got.Levels < 100 {
		t.Errorf("the frame with no window: %.0f levels off at most, levels %.0f to %.0f, %d distinct; want within 1 of pydicom, 0 to 255, many",
			got.Max, got.Low, got.High, got.Levels)
	}
	if named := get("?window=40,400,linear"); bytes.Equal(named.body, plain.body) {
		t.Error("a window the request names drew the picture drawn without one")
	}
}
