// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// runWithdrawal applies a withdrawal note (CID 7010 131360, PS3.16
// CP-2507). It reaches what a rejection would: only rejections of its own
// study (IHE RAD TF-2 4.66.4.1.3; other_study), and under scope receiver
// only those received through its own receiver (other_receiver). It undoes
// only the deletes of the instances it names: a delete that also hid an
// instance it does not name (one of a whole series, made by a rejection
// before deletes were made per instance) is left standing, and the target
// is not_found, as is one no rejection hid or whose delete can no longer be
// undone (purging or purged). The delete of an instance whose series the
// delete of the series' last instance hides, which the note does not name,
// is undone with that delete narrowed to its own instance (withdrawBehind),
// so the series shows again with the instances withdrawn and no other. A
// target whose delete was undone is applied.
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
	applied := func(d tenant.RejectionDelete) {
		for _, u := range reach[d.Correction] {
			outcome[u] = tenant.RejectionTargetApplied
		}
		if !touched[d.Rejection] {
			touched[d.Rejection] = true
			touchedOrder = append(touchedOrder, d.Rejection)
		}
	}
	// The deletes whose undo the delete of their series' last instance
	// refuses, by that delete, which the note does not withdraw.
	behind := map[string][]tenant.RejectionDelete{}
	var behindOrder []string
	for _, cid := range order {
		d := byCorrection[cid]
		if int64(len(reach[cid])) != d.Covers {
			continue
		}
		undone, hider, err := e.withdrawDelete(ctx, run, r, d)
		if err != nil {
			return res, err
		}
		if hider != "" {
			if _, ok := behind[hider]; !ok {
				behindOrder = append(behindOrder, hider)
			}
			behind[hider] = append(behind[hider], d)
			continue
		}
		if undone {
			applied(d)
		}
	}
	for _, s := range behindOrder {
		done, err := e.withdrawBehind(ctx, run, r, s, behind[s])
		if err != nil {
			return res, err
		}
		for _, d := range done {
			applied(d)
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
// prepared, or whose undo another delete refuses, is not. hider is, for a
// delete of one instance whose series a delete of the series' last instance
// hides, that delete (withdrawBehind), and empty otherwise.
func (e *Engine) withdrawDelete(ctx context.Context, run RejectRun, w tenant.Rejection, d tenant.RejectionDelete) (undone bool, hider string, err error) {
	old, err := run.Store.Rejection(ctx, d.Rejection)
	if err != nil {
		return false, "", err
	}
	_, err = e.Undo(ctx, d.Correction, withdrawnReason(w), run.Undo(old, d.Correction, e.now()), nil)
	switch {
	case err == nil:
		return true, "", nil
	case ctx.Err() != nil:
		return false, "", ctx.Err()
	case fault.KindOf(err) == fault.Precondition, fault.KindOf(err) == fault.NotFound:
		if b := tenant.OverlapBlockers(err); len(b) == 1 && d.Covers == 1 {
			return false, b[0], nil
		}
		e.cfg.Log.Info("corrections: a withdrawal left a delete standing", "rejection", w.ID, "correction", d.Correction,
			"reason", fault.Message(err))
		return false, "", nil
	}
	return false, "", err
}

// withdrawnReason is the undo reason of the deletes a withdrawal note w
// undoes.
func withdrawnReason(w tenant.Rejection) string { return "withdrawn by rejection " + w.ID }

// withdrawBehind undoes the deletes ds of instances a withdrawal note w
// names whose series the delete series of the series' last instance hides,
// which w does not withdraw (PS3.16 CID 7010 131360: the note undoes the
// rejection of the instances it names, and of no other). The store narrows
// series to a delete of its own instance and undoes the first of ds in one
// transaction (Rejections.NarrowSeriesDelete), so a stop leaves either the
// series hidden as it was or shown with the instances withdrawn; the rest,
// past one transaction's bound, are undone after it one by one, their series
// shown. It answers the deletes undone; a refusal of the store's step leaves
// every one standing, as before, and is logged.
func (e *Engine) withdrawBehind(ctx context.Context, run RejectRun, w tenant.Rejection, series string, ds []tenant.RejectionDelete) ([]tenant.RejectionDelete, error) {
	s, err := e.cfg.Store.Correction(ctx, series)
	if err != nil {
		return nil, ignoreGone(err)
	}
	owners := map[string]tenant.Rejection{}
	owner := func(id string) (tenant.Rejection, error) {
		if o, ok := owners[id]; ok {
			return o, nil
		}
		o, err := run.Store.Rejection(ctx, id)
		owners[id] = o
		return o, err
	}
	so, err := owner(s.RejectionID)
	if err != nil {
		return nil, ignoreGone(err)
	}
	now := e.now()
	step := tenant.SeriesWithdrawal{Series: series, Reason: withdrawnReason(w), Now: now,
		SeriesAudit: run.Narrow(so, series, now).WithDetails("withdrawal", w.ID, "narrowed_to", record.LevelInstance)}
	first := ds[:min(len(ds), tenant.MaxSeriesWithdrawal)]
	for _, d := range first {
		o, err := owner(d.Rejection)
		if err != nil {
			return nil, err
		}
		c, err := e.cfg.Store.Correction(ctx, d.Correction)
		if err != nil {
			return nil, err
		}
		step.Undo = append(step.Undo, tenant.WithdrawnDelete{ID: d.Correction, ShownLine: e.lineShownAgain(ctx, c),
			Audit: run.Undo(o, d.Correction, now).WithDetails("withdrawal", w.ID)})
	}
	got, err := run.Store.NarrowSeriesDelete(ctx, step)
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case fault.KindOf(err) == fault.Precondition, fault.KindOf(err) == fault.NotFound:
		e.cfg.Log.Info("corrections: a withdrawal left the deletes of a series hidden whole standing", "rejection", w.ID,
			"correction", series, "reason", fault.Message(err))
		return nil, nil
	default:
		return nil, err
	}
	e.settle(ctx, got.Series)
	for _, c := range got.Undone {
		if err := e.reached(c, "undone"); err != nil {
			return nil, err
		}
		e.settle(ctx, c)
	}
	done := slices.Clone(first)
	for _, d := range ds[len(first):] {
		undone, _, err := e.withdrawDelete(ctx, run, w, d)
		if err != nil {
			return done, err
		}
		if undone {
			done = append(done, d)
		}
	}
	return done, nil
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
	if _, _, err := e.withdrawDelete(ctx, run, w, tenant.RejectionDelete{Rejection: id, Correction: cur.NoteCorrection}); err != nil {
		return err
	}
	_, err = run.Store.UndoneRejectionTargets(ctx, id, e.now())
	return err
}
