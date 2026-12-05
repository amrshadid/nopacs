// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// SeriesDevice implements tenant.SeriesDevices. The sealed bytes are
// handed back as stored; nothing here opens or logs them.
func (k Sending) SeriesDevice(ctx context.Context, seriesUID string) ([]byte, bool, error) {
	if err := tenant.ValidateSeriesUID(seriesUID); err != nil {
		return nil, false, err
	}
	var sealed []byte
	found := false
	err := k.Host.Read(ctx, "the series' device cannot be read", func(tx SendingTx) error {
		var err error
		found, err = tx.QueryRow(ctx, `SELECT sealed FROM series_devices WHERE series_uid = ?`, []any{seriesUID}, &sealed)
		return err
	})
	if err != nil || !found {
		return nil, false, err
	}
	return sealed, true, nil
}

// KeepSeriesDevice implements tenant.SeriesDevices: the insert does
// nothing when the series has a row, and the read in the same write
// transaction returns whichever is stored, so the first writer's wins, two
// writers at once included.
func (k Sending) KeepSeriesDevice(ctx context.Context, seriesUID string, sealed []byte, at time.Time) ([]byte, error) {
	if err := tenant.ValidateSeriesDevice(seriesUID, sealed); err != nil {
		return nil, err
	}
	if err := master.ValidateTime("time", at); err != nil {
		return nil, err
	}
	var out []byte
	err := k.Host.Write(ctx, "the series' device cannot be kept", func(tx SendingTx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO series_devices (series_uid, sealed, made) VALUES (?, ?, ?)
			ON CONFLICT (series_uid) DO NOTHING`, seriesUID, sealed, k.D.Time(at)); err != nil {
			return err
		}
		_, err := tx.QueryRow(ctx, `SELECT sealed FROM series_devices WHERE series_uid = ?`, []any{seriesUID}, &out)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// dropPurgedDevices removes, in a delete's purge's end, the sealed devices
// of the series it took whole, as dropPurgedIdentities does their studies'
// identities: a series that arrives again keeps the device it then names,
// and nothing read from a file outlives the file.
func dropPurgedDevices(ctx context.Context, tx SendingTx, id string) error {
	_, err := tx.Exec(ctx, `DELETE FROM series_devices WHERE series_uid IN (SELECT series_uid FROM correction_series WHERE correction_id = ?)
		AND NOT EXISTS (SELECT 1 FROM series AS s WHERE s.series_uid = series_devices.series_uid)
		AND NOT EXISTS (SELECT 1 FROM hidden_series AS h WHERE h.series_uid = series_devices.series_uid AND h.correction_id <> ?)`,
		id, id)
	return err
}

// dropGoneDevices removes, in a rebuild's activation, the sealed devices of
// the series the new catalog neither shows nor a correction hides: their
// files were not found on any storage. A series a later rebuild brings back
// has none, since its files hold only what the profile kept, and a pixel
// re-run reads the device its archived header names.
func dropGoneDevices(ctx context.Context, tx SendingTx) error {
	_, err := tx.Exec(ctx, `DELETE FROM series_devices
		WHERE NOT EXISTS (SELECT 1 FROM series AS s WHERE s.series_uid = series_devices.series_uid)
		AND NOT EXISTS (SELECT 1 FROM hidden_series AS h WHERE h.series_uid = series_devices.series_uid)`)
	return err
}
