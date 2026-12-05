// SPDX-License-Identifier: Apache-2.0

package deidjob

import (
	"bytes"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// receivedDeviceOf reads the device a file names as received, as a
// reception keeps it for its series.
func receivedDeviceOf(t *testing.T, file []byte) engine.Device {
	t.Helper()
	h, err := header.ReadWithin(bytes.NewReader(file), int64(len(file)), header.MaxHeader)
	if err != nil {
		t.Fatal(err)
	}
	var d engine.Device
	d.Manufacturer, _ = h.Lookup(naming.Tag(0x00080070))
	d.Model, _ = h.Lookup(naming.Tag(0x00081090))
	d.Station, _ = h.Lookup(naming.Tag(0x00081010))
	if d.Manufacturer == "" || d.Model == "" {
		t.Fatalf("the corpus file names no device: %+v", d)
	}
	return d
}

// TestPixelRerunMatchesByTheKeptDevice guards the pixel re-run of a series
// whose profile removed Manufacturer and Manufacturer's Model Name (and the
// basic profile Station Name): the archived header names no device, but
// the series keeps, sealed, the one its file named as received, and the
// re-run matches the tenant's template for that device by it, giving the
// image one new revision; a series of the same files that keeps no device
// (archived before devices were kept) is matched by its header, fits no
// template, and is listed as pixels_no_template.
func TestPixelRerunMatchesByTheKeptDevice(t *testing.T) {
	f := newFixture(t)
	doc := testkit.PixelTemplateProfile()
	ref := f.storeVersion("research", doc)
	received := corpus(t, testkit.PixelTemplateImage)
	us := deidentifyWith(t, received, doc, ref, fixedTemplates{rects: testkit.PixelTemplateRects()[:1]})
	h, err := header.ReadWithin(bytes.NewReader(us), int64(len(us)), header.MaxHeader)
	if err != nil {
		t.Fatal(err)
	}
	for _, tg := range []naming.Tag{0x00080070, 0x00081090, 0x00081010} {
		if v, ok := h.Lookup(tg); ok && v != "" {
			t.Fatalf("the archived file names %08X %q: the profile was to remove it", uint32(tg), v)
		}
	}
	_, seriesUID, usUID := uidsOf(t, us)
	f.archive("stu-us", seriesFiles{label: "us", files: [][]byte{us}, profile: ref})
	sealed, err := receive.SealSeriesDevice(tenantKeys.UID, seriesUID, receivedDeviceOf(t, received))
	if err != nil {
		t.Fatal(err)
	}
	sd, ok := f.p.(tenant.SeriesDevices)
	if !ok {
		t.Fatal("the store keeps no series devices")
	}
	if _, err := sd.KeepSeriesDevice(f.ctx, seriesUID, sealed, f.clock.Now()); err != nil {
		t.Fatal(err)
	}
	tmpl := testkit.SonoSitePixelTemplate()
	tmpl.Rectangles = append(tmpl.Rectangles[:1], tenant.PixelRect{X: burnedRegion.GetX(), Y: burnedRegion.GetY(),
		Width: burnedRegion.GetWidth(), Height: burnedRegion.GetHeight()})
	if err := f.p.(tenant.PixelTemplates).CreatePixelTemplates(f.ctx, []tenant.PixelTemplate{tmpl}, f.audit(), nil); err != nil {
		t.Fatal(err)
	}
	rev := &fakeReviser{}
	s := f.start(withReviser(f.config(), rev))
	j := f.createDeid(tenant.DeidRerunPixels, tenant.ProfileRef{}, "stu-us")
	s.Poke("lab")
	j = f.waitJob(s, j.ID, 60*time.Second, ended)
	if j.State != tenant.JobDone || j.Counts.InstancesSent != 1 || j.Counts.InstancesWarned != 0 {
		t.Fatalf("the pixel re-run ended %s with %+v (failures %+v, tallies %v), want the image revised by its kept device's template",
			j.State, j.Counts, f.failures(j.ID), f.tallies(j.ID))
	}
	if got := rev.revisions(); len(got) != 1 || got[usUID] != 1 {
		t.Fatalf("revisions asked for %v, want the ultrasound once", got)
	}
	if tallies := f.tallies(j.ID); tallies["rerun_pixels|revised"] != 1 || tallies["rerun_pixels|no_template"] != 0 {
		t.Errorf("tallies %v, want one revised and none without a template", tallies)
	}
	blanked, _, cols, samples, _ := nativeFrames(t, rev.got[0].File)
	at := (int(burnedRegion.GetY())*cols + int(burnedRegion.GetX())) * samples
	corner := (3*cols + 2) * samples
	if !bytes.Equal(blanked[at:at+samples], blanked[corner:corner+samples]) {
		t.Errorf("the new region's corner is %v, want the fill %v", blanked[at:at+samples], blanked[corner:corner+samples])
	}

	// A series that keeps no device is matched by its archived header.
	g := newFixture(t)
	ref = g.storeVersion("research", doc)
	g.archive("stu-us", seriesFiles{label: "us", files: [][]byte{us}, profile: ref})
	if err := g.p.(tenant.PixelTemplates).CreatePixelTemplates(g.ctx, []tenant.PixelTemplate{tmpl}, g.audit(), nil); err != nil {
		t.Fatal(err)
	}
	s = g.start(withReviser(g.config(), &fakeReviser{}))
	j = g.createDeid(tenant.DeidRerunPixels, tenant.ProfileRef{}, "stu-us")
	s.Poke("lab")
	j = g.waitJob(s, j.ID, 60*time.Second, ended)
	if fl := g.failures(j.ID); j.State != tenant.JobDone || len(fl) != 1 || fl[usUID].Detail != detailPixelsNoTemplate {
		t.Errorf("with no kept device the re-run ended %s with failures %+v, want the image listed as %s", j.State, fl, detailPixelsNoTemplate)
	}
}
