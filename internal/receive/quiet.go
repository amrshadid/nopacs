// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"errors"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// quiet decides whether a receiving reception is complete, and completes it.
//
// Order of effects, each safe to repeat or to stop after:
//
//  1. Read the reception. One past receiving took this step before a
//     crash: its unit is completed with the unit its state needs (3 again).
//  2. Decide with reception.Completion from the stored start and last file
//     times, the last file time taken no earlier than this process's start:
//     a sender could not send while the server was down, so a reception
//     that was receiving across a restart gets a whole quiet period from
//     the restart before it is called complete, instead of being cut at
//     once and splitting a study whose sender is still retrying. Not yet
//     complete: the unit is completed with a new quiet unit due when the
//     decision says, in one transaction (CompleteWork with next), so the
//     reception always has its unit.
//  3. Wait while the batcher holds files decided for this reception whose
//     senders were answered and whose rows are not written yet, queued or
//     on its retry list after a failed write (batcher.awaiting): closing it
//     first would split the study. A file whose check could not decide yet
//     has no reception, so the receptions of its receiver wait for it too,
//     but those of a study it is known not to be of: the check that failed
//     had read its header, or its source named its study. Neither wait lasts
//     past Config.RetryGrace from the file's first failure: a reception
//     closed after that refuses the file when it is decided, and it opens
//     the next arrival. The wait is kept in memory only: Start runs Recover before the
//     batcher and the workers, and Recover writes the row of every file a
//     crash left without one that it can decide, so those rows are there
//     before any quiet step runs; the restart rule of 2 gives senders still
//     retrying a whole quiet period. Then take the quiet step, guarded by
//     the last file time the decision read
//     (ReceptionStep.LastFile): a batch of files written after the decision
//     moves that time, the step is refused with ErrStateChanged, and the
//     decision is made again. A batch written after the step is refused by
//     the store as closed, and its files open the next arrival.
//     Before the step, the files its receiver holds deface_failed for a
//     series the reception holds files of are released into it
//     (gatherDefaceParts), so the series is defaced whole; a crash between
//     two releases leaves the rest for the next run.
//  4. Complete the unit with the identify unit, in one transaction. A crash
//     between 3 and 4 leaves the unit leased; when its lease ends it is
//     claimed again and 1 completes it.
func (p *Pipeline) quiet(ctx context.Context, w tenant.Work) error {
	// The mark a max open time wait keeps (batcher.awaiting) lives only
	// while this step reschedules itself to wait: every other way out
	// drops it, an error included, so a later run never closes the
	// reception over a file handed over after an earlier run's mark.
	waiting := false
	defer func() {
		if !waiting {
			p.batch.forget(w.ReceptionID)
		}
	}()
	for {
		r, _, err := p.store.Reception(ctx, w.ReceptionID)
		if err != nil {
			return err
		}
		if r.State != reception.Receiving {
			p.receptions.drop(r.ID)
			return p.completeFor(ctx, w, r)
		}
		quiet, maxOpen := tenant.DefaultQuietPeriod, tenant.DefaultMaxOpenTime
		rcv, err := p.receivers.get(ctx, r.Receiver)
		switch {
		case err == nil:
			quiet, maxOpen = rcv.QuietPeriod, rcv.MaxOpenTime
		case fault.KindOf(err) != fault.NotFound:
			return err
		}
		// A receiver that is gone is taken as one that may de-identify, which
		// waits for more files, never fewer (batcher.awaiting).
		deidentifies := err != nil || rcv.Deidentifies()
		now := p.now()
		last := r.LastFile
		if last.Before(p.started) {
			last = p.started
		}
		d, err := reception.Completion(reception.Timing{Opened: r.Started, LastFile: last, Quiet: quiet, MaxOpen: maxOpen}, now)
		if err != nil {
			return fault.Wrap(fault.Internal, err, "the receiver's quiet period cannot be applied")
		}
		if !d.Complete {
			next := unitFor(kindQuiet, r.ID, d.Due)
			return p.complete(ctx, w, &next)
		}
		// A file the sender was answered for may have no row yet: the batcher
		// writes the rows a moment after the answer, and a reception closed in
		// that moment would take the file as the first of another. The
		// decision is made again when the batcher has written this
		// reception's files: all those handed over until now for a quiet
		// reception, those handed over before the first wait for one past
		// its max open time. Files of other receptions never hold it
		// (awaiting). The max open time is looked at itself, not the
		// decision's reason, since quiet wins when both hold: rows written
		// later than the quiet period after their files came (a slow
		// database) make a reception whose sender never stops look quiet,
		// and a fresh mark at each run would then hold it for ever.
		timedOut := !now.Before(d.Opened.Add(maxOpen))
		if p.batch.awaiting(r.ID, r.Receiver, r.StudyUID, deidentifies, timedOut) {
			waiting = timedOut
			next := unitFor(kindQuiet, r.ID, now.Add(p.cfg.BatchInterval))
			return p.complete(ctx, w, &next)
		}
		// The parts of its series held for defacing are taken in now, while
		// the reception still receives, so its archive step decides on the
		// series whole (gatherDefaceParts). The releases move the last file
		// time; they are this step's own, so the step is guarded by the time
		// they left rather than decided again.
		if n, err := p.gatherDefaceParts(ctx, r); err != nil {
			return err
		} else if n > 0 {
			if r, _, err = p.store.Reception(ctx, r.ID); err != nil {
				return err
			}
		}
		p.at("quiet.before-step")
		_, err = p.step(ctx, w, tenant.ReceptionStep{ID: r.ID, From: reception.Receiving, Event: reception.Quiet, LastFile: r.LastFile})
		if errors.Is(err, tenant.ErrStateChanged) {
			continue
		}
		if err != nil {
			return err
		}
		p.receptions.drop(r.ID)
		p.at("quiet.after-step")
		next := unitFor(kindIdentify, r.ID, p.now())
		return p.complete(ctx, w, &next)
	}
}
