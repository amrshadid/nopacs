// SPDX-License-Identifier: Apache-2.0

package send

import (
	"context"
	"errors"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A send job a masked key made (tenant.Job.Masked) sends only while its
// sender stays one the key may send to (tenant.MaskedSendRefusal): listed
// in the tenant's mask.send-to and not marked allow_identified. The API
// asks it when the job is made, retried or resumed; a person may take the
// sender off the list, or mark it, at any time after, so a unit asks it
// again as it starts, with the sender as stored then, and again before
// each batch while it sends (maskedAgain), and stops the job when it no
// longer holds. A rule that cannot be read sends nothing: the unit is
// given back to ask again later.

// reasonMaskUnread is the reason of a masked key's unit given back because
// the rule could not be read.
const reasonMaskUnread = "whether a masked key may send to the sender could not be read"

// maskMethod is the method of the server's audit entry of a masked key's
// send job it stopped.
const maskMethod = "send.masked_stopped"

// The audit details of a masked key's job stopped: its sender, why
// (tenant.MaskedRefusal) and the key that made it.
const (
	maskDetailSender = "sender"
	maskDetailWhy    = "why"
	maskDetailKey    = "key"
)

// maskVerdict is what a unit's asking of the rule found.
type maskVerdict int

const (
	// maskSends lets the unit send.
	maskSends maskVerdict = iota
	// maskStopped stopped the job: the unit ends as a canceled job's does.
	maskStopped
	// maskUnread could not tell: the unit is given back.
	maskUnread
	// maskLost lost the unit's lease or context: it writes nothing more.
	maskLost
)

// maskedCheck asks the rule of the unit's job, a masked key's, against row
// and the tenant's mask.send-to as they are now, and stops the job, with
// the server's audit entry, when it no longer holds.
func (u *unitRun) maskedCheck(row tenant.Sender) maskVerdict {
	ctx, cancel := context.WithTimeout(u.ctx, opTimeout)
	defer cancel()
	listed, err := u.sup.cfg.TenantSettings(u.p).MaskSendTo(ctx)
	if err != nil {
		if u.ctx.Err() != nil {
			return maskLost
		}
		u.log.Warn("sender: mask.send-to could not be read; a masked key's unit is given back", "reason", fault.Message(err))
		return maskUnread
	}
	now := u.sup.cfg.Now()
	u.maskRead = now
	why, refused := tenant.MaskedSendRefusal(row, listed)
	if !refused {
		return maskSends
	}
	a := master.AuditEntry{ID: randid.ID(), Time: now.UTC().Truncate(time.Microsecond), LocalUser: "server", Method: maskMethod,
		TenantName: u.sr.t.name, Object: u.job.ID, Outcome: master.OutcomeDone,
		Details: map[string]string{maskDetailSender: row.Name, maskDetailWhy: string(why)}}
	if u.job.CreatedByKeyID != "" {
		a.Details[maskDetailKey] = u.job.CreatedByKeyID
	}
	_, err = u.p.StopJobUnit(ctx, u.fence, tenant.JobReasonMaskedSender, now, a)
	switch {
	case errors.Is(err, tenant.ErrLeaseLost):
		u.lost.Store(true)
		return maskLost
	case err != nil:
		u.write("StopJobUnit", err)
		if u.ctx.Err() != nil {
			return maskLost
		}
		return maskUnread
	}
	u.log.Info("sender: a masked key's send job was stopped: its sender is no longer one the key may send to", "reason", string(why))
	return maskStopped
}

// maskedAgain asks the rule of a masked key's job again while its unit
// sends, at most once each BatchInterval, the time a batch is held, with
// the sender as stored now: it returns the outcome that ends the unit, and
// whether it must. A job stopped ends its series with what the peer
// answered recorded, as a cancel seen at a write does.
func (u *unitRun) maskedAgain() (outcome, bool) {
	if !u.job.Masked || u.sup.cfg.Now().Before(u.maskRead.Add(BatchInterval)) {
		return outcome{}, false
	}
	ctx, cancel := context.WithTimeout(u.ctx, opTimeout)
	row, err := u.p.Sender(ctx, u.sr.name)
	cancel()
	verdict := maskUnread
	switch {
	case err == nil:
		verdict = u.maskedCheck(row)
	case u.ctx.Err() != nil:
		verdict = maskLost
	default:
		u.log.Warn("sender: the sender could not be read; a masked key's unit is given back", "reason", fault.Message(err))
	}
	switch verdict {
	case maskSends:
		return outcome{}, false
	case maskStopped:
		return outcome{}, true
	case maskLost:
		return outcome{stopped: true}, true
	}
	return outcome{release: true, reason: reasonMaskUnread, due: u.sup.cfg.Now().Add(u.sup.cfg.Interval)}, true
}
