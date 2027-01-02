// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"errors"
	"sync"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/receive/incoming"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// lostPage is how many recorded files no row keeps are looked up at once.
const lostPage = 500

// recoverSums bounds how many files a start reads through SHA-256 at once:
// a few, so a start that finds many files with no row is not one read
// after another, and the disk and the processors are left to the rest of
// the server.
const recoverSums = 4

// readAtStart is a file with no row read at start: its checksum, or why
// the disk did not give it.
type readAtStart struct {
	file incoming.File
	err  error
}

// eachJudgedPlace calls fn for each file with what the database's traces of
// its place say (tenant.JudgeIncoming), asked a page at a time, and the
// file read through SHA-256 when needs says its verdict needs it. The reads
// of a page run up to recoverSums at once before fn is called for any of
// its files; fn is called one file at a time, in order.
func (p *Pipeline) eachJudgedPlace(ctx context.Context, files []incoming.Entry, needs func(tenant.IncomingVerdict) bool,
	fn func(incoming.Entry, tenant.IncomingVerdict, readAtStart) error) error {
	for start := 0; start < len(files); start += lostPage {
		page := files[start:min(start+lostPage, len(files))]
		paths := make([]string, len(page))
		for i, e := range page {
			paths[i] = e.Path
		}
		traces, err := p.store.IncomingTraces(ctx, paths)
		if err != nil {
			return err
		}
		verdicts := tenant.JudgeIncoming(traces)
		reads := make([]readAtStart, len(page))
		slots := make(chan struct{}, recoverSums)
		var wg sync.WaitGroup
		for i, e := range page {
			if !needs(verdicts[e.Path]) {
				continue
			}
			slots <- struct{}{}
			wg.Go(func() {
				defer func() { <-slots }()
				p.at("recover.sum")
				reads[i].file, reads[i].err = p.landedFile(e)
				p.at("recover.summed")
			})
		}
		wg.Wait()
		for i, e := range page {
			if err := fn(e, verdicts[e.Path], reads[i]); err != nil {
				return err
			}
		}
	}
	return nil
}

// unkept settles the recorded files no row keeps. Such a name has two
// causes that look the same on the disk. The file was let go, and its
// removal did not happen or a crash undid it: its bytes are not owed. Or
// the database lost the commits that recorded it (a failover to a replica
// that was behind, a restore to an earlier time): its sender was answered,
// and this is its only copy. So a file is removed only for what the
// database shows, never for what it does not:
//
//  1. by its place (tenant.JudgeIncoming): the last decision made of it
//     rejected it or put it in place of an instance, discarded its
//     reception, or put it into a reception that ended. A release into no
//     reception since then keeps it, whatever came before;
//  2. by its content (archivedAs): the catalog holds these bytes, in the
//     form its receiver archives in, and the storage has the object.
//
// Any other file is taken in again (takeInAgain), but for one the archive
// holds in the other form only, which is held for a person (holdOtherForm),
// and one whose object the storage does not show, which stays as it is. A
// database that does not answer is an error, which keeps every file for the
// next start.
func (p *Pipeline) unkept(ctx context.Context, files []incoming.Entry, rep *RecoverReport) error {
	objects := &objectLook{p: p, silent: map[string]bool{}}
	kept := func(v tenant.IncomingVerdict) bool { return !v.LetGo }
	return p.eachJudgedPlace(ctx, files, kept, func(e incoming.Entry, v tenant.IncomingVerdict, r readAtStart) error {
		if v.LetGo {
			return p.removeLetGo(e, rep)
		}
		f, err := r.file, r.err
		if err != nil {
			// The disk does not give this file: it is kept and looked
			// at again at the next start, and the others are not kept
			// waiting for it.
			p.log.Error("a file in the incoming area with no row cannot be read; it is kept", "receiver", e.Receiver, "file", e.ID,
				"reason", safe(err))
			return nil
		}
		from, via := releaseOf(e, v)
		l := landed{file: f, receiver: via, releasedFrom: from, kept: true}
		rcv, err := p.receivers.get(ctx, via)
		if fault.KindOf(err) == fault.NotFound {
			// No receiver says in which form the file was to be archived,
			// so what the catalog holds settles nothing.
			p.takingIn(e, rep)
			return p.holdReceiverless(ctx, l)
		}
		if err != nil {
			return err
		}
		form, err := p.archivedAs(ctx, f, rcv, objects)
		if err != nil {
			return err
		}
		switch form {
		case formHeld:
			return p.removeLetGo(e, rep)
		case formUnshown:
			p.log.Warn("the catalog holds a file in the incoming area that has no row, but the storage does not show its object; the file is kept as it is",
				"receiver", e.Receiver, "file", e.ID)
			return nil
		case formOther:
			p.takingIn(e, rep)
			return p.holdOtherForm(ctx, l, rcv)
		}
		if from == "" && rcv.Type == tenant.ReceiverImport {
			waits, err := p.importWillHandIn(ctx, rcv.Name)
			if err != nil {
				return err
			}
			if waits {
				rep.ImportWaits++
				p.log.Info("a file of an import in the incoming area has no row; it is kept until its import hands it in again",
					"receiver", e.Receiver, "file", e.ID)
				return nil
			}
		}
		p.takeInAgain(ctx, e, l, rcv, rep)
		return nil
	})
}

// importWillHandIn reports whether an import job of the import receiver
// named name has not ended: then a recorded file of that receiver whose
// row the database lost is one the job hands in again. An import writes a
// file's row in the same transaction as its unit's cursor (package
// dirimport), and a unit's walk ends only after the files it handed in, so
// a database that lost the row lost the cursor that passed the file and
// the end of that walk with it: the job is not ended, and its unit,
// resuming after the cursor it still has, reads the file again from the
// import's root, which an import never changes. That copy comes with its
// path and its parts, which this one lost, so it is the one archived; this
// copy is kept as it is, neither archived beside it nor held for a person,
// and a later start removes it once the catalog holds its bytes
// (archivedAs), or takes it in once no job of the receiver is left to hand
// it in. Only import jobs that have not ended are listed, which a tenant has
// few of.
func (p *Pipeline) importWillHandIn(ctx context.Context, name string) (bool, error) {
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		jobs, next, err := p.store.ListJobs(ctx, tenant.JobFilter{InProgress: true, Kinds: []tenant.JobKind{tenant.JobImport}}, page)
		if err != nil {
			return false, err
		}
		for _, j := range jobs {
			if j.Receiver == name {
				return true, nil
			}
		}
		if next == "" {
			return false, nil
		}
		page.Cursor = next
	}
}

// removeLetGo removes a file the database shows was let go.
func (p *Pipeline) removeLetGo(e incoming.Entry, rep *RecoverReport) error {
	p.at("recover.before-remove")
	rep.Removed++
	return p.area.Remove(e.Path)
}

// takingIn counts and logs a file taken in again, recorded or held.
func (p *Pipeline) takingIn(e incoming.Entry, rep *RecoverReport) {
	p.at("recover.before-take-in")
	rep.TakenIn++
	p.log.Warn("a file in the incoming area has no row and nothing says it was let go; it is taken in again", "receiver", e.Receiver, "file", e.ID)
}

// takeInAgain takes in a recorded file whose row the database lost, as if it
// had just landed: checked by its receiver's rules and recorded or held
// before it returns. What the pipeline decides of it is what it decides of
// any file: one of data a delete removed is held as was_deleted, its bytes
// not kept. What the lost row alone said, it is judged without, on the side
// that archives nothing wrongly:
//
//   - released from a record into no reception, it is checked as that
//     release (releaseOf), as a landed one is;
//   - at a receiver of type job, it is required de-identified (archived
//     de-identified, or held) unless the mark written beside it before its
//     row says its transfer did not require it (MarkAsReceived): the row
//     that said so is lost, and without the mark, whole and readable, the
//     requirement is not known;
//   - at an import receiver, its path is not known: while a job of the
//     receiver has not ended the file is not taken in at all, since the job
//     hands it in again with its path (importWillHandIn); with none left, a
//     naming rule that uses the path's parts finds one missing, and the file
//     is held.
func (p *Pipeline) takeInAgain(ctx context.Context, e incoming.Entry, l landed, rcv tenant.Receiver, rep *RecoverReport) {
	l.told.RequireDeidentified = l.releasedFrom == "" && rcv.Type == tenant.ReceiverJob && !p.area.MarkedAsReceived(e.Path)
	p.takingIn(e, rep)
	p.intakeNow(ctx, l)
}

// receiverless decides a file whose receiver is not there: held as unrouted,
// receiver_removed, its bytes kept, for a person to release through a
// receiver that exists or to reject. Whether the receiver de-identified is
// not known, so the record is protected as one that did.
func (p *Pipeline) receiverless(ctx context.Context, l landed) (decision, error) {
	return p.protectedHold(ctx, l, tenant.QuarantineUnrouted, tenant.UnroutedReceiverRemoved)
}

// holdReceiverless holds a file with no row whose receiver is not there
// (receiverless).
func (p *Pipeline) holdReceiverless(ctx context.Context, l landed) error {
	d, err := p.receiverless(ctx, l)
	if err != nil {
		return err
	}
	p.batch.flush(ctx, []batchItem{{l: l, d: d}})
	return nil
}

// holdOtherForm holds a file whose instance the archive holds in the other
// form only than the one rcv, whose rules the file runs by, archives in:
//
//   - de-identified, where rcv archives as received (deid_failed,
//     no_profile): the file may have come while rcv de-identified, and
//     archiving it would put the original beside its de-identified copy;
//   - as received, where rcv de-identifies (deid_failed,
//     recorded_as_received): the file may have come while rcv archived as
//     received.
//
// A person, who can know which was meant, releases it through a receiver
// that de-identifies, or rejects it.
func (p *Pipeline) holdOtherForm(ctx context.Context, l landed, rcv tenant.Receiver) error {
	cause := "no_profile"
	if rcv.Deidentifies() {
		cause = "recorded_as_received"
	}
	d, err := p.protectedHold(ctx, l, tenant.QuarantineDeidFailed, cause)
	if err != nil {
		return err
	}
	p.batch.flush(ctx, []batchItem{{l: l, d: d}})
	return nil
}

// protectedHold decides a file held for reason and cause, its bytes
// kept, its record protected: it keeps no UID of the original, and is
// released only through a receiver that de-identifies. A tenant with no
// keys never had such a receiver, and its record is as received, but for a
// file whose source required it de-identified: that one is not decided, since
// its record would name the original's UIDs.
func (p *Pipeline) protectedHold(ctx context.Context, l landed, reason tenant.QuarantineReason, cause string) (decision, error) {
	h, _, err := p.outlineOf(ctx, l.file.Path)
	if err != nil {
		return decision{}, err
	}
	d := p.holdAtReceive(l, reason, map[string]string{"cause": cause}, h)
	keys, err := p.deidKeys(ctx)
	if err != nil && (!errors.Is(err, errNoKeys) || l.told.RequireDeidentified) {
		return decision{}, err
	}
	if err == nil {
		protect(d.hold, keys)
	}
	if h != nil {
		d.study = headerStudy(h, err == nil, keys)
	}
	return d, nil
}

// outlineOf reads the outline of a file's header, and false for a file that
// has none that can be read: not DICOM, or past the bound. An error is the
// disk's.
func (p *Pipeline) outlineOf(ctx context.Context, path string) (*header.Header, bool, error) {
	f, size, err := p.area.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	h, err := header.ReadOutline(f, size, p.headerLimit(ctx))
	var nd *header.NotDICOMError
	var big *header.TooLargeError
	switch {
	case errors.As(err, &nd), errors.As(err, &big):
		return nil, false, nil
	case err != nil:
		return nil, false, fault.Wrap(fault.Unavailable, err, "an incoming file's header cannot be read")
	}
	return h, true, nil
}

// recordedPaths returns the incoming paths the reception's quarantine
// records name, whatever was decided of them since.
func (p *Pipeline) recordedPaths(ctx context.Context, receptionID string) (map[string]bool, error) {
	out := map[string]bool{}
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		qs, next, err := p.store.ListQuarantined(ctx, tenant.QuarantineFilter{ReceptionID: receptionID}, page)
		if err != nil {
			return nil, err
		}
		for _, q := range qs {
			if q.Incoming != "" {
				out[q.Incoming] = true
			}
		}
		if next == "" {
			return out, nil
		}
		page.Cursor = next
	}
}
