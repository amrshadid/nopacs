// SPDX-License-Identifier: Apache-2.0

package auditseal

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"strconv"

	"github.com/amrshadid/nopacs/internal/core/auditchain"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// SourceChain recomputes a tenant's audit log from the rows an export
// carries, before the import drops the exporting installation's seqs and
// checkpoints, and checks it against what the export's header says
// (Check). The rows come in the file's order, not the chain's, so each
// sealed entry's encoding is written to a file of its own in dir and read
// back in order of seq: memory holds one place per entry, never the log.
// Every entry, sealed or not, is encoded on its way, so an entry that
// cannot be encoded refuses the import before anything outside the
// tenant's database is written.
type SourceChain struct {
	f *os.File
	// at is where each sealed entry's encoding is in f, by seq; off is the
	// end of f.
	at  map[int64]encoded
	off int64
	// checkpoints are the checkpoint rows, unsealed counts the entries with
	// no seq.
	checkpoints []master.AuditCheckpoint
	unsealed    int64
	// prunings are the sealed entries the server wrote for a pruning or a
	// hand-off (retentionCheck.note), few: a checkpoint marked pruned is
	// taken only in the range of such an entry, as a local verification
	// takes it.
	prunings []master.SealedAuditEntry
}

// encoded is where one entry's encoding is in a SourceChain's file.
type encoded struct {
	off int64
	n   int
}

// SourceResult is what a SourceChain found.
type SourceResult struct {
	// Entries and Checkpoints count the sealed entries recomputed and the
	// checkpoints checked; Unsealed the entries with no seq.
	Entries, Checkpoints, Unsealed int64
	// Fingerprint is the fingerprint of the exporting installation's
	// newest key, which signs the export's statement (HandOff.Fingerprint).
	Fingerprint string
}

// NewSourceChain returns a SourceChain whose file is made in dir and
// removed by Close.
func NewSourceChain(dir string) (*SourceChain, error) {
	f, err := os.CreateTemp(dir, ".audit-handoff-*")
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "auditseal: the import's audit check cannot make its file")
	}
	return &SourceChain{f: f, at: map[int64]encoded{}}, nil
}

// Close removes the SourceChain's file.
func (c *SourceChain) Close() error {
	name := c.f.Name()
	err := c.f.Close()
	return errors.Join(err, os.Remove(name))
}

// Entry takes one row of the log: its seq, 0 for an entry not yet sealed.
// An entry that cannot be encoded, or a seq given twice, is refused.
func (c *SourceChain) Entry(seq int64, e master.AuditEntry) error {
	at := max(seq, 1)
	enc, err := auditchain.Encode(chainEntry(at, e))
	if err != nil {
		return fault.New(fault.Invalid, "the audit entry "+e.ID+" of the export cannot be encoded; the log cannot be taken over")
	}
	if seq == 0 {
		c.unsealed++
		return nil
	}
	if e.LocalUser == ServerUser && (e.Method == RetentionMethod || e.Method == HandOffMethod) {
		c.prunings = append(c.prunings, master.SealedAuditEntry{Seq: seq, Entry: e})
	}
	if _, dup := c.at[seq]; dup {
		return fault.New(fault.Invalid, "two audit entries of the export hold seq "+strconv.FormatInt(seq, 10))
	}
	if _, err := c.f.WriteAt(enc, c.off); err != nil {
		return fault.Wrap(fault.Internal, err, "auditseal: the import's audit check cannot write its file")
	}
	c.at[seq] = encoded{off: c.off, n: len(enc)}
	c.off += int64(len(enc))
	return nil
}

// Checkpoint takes one checkpoint row of the log.
func (c *SourceChain) Checkpoint(cp master.AuditCheckpoint) {
	c.checkpoints = append(c.checkpoints, cp)
}

// Check recomputes the chain of the log named log: each checkpoint follows
// the one before (range, previous digest, key version and time not going
// back), names want.Installation and log, and is signed by want's key of
// its version; each checkpoint not pruned covers entries of every seq of
// its range whose chain reaches its head; no sealed entry lies outside a
// checkpoint not pruned; the pruned checkpoints come first, each in the
// range of a pruning the server sealed in the log, as a local verification
// takes them (retentionCheck). The last checkpoint must be want.Last,
// signed, at want.To with want.Digest, and the counts want's. Anything else
// is Invalid: the file is not what the exporting installation verified.
// The entries not sealed are not counted against want: the export writes
// its own entries after it verified the log and before its snapshot, so
// the file holds more than the header says. They, like every other row,
// are bound by the export's signature over its whole section
// (VerifyStatement), which binds all of the above too; these checks name
// what was changed.
func (c *SourceChain) Check(want HandOff, log string) (SourceResult, error) {
	out := SourceResult{Unsealed: c.unsealed}
	keys, err := want.publicKeys()
	if err != nil {
		return out, err
	}
	if out.Fingerprint, err = want.Fingerprint(); err != nil {
		return out, err
	}
	bad := func(seq int64, why string) error {
		return fault.New(fault.Invalid, "the export's audit log does not match what its installation verified, at seq "+
			strconv.FormatInt(seq, 10)+": "+why+"; the file was changed after the export, and is not imported")
	}
	slices.SortFunc(c.checkpoints, func(a, b master.AuditCheckpoint) int { return cmp.Compare(a.To, b.To) })
	var state auditchain.State
	var retention retentionCheck
	covered := int64(0)
	for _, cp := range c.checkpoints {
		cc := chainCheckpoint(cp)
		switch {
		case cc.From != state.Seq+1 || cc.To < cc.From:
			return out, bad(cp.To, "a checkpoint does not follow the one before")
		case cc.Installation != want.Installation || cc.Log != log:
			return out, bad(cp.To, "a checkpoint names another installation or log")
		case cc.Previous != state.Checkpoint:
			return out, bad(cp.To, "a checkpoint does not name the one before")
		case cc.KeyVersion < state.KeyVersion || (!state.Time.IsZero() && cc.Time.UnixMicro() < state.Time.UnixMicro()):
			return out, bad(cp.To, "a checkpoint's key version or time goes back")
		}
		pub, ok := keys[cc.KeyVersion]
		if !ok || !cc.VerifySignature(pub) {
			return out, bad(cp.To, "a checkpoint's signature does not check under the installation's key")
		}
		if cp.Pruned {
			if retention.unprunedBefore {
				return out, bad(cp.To, "a checkpoint marked pruned follows one that was not; retention prunes the oldest first")
			}
			retention.pruned = append(retention.pruned, cp)
		} else {
			retention.unprunedBefore = true
			head, err := c.fold(state.Head, cp.From, cp.To)
			if err != nil {
				return out, bad(cp.To, err.Error())
			}
			if head != cc.Head {
				return out, bad(cp.To, "the entries do not reach the checkpoint's head")
			}
			covered += cp.To - cp.From + 1
		}
		d, err := cc.Digest()
		if err != nil {
			return out, bad(cp.To, "a checkpoint cannot be digested")
		}
		state = auditchain.State{Seq: cc.To, Head: cc.Head, Checkpoint: d, KeyVersion: cc.KeyVersion, Time: cc.Time}
		out.Checkpoints++
	}
	out.Entries = covered
	if int64(len(c.at)) != covered {
		return out, bad(int64(state.Seq)+1, "a sealed entry lies outside every checkpoint") //nolint:gosec // G115: a seq from a store.
	}
	// Every pruning entry kept is in a checkpoint not pruned (just
	// checked), so its chain vouches for it; in order of seq, a hand-off
	// drops the prunings before it.
	slices.SortFunc(c.prunings, func(a, b master.SealedAuditEntry) int { return cmp.Compare(a.Seq, b.Seq) })
	for _, e := range c.prunings {
		retention.note(e)
	}
	if left := retention.uncovered(); len(left) > 0 {
		return out, bad(left[0].To, "a checkpoint marked pruned is in the range of no pruning the server sealed")
	}
	if int64(state.Seq) != want.To || (want.To > 0 && hex.EncodeToString(state.Checkpoint[:]) != want.Digest) { //nolint:gosec // G115: a seq from a store.
		return out, bad(want.To, "the log does not end at the checkpoint the header names")
	}
	if want.To > 0 {
		if want.Last == nil {
			return out, bad(want.To, "the header carries no signed last checkpoint")
		}
		last, err := want.Last.checkpoint(want.Installation, log)
		if err != nil {
			return out, err
		}
		d, err := last.Digest()
		pub, ok := keys[last.KeyVersion]
		if err != nil || d != state.Checkpoint || !ok || !last.VerifySignature(pub) {
			return out, bad(want.To, "the header's signed last checkpoint is not the log's")
		}
	}
	if out.Entries != want.Entries || out.Checkpoints != want.Checkpoints {
		return out, bad(want.To, "the log holds "+strconv.FormatInt(out.Entries, 10)+" sealed entries in "+strconv.FormatInt(out.Checkpoints, 10)+
			" checkpoints, the header "+strconv.FormatInt(want.Entries, 10)+" in "+strconv.FormatInt(want.Checkpoints, 10))
	}
	return out, nil
}

// fold returns the chain's head after the entries of seq from to to, read
// back from the file in order, from head.
func (c *SourceChain) fold(head auditchain.Digest, from, to int64) (auditchain.Digest, error) {
	var buf []byte
	for seq := from; seq <= to; seq++ {
		e, ok := c.at[seq]
		if !ok {
			return head, errors.New("the entry of seq " + strconv.FormatInt(seq, 10) + " is missing")
		}
		buf = slices.Grow(buf[:0], e.n)[:e.n]
		if _, err := c.f.ReadAt(buf, e.off); err != nil {
			return head, errors.New("the import's audit check cannot read its file")
		}
		h := sha256.New()
		h.Write(head[:])
		h.Write(buf)
		h.Sum(head[:0])
	}
	return head, nil
}
