// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"strconv"
	"time"
)

// MaxSealedSeriesDevice bounds a sealed series device: three values of at
// most MaxPixelTemplateText bytes each, sealed. A device whose seal would be
// longer is not kept, and a pixel re-run of its series reads the device the
// archived header names.
const MaxSealedSeriesDevice = 2048

// SeriesDevices keeps, for each series a receiver de-identified, the device
// its files named as received: Manufacturer (0008,0070), Manufacturer's
// Model Name (0008,1090) and Station Name (0008,1010), the values a pixel
// template is matched on, read before the profile ran. A pixel re-run reads
// it to pick the template of an image whose profile removed those
// elements, which the archived header no longer names.
//
// The values can name a site (a station is often a room or a hospital's
// own name), and the profile may have removed them for that reason, so
// each row is sealed by the caller with a key of the tenant's: the store
// never holds one readable, and no answer of the API, search row, metadata
// file, event or log carries it. A row is written once and never replaced;
// a delete's purge removes a series' row with it, and a rebuild's
// activation the row of a series the new catalog neither shows nor hides. A
// rebuild cannot make a row again: the files on the storage hold only what
// the profile kept.
type SeriesDevices interface {
	// SeriesDevice answers the sealed device of the series of archived
	// Series Instance UID seriesUID, and false when none is kept.
	SeriesDevice(ctx context.Context, seriesUID string) ([]byte, bool, error)
	// KeepSeriesDevice keeps sealed as the series' device unless one is
	// kept, and answers the one kept, so the first writer's wins.
	KeepSeriesDevice(ctx context.Context, seriesUID string, sealed []byte, at time.Time) ([]byte, error)
}

// ValidateSeriesDevice returns an Invalid error unless seriesUID is a UID
// and sealed is 1 to MaxSealedSeriesDevice bytes.
func ValidateSeriesDevice(seriesUID string, sealed []byte) error {
	if err := ValidateSeriesUID(seriesUID); err != nil {
		return err
	}
	if len(sealed) == 0 || len(sealed) > MaxSealedSeriesDevice {
		return invalid("a sealed series device is 1 to " + strconv.Itoa(MaxSealedSeriesDevice) + " bytes")
	}
	return nil
}
