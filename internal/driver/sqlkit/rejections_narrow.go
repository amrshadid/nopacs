// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/label"
	corr "github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// NarrowSeriesDelete implements tenant.Rejections. The series' delete is
// narrowed first, so each undo after it finds its series shown
// (checkInstanceSeriesShown); a refusal of any part, a guard's included,
// rolls the whole step back.
func (k Sending) NarrowSeriesDelete(ctx context.Context, w tenant.SeriesWithdrawal) (tenant.SeriesWithdrawn, error) {
	if err := w.Validate(); err != nil {
		return tenant.SeriesWithdrawn{}, err
	}
	var out tenant.SeriesWithdrawn
	err := k.Host.Write(ctx, "the withdrawal over the series cannot be made", func(tx SendingTx) error {
		out = tenant.SeriesWithdrawn{}
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		s, err := k.correctionIn(ctx, tx, w.Series, k.D.Lock)
		if err != nil {
			return err
		}
		undo := make([]tenant.Correction, len(w.Undo))
		for i, u := range w.Undo {
			if undo[i], err = k.correctionIn(ctx, tx, u.ID, k.D.Lock); err != nil {
				return err
			}
			if err := checkWithdrawable(ctx, tx, undo[i], s); err != nil {
				return err
			}
		}
		narrowed := s.Level == corr.LevelSeries
		// A rebuild's shadow would miss the change: the check UndoDelete
		// makes, made whenever this step changes anything, a step taken
		// again with an undo still to make included.
		changes := narrowed
		for _, c := range undo {
			changes = changes || c.State != corr.StateUndone
		}
		if changes {
			if err := k.checkNoRebuild(ctx, tx); err != nil {
				return err
			}
		}
		if narrowed {
			if err := k.narrowIn(ctx, tx, &s); err != nil {
				return err
			}
			if err := tx.Audited(ctx, w.SeriesAudit, nil); err != nil {
				return err
			}
		}
		for i, u := range w.Undo {
			c := &undo[i]
			if c.State == corr.StateUndone {
				continue
			}
			if err := checkInstanceSeriesShown(ctx, tx, *c, "undone"); err != nil {
				return err
			}
			if err := k.undoDeleteIn(ctx, tx, c, u.ShownLine, w.Reason, "", w.Now); err != nil {
				return err
			}
			if err := tx.Audited(ctx, u.Audit, u.Guard); err != nil {
				return err
			}
		}
		if narrowed {
			if err := k.searchAfterNarrow(ctx, tx, s, w, undo); err != nil {
				return err
			}
		}
		if out.Series, err = k.correctionIn(ctx, tx, s.ID, ""); err != nil {
			return err
		}
		for _, c := range undo {
			cur, err := k.correctionIn(ctx, tx, c.ID, "")
			if err != nil {
				return err
			}
			out.Undone = append(out.Undone, cur)
		}
		return nil
	})
	return out, err
}

// searchAfterNarrow gives the series of the narrowed delete s, when its
// search row was read from the instance s still hides, the row of the
// lowest instance the step showed again, read from its line (undo holds the
// deletes of w.Undo, in order); with no line that can be read, a row with no
// value, as an instance's delete leaves a series whose next file was not
// read (applyDeleteSearch): the hidden file's values are not the series',
// which owes its own when the line was not read.
func (k Sending) searchAfterNarrow(ctx context.Context, tx SendingTx, s tenant.Correction, w tenant.SeriesWithdrawal, undo []tenant.Correction) error {
	var seriesID int64
	found, err := tx.QueryRow(ctx, `SELECT series_id FROM hidden_instances WHERE correction_id = ?`, []any{s.ID}, &seriesID)
	if err != nil || !found {
		return err
	}
	current, held, err := ReadSearch(ctx, tx, seriesID)
	if err != nil || !held || current.Source != s.Target.Instance {
		return err
	}
	var lowest string
	var line tenant.ShownLine
	for i, c := range undo {
		if uid := c.Target.Instance; lowest == "" || uid < lowest {
			lowest, line = uid, w.Undo[i].ShownLine
		}
	}
	row, ok := search.ExtractLine(line.Line, lowest)
	if !ok {
		row = search.Empty()
	}
	if err := WriteSearch(ctx, tx, seriesID, row, search.Replace); err != nil {
		return err
	}
	switch {
	case ok:
		return settleSearch(ctx, tx, seriesID, lowest)
	case line.Unread:
		return k.oweSearch(ctx, tx, seriesID, w.Now)
	}
	return nil
}

// checkWithdrawable refuses, as a precondition, a delete c a withdrawal
// over the series s's delete hides may not undo: one that is not a
// rejection's delete of one instance, committed or undone already, or whose
// series s does not hide (s not narrowed yet). s itself must be a
// rejection's committed delete of one instance's series, or that delete
// narrowed already.
func checkWithdrawable(ctx context.Context, tx SendingTx, c, s tenant.Correction) error {
	switch {
	case s.Kind != corr.KindDelete || s.State != corr.StateCommitted || s.RejectionID == "" || s.Target.Instance == "" ||
		(s.Level != corr.LevelSeries && s.Level != corr.LevelInstance):
		return tenant.Precondition("the series' delete is not a rejection's standing delete of the series' last instance")
	case c.Kind != corr.KindDelete || c.Level != corr.LevelInstance || c.RejectionID == "":
		return tenant.Precondition("a delete withdrawn over a series is a rejection's delete of one instance")
	case c.State == corr.StateUndone:
		return nil
	case c.State != corr.StateCommitted:
		return tenant.Precondition("a delete withdrawn over a series is committed; it is " + string(c.State))
	case s.Level != corr.LevelSeries:
		same, err := exists(ctx, tx, `SELECT 1 FROM correction_series AS a JOIN correction_series AS b ON b.series_uid = a.series_uid
			WHERE a.correction_id = ? AND b.correction_id = ?`, c.ID, s.ID)
		if err != nil || same {
			return err
		}
		return tenant.Precondition("a delete withdrawn over a series is of an instance of that series")
	}
	hider, _, err := instanceSeriesHidden(ctx, tx, c)
	if err != nil {
		return err
	}
	if hider != s.ID {
		return tenant.Precondition("the series of a delete withdrawn is not hidden by the series' delete named")
	}
	return nil
}

// narrowIn makes the rejection's delete of a series' last instance, s, a
// delete of that instance alone (IHE RAD TF-2 4.66.4.1.3: a rejection hides
// the instances it names, no more): every row it hid but the instance and
// the instance's search rows is shown again, the series' counts made again
// from the instances it shows (none until an undo beside this one shows
// one), and the delete's row, owned objects and what names its data are
// those of an instance's delete, its records to be written again. The
// running totals move by the patient, studies and series shown; the
// instance and its bytes stay hidden.
func (k Sending) narrowIn(ctx context.Context, tx SendingTx, s *tenant.Correction) error {
	id := s.ID
	var n int64
	var uid, key string
	var seriesID, size int64
	var received, archived []byte
	var path label.Path
	if _, err := tx.QueryRow(ctx, `SELECT count(*) FROM hidden_instances WHERE correction_id = ?`, []any{id}, &n); err != nil {
		return err
	}
	found, err := tx.QueryRow(ctx, `SELECT h.sop_instance_uid, h.series_id, h.storage_key, h.size, h.sha256, h.archived_sha256,
		cs.patient_label, cs.study_label, cs.series_label FROM hidden_instances AS h JOIN correction_series AS cs
		ON cs.correction_id = h.correction_id WHERE h.correction_id = ?`, []any{id}, &uid, &seriesID, &key, &size, &received, &archived,
		&path.Patient, &path.Study, &path.Series)
	if err != nil {
		return err
	}
	if !found || n != 1 || uid != s.Target.Instance {
		return tenant.Precondition("the series' delete hides more than its own instance; it cannot be narrowed")
	}
	seriesList, err := hiddenIDs(ctx, tx, id, "series")
	if err != nil {
		return err
	}
	if len(seriesList) != 1 || seriesList[0] != seriesID {
		return tenant.Precondition("the series' delete hides no single series; it cannot be narrowed")
	}
	// The instances beside it keep the series' id in their own hidden rows:
	// a series shown again under another id would leave them pointing at
	// another row.
	taken, err := exists(ctx, tx, `SELECT 1 FROM series WHERE id = ?`, seriesID)
	if err != nil {
		return err
	}
	if taken {
		return tenant.Precondition("the catalog has taken the hidden series' row since; it cannot be shown again")
	}
	if err := checkFree(ctx, tx, id); err != nil {
		return err
	}
	patients, err := hiddenIDs(ctx, tx, id, "patients")
	if err != nil {
		return err
	}
	for _, p := range patients {
		if _, err := k.restoreParent(ctx, tx, id, "patients", p, [][2]string{{"studies", "patient_id"}, {"patient_topics", "patient_id"}}); err != nil {
			return err
		}
	}
	studies, err := hiddenIDs(ctx, tx, id, "studies")
	if err != nil {
		return err
	}
	for _, st := range studies {
		if _, err := k.restoreParent(ctx, tx, id, "studies", st, [][2]string{{"series", "study_id"},
			{"study_modalities", "study_id"}, {"study_topics", "study_id"}}); err != nil {
			return err
		}
	}
	if _, err := k.restoreParent(ctx, tx, id, "series", seriesID, nil); err != nil {
		return err
	}
	shown := append(append([]string{"study_modalities", "reception_series"}, seriesSearchTables()...), TopicTables()...)
	for _, table := range shown {
		list, _, err := k.columnList(ctx, tx, table)
		if err != nil {
			return err
		}
		// #nosec G202 -- table and the columns the database lists are constants; values are parameters.
		if _, err := tx.Exec(ctx, `INSERT INTO `+table+` (`+list+`) SELECT `+list+` FROM hidden_`+table+` WHERE correction_id = ?`,
			id); err != nil {
			return err
		}
	}
	// The reception's count of the series leaves out the instance still
	// hidden, as hideInstance leaves it out.
	if _, err := tx.Exec(ctx, `UPDATE reception_series SET instances = instances - 1, bytes = bytes - ? WHERE series_id = ?
		AND reception_id = (SELECT reception_id FROM hidden_instances WHERE correction_id = ?)`, size, seriesID, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM reception_series WHERE series_id = ? AND instances = 0`, seriesID); err != nil {
		return err
	}
	if err := k.recountShown(ctx, tx, id, true); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE catalog_totals SET patients = patients + ?, studies = studies + ?, series = series + 1`,
		len(patients), len(studies)); err != nil {
		return err
	}
	for _, table := range append([]string{"series", "studies", "patients", "study_modalities", "reception_series"}, seriesSearchTables()...) {
		// #nosec G202 -- table is a constant.
		if _, err := tx.Exec(ctx, `DELETE FROM hidden_`+table+` WHERE correction_id = ?`, id); err != nil {
			return err
		}
	}
	if err := dropTopicsKeptBy(ctx, tx, id); err != nil {
		return err
	}
	// The series' metadata and manifest are the series' own again: an
	// instance's purge rewrites them, it removes neither.
	if _, err := tx.Exec(ctx, `DELETE FROM correction_keys WHERE correction_id = ? AND ord IN (?, ?)`, id, tenant.TargetMetadata,
		tenant.TargetManifest); err != nil {
		return err
	}
	// A re-send of the series' other instances is no longer this delete's:
	// each withdrawn is shown, each still rejected has its own delete.
	if _, err := tx.Exec(ctx, `DELETE FROM deleted_targets WHERE correction_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO deleted_targets (kind, value, correction_id) VALUES ('instance', ?, ?) ON CONFLICT DO NOTHING`,
		uid, id); err != nil {
		return err
	}
	ikey, err := instanceKey(key, path, uid)
	if err != nil {
		return err
	}
	sum := archived
	if len(sum) != 32 {
		sum = received
	}
	// records_state '' says its records were not written in this form yet:
	// the next start writes them again (PendingCorrections) if the caller's
	// write after this step does not.
	if _, err := tx.Exec(ctx, `UPDATE corrections SET level = ?, records_state = '', patients = 0, studies = 0, series = 0, instances = 1,
		bytes = ?, instance_key = ?, instance_size = ?, old_sha256 = ? WHERE id = ?`, corr.LevelInstance, size, ikey, size, sum,
		id); err != nil {
		return err
	}
	// No event of its own: the series shown again is told by the events of
	// the undos the step makes with it, each of an instance shown.
	*s, err = k.correctionIn(ctx, tx, id, "")
	return err
}
