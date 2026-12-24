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
	// rejectionPage is the most rejections one pass reads.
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
	list, err := b.st.RejectionsToApply(ctx, rejectionPage)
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
	var errs []error
	for _, r := range list {
		res, err := e.RunRejection(ctx, run, r)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if res.Busy {
			// Another rejection's job runs: the rest wait their turn too.
			break
		}
		if res.Rejection.State != r.State {
			b.log.Info("rejections: a rejection moved", "rejection", r.ID, "state", string(res.Rejection.State))
		}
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
