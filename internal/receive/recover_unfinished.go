// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"errors"
	"io"

	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/incoming"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// holdUnfinished holds a file found at start under the name it had while
// being written, where a power loss can undo the rename made before its
// sender was answered (tempsMayBeOwed). It may be a file the sender was told
// was kept (PS3.4 B.4, PS3.18 10.5.3), so it is not removed; it may be one
// the sender never finished, and a file cut between two elements reads as
// whole DICOM, so it is not checked and archived either. It is held as
// landing_unfinished with its bytes, for a person to look at, release when
// it is whole (a release checks it as a file just received) or reject. At
// a receiver of type job it is let go instead, as the job hands it in
// again, unless kept says its bytes are not the ones a row recorded, which
// the job did not count as they are; at a receiver that de-identifies its record is protected, and
// without the keys the file waits under its first name for the next start.
//
// The record is written first, then the file is given the recorded name
// the record names (incoming.Area.RecordUnfinished). A crash between the
// two leaves the file under its first name, and the next start holds it
// again under the same record id, which the store writes once; a crash
// after leaves a recorded file its record keeps, which a start leaves
// alone. The file is never given its landed name, which a start would
// check as a file just received. A file that cannot be read is kept as it
// is for the next start; a database that does not answer fails the start.
func (p *Pipeline) holdUnfinished(ctx context.Context, e incoming.Entry, rep *RecoverReport, kept bool) error {
	rcv, err := p.receivers.get(ctx, e.Receiver)
	removed := fault.KindOf(err) == fault.NotFound
	if err != nil && !removed {
		return err
	}
	if !removed && rcv.Type == tenant.ReceiverJob && !kept {
		// A transfer's file is recorded before its job is answered
		// (intakeAtOnce), so one with no row was never counted copied:
		// the job hands it in again, as it does a landed file with no
		// row (recheckLanded).
		rep.TransferLetGo++
		return p.area.RemoveTemp(e)
	}
	// At a receiver that de-identifies the record is protected as every
	// hold there is (check): it keeps no UID of the original and a keyed
	// checksum, and the store releases it only through a receiver that
	// de-identifies. Whether a receiver that is gone de-identified is not
	// known, so its file is protected when the tenant has keys.
	var keys *engine.Keys
	unknown := false
	if removed || rcv.Deidentifies() {
		k, err := p.deidKeys(ctx)
		switch {
		case err == nil:
			keys = &k
		case removed && errors.Is(err, errNoKeys):
			unknown = true
		default:
			p.log.Error("a file being written when the server stopped is kept as it is until the keys of de-identification can be read",
				"receiver", e.Receiver, "file", e.ID, "reason", safe(err))
			return nil
		}
	}
	f, size, err := p.area.OpenUnfinished(e)
	if err != nil {
		p.log.Error("a file being written when the server stopped cannot be read; it is kept as it is", "receiver", e.Receiver, "file", e.ID, "reason", safe(err))
		return nil
	}
	sum, err := sumReader(io.NewSectionReader(f, 0, size))
	_ = f.Close()
	if err != nil {
		p.log.Error("a file being written when the server stopped cannot be read; it is kept as it is", "receiver", e.Receiver, "file", e.ID, "reason", safe(err))
		return nil
	}
	l := landed{file: incoming.File{Receiver: e.Receiver, ID: e.ID, Path: e.Path, Size: size, SHA256: sum}, receiver: e.Receiver}
	// The record names none of the file's UIDs, so a release joins it to no
	// reception directly (the store's rule for a file with its UIDs) and
	// the receiver's check reads it again, as a file just received, which
	// holds again an image whose pixels never arrived (check).
	q := p.holdAtReceive(l, tenant.QuarantineLandingUnfinished, nil, nil).hold
	if keys != nil {
		protect(q, *keys)
	}
	if unknown {
		// A receiver that is gone may have been one that de-identified (a
		// transfer that required it), and with no keys the record cannot
		// be protected: it is marked de-identified all the same, so the
		// store releases it only through a receiver that de-identifies.
		// The record names no UID, so nothing of the original is in it.
		q.Deidentified = true
	}
	p.naming.Lock()
	written, err := p.store.HoldFiles(ctx, []tenant.QuarantinedFile{*q}, nil)
	p.naming.Unlock()
	if err != nil {
		return err
	}
	if written == 0 && !p.batch.heldAsWritten(ctx, *q, e.Path) {
		// The record's id is taken by one that no longer holds this
		// file (a person released or rejected it): the file is kept as
		// it is, never given a name a record does not keep.
		p.log.Error("a file being written when the server stopped matches a record that no longer holds it; it is kept as it is",
			"receiver", e.Receiver, "file", e.ID, "record", q.ID)
		return nil
	}
	if err := p.area.RecordUnfinished(e); err != nil {
		return err
	}
	rep.TempHeld++
	p.stats.Held.Add(1)
	p.log.Error("a file being written when the server stopped may be one its sender was told was kept; it is held in quarantine for a person to look at",
		"receiver", e.Receiver, "file", e.ID, "record", q.ID)
	return nil
}

// unfinishedSize returns the size of a file found under the name it had while
// being written, to compare with the size a row recorded for it.
func (p *Pipeline) unfinishedSize(e incoming.Entry) (int64, error) {
	f, size, err := p.area.OpenUnfinished(e)
	if err != nil {
		return 0, err
	}
	return size, f.Close()
}
