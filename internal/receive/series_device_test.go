// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// sonoSiteDevice is the device of the public ultrasound the tests send, as
// pydicom reads its header (Manufacturer, Manufacturer's Model Name, Station
// Name).
var sonoSiteDevice = engine.Device{Manufacturer: "SonoSite, Inc.", Model: "Turbo", Station: "Not connected"}

// deviceWords are the device's values as a search of bytes looks for them,
// folded to lower case. The file's private creator, which names its maker
// as "SonoSite Private Data", is not one of them.
var deviceWords = []string{"sonosite, inc", "turbo", "not connected"}

// TestSeriesDeviceIsKeptSealed guards the device a series keeps at
// reception for a pixel re-run: a receiver whose profile removes
// Manufacturer, Manufacturer's Model Name and Station Name archives the
// ultrasound without them, and its series keeps the device the file named
// as received, sealed: the tenant's UID key opens it to the three values,
// the seal opens for no other series, and neither the seal, the tenant's
// database files, the archived objects (file, metadata the DICOMweb
// metadata is served from, manifest) nor the catalog's series row and its
// search values hold any of the values readable; nor does the tenant's
// database files hold the station, the one value its pixel template (which
// names the maker and model itself) does not.
func TestSeriesDeviceIsKeptSealed(t *testing.T) {
	e := newEnv(t, envOptions{deid: &deidOptions{doc: pixelDoc(templateRule())}})
	templates, ok := e.store.(tenant.PixelTemplates)
	if !ok {
		t.Fatal("the store keeps no pixel templates")
	}
	if err := templates.CreatePixelTemplates(e.ctx, []tenant.PixelTemplate{sonoSiteTemplate()}, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	e.sendBytes(corpus(t, "jpeg_3frame_nobot.dcm"), Received)
	r := e.settle(1)[0]
	if !done(r) || r.Counts.FilesArchived != 1 {
		t.Fatalf("reception %s %+v, held %v", r.State, r.Counts, e.held())
	}
	archived := decoded(t, archivedOne(t, e, r))
	for _, tg := range []uint32{0x00080070, 0x00081090, 0x00081010} {
		if v := text(archived, tg); v != "" {
			t.Fatalf("the archived file holds (%04X,%04X) %q: the profile was to remove it", tg>>16, tg&0xFFFF, v)
		}
	}
	seriesUID := text(archived, 0x0020000E)
	sd, ok := e.store.(tenant.SeriesDevices)
	if !ok {
		t.Fatal("the store keeps no series devices")
	}
	sealed, found, err := sd.SeriesDevice(e.ctx, seriesUID)
	if err != nil || !found {
		t.Fatalf("the series' device: kept %v, %v; want it kept at reception", found, err)
	}
	got, err := OpenSeriesDevice(testDeidKeys.UID, seriesUID, sealed)
	if err != nil || got != sonoSiteDevice {
		t.Fatalf("the series' device opens to %+v (%v), want %+v", got, err, sonoSiteDevice)
	}
	if _, err := OpenSeriesDevice(testDeidKeys.UID, seriesUID+".1", sealed); !errors.Is(err, ErrSeriesDeviceSeal) {
		t.Errorf("the seal opened for another series: %v", err)
	}
	if _, err := OpenSeriesDevice(testDeidKeys.Date, seriesUID, sealed); !errors.Is(err, ErrSeriesDeviceSeal) {
		t.Errorf("the seal opened with another key: %v", err)
	}
	if bytes.Contains(bytes.ToLower(tenantFiles(t, e)), []byte("not connected")) {
		t.Error("the tenant's database holds the device's station readable")
	}
	places := map[string][]byte{"the seal": sealed}
	for k, b := range archivedObjects(t, e, r) {
		places["archived object "+k] = b
	}
	page, err := e.store.ListSeries(e.ctx, tenant.SeriesFilter{}, master.Page{Limit: 10})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("the catalog's series: %d, %v", len(page.Items), err)
	}
	places["the catalog's series row"] = fmt.Appendf(nil, "%+v", page.Items[0])
	for where, b := range places {
		low := bytes.ToLower(b)
		for _, w := range deviceWords {
			if bytes.Contains(low, []byte(w)) {
				t.Errorf("%s holds the device's value %q readable", where, w)
			}
		}
	}
}

// TestSeriesDeviceSealIsOneLength guards the seal's length: a device of
// short values and one of the longest values kept seal to the same number
// of bytes, so the length says nothing of the values; a value past the
// longest a template can name, or holding a control character, keeps no
// device.
func TestSeriesDeviceSealIsOneLength(t *testing.T) {
	const uid = "2.25.1"
	long := strings.Repeat("é", tenant.MaxPixelTemplateText/2)
	short, err := SealSeriesDevice(testDeidKeys.UID, uid, engine.Device{Manufacturer: "A"})
	if err != nil {
		t.Fatal(err)
	}
	full, err := SealSeriesDevice(testDeidKeys.UID, uid, engine.Device{Manufacturer: long, Model: long, Station: long})
	if err != nil {
		t.Fatal(err)
	}
	if len(short) != len(full) || len(full) > tenant.MaxSealedSeriesDevice {
		t.Errorf("seals of %d and %d bytes, want one length at most %d", len(short), len(full), tenant.MaxSealedSeriesDevice)
	}
	if d, err := OpenSeriesDevice(testDeidKeys.UID, uid, full); err != nil || d.Station != long {
		t.Errorf("the longest device opens to %d bytes of station (%v)", len(d.Station), err)
	}
	for _, v := range []string{long + "x", "room\x01"} {
		if deviceFits(v) {
			t.Errorf("a value of %d bytes fits a kept device", len(v))
		}
	}
	if _, err := SealSeriesDevice(testDeidKeys.UID, uid, engine.Device{Station: long + "x"}); err == nil {
		t.Error("a device past the longest value was sealed")
	}
}
