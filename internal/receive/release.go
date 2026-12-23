// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"crypto/sha256"
	"hash/crc32"
	"io"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/receive/incoming"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The operations below release, reject, retry and discard. Each is the
// store's operation, which records the decision and its reason with its
// audit entry, with what the pipeline does around it to the bytes in the
// incoming area and to the work queue. The store always records first: no
// byte is removed before the reason is committed.
//
// The API releases and retries through the tenant's running pipeline, so
// that the bytes are given their landed name before the store records a
// release and a retry's first unit is queued at once. It records a
// rejection or a discard through the store itself and then hands the
// removal of the bytes as a unit of work (QueueRemoval), which a worker runs
// and which survives a restart; bytes no unit removed are removed by
// Recover at the next start, which finds the decision recorded. A pipeline that stops between a step and the next
// loses nothing either: a released file that joined nothing is landed, and
// Recover checks it again as a release of its record; a reception with no
// unit gets one from the repair.

// Release releases a held file as it is (tenant.Pipeline.ReleaseQuarantined)
// and puts its bytes back in line.
//
// Order of effects:
//
//  1. Give the file's bytes their landed name (incoming.Area.Unrecord) and
//     make that durable. While the record is held, a restart that finds
//     them so gives them back their recorded name, since the record names
//     them.
//  2. Release in the store. A file with its UIDs and checksum joins a
//     reception of its study as a received file (the store's rule); one
//     without them joins nothing, and its record no longer keeps its bytes.
//     A refusal gives the recorded name back.
//  3. A file that joined a reception gets its recorded name back, and its
//     reception its quiet unit. One that joined nothing is checked again by
//     the receiver's rules now, as a file that just arrived, and recorded or
//     held again with ReleasedFrom naming this record. A crash between 2
//     and 3 leaves its bytes under the landed name with no record keeping
//     them, which a restart checks the same way.
//
// Steps 1 and 2 run under Pipeline.naming, from the read of the record to
// the store's answer (releaseNamed), so no other name is given to the file
// between them: a hold's writer names the file before step 1 or after step
// 2, and a second release of the record reads it only once this one is
// answered. Step 3 runs after the lock is let go, since checking the file
// again may hold it (writeHolds, holdAtOnce).
func (p *Pipeline) Release(ctx context.Context, rel tenant.Release, audit master.AuditEntry, guard tenant.Guard) (tenant.QuarantinedFile, error) {
	leave, err := p.enterDecision()
	if err != nil {
		return tenant.QuarantinedFile{}, err
	}
	defer leave()
	if rel.ReceptionID == "" {
		rel.ReceptionID = newID()
	}
	if rel.Now.IsZero() {
		rel.Now = p.now()
	}
	q, out, err := p.releaseNamed(ctx, rel, audit, guard)
	if err != nil || q.State != tenant.QuarantineHeld {
		return out, err
	}
	p.at("release.after-store")
	return out, p.afterRelease(ctx, q, out)
}

// releaseNamed does steps 1 and 2 of Release under Pipeline.naming: it
// reads the record, gives a held file its landed name, records the release,
// and gives the recorded name back when the store refuses it. q is the
// record as read; out is the store's answer.
//
// The lock is held from the read to the end of the store's answer, so no
// other name is given to the file in between: not a hold's writer giving
// the recorded name after a lost commit answer (its retry finds the record
// still held and names the file), and not a second release of the same
// record whose store refusal gives the recorded name back. Either, landing
// between the landed name and the recorded release, would leave the file
// recorded with only a released row keeping it, which a crash before its
// check leaves for the next start to look up.
//
// The lock is taken before any database transaction, and nothing holding a
// transaction, Pipeline.mu or the batcher's lock waits on it. A hook at
// release.before-store runs under it, so it cannot call Release in the
// same goroutine.
func (p *Pipeline) releaseNamed(ctx context.Context, rel tenant.Release, audit master.AuditEntry, guard tenant.Guard) (q, out tenant.QuarantinedFile, err error) {
	if err := p.naming.lock(ctx); err != nil {
		return q, tenant.QuarantinedFile{}, err
	}
	defer p.naming.Unlock()
	q, err = p.store.QuarantinedFile(ctx, rel.ID)
	if err != nil {
		return q, tenant.QuarantinedFile{}, err
	}
	if q.State != tenant.QuarantineHeld {
		out, err = p.store.ReleaseFile(ctx, rel, audit, guard)
		return q, out, err
	}
	if q.ContentKept {
		if err := p.area.Unrecord(q.Incoming); err != nil {
			return q, tenant.QuarantinedFile{}, err
		}
	}
	p.at("release.before-store")
	out, err = p.store.ReleaseFile(ctx, rel, audit, guard)
	if err != nil {
		if q.ContentKept {
			// The record is put back, as it was before the release; the
			// release's own error is the one returned, and this one is
			// logged so a file left unrecorded is not left unseen.
			if cerr := p.area.Commit(q.Incoming); cerr != nil {
				p.log.Warn("a held file whose release failed could not be recorded again", "reason", safe(cerr))
			}
		}
		return q, tenant.QuarantinedFile{}, err
	}
	return q, out, nil
}

// afterRelease does what follows a release the store recorded: before is
// the record as it was held, after as the release left it. A file that
// joined a reception gets its recorded name and its reception the unit of
// its state; one that joined nothing is given its landed name and checked
// again by the receiver's rules, as a file that just arrived, recorded or
// held again with ReleasedFrom naming the released record. A record that
// kept no bytes, or was not held, asks nothing more.
func (p *Pipeline) afterRelease(ctx context.Context, before, after tenant.QuarantinedFile) error {
	if before.State != tenant.QuarantineHeld || !before.ContentKept {
		return nil
	}
	p.wake()
	if after.ReleaseReception != "" {
		if err := p.area.Commit(before.Incoming); err != nil {
			p.log.Warn("a released file keeps its landed name until a restart", "reason", safe(err))
		}
		r, _, err := p.store.Reception(ctx, after.ReleaseReception)
		if err != nil {
			return err
		}
		return p.ensureNext(ctx, r)
	}
	if !p.running.Load() {
		return nil
	}
	f, err := p.landedFile(incoming.Entry{Receiver: before.Receiver, Path: before.Incoming, ID: pathID(before.Incoming)})
	if err != nil {
		return err
	}
	via := after.ReleaseReceiver
	if via == "" {
		via = before.Receiver
	}
	p.intake(ctx, landed{file: f, receiver: via, caller: before.Caller, releasedFrom: before.ID})
	return nil
}

// Retry makes a new reception of a failed one's files
// (tenant.Pipeline.RetryReception) and queues its first unit. A crash
// between the two leaves a reception past receiving with no unit, which
// Start's repair queues.
// newReceptionID, when not empty, is the id of the new reception.
func (p *Pipeline) Retry(ctx context.Context, id, newReceptionID, receiver string, audit master.AuditEntry, guard tenant.Guard) (failed, retry tenant.Reception, err error) {
	leave, err := p.enterDecision()
	if err != nil {
		return failed, retry, err
	}
	defer leave()
	if newReceptionID == "" {
		newReceptionID = newID()
	}
	failed, retry, err = p.store.RetryReception(ctx, id, newReceptionID, receiver, p.now(), audit, guard)
	if err != nil {
		return failed, retry, err
	}
	p.wake()
	return failed, retry, p.ensureNext(ctx, retry)
}

// removeDiscarded removes a discarded reception's bytes.
func (p *Pipeline) removeDiscarded(ctx context.Context, receptionID string) error {
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		files, next, err := p.store.DiscardedFiles(ctx, receptionID, page)
		if err != nil {
			return err
		}
		for _, f := range files {
			p.at("discard.before-remove")
			if err := p.area.Remove(f.Incoming); err != nil && fault.KindOf(err) != fault.Invalid {
				return err
			}
		}
		if next == "" {
			return nil
		}
		page.Cursor = next
	}
}

// errStopping answers a decision made while the pipeline stops or has not
// started: nothing is recorded, and the person tries again once the next
// pipeline runs.
var errStopping = fault.New(fault.Unavailable, "the tenant's reception pipeline is stopping or not started; try again shortly")

// enterDecision admits a decision as Accept admits a file: refused once the
// pipeline stops, and counted until it returns, so Stop waits for it before
// it closes the incoming area and before another pipeline's Recover can
// run. Without it a release in flight across a restart could give the file
// its landed name, see the next pipeline's Recover give back the recorded
// name the held record named, then record the release: a recorded file no
// row keeps, as one let go has.
func (p *Pipeline) enterDecision() (func(), error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopping || !p.running.Load() {
		return nil, errStopping
	}
	p.accepting.Add(1)
	return p.accepting.Done, nil
}

// pathID returns the id of an incoming path, empty for one not of the form.
func pathID(path string) string {
	_, id, err := incoming.ParsePath(path)
	if err != nil {
		return ""
	}
	return id
}

// sumReader returns the SHA-256 of what r yields.
func sumReader(r io.Reader) (tenant.SHA256, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return tenant.SHA256{}, fault.Wrap(fault.Unavailable, err, "an incoming file cannot be read")
	}
	var out tenant.SHA256
	copy(out[:], h.Sum(nil))
	return out, nil
}

// sumReaderCRC returns the SHA-256 and the CRC-32 of what r yields, in the
// one pass: the CRC-32 (ISO 3309, ITU-T V.42, as ZIP records it, APPNOTE
// 4.4.7) costs about a quarter of the SHA-256, so reading the bytes back
// once for both is cheaper than a second read later.
func sumReaderCRC(r io.Reader) (tenant.SHA256, uint32, error) {
	h, c := sha256.New(), crc32.NewIEEE()
	if _, err := io.Copy(io.MultiWriter(h, c), r); err != nil {
		return tenant.SHA256{}, 0, fault.Wrap(fault.Unavailable, err, "an incoming file cannot be read")
	}
	var out tenant.SHA256
	copy(out[:], h.Sum(nil))
	return out, c.Sum32(), nil
}

// ReadHeld reads the header of the held file at path in the incoming area,
// within the header bound. It is admitted as a decision is, so the incoming
// area is not closed under it; while the pipeline stops or has not started
// it is answered unavailable. A file that is not there is NotFound; a header
// that runs past the bound is a *header.TooLargeError and a file that is not
// a whole DICOM file a *header.NotDICOMError, both unwrapped, so the caller
// can tell them from a failure of the disk.
func (p *Pipeline) ReadHeld(ctx context.Context, path string) (*header.Header, error) {
	done, err := p.enterDecision()
	if err != nil {
		return nil, err
	}
	defer done()
	f, size, err := p.area.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return header.ReadWithin(f, size, p.headerLimit(ctx))
}

// ReadHeldFile returns the bytes of the held file at path in the incoming
// area, as the sender sent them, for a trial run of a profile over it. It
// is admitted as ReadHeld is. A file that is not there is NotFound; one
// longer than limit bytes is a precondition failure, never read in part.
func (p *Pipeline) ReadHeldFile(_ context.Context, path string, limit int64) ([]byte, error) {
	done, err := p.enterDecision()
	if err != nil {
		return nil, err
	}
	defer done()
	f, size, err := p.area.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if size > limit {
		return nil, fault.New(fault.Precondition, "the held file is larger than a trial run reads")
	}
	b := make([]byte, size)
	if _, err := io.ReadFull(io.NewSectionReader(f, 0, size), b); err != nil {
		return nil, fault.Wrap(fault.Unavailable, err, "an incoming file cannot be read")
	}
	return b, nil
}
