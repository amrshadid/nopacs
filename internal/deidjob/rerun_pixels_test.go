// SPDX-License-Identifier: Apache-2.0

package deidjob

import (
	"bytes"
	"context"
	"crypto/sha256"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// pixelPython names the interpreter with pydicom that reads a pixel re-run's
// revision back; the outside check is left out when it is unset.
const pixelPython = "NOPACS_PYTHON"

// burnedRegion is where the test places text the first template missed: a
// rectangle of the ultrasound's image (240 by 320) that holds the scan.
var burnedRegion = &v1.PixelRectangle{X: 120, Y: 90, Width: 40, Height: 20}

// fixedTemplates answers every image with the same rectangles, as a tenant
// with one template for the device would.
type fixedTemplates struct{ rects []*v1.PixelRectangle }

// Template implements engine.PixelTemplates.
func (f fixedTemplates) Template(context.Context, engine.TemplateQuery) ([]*v1.PixelRectangle, bool, error) {
	return f.rects, true, nil
}

// pixelRerunProfile is the profile of the pixel re-run tests: the basic
// profile with a pixel rule that fills every image by the tenant's template,
// keeping the device's maker and model (which the basic profile keeps), so
// an archived image can still be matched with a template.
func pixelRerunProfile() *v1.ProfileDocument {
	d := testkit.PixelTemplateProfile()
	var rules []*v1.ProfileRule
	for _, r := range d.GetRules() {
		if r.GetName() != "maker" && r.GetName() != "model" {
			rules = append(rules, r)
		}
	}
	d.Rules = rules
	return d
}

// deidentifyWith de-identifies file by doc under the tenant's keys with the
// templates given, as a receiver of a tenant holding them would archive it.
func deidentifyWith(t *testing.T, file []byte, doc *v1.ProfileDocument, ref tenant.ProfileRef, templates engine.PixelTemplates) []byte {
	t.Helper()
	v, err := profile.New(ref.Name, ref.Version, doc, profile.Shipped())
	if err != nil {
		t.Fatal(err)
	}
	en, err := engine.New(v.Expanded(), tenantKeys, engine.Options{Method: ref.String(), PixelTemplates: templates})
	if err != nil {
		t.Fatal(err)
	}
	tr, err := receive.TryFile(context.Background(), en, file, engine.Reception{}, receive.TrialOptions{Keys: tenantKeys,
		HeaderLimit: header.MaxHeader, PixelLimit: receive.DefaultPixelLimit,
		Check: func(n int64) receive.Checker { return check.New(check.Options{MaxFileBytes: n}) }})
	if err != nil || tr.Hold != nil || tr.Written == nil {
		t.Fatalf("a corpus file is not archived by the profile: %v, %+v", err, tr.Hold)
	}
	return tr.Written
}

// nativeFrames decodes a file's pixels with the DICOM library and returns
// its samples, its size and its transfer syntax.
func nativeFrames(t *testing.T, b []byte) (px []byte, rows, cols, samples int, syntax string) {
	t.Helper()
	df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(b)), filereader.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ds := df.GetDataset()
	syntax = df.FileMetaInfo.TransferSyntaxUID
	if err := ds.DecompressInPlace(); err != nil {
		t.Fatal(err)
	}
	info, err := ds.GetPixelDataInfo()
	if err != nil {
		t.Fatal(err)
	}
	e, _ := ds.Get(tag.New(0x7FE0, 0x0010))
	px, _ = e.Bytes()
	return px, info.Rows, info.Columns, max(info.SamplesPerPixel, 1), syntax
}

// inRect reports whether pixel (x, y) is in r.
func inRect(r *v1.PixelRectangle, x, y int) bool {
	return x >= int(r.GetX()) && x < int(r.GetX()+r.GetWidth()) && y >= int(r.GetY()) && y < int(r.GetY()+r.GetHeight())
}

// TestPixelRerunBlanksWhatANewTemplateCovers guards the pixel re-run: an
// ultrasound archived while the tenant's template for its device filled one
// corner holds the scan in a region the template later also covers; the
// pixel re-run, run after the template changed, gives that image one new
// revision under the version it records, in its own transfer syntax, with
// every sample of the new region zero and every sample outside the
// template's rectangles as archived (read back with the DICOM library and,
// when NOPACS_PYTHON names one, with pydicom); an MR image no template fits
// is not rewritten, and is listed by instance and counted apart from the
// images already blank, so a site sees what no template reached.
func TestPixelRerunBlanksWhatANewTemplateCovers(t *testing.T) {
	f := newFixture(t)
	doc := pixelRerunProfile()
	ref := f.storeVersion("research", doc)
	old := testkit.PixelTemplateRects()[:1]
	us := deidentifyWith(t, corpus(t, testkit.PixelTemplateImage), doc, ref, fixedTemplates{rects: old})
	mr := deidentify(t, corpus(t, "MR_small.dcm"), doc, ref)
	_, _, usUID := uidsOf(t, us)
	_, _, mrUID := uidsOf(t, mr)
	f.archive("stu-us", seriesFiles{label: "us", files: [][]byte{us}, profile: ref}, seriesFiles{label: "mr", files: [][]byte{mr}, profile: ref})

	archived, rows, cols, samples, syntax := nativeFrames(t, us)
	region := burnedRegion
	frame := rows * cols * samples
	// Black as the library fills it, in the image's own color space (a
	// YBR image's black is 0, 128, 128): what the first template left at its
	// rectangle's corner.
	black := archived[(int(old[0].GetY())*cols+int(old[0].GetX()))*samples:][:samples]
	signal := 0
	for i := range len(archived) / frame {
		for y := int(region.GetY()); y < int(region.GetY()+region.GetHeight()); y++ {
			for x := int(region.GetX()); x < int(region.GetX()+region.GetWidth()); x++ {
				for s := range samples {
					if archived[i*frame+(y*cols+x)*samples+s] != black[s] {
						signal++
					}
				}
			}
		}
	}
	if signal == 0 {
		t.Fatal("the region the new template covers holds no signal in the archived image: the test proves nothing")
	}

	tmpl := testkit.SonoSitePixelTemplate()
	tmpl.Rectangles = append(tmpl.Rectangles[:1], tenant.PixelRect{X: region.GetX(), Y: region.GetY(), Width: region.GetWidth(), Height: region.GetHeight()})
	st := f.p.(tenant.PixelTemplates)
	if err := st.CreatePixelTemplates(f.ctx, []tenant.PixelTemplate{tmpl}, f.audit(), nil); err != nil {
		t.Fatal(err)
	}
	rev := &fakeReviser{}
	s := f.start(withReviser(f.config(), rev))
	j := f.createDeid(tenant.DeidRerunPixels, tenant.ProfileRef{}, "stu-us")
	s.Poke("lab")
	j = f.waitJob(s, j.ID, 60*time.Second, ended)
	if j.State != tenant.JobDone || j.Counts.InstancesSent != 1 || j.Counts.InstancesWarned != 1 || j.Counts.InstancesRefused != 0 {
		t.Fatalf("the pixel re-run ended %s with %+v (failures %+v), want done: 1 passed, 1 noted", j.State, j.Counts, f.failures(j.ID))
	}
	if fl := f.failures(j.ID); len(fl) != 1 || fl[mrUID].Detail != detailPixelsNoTemplate || fl[mrUID].Code != tenant.FailureUndecided {
		t.Errorf("failures %+v, want the MR image alone, listed as %s", fl, detailPixelsNoTemplate)
	}
	got := rev.revisions()
	if len(got) != 1 || got[usUID] != 1 || got[mrUID] != 0 {
		t.Fatalf("revisions asked for %v, want the ultrasound once and not the MR image", got)
	}
	r := rev.got[0]
	if !r.Pixels || r.Profile != ref || r.Target.Series != "us" || r.OldSHA256 != archivedSumOf(us) {
		t.Errorf("the revision is %+v (pixels %v, profile %s), want a pixel revision of the archived ultrasound under %s", r.Target, r.Pixels, r.Profile, ref)
	}
	tallies := f.tallies(j.ID)
	if tallies["rerun_pixels|revised"] != 1 || tallies["rerun_pixels|no_template"] != 1 || tallies["rerun_pixels|unchanged"] != 0 {
		t.Errorf("tallies %v, want one revised and one no template", tallies)
	}

	blanked, _, _, _, newSyntax := nativeFrames(t, r.File)
	if newSyntax != syntax || len(blanked) != len(archived) {
		t.Fatalf("the revision is in %s with %d bytes of samples, want %s with %d", newSyntax, len(blanked), syntax, len(archived))
	}
	tmplRects := []*v1.PixelRectangle{old[0], region}
	for i := range len(archived) / frame {
		for y := range rows {
			for x := range cols {
				for s := range samples {
					at := i*frame + (y*cols+x)*samples + s
					switch {
					case inRect(region, x, y) && blanked[at] != black[s]:
						t.Fatalf("frame %d (%d,%d) sample %d in the new region is %d, want the fill %d", i, x, y, s, blanked[at], black[s])
					case !inRect(tmplRects[0], x, y) && !inRect(region, x, y) && blanked[at] != archived[at]:
						t.Fatalf("frame %d (%d,%d) outside the template changed: %d, was %d", i, x, y, blanked[at], archived[at])
					}
				}
			}
		}
	}
	pydicomCheck(t, us, r.File, region)
}

// archivedSumOf is the checksum the catalog holds for an archived file.
func archivedSumOf(b []byte) tenant.SHA256 { return tenant.SHA256(sha256.Sum256(b)) }

// itoa32 writes a rectangle's coordinate for the script's arguments.
func itoa32(n int32) string { return strconv.Itoa(int(n)) }

// pydicomPixelCheck prints OK when the revision's pixels in the region are,
// in every frame, the black the template's first rectangle already holds
// (at its corner, 2,3), the archived region was not all black, and every
// pixel elsewhere but that rectangle equals the archived file's.
const pydicomPixelCheck = `
import sys, numpy, pydicom
a = pydicom.dcmread(sys.argv[1])
b = pydicom.dcmread(sys.argv[2])
x, y, w, h = map(int, sys.argv[3:7])
pa, pb = a.pixel_array, b.pixel_array
if pa.shape != pb.shape or a.file_meta.TransferSyntaxUID != b.file_meta.TransferSyntaxUID:
    print("SHAPE OR SYNTAX DIFFERS", pa.shape, pb.shape); sys.exit(1)
if int(a.get("NumberOfFrames", 1)) == 1:
    pa, pb = pa[None], pb[None]
black = pa[0, 3, 2]
if (pb[:, y:y+h, x:x+w] != black).any():
    print("REGION NOT BLACK", black); sys.exit(1)
if (pa[:, y:y+h, x:x+w] == black).all():
    print("REGION WAS ALREADY BLACK"); sys.exit(1)
keep = numpy.ones(pa.shape[:3], dtype=bool)
keep[:, y:y+h, x:x+w] = False
keep[:, 3:8, 2:12] = False
if (pa[keep] != pb[keep]).any():
    print("PIXELS OUTSIDE CHANGED"); sys.exit(1)
print("OK", b.file_meta.TransferSyntaxUID, pb.shape)
`

// pydicomCheck runs pydicomPixelCheck over the archived file and the
// revision, when pixelPython names an interpreter.
func pydicomCheck(t *testing.T, archived, revised []byte, r *v1.PixelRectangle) {
	t.Helper()
	py := os.Getenv(pixelPython)
	if py == "" {
		testkit.PartLeftOut(t, pixelPython+" is unset: pydicom's reading of the revision is left out")
		return
	}
	dir := t.TempDir()
	a, b := filepath.Join(dir, "archived.dcm"), filepath.Join(dir, "revised.dcm")
	if err := os.WriteFile(a, archived, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, revised, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), py, "-I", "-c", pydicomPixelCheck, a, b, //nolint:gosec // G204: the interpreter is the test runner's own and the script this file's.
		itoa32(r.GetX()), itoa32(r.GetY()), itoa32(r.GetWidth()), itoa32(r.GetHeight()))
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.HasPrefix(out, []byte("OK ")) {
		t.Fatalf("pydicom: %v: %s", err, out)
	}
	t.Logf("pydicom: %s", bytes.TrimSpace(out))
}
