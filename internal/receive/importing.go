// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"errors"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// The reasons an Outcome gives a file an import hands in, besides the
// others: fixed phrases a source compares, safe to log.
const (
	// ReasonTooLarge is a file larger than the receiver's largest file. An
	// import skips it as too large; nothing of it is kept or held.
	ReasonTooLarge = reasonTooLarge
	// ReasonImportEnded is a file handed in to an import job that has
	// ended (tenant.ErrImportEnded): nothing was recorded, the copy landed
	// is let go, and the unit ends its walk.
	ReasonImportEnded = "the import job has ended"
	// ReasonLeaseLost is a file handed in by an import unit whose lease no
	// longer holds (tenant.ErrLeaseLost): nothing was recorded, the copy
	// landed is let go, and the unit stops; the unit's next attempt hands
	// the file in again.
	ReasonLeaseLost = "the import unit's lease was lost"
)

// maxClosedRetries bounds how many times a file recorded at once is
// checked again because the reception it was checked into closed before
// its row was written: each check opens or finds the study's next
// reception, so a second closing in a row is already rare.
const maxClosedRetries = 4

// intakeAtOnce records a file a job handed in, landed as l, on its own and
// before it answers: its received file, or its hold, written in one
// transaction. It serves the two sources that are the archive's own jobs,
// which must know the row is written before they count the file:
//
//   - an import (imp not nil): the row is written with its arrival imp, the
//     unit's cursor and its counts in one fenced transaction
//     (tenant.Importing). A file an import hands in is never put in a
//     batch: a lost lease refuses the whole of a batch, and the unit must
//     know its file was recorded before it judges the next, since its
//     cursor moves only with each record.
//   - a transfer (imp nil): the row carries what the transfer required of
//     the file (tenant.ReceivedFile.MustDeidentify, from
//     Arrival.RequireDeidentified), which lives nowhere else. Written
//     before the answer, a landed file of a receiver of type job with no
//     row is one the transfer was never told was received, and a restart
//     lets it go (Recover) instead of guessing what was required of it; the
//     job, whose item is still listed, hands it in again.
//
// It answers Received once the row is written, or Dropped once the drop is
// (a discard rule holds for the file); otherwise nothing is kept,
// the copy landed is let go, and the job hands the file in again: Failed
// with ReasonImportEnded for an import job that has ended, Refused with
// ReasonLeaseLost for a lease lost, and Refused for anything else (the
// database, a check that could not decide).
func (p *Pipeline) intakeAtOnce(ctx context.Context, l landed, imp *tenant.ImportArrival) Outcome {
	if imp == nil && !l.told.RequireDeidentified {
		// Beside the file before its row, for a start that finds the file
		// and not the row, lost with a database put back to an earlier
		// time (takeInAgain). Without the mark such a file is judged as
		// one that must be de-identified, so one not written costs a
		// needless hold, never a wrong archive.
		if err := p.area.MarkAsReceived(l.file.Path); err != nil {
			p.log.Warn("a transfer's file could not be marked as not required de-identified; a start that finds it with no row holds it", "reason", safe(err))
		}
	}
	for range maxClosedRetries {
		d, err := p.decide(ctx, &l)
		if err != nil {
			p.log.Warn("a file a job handed in could not be checked; it is let go and handed in again", "reason", safe(err))
			return p.letGo(l, Outcome{Status: Refused, Reason: reasonUnavailable})
		}
		if d.drop != nil {
			d.drop.Import = imp
			return p.dropAtOnce(ctx, l, *d.drop)
		}
		p.countUnjudged(ctx, l.unjudged)
		l.unjudged = nil
		if d.hold != nil {
			d.hold.Import = imp
			return p.holdAtOnce(ctx, l, *d.hold)
		}
		d.received.Import = imp
		out, closed := p.recordAtOnce(ctx, l, *d.received)
		if !closed {
			return out
		}
		p.receptions.drop(d.received.ReceptionID)
	}
	return p.letGo(l, Outcome{Status: Refused, Reason: reasonUnavailable})
}

// recordAtOnce writes one received file a job handed in, and reports
// closed when its reception closed first, for the caller to check it
// again. A file the catalog holds under the same UID and checksum, or one
// its reception holds already (the same file in two folders), is still an
// arrival of its own: its row is written, and its bytes let go, since
// nothing will ever be written from them (settleSecond says when a second
// copy is kept).
func (p *Pipeline) recordAtOnce(ctx context.Context, l landed, f tenant.ReceivedFile) (Outcome, bool) {
	early := p.batch.earlyDuplicates(ctx, []batchItem{{l: l, d: decision{received: &f}}})
	p.at("import.before-add")
	added, err := p.store.AddReceivedFiles(ctx, []tenant.ReceivedFile{f}, p.now(), nil)
	if errors.Is(err, tenant.ErrReceptionClosed) {
		return Outcome{}, true
	}
	if err != nil {
		return p.refusedAtOnce(l, err), false
	}
	p.at("import.after-add")
	p.stats.Recorded.Add(1)
	if added == 0 && !early[0] {
		if first := p.batch.placesOf(ctx, []tenant.ReceivedFile{f})[0]; first != "" && first != l.file.Path {
			p.batch.settleSecond(l, first, false)
			return Outcome{Status: Received}, false
		}
	}
	if early[0] {
		p.stats.EarlyDuplicates.Add(1)
		if err := p.area.Remove(l.file.Path); err != nil {
			p.log.Warn("the bytes of a file held already could not be removed; a restart removes them", "reason", safe(err))
			p.batch.commitName(l)
		}
		return Outcome{Status: Received}, false
	}
	p.batch.commitName(l)
	return Outcome{Status: Received}, false
}

// dropAtOnce records the drop of one file a job handed in, with its arrival,
// then removes its bytes. Unless the drop is recorded the copy is let go
// unrecorded and the job hands the file in again.
func (p *Pipeline) dropAtOnce(ctx context.Context, l landed, d tenant.DiscardedFile) Outcome {
	p.at("import.before-drop")
	if err := p.store.RecordDiscards(ctx, p.cfg.Tenant, []tenant.DiscardedFile{d}, p.now()); err != nil {
		return p.refusedAtOnce(l, err)
	}
	p.at("import.after-drop")
	p.countUnjudged(ctx, l.unjudged)
	p.wake()
	p.letDropped(ctx, []landed{l})
	return Outcome{Status: Dropped, Rule: d.Rule}
}

// holdAtOnce writes the hold of one file a job handed in, held as it
// arrived (not DICOM, a placing UID missing, one that must be
// de-identified at a receiver that does not...), with its arrival.
func (p *Pipeline) holdAtOnce(ctx context.Context, l landed, q tenant.QuarantinedFile) Outcome {
	// As in writeHolds: a release of the record waits for its name.
	p.naming.Lock()
	defer p.naming.Unlock()
	ctx, cancel := context.WithTimeout(ctx, holdWriteLimit)
	defer cancel()
	p.at("import.before-hold")
	written, err := p.store.HoldFiles(ctx, []tenant.QuarantinedFile{q}, nil)
	if err != nil {
		return p.refusedAtOnce(l, err)
	}
	p.wake()
	if written == 0 && !p.batch.heldAsWritten(ctx, q, l.file.Path) {
		// Its record's id is taken by one that does not keep this file:
		// the bytes keep their landed name, which a restart checks again,
		// as the batch does.
		p.log.Error("a held file's record was not written, since its id is taken by another; the file keeps its landed name",
			"record", q.ID)
		return Outcome{Status: Received}
	}
	p.stats.Held.Add(1)
	if !q.ContentKept {
		if err := p.area.Remove(l.file.Path); err != nil {
			p.log.Warn("the bytes of a file held without them could not be removed; a restart removes them", "reason", safe(err))
		}
		return Outcome{Status: Received}
	}
	p.batch.commitName(l)
	return Outcome{Status: Received}
}

// refusedAtOnce returns the answer to a file whose record the store
// refused, and lets its landed copy go: nothing of it was recorded.
func (p *Pipeline) refusedAtOnce(l landed, err error) Outcome {
	switch {
	case errors.Is(err, tenant.ErrImportEnded):
		return p.letGo(l, Outcome{Status: Failed, Reason: ReasonImportEnded})
	case errors.Is(err, tenant.ErrLeaseLost):
		return p.letGo(l, Outcome{Status: Refused, Reason: ReasonLeaseLost})
	}
	p.log.Warn("a file a job handed in could not be recorded; it is let go and handed in again", "reason", safe(err))
	p.stats.Refused.Add(1)
	return p.letGo(l, Outcome{Status: Refused, Reason: reasonUnavailable})
}

// letGo removes the landed copy of a file that was not recorded, and
// returns out: one a job handed in, or a result whose archived study could
// not be looked up (intake). A copy that cannot be removed now is let go by
// the next start (Recover), which never records a landed file of an import
// receiver or of a receiver of type job; another receiver's is taken in
// again at that start, as any landed file, and the sender's resend of it is
// a duplicate.
func (p *Pipeline) letGo(l landed, out Outcome) Outcome {
	if err := p.area.Remove(l.file.Path); err != nil {
		p.log.Warn("the landed copy of a file not recorded could not be removed; a restart takes it up", "reason", safe(err))
	}
	return out
}
