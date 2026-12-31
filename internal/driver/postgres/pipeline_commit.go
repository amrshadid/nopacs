// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"

	"github.com/jackc/pgx/v5"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A series' commit into the catalog (CommitSeries): the patient, study and
// series found or made once whoever commits at once, the reception's claims
// confirmed, and the counts added.

// findOne finds a row by its key with query, or reports none.
func findOne(ctx context.Context, tx pgx.Tx, query string, args []any, dst ...any) (bool, error) {
	err := tx.QueryRow(ctx, query, args...).Scan(dst...)
	if isNoRow(err) {
		return false, nil
	}
	return err == nil, err
}

// findOrMake runs read, which finds a row by its key, and when it finds none
// runs insert, which does nothing when a row with its key is there, then
// reads again, until read finds one; it reports whether this call made it.
// An insert that meets a row another transaction is making waits for that
// transaction and then does nothing; the read after it is a statement of its
// own, so it sees the row that transaction committed. A row once made stays,
// so a few rounds suffice.
func findOrMake(ctx context.Context, tx pgx.Tx, insert string, insertArgs []any, read func() (bool, error)) (bool, error) {
	for range 4 {
		found, err := read()
		if err != nil || found {
			return false, err
		}
		n, err := rowsChanged(tx.Exec(ctx, insert, insertArgs...))
		if err != nil {
			return false, err
		}
		if n == 1 {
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
	// id and patientID are the study's and its patient's ids.
	id, patientID int64
	// created is when the study was made.
	created time.Time
	// newPatients and newStudies count the rows this commit made.
	newPatients, newStudies int64
	// ref and patientRef are the study's and its patient's stable ids.
	ref, patientRef string
}

// commitStudy finds or makes the commit's study, and its patient, made
// through the receiver of the commit's reception. Each row is found or made
// as findOrMake says, so two commits at once of two studies of one patient
// share the patient, and a label another row took meanwhile is classified
// as the conflict it is.
func commitStudy(ctx context.Context, tx pgx.Tx, c tenant.SeriesCommit, receiver string, refs tenant.CatalogIDs) (studyRow, error) {
	var row studyRow
	var studyLabel, storage, patientLabel string
	readStudy := func() (bool, error) {
		return findOne(ctx, tx, `SELECT id, patient_id, created, label, storage, patient_label, ref, patient_ref FROM studies
			WHERE study_uid = $1`, []any{c.StudyUID}, &row.id, &row.patientID, &row.created, &studyLabel, &storage, &patientLabel,
			&row.ref, &row.patientRef)
	}
	found, err := readStudy()
	if err != nil {
		return row, err
	}
	if !found {
		var held, patientRef string
		var patientID int64
		folded := label.Fold(c.PatientLabel)
		made, err := findOrMake(ctx, tx, `INSERT INTO patients (label, folded, created, updated, ref) VALUES ($1, $2, $3, $3, $4)
			ON CONFLICT DO NOTHING`, []any{c.PatientLabel, folded, micros(c.At), refs.Patient}, func() (bool, error) {
			return findOne(ctx, tx, `SELECT id, label, ref FROM patients WHERE folded = $1`, []any{folded}, &patientID, &held, &patientRef)
		})
		if err != nil {
			return row, err
		}
		if held != c.PatientLabel {
			return row, tenant.LabelConflictError("patient", tenant.FaultCaseCollision)
		}
		if made {
			row.newPatients = 1
		}
		// The study is made unless its study's row or its label is there;
		// which one, the reads after say.
		// The study keeps what the routing chose for the reception that
		// makes it, so every later arrival goes by the same choice, and
		// the AE titles its first file came with, which a dry run of rules
		// reads. A later commit, even of a series held earlier, changes
		// none of them: its metadata was written (or, refused with
		// tenant.ErrCatalogIDsMoved, written again) with the study's
		// receiver and route as the catalog holds them, so every series'
		// metadata names this commit's and a rebuild derives the same.
		var receptionRoute string
		if _, err := findOne(ctx, tx, `SELECT route FROM receptions WHERE id = $1`, []any{c.ReceptionID}, &receptionRoute); err != nil {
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
		if row.newStudies, err = rowsChanged(tx.Exec(ctx, `INSERT INTO studies (study_uid, patient_id, label, folded, storage, created,
			patient_label, patient_folded, study_date, receiver, updated, route, calling_ae, called_ae, ref, patient_ref, visit_number)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $6, $11, $12, $13, $14, $15, $16) ON CONFLICT DO NOTHING`,
			c.StudyUID, patientID, c.StudyLabel,
			label.Fold(c.StudyLabel), c.Storage, micros(c.At), c.PatientLabel, folded, c.Values.StudyDate, receiver,
			route.Text, route.CallingAE, route.CalledAE, refs.Study, patientRef, visit)); err != nil {
			return row, err
		}
		if found, err = readStudy(); err != nil {
			return row, err
		}
		if !found {
			// Not the study's row: its label is held at its patient.
			if _, err := findOne(ctx, tx, `SELECT label FROM studies WHERE patient_id = $1 AND folded = $2`,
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
func commitSeriesRow(ctx context.Context, tx pgx.Tx, c tenant.SeriesCommit, study studyRow, receiver, ref string) (int64, bool, error) {
	studyID := study.id
	var seriesID, scanStudy int64
	var held string
	v := c.Values
	run, err := sqlkit.CommitRun(ctx, sendingTx{tx: tx}, c)
	if err != nil {
		return 0, false, err
	}
	n, err := rowsChanged(tx.Exec(ctx, `INSERT INTO series (study_id, series_uid, label, folded, instances, bytes, manifest_sha256, created, updated,
		patient_label, patient_folded, study_label, study_folded, storage, modality, series_description, description_folded,
		series_number, receiver, study_uid, ref, patient_ref, study_ref, run_base, run_number)
		VALUES ($1, $2, $3, $4, 0, 0, NULL, $5, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21)
		ON CONFLICT DO NOTHING`,
		studyID, c.SeriesUID, c.SeriesLabel, label.Fold(c.SeriesLabel), micros(c.At),
		c.PatientLabel, label.Fold(c.PatientLabel), c.StudyLabel, label.Fold(c.StudyLabel), c.Storage,
		v.Modality, v.SeriesDescription, tenant.FoldDescription(v.SeriesDescription), seriesNumber(v), receiver, c.StudyUID,
		ref, study.patientRef, study.ref, run.Base, run.Number))
	if err != nil {
		return 0, false, err
	}
	found, err := findOne(ctx, tx, `SELECT id, study_id, label FROM series WHERE series_uid = $1`, []any{c.SeriesUID}, &seriesID, &scanStudy, &held)
	if err != nil {
		return 0, false, err
	}
	switch {
	case !found:
		// Not the series' row: its label is held in the study.
		if _, err := findOne(ctx, tx, `SELECT label FROM series WHERE study_id = $1 AND folded = $2`,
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

// confirmSQL moves a set of the reception's claims into held instances in
// one statement: it removes each claim in the statement that checks the
// claim is still this reception's, in the commit's study and series, and
// inserts the held row with the checksum the claim was received with. The
// key is the layout's (tenant.InstanceKey), so none is kept; the archived
// checksum is kept only when it is not the received one. It records no
// profile version: it writes the instances archived as received, the row
// they were before the catalog had the column. The UIDs confirmed are
// returned.
const confirmSQL = `WITH taken AS (
	DELETE FROM instance_claims AS c WHERE c.sop_instance_uid = ANY($3::text[]) AND c.reception_id = $8
		AND c.study_uid = $9 AND c.series_uid = $10
	RETURNING c.sop_instance_uid, c.sha256)
	INSERT INTO instances (sop_instance_uid, series_id, reception_id, sha256, archived_sha256, storage_key, byte_offset, byte_length,
		size, held_at, crc32)
	SELECT u.uid, $1, $8, t.sha256, nullif(u.sha, t.sha256), '', u.off, u.len, u.size, $2, nullif(u.crc, -1)
	FROM unnest($3::text[], $4::bigint[], $5::bigint[], $6::bigint[], $7::bytea[], $11::bigint[])
		WITH ORDINALITY AS u(uid, off, len, size, sha, crc, n)
	JOIN taken AS t ON t.sop_instance_uid = u.uid ORDER BY u.n
	RETURNING sop_instance_uid`

// confirmDeidentifiedSQL is confirmSQL for a commit any of whose instances
// a profile version de-identified: each records its version's id, given in
// $12, 0 there and NULL in the row for one archived as received, and
// whether a pixel rule of it accepted an image at risk of burned-in text,
// in $13. Each statement takes the CRC-32 of each instance in $11, -1 for
// one unknown, which no unsigned sum is.
const confirmDeidentifiedSQL = `WITH taken AS (
	DELETE FROM instance_claims AS c WHERE c.sop_instance_uid = ANY($3::text[]) AND c.reception_id = $8
		AND c.study_uid = $9 AND c.series_uid = $10
	RETURNING c.sop_instance_uid, c.sha256)
	INSERT INTO instances (sop_instance_uid, series_id, reception_id, sha256, archived_sha256, storage_key, byte_offset, byte_length,
		size, held_at, profile_version_id, pixel_risk_accepted, crc32)
	SELECT u.uid, $1, $8, t.sha256, nullif(u.sha, t.sha256), '', u.off, u.len, u.size, $2, nullif(u.pv, 0), u.pr, nullif(u.crc, -1)
	FROM unnest($3::text[], $4::bigint[], $5::bigint[], $6::bigint[], $7::bytea[], $11::bigint[], $12::bigint[], $13::boolean[])
		WITH ORDINALITY AS u(uid, off, len, size, sha, crc, pv, pr, n)
	JOIN taken AS t ON t.sop_instance_uid = u.uid ORDER BY u.n
	RETURNING sop_instance_uid`

// CommitSeries implements tenant.Pipeline. Its locks, in the package's order:
// the unit of work (the fence), the reception FOR NO KEY UPDATE, the
// storage FOR SHARE, the catalog's patient, study and series as findOrMake
// meets them, the reception's own claims, then the rows whose totals it
// adds to (addToCatalog: the series, the study, the study's modalities,
// the patient), and the catalog's totals last.
func (t *Tenant) CommitSeries(ctx context.Context, c tenant.SeriesCommit) (tenant.Series, error) {
	if err := c.Validate(); err != nil {
		return tenant.Series{}, err
	}
	uids := make([]string, len(c.Instances))
	for i, in := range c.Instances {
		uids[i] = in.SOPInstanceUID
	}
	var out tenant.Series
	err := t.pipe(ctx, "the series cannot be committed", func(tx pgx.Tx) error {
		if c.Fence != nil {
			if err := checkFence(ctx, tx, *c.Fence); err != nil {
				return err
			}
		}
		studyUID, receiver, err := lockArchiving(ctx, tx, c.ReceptionID, "FOR NO KEY UPDATE")
		if err != nil {
			return err
		}
		if studyUID != c.StudyUID {
			return tenant.Precondition("a commit's study is its reception's")
		}
		if err := lockStorageShared(ctx, tx, c.Storage); err != nil {
			return err
		}
		if err := sqlkit.CheckCorrectionHolds(ctx, sendingTx{tx: tx, t: t}, c); err != nil {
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
		if err := sqlkit.CheckCommitIDs(ctx, sendingTx{tx: tx, t: t}, c, study.patientID, study.id, seriesID); err != nil {
			return err
		}
		// The study and patient this commit made fill the records prepared
		// under their ids, in the transaction that makes them.
		filled, err := importSending().FillPrepared(ctx, sendingTx{tx: tx, t: t}, label.Path{Patient: c.PatientLabel, Study: c.StudyLabel}, study.ref, study.patientRef, study.newStudies > 0,
			study.newPatients > 0, c.At)
		if err != nil {
			return err
		}
		if err := importSending().KeepCommitIdentity(ctx, sendingTx{tx: tx, t: t}, c, study.patientRef, study.newPatients > 0); err != nil {
			return err
		}
		if newSeries && study.newStudies == 0 {
			if err := sqlkit.FillVisit(ctx, sendingTx{tx: tx, t: t}, c, study.id); err != nil {
				return err
			}
		}
		if err := sqlkit.ForgetReservations(ctx, sendingTx{tx: tx, t: t}, c); err != nil {
			return err
		}
		// The series' search row: made with the series, and changed by a file
		// with a lower SOP Instance UID than the one its values came from.
		if newSeries || !c.Search.IsZero() {
			if err := sqlkit.WriteSearch(ctx, sendingTx{tx: tx, t: t}, seriesID, c.Search, search.Lowest); err != nil {
				return err
			}
		}
		profiles, err := sqlkit.ProfileVersionIDs(ctx, sendingTx{tx: tx, t: t}, c.Instances)
		if err != nil {
			return err
		}
		// This reception's rows cannot change under the commit: a claim of
		// the reception holds its row FOR SHARE, and a step that releases
		// its claims FOR NO KEY UPDATE, both of which wait for this one.
		type held struct {
			held, mine bool
			archived   tenant.SHA256
		}
		rows, err := tx.Query(ctx, `SELECT sop_instance_uid, true, reception_id = $2, coalesce(archived_sha256, sha256) FROM instances
			WHERE sop_instance_uid = ANY($1::text[])
			UNION ALL SELECT sop_instance_uid, false, reception_id = $2, sha256 FROM instance_claims
			WHERE sop_instance_uid = ANY($1::text[])`, uids, c.ReceptionID)
		got, err := collect(rows, err, func(row scanner) (struct {
			uid string
			h   held
		}, error) {
			var r struct {
				uid string
				h   held
			}
			var archived []byte
			err := row.Scan(&r.uid, &r.h.held, &r.h.mine, &archived)
			r.h.archived = sqlkit.ToSHA256(archived)
			return r, err
		})
		if err != nil {
			return err
		}
		byUID := make(map[string]held, len(got))
		for _, r := range got {
			byUID[r.uid] = r.h
		}
		var offs, lens, sizes, pvs, crcs []int64
		var risks []bool
		var sums [][]byte
		var confirm []string
		// Each instance confirmed with its received checksum, the claim's,
		// the key of the received file an import's arrival names.
		var confirmed []sqlkit.ArchivedFile
		// Each new instance's search row, written with its catalog row.
		var searched []sqlkit.InstanceSearch
		var newBytes int64
		// newPlain counts the new instances recording no profile version: the
		// series and its study are then archived as received (as_received).
		var newPlain int64
		// newJoined and newKept count the new instances joined to their
		// archived study and the UIDs they kept (tenant.Reception.Joined).
		var newJoined, newKept int64
		for _, in := range c.Instances {
			h, found := byUID[in.SOPInstanceUID]
			if found && h.held && h.mine && h.archived == in.ArchivedSHA256 {
				continue // confirmed by this reception before: a commit written again
			}
			if !found || h.held || !h.mine {
				return tenant.Precondition("an instance confirmed is not claimed by this reception")
			}
			confirm = append(confirm, in.SOPInstanceUID)
			confirmed = append(confirmed, sqlkit.ArchivedFile{UID: in.SOPInstanceUID, Sum: h.archived})
			searched = append(searched, sqlkit.InstanceSearch{UID: in.SOPInstanceUID, Row: in.Search})
			offs, lens, sizes = append(offs, in.Offset), append(lens, in.Length), append(sizes, in.Size)
			sums = append(sums, sumBytes(in.ArchivedSHA256))
			crcs = append(crcs, crcColumn(in.CRC32))
			pvs = append(pvs, profiles[in.Profile])
			if profiles[in.Profile] == 0 {
				newPlain++
			}
			risks = append(risks, in.PixelRiskAccepted)
			newBytes += in.Size
			if in.KeptUIDs > 0 {
				newJoined, newKept = newJoined+1, newKept+int64(in.KeptUIDs)
			}
		}
		var newInstances int64
		if len(confirm) > 0 {
			query, args := confirmSQL, []any{seriesID, micros(c.At), confirm, offs, lens, sizes, sums,
				c.ReceptionID, c.StudyUID, c.SeriesUID, crcs}
			if len(profiles) > 0 {
				query, args = confirmDeidentifiedSQL, append(args, pvs, risks)
			}
			rows, err := tx.Query(ctx, query, args...)
			done, err := collect(rows, err, func(row scanner) (string, error) {
				var u string
				err := row.Scan(&u)
				return u, err
			})
			if err != nil {
				return err
			}
			if len(done) != len(confirm) {
				return tenant.Precondition("an instance confirmed was claimed in another study or series")
			}
			newInstances = int64(len(done))
			if _, err := tx.Exec(ctx, `INSERT INTO reception_series (reception_id, series_id, instances, bytes) VALUES ($1, $2, $3, $4)
				ON CONFLICT (reception_id, series_id) DO UPDATE SET instances = reception_series.instances + excluded.instances,
				bytes = reception_series.bytes + excluded.bytes`, c.ReceptionID, seriesID, newInstances, newBytes); err != nil {
				return err
			}
			if err := sqlkit.WriteArchivedInstanceSearch(ctx, sendingTx{tx: tx, t: t}, seriesID, searched); err != nil {
				return err
			}
		}
		// The retention start an import gave, read before the outcome of its
		// files decides their arrivals.
		started, err := importSending().ImportRetentionStart(ctx, sendingTx{tx: tx}, c.ReceptionID, newSeries)
		if err != nil {
			return err
		}
		// The outcome of an import's files among those confirmed, in this
		// transaction (tenant.Importing); its events are written last.
		importEvents, err := importSending().ImportArchived(ctx, sendingTx{tx: tx}, c.ReceptionID, confirmed, c.At)
		if err != nil {
			return err
		}
		// The rejection notes archived by this commit, with it, so a note
		// archived is never one the runner does not know of.
		notes, refused, err := importSending().RecordRejectionNotes(ctx, sendingTx{tx: tx}, c, receiver, confirmed)
		if err != nil {
			return err
		}
		importEvents = append(append(importEvents, notes...), filled...)
		// What defacing did to the series, with the instances it did it to.
		if err := importSending().KeepSeriesDefacingInTx(ctx, sendingTx{tx: tx}, c); err != nil {
			return err
		}
		if err := addToCatalog(ctx, tx, c, study, seriesID, newSeries, newInstances, newBytes, newPlain); err != nil {
			return err
		}
		// Looked for once the series' row is locked (addToCatalog updated it):
		// a repair recorded meanwhile locks that row too, so this commit
		// either waited for it and sees its hold, or the repair waits for
		// this commit and reads the series as it leaves it.
		if !newSeries {
			if err := (sqlkit.Sending{D: sendingDialect}).CheckRepairHold(ctx, sendingTx{tx: tx, t: t}, c.SeriesUID, c.At); err != nil {
				return err
			}
		}
		// A series given more instances holds objects no recorded read covered.
		if !newSeries && newInstances > 0 {
			if err := sqlkit.ForgetVerifiedInTx(ctx, sendingTx{tx: tx, t: t}, c.Storage, c.SeriesUID); err != nil {
				return err
			}
		}
		// The metadata file's digest, kept with the manifest's it was
		// written with.
		if err := sqlkit.SetSidecarInTx(ctx, sendingTx{tx: tx}, c.SeriesUID, c.ManifestSHA256, c.SidecarSHA256); err != nil {
			return err
		}
		// The series' copies on the storage's replicas, queued in the
		// commit's transaction so a crash after it forgets none; their rows
		// are locked after the series', as a correction's publish locks them.
		if err := importSending().QueueReplicaCopies(ctx, sendingTx{tx: tx}, c.Storage, c.SeriesUID, c.At); err != nil {
			return err
		}
		// A new series joins its study's retention: its times are stored
		// again in the commit's transaction (tenant.Retention).
		if err := importSending().CommitRetention(ctx, sendingTx{tx: tx}, c, newSeries, started); err != nil {
			return err
		}
		// A held target's new series owes its holds' records to its storage.
		if err := importSending().CommitHolds(ctx, sendingTx{tx: tx}, c, newSeries); err != nil {
			return err
		}
		if newInstances > 0 {
			if err := importSending().LowerCreated(ctx, sendingTx{tx: tx}, c.At, seriesID, study.id, study.patientID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE receptions SET files_archived = files_archived + $1, bytes_archived = bytes_archived + $2,
			files_joined = files_joined + $3, uids_kept = uids_kept + $4 WHERE id = $5`,
			newInstances, newBytes, newJoined, newKept, c.ReceptionID); err != nil {
			return err
		}
		// The reception's progress, when its archived counts moved and an
		// event is due (sqlkit.ReceptionProgress), written last with the
		// import jobs' events, when the feed's lock is taken.
		if newInstances > 0 {
			ev, err := sqlkit.ReceptionProgress(ctx, sendingTx{tx: tx}, sendingDialect, c.ReceptionID, micros(c.At),
				func() (tenant.Reception, error) { return receptionInTx(ctx, tx, c.ReceptionID, "") })
			if err != nil {
				return err
			}
			importEvents = append(importEvents, ev...)
		}
		seriesList := int64(0)
		if newSeries {
			seriesList = 1
		}
		if study.newPatients+study.newStudies+seriesList+newInstances > 0 {
			if _, err := tx.Exec(ctx, `UPDATE catalog_totals SET patients = patients + $1, studies = studies + $2,
				series = series + $3, instances = instances + $4 WHERE only_row`,
				study.newPatients, study.newStudies, seriesList, newInstances); err != nil {
				return err
			}
		}
		// The storage's total, a row of its own (storage_totals), last
		// with the catalog's, among the totals the package locks last.
		if newBytes > 0 {
			if _, err := tx.Exec(ctx, `INSERT INTO storage_totals (storage, bytes) VALUES ($1, $2)
				ON CONFLICT (storage) DO UPDATE SET bytes = storage_totals.bytes + excluded.bytes`, c.Storage, newBytes); err != nil {
				return err
			}
		}
		var sum []byte
		out = tenant.Series{PatientLabel: c.PatientLabel, StudyLabel: c.StudyLabel, Label: c.SeriesLabel,
			StudyUID: c.StudyUID, SeriesUID: c.SeriesUID, Storage: c.Storage}
		if err := tx.QueryRow(ctx, `SELECT instances, bytes, manifest_sha256 FROM series WHERE id = $1`, seriesID).
			Scan(&out.Instances, &out.Bytes, &sum); err != nil {
			return err
		}
		out.ManifestSHA256 = sqlkit.ToSHA256(sum)
		if err := writeEvents(ctx, tx, importEvents...); err != nil {
			return err
		}
		// The audit entries of the notes the commit ignored, after the
		// events, as every change writes its entry.
		for _, a := range refused {
			if err := t.audited(ctx, tx, a, nil); err != nil {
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
// they hold empty, locking each row in this one order (series, study, the
// study's modalities, patient), which every commit keeps, so two commits
// never wait for each other in a cycle: two commits into one study wait
// at the study's row before either inserts a modality, whose unique key
// would otherwise make the second wait for the first while holding what
// the first needs. A row's update time moves only when instances are
// added.
func addToCatalog(ctx context.Context, tx pgx.Tx, c tenant.SeriesCommit, study studyRow, seriesID int64, newSeries bool,
	newInstances, newBytes, newPlain int64) error {
	v := c.Values
	var modality string
	if err := tx.QueryRow(ctx, `UPDATE series SET instances = instances + $1, bytes = bytes + $2,
		manifest_sha256 = coalesce($3, manifest_sha256), updated = CASE WHEN $1 > 0 THEN greatest(updated, $4) ELSE updated END,
		modality = CASE WHEN modality = '' THEN $5 ELSE modality END,
		description_folded = CASE WHEN series_description = '' THEN $6 ELSE description_folded END,
		series_description = CASE WHEN series_description = '' THEN $7 ELSE series_description END,
		series_number = coalesce(series_number, $8),
		as_received = as_received OR $9 > 0
		WHERE id = $10 RETURNING modality`,
		newInstances, newBytes, nullSum(c.ManifestSHA256), micros(c.At), v.Modality, tenant.FoldDescription(v.SeriesDescription),
		v.SeriesDescription, seriesNumber(v), newPlain, seriesID).Scan(&modality); err != nil {
		return err
	}
	newSeriesCount := int64(0)
	if newSeries {
		newSeriesCount = 1
	}
	if _, err := tx.Exec(ctx, `UPDATE studies SET series_count = series_count + $1, instance_count = instance_count + $2,
		bytes = bytes + $3, updated = CASE WHEN $2 > 0 THEN greatest(updated, $4) ELSE updated END,
		study_date = CASE WHEN study_date = '' THEN $5 ELSE study_date END,
		as_received = as_received OR $6 > 0 WHERE id = $7`,
		newSeriesCount, newInstances, newBytes, micros(c.At), v.StudyDate, newPlain, study.id); err != nil {
		return err
	}
	if modality != "" {
		if _, err := tx.Exec(ctx, `INSERT INTO study_modalities (study_id, modality, created) VALUES ($1, $2, $3)
			ON CONFLICT DO NOTHING`, study.id, modality, study.created); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `UPDATE patients SET study_count = study_count + $1, instance_count = instance_count + $2,
		bytes = bytes + $3, updated = CASE WHEN $2 > 0 THEN greatest(updated, $4) ELSE updated END WHERE id = $5`,
		study.newStudies, newInstances, newBytes, micros(c.At), study.patientID)
	return err
}

// FillSeriesValues implements tenant.SeriesValueFill, by addToCatalog with no
// instance added, so the rule of the values a row keeps is the commit's
// own, and the rows are locked in its order.
func (t *Tenant) FillSeriesValues(ctx context.Context, seriesUID string, v tenant.SeriesValues) error {
	if err := tenant.ValidateFillSeriesValues(seriesUID, v); err != nil {
		return err
	}
	return t.pipe(ctx, "the series' values cannot be filled in", func(tx pgx.Tx) error {
		var seriesID int64
		var study studyRow
		found, err := findOne(ctx, tx, `SELECT sc.id, se.id, se.patient_id, se.created FROM series AS sc
			JOIN studies AS se ON se.id = sc.study_id WHERE sc.series_uid = $1`, []any{seriesUID},
			&seriesID, &study.id, &study.patientID, &study.created)
		if err != nil {
			return err
		}
		if !found {
			return fault.New(fault.NotFound, "no series holds the series")
		}
		return addToCatalog(ctx, tx, tenant.SeriesCommit{Values: v}, study, seriesID, false, 0, 0, 0)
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
