// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Rejection notes as both drivers keep them: a row of rejections per note,
// recorded in the commit that archives the note, and a row of
// rejection_targets per instance it names, by the archive's UIDs only.

// ListRejections is the rejections' list's name, the first field of its
// cursor.
const ListRejections = "tenant-rejections"

// rejectionColumns are a rejection's columns as a read selects them.
const rejectionColumns = `id, title, modifiers, note_instance_uid, note_series_uid, note_study_uid, receiver, reception_id, caller_ae,
	caller_key, caller_address, scope, pending_until, state, ignored_reason, job_id, note_correction, received, changed, caller_certificate`

// rejectionTargetChunk is how many targets one statement writes or names:
// well under SQLite's bound on a statement's parameters.
const rejectionTargetChunk = 500

// scanRejection reads one row of rejectionColumns.
func scanRejection(r Row) (tenant.Rejection, error) {
	var out tenant.Rejection
	var title, modifiers, scope, state string
	var until, received, changed DBTime
	err := r.Scan(&out.ID, &title, &modifiers, &out.NoteInstanceUID, &out.NoteSeriesUID, &out.NoteStudyUID, &out.Receiver,
		&out.ReceptionID, &out.Caller.CallingAETitle, &out.Caller.KeyID, &out.Caller.Address, &scope, &until, &state,
		&out.IgnoredReason, &out.JobID, &out.NoteCorrection, &received, &changed, &out.Caller.CertificateSHA256)
	out.Title, out.Scope, out.State = tenant.RejectionTitle(title), tenant.RejectionScope(scope), tenant.RejectionState(state)
	if modifiers != "" {
		out.Modifiers = strings.Split(modifiers, ",")
	}
	out.PendingUntil, out.Received, out.Changed = until.T, received.T, changed.T
	return out, err
}

// rejectionIn reads one rejection with the lock given, its counts, the
// corrections it made and its study's label; NotFound when there is none.
func rejectionIn(ctx context.Context, tx SendingTx, id, lock string) (tenant.Rejection, error) {
	var out tenant.Rejection
	found := false
	err := tx.Query(ctx, `SELECT `+rejectionColumns+` FROM rejections WHERE id = ?`+lock, []any{id}, func(r Row) error {
		found = true
		var err error
		out, err = scanRejection(r)
		return err
	})
	if err != nil {
		return out, err
	}
	if !found {
		return out, notFound("the tenant has no rejection with this id")
	}
	return out, fillRejection(ctx, tx, &out)
}

// fillRejection reads r's counts, corrections and study label.
func fillRejection(ctx context.Context, tx SendingTx, r *tenant.Rejection) error {
	r.Counts = map[tenant.RejectionOutcome]int64{}
	if err := tx.Query(ctx, `SELECT outcome, count(*) FROM rejection_targets WHERE rejection_id = ? GROUP BY outcome`, []any{r.ID},
		func(row Row) error {
			var o string
			var n int64
			err := row.Scan(&o, &n)
			r.Counts[tenant.RejectionOutcome(o)] = n
			return err
		}); err != nil {
		return err
	}
	r.Corrections = nil
	if err := tx.Query(ctx, `SELECT id FROM corrections WHERE rejection_id = ? ORDER BY id`, []any{r.ID}, func(row Row) error {
		var id string
		err := row.Scan(&id)
		r.Corrections = append(r.Corrections, id)
		return err
	}); err != nil {
		return err
	}
	if _, err := tx.QueryRow(ctx, `SELECT label FROM studies WHERE study_uid = ?`, []any{r.NoteStudyUID}, &r.StudyLabel); err != nil {
		return err
	}
	r.NotePath = label.Path{}
	_, err := tx.QueryRow(ctx, `SELECT s.patient_label, s.study_label, s.label FROM instances AS i JOIN series AS s ON s.id = i.series_id
		WHERE i.sop_instance_uid = ?`, []any{r.NoteInstanceUID}, &r.NotePath.Patient, &r.NotePath.Study, &r.NotePath.Series)
	return err
}

// RecordRejectionNotes records each note of a commit, in the commit's
// transaction, with its targets, and returns the events to write last and
// the audit entries of the notes it ignored to write after them: a note
// recorded already (the step run again) is left as it is, with neither. A
// note applied waits as applying for the runner; one ignored is recorded so.
// A document whose title cannot be read has no rejection to record, only its
// audit entry, written when confirmed, the files this commit archived first,
// holds it.
func (k Sending) RecordRejectionNotes(ctx context.Context, tx SendingTx, c tenant.SeriesCommit, receiver string, confirmed []ArchivedFile) ([]tenant.EventRecord, []master.AuditEntry, error) {
	var events []tenant.EventRecord
	var audits []master.AuditEntry
	for _, n := range c.Notes {
		if n.Title == "" {
			if slices.ContainsFunc(confirmed, func(f ArchivedFile) bool { return f.UID == n.SOPInstanceUID }) {
				audits = append(audits, *n.Audit)
			}
			continue
		}
		r := tenant.Rejection{ID: n.ID, Title: n.Title, Modifiers: n.Modifiers, NoteInstanceUID: n.SOPInstanceUID,
			NoteSeriesUID: c.SeriesUID, NoteStudyUID: c.StudyUID, Receiver: receiver, ReceptionID: c.ReceptionID, Caller: n.Caller,
			Scope: n.Scope, PendingUntil: c.At.Add(n.BeforeStorage), State: tenant.RejectionApplying, IgnoredReason: n.Ignored,
			Received: c.At, Changed: c.At, StudyLabel: c.StudyLabel,
			Counts: map[tenant.RejectionOutcome]int64{tenant.RejectionUndecided: int64(len(n.Targets))}}
		typ := tenant.EventRejectionReceived
		if n.Ignored != "" {
			r.State, typ = tenant.RejectionIgnored, tenant.EventRejectionIgnored
		}
		added, err := tx.Exec(ctx, `INSERT INTO rejections (`+rejectionColumns+`)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', '', ?, ?, ?) ON CONFLICT (note_instance_uid) DO NOTHING`,
			r.ID, string(r.Title), strings.Join(r.Modifiers, ","), r.NoteInstanceUID, r.NoteSeriesUID, r.NoteStudyUID, r.Receiver,
			r.ReceptionID, n.Caller.CallingAETitle, n.Caller.KeyID, n.Caller.Address, string(r.Scope), k.D.Time(r.PendingUntil),
			string(r.State), r.IgnoredReason, k.D.Time(c.At), k.D.Time(c.At), n.Caller.CertificateSHA256)
		if err != nil {
			return nil, nil, err
		}
		if added == 0 {
			continue
		}
		if err := insertRejectionTargets(ctx, tx, r.ID, n.Targets); err != nil {
			return nil, nil, err
		}
		e, err := tenant.NewRejectionEvent(typ, r, c.At)
		if err != nil {
			return nil, nil, err
		}
		events = append(events, e)
		if n.Audit != nil {
			audits = append(audits, *n.Audit)
		}
	}
	return events, audits, nil
}

// insertRejectionTargets writes a note's targets, in its order from 1.
func insertRejectionTargets(ctx context.Context, tx SendingTx, id string, targets []tenant.RejectionRef) error {
	for start := 0; start < len(targets); start += rejectionTargetChunk {
		end := min(start+rejectionTargetChunk, len(targets))
		var b strings.Builder
		args := make([]any, 0, 5*(end-start))
		for i := start; i < end; i++ {
			if i > start {
				b.WriteString(", ")
			}
			b.WriteString("(?, ?, ?, ?, ?, '', '', '', '', '')")
			t := targets[i]
			args = append(args, id, i+1, t.StudyUID, t.SeriesUID, t.InstanceUID)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rejection_targets (rejection_id, ord, study_uid, series_uid, instance_uid, outcome,
			correction_id, patient_label, study_label, series_label) VALUES `+b.String(), args...); err != nil {
			return err
		}
	}
	return nil
}

// ListRejections implements tenant.Rejections: newest first, by id, which
// grows with the time it was made.
func (k Sending) ListRejections(ctx context.Context, page master.Page) ([]tenant.Rejection, string, error) {
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	binding := k.Host.Binding("rejections")
	where, args := "", []any{}
	if page.Cursor != "" {
		f, err := DecodeCursor(page.Cursor, ListRejections, binding, 1)
		if err != nil {
			return nil, "", err
		}
		if tenant.ValidateCorrectionID(f[0]) != nil {
			return nil, "", errBadCursor()
		}
		where, args = ` WHERE id < ?`, append(args, f[0])
	}
	limit := page.Limit
	var out []tenant.Rejection
	err := k.Host.Read(ctx, "the rejections cannot be listed", func(tx SendingTx) error {
		out = nil
		if err := tx.Query(ctx, `SELECT `+rejectionColumns+` FROM rejections`+where+` ORDER BY id DESC LIMIT ?`, append(args, limit+1),
			func(r Row) error {
				x, err := scanRejection(r)
				out = append(out, x)
				return err
			}); err != nil {
			return err
		}
		for i := range out {
			if err := fillRejection(ctx, tx, &out[i]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	rows, last, more := Cut(out, limit)
	if !more {
		return rows, "", nil
	}
	return rows, EncodeCursor(ListRejections, binding, last.ID), nil
}

// Rejection implements tenant.Rejections.
func (k Sending) Rejection(ctx context.Context, id string) (tenant.Rejection, error) {
	if err := tenant.ValidateCorrectionID(id); err != nil {
		return tenant.Rejection{}, notFound("the tenant has no rejection with this id")
	}
	var out tenant.Rejection
	err := k.Host.Read(ctx, "the rejection cannot be read", func(tx SendingTx) error {
		var err error
		out, err = rejectionIn(ctx, tx, id, "")
		return err
	})
	return out, err
}

// RejectionTargets implements tenant.Rejections.
func (k Sending) RejectionTargets(ctx context.Context, id string, after, limit int) ([]tenant.RejectionTarget, error) {
	if err := tenant.ValidateCorrectionID(id); err != nil {
		return nil, notFound("the tenant has no rejection with this id")
	}
	if after < 0 || limit < 1 || limit > tenant.MaxRejectionTargetPage {
		return nil, fault.New(fault.Invalid, "a page of a rejection's targets holds 1 to 1000 targets after a place from 0")
	}
	var out []tenant.RejectionTarget
	err := k.Host.Read(ctx, "the rejection's targets cannot be read", func(tx SendingTx) error {
		out = nil
		if taken, err := exists(ctx, tx, `SELECT 1 FROM rejections WHERE id = ?`, id); err != nil || !taken {
			if err != nil {
				return err
			}
			return notFound("the tenant has no rejection with this id")
		}
		return tx.Query(ctx, `SELECT ord, study_uid, series_uid, instance_uid, outcome, correction_id, patient_label, study_label,
			series_label FROM rejection_targets WHERE rejection_id = ? AND ord > ? ORDER BY ord LIMIT ?`, []any{id, after, limit},
			func(r Row) error {
				var t tenant.RejectionTarget
				var o string
				err := r.Scan(&t.Ord, &t.Ref.StudyUID, &t.Ref.SeriesUID, &t.Ref.InstanceUID, &o, &t.Correction, &t.Path.Patient,
					&t.Path.Study, &t.Path.Series)
				t.Outcome = tenant.RejectionOutcome(o)
				out = append(out, t)
				return err
			})
	})
	return out, err
}

// The rejections the runner works. Each names the condition of the index
// rejections_to_apply as the index has it beside the one state it reads:
// SQLite uses a partial index only for a query that holds its condition.
const (
	// RejectionsApplyingSQL reads the rejections applying; its parameter is
	// the limit.
	RejectionsApplyingSQL = `SELECT ` + rejectionColumns + ` FROM rejections WHERE state IN ('applying', 'applied') AND state = 'applying'
		ORDER BY id LIMIT ?`
	// RejectionsWaitingSQL reads those applied with a target waiting; its
	// parameters are the id to go on after and the limit.
	RejectionsWaitingSQL = `SELECT ` + rejectionColumns + ` FROM rejections WHERE state IN ('applying', 'applied') AND state = 'applied'
		AND id > ? AND EXISTS (SELECT 1 FROM rejection_targets AS t WHERE t.rejection_id = rejections.id AND t.outcome IN ('', 'pending'))
		ORDER BY id LIMIT ?`
)

// RejectionsToApply implements tenant.Rejections.
func (k Sending) RejectionsToApply(ctx context.Context, limit int) ([]tenant.Rejection, error) {
	return k.rejectionsToWork(ctx, limit, RejectionsApplyingSQL, limit)
}

// RejectionsWaiting implements tenant.Rejections.
func (k Sending) RejectionsWaiting(ctx context.Context, after string, limit int) ([]tenant.Rejection, error) {
	if after != "" && tenant.ValidateCorrectionID(after) != nil {
		return nil, fault.New(fault.Invalid, "the rejections waiting are read after a rejection's id")
	}
	return k.rejectionsToWork(ctx, limit, RejectionsWaitingSQL, after, limit)
}

// rejectionsToWork reads one page, of at most limit, of the rejections query
// answers with args, each with its counts.
func (k Sending) rejectionsToWork(ctx context.Context, limit int, query string, args ...any) ([]tenant.Rejection, error) {
	if limit < 1 || limit > master.MaxPageLimit {
		return nil, fault.New(fault.Invalid, "a page of rejections to apply holds 1 to the page size")
	}
	var out []tenant.Rejection
	err := k.Host.Read(ctx, "the rejections to apply cannot be read", func(tx SendingTx) error {
		out = nil
		if err := tx.Query(ctx, query, args, func(r Row) error {
			x, err := scanRejection(r)
			out = append(out, x)
			return err
		}); err != nil {
			return err
		}
		for i := range out {
			if err := fillRejection(ctx, tx, &out[i]); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// PendingRejectionTargets implements tenant.Rejections.
func (k Sending) PendingRejectionTargets(ctx context.Context) (int64, error) {
	var n int64
	err := k.Host.Read(ctx, "the pending rejection targets cannot be counted", func(tx SendingTx) error {
		_, err := tx.QueryRow(ctx, `SELECT count(*) FROM rejection_targets AS t JOIN rejections AS r ON r.id = t.rejection_id
			WHERE t.outcome = 'pending' AND r.state IN ('applying', 'applied')`, nil, &n)
		return err
	})
	return n, err
}

// RejectionDeletesOf implements tenant.Rejections. A delete's cover counts
// the targets it hid, of any rejection: a blocked target names its blocker,
// not a delete that hid it, and is left out.
func (k Sending) RejectionDeletesOf(ctx context.Context, instances []string) ([]tenant.RejectionDelete, error) {
	if len(instances) == 0 {
		return nil, nil
	}
	if len(instances) > tenant.MaxDeletedProbe {
		return nil, fault.New(fault.Invalid, "a lookup of rejections names too many instances")
	}
	args := make([]any, 0, len(instances))
	for _, u := range instances {
		args = append(args, u)
	}
	var out []tenant.RejectionDelete
	err := k.Host.Read(ctx, "the rejections of the instances cannot be looked up", func(tx SendingTx) error {
		out = nil
		return tx.Query(ctx, `SELECT r.id, r.receiver, r.note_study_uid, t.instance_uid, t.correction_id,
			(SELECT count(*) FROM rejection_targets AS x WHERE x.correction_id = t.correction_id AND x.outcome <> 'blocked')
			FROM rejection_targets AS t JOIN rejections AS r ON r.id = t.rejection_id
			WHERE t.instance_uid IN (`+marks(len(args))+`) AND t.outcome = 'applied' AND t.correction_id <> ''
			AND r.state IN ('applying', 'applied') AND r.title <> '131360' ORDER BY t.correction_id DESC, t.instance_uid`,
			args, func(r Row) error {
				var d tenant.RejectionDelete
				err := r.Scan(&d.Rejection, &d.Receiver, &d.StudyUID, &d.InstanceUID, &d.Correction, &d.Covers)
				out = append(out, d)
				return err
			})
	})
	return out, err
}

// recordRejectionDelete records, in the prepare's transaction, the delete a
// rejection made: on the correction, the rejection's id and whether only a
// person purges it; on the targets it covers (or on the rejection, for the
// note's own delete), the correction's id. A target given a delete already
// refuses the second, so a step run again never covers one twice.
func (k Sending) recordRejectionDelete(ctx context.Context, tx SendingTx, p tenant.CorrectionPrepare) error {
	o := p.Rejection
	if _, err := tx.Exec(ctx, `UPDATE corrections SET rejection_id = ?, manual_purge = ? WHERE id = ?`, o.ID, k.D.Bool(o.ManualPurge),
		p.ID); err != nil {
		return err
	}
	if o.Note {
		n, err := tx.Exec(ctx, `UPDATE rejections SET note_correction = ? WHERE id = ? AND note_correction = ''`, p.ID, o.ID)
		if err != nil {
			return err
		}
		if n != 1 {
			return tenant.Precondition("the rejection's note has its delete already")
		}
		return nil
	}
	for start := 0; start < len(o.Ords); start += rejectionTargetChunk {
		end := min(start+rejectionTargetChunk, len(o.Ords))
		args := []any{p.ID, o.ID}
		for _, ord := range o.Ords[start:end] {
			args = append(args, ord)
		}
		n, err := tx.Exec(ctx, `UPDATE rejection_targets SET correction_id = ? WHERE rejection_id = ? AND ord IN (`+marks(end-start)+`)
			AND correction_id = '' AND outcome IN ('', 'pending')`, args...)
		if err != nil {
			return err
		}
		if n != int64(end-start) {
			return tenant.Precondition("a target of the rejection has its delete already")
		}
	}
	return nil
}
