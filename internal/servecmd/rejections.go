// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/correct"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The pace of rejection notes.
const (
	// rejectionInterval is how often a tenant's rejections not yet applied,
	// or with a target pending, are worked; an archived note or an instance
	// a pending target waits for wakes the loop at once, and again when its
	// reception ends (a delete waits for every reception of its study to
	// end).
	rejectionInterval = 5 * time.Second
	// rejectionPage is the most rejections one pass reads of those not yet
	// applied, and again of those applied with a target waiting.
	rejectionPage = 100
	// rejectionDeleteMethod is the method of the audit entry of each delete
	// a rejection makes, written as the server's.
	rejectionDeleteMethod = "correction.rejection"
	// rejectionUndoMethod is the method of the audit entry of each undo a
	// withdrawal note makes.
	rejectionUndoMethod = "correction.rejection_withdrawn"
	// rejectionNarrowMethod is the method of the audit entry of a delete of
	// a series' last instance a withdrawal note narrows to that instance
	// alone: it stays committed, the series shown again around it.
	rejectionNarrowMethod = "correction.rejection_narrowed"
)

// tenantRejections runs one tenant's rejection notes: each rejection
// applying, or applied with a target pending, is worked through the
// corrections engine (correct.Engine.RunRejection), whose deletes are the
// ordinary ones; pending targets past their window are not_found. The state
// is the database's, so a restart goes on where the last pass stopped.
type tenantRejections struct {
	w    *tenantWork
	name string
	// st is the tenant's database as the background work writes it, each
	// write fenced; base is the database as the registry answered it.
	st   tenantDB
	base tenantDB
	log  *slog.Logger
	// wake rings when a note is archived, or an instance while a target
	// waits (tenantWork.WakeRejections).
	wake *bell
	// waited is the id of the last rejection with a target waiting a pass
	// read: the next goes on after it (waiting). Memory only: a restart
	// begins again at the oldest.
	waited string
}

// run works the rejections until ctx ends (idleLoop).
func (b *tenantRejections) run(ctx context.Context) {
	idleLoop{first: rejectionInterval, max: maxJobPoll, wake: b.wake}.run(ctx, b.once, func(err error) {
		b.log.Warn("rejections: a pass could not finish; it goes on at the next", "kind", fault.KindOf(err).String(),
			"reason", fault.Message(err))
	})
}

// once works every rejection to apply, expires pending targets past their
// window, and tells the pipeline how many targets still wait.
func (b *tenantRejections) once(ctx context.Context) (bool, error) {
	es := b.w.engines.Load()
	if es == nil {
		return true, nil
	}
	expired, err := b.st.ExpireRejectionTargets(ctx, b.w.now())
	if err != nil {
		return true, err
	}
	for _, r := range expired {
		b.log.Info("rejections: pending targets not found in time", "rejection", r.ID)
	}
	list, err := b.next(ctx)
	if err != nil {
		return true, err
	}
	var errs []error
	if len(list) > 0 {
		errs = append(errs, b.work(ctx, es, list))
	}
	pending, err := b.st.PendingRejectionTargets(ctx)
	if err != nil {
		errs = append(errs, err)
	} else if deps := b.w.transfers.Load(); deps != nil {
		if p, ok := deps.pipes.get(b.name); ok {
			p.SetPendingRejections(pending)
		}
	}
	return len(list) > 0 || pending > 0, errors.Join(errs...)
}

// next returns the rejections this pass works: those not yet applied, then
// those applied with a target waiting (waiting), so a new note never waits
// behind the ones whose images have not come.
func (b *tenantRejections) next(ctx context.Context) ([]tenant.Rejection, error) {
	list, err := b.st.RejectionsToApply(ctx, rejectionPage)
	if err != nil {
		return nil, err
	}
	waiting, err := b.waiting(ctx)
	return append(list, waiting...), err
}

// waiting returns the rejections applied with a target waiting that this pass
// works, at most rejectionPage: from the one after the last a pass read, and
// round to the oldest, each once. All of them when they fit in a page, else
// the next page of them, so each is reached however many wait.
func (b *tenantRejections) waiting(ctx context.Context) ([]tenant.Rejection, error) {
	list, err := b.st.RejectionsWaiting(ctx, b.waited, rejectionPage)
	if err != nil {
		return nil, err
	}
	if left := rejectionPage - len(list); left > 0 && b.waited != "" {
		older, err := b.st.RejectionsWaiting(ctx, "", left)
		if err != nil {
			return nil, err
		}
		for _, r := range older {
			if r.ID > b.waited {
				break
			}
			list = append(list, r)
		}
	}
	b.waited = ""
	if len(list) > 0 {
		b.waited = list[len(list)-1].ID
	}
	return list, nil
}

// work runs one pass over each rejection on the tenant's engine.
func (b *tenantRejections) work(ctx context.Context, es *correct.Engines, list []tenant.Rejection) error {
	base := b.base
	if base == nil {
		base = b.st
	}
	e, release, err := es.Use(ctx, b.name, base)
	if err != nil {
		return err
	}
	defer release()
	run := correct.RejectRun{Store: b.st, Allows: b.allows,
		Audit: func(r tenant.Rejection, t tenant.CorrectionTarget, now time.Time) master.AuditEntry {
			a := serverAudit(b.name, rejectionDeleteMethod, "rejection/"+r.ID, now)
			a.Details = map[string]string{"rejection": r.ID, "title": string(r.Title),
				"target": strings.Join(nonEmpty(t.Patient, t.Study, t.Series), "/")}
			return a
		},
		Done: func(r tenant.Rejection, now time.Time) master.AuditEntry {
			// One durable entry per rejection: no key (a peer sent it), the
			// caller's address, its title, counts and corrections.
			a := serverAudit(b.name, tenant.RejectionAuditMethod(b.receiverType(ctx, r.Receiver)), "rejection/"+r.ID, now)
			a.RemoteAddress, a.Details = r.Caller.Address, correct.RejectionSummary(r)
			return a
		},
		Undo: func(r tenant.Rejection, correction string, now time.Time) master.AuditEntry {
			a := serverAudit(b.name, rejectionUndoMethod, "correction/"+correction, now)
			a.Details = map[string]string{"rejection": r.ID, "correction": correction}
			return a
		},
		Narrow: func(r tenant.Rejection, correction string, now time.Time) master.AuditEntry {
			a := serverAudit(b.name, rejectionNarrowMethod, "correction/"+correction, now)
			a.Details = map[string]string{"rejection": r.ID, "correction": correction}
			return a
		}}
	return eachRejection(list, func(r tenant.Rejection) (bool, error) {
		res, err := e.RunRejection(ctx, run, r)
		if err == nil && res.Rejection.State != r.State {
			b.log.Info("rejections: a rejection moved", "rejection", r.ID, "state", string(res.Rejection.State))
		}
		return res.Busy, err
	})
}

// eachRejection works each of list with one, which answers whether another
// rejection's job runs. The others with no job yet then wait their turn too;
// the one that holds the job is worked wherever it is in the list, and those
// applied already need no job.
func eachRejection(list []tenant.Rejection, one func(r tenant.Rejection) (busy bool, err error)) error {
	var errs []error
	busy := false
	for _, r := range list {
		if busy && r.State == tenant.RejectionApplying && r.JobID == "" {
			continue
		}
		b, err := one(r)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		busy = busy || b
	}
	return errors.Join(errs...)
}

// allows reads the receiver's policy again: a receiver gone, its policy
// off, the caller removed or the title disabled stops a rejection not yet
// applied.
func (b *tenantRejections) allows(ctx context.Context, r tenant.Rejection) (string, error) {
	rcv, err := b.st.Receiver(ctx, r.Receiver)
	if fault.KindOf(err) == fault.NotFound {
		return tenant.IgnoredRevoked, nil
	}
	if err != nil {
		return "", err
	}
	if rcv.RejectionsOf().Allows(rcv.Type, r.Caller, r.Title) != "" {
		return tenant.IgnoredRevoked, nil
	}
	return "", nil
}

// receiverType returns the type of the receiver named, DIMSE when it is
// gone.
func (b *tenantRejections) receiverType(ctx context.Context, name string) tenant.ReceiverType {
	rcv, err := b.st.Receiver(ctx, name)
	if err != nil {
		return tenant.ReceiverDIMSE
	}
	return rcv.Type
}
