// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// SeriesDefacing implements tenant.SeriesDefacings.
func (k Sending) SeriesDefacing(ctx context.Context, seriesUID string) (*tenant.SeriesDefacing, error) {
	got, err := k.SeriesDefacings(ctx, []string{seriesUID})
	if err != nil {
		return nil, err
	}
	d, ok := got[seriesUID]
	if !ok {
		return nil, nil
	}
	return &d, nil
}

// SeriesDefacings implements tenant.SeriesDefacings.
func (k Sending) SeriesDefacings(ctx context.Context, seriesUIDs []string) (map[string]tenant.SeriesDefacing, error) {
	if len(seriesUIDs) > tenant.MaxDefacingBatch {
		return nil, fault.New(fault.Invalid, "at most 1000 series' defacing are read at once")
	}
	out := make(map[string]tenant.SeriesDefacing, len(seriesUIDs))
	if len(seriesUIDs) == 0 {
		return out, nil
	}
	args := make([]any, len(seriesUIDs))
	for i, u := range seriesUIDs {
		if err := tenant.ValidateSeriesUID(u); err != nil {
			return nil, err
		}
		args[i] = u
	}
	q := `SELECT series_uid, defaced, reason, method, head_overlap, mask_in_view, voxels_changed FROM series_defacing
		WHERE series_uid IN (?` + strings.Repeat(", ?", len(seriesUIDs)-1) + `)`
	err := k.Host.Read(ctx, "the series' defacing cannot be read", func(tx SendingTx) error {
		return tx.Query(ctx, q, args, func(r Row) error {
			var uid string
			var d tenant.SeriesDefacing
			if err := r.Scan(&uid, &d.Defaced, &d.Reason, &d.Method, &d.HeadOverlap, &d.MaskInView, &d.VoxelsChanged); err != nil {
				return err
			}
			out[uid] = d
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// KeepSeriesDefacingInTx writes, in a commit's transaction, what defacing did
// to its series (tenant.SeriesCommit.Defacing), in place of what the series
// had; nothing when the commit carries none.
func (k Sending) KeepSeriesDefacingInTx(ctx context.Context, tx SendingTx, c tenant.SeriesCommit) error {
	d := c.Defacing
	if d == nil {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO series_defacing (series_uid, defaced, reason, method, head_overlap, mask_in_view, voxels_changed, made)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (series_uid) DO UPDATE SET defaced = excluded.defaced, reason = excluded.reason, method = excluded.method,
		head_overlap = excluded.head_overlap, mask_in_view = excluded.mask_in_view, voxels_changed = excluded.voxels_changed, made = excluded.made`,
		c.SeriesUID, k.D.Bool(d.Defaced), d.Reason, d.Method, d.HeadOverlap, d.MaskInView, d.VoxelsChanged, k.D.Time(c.At))
	return err
}

// writeShadowDefacingInTx writes, in a build's transaction, into the shadow
// of prefix p, what defacing did to series s as its metadata keeps it
// (tenant.RebuiltSeries.Defacing), its time the series' latest commit's;
// nothing for a series whose metadata keeps none. Each write of a series in
// part writes it again, the same.
func (k Rebuild) writeShadowDefacingInTx(ctx context.Context, tx SendingTx, p string, s *tenant.RebuiltSeries) error {
	d := s.Defacing
	if d == nil {
		return nil
	}
	// #nosec G202 -- p is the shadow's own prefix, never a caller's text.
	_, err := tx.Exec(ctx, `INSERT INTO `+p+`rebuild_defacing (series_uid, defaced, reason, method, head_overlap, mask_in_view, voxels_changed, made)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (series_uid) DO UPDATE SET defaced = excluded.defaced, reason = excluded.reason, method = excluded.method,
		head_overlap = excluded.head_overlap, mask_in_view = excluded.mask_in_view, voxels_changed = excluded.voxels_changed, made = excluded.made`,
		s.SeriesUID, k.D.Bool(d.Defaced), d.Reason, d.Method, d.HeadOverlap, d.MaskInView, d.VoxelsChanged, k.D.Time(s.Updated))
	return err
}

// keepShadowDefacingInTx writes, in the activation's transaction, the
// defacing the build read from each series' metadata (the shadow of prefix
// sp) over the catalog's record of the series, so a catalog made again from
// the storage alone keeps what was done to each face. A series whose
// metadata kept none keeps the record the catalog in use holds, if any.
func keepShadowDefacingInTx(ctx context.Context, tx SendingTx, sp string) error {
	// #nosec G202 -- sp is the shadow's own prefix, never a caller's text.
	_, err := tx.Exec(ctx, `INSERT INTO series_defacing (series_uid, defaced, reason, method, head_overlap, mask_in_view, voxels_changed, made)
		SELECT series_uid, defaced, reason, method, head_overlap, mask_in_view, voxels_changed, made FROM `+sp+`rebuild_defacing WHERE true
		ON CONFLICT (series_uid) DO UPDATE SET defaced = excluded.defaced, reason = excluded.reason, method = excluded.method,
		head_overlap = excluded.head_overlap, mask_in_view = excluded.mask_in_view, voxels_changed = excluded.voxels_changed, made = excluded.made`)
	return err
}

// ReceptionSeriesDefaced counts, in tx, the series a reception put instances
// in whose catalog record says the face was removed: the number the
// reception's archived step event carries
// (tenant.ReceptionStepReached.SeriesDefaced). A series a correction hid has
// no row in reception_series and is not counted.
func (k Sending) ReceptionSeriesDefaced(ctx context.Context, tx SendingTx, receptionID string) (int64, error) {
	var n int64
	_, err := tx.QueryRow(ctx, `SELECT count(*) FROM reception_series AS r
		JOIN series AS s ON s.id = r.series_id JOIN series_defacing AS d ON d.series_uid = s.series_uid
		WHERE r.reception_id = ? AND r.instances > 0 AND d.defaced = ?`, []any{receptionID, k.D.Bool(true)}, &n)
	return n, err
}

// dropPurgedDefacing removes, in a delete's purge's end, the defacing of the
// series it took whole, as dropPurgedDevices does their devices: a series
// that arrives again is defaced again.
func dropPurgedDefacing(ctx context.Context, tx SendingTx, id string) error {
	_, err := tx.Exec(ctx, `DELETE FROM series_defacing WHERE series_uid IN (SELECT series_uid FROM correction_series WHERE correction_id = ?)
		AND NOT EXISTS (SELECT 1 FROM series AS s WHERE s.series_uid = series_defacing.series_uid)
		AND NOT EXISTS (SELECT 1 FROM hidden_series AS h WHERE h.series_uid = series_defacing.series_uid AND h.correction_id <> ?)`,
		id, id)
	return err
}
