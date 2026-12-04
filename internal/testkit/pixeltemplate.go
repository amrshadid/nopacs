// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"bytes"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// PixelTemplateImage is the public ultrasound cine (SonoSite Turbo, 240 rows
// by 320 columns, three frames) the pixel template tests send: its header
// names its device, and without a template for it a profile whose pixel rule
// fills by template holds it as at risk of burned-in text (PS3.15 E.3.2).
const PixelTemplateImage = "jpeg_3frame_nobot.dcm"

// PixelTemplateRects are the rectangles the tests' template fills.
func PixelTemplateRects() []*v1.PixelRectangle {
	return []*v1.PixelRectangle{
		{X: 2, Y: 3, Width: 10, Height: 5},
		{X: 1, Y: 2, Width: 6, Height: 4, FromRight: true, FromBottom: true},
	}
}

// PixelTemplateProfile is PS3.15 Annex E's basic profile with the removals
// the public files need to pass its check after, and a pixel rule that fills
// every image by the tenant's template for its device.
func PixelTemplateProfile() *v1.ProfileDocument {
	remove := &v1.ProfileAction{Kind: &v1.ProfileAction_Remove{Remove: &v1.RemoveAction{}}}
	kw := func(k string) *v1.ProfileSelector {
		return &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: k}}
	}
	return &v1.ProfileDocument{Bases: []string{profile.AnnexE("basic")}, Rules: []*v1.ProfileRule{
		{Name: "content-label", Selector: kw("ContentLabel"), Action: remove},
		{Name: "series-options", Selector: kw("ScanOptions"), Action: remove},
		{Name: "maker", Selector: kw("Manufacturer"), Action: remove},
		{Name: "model", Selector: kw("ManufacturerModelName"), Action: remove},
	}, PixelRules: []*v1.PixelRule{
		{Name: "by-device", Action: &v1.PixelRule_RedactByTemplate{RedactByTemplate: &v1.RedactByTemplate{}}},
	}}
}

// SonoSitePixelTemplate is the tenant's template for PixelTemplateImage, its
// manufacturer and model written in another case than the file's, filling
// PixelTemplateRects.
func SonoSitePixelTemplate() tenant.PixelTemplate {
	t := tenant.PixelTemplate{Manufacturer: "sonosite, INC.", Model: "TURBO", Rows: 240, Columns: 320}
	for _, r := range PixelTemplateRects() {
		t.Rectangles = append(t.Rectangles, tenant.PixelRect{X: r.GetX(), Y: r.GetY(), Width: r.GetWidth(), Height: r.GetHeight(),
			FromRight: r.GetFromRight(), FromBottom: r.GetFromBottom()})
	}
	return t
}

// decodedPixels decodes file with the DICOM library, native, and returns its
// data set.
func decodedPixels(t testing.TB, file []byte) *dataset.Dataset {
	t.Helper()
	df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(file)), filereader.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ds := df.GetDataset()
	if err := ds.DecompressInPlace(); err != nil {
		t.Fatal(err)
	}
	return ds
}

// FilledByTemplate reports whether written is original cleaned by a pixel
// template, as a reception writes it: Burned In Annotation (0028,0301) NO,
// which only a pixel rule that cleaned the image records, and pixel data that
// is not original's (PS3.15 E.3.2).
func FilledByTemplate(t testing.TB, original, written []byte) bool {
	t.Helper()
	before, after := decodedPixels(t, original), decodedPixels(t, written)
	e, ok := after.Get(tag.New(0x0028, 0x0301))
	if !ok {
		return false
	}
	b, _ := e.Bytes()
	if strings.TrimRight(string(b), " \x00") != "NO" {
		return false
	}
	pixels := func(ds *dataset.Dataset) []byte {
		e, _ := ds.Get(tag.New(0x7FE0, 0x0010))
		b, _ := e.Bytes()
		return b
	}
	return len(pixels(after)) > 0 && !bytes.Equal(pixels(before), pixels(after))
}
