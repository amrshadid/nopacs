// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The writes of a build into its shadow (tenant.Rebuilding's RebuildSeries),
// and what the worker asks of the shadow before a series' first write.

// RebuildSeries implements tenant.Rebuilding.
func (k Rebuild) RebuildSeries(ctx context.Context, w tenant.RebuildSeriesWrite) (tenant.RebuildProgress, error) {
	if err := w.Validate(); err != nil {
		return tenant.RebuildProgress{}, err
	}
	r, err := k.unitJob(ctx, w.Fence)
	if err != nil {
		return tenant.RebuildProgress{}, err
	}
	scratch := r.rebuild.Scratch
	if err := k.Shadow.Open(ctx, scratch); err != nil {
		return tenant.RebuildProgress{}, err
	}
	var out tenant.RebuildProgress
	err = k.Host.Write(ctx, "the series cannot be written to the shadow", func(tx SendingTx) error {
		_, st, err := k.buildIn(ctx, tx, w.Fence)
		if err != nil {
			return err
		}
		if st.Complete {
			return tenant.Precondition("the build is complete")
		}
		if st.Cursor != w.From {
			return tenant.RebuildMoved()
		}
		p := k.Shadow.Prefix(scratch)
		if w.Series != nil {
			if err := k.writeSeries(ctx, tx, p, w); err != nil {
				return err
			}
		}
		next := w.From
		if w.Done {
			next.After, next.Partial, next.PartialUID = w.Key, "", ""
		} else {
			next.Partial = w.Key
			if n := len(w.Instances); n > 0 {
				next.PartialUID = w.Instances[n-1].SOPInstanceUID
			}
		}
		met := int64(0)
		if w.From.Partial != w.Key {
			met = 1
		}
		if _, err := tx.Exec(ctx, `UPDATE `+p+`rebuild_state SET after_key = ?, partial_key = ?, partial_uid = ?, series = series + ?,
			left_out = left_out + ?, left_out_bytes = left_out_bytes + ?`, next.After, next.Partial, next.PartialUID, met, w.LeftOut,
			w.LeftOutBytes); err != nil {
			return err
		}
		if err := addShadowTallies(ctx, tx, p, w.Tallies); err != nil {
			return err
		}
		out, err = k.stateIn(ctx, tx, scratch)
		return err
	})
	return out, err
}

// ShadowHolder implements tenant.Rebuilding.
func (k Rebuild) ShadowHolder(ctx context.Context, fence tenant.WorkFence, uids []string) (string, error) {
	if err := fence.Validate(); err != nil {
		return "", err
	}
	if err := tenant.ValidateShadowUIDs(uids); err != nil {
		return "", err
	}
	r, err := k.unitJob(ctx, fence)
	if err != nil {
		return "", err
	}
	scratch := r.rebuild.Scratch
	if err := k.Shadow.Open(ctx, scratch); err != nil {
		return "", err
	}
	p := k.Shadow.Prefix(scratch)
	marks := strings.TrimSuffix(strings.Repeat("?, ", len(uids)), ", ")
	args := make([]any, len(uids))
	for i, u := range uids {
		args[i] = u
	}
	var out string
	err = k.Host.Write(ctx, "the shadow cannot be read", func(tx SendingTx) error {
		out = ""
		if _, _, err := k.buildIn(ctx, tx, fence); err != nil {
			return err
		}
		// The shadow's unique index of SOP Instance UIDs answers each, then
		// the series' key.
		_, err := tx.QueryRow(ctx, `SELECT c.storage FROM `+p+`instances AS i JOIN `+p+`series AS c ON c.id = i.series_id
			WHERE i.sop_instance_uid IN (`+marks+`) LIMIT 1`, args, &out)
		return err
	})
	return out, err
}

// addShadowTallies adds tallies to the build's, each key once.
func addShadowTallies(ctx context.Context, tx SendingTx, p string, tallies map[string]int64) error {
	keys := make([]string, 0, len(tallies))
	for key := range tallies {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		changed, err := tx.Exec(ctx, `UPDATE `+p+`rebuild_tallies SET count = count + ? WHERE tally = ?`, tallies[key], key)
		if err != nil {
			return err
		}
		if changed == 0 {
			if _, err := tx.Exec(ctx, `INSERT INTO `+p+`rebuild_tallies (tally, count) VALUES (?, ?)`, key, tallies[key]); err != nil {
				return err
			}
		}
	}
	return nil
}

// elsewhere returns the refusal of a series whose series or instance (cause)
// a series of the shadow on the storage held holds, with ErrOtherStorage
// beside it when that storage is not the series' own.
func elsewhere(cause error, held, storage, message string) error {
	if held != storage {
		cause = errors.Join(cause, tenant.ErrOtherStorage)
	}
	return fault.Wrap(fault.Conflict, cause, message)
}

// writeSeries writes a series' patient, study and series rows into the shadow
// when they are not there, and the write's instances. Each row is looked
// for before it is written, so a label, a series or an instance another
// row holds is refused before anything of the write is made: the unit is
// the shadow's one writer, so what it read stays true to its commit.
func (k Rebuild) writeSeries(ctx context.Context, tx SendingTx, p string, w tenant.RebuildSeriesWrite) error {
	s := w.Series
	continuing := w.From.Partial == w.Key
	var seriesID int64
	var heldOn string
	found, err := tx.QueryRow(ctx, `SELECT id, storage FROM `+p+`series WHERE series_uid = ?`, []any{s.SeriesUID}, &seriesID, &heldOn)
	if err != nil {
		return err
	}
	switch {
	case found && !continuing:
		return elsewhere(tenant.ErrSeriesElsewhere, heldOn, s.Storage, "another series of the shadow holds the series")
	case !found && continuing:
		return tenant.Precondition("the series written in part is not in the shadow")
	case !found:
		patient, err := k.shadowPatient(ctx, tx, p, s)
		if err != nil {
			return err
		}
		study, err := k.shadowStudy(ctx, tx, p, s, patient)
		if err != nil {
			return err
		}
		if seriesID, err = k.shadowSeries(ctx, tx, p, s, study); err != nil {
			return err
		}
		if err := k.writeShadowDefacingInTx(ctx, tx, p, s); err != nil {
			return err
		}
	}
	profiles := map[tenant.ProfileRef]int64{}
	for _, in := range w.Instances {
		var holder string
		taken, err := tx.QueryRow(ctx, `SELECT c.storage FROM `+p+`instances AS i JOIN `+p+`series AS c ON c.id = i.series_id
			WHERE i.sop_instance_uid = ?`, []any{in.SOPInstanceUID}, &holder)
		if err != nil {
			return err
		}
		if taken {
			return elsewhere(tenant.ErrInstanceElsewhere, holder, s.Storage, "another series of the shadow holds an instance of the series")
		}
		var profile any
		if !in.Profile.IsZero() {
			id, ok := profiles[in.Profile]
			if !ok {
				has, err := tx.QueryRow(ctx, `SELECT id FROM profile_versions WHERE name = ? AND version = ?`,
					[]any{in.Profile.Name, in.Profile.Version}, &id)
				if err != nil {
					return err
				}
				if !has {
					return fault.Wrap(fault.Precondition, tenant.ErrProfileUnknown, "the tenant has no profile version "+in.Profile.String())
				}
				profiles[in.Profile] = id
			}
			profile = id
		}
		key := in.Key
		if plain, err := layout.InstanceKey(s.Path, in.SOPInstanceUID); err == nil && plain == key {
			key = ""
		}
		var archived any
		if in.ArchivedSHA256 != in.ReceivedSHA256 {
			archived = in.ArchivedSHA256[:]
		}
		// An accepted pixel risk comes back from the metadata with the
		// instance, so a catalog made again never lets a sender send what
		// the one before refused (tenant.SendRefusal).
		if _, err := tx.Exec(ctx, `INSERT INTO `+p+`instances (series_id, sop_instance_uid, reception_id, sha256, archived_sha256,
			storage_key, byte_offset, byte_length, size, held_at, profile_version_id, pixel_risk_accepted)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			seriesID, in.SOPInstanceUID, in.Reception, in.ReceivedSHA256[:], archived, key, in.Offset, in.Length, in.Size,
			k.D.Time(in.HeldAt), profile, k.D.Bool(in.PixelRiskAccepted)); err != nil {
			return err
		}
		// What the instance's search row will hold, kept until the
		// activation, as the series' row is (shadowSeries).
		text, err := json.Marshal(in.Search)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO `+p+`search_shadow_instances (sop_instance_uid, content) VALUES (?, ?)
			ON CONFLICT (sop_instance_uid) DO UPDATE SET content = excluded.content`, in.SOPInstanceUID, string(text)); err != nil {
			return err
		}
	}
	return nil
}

// shadowRow is a row of the shadow a series is written under: its integer id
// and its stable id.
type shadowRow struct {
	id  int64
	ref string
}

// shadowRef returns the stable id a row the shadow makes takes: the one the
// series' metadata names (tenant.RebuiltSeries.IDs), or a new one when it names
// none, or names one another row of table holds already (a metadata file
// copied by hand under other labels), so the unique index of ids never fails
// a build.
func shadowRef(ctx context.Context, tx SendingTx, p, table, named string, fresh func() string) (string, error) {
	if named == "" {
		return fresh(), nil
	}
	// #nosec G202 -- p and table are constants of this file.
	taken, err := tx.QueryRow(ctx, `SELECT 1 FROM `+p+table+` WHERE ref = ?`, []any{named}, new(int))
	if err != nil || !taken {
		return named, err
	}
	return fresh(), nil
}

// shadowPatient finds or makes the series' patient in the shadow. Of the
// series of one patient, the first written gives the patient its id: every
// series' metadata names the same one, as the commit that wrote each checked
// (tenant.SeriesCommit.IDs).
func (k Rebuild) shadowPatient(ctx context.Context, tx SendingTx, p string, s *tenant.RebuiltSeries) (shadowRow, error) {
	folded := label.Fold(s.Path.Patient)
	var row shadowRow
	var held string
	found, err := tx.QueryRow(ctx, `SELECT id, label, ref FROM `+p+`patients WHERE folded = ?`, []any{folded}, &row.id, &held, &row.ref)
	if err != nil {
		return row, err
	}
	if found {
		if held != s.Path.Patient {
			return row, tenant.LabelConflictError("patient", tenant.FaultCaseCollision)
		}
		return row, nil
	}
	if row.ref, err = shadowRef(ctx, tx, p, "patients", s.IDs.Patient, tenant.NewPatientID); err != nil {
		return row, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO `+p+`patients (label, folded, created, updated, ref) VALUES (?, ?, ?, ?, ?)`,
		s.Path.Patient, folded, k.D.Time(s.Created), k.D.Time(s.Updated), row.ref); err != nil {
		return row, err
	}
	if _, err := tx.QueryRow(ctx, `SELECT id FROM `+p+`patients WHERE folded = ?`, []any{folded}, &row.id); err != nil {
		return row, err
	}
	return row, nil
}

// shadowStudy finds or makes the series' study in the shadow, under
// its patient, refusing a study of another patient, label or storage.
// A study's receiver and route are those of the reception that made it
// in the catalog in use, the first to commit into it, and every series'
// metadata names them as its study's: a commit that meets the study already
// made writes them from the catalog, and one that made its metadata before
// another commit made the study is refused (tenant.ErrCatalogIDsMoved) and
// writes it again from the catalog. So whichever series' metadata the shadow
// takes them from, they are the catalog's, even when a series held earlier
// committed after the study was made; the shadow's study takes those of the
// series of the earliest created time met so far, its created time the mark
// (finishShadow sets it again from the series). Two series created in the
// same microsecond keep the first written.
func (k Rebuild) shadowStudy(ctx context.Context, tx SendingTx, p string, s *tenant.RebuiltSeries, patient shadowRow) (shadowRow, error) {
	var row shadowRow
	patientID := patient.id
	var heldPatient int64
	var heldLabel, storage, date string
	var created DBTime
	found, err := tx.QueryRow(ctx, `SELECT id, patient_id, label, storage, study_date, created, ref FROM `+p+`studies WHERE study_uid = ?`,
		[]any{s.StudyUID}, &row.id, &heldPatient, &heldLabel, &storage, &date, &created, &row.ref)
	if err != nil {
		return row, err
	}
	id := row.id
	route, err := ReceptionRouteText(s.Route)
	if err != nil {
		return row, err
	}
	if found {
		switch {
		case heldPatient != patientID:
			return row, tenant.LabelConflictError("patient", tenant.FaultTwoPatientsForOneStudy)
		case heldLabel != s.Path.Study:
			return row, tenant.LabelConflictError("study", tenant.FaultHeldByAnotherStudy)
		case storage != s.Storage:
			return row, elsewhere(tenant.ErrSeriesElsewhere, storage, s.Storage, "another storage holds a series of the study")
		}
		if date == "" && s.Values.StudyDate != "" {
			if _, err := tx.Exec(ctx, `UPDATE `+p+`studies SET study_date = ? WHERE id = ?`, s.Values.StudyDate, id); err != nil {
				return row, err
			}
		}
		if s.Visit > 0 {
			if _, err := tx.Exec(ctx, `UPDATE `+p+`studies SET visit_number = ? WHERE id = ? AND visit_number = 0`, s.Visit, id); err != nil {
				return row, err
			}
		}
		if s.Created.Before(created.T) {
			if _, err := tx.Exec(ctx, `UPDATE `+p+`studies SET receiver = ?, route = ?, calling_ae = ?, called_ae = ?, created = ? WHERE id = ?`,
				s.StudyReceiver, route, s.Route.CallingAE, s.Route.CalledAE, k.D.Time(s.Created), id); err != nil {
				return row, err
			}
		}
		return row, nil
	}
	folded := label.Fold(s.Path.Study)
	var held string
	taken, err := tx.QueryRow(ctx, `SELECT label FROM `+p+`studies WHERE patient_id = ? AND folded = ?`, []any{patientID, folded}, &held)
	if err != nil {
		return row, err
	}
	if taken {
		if held == s.Path.Study {
			return row, tenant.LabelConflictError("study", tenant.FaultHeldByAnotherStudy)
		}
		return row, tenant.LabelConflictError("study", tenant.FaultCaseCollision)
	}
	if row.ref, err = shadowRef(ctx, tx, p, "studies", s.IDs.Study, tenant.NewStudyID); err != nil {
		return row, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO `+p+`studies (study_uid, patient_id, label, folded, storage, created, patient_label,
		patient_folded, study_date, receiver, updated, route, calling_ae, called_ae, ref, patient_ref, visit_number)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		s.StudyUID, patientID, s.Path.Study, folded, s.Storage, k.D.Time(s.Created), s.Path.Patient, label.Fold(s.Path.Patient),
		s.Values.StudyDate, s.StudyReceiver, k.D.Time(s.Updated), route, s.Route.CallingAE, s.Route.CalledAE, row.ref, patient.ref,
		s.Visit); err != nil {
		return row, err
	}
	if _, err := tx.QueryRow(ctx, `SELECT id FROM `+p+`studies WHERE study_uid = ?`, []any{s.StudyUID}, &row.id); err != nil {
		return row, err
	}
	return row, nil
}

// shadowSeries makes the series' row in the shadow, under its study, with
// the series' id its metadata names (or a new one) and its parents' copied.
func (k Rebuild) shadowSeries(ctx context.Context, tx SendingTx, p string, s *tenant.RebuiltSeries, study shadowRow) (int64, error) {
	studyID := study.id
	var patientRef string
	if _, err := tx.QueryRow(ctx, `SELECT patient_ref FROM `+p+`studies WHERE id = ?`, []any{studyID}, &patientRef); err != nil {
		return 0, err
	}
	folded := label.Fold(s.Path.Series)
	var held string
	taken, err := tx.QueryRow(ctx, `SELECT label FROM `+p+`series WHERE study_id = ? AND folded = ?`, []any{studyID, folded}, &held)
	if err != nil {
		return 0, err
	}
	if taken {
		if held == s.Path.Series {
			return 0, tenant.LabelConflictError("series", tenant.FaultHeldByAnotherSeries)
		}
		return 0, tenant.LabelConflictError("series", tenant.FaultCaseCollision)
	}
	ref, err := shadowRef(ctx, tx, p, "series", s.IDs.Series, tenant.NewSeriesID)
	if err != nil {
		return 0, err
	}
	var manifest any
	if !s.ManifestSHA256.IsZero() {
		manifest = s.ManifestSHA256[:]
	}
	var number any
	if s.Values.HasSeriesNumber {
		number = s.Values.SeriesNumber
	}
	if _, err := tx.Exec(ctx, `INSERT INTO `+p+`series (study_id, series_uid, label, folded, instances, bytes, manifest_sha256,
		created, updated, patient_label, patient_folded, study_label, study_folded, storage, modality, series_description,
		description_folded, series_number, receiver, study_uid, ref, patient_ref, study_ref, run_base, run_number)
		VALUES (?, ?, ?, ?, 0, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		studyID, s.SeriesUID, s.Path.Series, folded, manifest, k.D.Time(s.Created), k.D.Time(s.Updated), s.Path.Patient,
		label.Fold(s.Path.Patient), s.Path.Study, label.Fold(s.Path.Study), s.Storage, s.Values.Modality,
		s.Values.SeriesDescription, tenant.FoldDescription(s.Values.SeriesDescription), number, s.Receiver, s.StudyUID,
		ref, patientRef, study.ref, s.Run.Base, s.Run.Number); err != nil {
		return 0, err
	}
	var id int64
	if _, err := tx.QueryRow(ctx, `SELECT id FROM `+p+`series WHERE series_uid = ?`, []any{s.SeriesUID}, &id); err != nil {
		return 0, err
	}
	// What the series' search row will hold, kept until the activation, with
	// the values of the tenant's extra attributes read from its header now:
	// the header is not kept, and no attribute is added while a rebuild runs.
	extras, err := writtenExtras(ctx, tx)
	if err != nil {
		return 0, err
	}
	text, err := json.Marshal(s.Search.WithExtras(extras))
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO `+p+`search_shadow (series_uid, content) VALUES (?, ?)
		ON CONFLICT (series_uid) DO UPDATE SET content = excluded.content`, s.SeriesUID, string(text)); err != nil {
		return 0, err
	}
	return id, nil
}
