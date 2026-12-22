// SPDX-License-Identifier: Apache-2.0

package transfer

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/correct"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The reasons a job ends with, fixed phrases the contract's Job.reason may
// hold, none naming a value of a file.
const (
	reasonTargetGone    = "the target tenant is gone"
	reasonNoReceiver    = "the target has no enabled receiver of type job with that name"
	reasonSomeFailed    = "some instances were not copied; the source is kept"
	reasonSourceChanged = "the source changed while it was copied; it is kept"
	reasonHeld          = "a hold stops the delete; the copy is kept"
	reasonKept          = "a retention rule keeps the source; the copy is kept"
	reasonDeleteFailed  = "the delete of the source was refused; the copy is kept"
	reasonNothing       = "the target holds nothing to transfer"
	reasonWaited        = "the transfer waited on refusals that pass by themselves for longer than transfer.wait"
	reasonTargetChanged = "the target no longer holds what was copied; the source is kept"
	reasonPreviewDiffer = "the source's delete would cover other instances than were copied; the source is kept"
	reasonSourceGone    = "the source was deleted by something other than this job; the copy is confirmed"
)

// Runner runs the transfer jobs of one source tenant.
type Runner struct {
	cfg Config
	log *slog.Logger
}

// New returns a runner over cfg.
func New(cfg Config) (*Runner, error) {
	switch {
	case cfg.Source == nil || cfg.Storages == nil || cfg.Target == nil || cfg.SourceID == "":
		return nil, fault.New(fault.Internal, "transfer: a runner needs its source, its storages and its targets")
	case cfg.Workers < 0:
		return nil, fault.New(fault.Internal, "transfer: workers are not negative")
	}
	if cfg.Workers == 0 {
		cfg.Workers = DefaultWorkers
	}
	if cfg.ConfirmWait == 0 {
		cfg.ConfirmWait = DefaultConfirmWait
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Runner{cfg: cfg, log: log}, nil
}

// Result is what one pass did.
type Result struct {
	// Step is the step the job was at when the pass ended.
	Step tenant.TransferStep
	// Ended says the job ended (or had).
	Ended bool
	// Waiting says the job goes on at a later pass: the target did not take
	// a file now, a copy is not yet archived, a database or storage did not
	// answer.
	Waiting bool
	// Until is when a later pass may try again, zero for now.
	Until time.Time
}

func (r *Runner) now() time.Time { return r.cfg.Now().UTC().Truncate(time.Microsecond) }

// Run takes the job as far as it goes now, step by step, and returns when it
// ended, when what it waits for has not come, or when ctx ends. It may run
// again at any time and after any stop: every step reads the job's saved
// state first and repeats nothing a record shows done.
func (r *Runner) Run(ctx context.Context, jobID string) (Result, error) {
	tj, err := r.cfg.Source.TransferJob(ctx, jobID)
	if err != nil {
		return Result{}, err
	}
	for {
		res := Result{Step: tj.Step, Ended: tj.Job.State.Ended()}
		if res.Ended {
			return res, nil
		}
		if err := ctx.Err(); err != nil {
			return res, err
		}
		stop, err := r.admit(ctx, tj)
		if err != nil || stop {
			res.Ended = stop
			return res, err
		}
		tgt, err := r.cfg.Target(ctx, tj.TargetTenant)
		switch {
		case fault.KindOf(err) == fault.NotFound:
			return r.end(ctx, tj, tenant.JobFailed, reasonTargetGone)
		case err != nil:
			return r.holdUp(ctx, tj, Result{Step: tj.Step, Waiting: true, Until: r.now().Add(retryWait)}, nil)
		}
		rcv, err := tgt.Receiver(ctx, tj.Receiver)
		switch {
		case fault.KindOf(err) == fault.NotFound, err == nil && (rcv.Type != tenant.ReceiverJob || !rcv.Enabled):
			return r.end(ctx, tj, tenant.JobFailed, reasonNoReceiver)
		case err != nil:
			return r.holdUp(ctx, tj, Result{Step: tj.Step, Waiting: true, Until: r.now().Add(retryWait)}, nil)
		}
		next, err := r.step(ctx, tj, tgt, rcv)
		if err != nil || next.Waiting {
			return r.holdUp(ctx, tj, next, err)
		}
		if next.Ended {
			return next, nil
		}
		if tj, err = r.cfg.Source.TransferJob(ctx, jobID); err != nil {
			return next, err
		}
	}
}

// admit checks again that the key that made the job may still run it, and
// ends the job failed when it may not: its work stops rather than go on in
// the name of a key revoked or demoted since. It reports whether the job
// ended.
func (r *Runner) admit(ctx context.Context, tj tenant.TransferJob) (bool, error) {
	if r.cfg.Authorize == nil || tj.Job.CreatedByKeyID == "" {
		return false, nil
	}
	err := r.cfg.Authorize(ctx, tj.Job.CreatedByKeyID, tj.TargetTenantID)
	var refused *correct.KeyRefused
	if !errors.As(err, &refused) {
		return false, err
	}
	reason := "stopped: the key that made the transfer may no longer run it (" + refused.Why + ")"
	if len(reason) > tenant.MaxFailureLength {
		reason = reason[:tenant.MaxFailureLength]
	}
	r.log.Warn("transfer: a job stopped: the key that made it may no longer run it", "job", tj.Job.ID, "key_id", tj.Job.CreatedByKeyID,
		"reason", refused.Why)
	_, err = r.cfg.Source.EndTransfer(ctx, tj.Job.ID, tenant.JobFailed, reason, r.now())
	return true, err
}

// end ends the job with the state and reason, and answers the pass.
func (r *Runner) end(ctx context.Context, tj tenant.TransferJob, state tenant.JobState, reason string) (Result, error) {
	_, err := r.cfg.Source.EndTransfer(ctx, tj.Job.ID, state, reason, r.now())
	return Result{Step: tenant.TransferEnded, Ended: err == nil}, err
}

// step runs the step the job is at.
func (r *Runner) step(ctx context.Context, tj tenant.TransferJob, tgt Target, rcv tenant.Receiver) (Result, error) {
	switch tj.Step {
	case tenant.TransferListing:
		if err := r.list(ctx, tj); err != nil {
			if fault.KindOf(err) == fault.NotFound {
				return r.end(ctx, tj, tenant.JobFailed, "the source no longer holds what the job names")
			}
			return Result{Step: tj.Step, Waiting: true, Until: r.now().Add(retryWait)}, err
		}
		if _, err := r.cfg.Source.StartTransferStep(ctx, tj.Job.ID, tenant.TransferCopying, r.now()); err != nil {
			return Result{Step: tj.Step}, err
		}
		return Result{Step: tenant.TransferCopying}, nil
	case tenant.TransferCopying:
		waiting, err := r.copyAll(ctx, tj, tgt, rcv)
		if err != nil || waiting {
			return Result{Step: tj.Step, Waiting: true, Until: r.now().Add(retryWait)}, err
		}
		if _, err := r.cfg.Source.StartTransferStep(ctx, tj.Job.ID, tenant.TransferConfirming, r.now()); err != nil {
			return Result{Step: tj.Step}, err
		}
		return Result{Step: tenant.TransferConfirming}, nil
	case tenant.TransferConfirming:
		return r.confirmAll(ctx, tj, tgt, rcv)
	case tenant.TransferDeleting:
		return r.deleteSource(ctx, tj, tgt)
	}
	return Result{Step: tj.Step, Ended: true}, nil
}

// afterConfirm decides what follows a confirming step that settled every
// copied item: the job ends done for a copy and for a move with nothing to
// delete, goes to the delete for a move whose every item is confirmed, and
// ends partial, source kept, when any instance failed.
func (r *Runner) afterConfirm(ctx context.Context, tj tenant.TransferJob) (Result, error) {
	cur, err := r.cfg.Source.TransferJob(ctx, tj.Job.ID)
	if err != nil {
		return Result{Step: tj.Step}, err
	}
	switch {
	case cur.Items.Failed > 0:
		return r.end(ctx, cur, tenant.JobPartial, reasonSomeFailed)
	case cur.Items.Total() == 0:
		return r.end(ctx, cur, tenant.JobDone, reasonNothing)
	case !cur.Move:
		return r.end(ctx, cur, tenant.JobDone, "")
	}
	if _, err := r.cfg.Source.StartTransferStep(ctx, tj.Job.ID, tenant.TransferDeleting, r.now()); err != nil {
		return Result{Step: tj.Step}, err
	}
	return Result{Step: tenant.TransferDeleting}, nil
}

// list reads the catalog's instances of the job's target into its items,
// series by series; it may run again over a job part listed, which adds only
// what is missing.
func (r *Runner) list(ctx context.Context, tj tenant.TransferJob) error {
	return EachSeries(ctx, r.cfg.Source, tj.Job.Target, func(path label.Path, _ tenant.CatalogSeries) error {
		return r.listSeries(ctx, tj.Job.ID, path)
	})
}

// SeriesLister is the catalog's reads of studies and series.
type SeriesLister interface {
	tenant.StudyReads
	tenant.SeriesReads
}

// EachSeries calls fn with the labels and row of each series of the patient or
// study t names, in the catalog's order. A patient or study the catalog
// does not hold is NotFound.
func EachSeries(ctx context.Context, src SeriesLister, t tenant.JobTarget, fn func(label.Path, tenant.CatalogSeries) error) error {
	studies := []string{t.StudyLabel}
	if t.StudyLabel == "" {
		studies = studies[:0]
		page := master.Page{Limit: master.MaxPageLimit}
		for {
			out, err := src.ListStudies(ctx, tenant.StudyFilter{PatientLabel: t.PatientLabel, Order: tenant.OrderLabel}, page)
			if err != nil {
				return err
			}
			for _, s := range out.Items {
				studies = append(studies, s.Label)
			}
			if out.Next == "" {
				break
			}
			page.Cursor = out.Next
		}
	}
	for _, study := range studies {
		seriesList := master.Page{Limit: master.MaxPageLimit}
		for {
			out, err := src.ListSeries(ctx, tenant.SeriesFilter{PatientLabel: t.PatientLabel, StudyLabel: study, Order: tenant.OrderLabel}, seriesList)
			if err != nil {
				return err
			}
			for _, sc := range out.Items {
				if err := fn(label.Path{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label}, sc); err != nil {
					return err
				}
			}
			if out.Next == "" {
				break
			}
			seriesList.Cursor = out.Next
		}
	}
	return nil
}

// listSeries adds the instances of one series to the job's items.
func (r *Runner) listSeries(ctx context.Context, jobID string, path label.Path) error {
	page := master.Page{Limit: tenant.MaxTransferItemBatch}
	for {
		held, next, err := r.cfg.Source.ListHeldInstances(ctx, path, page)
		if err != nil {
			return err
		}
		items := make([]tenant.TransferNewItem, len(held))
		for i, in := range held {
			items[i] = tenant.TransferNewItem{Path: path, SOPInstanceUID: in.SOPInstanceUID, Size: in.Size, SHA256: in.ArchivedSHA256,
				AsReceived: in.Profile.IsZero()}
		}
		if _, err := r.cfg.Source.AddTransferItems(ctx, jobID, items); err != nil {
			return err
		}
		if next == "" {
			return nil
		}
		page.Cursor = next
	}
}

// holdUp answers a pass that did not go on, for refusals that pass by
// themselves or an error: the job keeps waiting, until it has waited longer
// than transfer.wait, when it ends failed so its patient is free again. The
// end of ctx is not a wait. Since when it waits is the job's own record
// (MarkTransferWaiting), written by its first pass that waited and cleared by
// progress (the next step it starts, an item copied or confirmed), so a
// restart of the server, or a new runner, counts on from that pass rather
// than from its own first, and a pass that copied some items before a
// refusal starts the count again. It is read from the record each time: the
// job as this pass read it may hold a wait its own progress has cleared.
//
// A move at its deleting step is never ended by transfer.wait: from the
// first pass of that step its delete may have been made (prepared and not yet
// published, or committed while the answer was lost), and ending the job
// failed then would record "source kept" over a source being deleted. Every
// copy is confirmed by then, so nothing is lost while it waits; the step ends
// on its own checks (a hold, a retention rule, a source or target changed, the
// delete settled).
func (r *Runner) holdUp(ctx context.Context, tj tenant.TransferJob, res Result, err error) (Result, error) {
	if ctx.Err() != nil {
		return res, err
	}
	if tj.Step == tenant.TransferDeleting {
		return res, err
	}
	wait := DefaultWait
	if r.cfg.Wait != nil {
		if w, werr := r.cfg.Wait(ctx); werr == nil && w > 0 {
			wait = w
		}
	}
	since, merr := r.cfg.Source.MarkTransferWaiting(ctx, tj.Job.ID, r.now())
	if merr != nil {
		// The wait is not counted from this pass; the next one records it.
		return res, errors.Join(err, merr)
	}
	if r.now().Sub(since) > wait {
		return r.end(ctx, tj, tenant.JobFailed, reasonWaited)
	}
	return res, err
}
