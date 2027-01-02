// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"errors"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/incoming"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The reasons an Outcome gives, fixed phrases safe to send and log.
const (
	reasonStopping    = "the archive is stopping"
	reasonOverLimit   = "the tenant holds as many incoming bytes as it may"
	reasonLowDisk     = "the incoming area's disk is below its reserve"
	reasonNoReceiver  = "the receiver does not exist or does not take files"
	reasonTooLarge    = "the file is larger than the receiver's largest file"
	reasonNotKept     = "the file could not be kept"
	reasonBadArrival  = "the file's sender is not described in a form the archive keeps"
	reasonUnavailable = "the tenant's database cannot be reached"
)

// ReasonUnavailable is the phrase of a file Refused because the tenant's
// database could not be read to judge it: a temporary failure, the file let
// go, which its sender sends again.
const ReasonUnavailable = reasonUnavailable

// Accept takes one file from a source. It answers Received only once the
// file is whole and synced in the incoming area (incoming.Area.Land); the
// file's row is written afterwards, in a batch, and a crash between the two
// leaves the file landed, which Recover records. A file an import or a
// transfer hands in is the exception: its row is written before it answers
// (intakeAtOnce), and a landed one with no row is let go. It answers Refused, keeping
// nothing, while the pipeline is stopping, the tenant is over its incoming
// limit, the disk is below its reserve, the tenant is at its storage quota
// (ReasonOverQuota), the database cannot be reached, or the file could not
// be written; and Failed for a receiver that does not
// take files or a file too large for it, which is held in quarantine without
// its bytes so a person sees that it came.
func (p *Pipeline) Accept(ctx context.Context, a Arrival) Outcome {
	p.mu.Lock()
	if p.stopping || !p.running.Load() {
		p.mu.Unlock()
		p.stats.Refused.Add(1)
		return Outcome{Status: Refused, Reason: reasonStopping}
	}
	p.accepting.Add(1)
	p.mu.Unlock()
	defer p.accepting.Done()

	if err := validArrival(a); err != nil {
		return Outcome{Status: Failed, Reason: reasonBadArrival}
	}
	rcv, err := p.receivers.get(ctx, a.Receiver)
	switch {
	case fault.KindOf(err) == fault.NotFound:
		return Outcome{Status: Failed, Reason: reasonNoReceiver}
	case err != nil:
		p.stats.Refused.Add(1)
		return Outcome{Status: Refused, Reason: reasonUnavailable}
	case !rcv.Enabled:
		return Outcome{Status: Failed, Reason: reasonNoReceiver}
	case a.RequireDeidentified && !rcv.Deidentifies():
		// The receiver was changed to archive as received since the sender
		// judged it: what must be de-identified is never archived as it is.
		return Outcome{Status: Failed, Reason: ReasonNotDeidentified}
	case !transferAdmitted(rcv, a):
		// A job receiver takes the files of the archive's own transfer jobs
		// only, and those go to no other receiver.
		return Outcome{Status: Failed, Reason: reasonNoReceiver}
	case (rcv.Type == tenant.ReceiverImport) != (a.Import != nil):
		// An import receiver takes files from its import jobs only, and
		// those go to no other receiver.
		return Outcome{Status: Failed, Reason: reasonNoReceiver}
	}
	for _, c := range []struct {
		check  Check
		reason string
	}{{p.cfg.OverLimit, reasonOverLimit}, {p.cfg.LowDisk, reasonLowDisk}} {
		if c.check == nil {
			continue
		}
		refuse, err := c.check(ctx)
		if err != nil || refuse {
			p.stats.Refused.Add(1)
			return Outcome{Status: Refused, Reason: c.reason}
		}
	}
	ticket, why := p.admitQuota(ctx)
	if why != "" {
		p.stats.Refused.Add(1)
		return Outcome{Status: Refused, Reason: why}
	}
	// The admission is given back on every way out but the batcher's, which
	// marks it written once the file's row is, the gate dropping it after
	// its next read of the use.
	batched := false
	defer func() {
		if !batched {
			ticket.release()
		}
	}()
	f, err := p.area.Land(ctx, a.Receiver, a.Body, rcv.MaxFileBytes)
	var tl *incoming.TooLargeError
	if errors.As(err, &tl) {
		if a.Import != nil {
			// The import skips it as too large; nothing of it is held, so
			// no record names a file the walk records itself.
			return Outcome{Status: Failed, Reason: ReasonTooLarge}
		}
		p.holdTooLarge(ctx, a, tl, rcv)
		return Outcome{Status: Failed, Reason: reasonTooLarge}
	}
	if err != nil {
		p.stats.Refused.Add(1)
		return Outcome{Status: Refused, Reason: reasonNotKept}
	}
	p.stats.Landed.Add(1)
	p.meter.received(p.cfg.Clock.Now(), f.Size)
	ticket.landed(f.Size)
	p.at("accept.landed")
	l := landed{file: f, receiver: a.Receiver, caller: a.Caller, association: a.Association, told: a}
	l.told.Body, l.told.Import = nil, nil
	if a.Import != nil || a.transfer {
		// Recorded before it answers (intakeAtOnce): its admission ends
		// with it.
		var imp *tenant.ImportArrival
		if a.Import != nil {
			cp := *a.Import
			cp.Size = f.Size
			imp = &cp
		}
		out := p.intakeAtOnce(ctx, l, imp)
		if out.Status == Received {
			// Its row is written, but the cached use may predate it:
			// giving the admission back now would let every import of the
			// same interval see the same room. The gate drops it once a
			// read of the use has counted the row (quota.go).
			ticket.written()
			batched = true
		}
		return out
	}
	l.quota, batched, l.ruled = ticket, true, len(rcv.Routing.Discard) > 0
	return p.intake(ctx, l)
}

// intake checks a landed file and hands it to the batcher; a file whose check
// could not decide (its header unreadable for now, the database down) waits
// on the retry list. Either way the file is durable and owed. It returns
// what the file's source tells its sender: Received, with what the source
// asked to be told about it (Arrival.ReportConflict); Failed for a file a
// receiver that joins results to archived studies refused to join
// (ReasonJoinRefused), which is held with its bytes all the same, so the
// sender learns now that the result is not in the study it names; or
// Refused, the file let go, when the study it names could not be looked up
// (joinUnavailable), or the file could not be judged by the receiver's discard
// rules for a source told of each file; or Dropped, naming the rule, for one a discard rule
// holds for, whose record and removal the batcher makes (writeDrops).
func (p *Pipeline) intake(ctx context.Context, l landed) Outcome {
	d, err := p.decide(ctx, &l)
	var unavailable *joinUnavailable
	unjudged := err != nil && l.ruled && l.told.ReportConflict
	if errors.As(err, &unavailable) || unjudged {
		// The study a result names could not be looked up, or the discard
		// rules could not judge a file whose source is told what became of
		// it: the sender is answered a temporary failure and sends the file
		// again, rather than told Received of a file whose join was never
		// judged and that a later check might hold, or one a rule drops.
		// Nothing of it is kept.
		if unavailable != nil {
			p.log.Warn("a result's archived study could not be looked up; the file is refused for now", "reason", safe(err))
		} else {
			p.log.Warn("a received file could not be judged by the receiver's discard rules; it is refused for now", "reason", safe(err))
		}
		p.stats.Refused.Add(1)
		l.quota.release()
		return p.letGo(l, Outcome{Status: Refused, Reason: reasonUnavailable})
	}
	if err != nil {
		p.log.Warn("a received file could not be checked yet; it is kept and checked again", "reason", safe(err))
		// A source told of each file by itself says now that this one is
		// kept, so no discard rule drops it later; nor does a start that
		// finds it (Pipeline.toldKept).
		l.kept = l.told.ReportConflict
		p.batch.later(l, time.Time{})
		return Outcome{Status: Received}
	}
	out := Outcome{Status: Received}
	if l.told.ReportConflict {
		out.Conflict = p.conflictOf(ctx, d)
	}
	if d.hold != nil && d.hold.Reason == tenant.QuarantineJoinRefused {
		out = Outcome{Status: Failed, Reason: ReasonJoinRefused}
	}
	if d.drop != nil {
		out = Outcome{Status: Dropped, Rule: d.drop.Rule}
		if l.told.ReportConflict {
			if err := p.area.MarkDropped(l.file.Path); err != nil {
				p.log.Warn("a dropped file could not be marked as one; a restart before its record is written keeps it", "reason", safe(err))
			}
		}
	}
	p.batch.submit(ctx, batchItem{l: l, d: d})
	return out
}

// conflictOf asks the catalog whether the tenant holds the SOP Instance UID
// of a file decided received under another study, series or bytes. A file
// of a receiver that de-identifies is not asked about: an answer would tell
// its sender which UIDs the archive holds, and its row is protected for
// that reason. A lookup that fails answers none; the archive step's claim
// decides the file all the same. The answer is best effort: it is made from
// a read before the claim, so an undo or a delete between the two can make it
// disagree with what the file's outcome turns out to be.
func (p *Pipeline) conflictOf(ctx context.Context, d decision) Conflict {
	f := d.received
	if f == nil || f.Deidentified {
		return ConflictNone
	}
	got, err := p.store.CheckDuplicates(ctx, []tenant.DuplicateQuery{{
		SOPInstanceUID: f.SOPInstanceUID, StudyUID: f.StudyUID, SeriesUID: f.SeriesUID, SHA256: f.SHA256}})
	if err != nil || len(got) != 1 {
		return ConflictNone
	}
	switch got[0].Kind {
	case tenant.DifferentFile:
		if p.sameAsCatalog(ctx, f) {
			// The same instance under another File Meta Information or
			// lossless transfer syntax: the archive step counts it a
			// duplicate (sameAsHeld), so the source is told nothing.
			return ConflictNone
		}
		return ConflictDifferentFile
	case tenant.UIDElsewhere:
		return ConflictUIDElsewhere
	}
	return ConflictNone
}

// holdTooLarge records a file refused for its size, without its bytes,
// which were never kept, at the receiver rcv. Its record is written at once rather than in a
// batch: nothing on disk would bring it back after a crash.
func (p *Pipeline) holdTooLarge(ctx context.Context, a Arrival, tl *incoming.TooLargeError, rcv tenant.Receiver) {
	q := tenant.QuarantinedFile{
		ID: newID(), Reason: tenant.QuarantineTooLarge, Receiver: a.Receiver, Caller: a.Caller,
		Details: map[string]string{"limit": itoa(tl.Limit)}, Size: tl.Read, Quarantined: p.now(),
	}
	for _, s := range []struct {
		dst *string
		v   string
	}{
		{&q.SOPClassUID, a.SOPClassUID}, {&q.SOPInstanceUID, a.SOPInstanceUID}, {&q.TransferSyntaxUID, a.TransferSyntaxUID},
	} {
		if validUID(s.v) {
			*s.dst = s.v
		}
	}
	if rcv.Deidentifies() {
		// As for every row of a receiver that de-identifies, its UIDs are
		// remapped; without the keys, the record names none.
		if keys, err := p.deidKeys(ctx); err == nil {
			protect(&q, keys)
		} else {
			q.SOPInstanceUID = ""
		}
	}
	if _, err := p.store.HoldFiles(ctx, []tenant.QuarantinedFile{q}, nil); err != nil {
		p.log.Warn("a file too large could not be recorded in quarantine", "reason", safe(err))
		return
	}
	p.stats.Held.Add(1)
	p.wake()
}

// validArrival checks what a source said about a file before anything of it
// is kept, so no row is refused later for its form.
func validArrival(a Arrival) error {
	if a.Body == nil {
		return fault.New(fault.Invalid, "a file has no bytes")
	}
	if err := tenant.ValidateName("receiver", a.Receiver); err != nil {
		return err
	}
	if err := a.Caller.Validate(); err != nil {
		return err
	}
	if a.Import != nil {
		if a.Association != "" {
			return fault.New(fault.Invalid, "a file an import hands in came by no association")
		}
		return a.Import.Validate()
	}
	if a.Association != "" {
		return master.ValidateID("association id", a.Association)
	}
	return nil
}
