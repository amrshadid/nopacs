// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// How a delete hides the catalog's rows and an undo shows them again: each
// row moved whole between its catalog table and the hidden_ table of the
// same columns, which keeps the correction's id. Every column of the
// catalog table is copied, by the names the database lists for it, so a
// column a later migration adds to both moves with the rest.

// columnList returns the columns of a catalog table, comma separated.
func (k Sending) columnList(ctx context.Context, tx SendingTx, table string) (string, []string, error) {
	cols, err := k.Shadow.Columns(ctx, tx, table)
	if err != nil {
		return "", nil, err
	}
	return strings.Join(cols, ", "), cols, nil
}

// hideRows moves the rows of table that where selects into its hidden_
// table under the correction id, and returns how many it moved. table
// and where are constants of this file.
func (k Sending) hideRows(ctx context.Context, tx SendingTx, id, table, where string, args ...any) (int64, error) {
	list, _, err := k.columnList(ctx, tx, table)
	if err != nil {
		return 0, err
	}
	// #nosec G202 -- table, the columns the database lists and where are constants; values are parameters.
	if _, err := tx.Exec(ctx, `INSERT INTO hidden_`+table+` (correction_id, `+list+`) SELECT ?, `+list+` FROM `+table+
		` WHERE `+where, append([]any{id}, args...)...); err != nil {
		return 0, err
	}
	return tx.Exec(ctx, `DELETE FROM `+table+` WHERE `+where, args...) // #nosec G202 -- as above.
}

// ownInstances records, as objects the correction owns, the object of each
// instance of r's series as the catalog holds it now, under the series'
// labels now: one statement, whatever the number of instances.
func ownInstances(ctx context.Context, tx SendingTx, id string, r targetRows) error {
	scope, arg := r.seriesScope()
	return countOwned(ctx, tx, id, func() error {
		// #nosec G202 -- the scope is a constant of resolveTarget; values are parameters.
		_, err := tx.Exec(ctx, `INSERT INTO correction_keys (correction_id, ord, storage, patient_label, study_label, series_label,
			sop_instance_uid, storage_key, size, sha256, outcome)
			SELECT ?, 1, s.storage, s.patient_label, s.study_label, s.label, i.sop_instance_uid, i.storage_key, i.size,
				coalesce(i.archived_sha256, i.sha256), ''
			FROM instances AS i JOIN series AS s ON s.id = i.series_id WHERE i.series_id IN `+scope+` ON CONFLICT DO NOTHING`, id, arg)
		return err
	})
}

// ownSnapshots records, as objects the correction owns, each series'
// metadata and manifest under its labels now, with the SHA-256 the caller
// read of them before the publish; one the caller did not read (or that
// was not there) is not the correction's to remove.
func ownSnapshots(ctx context.Context, tx SendingTx, id string, r targetRows, snapshots map[string]tenant.SeriesSnapshot) error {
	for _, s := range r.seriesList {
		snap := snapshots[s.seriesUID]
		for _, x := range []struct {
			ord  int
			sum  tenant.SHA256
			size int64
		}{{tenant.TargetMetadata, snap.Metadata, snap.MetadataSize}, {tenant.TargetManifest, snap.Manifest, snap.ManifestSize}} {
			if x.sum.IsZero() {
				continue
			}
			if _, err := tx.Exec(ctx, `INSERT INTO correction_keys (correction_id, ord, storage, patient_label, study_label, series_label,
				sop_instance_uid, storage_key, size, sha256, outcome) VALUES (?, ?, ?, ?, ?, ?, '', '', ?, ?, '') ON CONFLICT DO NOTHING`,
				id, x.ord, s.storage, s.path.Patient, s.path.Study, s.path.Series, x.size, x.sum[:]); err != nil {
				return err
			}
		}
	}
	return nil
}

// hideTarget moves what a delete of r hides out of the catalog, and moves
// the running totals of what stays; the objects it owns are fixed first.
func (k Sending) hideTarget(ctx context.Context, tx SendingTx, id string, r targetRows, snapshots map[string]tenant.SeriesSnapshot) error {
	if r.instance != nil {
		return k.hideInstance(ctx, tx, id, r)
	}
	if err := ownInstances(ctx, tx, id, r); err != nil {
		return err
	}
	if err := ownSnapshots(ctx, tx, id, r, snapshots); err != nil {
		return err
	}
	scope, arg := r.seriesScope()
	in := `series_id IN ` + scope
	instances, err := k.hideRows(ctx, tx, id, "instances", in, arg)
	if err != nil {
		return err
	}
	if err := markPackagesGoneHidden(ctx, tx, id); err != nil {
		return err
	}
	if _, err := k.hideRows(ctx, tx, id, "reception_series", in, arg); err != nil {
		return err
	}
	// The series' search rows leave with them, and the values the series
	// owes: a search never finds what a delete hid, and an undo puts them
	// back.
	for _, t := range seriesSearchTables() {
		if _, err := k.hideRows(ctx, tx, id, t, in, arg); err != nil {
			return err
		}
	}
	if err := k.hideInstanceSearch(ctx, tx, id, in, arg); err != nil {
		return err
	}
	// The topics of each row hidden go with it, and come back with it.
	if err := k.hideTopicRows(ctx, tx, id, tenant.TopicSeries, in, arg); err != nil {
		return err
	}
	if _, err := k.hideRows(ctx, tx, id, "series", `id IN `+scope, arg); err != nil {
		return err
	}
	for _, s := range r.studiesGone {
		if _, err := k.hideRows(ctx, tx, id, "study_modalities", `study_id = ?`, s); err != nil {
			return err
		}
		if err := k.hideTopicRows(ctx, tx, id, tenant.TopicStudy, `study_id = ?`, s); err != nil {
			return err
		}
		if _, err := k.hideRows(ctx, tx, id, "studies", `id = ?`, s); err != nil {
			return err
		}
	}
	patients := int64(0)
	if r.patientGone {
		if err := k.hideTopicRows(ctx, tx, id, tenant.TopicPatient, `patient_id = ?`, r.patientID); err != nil {
			return err
		}
		if patients, err = k.hideRows(ctx, tx, id, "patients", `id = ?`, r.patientID); err != nil {
			return err
		}
	}
	if err := k.recountAfter(ctx, tx, r); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE catalog_totals SET patients = patients - ?, studies = studies - ?, series = series - ?,
		instances = instances - ?`, patients, len(r.studiesGone), len(r.seriesList), instances); err != nil {
		return err
	}
	for storage, bytes := range bytesByStorage(r) {
		if err := moveStorageBytes(ctx, tx, storage, -bytes); err != nil {
			return err
		}
	}
	return nil
}

// bytesByStorage sums r's series' bytes by storage.
func bytesByStorage(r targetRows) map[string]int64 {
	out := map[string]int64{}
	for _, s := range r.seriesList {
		out[s.storage] += s.bytes
	}
	return out
}

// moveStorageBytes adds delta to a storage's running total, which a
// storage holding nothing does not have.
func moveStorageBytes(ctx context.Context, tx SendingTx, storage string, delta int64) error {
	if delta == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO storage_totals (storage, bytes) VALUES (?, ?) ON CONFLICT (storage)
		DO UPDATE SET bytes = storage_totals.bytes + excluded.bytes`, storage, max(delta, 0)); err != nil {
		return err
	}
	if delta < 0 {
		if _, err := tx.Exec(ctx, `UPDATE storage_totals SET bytes = bytes + ? WHERE storage = ?`, delta, storage); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `DELETE FROM storage_totals WHERE storage = ? AND bytes = 0`, storage)
	return err
}

// hideInstance hides one instance of a series that stays.
func (k Sending) hideInstance(ctx context.Context, tx SendingTx, id string, r targetRows) error {
	in := r.instance
	s := r.seriesList[0]
	owned, err := tx.Exec(ctx, `INSERT INTO correction_keys (correction_id, ord, storage, patient_label, study_label, series_label,
		sop_instance_uid, storage_key, size, sha256, outcome) VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?, ?, '') ON CONFLICT DO NOTHING`,
		id, s.storage, s.path.Patient, s.path.Study, s.path.Series, in.uid, in.raw, in.size, in.archived[:])
	if err != nil {
		return err
	}
	if err := movePurgeTotals(ctx, tx, owned, owned*in.size); err != nil {
		return err
	}
	n, err := k.hideRows(ctx, tx, id, "instances", `series_id = ? AND sop_instance_uid = ?`, in.seriesID, in.uid)
	if err != nil {
		return err
	}
	if n != 1 {
		return fault.New(fault.Internal, "the instance a delete names is not held")
	}
	if err := markPackagesGoneHidden(ctx, tx, id); err != nil {
		return err
	}
	if err := k.hideInstanceSearch(ctx, tx, id, `series_id = ? AND sop_instance_uid = ?`, in.seriesID, in.uid); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE reception_series SET instances = instances - 1, bytes = bytes - ? WHERE reception_id = ?
		AND series_id = ?`, in.size, in.receptionID, in.seriesID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM reception_series WHERE reception_id = ? AND series_id = ? AND instances = 0`,
		in.receptionID, in.seriesID); err != nil {
		return err
	}
	if err := k.recountAfter(ctx, tx, r); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE catalog_totals SET instances = instances - 1`); err != nil {
		return err
	}
	return moveStorageBytes(ctx, tx, r.seriesList[0].storage, -in.size)
}

// hideInstanceSearch moves the instance search rows of the instances where
// selects (a condition on the instance search table's columns, a constant of
// this file) into the hidden tables under the correction id: a search never
// finds an instance a delete hid, and an undo puts its row back. The values
// tables go first, since they are reached through the rows' ids.
func (k Sending) hideInstanceSearch(ctx context.Context, tx SendingTx, id, where string, args ...any) error {
	for _, t := range search.InstanceTables() {
		if _, err := k.hideRows(ctx, tx, id, t, search.InstanceScope(t, where), args...); err != nil {
			return err
		}
	}
	return nil
}

// recountAfter gives the series of an instance delete, and the studies and
// patient of r that stay, their counts from the rows beneath them.
func (k Sending) recountAfter(ctx context.Context, tx SendingTx, r targetRows) error {
	if r.instance != nil {
		if err := recountSeries(ctx, tx, r.instance.seriesID); err != nil {
			return err
		}
	}
	gone := map[int64]bool{}
	for _, s := range r.studiesGone {
		gone[s] = true
	}
	seen := map[int64]bool{}
	for _, s := range r.seriesList {
		if gone[s.studyID] || seen[s.studyID] {
			continue
		}
		seen[s.studyID] = true
		if err := recountStudy(ctx, tx, s.studyID); err != nil {
			return err
		}
	}
	if r.patientGone {
		return nil
	}
	return recountPatient(ctx, tx, r.patientID)
}

// recountSeries gives a series its counts from its instances, and whether it
// was archived as received (as_received): a delete of the last instance
// archived as received, a replace by a de-identified revision and an edit
// that gives an instance its profile version each change the answer, which
// no later read then works out from the instances.
func recountSeries(ctx context.Context, tx SendingTx, id int64) error {
	_, err := tx.Exec(ctx, `UPDATE series SET instances = (SELECT count(*) FROM instances WHERE series_id = ?),
		bytes = (SELECT coalesce(sum(size), 0) FROM instances WHERE series_id = ?),
		as_received = EXISTS (SELECT 1 FROM instances WHERE series_id = ? AND profile_version_id IS NULL) WHERE id = ?`, id, id, id, id)
	return err
}

// recountStudy gives a study its counts, times, modalities and whether
// it was archived as received from its series (their as_received, which the
// caller has made right first), as a rebuild derives them from the rows
// beneath (its first series' creation, its last series' update), so a catalog
// after a correction is the one a rebuild makes from the storage.
func recountStudy(ctx context.Context, tx SendingTx, id int64) error {
	if _, err := tx.Exec(ctx, `UPDATE studies SET series_count = (SELECT count(*) FROM series WHERE study_id = ?),
		instance_count = (SELECT coalesce(sum(instances), 0) FROM series WHERE study_id = ?),
		bytes = (SELECT coalesce(sum(bytes), 0) FROM series WHERE study_id = ?),
		created = (SELECT min(created) FROM series WHERE study_id = ?),
		updated = (SELECT max(updated) FROM series WHERE study_id = ?),
		as_received = EXISTS (SELECT 1 FROM series WHERE study_id = ? AND as_received) WHERE id = ?`, id, id, id, id, id, id, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM study_modalities WHERE study_id = ?`, id); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO study_modalities (study_id, modality, created)
		SELECT DISTINCT s.study_id, s.modality, se.created FROM series AS s JOIN studies AS se ON se.id = s.study_id
		WHERE s.study_id = ? AND s.modality <> ''`, id)
	return err
}

// recountPatient gives a patient its counts and times from its studies,
// as a rebuild derives them.
func recountPatient(ctx context.Context, tx SendingTx, id int64) error {
	_, err := tx.Exec(ctx, `UPDATE patients SET study_count = (SELECT count(*) FROM studies WHERE patient_id = ?),
		instance_count = (SELECT coalesce(sum(instance_count), 0) FROM studies WHERE patient_id = ?),
		bytes = (SELECT coalesce(sum(bytes), 0) FROM studies WHERE patient_id = ?),
		created = (SELECT min(created) FROM studies WHERE patient_id = ?),
		updated = (SELECT max(updated) FROM studies WHERE patient_id = ?) WHERE id = ?`, id, id, id, id, id, id)
	return err
}

// restoreParent puts back one hidden row of patients, studies or series:
// with its id when no row has taken it since, else with the next id the
// table and the correction's hidden rows have not used, the rows beneath
// it in the hidden tables then pointed at it. It returns the id it has.
func (k Sending) restoreParent(ctx context.Context, tx SendingTx, id, table string, oldID int64, children [][2]string) (int64, error) {
	list, _, err := k.columnList(ctx, tx, table)
	if err != nil {
		return 0, err
	}
	taken, err := exists(ctx, tx, `SELECT 1 FROM `+table+` WHERE id = ?`, oldID) // #nosec G202 -- table is a constant.
	if err != nil {
		return 0, err
	}
	newID := oldID
	if taken {
		if _, err := tx.QueryRow(ctx, `SELECT max(m) + 1 FROM (SELECT max(id) AS m FROM `+table+` UNION ALL SELECT max(id) FROM hidden_`+
			table+` WHERE correction_id = ?) AS ids`, []any{id}, &newID); err != nil { // #nosec G202 -- table is a constant.
			return 0, err
		}
		if _, err := tx.Exec(ctx, `UPDATE hidden_`+table+` SET id = ? WHERE correction_id = ? AND id = ?`, newID, id, oldID); err != nil {
			return 0, err
		}
		for _, c := range children {
			// #nosec G202 -- the children's tables and columns are constants.
			if _, err := tx.Exec(ctx, `UPDATE hidden_`+c[0]+` SET `+c[1]+` = ? WHERE correction_id = ? AND `+c[1]+` = ?`,
				newID, id, oldID); err != nil {
				return 0, err
			}
		}
	}
	// #nosec G202 -- table, the columns the database lists and the clause are constants; values are parameters.
	_, err = tx.Exec(ctx, `INSERT INTO `+table+` (`+list+`)`+k.D.Overriding+` SELECT `+list+` FROM hidden_`+table+
		` WHERE correction_id = ? AND id = ?`, id, newID)
	return newID, err
}

// hiddenIDs returns the ids of a hidden table's rows of the correction.
func hiddenIDs(ctx context.Context, tx SendingTx, id, table string) ([]int64, error) {
	var out []int64
	// #nosec G202 -- table is a constant.
	err := tx.Query(ctx, `SELECT id FROM hidden_`+table+` WHERE correction_id = ? ORDER BY id`, []any{id}, func(r Row) error {
		var v int64
		err := r.Scan(&v)
		out = append(out, v)
		return err
	})
	return out, err
}

// checkFree refuses an undo when a row of the catalog has taken a key of
// one the delete hid since: a label at its level, a study, a series or an
// instance's UID.
func checkFree(ctx context.Context, tx SendingTx, id string) error {
	for _, q := range []string{
		`SELECT 1 FROM hidden_patients AS h JOIN patients AS l ON l.folded = h.folded WHERE h.correction_id = ?`,
		`SELECT 1 FROM hidden_studies AS h JOIN studies AS l ON l.study_uid = h.study_uid WHERE h.correction_id = ?`,
		`SELECT 1 FROM hidden_studies AS h JOIN studies AS l ON l.patient_folded = h.patient_folded AND l.folded = h.folded
			WHERE h.correction_id = ?`,
		`SELECT 1 FROM hidden_series AS h JOIN series AS l ON l.series_uid = h.series_uid WHERE h.correction_id = ?`,
		`SELECT 1 FROM hidden_series AS h JOIN series AS l ON l.patient_folded = h.patient_folded AND l.study_folded = h.study_folded
			AND l.folded = h.folded WHERE h.correction_id = ?`,
		`SELECT 1 FROM hidden_instances AS h JOIN instances AS l ON l.sop_instance_uid = h.sop_instance_uid WHERE h.correction_id = ?`,
	} {
		held, err := exists(ctx, tx, q, id)
		if err != nil {
			return err
		}
		if held {
			return tenant.Precondition("the catalog has taken a label or a UID of the deleted data since; it cannot be shown again")
		}
	}
	return nil
}

// showTarget puts back every row a delete hid, and moves the running
// totals back. line is the line of the series' metadata of the instance a
// delete of one hid, none for another delete or a line not read; now is the
// undo's time.
func (k Sending) showTarget(ctx context.Context, tx SendingTx, c tenant.Correction, line tenant.ShownLine, now time.Time) error {
	id := c.ID
	if err := checkFree(ctx, tx, id); err != nil {
		return err
	}
	patients, err := hiddenIDs(ctx, tx, id, "patients")
	if err != nil {
		return err
	}
	for _, s := range patients {
		if _, err := k.restoreParent(ctx, tx, id, "patients", s, [][2]string{{"studies", "patient_id"},
			{"patient_topics", "patient_id"}}); err != nil {
			return err
		}
	}
	studies, err := hiddenIDs(ctx, tx, id, "studies")
	if err != nil {
		return err
	}
	for _, s := range studies {
		if _, err := k.restoreParent(ctx, tx, id, "studies", s, [][2]string{{"series", "study_id"},
			{"study_modalities", "study_id"}, {"study_topics", "study_id"}}); err != nil {
			return err
		}
	}
	seriesList, err := hiddenIDs(ctx, tx, id, "series")
	if err != nil {
		return err
	}
	for _, s := range seriesList {
		children := [][2]string{{"instances", "series_id"}, {"reception_series", "series_id"}, {search.InstanceTable, "series_id"},
			{"series_topics", "series_id"}}
		for _, t := range seriesSearchTables() {
			children = append(children, [2]string{t, "series_id"})
		}
		if _, err := k.restoreParent(ctx, tx, id, "series", s, children); err != nil {
			return err
		}
	}
	shown := append(append([]string{"instances", "study_modalities", "reception_series"}, seriesSearchTables()...), TopicTables()...)
	for _, table := range append(shown, search.InstanceTables()...) {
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
	if len(seriesList) == 0 {
		// One instance of a series that stayed: its reception's count of the
		// series back.
		if _, err := tx.Exec(ctx, `INSERT INTO reception_series (reception_id, series_id, instances, bytes)
			SELECT reception_id, series_id, count(*), sum(size) FROM hidden_instances WHERE correction_id = ? GROUP BY reception_id, series_id
			ON CONFLICT (reception_id, series_id) DO UPDATE SET instances = reception_series.instances + excluded.instances,
			bytes = reception_series.bytes + excluded.bytes`, id); err != nil {
			return err
		}
	}
	if err := k.recountShown(ctx, tx, id, len(seriesList) == 0); err != nil {
		return err
	}
	var instances int64
	if _, err := tx.QueryRow(ctx, `SELECT count(*) FROM hidden_instances WHERE correction_id = ?`, []any{id}, &instances); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE catalog_totals SET patients = patients + ?, studies = studies + ?, series = series + ?,
		instances = instances + ?`, len(patients), len(studies), len(seriesList), instances); err != nil {
		return err
	}
	byStorage := map[string]int64{}
	err = tx.Query(ctx, `SELECT s.storage, h.size FROM hidden_instances AS h JOIN series AS s ON s.id = h.series_id
		WHERE h.correction_id = ?`, []any{id}, func(r Row) error {
		var storage string
		var size int64
		err := r.Scan(&storage, &size)
		byStorage[storage] += size
		return err
	})
	if err != nil {
		return err
	}
	for storage, bytes := range byStorage {
		if err := moveStorageBytes(ctx, tx, storage, bytes); err != nil {
			return err
		}
	}
	// The objects are the catalog's again; an undone delete owns none.
	if err := countOwned(ctx, tx, id, func() error {
		_, err := tx.Exec(ctx, `DELETE FROM correction_keys WHERE correction_id = ?`, id)
		return err
	}); err != nil {
		return err
	}
	// The series' values are read again from the file shown again, when the
	// delete took the series' row from it.
	var restored map[string][]byte
	if line.Line != nil {
		restored = map[string][]byte{c.Target.Instance: line.Line}
	}
	if err := k.RestoreEditSearch(ctx, tx, id, restored, line.Unread, now); err != nil {
		return err
	}
	if len(seriesList) == 0 && c.Target.Instance != "" {
		if err := k.showInstanceSearch(ctx, tx, id, c.Target.Instance, line, now); err != nil {
			return err
		}
	}
	return dropHidden(ctx, tx, id)
}

// recountShown gives the rows above what an undo put back their counts:
// the series of one instance, and the studies and patient of the series put
// back.
func (k Sending) recountShown(ctx context.Context, tx SendingTx, id string, instanceOnly bool) error {
	var seriesIDs, studyIDs, patientIDs []int64
	q := `SELECT DISTINCT s.id, s.study_id, se.patient_id FROM hidden_instances AS h JOIN series AS s ON s.id = h.series_id
		JOIN studies AS se ON se.id = s.study_id WHERE h.correction_id = ?`
	err := tx.Query(ctx, q, []any{id}, func(r Row) error {
		var a, b, c int64
		err := r.Scan(&a, &b, &c)
		seriesIDs, studyIDs, patientIDs = append(seriesIDs, a), append(studyIDs, b), append(patientIDs, c)
		return err
	})
	if err != nil {
		return err
	}
	seen := map[[2]int64]bool{}
	for i := range seriesIDs {
		if instanceOnly {
			if err := recountSeries(ctx, tx, seriesIDs[i]); err != nil {
				return err
			}
		}
		if !seen[[2]int64{0, studyIDs[i]}] {
			seen[[2]int64{0, studyIDs[i]}] = true
			if err := recountStudy(ctx, tx, studyIDs[i]); err != nil {
				return err
			}
		}
	}
	for _, s := range patientIDs {
		if !seen[[2]int64{1, s}] {
			seen[[2]int64{1, s}] = true
			if err := recountPatient(ctx, tx, s); err != nil {
				return err
			}
		}
	}
	return nil
}

// dropHidden removes every hidden row of a correction.
func dropHidden(ctx context.Context, tx SendingTx, id string) error {
	if err := dropHiddenSeriesRowsInTx(ctx, tx, id); err != nil {
		return err
	}
	tables := append([]string{"instances", "reception_series", "series", "study_modalities", "studies", "patients"}, seriesSearchTables()...)
	for _, table := range append(tables, search.InstanceTables()...) {
		// #nosec G202 -- table is a constant.
		if _, err := tx.Exec(ctx, `DELETE FROM hidden_`+table+` WHERE correction_id = ?`, id); err != nil {
			return err
		}
	}
	return dropTopicsKeptBy(ctx, tx, id)
}
