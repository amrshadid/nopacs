// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The passes over every series that have ended with every series done
// (tenant.PassMarks), on the passes_ended table: a row a pass, written once
// it ends so, removed when a rebuild's catalog is activated
// (ActivateCatalog).

// PassEnded implements tenant.PassMarks.
func (k Sending) PassEnded(ctx context.Context, pass string) (bool, error) {
	if err := tenant.ValidatePass(pass); err != nil {
		return false, err
	}
	var ended bool
	err := k.Host.Read(ctx, "the passes ended cannot be read", func(tx SendingTx) error {
		var err error
		ended, err = exists(ctx, tx, `SELECT 1 FROM passes_ended WHERE pass = ?`, pass)
		return err
	})
	return ended, err
}

// MarkPassEnded implements tenant.PassMarks.
func (k Sending) MarkPassEnded(ctx context.Context, pass string, now time.Time) error {
	if err := tenant.ValidatePass(pass); err != nil {
		return err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return err
	}
	return k.Host.Write(ctx, "the pass cannot be marked ended", func(tx SendingTx) error {
		_, err := tx.Exec(ctx, `INSERT INTO passes_ended (pass, ended) VALUES (?, ?) ON CONFLICT (pass) DO NOTHING`, pass, k.D.Time(now))
		return err
	})
}

// SidecarsUnrecorded implements tenant.PassMarks: a range of the series'
// unique index of Series Instance UIDs, each probed in series_sidecars by
// its key.
func (k Sending) SidecarsUnrecorded(ctx context.Context, after string, limit int) ([]tenant.CatalogSeries, error) {
	if after != "" {
		if err := tenant.ValidateSeriesUID(after); err != nil {
			return nil, err
		}
	}
	if limit < 1 || limit > tenant.MaxUnrecordedPage {
		return nil, fault.New(fault.Invalid, "a page of series whose metadata digest is lost is 1 to 1000")
	}
	var out []tenant.CatalogSeries
	err := k.Host.Read(ctx, "the series whose metadata digest is lost cannot be read", func(tx SendingTx) error {
		out = nil
		return tx.Query(ctx, sidecarsUnrecordedSQL, []any{after, limit}, func(r Row) error {
			var s tenant.CatalogSeries
			err := r.Scan(&s.PatientLabel, &s.StudyLabel, &s.Label, &s.SeriesUID, &s.Storage)
			out = append(out, s)
			return err
		})
	})
	return out, err
}

// sidecarsUnrecordedSQL lists the series held with a manifest digest and no
// digest of their metadata file kept with it, after a Series Instance UID.
const sidecarsUnrecordedSQL = `SELECT patient_label, study_label, label, series_uid, storage FROM series
	WHERE series_uid > ? AND manifest_sha256 IS NOT NULL AND NOT EXISTS (SELECT 1 FROM series_sidecars AS c
		WHERE c.series_uid = series.series_uid AND c.manifest_sha256 = series.manifest_sha256)
	ORDER BY series_uid LIMIT ?`

// ClearPassesInTx removes every mark of a pass ended, in the transaction
// that makes a new catalog the one in use: its series' metadata may be of
// any form, so each pass runs again whole at the next start.
func ClearPassesInTx(ctx context.Context, tx SendingTx) error {
	_, err := tx.Exec(ctx, `DELETE FROM passes_ended`)
	return err
}
