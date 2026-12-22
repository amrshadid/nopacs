// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// RejectRun is what one pass over a rejection note needs (Engine.RunRejection).
type RejectRun struct {
	// Store is the tenant's rejections.
	Store tenant.Rejections
	// Allows answers why the receiver's policy no longer allows r, one of
	// tenant's Ignored phrases, or "" when it does: the policy is read
	// again at each pass, so a caller removed, a title disabled or a
	// receiver gone stops a rejection not yet applied.
	Allows func(ctx context.Context, r tenant.Rejection) (string, error)
	// Audit returns the audit entry of a delete the rejection makes of
	// target at now.
	Audit func(r tenant.Rejection, target tenant.CorrectionTarget, now time.Time) master.AuditEntry
	// Done returns the rejection's own durable entry once it is applied or
	// ignored: its title, counts and corrections.
	Done func(r tenant.Rejection, now time.Time) master.AuditEntry
	// Undo returns the audit entry of the undo of one of the deletes of the
	// rejections a withdrawal note names.
	Undo func(r tenant.Rejection, correction string, now time.Time) master.AuditEntry
}

// RejectResult is what one pass did to a rejection.
type RejectResult struct {
	// Rejection is the rejection as the pass left it.
	Rejection tenant.Rejection
	// Waiting counts its targets left for a later pass: a delete still
	// prepared, an overlap with another correction, a database or storage
	// that did not answer.
	Waiting int
	// Busy says another rejection's job runs: this one waits its turn.
	Busy bool
}

// rejectionReason is the reason a rejection's deletes carry: the title's
// code and meaning (PS3.16 CID 7010), as tenant.RejectionTitle.DeleteReason
// fixes it.
func rejectionReason(t tenant.RejectionTitle) string { return t.DeleteReason() }

// RunRejection works one pass of a rejection: the policy is read again
// (while it is applying, or applied with targets left), and while it is
// applying its job started (one at a time per tenant); then its targets are
// matched against the catalog and each is hidden through the ordinary
// delete (Delete), never a second path, one delete per instance: two notes
// naming parts of one series each hide their own instances and never
// overlap (the delete of the last instance a series shows is a delete of
// the series, which the store lets stand beside the other instances'
// rejection deletes). A hold or a rule's keep-at-least refuses as for any
// delete and is recorded on the target; a peer can never override them. A
// target another study holds, or (scope receiver) another receiver brought,
// is refused. A target not archived yet waits as pending until the note's
// window ends; one another correction covers waits as long, then is
// blocked. A retention-expired note is then deleted itself.
//
// The first pass that leaves no target refused for a moment (a delete still
// prepared, a target moved meanwhile, an error) applies the rejection, with
// its durable audit entry, and ends its job, even while targets still wait
// as pending or held up by another correction: a later pass, woken by an
// arrival or by the interval, decides those, so one note that cannot finish
// never keeps the tenant's one rejection job from the next. A policy that no
// longer allows an applied rejection ends its waiting targets not_found.
func (e *Engine) RunRejection(ctx context.Context, run RejectRun, r tenant.Rejection) (RejectResult, error) {
	res := RejectResult{Rejection: r}
	why, err := run.Allows(ctx, r)
	if err != nil {
		return res, err
	}
	switch {
	case r.State == tenant.RejectionApplying && why != "":
		done, err := run.Store.FinishRejection(ctx, r.ID, why, e.now(), auditOf(run.Done, r, why, e.now()))
		res.Rejection = done
		return res, err
	case r.State == tenant.RejectionApplying:
		started, err := run.Store.StartRejection(ctx, r.ID, e.now())
		if fault.KindOf(err) == fault.Precondition {
			res.Busy = true
			return res, nil
		}
		if err != nil {
			return res, err
		}
		r, res.Rejection = started, started
	case why != "":
		return e.revokedTargets(ctx, run, r, why)
	}
	if r.Title == tenant.TitleWithdrawn {
		return e.runWithdrawal(ctx, run, r)
	}
	if _, err := run.Store.SettleRejectionTargets(ctx, r.ID, e.now()); err != nil {
		return res, err
	}
	matches, err := run.Store.MatchRejectionTargets(ctx, r.ID)
	if err != nil {
		return res, err
	}
	now := e.now()
	var decided []tenant.RejectionDecision
	var ready []tenant.RejectionMatch
	for _, m := range matches {
		switch {
		case !m.Found && now.Before(r.PendingUntil):
			if m.Target.Outcome != tenant.RejectionPending {
				decided = append(decided, tenant.RejectionDecision{Ord: m.Target.Ord, Outcome: tenant.RejectionPending})
			}
		case !m.Found:
			decided = append(decided, tenant.RejectionDecision{Ord: m.Target.Ord, Outcome: tenant.RejectionNotFound})
		case m.StudyUID != r.NoteStudyUID || m.Target.Ref.StudyUID != r.NoteStudyUID:
			// IHE RAD TF-2 4.66.4.1.3: a note names instances of its own
			// study; one of another study is never touched.
			decided = append(decided, tenant.RejectionDecision{Ord: m.Target.Ord, Outcome: tenant.RejectionOtherStudy, Path: m.Path})
		case r.Scope != tenant.ScopeTenant && m.Receiver != r.Receiver:
			decided = append(decided, tenant.RejectionDecision{Ord: m.Target.Ord, Outcome: tenant.RejectionOtherReceiver, Path: m.Path})
		default:
			ready = append(ready, m)
		}
	}
	if len(decided) > 0 {
		if err := run.Store.DecideRejectionTargets(ctx, r.ID, decided, now); err != nil {
			return res, err
		}
	}
	var errs []error
	retries := 0
	for _, m := range ready {
		t := tenant.CorrectionTarget{Patient: m.Path.Patient, Study: m.Path.Study, Series: m.Path.Series, Instance: m.Target.Ref.InstanceUID}
		w, err := e.rejectTarget(ctx, run, r, t, m.Target.Ord, m.Path)
		if w != settled {
			res.Waiting++
		}
		if w == retry {
			retries++
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	if r.Title == tenant.TitleRetention && r.NoteCorrection == "" && r.NotePath.Series != "" && res.Waiting == 0 && len(errs) == 0 {
		if err := e.deleteNote(ctx, run, r); err != nil {
			res.Waiting++
			retries++
			errs = append(errs, err)
		}
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if retries > 0 || len(errs) > 0 {
		// A target refused for a moment keeps the rejection applying, and
		// its job, until a later pass decides it: its durable entry then
		// counts what it did.
		cur, err := run.Store.Rejection(ctx, r.ID)
		if err == nil {
			res.Rejection = cur
		}
		return res, errors.Join(append(errs, err)...)
	}
	res, err = e.finishRejection(ctx, run, r, res)
	return res, err
}

// finishRejection reads the rejection again and, while it is applying,
// applies it and ends its job, whatever targets still wait for a later
// pass: pending ones, and ones another correction holds up.
func (e *Engine) finishRejection(ctx context.Context, run RejectRun, r tenant.Rejection, res RejectResult) (RejectResult, error) {
	cur, err := run.Store.Rejection(ctx, r.ID)
	if err != nil {
		return res, err
	}
	res.Rejection = cur
	if cur.State != tenant.RejectionApplying {
		return res, nil
	}
	done, err := run.Store.FinishRejection(ctx, r.ID, "", e.now(), auditOf(run.Done, cur, "", e.now()))
	res.Rejection = done
	return res, err
}

// revokedTargets ends not_found each target of an applied rejection that
// still waits for its instance or its turn, once the receiver's policy no
// longer allows the rejection (why): an instance archived after the policy
// changed is never hidden by it. A target a delete already covers is left
// to that delete.
func (e *Engine) revokedTargets(ctx context.Context, run RejectRun, r tenant.Rejection, why string) (RejectResult, error) {
	res := RejectResult{Rejection: r}
	if _, err := run.Store.SettleRejectionTargets(ctx, r.ID, e.now()); err != nil {
		return res, err
	}
	matches, err := run.Store.MatchRejectionTargets(ctx, r.ID)
	if err != nil || len(matches) == 0 {
		return res, err
	}
	decided := make([]tenant.RejectionDecision, 0, len(matches))
	for _, m := range matches {
		decided = append(decided, tenant.RejectionDecision{Ord: m.Target.Ord, Outcome: tenant.RejectionNotFound, Path: m.Path})
	}
	if err := run.Store.DecideRejectionTargets(ctx, r.ID, decided, e.now()); err != nil {
		return res, err
	}
	e.cfg.Log.Warn("corrections: a rejection's waiting targets end not_found", "rejection", r.ID, "targets", len(decided), "reason", why)
	cur, err := run.Store.Rejection(ctx, r.ID)
	if err == nil {
		res.Rejection = cur
	}
	return res, err
}

// auditOf returns the rejection's durable entry, refused with the reason
// when it was ignored, or nil when the run makes none.
func auditOf(done func(tenant.Rejection, time.Time) master.AuditEntry, r tenant.Rejection, ignored string, now time.Time) *master.AuditEntry {
	if done == nil {
		return nil
	}
	a := done(r, now)
	if ignored != "" {
		a.Outcome, a.Reason = master.OutcomeRefused, ignored
	}
	return &a
}

// targetWait is whether a target of a rejection waits for a later pass, and
// why.
type targetWait int

const (
	// settled is a target whose outcome is recorded.
	settled targetWait = iota
	// heldUp is a target another correction covers, waiting within the
	// note's window: it does not keep the tenant's rejection job.
	heldUp
	// retry is a target refused for a moment (a delete still prepared, a
	// target moved meanwhile, a database or storage that did not answer):
	// the rejection keeps its job and is tried again at the next pass.
	retry
)

// rejectTarget deletes one target of a rejection, the instance at ord, or
// records why not, and answers whether it waits for a later pass.
func (e *Engine) rejectTarget(ctx context.Context, run RejectRun, r tenant.Rejection, t tenant.CorrectionTarget, ord int, path label.Path) (targetWait, error) {
	decide := func(o tenant.RejectionOutcome, blocker string) (targetWait, error) {
		d := tenant.RejectionDecision{Ord: ord, Outcome: o, Path: path, Blocker: blocker}
		return settled, run.Store.DecideRejectionTargets(ctx, r.ID, []tenant.RejectionDecision{d}, e.now())
	}
	p, err := e.Preview(ctx, t)
	if err != nil {
		return e.rejectRefusal(ctx, r, err, decide)
	}
	switch {
	case len(p.Holds) > 0:
		return decide(tenant.RejectionHeld, "")
	case p.StudiesUnderMinimum > 0:
		return decide(tenant.RejectionRetentionMinimum, "")
	}
	now := e.now()
	_, err = e.Delete(ctx, DeleteRequest{Target: t, Reason: rejectionReason(r.Title), Confirm: p.Confirm,
		Rejection: &tenant.RejectionOrigin{ID: r.ID, Ords: []int{ord}, ManualPurge: r.Title.ManualPurge()}, Audit: run.Audit(r, t, now)})
	if err != nil {
		return e.rejectRefusal(ctx, r, err, decide)
	}
	return decide(tenant.RejectionTargetApplied, "")
}

// rejectRefusal answers what a refusal of a target's preview or delete makes
// of it: held or retention_minimum for those refusals; for an overlap with
// another correction, a wait for the next pass until the note's window ends
// (its before-storage time, the wait a peer was promised), then blocked
// with the first blocking correction named; a wait for the next pass for a
// target gone meanwhile (it is matched again), a delete still prepared, or
// a failure that may pass by itself (the error itself, then).
func (e *Engine) rejectRefusal(ctx context.Context, r tenant.Rejection, err error, decide func(tenant.RejectionOutcome, string) (targetWait, error)) (targetWait, error) {
	switch {
	case ctx.Err() != nil:
		return retry, ctx.Err()
	case errors.Is(err, tenant.ErrHeld):
		return decide(tenant.RejectionHeld, "")
	case errors.Is(err, tenant.ErrRetentionMinimum):
		return decide(tenant.RejectionRetentionMinimum, "")
	case errors.Is(err, tenant.ErrOverlap):
		blockers := tenant.OverlapBlockers(err)
		switch {
		case len(blockers) == 0:
			// An overlap with no correction named is one still being
			// prepared: it ends by itself.
			return retry, nil
		case !e.now().Before(r.PendingUntil):
			return decide(tenant.RejectionBlocked, blockers[0])
		}
		return heldUp, nil
	case errors.Is(err, errTokenMismatch):
		return retry, nil
	}
	switch fault.KindOf(err) {
	case fault.NotFound, fault.Precondition:
		return retry, nil
	case fault.Unavailable, fault.Exhausted, fault.Internal:
		return retry, err
	}
	e.cfg.Log.Warn("corrections: a rejection's delete was refused; it is tried again at the next pass", "rejection", r.ID,
		"kind", fault.KindOf(err).String(), "reason", fault.Message(err))
	return retry, nil
}

// deleteNote deletes a retention-expired note itself, with its targets
// (IHE RAD TF-2 4.66.4.4.3), by a delete of its own that purges by itself.
func (e *Engine) deleteNote(ctx context.Context, run RejectRun, r tenant.Rejection) error {
	t := tenant.CorrectionTarget{Patient: r.NotePath.Patient, Study: r.NotePath.Study, Series: r.NotePath.Series, Instance: r.NoteInstanceUID}
	p, err := e.Preview(ctx, t)
	if err != nil {
		return ignoreGone(err)
	}
	if len(p.Holds) > 0 || p.StudiesUnderMinimum > 0 {
		return nil
	}
	_, err = e.Delete(ctx, DeleteRequest{Target: t, Reason: rejectionReason(r.Title), Confirm: p.Confirm,
		Rejection: &tenant.RejectionOrigin{ID: r.ID, Note: true}, Audit: run.Audit(r, t, e.now())})
	return ignoreGone(err)
}

// ignoreGone answers nil for a refusal that leaves nothing to do: the
// target gone, held, kept by a rule, or the note's delete made already.
func ignoreGone(err error) error {
	switch {
	case err == nil, errors.Is(err, tenant.ErrHeld), errors.Is(err, tenant.ErrRetentionMinimum):
		return nil
	}
	switch fault.KindOf(err) {
	case fault.NotFound, fault.Precondition:
		return nil
	}
	return err
}

// runWithdrawal applies a withdrawal note (CID 7010 131360, PS3.16
// CP-2507). It reaches what a rejection would: only rejections of its own
// study (IHE RAD TF-2 4.66.4.1.3; other_study), and under scope receiver
// only those received through its own receiver (other_receiver). It undoes
// only the deletes of the instances it names: a delete that also hid an
// instance it does not name (one of a whole series, made by a rejection
// before deletes were made per instance) is left standing, and the target
// is not_found, as is one no rejection hid or whose delete can no longer be
// undone (purging or purged). A target whose delete was undone is applied.
// Each rejection a delete of was undone records its targets undone, and is
// undone itself once no delete of it stands (a retention-expired note's own
// delete undone with the last of them); one partly withdrawn stays applied.
func (e *Engine) runWithdrawal(ctx context.Context, run RejectRun, r tenant.Rejection) (RejectResult, error) {
	res := RejectResult{Rejection: r}
	matches, err := run.Store.MatchRejectionTargets(ctx, r.ID)
	if err != nil {
		return res, err
	}
	outcome := map[string]tenant.RejectionOutcome{}
	var uids []string
	for _, m := range matches {
		u := m.Target.Ref.InstanceUID
		if m.Target.Ref.StudyUID != r.NoteStudyUID {
			outcome[u] = tenant.RejectionOtherStudy
			continue
		}
		outcome[u] = tenant.RejectionNotFound
		uids = append(uids, u)
	}
	var deletes []tenant.RejectionDelete
	for start := 0; start < len(uids); start += tenant.MaxDeletedProbe {
		part, err := run.Store.RejectionDeletesOf(ctx, uids[start:min(start+tenant.MaxDeletedProbe, len(uids))])
		if err != nil {
			return res, err
		}
		deletes = append(deletes, part...)
	}
	// A delete is undone only when every instance it hid is named here and
	// may be reached: newest first, so the delete of a series' last instance
	// is undone before those of the instances beside it, whose undo it
	// refuses while it stands.
	slices.SortStableFunc(deletes, func(a, b tenant.RejectionDelete) int { return strings.Compare(b.Correction, a.Correction) })
	reach := map[string][]string{}
	var order []string
	byCorrection := map[string]tenant.RejectionDelete{}
	for _, d := range deletes {
		switch {
		case d.Rejection == r.ID:
			continue
		case d.StudyUID != r.NoteStudyUID:
			refuse(outcome, d.InstanceUID, tenant.RejectionOtherStudy)
			continue
		case r.Scope != tenant.ScopeTenant && d.Receiver != r.Receiver:
			refuse(outcome, d.InstanceUID, tenant.RejectionOtherReceiver)
			continue
		}
		if _, ok := byCorrection[d.Correction]; !ok {
			order = append(order, d.Correction)
			byCorrection[d.Correction] = d
		}
		reach[d.Correction] = append(reach[d.Correction], d.InstanceUID)
	}
	touched := map[string]bool{}
	var touchedOrder []string
	for _, cid := range order {
		d := byCorrection[cid]
		if int64(len(reach[cid])) != d.Covers {
			continue
		}
		undone, err := e.withdrawDelete(ctx, run, r, d)
		if err != nil {
			return res, err
		}
		if !undone {
			continue
		}
		for _, u := range reach[cid] {
			outcome[u] = tenant.RejectionTargetApplied
		}
		if !touched[d.Rejection] {
			touched[d.Rejection] = true
			touchedOrder = append(touchedOrder, d.Rejection)
		}
	}
	for _, id := range touchedOrder {
		if err := e.settleWithdrawn(ctx, run, r, id); err != nil {
			return res, err
		}
	}
	var decided []tenant.RejectionDecision
	for _, m := range matches {
		decided = append(decided, tenant.RejectionDecision{Ord: m.Target.Ord, Outcome: outcome[m.Target.Ref.InstanceUID], Path: m.Path})
	}
	if len(decided) > 0 {
		if err := run.Store.DecideRejectionTargets(ctx, r.ID, decided, e.now()); err != nil {
			return res, err
		}
	}
	return e.finishRejection(ctx, run, r, res)
}

// refuse records o for an instance of a withdrawal note no delete has been
// undone for: a refusal of one rejection's delete keeps the instance from
// reading as one no rejection hid.
func refuse(outcome map[string]tenant.RejectionOutcome, uid string, o tenant.RejectionOutcome) {
	if outcome[uid] == tenant.RejectionNotFound {
		outcome[uid] = o
	}
}

// withdrawDelete undoes one delete of a rejection a withdrawal note w
// names, and reports whether it was undone: a delete purging, purged, still
// prepared, or whose undo another delete refuses, is not.
func (e *Engine) withdrawDelete(ctx context.Context, run RejectRun, w tenant.Rejection, d tenant.RejectionDelete) (bool, error) {
	old, err := run.Store.Rejection(ctx, d.Rejection)
	if err != nil {
		return false, err
	}
	_, err = e.Undo(ctx, d.Correction, "withdrawn by rejection "+w.ID, run.Undo(old, d.Correction, e.now()), nil)
	switch {
	case err == nil:
		return true, nil
	case ctx.Err() != nil:
		return false, ctx.Err()
	case fault.KindOf(err) == fault.Precondition, fault.KindOf(err) == fault.NotFound:
		e.cfg.Log.Info("corrections: a withdrawal left a delete standing", "rejection", w.ID, "correction", d.Correction,
			"reason", fault.Message(err))
		return false, nil
	}
	return false, err
}

// settleWithdrawn records the targets of rejection id whose deletes a
// withdrawal note w undid undone; once only the note's own delete of a
// retention-expired rejection stands, it is undone too, so the rejection
// is recorded undone with nothing of it left hidden.
func (e *Engine) settleWithdrawn(ctx context.Context, run RejectRun, w tenant.Rejection, id string) error {
	cur, err := run.Store.UndoneRejectionTargets(ctx, id, e.now())
	if err != nil || cur.State == tenant.RejectionUndone || cur.NoteCorrection == "" || cur.Counts[tenant.RejectionTargetApplied] > 0 {
		return err
	}
	if _, err := e.withdrawDelete(ctx, run, w, tenant.RejectionDelete{Rejection: id, Correction: cur.NoteCorrection}); err != nil {
		return err
	}
	_, err = run.Store.UndoneRejectionTargets(ctx, id, e.now())
	return err
}

// UndoRejection undoes every delete a rejection made, through the
// corrections' own undo, then records the rejection undone. A rejection
// with a delete purging or purged cannot be undone: nothing is undone, and
// the refusal says so. audit returns the entry of each delete's undo, or,
// with an empty correction, the one entry of an undo with no delete to
// undo, written with the rejection's change of state.
func (e *Engine) UndoRejection(ctx context.Context, store tenant.Rejections, id, reason string,
	audit func(r tenant.Rejection, correction string, now time.Time) master.AuditEntry, guard tenant.Guard) (tenant.Rejection, error) {
	r, err := store.Rejection(ctx, id)
	if err != nil {
		return r, err
	}
	if r.State == tenant.RejectionUndone {
		return r, nil
	}
	if r.State == tenant.RejectionIgnored {
		return r, tenant.Precondition("an ignored rejection hid nothing to undo")
	}
	var standing []tenant.Correction
	for _, cid := range r.Corrections {
		c, err := e.cfg.Store.Correction(ctx, cid)
		if err != nil {
			return r, err
		}
		switch c.State {
		case record.StatePurging, record.StatePurged:
			return r, tenant.Precondition("a delete of the rejection was purged; it can no longer be undone")
		case record.StatePrepared:
			return r, fault.New(fault.Unavailable, "a delete of the rejection is still being made; try again")
		case record.StateCommitted:
			standing = append(standing, c)
		}
	}
	// Newest first: the delete of a series' last instance refuses the undo of
	// the deletes of the instances beside it while it stands.
	for _, c := range slices.Backward(standing) {
		if _, err := e.Undo(ctx, c.ID, reason, audit(r, c.ID, e.now()), guard); err != nil {
			return r, err
		}
	}
	now := e.now()
	if len(standing) > 0 {
		return store.UndoneRejection(ctx, id, now, nil, nil)
	}
	entry := audit(r, "", now)
	return store.UndoneRejection(ctx, id, now, &entry, guard)
}

// RejectionSummary is the details of a rejection's durable audit entry:
// its title, its counts by outcome and its corrections, each bounded.
func RejectionSummary(r tenant.Rejection) map[string]string {
	d := map[string]string{"rejection": r.ID, "title": string(r.Title), "receiver": r.Receiver}
	var counts []string
	for _, o := range tenant.RejectionOutcomes() {
		if n := r.Counts[o]; n > 0 && o != tenant.RejectionUndecided {
			counts = append(counts, string(o)+"="+strconv.FormatInt(n, 10))
		}
	}
	d["counts"] = strings.Join(counts, ",")
	var ids strings.Builder
	for _, c := range r.Corrections {
		if ids.Len()+len(c)+1 > master.MaxAuditDetailValueLength {
			break
		}
		if ids.Len() > 0 {
			ids.WriteByte(',')
		}
		ids.WriteString(c)
	}
	d["corrections"] = ids.String()
	if r.Caller.CallingAETitle != "" {
		d["calling_ae_title"] = r.Caller.CallingAETitle
	}
	if r.Caller.KeyID != "" {
		d["caller_key_id"] = r.Caller.KeyID
	}
	if r.Caller.CertificateSHA256 != "" {
		d["caller_certificate_sha256"] = r.Caller.CertificateSHA256
	}
	return d
}
