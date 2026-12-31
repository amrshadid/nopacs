// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// catalogID finds a row by its key with query, or reports none.
func catalogID(ctx context.Context, tx *sql.Tx, query string, args []any, dst ...any) (bool, error) {
	err := tx.QueryRowContext(ctx, query, args...).Scan(dst...)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// findOrMake runs insert, which does nothing when a row with its key is
// there, then read, which finds the row by its key, until read finds one;
// it reports whether this call made it. On a database with several writers
// an insert that meets a row being made waits for that transaction, so the
// read then finds the row it committed. A few rounds suffice: a row once
// made stays.
func findOrMake(ctx context.Context, tx *sql.Tx, insert string, insertArgs []any, read func() (bool, error)) (bool, error) {
	for range 4 {
		found, err := read()
		if err != nil || found {
			return false, err
		}
		res, err := tx.ExecContext(ctx, insert, insertArgs...)
		if err != nil {
			return false, err
		}
		if n, err := res.RowsAffected(); err != nil || n == 1 {
			if err != nil {
				return false, err
			}
			found, err := read()
			if err == nil && !found {
				err = errors.New("a catalog row just made cannot be read back")
			}
			return err == nil, err
		}
	}
	return false, fault.New(fault.Unavailable, "the catalog's row kept changing under the commit; try again")
}

// studyRow is the study a commit found or made, with what it made on
// the way.
type studyRow struct {
	// id and patientID are the study's and its patient's ids; created
	// is when the study was made, in microseconds.
	id, patientID, created int64
	// newPatients and newStudies count the rows this commit made.
	newPatients, newStudies int64
	// ref and patientRef are the study's and its patient's stable ids.
	ref, patientRef string
}

// commitStudy finds or makes the commit's study, and its patient, made
// through the receiver of the commit's reception. Each row is found or made
// by findOrMake, so two commits at once of two studies of one patient share
// the patient, and a label another row took meanwhile is classified as the
// conflict it is.
func commitStudy(ctx context.Context, tx *sql.Tx, c tenant.SeriesCommit, receiver string, refs tenant.CatalogIDs) (studyRow, error) {
	var row studyRow
	var studyLabel, storage, patientLabel string
	readStudy := func() (bool, error) {
		return catalogID(ctx, tx, `SELECT id, patient_id, created, label, storage, patient_label, ref, patient_ref FROM studies
			WHERE study_uid = ?`, []any{c.StudyUID}, &row.id, &row.patientID, &row.created, &studyLabel, &storage, &patientLabel,
			&row.ref, &row.patientRef)
	}
	found, err := readStudy()
	if err != nil {
		return row, err
	}
	if !found {
		var held, patientRef string
		var patientID int64
		made, err := findOrMake(ctx, tx, `INSERT INTO patients (label, folded, created, updated, ref) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT DO NOTHING`, []any{c.PatientLabel, label.Fold(c.PatientLabel), micros(c.At), micros(c.At), refs.Patient},
			func() (bool, error) {
				return catalogID(ctx, tx, `SELECT id, label, ref FROM patients WHERE folded = ?`, []any{label.Fold(c.PatientLabel)},
					&patientID, &held, &patientRef)
			})
		if err != nil {
			return row, err
		}
		if held != c.PatientLabel {
			return row, tenant.LabelConflictError("patient", tenant.FaultCaseCollision)
		}
		row.newPatients = int64(boolInt(made))
		// The study is made unless its study's row or its label is
		// there; which one, the reads after say.
		// The study keeps what the routing chose for the reception that
		// makes it, so every later arrival goes by the same choice, and
		// the AE titles its first file came with, which a dry run of rules
		// reads. A later commit, even of a series held earlier, changes
		// none of them: its metadata was written (or, refused with
		// tenant.ErrCatalogIDsMoved, written again) with the study's
		// receiver and route as the catalog holds them, so every series'
		// metadata names this commit's and a rebuild derives the same.
		var receptionRoute string
		if _, err := catalogID(ctx, tx, `SELECT route FROM receptions WHERE id = ?`, []any{c.ReceptionID}, &receptionRoute); err != nil {
			return row, err
		}
		route, err := sqlkit.StudyRoute(receptionRoute)
		if err != nil {
			return row, err
		}
		visit, err := sqlkit.CommitVisit(ctx, sendingTx{tx: tx}, c)
		if err != nil {
			return row, err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO studies (study_uid, patient_id, label, folded, storage, created,
			patient_label, patient_folded, study_date, receiver, updated, route, calling_ae, called_ae, ref, patient_ref, visit_number)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			c.StudyUID, patientID, c.StudyLabel, label.Fold(c.StudyLabel),
			c.Storage, micros(c.At), c.PatientLabel, label.Fold(c.PatientLabel), c.Values.StudyDate, receiver, micros(c.At),
			route.Text, route.CallingAE, route.CalledAE, refs.Study, patientRef, visit)
		if err != nil {
			return row, err
		}
		if row.newStudies, err = res.RowsAffected(); err != nil {
			return row, err
		}
		if found, err = readStudy(); err != nil {
			return row, err
		}
		if !found {
			// Not the study's row: its label is held at its patient.
			if _, err := catalogID(ctx, tx, `SELECT label FROM studies WHERE patient_id = ? AND folded = ?`,
				[]any{patientID, label.Fold(c.StudyLabel)}, &held); err != nil {
				return row, err
			}
			if held == c.StudyLabel {
				return row, tenant.LabelConflictError("study", tenant.FaultHeldByAnotherStudy)
			}
			return row, tenant.LabelConflictError("study", tenant.FaultCaseCollision)
		}
	}
	switch {
	case patientLabel != c.PatientLabel:
		return row, tenant.LabelConflictError("patient", tenant.FaultTwoPatientsForOneStudy)
	case studyLabel != c.StudyLabel:
		return row, tenant.Precondition("the study already has its label; an existing study's labels are found with CatalogLabels")
	case storage != c.Storage:
		return row, tenant.Precondition("the study's files are on another storage, where every arrival of it is archived")
	}
	return row, nil
}

// commitSeriesRow finds or makes the commit's series under its study and
// returns its id and whether it made it, as commitStudy does.
func commitSeriesRow(ctx context.Context, tx *sql.Tx, c tenant.SeriesCommit, study studyRow, receiver, ref string) (int64, bool, error) {
	studyID := study.id
	var seriesID, scanStudy int64
	var held string
	readSeries := func() (bool, error) {
		return catalogID(ctx, tx, `SELECT id, study_id, label FROM series WHERE series_uid = ?`, []any{c.SeriesUID}, &seriesID, &scanStudy, &held)
	}
	v := c.Values
	run, err := sqlkit.CommitRun(ctx, sendingTx{tx: tx}, c)
	if err != nil {
		return 0, false, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO series (study_id, series_uid, label, folded, instances, bytes, manifest_sha256, created, updated,
		patient_label, patient_folded, study_label, study_folded, storage, modality, series_description, description_folded,
		series_number, receiver, study_uid, ref, patient_ref, study_ref, run_base, run_number)
		VALUES (?, ?, ?, ?, 0, 0, NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		studyID, c.SeriesUID, c.SeriesLabel, label.Fold(c.SeriesLabel), micros(c.At), micros(c.At),
		c.PatientLabel, label.Fold(c.PatientLabel), c.StudyLabel, label.Fold(c.StudyLabel), c.Storage,
		v.Modality, v.SeriesDescription, tenant.FoldDescription(v.SeriesDescription), seriesNumber(v), receiver, c.StudyUID,
		ref, study.patientRef, study.ref, run.Base, run.Number)
	if err != nil {
		return 0, false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, false, err
	}
	found, err := readSeries()
	if err != nil {
		return 0, false, err
	}
	switch {
	case !found:
		// Not the series' row: its label is held in the study.
		if _, err := catalogID(ctx, tx, `SELECT label FROM series WHERE study_id = ? AND folded = ?`,
			[]any{studyID, label.Fold(c.SeriesLabel)}, &held); err != nil {
			return 0, false, err
		}
		if held == c.SeriesLabel {
			return 0, false, tenant.LabelConflictError("series", tenant.FaultHeldByAnotherSeries)
		}
		return 0, false, tenant.LabelConflictError("series", tenant.FaultCaseCollision)
	case scanStudy != studyID:
		return 0, false, fault.Wrap(fault.Conflict, tenant.ErrSeriesElsewhere, "the series belongs to a series of another study")
	case held != c.SeriesLabel:
		return 0, false, tenant.Precondition("the series already has its label; an existing series' label is found with CatalogLabels")
	}
	return seriesID, n == 1, nil
}

// takeClaimSQL removes an instance's claim by the reception, in the
// statement that checks the claim is still this reception's, in the
// commit's study and series, and returns the checksum it was received with,
// which the held row keeps.
const takeClaimSQL = `DELETE FROM instance_claims WHERE sop_instance_uid = ? AND reception_id = ? AND study_uid = ? AND series_uid = ?
	RETURNING sha256`

// insertHeldSQL writes a held instance, in its series. Its key is the
// layout's (tenant.InstanceKey), so none is kept; its archived checksum is
// kept only when it is not the received one; it records no profile
// version, as an instance archived as received.
const insertHeldSQL = `INSERT INTO instances (series_id, sop_instance_uid, reception_id, sha256, archived_sha256, storage_key,
	byte_offset, byte_length, size, held_at, crc32) VALUES (?1, ?2, ?3, ?4, CASE WHEN ?5 = ?4 THEN NULL ELSE ?5 END, '', ?6, ?7, ?8, ?9, ?10)`

// insertDeidentifiedSQL is insertHeldSQL for an instance a profile version
// de-identified: it records the version's id, and whether a pixel rule of
// it accepted an image at risk of burned-in text. An instance archived as
// received is written by insertHeldSQL, the row it was before the catalog
// had the columns.
const insertDeidentifiedSQL = `INSERT INTO instances (series_id, sop_instance_uid, reception_id, sha256, archived_sha256, storage_key,
	byte_offset, byte_length, size, held_at, profile_version_id, pixel_risk_accepted, crc32)
	VALUES (?1, ?2, ?3, ?4, CASE WHEN ?5 = ?4 THEN NULL ELSE ?5 END, '', ?6, ?7, ?8, ?9, ?10, ?11, ?12)`

// CommitSeries implements tenant.Pipeline.
func (t *Tenant) CommitSeries(ctx context.Context, c tenant.SeriesCommit) (tenant.Series, error) {
	if err := c.Validate(); err != nil {
		return tenant.Series{}, err
	}
	var out tenant.Series
	err := t.write(ctx, "the series cannot be committed", func(tx *sql.Tx, s *tenantStatements) error {
		if c.Fence != nil {
			if err := checkFence(ctx, tx, *c.Fence); err != nil {
				return err
			}
		}
		studyUID, receiver, err := lockArchiving(ctx, tx, c.ReceptionID)
		if err != nil {
			return err
		}
		if studyUID != c.StudyUID {
			return tenant.Precondition("a commit's study is its reception's")
		}
		if err := lockStorage(ctx, tx, c.Storage); err != nil {
			return err
		}
		if err := sqlkit.CheckCorrectionHolds(ctx, sendingTx{tx: tx}, c); err != nil {
			return err
		}
		refs := sqlkit.CommitRefs(c)
		study, err := commitStudy(ctx, tx, c, receiver, refs)
		if err != nil {
			return err
		}
		seriesID, newSeries, err := commitSeriesRow(ctx, tx, c, study, receiver, refs.Series)
		if err != nil {
			return err
		}
		// The ids the series' metadata file names must be the rows' own: a
		// commit that met rows another one made first is refused whole, and
		// its caller writes the file again with the ids the catalog holds.
		if err := sqlkit.CheckCommitIDs(ctx, sendingTx{tx: tx}, c, study.patientID, study.id, seriesID); err != nil {
			return err
		}
		// The study and patient this commit made fill the records prepared
		// under their ids, in the transaction that makes them.
		filled, err := (sqlkit.Sending{D: sendingDialect}).FillPrepared(ctx, sendingTx{tx: tx}, label.Path{Patient: c.PatientLabel, Study: c.StudyLabel}, study.ref, study.patientRef, study.newStudies > 0,
			study.newPatients > 0, c.At)
		if err != nil {
			return err
		}
		if err := (sqlkit.Sending{D: sendingDialect}).KeepCommitIdentity(ctx, sendingTx{tx: tx}, c, study.patientRef, study.newPatients > 0); err != nil {
			return err
		}
		if newSeries && study.newStudies == 0 {
			if err := sqlkit.FillVisit(ctx, sendingTx{tx: tx}, c, study.id); err != nil {
				return err
			}
		}
		if err := sqlkit.ForgetReservations(ctx, sendingTx{tx: tx}, c); err != nil {
			return err
		}
		// The series' search row: made with the series, and changed by a file
		// with a lower SOP Instance UID than the one its values came from.
		if newSeries || !c.Search.IsZero() {
			if err := sqlkit.WriteSearch(ctx, sendingTx{tx: tx}, seriesID, c.Search, search.Lowest); err != nil {
				return err
			}
		}
		profiles, err := sqlkit.ProfileVersionIDs(ctx, sendingTx{tx: tx}, c.Instances)
		if err != nil {
			return err
		}
		// newPlain counts the new instances recording no profile version: the
		// series and its study are then archived as received (as_received).
		var newInstances, newBytes, newPlain int64
		// newJoined and newKept count the new instances joined to their
		// archived study and the UIDs they kept (tenant.Reception.Joined).
		var newJoined, newKept int64
		var confirmed []sqlkit.ArchivedFile
		var searched []sqlkit.InstanceSearch
		for _, in := range c.Instances {
			var by string
			var archived []byte
			found, err := catalogID(ctx, tx, `SELECT reception_id, coalesce(archived_sha256, sha256) FROM instances
				WHERE sop_instance_uid = ?`, []any{in.SOPInstanceUID}, &by, &archived)
			if err != nil {
				return err
			}
			if found && by == c.ReceptionID && sqlkit.ToSHA256(archived) == in.ArchivedSHA256 {
				continue // confirmed by this reception before: a commit written again
			}
			if found {
				return tenant.Precondition("an instance confirmed is not claimed by this reception")
			}
			var sum []byte
			err = tx.QueryRowContext(ctx, takeClaimSQL, in.SOPInstanceUID, c.ReceptionID, c.StudyUID, c.SeriesUID).Scan(&sum)
			if errors.Is(err, sql.ErrNoRows) {
				mine, err := exists(ctx, tx, `SELECT 1 FROM instance_claims WHERE sop_instance_uid = ? AND reception_id = ?`,
					in.SOPInstanceUID, c.ReceptionID)
				if err != nil {
					return err
				}
				if mine {
					return tenant.Precondition("an instance confirmed was claimed in another study or series")
				}
				return tenant.Precondition("an instance confirmed is not claimed by this reception")
			}
			if err != nil {
				return err
			}
			query, args := insertHeldSQL, []any{seriesID, in.SOPInstanceUID, c.ReceptionID, sum, in.ArchivedSHA256[:],
				in.Offset, in.Length, in.Size, micros(c.At)}
			if id, ok := profiles[in.Profile]; ok {
				query, args = insertDeidentifiedSQL, append(args, id, boolInt(in.PixelRiskAccepted))
			} else {
				newPlain++
			}
			// The CRC-32 is the last parameter of either statement; NULL when unknown.
			args = append(args, sqlkit.CRC32Value(in.CRC32))
			if _, err := tx.ExecContext(ctx, query, args...); err != nil {
				return err
			}
			newInstances++
			newBytes += in.Size
			if in.KeptUIDs > 0 {
				newJoined, newKept = newJoined+1, newKept+int64(in.KeptUIDs)
			}
			confirmed = append(confirmed, sqlkit.ArchivedFile{UID: in.SOPInstanceUID, Sum: sqlkit.ToSHA256(sum)})
			searched = append(searched, sqlkit.InstanceSearch{UID: in.SOPInstanceUID, Row: in.Search})
		}
		// Each new instance's search row, with its catalog row.
		if err := sqlkit.WriteArchivedInstanceSearch(ctx, sendingTx{tx: tx}, seriesID, searched); err != nil {
			return err
		}
		// The retention start an import gave, read before the outcome of its
		// files decides their arrivals.
		started, err := (sqlkit.Sending{D: sendingDialect}).ImportRetentionStart(ctx, sendingTx{tx: tx}, c.ReceptionID, newSeries)
		if err != nil {
			return err
		}
		// The outcome of an import's files among those confirmed, in this
		// transaction (tenant.Importing).
		importEvents, err := importInTx(tx, func(k sqlkit.Sending, x sqlkit.SendingTx) ([]tenant.EventRecord, error) {
			return k.ImportArchived(ctx, x, c.ReceptionID, confirmed, c.At)
		})
		if err != nil {
			return err
		}
		// The rejection notes archived by this commit, with it, so a note
		// archived is never one the runner does not know of.
		notes, refused, err := (sqlkit.Sending{D: sendingDialect}).RecordRejectionNotes(ctx, sendingTx{tx: tx}, c, receiver, confirmed)
		if err != nil {
			return err
		}
		importEvents = append(append(importEvents, notes...), filled...)
		// What defacing did to the series, with the instances it did it to.
		if err := (sqlkit.Sending{D: sendingDialect}).KeepSeriesDefacingInTx(ctx, sendingTx{tx: tx}, c); err != nil {
			return err
		}
		if newInstances > 0 {
			if _, err := tx.ExecContext(ctx, `INSERT INTO reception_series (reception_id, series_id, instances, bytes) VALUES (?, ?, ?, ?)
				ON CONFLICT (reception_id, series_id) DO UPDATE SET instances = instances + excluded.instances, bytes = bytes + excluded.bytes`,
				c.ReceptionID, seriesID, newInstances, newBytes); err != nil {
				return err
			}
		}
		var manifest any
		if !c.ManifestSHA256.IsZero() {
			manifest = c.ManifestSHA256[:]
		}
		if err := addToCatalog(ctx, tx, c, study, seriesID, newSeries, newInstances, newBytes, newPlain, manifest); err != nil {
			return err
		}
		// A repair holding the series puts an object of it meanwhile, maybe its
		// manifest over the one this commit names: the step is retried once
		// the repair ends (one writer at a time here, so this sees every
		// repair recorded before).
		if !newSeries {
			if err := (sqlkit.Sending{D: sendingDialect}).CheckRepairHold(ctx, sendingTx{tx: tx}, c.SeriesUID, c.At); err != nil {
				return err
			}
		}
		// A series given more instances holds objects no recorded read covered.
		if !newSeries && newInstances > 0 {
			if err := sqlkit.ForgetVerifiedInTx(ctx, sendingTx{tx: tx}, c.Storage, c.SeriesUID); err != nil {
				return err
			}
		}
		// The metadata file's digest, kept with the manifest's it was
		// written with.
		if err := sqlkit.SetSidecarInTx(ctx, sendingTx{tx: tx}, c.SeriesUID, c.ManifestSHA256, c.SidecarSHA256); err != nil {
			return err
		}
		// The series' copies on the storage's replicas, queued in the
		// commit's transaction so a crash after it forgets none.
		if err := (sqlkit.Sending{D: sendingDialect}).QueueReplicaCopies(ctx, sendingTx{tx: tx}, c.Storage, c.SeriesUID, c.At); err != nil {
			return err
		}
		// A new series joins its study's retention: its times are stored
		// again in the commit's transaction (tenant.Retention).
		if err := (sqlkit.Sending{D: sendingDialect}).CommitRetention(ctx, sendingTx{tx: tx}, c, newSeries, started); err != nil {
			return err
		}
		// A held target's new series owes its holds' records to its storage.
		if err := (sqlkit.Sending{D: sendingDialect}).CommitHolds(ctx, sendingTx{tx: tx}, c, newSeries); err != nil {
			return err
		}
		if newInstances > 0 {
			if err := (sqlkit.Sending{D: sendingDialect}).LowerCreated(ctx, sendingTx{tx: tx}, c.At, seriesID, study.id,
				study.patientID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE receptions SET files_archived = files_archived + ?, bytes_archived = bytes_archived + ?,
			files_joined = files_joined + ?, uids_kept = uids_kept + ? WHERE id = ?`,
			newInstances, newBytes, newJoined, newKept, c.ReceptionID); err != nil {
			return err
		}
		// The reception's progress, when its archived counts moved and an
		// event is due (sqlkit.ReceptionProgress), written last with the
		// import jobs' events.
		if newInstances > 0 {
			ev, err := sqlkit.ReceptionProgress(ctx, sendingTx{tx: tx}, sendingDialect, c.ReceptionID, c.At,
				func() (tenant.Reception, error) { return receptionInTx(ctx, tx, c.ReceptionID) })
			if err != nil {
				return err
			}
			importEvents = append(importEvents, ev...)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE catalog_totals SET patients = patients + ?, studies = studies + ?,
			series = series + ?, instances = instances + ? WHERE one = 1`,
			study.newPatients, study.newStudies, boolInt(newSeries), newInstances); err != nil {
			return err
		}
		if newBytes > 0 {
			if _, err := tx.ExecContext(ctx, `INSERT INTO storage_totals (storage, bytes) VALUES (?, ?)
				ON CONFLICT (storage) DO UPDATE SET bytes = bytes + excluded.bytes`, c.Storage, newBytes); err != nil {
				return err
			}
		}
		var sum []byte
		out = tenant.Series{PatientLabel: c.PatientLabel, StudyLabel: c.StudyLabel, Label: c.SeriesLabel,
			StudyUID: c.StudyUID, SeriesUID: c.SeriesUID, Storage: c.Storage}
		if err := tx.QueryRowContext(ctx, `SELECT instances, bytes, manifest_sha256 FROM series WHERE id = ?`, seriesID).
			Scan(&out.Instances, &out.Bytes, &sum); err != nil {
			return err
		}
		out.ManifestSHA256 = sqlkit.ToSHA256(sum)
		// The events of the import jobs the commit ended, and the
		// reception's progress, last but for the audit entries of the notes
		// it ignored.
		if err := writeImportEvents(ctx, tx, importEvents); err != nil {
			return err
		}
		for _, a := range refused {
			if err := audited(ctx, tx, s, a, nil); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return tenant.Series{}, err
	}
	return out, nil
}

// addToCatalog adds a commit's instances to the running totals of its series,
// its study and its patient, and gives the series and study the values
// they hold empty, in that order: on a database with several writers every
// commit locks the rows it changes in this one order (series, study, the
// study's modalities, patient, then the catalog's and the storage's
// totals), so two commits never wait for each other in a cycle. A row's
// update time moves only when instances are added.
func addToCatalog(ctx context.Context, tx *sql.Tx, c tenant.SeriesCommit, study studyRow, seriesID int64, newSeries bool,
	newInstances, newBytes, newPlain int64, manifest any) error {
	v := c.Values
	var modality string
	if err := tx.QueryRowContext(ctx, `UPDATE series SET instances = instances + ?, bytes = bytes + ?,
		manifest_sha256 = coalesce(?, manifest_sha256), updated = CASE WHEN ? > 0 THEN max(updated, ?) ELSE updated END,
		modality = CASE WHEN modality = '' THEN ? ELSE modality END,
		description_folded = CASE WHEN series_description = '' THEN ? ELSE description_folded END,
		series_description = CASE WHEN series_description = '' THEN ? ELSE series_description END,
		series_number = coalesce(series_number, ?),
		as_received = CASE WHEN ? > 0 THEN 1 ELSE as_received END
		WHERE id = ? RETURNING modality`,
		newInstances, newBytes, manifest, newInstances, micros(c.At), v.Modality, tenant.FoldDescription(v.SeriesDescription), v.SeriesDescription,
		seriesNumber(v), newPlain, seriesID).Scan(&modality); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE studies SET series_count = series_count + ?, instance_count = instance_count + ?,
		bytes = bytes + ?, updated = CASE WHEN ? > 0 THEN max(updated, ?) ELSE updated END,
		study_date = CASE WHEN study_date = '' THEN ? ELSE study_date END,
		as_received = CASE WHEN ? > 0 THEN 1 ELSE as_received END WHERE id = ?`,
		boolInt(newSeries), newInstances, newBytes, newInstances, micros(c.At), v.StudyDate, newPlain, study.id); err != nil {
		return err
	}
	if modality != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO study_modalities (study_id, modality, created) VALUES (?, ?, ?)
			ON CONFLICT DO NOTHING`, study.id, modality, study.created); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE patients SET study_count = study_count + ?, instance_count = instance_count + ?,
		bytes = bytes + ?, updated = CASE WHEN ? > 0 THEN max(updated, ?) ELSE updated END WHERE id = ?`,
		study.newStudies, newInstances, newBytes, newInstances, micros(c.At), study.patientID)
	return err
}

// FillSeriesValues implements tenant.SeriesValueFill, by addToCatalog with no
// instance added, so the rule of the values a row keeps is the commit's
// own, and the rows are locked in its order.
func (t *Tenant) FillSeriesValues(ctx context.Context, seriesUID string, v tenant.SeriesValues) error {
	if err := tenant.ValidateFillSeriesValues(seriesUID, v); err != nil {
		return err
	}
	return t.write(ctx, "the series' values cannot be filled in", func(tx *sql.Tx, _ *tenantStatements) error {
		var seriesID int64
		var study studyRow
		found, err := catalogID(ctx, tx, `SELECT sc.id, se.id, se.patient_id, se.created FROM series AS sc
			JOIN studies AS se ON se.id = sc.study_id WHERE sc.series_uid = ?`, []any{seriesUID},
			&seriesID, &study.id, &study.patientID, &study.created)
		if err != nil {
			return err
		}
		if !found {
			return fault.New(fault.NotFound, "no series holds the series")
		}
		return addToCatalog(ctx, tx, tenant.SeriesCommit{Values: v}, study, seriesID, false, 0, 0, 0, nil)
	})
}

// seriesNumber returns a series' series number as a column holds it: NULL
// when its files held none.
func seriesNumber(v tenant.SeriesValues) any {
	if !v.HasSeriesNumber {
		return nil
	}
	return v.SeriesNumber
}
