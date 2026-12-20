// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"encoding/hex"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/incoming"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// RecoverReport is what Recover found and did.
type RecoverReport struct {
	// Temp counts files being written when the process stopped, removed.
	Temp int
	// Made counts files made from a received one (its de-identified copy)
	// that a step left, removed: each is made again when it is needed.
	Made int
	// Renamed counts recorded files that still had their landed name.
	Renamed int
	// Rechecked counts landed files with no row, checked and recorded or
	// held again.
	Rechecked int
	// Removed counts recorded files no row keeps any more that the
	// database shows were let go, removed.
	Removed int
	// TakenIn counts recorded files no row keeps that nothing shows were
	// let go, taken in again: the rows of files whose senders were
	// answered, lost with a database put back to an earlier time.
	TakenIn int
	// Missing counts files the database says are in the incoming area,
	// owed to a step or a person, and that are not there: each is a fault,
	// logged with its reception or record, never dropped silently.
	Missing int
	// Strangers counts names in the incoming area this server did not
	// make, left alone.
	Strangers int
	// ImportLetGo counts landed files of an import receiver with no row,
	// removed: their import units hand them in again.
	ImportLetGo int
	// TransferLetGo counts landed files of a receiver of type job with no
	// row, removed: their transfer jobs, never told they were received,
	// hand them in again.
	TransferLetGo int
}

// importReceiver reports whether the receiver named name is an import
// receiver. One that was removed is not. One that cannot be read now is an
// error: taking it for a receiver of another type would record an import's
// copy without its arrival, named without its path's parts, so the caller
// keeps the copy for the next start instead.
func (p *Pipeline) importReceiver(ctx context.Context, name string) (bool, error) {
	return p.receiverOfType(ctx, name, tenant.ReceiverImport)
}

// jobReceiver reports whether the receiver named name is a receiver of type
// job, as importReceiver does for an import receiver: an error when it
// cannot be read now, so the file is kept for the next start rather than
// checked without what its transfer required of it.
func (p *Pipeline) jobReceiver(ctx context.Context, name string) (bool, error) {
	return p.receiverOfType(ctx, name, tenant.ReceiverJob)
}

// receiverOfType reports whether the receiver named name is of type typ.
func (p *Pipeline) receiverOfType(ctx context.Context, name string, typ tenant.ReceiverType) (bool, error) {
	rcv, err := p.receivers.get(ctx, name)
	switch {
	case fault.KindOf(err) == fault.NotFound:
		return false, nil
	case err != nil:
		return false, err
	}
	return rcv.Type == typ, nil
}

// owed is what the database says of one file in the incoming area.
type owed struct {
	// needed says its bytes are owed: to a step that has not run, or to a
	// person.
	needed bool
	// receptionID or recordID say who owes it, for the log.
	receptionID, recordID string
	// file is the received file, for a check of a missing one.
	file *tenant.ReceivedFile
}

// Recover reconciles the incoming area with the tenant's database, before
// any worker runs:
//
//   - the database's side: every file a reception that has not ended keeps
//     (its received files), every file of a failed reception neither
//     retried nor discarded, and every file a held quarantine record keeps;
//   - the disk's side, each file by the state its name says (package
//     incoming): a file being written is removed, since its sender was
//     never answered; a file made from a received one (its de-identified
//     copy) is removed, since the step that needs it makes it again; a landed file the database names is given its
//     recorded name, and one it does not name is checked and recorded or
//     held, as if it had just arrived, since its sender was answered; a
//     recorded file the database names stays, and one it does not is
//     removed only when the database shows it was let go, and taken in
//     again otherwise, since the database may have lost its row (unkept);
//   - a landed file with no row of an import receiver or of a receiver of
//     type job is removed: those files are recorded before their job is
//     answered (intakeAtOnce), so the job was never told it was received
//     and hands it in again;
//   - a landed file with no row that a release into no reception waits for
//     (tenant.JudgeIncoming), whichever receiver it came to and whichever
//     step held it, is checked again as a release of that record, by the
//     rules of the receiver the release ran through: a release gives the
//     file its landed name before the store records it (Release), so this
//     is a release whose check had not been written when the process
//     stopped. Its new record's id is made
//     from the released record's, so it never meets the old one, which the
//     store would skip as already held, leaving no record to keep the file.
//
// A file the database owes and the disk does not have is a fault, counted
// and logged; nothing is dropped from the database for it. A received file
// whose bytes were let go because the catalog held it already (an early
// duplicate) is not missing.
//
// Its memory holds one entry per file the database names in the incoming
// area (the file's id, and for a received file a copy of its row) and one
// per file it does not name, which a healthy area has few of.
func (p *Pipeline) Recover(ctx context.Context) (RecoverReport, error) {
	var rep RecoverReport
	known := map[[16]byte]owed{}
	note := func(path string, o owed) {
		_, id, err := incoming.ParsePath(path)
		if err != nil {
			return
		}
		var k [16]byte
		if _, err := hex.Decode(k[:], []byte(id)); err != nil {
			return
		}
		if prev, ok := known[k]; ok && prev.needed {
			return
		}
		known[k] = o
	}
	add := func(r tenant.Reception, needed bool) error {
		return p.eachReceived(ctx, r.ID, func(f tenant.ReceivedFile) error {
			note(f.Incoming, owed{needed: needed, receptionID: r.ID, file: &f})
			return nil
		})
	}
	if err := p.eachReception(ctx, tenant.ReceptionFilter{InProgress: true}, func(r tenant.Reception) error {
		// Past verify, a file's copy may already be gone, by design.
		return add(r, r.State != reception.Verified)
	}); err != nil {
		return rep, err
	}
	if err := p.eachReception(ctx, tenant.ReceptionFilter{States: []reception.State{reception.Failed}}, func(r tenant.Reception) error {
		if r.RetryReception != "" || !r.DiscardTime.IsZero() {
			return nil
		}
		return add(r, true)
	}); err != nil {
		return rep, err
	}
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		qs, next, err := p.store.ListQuarantined(ctx, tenant.QuarantineFilter{State: tenant.QuarantineHeld}, page)
		if err != nil {
			return rep, err
		}
		for _, q := range qs {
			if q.ContentKept {
				note(q.Incoming, owed{needed: true, recordID: q.ID})
			}
		}
		if next == "" {
			break
		}
		page.Cursor = next
	}

	seen := make(map[[16]byte]bool, len(known))
	var recheck, unkept []incoming.Entry
	strangers, err := p.area.Scan(func(e incoming.Entry) error {
		var k [16]byte
		_, _ = hex.Decode(k[:], []byte(e.ID))
		_, isKnown := known[k]
		switch {
		case e.State == incoming.Made:
			// A de-identified copy is made again by the step that puts
			// it, from the file it was made from, and never read after a
			// restart: one a crash left is let go.
			rep.Made++
			return p.area.RemoveMade(e)
		case e.State == incoming.Temp:
			rep.Temp++
			return p.area.RemoveTemp(e)
		case e.State == incoming.Landed && isKnown:
			seen[k] = true
			rep.Renamed++
			return p.area.Commit(e.Path)
		case e.State == incoming.Landed:
			recheck = append(recheck, e)
		case isKnown:
			seen[k] = true
		default:
			unkept = append(unkept, e)
		}
		return nil
	})
	rep.Strangers = strangers
	if err != nil {
		return rep, err
	}
	var lost []owed
	for k, o := range known {
		if o.needed && !seen[k] {
			lost = append(lost, o)
		}
	}
	for _, o := range lost {
		if o.file != nil && p.heldElsewhere(ctx, *o.file) {
			continue
		}
		rep.Missing++
		p.stats.MissingFiles.Add(1)
		p.log.Error("a file the database keeps in the incoming area is not there",
			"reception", o.receptionID, "record", o.recordID)
	}
	if err := p.eachJudgedPlace(ctx, recheck, func(e incoming.Entry, v tenant.IncomingVerdict) error {
		return p.recheckLanded(ctx, e, v, &rep)
	}); err != nil {
		return rep, err
	}
	return rep, p.unkept(ctx, unkept, &rep)
}

// recheckLanded checks again a landed file no row keeps, as it had just
// arrived or as the release v found it waits for, or lets it go for its job
// to hand in again (Recover).
func (p *Pipeline) recheckLanded(ctx context.Context, e incoming.Entry, v tenant.IncomingVerdict, rep *RecoverReport) error {
	rep.Rechecked++
	from, via := releaseOf(e, v)
	f, err := p.landedFile(e)
	if err != nil {
		// The disk does not give this one file: it is kept for the next
		// start, and the tenant starts without it.
		p.log.Error("a landed file in the incoming area cannot be read; it is kept", "receiver", e.Receiver, "file", e.ID, "reason", safe(err))
		return nil
	}
	imported, transferred := false, false
	if from == "" {
		if imported, err = p.importReceiver(ctx, e.Receiver); err != nil {
			return err
		}
		if transferred, err = p.jobReceiver(ctx, e.Receiver); err != nil {
			return err
		}
	}
	if transferred {
		// A file a transfer handed in is recorded, with what the
		// transfer required of it (Arrival.RequireDeidentified), before
		// the transfer is answered (intakeAtOnce), so one landed with no
		// row was never counted copied: the job, its item still listed,
		// hands it in again with the requirement. Checking this copy
		// would have to guess the requirement, which lives nowhere
		// else.
		rep.TransferLetGo++
		return p.area.Remove(e.Path)
	}
	if imported {
		// A file an import handed in is recorded with its arrival and
		// its unit's cursor before the unit is answered, so one landed
		// with no row was never counted: the unit, resuming after its
		// cursor, hands it in again, and recording this copy without
		// its arrival would name it without its path's parts.
		rep.ImportLetGo++
		return p.area.Remove(e.Path)
	}
	p.intakeNow(ctx, landed{file: f, receiver: via, releasedFrom: from})
	return nil
}

// releaseOf returns the record a file in the incoming area waits for the
// check of, empty for none, and the receiver whose rules the file runs by:
// the one the release ran through (afterRelease does the same), since one
// that de-identifies lands the file remapped and keyed, whichever receiver
// it first came to; without a release, the one it came to.
func releaseOf(e incoming.Entry, v tenant.IncomingVerdict) (from, via string) {
	if v.Release == nil {
		return "", e.Receiver
	}
	if v.Release.Via == "" {
		return v.Release.RecordID, e.Receiver
	}
	return v.Release.RecordID, v.Release.Via
}

// heldElsewhere reports whether the catalog holds a file under its UID with
// its checksum, so its bytes were let go on purpose.
func (p *Pipeline) heldElsewhere(ctx context.Context, f tenant.ReceivedFile) bool {
	ds, err := p.store.CheckDuplicates(ctx, []tenant.DuplicateQuery{{SOPInstanceUID: f.SOPInstanceUID, StudyUID: f.StudyUID, SeriesUID: f.SeriesUID, SHA256: f.SHA256}})
	return err == nil && len(ds) == 1 && ds[0].Kind == tenant.SameFile
}

// eachReception calls fn for each reception the filter keeps, a page at a
// time.
func (p *Pipeline) eachReception(ctx context.Context, filter tenant.ReceptionFilter, fn func(tenant.Reception) error) error {
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		rs, next, err := p.store.ListReceptions(ctx, filter, page)
		if err != nil {
			return err
		}
		for _, r := range rs {
			if err := fn(r); err != nil {
				return err
			}
		}
		if next == "" {
			return nil
		}
		page.Cursor = next
	}
}

// landedFile reads a landed file found at start: its checksum, which only
// its bytes can give, by reading it once.
func (p *Pipeline) landedFile(e incoming.Entry) (incoming.File, error) {
	f, size, err := p.area.Open(e.Path)
	if err != nil {
		return incoming.File{}, err
	}
	defer func() { _ = f.Close() }()
	sum, err := sumReader(f)
	if err != nil {
		return incoming.File{}, err
	}
	return incoming.File{Receiver: e.Receiver, ID: e.ID, Path: e.Path, Size: size, SHA256: sum}, nil
}

// intakeNow checks a landed file and writes its row before it returns, for
// Recover, which runs before the batcher.
func (p *Pipeline) intakeNow(ctx context.Context, l landed) {
	d, err := p.check(ctx, l)
	if err != nil {
		p.log.Warn("a landed file found at start could not be checked yet; it is kept and checked again", "reason", safe(err))
		p.batch.later(l)
		return
	}
	// Counted while it is written, so a row the write leaves unwritten waits
	// on the retry list counted against its reception (batcher.retryItem).
	it := []batchItem{{l: l, d: d}}
	p.batch.track(&it[0])
	p.batch.flush(ctx, it)
	p.batch.done(it)
}

// repairWork queues the unit each reception that has not ended needs and
// lacks: the quiet unit of a receiving one (a crash between its opening and
// its unit's queuing), and the unit of the state of each one past receiving
// that has none (ReceptionsWithoutWork: a crash between a step and the
// queuing of the next unit). A unit queued twice is queued once.
func (p *Pipeline) repairWork(ctx context.Context) error {
	if err := p.eachReception(ctx, tenant.ReceptionFilter{States: []reception.State{reception.Receiving}}, func(r tenant.Reception) error {
		return p.ensureQuiet(ctx, r)
	}); err != nil {
		return err
	}
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		rs, next, err := p.store.ReceptionsWithoutWork(ctx, page)
		if err != nil {
			return err
		}
		for _, r := range rs {
			if err := p.ensureNext(ctx, r); err != nil {
				return err
			}
		}
		if next == "" {
			return nil
		}
		page.Cursor = next
	}
}
