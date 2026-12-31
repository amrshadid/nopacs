// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	corr "github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// targetSeries is one series of a correction's target as the catalog holds it.
type targetSeries struct {
	id, studyID                  int64
	seriesUID, studyUID, storage string
	path                         label.Path
	instances, bytes             int64
}

// targetRows is what a correction's target covers in the catalog, and what
// a delete of it hides: patientGone, the studies and the series removed
// whole, or one instance of a series that stays.
type targetRows struct {
	level       string
	patientID   int64
	patientGone bool
	studyID     int64
	studiesGone []int64
	seriesList  []targetSeries
	instance    *targetInstance
	// scope selects the target's series from series AS s, with scopeArg: a
	// statement over a patient of many series names them by this, never by
	// a list of every id.
	scope    string
	scopeArg any
}

// targetInstance is one instance a delete or replace names: key is its
// object's key, raw the key the catalog holds ("" for the layout's); next
// is, for a replace, the revision it gives it (nextRevision).
type targetInstance struct {
	uid, key, raw, receptionID string
	seriesID, size             int64
	archived, received         tenant.SHA256
	revision, next             int
}

// seriesScope returns the statement fragment that selects r's series' ids,
// and its argument.
func (r targetRows) seriesScope() (string, any) {
	return `(SELECT s.id FROM series AS s WHERE ` + r.scope + `)`, r.scopeArg
}

// instanceKey returns the key of the instance's object: its own when the
// catalog holds one, else the layout's for the series at p.
func instanceKey(storageKey string, p label.Path, uid string) (string, error) {
	if storageKey != "" {
		return storageKey, nil
	}
	return layout.InstanceKey(p, uid)
}

// resolveTarget reads what target covers; NotFound when the catalog holds
// no such patient, study, series or instance. With escalate, a delete of a
// series' last instance is a delete of the series, of a study's last series
// takes the study, and of a patient's last study the patient.
func resolveTarget(ctx context.Context, tx SendingTx, t tenant.CorrectionTarget, escalate bool) (targetRows, error) {
	out := targetRows{level: t.Level()}
	found, err := tx.QueryRow(ctx, `SELECT id FROM patients WHERE folded = ? AND label = ?`, []any{label.Fold(t.Patient), t.Patient},
		&out.patientID)
	if err != nil {
		return out, err
	}
	if !found {
		return out, notFound("the tenant holds no patient with this label")
	}
	where, arg := `s.study_id IN (SELECT id FROM studies WHERE patient_id = ?)`, any(out.patientID)
	if t.Study != "" {
		found, err := tx.QueryRow(ctx, `SELECT id FROM studies WHERE patient_id = ? AND folded = ? AND label = ?`,
			[]any{out.patientID, label.Fold(t.Study), t.Study}, &out.studyID)
		if err != nil {
			return out, err
		}
		if !found {
			return out, notFound("the tenant holds no study with this label")
		}
		where, arg = `s.study_id = ?`, out.studyID
	}
	if t.Series != "" {
		var id int64
		found, err := tx.QueryRow(ctx, `SELECT id FROM series WHERE study_id = ? AND folded = ? AND label = ?`,
			[]any{out.studyID, label.Fold(t.Series), t.Series}, &id)
		if err != nil {
			return out, err
		}
		if !found {
			return out, notFound("the tenant holds no series with this label")
		}
		where, arg = `s.id = ?`, id
	}
	out.scope, out.scopeArg = where, arg
	err = tx.Query(ctx, `SELECT s.id, s.study_id, s.series_uid, s.study_uid, s.storage, s.patient_label, s.study_label,
		s.label, s.instances, s.bytes FROM series AS s WHERE `+where+` ORDER BY s.storage, s.series_uid`, []any{arg},
		func(r Row) error {
			var s targetSeries
			err := r.Scan(&s.id, &s.studyID, &s.seriesUID, &s.studyUID, &s.storage, &s.path.Patient, &s.path.Study, &s.path.Series,
				&s.instances, &s.bytes)
			out.seriesList = append(out.seriesList, s)
			return err
		})
	if err != nil {
		return out, err
	}
	if len(out.seriesList) == 0 {
		return out, notFound("the target holds no series")
	}
	if t.Instance != "" {
		s := out.seriesList[0]
		in := targetInstance{uid: t.Instance, seriesID: s.id}
		var key string
		var archived, received []byte
		found, err := tx.QueryRow(ctx, `SELECT storage_key, size, sha256, archived_sha256, reception_id FROM instances
			WHERE series_id = ? AND sop_instance_uid = ?`, []any{s.id, t.Instance}, &key, &in.size, &received, &archived, &in.receptionID)
		if err != nil {
			return out, err
		}
		if !found {
			return out, notFound("the series holds no instance with this id")
		}
		in.received, in.archived = ToSHA256(received), ToSHA256(archived)
		if in.archived.IsZero() {
			in.archived = in.received
		}
		in.revision, in.raw = tenant.RevisionOfKey(key), key
		if in.key, err = instanceKey(key, s.path, t.Instance); err != nil {
			return out, fault.Wrap(fault.Internal, err, "an instance's key cannot be made")
		}
		out.instance = &in
		if !escalate || s.instances > 1 {
			return out, nil
		}
		out.level, out.instance = corr.LevelSeries, nil
		out.scope, out.scopeArg = `s.id = ?`, s.id
	}
	if !escalate {
		return out, nil
	}
	return out, out.escalate(ctx, tx)
}

// escalate fills what a delete removes whole: the target's series, and each
// study left with none, and the patient left with none.
func (r *targetRows) escalate(ctx context.Context, tx SendingTx) error {
	gone := map[int64]int64{}
	for _, s := range r.seriesList {
		gone[s.studyID]++
	}
	left := int64(0)
	err := tx.Query(ctx, `SELECT id, series_count FROM studies WHERE patient_id = ? ORDER BY id`, []any{r.patientID},
		func(row Row) error {
			var id, n int64
			if err := row.Scan(&id, &n); err != nil {
				return err
			}
			if g, ok := gone[id]; ok && g >= n {
				r.studiesGone = append(r.studiesGone, id)
				return nil
			}
			left++
			return nil
		})
	if err != nil {
		return err
	}
	r.patientGone = left == 0
	return nil
}

// counts are what a delete of r removes.
func (r targetRows) counts() tenant.CorrectionCounts {
	var c tenant.CorrectionCounts
	if r.instance != nil {
		return tenant.CorrectionCounts{Instances: 1, Bytes: r.instance.size}
	}
	if r.patientGone {
		c.Patients = 1
	}
	c.Studies, c.Series = int64(len(r.studiesGone)), int64(len(r.seriesList))
	for _, s := range r.seriesList {
		c.Instances += s.instances
		c.Bytes += s.bytes
	}
	return c
}

// storages are the names of the storages r's series are on, in order.
func (r targetRows) storages() []string {
	var out []string
	for _, s := range r.seriesList {
		if len(out) == 0 || out[len(out)-1] != s.storage {
			out = append(out, s.storage)
		}
	}
	return out
}

// existingCorrection returns the id of the correction a repeated request
// answers, or "". A relabel asked again answers only one that is prepared
// or committed: one purged or abandoned is done, and the same move asked
// later (back and forth) is a new relabel.
func existingCorrection(ctx context.Context, tx SendingTx, p tenant.CorrectionPrepare) (string, error) {
	var id string
	var err error
	switch p.Kind {
	case corr.KindDelete, corr.KindEdit, corr.KindMove:
		// A token is of one kind's preview: one of another kind never
		// answers this request.
		_, err = tx.QueryRow(ctx, `SELECT id FROM corrections WHERE confirm_token = ? AND kind = ?`, []any{p.Confirm, string(p.Kind)}, &id)
	case corr.KindReplace:
		_, err = tx.QueryRow(ctx, `SELECT id FROM corrections WHERE quarantine_id = ? AND kind = 'replace' AND state <> 'abandoned'
			ORDER BY id DESC LIMIT 1`, []any{p.Quarantine}, &id)
	case corr.KindRelabel:
		t := p.Target
		_, err = tx.QueryRow(ctx, `SELECT id FROM corrections WHERE kind = 'relabel' AND state IN ('prepared', 'committed') AND patient_label = ?
			AND study_label = ? AND series_label = ? AND to_label = ? ORDER BY id DESC LIMIT 1`,
			[]any{t.Patient, t.Study, t.Series, p.ToLabel}, &id)
	}
	return id, err
}

// checkReceptions refuses a delete or relabel while a reception of any of
// the target's studies, or of its patient, has not ended: it would commit
// into rows the correction moves.
func (k Sending) checkReceptions(ctx context.Context, tx SendingTx, r targetRows, patient string) error {
	// #nosec G202 -- the scope is a constant of resolveTarget; values are parameters.
	busy, err := exists(ctx, tx, `SELECT 1 FROM receptions WHERE ended = ? AND (patient_label = ? OR study_uid IN
		(SELECT s.study_uid FROM series AS s WHERE `+r.scope+`))`, k.D.Bool(false), patient, r.scopeArg)
	if err != nil {
		return err
	}
	if busy {
		return tenant.Precondition("a reception of the target has not ended")
	}
	return nil
}

// PrepareCorrection implements tenant.Corrections.
func (k Sending) PrepareCorrection(ctx context.Context, p tenant.CorrectionPrepare, audit master.AuditEntry,
	guard tenant.Guard) (tenant.Correction, bool, error) {
	if err := p.Validate(); err != nil {
		return tenant.Correction{}, false, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Correction{}, false, err
	}
	var out tenant.Correction
	var made bool
	err := k.Host.Write(ctx, "the correction cannot be recorded", func(tx SendingTx) error {
		out, made = tenant.Correction{}, false
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		if id, err := existingCorrection(ctx, tx, p); err != nil || id != "" {
			if err != nil {
				return err
			}
			if out, err = k.correctionIn(ctx, tx, id, ""); err != nil {
				return err
			}
			return tx.Audited(ctx, withObject(audit, id), guard)
		}
		if taken, err := exists(ctx, tx, `SELECT 1 FROM corrections WHERE id = ?`, p.ID); err != nil || taken {
			if err != nil {
				return err
			}
			return fault.New(fault.Conflict, "a correction with this id exists")
		}
		if err := k.checkNoRebuild(ctx, tx); err != nil {
			return err
		}
		if err := lockPreparedFor(ctx, tx, p.Kind); err != nil {
			return err
		}
		var err error
		switch p.Kind {
		case corr.KindDelete:
			err = k.prepareDelete(ctx, tx, p)
		case corr.KindRelabel:
			err = k.prepareRelabel(ctx, tx, p)
		case corr.KindEdit:
			err = k.prepareEdit(ctx, tx, p)
		case corr.KindMove:
			err = k.prepareMove(ctx, tx, p)
		default:
			err = k.prepareReplace(ctx, tx, &p)
		}
		if err != nil {
			return err
		}
		if err := checkNoSwitch(ctx, tx, p.ID); err != nil {
			return err
		}
		// A repair puts an object of a series it touches meanwhile: what the
		// correction read of the series would not be what is on the storage.
		if err := k.checkCorrectionNotHeld(ctx, tx, p.ID, p.Now); err != nil {
			return err
		}
		if out, err = k.correctionIn(ctx, tx, p.ID, ""); err != nil {
			return err
		}
		made = true
		return tx.Audited(ctx, withObject(audit, p.ID), guard)
	})
	if err != nil {
		return tenant.Correction{}, false, err
	}
	return out, made, nil
}

// withObject returns a correction's audit entry naming the correction it
// made or answered as its object, when the caller left the object empty:
// the caller makes the entry before the operation id exists, or before it
// knows which correction a repeated request answers.
func withObject(audit master.AuditEntry, id string) master.AuditEntry {
	if audit.Object == "" {
		audit.Object = id
	}
	return audit
}

// insertCorrection writes a correction's row, prepared, and its series.
func (k Sending) insertCorrection(ctx context.Context, tx SendingTx, p tenant.CorrectionPrepare, level string, r targetRows,
	c tenant.CorrectionCounts, newPath func(label.Path) label.Path, in *targetInstance) error {
	var confirm, received, oldSum, newSum any
	if p.Confirm != "" {
		confirm = p.Confirm
	}
	t := p.Target
	key, size, oldRev, newRev := "", int64(0), 0, 0
	if in != nil {
		key, size = in.key, in.size
		oldSum = in.archived[:]
		if p.Kind == corr.KindReplace {
			oldRev, newRev = in.revision, in.next
			newSum = p.NewSHA256[:]
		}
	}
	var restore any
	if len(p.RestoreLine) > 0 {
		restore = p.RestoreLine
	}
	if _, err := tx.Exec(ctx, `INSERT INTO corrections (`+correctionColumns+`, confirm_token, identity_move)
		VALUES (?, ?, ?, 'prepared', '', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, NULL, '', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?,
			?, ?, ?, ?, 0, ?, ?, ?)`,
		p.ID, string(p.Kind), level, tenant.OriginPerson, t.Patient, t.Study, t.Series, t.Instance, p.ToLabel, p.Quarantine,
		p.Reason, p.KeyID, k.D.Time(p.Now), oldRev, newRev, oldSum, newSum, received, p.NewSize, key, size, restore,
		k.D.Bool(false), k.D.Bool(false), c.Patients, c.Studies, c.Series, c.Instances, c.Bytes, superseded(p.Kind, r, c), confirm,
		p.IdentityMove); err != nil {
		return err
	}
	if err := recordTargetIDs(ctx, tx, p); err != nil {
		return err
	}
	for _, s := range r.seriesList {
		np := newPath(s.path)
		if _, err := tx.Exec(ctx, `INSERT INTO correction_series (correction_id, series_uid, study_uid, storage, patient_label,
			study_label, series_label, new_patient, new_study, new_series, instances, bytes, purge_versions)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			p.ID, s.seriesUID, s.studyUID, s.storage, s.path.Patient, s.path.Study, s.path.Series, np.Patient, np.Study, np.Series,
			s.instances, s.bytes, k.D.Bool(p.PurgeVersions[s.storage])); err != nil {
			return err
		}
	}
	return nil
}

// recordTargetIDs records on the correction p prepares the stable ids of its
// target and the rows above it, and of a move's destination, read from the
// catalog it was just checked against: its events name the rows by them
// whatever the labels are when each is written, its purge included, after
// the rows it hid are gone. A request that named its target or destination
// by an id (CorrectionPrepare.TargetID, ToID) is refused, writing nothing,
// unless the row at the labels holds it now: the correction then acts only
// on the row the id named, however the labels moved since it was read.
func recordTargetIDs(ctx context.Context, tx SendingTx, p tenant.CorrectionPrepare) error {
	var ids tenant.CatalogIDs
	t := p.Target
	fs := label.Fold(t.Patient)
	switch {
	case t.Series != "":
		if _, err := tx.QueryRow(ctx, `SELECT patient_ref, study_ref, ref FROM series WHERE patient_folded = ? AND study_folded = ? AND folded = ?
			AND patient_label = ? AND study_label = ? AND label = ?`, []any{fs, label.Fold(t.Study), label.Fold(t.Series), t.Patient, t.Study,
			t.Series}, &ids.Patient, &ids.Study, &ids.Series); err != nil {
			return err
		}
	case t.Study != "":
		if _, err := tx.QueryRow(ctx, `SELECT patient_ref, ref FROM studies WHERE patient_folded = ? AND folded = ? AND patient_label = ?
			AND label = ?`, []any{fs, label.Fold(t.Study), t.Patient, t.Study}, &ids.Patient, &ids.Study); err != nil {
			return err
		}
	case t.Patient != "":
		if _, err := tx.QueryRow(ctx, `SELECT ref FROM patients WHERE folded = ? AND label = ?`, []any{fs, t.Patient}, &ids.Patient); err != nil {
			return err
		}
	}
	to := ""
	if p.Kind == corr.KindMove && p.ToLabel != "" {
		if _, err := tx.QueryRow(ctx, `SELECT ref FROM patients WHERE folded = ? AND label = ?`, []any{label.Fold(p.ToLabel), p.ToLabel},
			&to); err != nil {
			return err
		}
	}
	if p.TargetID != "" && deepest(ids) != p.TargetID {
		return fault.Wrap(fault.Precondition, tenant.ErrTargetChanged, "the row at the target's labels no longer holds the id the request named")
	}
	if p.ToID != "" && to != p.ToID {
		return fault.Wrap(fault.Precondition, tenant.ErrTargetChanged, "the patient at the destination's label no longer holds the id the request named")
	}
	_, err := tx.Exec(ctx, `UPDATE corrections SET target_patient_ref = ?, target_study_ref = ?, target_series_ref = ?, to_ref = ? WHERE id = ?`,
		ids.Patient, ids.Study, ids.Series, to, p.ID)
	return err
}

// deepest returns the id of the deepest level ids names.
func deepest(ids tenant.CatalogIDs) string {
	switch {
	case ids.Series != "":
		return ids.Series
	case ids.Study != "":
		return ids.Study
	}
	return ids.Patient
}

// superseded counts the objects a relabel, move, replace or edit keeps
// until its purge: a relabel's or a move's whole old tree (each instance
// and each series' two files), a replace's old revision, an edit's old
// revision of each of its instances.
func superseded(kind corr.Kind, r targetRows, c tenant.CorrectionCounts) int64 {
	switch kind {
	case corr.KindRelabel, corr.KindMove:
		return c.Instances + 2*int64(len(r.seriesList))
	case corr.KindReplace:
		return 1
	case corr.KindEdit:
		return c.Instances
	}
	return 0
}

// samePath is the new path of a correction that changes no label.
func samePath(p label.Path) label.Path { return p }

// prepareDelete records a delete: its token checked against the preview
// made now, its rows, and what names its data.
func (k Sending) prepareDelete(ctx context.Context, tx SendingTx, p tenant.CorrectionPrepare) error {
	issued, ok := tenant.ConfirmIssued(p.Confirm)
	if !ok || p.Now.Sub(issued) > tenant.MaxConfirmAge || issued.After(p.Now.Add(time.Minute)) {
		return tenant.Precondition("the confirm token is not one of a preview made within the hour")
	}
	// A disposal's delete first: its job canceled refuses it whatever else
	// would, so the runner stops rather than record a skip.
	if p.Retention != nil && p.Retention.JobID != "" {
		if err := k.checkDisposeJobOpen(ctx, tx, p.Retention.JobID); err != nil {
			return err
		}
	}
	// A batch's delete likewise: its job canceled or paused, or its target
	// met already, refuses it whatever else would.
	if p.Batch != nil {
		if err := k.checkBatchTarget(ctx, tx, p); err != nil {
			return err
		}
	}
	overlap := checkOverlap
	if p.Target.Instance != "" {
		overlap = func(ctx context.Context, tx SendingTx, path label.Path, except string) error {
			return checkInstanceOverlap(ctx, tx, path, except, p.Target.Instance)
		}
	}
	if err := overlap(ctx, tx, p.Target.Path(), p.ID); err != nil {
		return err
	}
	preview, err := k.previewIn(ctx, tx, p.Target, issued)
	if err != nil {
		return err
	}
	if preview.Confirm != p.Confirm {
		return tenant.Precondition("the confirm token does not match what the delete would now remove")
	}
	r, err := resolveTarget(ctx, tx, p.Target, true)
	if err != nil {
		return err
	}
	// An instance that is its series' last is a delete of the series, which
	// no other correction of the series may stand beside: but for a
	// rejection's, the committed deletes of the other instances rejections
	// made (checkLastInstanceOverlap).
	if p.Target.Instance != "" && r.level != corr.LevelInstance {
		check := checkOverlap
		if p.Rejection != nil {
			check = checkLastInstanceOverlap
		}
		if err := check(ctx, tx, p.Target.Path(), p.ID); err != nil {
			return err
		}
	}
	if err := k.checkReceptions(ctx, tx, r, p.Target.Patient); err != nil {
		return err
	}
	if err := k.checkRetentionDelete(ctx, tx, p, r); err != nil {
		return err
	}
	if err := k.insertCorrection(ctx, tx, p, r.level, r, r.counts(), samePath, r.instance); err != nil {
		return err
	}
	// The senders the preview listed are kept with the delete: the send
	// jobs that name them may be gone by the time a person asks which peers
	// may still hold what it removed.
	for _, pc := range preview.SentTo {
		var at any
		if !pc.LastSend.IsZero() {
			at = k.D.Time(pc.LastSend)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO correction_sent_to (correction_id, sender, instances, last_send) VALUES (?, ?, ?, ?)`,
			p.ID, pc.Sender, pc.Instances, at); err != nil {
			return err
		}
	}
	if err := k.markRetention(ctx, tx, p); err != nil {
		return err
	}
	if p.Batch != nil {
		if err := recordBatchDelete(ctx, tx, p); err != nil {
			return err
		}
	}
	if p.Rejection != nil {
		if err := k.recordRejectionDelete(ctx, tx, p); err != nil {
			return err
		}
	}
	return writeDeletedTargets(ctx, tx, p.ID, p.Target, r)
}

// writeDeletedTargets records what names a delete's data.
func writeDeletedTargets(ctx context.Context, tx SendingTx, id string, t tenant.CorrectionTarget, r targetRows) error {
	add := func(kind, value string) error {
		_, err := tx.Exec(ctx, `INSERT INTO deleted_targets (kind, value, correction_id) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
			kind, value, id)
		return err
	}
	if r.instance != nil {
		return add("instance", r.instance.uid)
	}
	if t.Level() == corr.LevelPatient {
		labels, err := patientLabels(ctx, tx, t.Patient, "")
		if err != nil {
			return err
		}
		for _, l := range labels {
			if err := add("patient", l); err != nil {
				return err
			}
		}
	}
	for _, s := range r.seriesList {
		if t.Level() != corr.LevelSeries && t.Level() != corr.LevelInstance {
			if err := add("study", s.studyUID); err != nil {
				return err
			}
		}
		if err := add("series", s.seriesUID); err != nil {
			return err
		}
	}
	return nil
}

// maxEarlierLabels bounds how far back a patient's relabels are followed.
const maxEarlierLabels = 64

// patientLabels returns a patient's label, then each label it had before a
// relabel published since, newest first: a scanner or a peer that still
// knows the patient by an earlier label would bring its data back under
// that label, which a withdrawal must hold as well. before, when not
// empty, is the id of the delete the labels are for: only relabels whose
// ids sort before it are followed, those a delete prepared then found
// published (an id is made from the time its correction began, and a
// patient with a relabel not yet purged cannot be deleted), so a relabel
// that later gave the label to another patient is not taken for one.
func patientLabels(ctx context.Context, tx SendingTx, patient, before string) ([]string, error) {
	out := []string{patient}
	seen := map[string]bool{label.Fold(patient): true}
	query := `SELECT r.old_patient FROM relabels AS r JOIN corrections AS c ON c.id = r.correction_id
			WHERE r.level = 'patient' AND lower(r.new_label) = ? AND c.state IN ('committed', 'purging', 'purged')`
	if before != "" {
		query += ` AND r.correction_id < ?`
	}
	query += ` ORDER BY r.correction_id DESC`
	for i := 0; i < len(out) && len(out) < maxEarlierLabels; i++ {
		var earlier []string
		args := []any{label.Fold(out[i])}
		if before != "" {
			args = append(args, before)
		}
		err := tx.Query(ctx, query, args, func(row Row) error {
			var s string
			err := row.Scan(&s)
			earlier = append(earlier, s)
			return err
		})
		if err != nil {
			return nil, err
		}
		for _, s := range earlier {
			if !seen[label.Fold(s)] {
				seen[label.Fold(s)] = true
				out = append(out, s)
			}
		}
	}
	return out, nil
}

// relabeledPath returns p with its label at level changed to to.
func relabeledPath(p label.Path, level, to string) label.Path {
	switch level {
	case corr.LevelPatient:
		p.Patient = to
	case corr.LevelStudy:
		p.Study = to
	default:
		p.Series = to
	}
	return p
}

// prepareRelabel records a relabel: the new label free at its level, under
// no other correction's paths, and its rows.
func (k Sending) prepareRelabel(ctx context.Context, tx SendingTx, p tenant.CorrectionPrepare) error {
	r, err := resolveTarget(ctx, tx, p.Target, false)
	if err != nil {
		return err
	}
	level := p.Target.Level()
	if err := checkOverlap(ctx, tx, p.Target.Path(), p.ID); err != nil {
		return err
	}
	to := relabeledPath(p.Target.Path(), level, p.ToLabel)
	if err := checkOverlap(ctx, tx, to, p.ID); err != nil {
		return err
	}
	if err := checkLabelNotPrepared(ctx, tx, r, level, p.ToLabel); err != nil {
		return err
	}
	if err := checkLabelFree(ctx, tx, r, level, p.ToLabel); err != nil {
		return err
	}
	if err := k.checkReceptions(ctx, tx, r, p.Target.Patient); err != nil {
		return err
	}
	c := r.counts()
	c.Patients, c.Studies = 0, 0
	if err := k.insertCorrection(ctx, tx, p, level, r, c, func(q label.Path) label.Path { return relabeledPath(q, level, p.ToLabel) },
		nil); err != nil {
		return err
	}
	t := p.Target
	_, err = tx.Exec(ctx, `INSERT INTO relabels (correction_id, level, old_patient, old_study, old_series, new_label)
		VALUES (?, ?, ?, ?, ?, ?)`, p.ID, level, t.Patient, t.Study, t.Series, p.ToLabel)
	return err
}

// checkLabelFree refuses a relabel whose new label, folded, is held at its
// level: by another patient, another study of the patient, another series
// of the study.
func checkLabelFree(ctx context.Context, tx SendingTx, r targetRows, level, to string) error {
	// The target's own label, or one that differs from it in case alone,
	// is held at its level by the target itself.
	p := r.seriesList[0].path
	cur := map[string]string{corr.LevelPatient: p.Patient, corr.LevelStudy: p.Study, corr.LevelSeries: p.Series}[level]
	if label.Fold(to) == label.Fold(cur) {
		return tenant.LabelConflictError(level, tenant.FaultCaseCollision)
	}
	var q string
	var args []any
	switch level {
	case corr.LevelPatient:
		q, args = `SELECT 1 FROM patients WHERE folded = ? AND id <> ?`, []any{label.Fold(to), r.patientID}
	case corr.LevelStudy:
		q, args = `SELECT 1 FROM studies WHERE patient_id = ? AND folded = ? AND id <> ?`, []any{r.patientID, label.Fold(to), r.studyID}
	default:
		q, args = `SELECT 1 FROM series WHERE study_id = ? AND folded = ? AND id <> ?`, []any{r.studyID, label.Fold(to), r.seriesList[0].id}
	}
	held, err := exists(ctx, tx, q, args...)
	if err != nil {
		return err
	}
	if held {
		return tenant.LabelConflictError(level, tenant.FaultCaseCollision)
	}
	return nil
}

// prepareReplace records a replace of the instance a held quarantined file
// names, of reason different file or repairs damaged, in the same study and
// series; p's target is filled from it.
func (k Sending) prepareReplace(ctx context.Context, tx SendingTx, p *tenant.CorrectionPrepare) error {
	var state, reason, uid, studyUID, seriesUID string
	var kept bool
	var received []byte
	found, err := tx.QueryRow(ctx, `SELECT state, reason, sop_instance_uid, study_uid, series_uid, content_kept, sha256 FROM quarantine
		WHERE id = ?`, []any{p.Quarantine}, &state, &reason, &uid, &studyUID, &seriesUID, &kept, &received)
	if err != nil {
		return err
	}
	if !found {
		return notFound("the tenant has no quarantined file with this id")
	}
	switch {
	case state != string(tenant.QuarantineHeld):
		return tenant.Precondition("the quarantined file is not held")
	case reason != string(tenant.QuarantineDifferentFile) && reason != string(tenant.QuarantineRepairsDamaged):
		return tenant.Precondition("the quarantined file is not of reason different file or repairs damaged")
	case !kept:
		return tenant.Precondition("the quarantined file's content was never kept")
	}
	var path label.Path
	var gotSeries, gotStudy string
	found, err = tx.QueryRow(ctx, `SELECT s.patient_label, s.study_label, s.label, s.series_uid, s.study_uid FROM instances AS i
		JOIN series AS s ON s.id = i.series_id WHERE i.sop_instance_uid = ?`, []any{uid}, &path.Patient, &path.Study, &path.Series,
		&gotSeries, &gotStudy)
	if err != nil {
		return err
	}
	if !found || gotSeries != seriesUID || gotStudy != studyUID {
		return tenant.Precondition("the tenant does not hold the file's instance in the same study and series")
	}
	p.Target = tenant.CorrectionTarget{Patient: path.Patient, Study: path.Study, Series: path.Series, Instance: uid}
	if err := checkOverlap(ctx, tx, path, p.ID); err != nil {
		return err
	}
	r, err := resolveTarget(ctx, tx, p.Target, false)
	if err != nil {
		return err
	}
	if r.instance.revision >= layout.MaxRevision {
		return tenant.Precondition("the instance has reached its last revision")
	}
	if r.instance.next, err = nextRevision(ctx, tx, uid, r.instance.revision); err != nil {
		return err
	}
	c := tenant.CorrectionCounts{Series: 1, Instances: 1, Bytes: p.NewSize}
	r.seriesList = r.seriesList[:1]
	if err := k.insertCorrection(ctx, tx, *p, corr.LevelInstance, r, c, samePath, r.instance); err != nil {
		return err
	}
	// The checksum the file was received with, which the instance takes
	// as its received checksum.
	if len(received) != 32 {
		received = p.NewSHA256[:]
	}
	_, err = tx.Exec(ctx, `UPDATE corrections SET received_sha256 = ? WHERE id = ?`, received, p.ID)
	return err
}
