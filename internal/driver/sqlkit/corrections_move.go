// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"slices"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	corr "github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A move (tenant.Moves): a study filed under another patient, or a
// patient merged into another, on the relabel's tables. Its series' new
// paths are their old ones under the destination's label; its pointer row
// in relabels names the destination as new_patient (a study's move) or
// as new_label at the patient's level (a merge), so a lookup by the old
// labels answers where the data went.

// moveDest is the patient a move files its studies under.
type moveDest struct {
	id    int64
	label string
	// ref is its stable id, which its studies and their series copy.
	ref string
}

// destIn reads the patient labeled to, exactly as every lookup by label
// reads one; NotFound when the tenant holds none.
func destIn(ctx context.Context, tx SendingTx, to string) (moveDest, error) {
	d := moveDest{label: to}
	found, err := tx.QueryRow(ctx, `SELECT id, ref FROM patients WHERE folded = ? AND label = ?`, []any{label.Fold(to), to}, &d.id, &d.ref)
	if err != nil {
		return d, err
	}
	if !found {
		return d, notFound("the tenant holds no patient with the label to move to")
	}
	return d, nil
}

// movedStudies returns the ids and labels of the studies of r's series, in
// order of label.
func movedStudies(ctx context.Context, tx SendingTx, r targetRows) ([]int64, []string, error) {
	seen := map[int64]bool{}
	var ids []int64
	for _, s := range r.seriesList {
		if !seen[s.studyID] {
			seen[s.studyID] = true
			ids = append(ids, s.studyID)
		}
	}
	slices.Sort(ids)
	type study struct {
		id    int64
		label string
	}
	var all []study
	for _, id := range ids {
		var l string
		if _, err := tx.QueryRow(ctx, `SELECT label FROM studies WHERE id = ?`, []any{id}, &l); err != nil {
			return nil, nil, err
		}
		all = append(all, study{id, l})
	}
	slices.SortFunc(all, func(a, b study) int {
		if a.label < b.label {
			return -1
		}
		if a.label > b.label {
			return 1
		}
		return 0
	})
	outIDs, outLabels := make([]int64, len(all)), make([]string, len(all))
	for i, s := range all {
		outIDs[i], outLabels[i] = s.id, s.label
	}
	return outIDs, outLabels, nil
}

// clashesIn returns, in order, the labels of studies that the destination
// holds already, case folded.
func clashesIn(ctx context.Context, tx SendingTx, dest int64, studies []string) ([]string, error) {
	var out []string
	for _, l := range studies {
		held, err := exists(ctx, tx, `SELECT 1 FROM studies WHERE patient_id = ? AND folded = ?`, dest, label.Fold(l))
		if err != nil {
			return nil, err
		}
		if held {
			out = append(out, l)
		}
	}
	return out, nil
}

// moveHolds returns, in order, the ids of the active holds that cover the
// target's labels or the destination patient.
func moveHolds(ctx context.Context, tx SendingTx, target tenant.CorrectionTarget, to string) ([]string, error) {
	holds, err := activeHolds(ctx, tx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, h := range holds {
		if h.target.Covers(target.Path()) || h.target.Covers(label.Path{Patient: to}) {
			out = append(out, h.id)
		}
	}
	return out, nil
}

// previewMoveIn makes the preview of a move of target under to in tx. A
// study's move of its patient's last study is refused: the patient
// would be left empty, which is what a merge does on purpose.
func (k Sending) previewMoveIn(ctx context.Context, tx SendingTx, target tenant.CorrectionTarget, to string,
	now time.Time) (tenant.MovePreview, error) {
	r, err := resolveTarget(ctx, tx, target, false)
	if err != nil {
		return tenant.MovePreview{}, err
	}
	dest, err := destIn(ctx, tx, to)
	if err != nil {
		return tenant.MovePreview{}, err
	}
	p := tenant.MovePreview{Target: target, To: to, ToID: dest.id, Storages: r.storages(), Issued: now.UTC().Truncate(time.Microsecond)}
	ids, labels, err := movedStudies(ctx, tx, r)
	if err != nil {
		return p, err
	}
	if target.Level() == corr.LevelStudy {
		var n int64
		if _, err := tx.QueryRow(ctx, `SELECT count(*) FROM studies WHERE patient_id = ?`, []any{r.patientID}, &n); err != nil {
			return p, err
		}
		if n <= int64(len(ids)) {
			return p, tenant.Precondition("the study is its patient's last: merge the patient instead")
		}
	}
	p.Studies = labels
	c := r.counts()
	p.Counts = tenant.CorrectionCounts{Studies: int64(len(ids)), Series: c.Series, Instances: c.Instances, Bytes: c.Bytes}
	for _, s := range p.Storages {
		replicas, err := replicasOf(ctx, tx, s)
		if err != nil {
			return p, err
		}
		for _, name := range replicas {
			p.Replicas = append(p.Replicas, tenant.ReplicaCopy{Replica: name, Primary: s})
		}
	}
	if p.Holds, err = moveHolds(ctx, tx, target, to); err != nil {
		return p, err
	}
	under, err := waitingUnder(ctx, tx, to)
	if err != nil {
		return p, err
	}
	waiting, err := preparedClashes(ctx, tx, under, ids, labels)
	if err != nil {
		return p, err
	}
	held, err := clashesIn(ctx, tx, dest.id, labels)
	if err != nil {
		return p, err
	}
	for _, l := range labels {
		if slices.Contains(waiting, l) || slices.Contains(held, l) {
			p.Clashes = append(p.Clashes, l)
		}
	}
	if target.Level() == corr.LevelPatient {
		following, err := followingClashes(ctx, tx, target.Patient, dest, under)
		if err != nil {
			return p, err
		}
		p.Clashes = append(p.Clashes, following...)
		slices.Sort(p.Clashes)
	}
	scope, arg := r.seriesScope()
	// #nosec G202 -- the scope is a constant of resolveTarget; values are parameters.
	if err := tx.Query(ctx, `SELECT s.id, s.manifest_sha256 FROM series AS s WHERE s.id IN `+scope+` ORDER BY s.id`, []any{arg},
		func(row Row) error {
			var id tenant.SeriesIdentity
			var sum []byte
			err := row.Scan(&id.ID, &sum)
			id.Manifest = ToSHA256(sum)
			p.Series = append(p.Series, id)
			return err
		}); err != nil {
		return p, err
	}
	p.Confirm = tenant.MoveConfirm(p)
	return p, nil
}

// PreviewMove implements tenant.Moves.
func (k Sending) PreviewMove(ctx context.Context, target tenant.CorrectionTarget, to string, now time.Time) (tenant.MovePreview, error) {
	if err := tenant.ValidateMove(target, to); err != nil {
		return tenant.MovePreview{}, err
	}
	if err := master.ValidateTime("preview time", now); err != nil {
		return tenant.MovePreview{}, err
	}
	var out tenant.MovePreview
	err := k.Host.Read(ctx, "the move cannot be previewed", func(tx SendingTx) error {
		var err error
		out, err = k.previewMoveIn(ctx, tx, target, to, now)
		return err
	})
	return out, err
}

// IdentityRewritten implements tenant.Moves.
func (k Sending) IdentityRewritten(ctx context.Context, id string) error {
	return k.stepRow(ctx, id, "the move's identity rewrite cannot be recorded", func(tx SendingTx, c *tenant.Correction) error {
		if c.Kind != corr.KindMove {
			return tenant.Precondition("the correction is not a move")
		}
		_, err := tx.Exec(ctx, `UPDATE corrections SET rewrite_identity = ? WHERE id = ?`, k.D.Bool(false), id)
		return err
	})
}

// IdentityRefused implements tenant.Moves.
func (k Sending) IdentityRefused(ctx context.Context, id, why string) error {
	if why != tenant.IdentityRefusedProfile && why != tenant.IdentityRefusedCharset && why != tenant.IdentityRefusedNoID &&
		why != tenant.IdentityRefusedTooLarge && why != tenant.IdentityRefusedUnreadable {
		return fault.New(fault.Invalid, "an identity rewrite is refused for one of the server's phrases")
	}
	return k.stepRow(ctx, id, "the move's identity rewrite cannot be recorded", func(tx SendingTx, c *tenant.Correction) error {
		if c.Kind != corr.KindMove {
			return tenant.Precondition("the correction is not a move")
		}
		_, err := tx.Exec(ctx, `UPDATE corrections SET rewrite_identity = ?, identity_refused = ? WHERE id = ?`, k.D.Bool(false), why, id)
		return err
	})
}

// OwedIdentityRewrites implements tenant.Moves.
func (k Sending) OwedIdentityRewrites(ctx context.Context, after string, limit int) ([]tenant.Correction, error) {
	if limit < 1 || limit > 1000 {
		return nil, fault.New(fault.Invalid, "a limit is 1 to 1000")
	}
	return k.readCorrections(ctx, `SELECT `+correctionSelect+` FROM corrections WHERE id > ? AND kind = 'move' AND state = 'committed'
		AND rewrite_identity = ? ORDER BY id LIMIT ?`, after, k.D.Bool(true), limit)
}

// IdentityEdit implements tenant.Moves.
func (k Sending) IdentityEdit(ctx context.Context, move, study, series string) (tenant.Correction, bool, error) {
	if err := tenant.ValidateCorrectionID(move); err != nil {
		return tenant.Correction{}, false, err
	}
	got, err := k.readCorrections(ctx, `SELECT `+correctionSelect+` FROM corrections
		WHERE identity_move = ? AND study_label = ? AND series_label = ? ORDER BY id DESC LIMIT 1`, move, study, series)
	if err != nil || len(got) == 0 {
		return tenant.Correction{}, false, err
	}
	return got[0], true, nil
}

// moveHeld is the refusal of a move, or of its undo, an active hold covers.
func moveHeld(hold string) error {
	return fault.Wrap(fault.Precondition, &tenant.HeldRefusal{Hold: hold}, "a hold covers the data the move files elsewhere, or its destination (HELD)")
}

// prepareMove records a move: its token checked against the preview made
// now, no hold and no other correction over its source or its destination,
// no study label the destination holds, no reception of it open; then its
// rows and its pointer.
func (k Sending) prepareMove(ctx context.Context, tx SendingTx, p tenant.CorrectionPrepare) error {
	issued, ok := tenant.ConfirmIssued(p.Confirm)
	if !ok || p.Now.Sub(issued) > tenant.MaxConfirmAge || issued.After(p.Now.Add(time.Minute)) {
		return tenant.Precondition("the confirm token is not one of a move's preview made within the hour")
	}
	t, to := p.Target, p.ToLabel
	if err := checkOverlap(ctx, tx, t.Path(), p.ID); err != nil {
		return err
	}
	if err := checkOverlap(ctx, tx, label.Path{Patient: to}, p.ID); err != nil {
		return err
	}
	preview, err := k.previewMoveIn(ctx, tx, t, to, issued)
	if err != nil {
		return err
	}
	if preview.Confirm != p.Confirm {
		return tenant.Precondition("the confirm token does not match what the move would now do")
	}
	if len(preview.Holds) > 0 {
		return moveHeld(preview.Holds[0])
	}
	r, err := resolveTarget(ctx, tx, t, false)
	if err != nil {
		return err
	}
	if len(preview.Clashes) > 0 {
		dest, err := destIn(ctx, tx, to)
		if err != nil {
			return err
		}
		if err := checkMoveNotPrepared(ctx, tx, r, dest, t.Level() == corr.LevelPatient); err != nil {
			return err
		}
		return tenant.LabelConflictError(corr.LevelStudy, tenant.FaultHeldByAnotherStudy)
	}
	if err := k.checkReceptions(ctx, tx, r, t.Patient); err != nil {
		return err
	}
	c := preview.Counts
	if t.Level() == corr.LevelPatient {
		c.Patients = 1
	}
	if err := k.insertCorrection(ctx, tx, p, t.Level(), r, c, func(q label.Path) label.Path { return tenant.MovedPath(q, to) },
		nil); err != nil {
		return err
	}
	if p.RewriteIdentity {
		if _, err := tx.Exec(ctx, `UPDATE corrections SET rewrite_identity = ? WHERE id = ?`, k.D.Bool(true), p.ID); err != nil {
			return err
		}
	}
	// The pointer: a merge moves every label under the patient, as a
	// patient's relabel does; a study's move moves the study's.
	level, newLabel, newPatient := corr.LevelPatient, to, ""
	if t.Level() == corr.LevelStudy {
		level, newLabel, newPatient = corr.LevelStudy, t.Study, to
	}
	_, err = tx.Exec(ctx, `INSERT INTO relabels (correction_id, level, old_patient, old_study, old_series, new_label, new_patient)
		VALUES (?, ?, ?, ?, '', ?, ?)`, p.ID, level, t.Patient, t.Study, newLabel, newPatient)
	return err
}

// publishMove publishes a move: each study it moves filed under the
// destination at once, the keys the catalog holds whole under the old
// labels, the manifests it wrote, both patients' counts, a merge's emptied
// patient hidden. What it owns (the old tree, as the catalog and the
// snapshots name it) is fixed first. now is the publish's time, which the
// events it writes carry.
func (k Sending) publishMove(ctx context.Context, tx SendingTx, c tenant.Correction, manifests map[string]tenant.SHA256,
	snapshots map[string]tenant.SeriesSnapshot, now time.Time) error {
	if err := checkUnchanged(ctx, tx, c); err != nil {
		return err
	}
	r, err := resolveTarget(ctx, tx, c.Target, false)
	if err != nil {
		return err
	}
	var copied int64
	if _, err := tx.QueryRow(ctx, `SELECT count(*) FROM correction_series WHERE correction_id = ?`, []any{c.ID}, &copied); err != nil {
		return err
	}
	if copied != int64(len(r.seriesList)) {
		return fault.Wrap(fault.Precondition, tenant.ErrTargetChanged, "a series was added to what the move copied")
	}
	dest, err := destIn(ctx, tx, c.ToLabel)
	if fault.KindOf(err) == fault.NotFound {
		return fault.Wrap(fault.Precondition, tenant.ErrTargetChanged, "the patient the move files its studies under is gone")
	}
	if err != nil {
		return err
	}
	// The destination is the patient the move was prepared for, by its id,
	// not any patient given its label since: the copies' metadata name that
	// id as their patient's.
	if c.ToID != "" && dest.ref != c.ToID {
		return fault.Wrap(fault.Precondition, tenant.ErrTargetChanged, "the patient at the destination's label is no longer the one the move was made for")
	}
	if err := checkMoveNotPrepared(ctx, tx, r, dest, c.Level == corr.LevelPatient); err != nil {
		return err
	}
	ids, labels, err := movedStudies(ctx, tx, r)
	if err != nil {
		return err
	}
	clashes, err := clashesIn(ctx, tx, dest.id, labels)
	if err != nil {
		return err
	}
	if len(clashes) > 0 {
		return tenant.LabelConflictError(corr.LevelStudy, tenant.FaultHeldByAnotherStudy)
	}
	if err := ownInstances(ctx, tx, c.ID, r); err != nil {
		return err
	}
	if err := ownSnapshots(ctx, tx, c.ID, r, snapshots); err != nil {
		return err
	}
	if err := fileStudies(ctx, tx, ids, dest); err != nil {
		return err
	}
	for _, s := range r.seriesList {
		if m, ok := manifests[s.seriesUID]; ok && !m.IsZero() {
			if _, err := tx.Exec(ctx, `UPDATE series SET manifest_sha256 = ? WHERE id = ?`, m[:], s.id); err != nil {
				return err
			}
		}
		if err := rekeyRevisions(ctx, tx, s.id, tenant.MovedPath(s.path, dest.label)); err != nil {
			return err
		}
	}
	if err := recountPatient(ctx, tx, dest.id); err != nil {
		return err
	}
	if c.Level != corr.LevelPatient {
		return recountPatient(ctx, tx, r.patientID)
	}
	// The merged patient leaves the catalog; its label stays held for
	// arrivals until the merge ends (correctionHold), and an undo makes its
	// row again, with its id. Its id is kept, with the surviving patient's,
	// for the tenant's life: a lookup by it answers where the data went.
	var absorbed string
	if _, err := tx.QueryRow(ctx, `SELECT ref FROM patients WHERE id = ?`, []any{r.patientID}, &absorbed); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO merged_refs (ref, into_ref, correction_id) VALUES (?, ?, ?)`, absorbed, dest.ref, c.ID); err != nil {
		return err
	}
	if err := k.mergeTopicsIn(ctx, tx, c.ID, r.patientID, dest, now); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM patients WHERE id = ?`, r.patientID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE catalog_totals SET patients = patients - 1`)
	return err
}

// fileStudies files the studies ids under the patient to: their rows and
// the copies of the patient's label and id in their series. Each study and
// series keeps its own id.
func fileStudies(ctx context.Context, tx SendingTx, ids []int64, to moveDest) error {
	folded := label.Fold(to.label)
	for _, id := range ids {
		if _, err := tx.Exec(ctx, `UPDATE studies SET patient_id = ?, patient_label = ?, patient_folded = ?, patient_ref = ? WHERE id = ?`,
			to.id, to.label, folded, to.ref, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE series SET patient_label = ?, patient_folded = ?, patient_ref = ? WHERE study_id = ?`, to.label,
			folded, to.ref, id); err != nil {
			return err
		}
	}
	return nil
}

// undoMoveIn takes a committed move back: each study it moved filed
// under its patient again (a merge's made again), each series' manifest and
// metadata digests and keys those of the old tree, which its purge never
// removed; it then owns nothing, and its copies are the caller's to sweep.
// It is refused while a hold covers what it moved, and once what it moved
// changed since its publish: the old tree would not be what the catalog
// then names.
func (k Sending) undoMoveIn(ctx context.Context, tx SendingTx, c *tenant.Correction, reason string, now time.Time) error {
	if err := k.checkNoRebuild(ctx, tx); err != nil {
		return err
	}
	if hold, err := correctionHeldIn(ctx, tx, c.ID); err != nil || hold != "" {
		if err != nil {
			return err
		}
		return moveHeld(hold)
	}
	// Any later correction of its series, ended or not but abandoned: an
	// edit's new revisions are under the destination only, and even one
	// undone wrote the series' manifests again.
	later, err := exists(ctx, tx, `SELECT 1 FROM correction_series AS cs JOIN corrections AS o ON o.id = cs.correction_id
		WHERE o.id > ? AND o.state <> 'abandoned' AND cs.series_uid IN (SELECT series_uid FROM correction_series WHERE correction_id = ?)`,
		c.ID, c.ID)
	if err != nil {
		return err
	}
	if later {
		return tenant.Precondition("a later correction touched what the move moved: the move can no longer be undone")
	}
	if err := checkUnchanged(ctx, tx, *c); err != nil {
		if fault.KindOf(err) != fault.Precondition {
			return err
		}
		return tenant.Precondition("what the move moved changed since it was published: it can no longer be undone")
	}
	seriesList, err := correctionSeriesIn(ctx, tx, c.ID)
	if err != nil {
		return err
	}
	// Each study it moved is under the destination still, with the series
	// it moved and no other.
	perStudy := map[string]int64{}
	for _, s := range seriesList {
		perStudy[s.StudyUID]++
	}
	var ids []int64
	destFolded := label.Fold(c.ToLabel)
	var destID int64
	for studyUID, n := range perStudy {
		var id, patient, count int64
		var folded string
		found, err := tx.QueryRow(ctx, `SELECT id, patient_id, patient_folded, series_count FROM studies WHERE study_uid = ?`, []any{studyUID},
			&id, &patient, &folded, &count)
		if err != nil {
			return err
		}
		if !found || folded != destFolded || count != n {
			return tenant.Precondition("what the move moved changed since it was published: it can no longer be undone")
		}
		ids, destID = append(ids, id), patient
	}
	slices.Sort(ids)
	src, err := k.sourcePatient(ctx, tx, *c)
	if err != nil {
		return err
	}
	if err := fileStudies(ctx, tx, ids, src); err != nil {
		return err
	}
	if err := markPackagesGoneRelabeled(ctx, tx, c.ID); err != nil {
		return err
	}
	if c.Level == corr.LevelPatient {
		if err := undoMergeTopicsIn(ctx, tx, c.ID, src, now); err != nil {
			return err
		}
	}
	for _, s := range seriesList {
		var id int64
		if _, err := tx.QueryRow(ctx, `SELECT id FROM series WHERE series_uid = ?`, []any{s.SeriesUID}, &id); err != nil {
			return err
		}
		manifest, metadata, err := oldDigests(ctx, tx, c.ID, s)
		if err != nil {
			return err
		}
		var m any
		if !manifest.IsZero() {
			m = manifest[:]
		}
		if _, err := tx.Exec(ctx, `UPDATE series SET manifest_sha256 = ? WHERE id = ?`, m, id); err != nil {
			return err
		}
		if err := SetSidecarInTx(ctx, tx, s.SeriesUID, manifest, metadata); err != nil {
			return err
		}
		if err := rekeyRevisions(ctx, tx, id, s.Path); err != nil {
			return err
		}
	}
	if err := recountPatient(ctx, tx, src.id); err != nil {
		return err
	}
	if err := recountPatient(ctx, tx, destID); err != nil {
		return err
	}
	// The objects of the old tree are the catalog's again; its copies under
	// the destination are swept.
	if err := countOwned(ctx, tx, c.ID, func() error {
		_, err := tx.Exec(ctx, `DELETE FROM correction_keys WHERE correction_id = ?`, c.ID)
		return err
	}); err != nil {
		return err
	}
	if err := k.QueueCorrectionCopies(ctx, tx, c.ID, now, nil); err != nil {
		return err
	}
	// An identity rewrite not yet made is not made for a move taken back.
	if _, err := tx.Exec(ctx, `UPDATE corrections SET undo_reason = ?, unresolved = ?, rewrite_identity = ? WHERE id = ?`, reason,
		k.D.Bool(false), k.D.Bool(false), c.ID); err != nil {
		return err
	}
	if err := k.setState(ctx, tx, c, corr.StateUndone, now, ""); err != nil {
		return err
	}
	if err := changedEvent(ctx, tx, *c, now); err != nil {
		return err
	}
	e, err := tenant.MoveEvent(*c, now)
	if err != nil {
		return err
	}
	return tx.WriteEvents(ctx, e)
}

// sourcePatient returns the patient a move's undo files its studies under
// again: a study's move's, which must still be in the catalog (a delete
// of its other studies since takes it, and its hidden row is that
// delete's), or a merge's, made again under its label, which the merge held
// for arrivals.
func (k Sending) sourcePatient(ctx context.Context, tx SendingTx, c tenant.Correction) (moveDest, error) {
	from := c.Target.Patient
	d, err := destIn(ctx, tx, from)
	switch {
	case err == nil && c.Level == corr.LevelStudy:
		return d, nil
	case err == nil:
		return d, tenant.Precondition("the catalog holds the merged patient's label again: the merge can no longer be undone")
	case fault.KindOf(err) != fault.NotFound:
		return d, err
	case c.Level == corr.LevelStudy:
		return d, tenant.Precondition("the patient the study came from is gone: the move can no longer be undone")
	}
	if held, err := exists(ctx, tx, `SELECT 1 FROM patients WHERE folded = ?`, label.Fold(from)); err != nil || held {
		if err != nil {
			return d, err
		}
		return d, tenant.Precondition("the catalog holds the merged patient's label again: the merge can no longer be undone")
	}
	// Its times and counts are the studies' once they are filed under it
	// (recountPatient); its id is the one the merge absorbed, which a lookup
	// then finds again rather than being told it was merged.
	var ref string
	found, err := tx.QueryRow(ctx, `SELECT ref FROM merged_refs WHERE correction_id = ?`, []any{c.ID}, &ref)
	if err != nil {
		return d, err
	}
	if !found {
		ref = tenant.NewPatientID()
	}
	if _, err := tx.Exec(ctx, `DELETE FROM merged_refs WHERE correction_id = ?`, c.ID); err != nil {
		return d, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO patients (label, folded, created, ref) VALUES (?, ?, ?, ?)`, from, label.Fold(from),
		k.D.Time(c.Created), ref); err != nil {
		return d, err
	}
	if _, err := tx.Exec(ctx, `UPDATE catalog_totals SET patients = patients + 1`); err != nil {
		return d, err
	}
	return destIn(ctx, tx, from)
}

// oldDigests returns the SHA-256 a move read of a series' manifest and
// metadata under its old labels before its publish (ownSnapshots); zero for
// one it did not read.
func oldDigests(ctx context.Context, tx SendingTx, id string, s tenant.CorrectionSeries) (tenant.SHA256, tenant.SHA256, error) {
	read := func(ord int) (tenant.SHA256, error) {
		var sum []byte
		_, err := tx.QueryRow(ctx, `SELECT sha256 FROM correction_keys WHERE correction_id = ? AND ord = ? AND storage = ?
			AND patient_label = ? AND study_label = ? AND series_label = ? AND sop_instance_uid = ''`,
			[]any{id, ord, s.Storage, s.Path.Patient, s.Path.Study, s.Path.Series}, &sum)
		return ToSHA256(sum), err
	}
	m, err := read(tenant.TargetManifest)
	if err != nil {
		return m, tenant.SHA256{}, err
	}
	meta, err := read(tenant.TargetMetadata)
	return m, meta, err
}
